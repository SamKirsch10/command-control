// Package server wires up `command-control server`: the store, migrations,
// and the HTTP listener(s). Later milestones add the API, UI, scheduler,
// dispatcher and worker gateway here (sdd/architecture.md).
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/opener"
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

	mux := http.NewServeMux()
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
	return s, nil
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

// Health exposes readiness checks so co-located components (the standalone
// embedded worker) can register their own.
func (s *Server) Health() *obs.Health { return s.health }

// Run serves until ctx is cancelled, then shuts down gracefully and closes the store.
func (s *Server) Run(ctx context.Context) error {
	defer s.closeAll()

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

	s.logger.Info("server started",
		"http", s.HTTPAddr(),
		"tls", tls.CertFile != "",
		"metrics", firstNonEmpty(s.MetricsAddr(), s.HTTPAddr()),
		"database", s.store.Dialect(),
	)
	err := g.Wait()
	s.logger.Info("server stopped")
	return err
}

func (s *Server) closeAll() {
	for _, ln := range []net.Listener{s.httpLn, s.metricsLn} {
		if ln != nil {
			_ = ln.Close()
		}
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
