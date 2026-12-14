// Package worker runs executions assigned by a server: the embedded worker
// in standalone mode, or a remote worker connected over gRPC with mTLS.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/executor/ssh"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// Worker is a worker process, remote or embedded in standalone mode.
type Worker struct {
	cfg     config.Worker
	name    string
	logger  *slog.Logger
	gateway workerapi.Gateway
	runner  *Runner
	rem     atomic.Pointer[remote]
	running atomic.Int64
}

// New creates a worker. The name defaults to the hostname. A nil gateway
// makes it a remote worker: Run enrolls if needed and connects to
// cfg.Server.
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
			repos:   repoCache{dir: filepath.Join(cfg.DataDir, "repos")},
		},
	}, nil
}

// Name is the worker's name as it registers with the server.
func (w *Worker) Name() string { return w.name }

// Connected reports whether the worker has an active server connection.
func (w *Worker) Connected() bool {
	if w.gateway != nil {
		return true
	}
	rem := w.rem.Load()
	return rem != nil && rem.connected()
}

// UseMetrics registers worker Prometheus metrics on reg.
func (w *Worker) UseMetrics(reg prometheus.Registerer) {
	if reg == nil {
		return
	}
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Namespace: obs.MetricsNamespace, Name: "worker_connected",
			Help: "1 when the worker has an active server connection, 0 otherwise.",
		}, func() float64 {
			if w.Connected() {
				return 1
			}
			return 0
		}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Namespace: obs.MetricsNamespace, Name: "worker_running",
			Help: "Number of executions currently running on this worker.",
		}, func() float64 {
			return float64(w.running.Load())
		}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Namespace: obs.MetricsNamespace, Name: "worker_capacity",
			Help: "Configured execution capacity of this worker.",
		}, func() float64 {
			return float64(max(w.cfg.Capacity, 1))
		}),
	)
}

// Run executes assignments, up to capacity at once, until ctx is cancelled.
// Running executions finish before Run returns.
func (w *Worker) Run(ctx context.Context) error {
	gateway := w.gateway
	if gateway == nil {
		caps := DetectCapabilities(w.cfg.Ansible)
		rem, err := newRemote(ctx, w.cfg, w.name, caps, w.logger)
		if err != nil {
			return err
		}
		w.rem.Store(rem)
		// The connection stays up until running executions have drained,
		// so their reports and cancel signals still get through.
		rctx, stopRemote := context.WithCancel(context.WithoutCancel(ctx))
		remoteDone := make(chan struct{})
		go func() { rem.run(rctx); close(remoteDone) }()
		defer func() { w.rem.Store(nil); stopRemote(); <-remoteDone }()
		gateway = rem
		w.logger.Info("worker capabilities", "capabilities", caps)
	}
	w.logger.Info("worker started", "name", w.name, "capacity", w.cfg.Capacity, "labels", w.cfg.Labels)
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
	// loop runs executions until ctx ends. A lent loop also stops once it's
	// released, after the execution it's running.
	loop := func(ctx context.Context) {
		defer wg.Done()
		for {
			if ctx.Err() != nil {
				return
			}
			a, rep, err := gateway.Next(ctx)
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
			w.running.Add(1)
			w.runner.Run(drainCtx, a, rep)
			w.running.Add(-1)
		}
	}
	// An action step that waits lends its slot to one more loop (D-111).
	w.runner.Lend = func() func() {
		lctx, release := context.WithCancel(ctx)
		wg.Add(1)
		go loop(lctx)
		return release
	}
	for range max(w.cfg.Capacity, 1) {
		wg.Add(1)
		go loop(ctx)
	}
	<-ctx.Done()
	wg.Wait()
	w.logger.Info("worker stopped", "name", w.name)
	return nil
}
