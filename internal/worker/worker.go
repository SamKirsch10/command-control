// Package worker wires up a worker process. In this milestone it only has a
// lifecycle: the gRPC worker protocol, leases and executors arrive later
// (sdd/execution.md, roadmap milestones 4–6).
package worker

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/samkirsch10/command-control/internal/config"
)

// Worker is a worker process, remote or embedded in standalone mode.
type Worker struct {
	cfg    config.Worker
	name   string
	logger *slog.Logger
}

// New creates a worker. The name defaults to the hostname.
func New(cfg config.Worker, logger *slog.Logger) (*Worker, error) {
	name := cfg.Name
	if name == "" {
		host, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("worker name not set and hostname unavailable: %w", err)
		}
		name = host
	}
	return &Worker{cfg: cfg, name: name, logger: logger}, nil
}

// Name is the worker's name as it will register with the server.
func (w *Worker) Name() string { return w.name }

// Run blocks until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) error {
	w.logger.Info("worker started", "name", w.name, "capacity", w.cfg.Capacity, "labels", w.cfg.Labels)
	w.logger.Warn("worker does not execute jobs yet: the server protocol is not implemented")
	<-ctx.Done()
	w.logger.Info("worker stopped", "name", w.name)
	return nil
}
