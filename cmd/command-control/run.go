package main

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/server"
	"github.com/samkirsch10/command-control/internal/worker"
)

func newServerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Run the server: API, UI, scheduler and worker gateway",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadConfig(cmd, config.DefaultServer())
			if err != nil {
				return err
			}
			logger, err := setupLogger(res, res.Config.Log, "server")
			if err != nil {
				return err
			}
			srv, err := server.New(cmd.Context(), res.Config, logger, obs.NewRegistry("server"))
			if err != nil {
				return err
			}
			return srv.Run(cmd.Context())
		},
	}
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

func newStandaloneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "standalone",
		Short: "Run a server with an embedded worker in one process",
		Long: "Run a server with an embedded worker in one process. With no configuration it\n" +
			"uses SQLite and local files under ./data.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadConfig(cmd, config.DefaultServer())
			if err != nil {
				return err
			}
			logger, err := setupLogger(res, res.Config.Log, "standalone")
			if err != nil {
				return err
			}
			srv, err := server.New(cmd.Context(), res.Config, logger, obs.NewRegistry("standalone"))
			if err != nil {
				return err
			}
			w, err := worker.New(config.Worker{
				Name:     "standalone",
				DataDir:  filepath.Join(res.Config.DataDir, "worker"),
				Capacity: config.DefaultWorker().Capacity,
			}, logger.With("component", "worker"))
			if err != nil {
				return err
			}
			g, ctx := errgroup.WithContext(cmd.Context())
			g.Go(func() error { return srv.Run(ctx) })
			g.Go(func() error { return w.Run(ctx) })
			return g.Wait()
		},
	}
	withConfigFlags(cmd, config.DefaultServer())
	return cmd
}

func newWorkerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "worker",
		Short: "Run a worker that executes jobs leased from a server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadConfig(cmd, config.DefaultWorker())
			if err != nil {
				return err
			}
			logger, err := setupLogger(res, res.Config.Log, "worker")
			if err != nil {
				return err
			}
			w, err := worker.New(res.Config, logger)
			if err != nil {
				return err
			}
			return runWorker(cmd, w, res.Config, logger)
		},
	}
	withConfigFlags(cmd, config.DefaultWorker())
	return cmd
}

// runWorker runs w alongside its observability listener (/metrics, /healthz,
// /readyz) when metrics.listen is set.
func runWorker(cmd *cobra.Command, w *worker.Worker, cfg config.Worker, logger *slog.Logger) error {
	var ln net.Listener
	if cfg.Metrics.Listen != "" {
		var err error
		if ln, err = net.Listen("tcp", cfg.Metrics.Listen); err != nil {
			return fmt.Errorf("listen metrics.listen %s: %w", cfg.Metrics.Listen, err)
		}
	}

	g, ctx := errgroup.WithContext(cmd.Context())
	g.Go(func() error { return w.Run(ctx) })
	if ln != nil {
		health := obs.NewHealth(2 * time.Second)
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", obs.MetricsHandler(obs.NewRegistry("worker")))
		mux.Handle("GET /healthz", health.LiveHandler())
		mux.Handle("GET /readyz", health.ReadyHandler())
		logger.Info("worker observability listener started", "addr", ln.Addr().String())
		g.Go(func() error { return obs.Serve(ctx, obs.NewHTTPServer(mux), ln, "", "") })
	}
	return g.Wait()
}
