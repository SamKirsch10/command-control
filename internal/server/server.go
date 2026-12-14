// Package server wires up `command-control server`: the store, migrations,
// authentication, the REST API, the web UI and the HTTP listener(s). Later
// milestones add the scheduler, dispatcher and worker gateway here
// (sdd/architecture.md).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"

	"github.com/samkirsch10/command-control/internal/api"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/engine"
	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/opener"
	"github.com/samkirsch10/command-control/internal/ui"
	"github.com/samkirsch10/command-control/internal/workergw"
)

// Server is a running server process.
type Server struct {
	cfg    config.Server
	logger *slog.Logger
	store  store.Store
	health *obs.Health

	httpSrv    *http.Server
	httpLn     net.Listener
	metricsSrv *http.Server
	metricsLn  net.Listener

	engine *engine.Engine
	// relay connects servers sharing a Postgres database (STO-L2).
	relay *logstore.Relay
	logs  logstore.Store

	workers *workergw.Server
	grpcLn  net.Listener
	svc     *service.Service
}

// New opens the store, applies or verifies migrations, and binds listeners.
// Call Run to start serving.
func New(ctx context.Context, cfg config.Server, logger *slog.Logger, reg *prometheus.Registry) (_ *Server, err error) {
	st, err := opener.Open(ctx, cfg.DatabaseDSN(), logger)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, logger: logger, store: st, health: obs.NewHealth(2 * time.Second)}
	defer func() {
		if err != nil {
			s.closeAll()
		}
	}()

	if err := s.prepareSchema(ctx); err != nil {
		return nil, err
	}
	s.health.AddCheck("database", st.Ping)
	s.health.AddCheck("migrations", func(ctx context.Context) error {
		pending, err := st.HasPendingMigrations(ctx)
		if err != nil {
			return err
		}
		if pending {
			return errors.New("pending migrations")
		}
		return nil
	})

	app, err := s.appHandler(ctx, reg)
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("/", app)
	mux.Handle("GET /healthz", s.health.LiveHandler())
	mux.Handle("GET /readyz", s.health.ReadyHandler())
	if cfg.Metrics.Listen == "" {
		mux.Handle("GET /metrics", obs.MetricsHandler(reg))
	} else {
		metricsMux := http.NewServeMux()
		metricsMux.Handle("GET /metrics", obs.MetricsHandler(reg))
		s.metricsSrv = obs.NewHTTPServer(metricsMux)
		if s.metricsLn, err = net.Listen("tcp", cfg.Metrics.Listen); err != nil {
			return nil, fmt.Errorf("listen metrics.listen %s: %w", cfg.Metrics.Listen, err)
		}
	}
	s.httpSrv = obs.NewHTTPServer(mux)
	if s.httpLn, err = net.Listen("tcp", cfg.HTTP.Listen); err != nil {
		return nil, fmt.Errorf("listen http.listen %s: %w", cfg.HTTP.Listen, err)
	}
	if cfg.GRPC.Listen != "" {
		if s.grpcLn, err = net.Listen("tcp", cfg.GRPC.Listen); err != nil {
			return nil, fmt.Errorf("listen grpc.listen %s: %w", cfg.GRPC.Listen, err)
		}
	}
	return s, nil
}

