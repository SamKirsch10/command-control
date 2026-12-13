package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/config"
)

func TestReadyHandler(t *testing.T) {
	h := NewHealth(time.Second)
	h.AddCheck("database", func(context.Context) error { return nil })

	get := func() (int, healthResponse) {
		rec := httptest.NewRecorder()
		h.ReadyHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		var resp healthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return rec.Code, resp
	}

	if code, resp := get(); code != http.StatusOK || resp.Checks["database"] != "ok" {
		t.Fatalf("healthy: %d %+v", code, resp)
	}

	h.AddCheck("migrations", func(context.Context) error { return errors.New("2 pending") })
	if code, resp := get(); code != http.StatusServiceUnavailable || resp.Checks["migrations"] != "2 pending" {
		t.Fatalf("failing check: %d %+v", code, resp)
	}

	h.SetShuttingDown()
	if code, resp := get(); code != http.StatusServiceUnavailable || resp.Status != "shutting_down" {
		t.Fatalf("shutting down: %d %+v", code, resp)
	}
}

func TestReadyHandlerTimeout(t *testing.T) {
	h := NewHealth(20 * time.Millisecond)
	h.AddCheck("slow", func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	rec := httptest.NewRecorder()
	h.ReadyHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestNewLogger(t *testing.T) {
	var buf bytes.Buffer
	l, err := NewLogger(config.Log{Level: "WARN", Format: "json"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("hidden")
	l.Warn("shown", "k", "v")
	if out := buf.String(); strings.Contains(out, "hidden") || !strings.Contains(out, `"k":"v"`) {
		t.Fatalf("unexpected output %q", out)
	}
	if _, err := NewLogger(config.Log{Level: "info", Format: "xml"}, &buf); err == nil {
		t.Fatal("expected format error")
	}
}

func TestMetricsHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	MetricsHandler(NewRegistry("test")).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `command_control_build_info{`) || !strings.Contains(body, `mode="test"`) {
		t.Fatalf("build_info missing:\n%s", body)
	}
	if !strings.Contains(body, "go_goroutines") {
		t.Fatal("go collector missing")
	}
}

func TestServeShutdownSignalClosesLongLivedHandlers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	srv := NewHTTPServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(started)
		select {
		case <-ShuttingDown(r.Context()):
		case <-r.Context().Done():
		}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, srv, ln, "", "") }()

	resp, err := http.Get("http://" + ln.Addr().String() + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	<-started
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not shut down promptly with open stream")
	}
}
