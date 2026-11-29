package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/obs"
)

func testConfig(t *testing.T) config.Server {
	cfg := config.DefaultServer()
	cfg.DataDir = t.TempDir()
	cfg.HTTP.Listen = "127.0.0.1:0"
	return cfg
}

func start(t *testing.T, cfg config.Server) (*Server, func()) {
	t.Helper()
	srv, err := New(context.Background(), cfg, slog.New(slog.DiscardHandler), obs.NewRegistry("test"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	return srv, func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not shut down")
		}
	}
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestServerEndpoints(t *testing.T) {
	srv, stop := start(t, testConfig(t))
	defer stop()
	base := "http://" + srv.HTTPAddr()

	if code, body := get(t, base+"/healthz"); code != 200 || !strings.Contains(body, `"ok"`) {
		t.Errorf("/healthz = %d %s", code, body)
	}
	if code, body := get(t, base+"/readyz"); code != 200 || !strings.Contains(body, `"migrations":"ok"`) {
		t.Errorf("/readyz = %d %s", code, body)
	}
	if code, body := get(t, base+"/metrics"); code != 200 || !strings.Contains(body, "command_control_build_info") {
		t.Errorf("/metrics = %d", code)
	}
	if code, _ := get(t, base+"/nope"); code != 404 {
		t.Errorf("/nope = %d", code)
	}
}

func TestSeparateMetricsListener(t *testing.T) {
	cfg := testConfig(t)
	cfg.Metrics.Listen = "127.0.0.1:0"
	srv, stop := start(t, cfg)
	defer stop()

	if srv.MetricsAddr() == "" {
		t.Fatal("MetricsAddr empty")
	}
	if code, _ := get(t, "http://"+srv.MetricsAddr()+"/metrics"); code != 200 {
		t.Errorf("metrics listener /metrics = %d", code)
	}
	if code, _ := get(t, "http://"+srv.HTTPAddr()+"/metrics"); code != 404 {
		t.Errorf("main listener /metrics = %d, want 404", code)
	}
}

func TestPendingMigrationsWithoutAutoMigrate(t *testing.T) {
	cfg := testConfig(t)
	cfg.Database.AutoMigrate = false
	_, err := New(context.Background(), cfg, slog.New(slog.DiscardHandler), obs.NewRegistry("test"))
	if err == nil || !strings.Contains(err.Error(), "pending migrations") {
		t.Fatalf("err = %v, want pending migrations error", err)
	}

	// After an auto-migrating start, a non-migrating start succeeds.
	cfg.Database.AutoMigrate = true
	_, stop := start(t, cfg)
	stop()
	cfg.Database.AutoMigrate = false
	_, stop = start(t, cfg)
	stop()
}