// appHandler builds the authenticated application: REST API under /api/ and
// the web UI everywhere else.
func (s *Server) appHandler(ctx context.Context, reg prometheus.Registerer) (http.Handler, error) {
	keyring, err := secrets.LoadKeyring(secrets.Source{
		Key:              s.cfg.Secrets.MasterKey,
		KeyFile:          s.cfg.Secrets.MasterKeyFile,
		PreviousKeyFiles: s.cfg.Secrets.PreviousMasterKeyFiles,
		DataDir:          s.cfg.DataDir,
		Dialect:          s.store.Dialect(),
	}, s.logger)
	if err != nil {
		return nil, err
	}
	if err := secrets.VerifyCanary(ctx, s.store, keyring); err != nil {
		return nil, err
	}
	key, err := auth.LoadSessionKey(ctx, s.store, keyring, s.cfg.Auth.SessionKey)
	if err != nil {
		return nil, err
	}
	authn, err := auth.New(s.store, auth.Options{
		SessionKey:    key,
		SessionTTL:    s.cfg.Auth.SessionTTL,
		SessionMaxAge: s.cfg.Auth.SessionMaxAge,
		SecureCookies: s.cfg.SecureCookies(),
		Logger:        s.logger,
	})
	if err != nil {
		return nil, err
	}
	if err := s.bootstrapAdmin(ctx); err != nil {
		return nil, err
	}

	svc := service.New(s.store, keyring, s.logger)
	svc.UseMetrics(reg)
	svc.SetWebhookRateLimit(s.cfg.Webhooks.RateLimit, s.cfg.Webhooks.Burst)
	// Single sign-on settings live in the database (D-099).
	svc.UseSSO(s.cfg.HTTP.PublicURL, authn)
	if err := svc.ReloadSSO(ctx); err != nil {
		return nil, fmt.Errorf("loading single sign-on settings: %w", err)
	}
	if s.logs, err = s.openLogStore(ctx); err != nil {
		return nil, err
	}
	hub := logstore.NewHub()
	s.engine = engine.New(s.store, keyring, s.logs, hub, s.logger.With("component", "engine"), reg)
	s.engine.LeaseTimeout, s.engine.LostAfter = s.cfg.GRPC.LeaseTimeout, s.cfg.GRPC.HeartbeatGrace
	svc.UseExecution(s.engine, s.logs, hub)
	if n, ok := s.store.(store.Notifier); ok {
		status := func(ctx context.Context, id string) (string, error) {
			ex, err := s.store.GetExecution(ctx, id)
			return ex.Status, err
		}
		s.relay = hub.Share(n, s.logs, status, func(kind, id string) {
			switch kind {
			case logstore.SignalWake:
				s.engine.Wake()
			case logstore.SignalCancel:
				s.engine.CancelRequested(id)
			case logstore.SignalWorkerRevoke:
				if s.workers != nil {
					s.workers.Disconnect(id)
				}
			}
		}, s.logger.With("component", "relay"))
	}
	ca, err := pki.LoadOrCreate(ctx, s.store, keyring, s.cfg.GRPC.CA.CertFile, s.cfg.GRPC.CA.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("worker CA: %w", err)
	}
	s.workers = workergw.New(s.store, s.engine, ca, s.cfg.GRPC.WorkerCertTTL, s.logger.With("component", "workers"))
	svc.UseWorkers(s.workers, s.engine)
	mirrors, err := gitsync.New(filepath.Join(s.cfg.DataDir, "git"))
	if err != nil {
		return nil, fmt.Errorf("git mirrors: %w", err)
	}
	svc.UseGit(mirrors, service.GitOptions{})
	s.engine.UseSystem(svc, svc.SnapshotRepository)
	s.svc = svc
	apiHandler, err := api.Handler(svc, authn, s.logger)
	if err != nil {
		return nil, err
	}
	web, err := ui.New(svc, authn, s.logger, s.cfg.HTTP.PublicURL)
	if err != nil {
		return nil, err
	}
	app := http.NewServeMux()
	app.Handle("/api/", apiHandler)
	// Push webhooks authenticate with the repository's secret, not a user.
	app.HandleFunc("POST "+api.BasePath+"/repositories/{repository}/sync-hook", s.repositoryWebhook)
	// Job webhooks authenticate with the webhook's secret (TRG-W1, TRG-W2).
	app.HandleFunc("POST "+api.BasePath+"/hooks/{token}", s.jobWebhook)
	webHandler := web.Handler()
	app.Handle("GET /api/docs", webHandler) // the API reference is a UI page
	app.Handle("/", webHandler)

	// Reject cross-origin state-changing browser requests (CSRF, SEC-A4).
	// Non-browser clients (CLI, curl) send no Origin/Sec-Fetch-Site and pass.
	csrf := http.NewCrossOriginProtection()
	if s.cfg.HTTP.PublicURL != "" {
		if err := csrf.AddTrustedOrigin(strings.TrimRight(s.cfg.HTTP.PublicURL, "/")); err != nil {
			return nil, fmt.Errorf("http.public_url: %w", err)
		}
	}
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, api.BasePath+"/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"cross_origin_rejected","message":"cross-origin request rejected"}}` + "\n"))
			return
		}
		http.Error(w, "cross-origin request rejected", http.StatusForbidden)
	}))
	return csrf.Handler(authn.Middleware(app)), nil
}

// bootstrapAdmin creates the initial admin on first start (D-057).
func (s *Server) bootstrapAdmin(ctx context.Context) error {
	generated, created, err := auth.BootstrapAdmin(ctx, s.store, s.cfg.Auth.BootstrapAdminPassword)
	switch {
	case err != nil:
		return fmt.Errorf("create initial admin: %w", err)
	case created && generated != "":
		s.logger.Warn("created the initial admin user; sign in and change this password, it will not be shown again",
			"username", auth.BootstrapAdminUsername, "password", generated)
	case created:
		s.logger.Info("created the initial admin user from auth.bootstrap_admin_password", "username", auth.BootstrapAdminUsername)
	}
	return nil
}

