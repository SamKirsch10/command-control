// Package worker runs executions assigned by a server: the embedded worker
// in standalone mode today, remote workers over gRPC in milestone 6.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/executor/ssh"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// Worker is a worker process, remote or embedded in standalone mode.
type Worker struct {
	cfg     config.Worker
	name    string
	logger  *slog.Logger
	gateway workerapi.Gateway
	runner  *Runner
}

// New creates a worker. The name defaults to the hostname. A nil gateway
// means the worker has no server connection yet (remote workers until the
// worker protocol exists).
func New(cfg config.Worker, logger *slog.Logger, gw workerapi.Gateway) (*Worker, error) {
	name := cfg.Name
	if name == "" {
		host, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("worker name not set and hostname unavailable: %w", err)
		}
		name = host
	}
	return &Worker{
		cfg: cfg, name: name, logger: logger, gateway: gw,
		runner: &Runner{
			Executor: &ssh.Executor{}, Logger: logger,
			Ansible: ansibleSettings{Ansible: cfg.Ansible, WorkDir: filepath.Join(cfg.DataDir, "runs")},
		},
	}, nil
}

// Name is the worker's name as it registers with the server.
func (w *Worker) Name() string { return w.name }

// Run executes assignments, up to capacity at once, until ctx is cancelled.
// Running executions finish before Run returns.
func (w *Worker) Run(ctx context.Context) error {
	w.logger.Info("worker started", "name", w.name, "capacity", w.cfg.Capacity, "labels", w.cfg.Labels)
	if w.gateway == nil {
		w.logger.Warn("worker has no server connection: remote workers arrive with the worker protocol (milestone 6)")
		<-ctx.Done()
		w.logger.Info("worker stopped", "name", w.name)
		return nil
	}
	// Executions run to completion through shutdown, for up to the drain
	// timeout; then they are cancelled.
	drainCtx, cancelDrain := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelDrain()
	go func() {
		<-ctx.Done()
		select {
		case <-time.After(w.cfg.DrainTimeout):
			w.logger.Warn("drain timeout reached; canceling running executions", "timeout", w.cfg.DrainTimeout)
			cancelDrain()
		case <-drainCtx.Done():
		}
	}()
	var wg sync.WaitGroup
	for range max(w.cfg.Capacity, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				a, rep, err := w.gateway.Next(ctx)
				if err != nil {
					if !errors.Is(err, context.Canceled) && ctx.Err() == nil {
						w.logger.Error("getting work", "error", err)
					}
					if ctx.Err() != nil {
						return
					}
					continue
				}
				w.logger.Info("running execution", "execution", a.Plan.ExecutionID, "job", a.Plan.JobName, "nodes", len(a.Plan.Nodes))
				w.runner.Run(drainCtx, a, rep)
			}
		}()
	}
	<-ctx.Done()
	wg.Wait()
	w.logger.Info("worker stopped", "name", w.name)
	return nil
}