func (s *Server) prepareSchema(ctx context.Context) error {
	if !s.cfg.Database.AutoMigrate {
		pending, err := s.store.HasPendingMigrations(ctx)
		if err != nil {
			return err
		}
		if pending {
			return errors.New("database has pending migrations: run `command-control migrate` or enable database.auto_migrate")
		}
		return nil
	}
	applied, err := s.store.Migrate(ctx)
	if err != nil {
		return err
	}
	if len(applied) > 0 {
		s.logger.Info("applied database migrations", "count", len(applied), "version", applied[len(applied)-1].Version)
	}
	return nil
}

// HTTPAddr is the bound address of the main listener.
func (s *Server) HTTPAddr() string { return s.httpLn.Addr().String() }

// MetricsAddr is the bound address of the separate metrics listener, or "" if
// metrics are served on the main listener.
func (s *Server) MetricsAddr() string {
	if s.metricsLn == nil {
		return ""
	}
	return s.metricsLn.Addr().String()
}

// Engine is the execution engine, for the standalone embedded worker.
func (s *Server) Engine() *engine.Engine { return s.engine }

// GRPCAddr is the worker gateway's address, or "" when it is off.
func (s *Server) GRPCAddr() string {
	if s.grpcLn == nil {
		return ""
	}
	return s.grpcLn.Addr().String()
}

// Workers is the worker gateway.
func (s *Server) Workers() *workergw.Server { return s.workers }

// Health exposes readiness checks so co-located components (the standalone
// embedded worker) can register their own.
func (s *Server) Health() *obs.Health { return s.health }

// Run serves until ctx is cancelled, then shuts down the listeners
// gracefully. Call Close afterwards to release the store.
func (s *Server) Run(ctx context.Context) error {

	g, gctx := errgroup.WithContext(ctx)
	tls := s.cfg.HTTP.TLS
	g.Go(func() error { return obs.Serve(gctx, s.httpSrv, s.httpLn, tls.CertFile, tls.KeyFile) })
	if s.metricsSrv != nil {
		g.Go(func() error { return obs.Serve(gctx, s.metricsSrv, s.metricsLn, "", "") })
	}
	g.Go(func() error {
		<-gctx.Done()
		s.health.SetShuttingDown()
		return nil
	})
	g.Go(func() error { s.engine.Run(gctx); return nil })
	g.Go(func() error { s.syncLoop(gctx); return nil })
	g.Go(func() error { s.scheduleLoop(gctx); return nil })
	g.Go(func() error { s.settingsLoop(gctx); return nil })
	if s.relay != nil {
		g.Go(func() error { s.relay.Run(gctx); return nil })
	}
	if s.grpcLn != nil {
		g.Go(func() error { return s.workers.Serve(gctx, s.grpcLn) })
	}

	s.logger.Info("server started",
		"http", s.HTTPAddr(),
		"tls", tls.CertFile != "",
		"metrics", firstNonEmpty(s.MetricsAddr(), s.HTTPAddr()),
		"database", s.store.Dialect(),
		"workers", firstNonEmpty(s.GRPCAddr(), "off"),
	)
	err := g.Wait()
	s.logger.Info("server stopped")
	return err
}

// Close releases the store and log files. Call it after Run returns and
// after anything else using the engine (the embedded worker) has stopped.
func (s *Server) Close() { s.closeAll() }

func (s *Server) closeAll() {
	for _, ln := range []net.Listener{s.httpLn, s.metricsLn, s.grpcLn} {
		if ln != nil {
			_ = ln.Close()
		}
	}
	if c, ok := s.logs.(io.Closer); ok {
		_ = c.Close()
	}
	if s.svc != nil {
		s.svc.Close()
	}
	if s.store != nil {
		if err := s.store.Close(); err != nil {
			s.logger.Warn("closing store", "error", err)
		}
		s.store = nil
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// syncInterval is how often the server looks for repositories and plugin
// inventories that are due a sync.
const syncInterval = 15 * time.Second

// syncLoop syncs repositories on their interval and refreshes plugin
// inventories (GIT-2, INV-P2).
func (s *Server) syncLoop(ctx context.Context) {
	repos, invs := map[string]time.Time{}, map[string]time.Time{}
	t := time.NewTicker(syncInterval)
	defer t.Stop()
	for {
		s.svc.SyncDueRepositories(ctx, repos)
		s.svc.RefreshDueInventories(ctx, invs)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// settingsReload is how often a server re-reads settings other servers may
// have changed (single sign-on).
const settingsReload = 10 * time.Second

// auditPrune is how often old audit events and executions are deleted
// (retention).
const auditPrune = time.Hour

func (s *Server) settingsLoop(ctx context.Context) {
	t := time.NewTicker(settingsReload)
	defer t.Stop()
	var pruned, finalized time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.svc.ReloadSSO(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("reloading single sign-on settings", "error", err)
			}
			if time.Since(pruned) >= auditPrune {
				pruned = time.Now()
				if n, err := s.svc.PruneAuditLog(ctx); err != nil && ctx.Err() == nil {
					s.logger.Warn("pruning the audit log", "error", err)
				} else if n > 0 {
					s.logger.Info("pruned the audit log", "deleted", n)
				}
				if n, err := s.svc.PruneExecutions(ctx); err != nil && ctx.Err() == nil {
					s.logger.Warn("pruning execution history", "error", err)
				} else if n > 0 {
					s.logger.Info("pruned execution history", "deleted", n)
				}
			}
			if fs, ok := s.logs.(interface {
				FinalizeStale(context.Context) (int, error)
			}); ok && time.Since(finalized) >= finalizeRetry {
				finalized = time.Now()
				if n, err := fs.FinalizeStale(ctx); err != nil && ctx.Err() == nil {
					s.logger.Warn("finalizing execution output", "error", err)
				} else if n > 0 {
					s.logger.Info("finalized execution output that had failed to", "executions", n)
				}
			}
		}
	}
}

// finalizeRetry is how often output whose finalize (upload) failed is
// tried again.
const finalizeRetry = 5 * time.Minute

// scheduleTick is how often the server looks for due schedules.
const scheduleTick = time.Second

// scheduleLoop starts scheduled runs (TRG-S2).
func (s *Server) scheduleLoop(ctx context.Context) {
	t := time.NewTicker(scheduleTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.svc.RunDueSchedules(ctx, now)
		}
	}
}

func (s *Server) jobWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	res := s.svc.HandleHook(r.Context(), r.PathValue("token"), r.Header, r.URL.Query(), body)
	if res.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(res.RetryAfter/time.Second)))
	}
	if res.Status == http.StatusNoContent {
		w.WriteHeader(res.Status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.Status)
	out := map[string]string{"message": res.Message}
	if res.ExecutionID != "" {
		out["execution_id"] = res.ExecutionID
	}
	_ = json.NewEncoder(w).Encode(out)
}

// maxWebhookBody bounds push webhook payloads.
const maxWebhookBody = 5 << 20

func (s *Server) repositoryWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	res := s.svc.RepositoryWebhook(r.Context(), r.PathValue("repository"), r.Header, body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.Status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": res.Message})
}

// openLogStore opens the configured execution output store (D-102).
func (s *Server) openLogStore(ctx context.Context) (logstore.Store, error) {
	cfg := s.cfg.Logs
	var bucket interface {
		logstore.Bucket
		Check(context.Context) error
	}
	switch cfg.Store {
	case "db":
		return logstore.NewShared(s.store, nil, ""), nil
	case "s3":
		b, err := logstore.NewS3(logstore.S3Config{Endpoint: cfg.S3.Endpoint, Region: cfg.S3.Region, Bucket: cfg.S3.Bucket,
			AccessKeyID: cfg.S3.AccessKeyID, SecretAccessKey: cfg.S3.SecretAccessKey, PathStyle: cfg.S3.PathStyle})
		if err != nil {
			return nil, err
		}
		bucket = b
	case "gcs":
		b, err := logstore.NewGCS(ctx, logstore.GCSConfig{Bucket: cfg.GCS.Bucket, CredentialsFile: cfg.GCS.CredentialsFile})
		if err != nil {
			return nil, err
		}
		bucket = b
	default:
		if s.store.Dialect() == store.DialectPostgres {
			s.logger.Info("execution output is kept on this server's disk; with several servers, set logs.store to db, s3 or gcs")
		}
		return logstore.NewFS(filepath.Join(s.cfg.DataDir, "logs"))
	}
	// A bucket that can't be reached only delays uploads: output stays in
	// the database until it can be.
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := bucket.Check(cctx); err != nil {
		s.logger.Warn("checking the output bucket", "error", err)
	}
	prefix := cfg.S3.Prefix
	if cfg.Store == "gcs" {
		prefix = cfg.GCS.Prefix
	}
	return logstore.NewShared(s.store, bucket, prefix), nil
}
