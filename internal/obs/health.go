package obs

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// CheckFunc reports whether a dependency is usable.
type CheckFunc func(ctx context.Context) error

// Health serves /healthz (liveness) and /readyz (readiness, OBS-2).
type Health struct {
	timeout      time.Duration
	shuttingDown atomic.Bool

	mu     sync.RWMutex
	names  []string
	checks map[string]CheckFunc
}

// NewHealth returns a Health whose readiness checks each get timeout to run.
func NewHealth(timeout time.Duration) *Health {
	return &Health{timeout: timeout, checks: map[string]CheckFunc{}}
}

// AddCheck registers a named readiness check.
func (h *Health) AddCheck(name string, fn CheckFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.checks[name]; !exists {
		h.names = append(h.names, name)
	}
	h.checks[name] = fn
}

// SetShuttingDown makes /readyz fail so load balancers stop routing new
// requests while in-flight ones drain.
func (h *Health) SetShuttingDown() { h.shuttingDown.Store(true) }

type healthResponse struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks,omitempty"`
}

// LiveHandler reports that the process is up. It never checks dependencies,
// so a database outage doesn't get the process restarted.
func (h *Health) LiveHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeHealth(w, http.StatusOK, healthResponse{Status: "ok"})
	})
}

// ReadyHandler runs every check concurrently and returns 503 if any fails.
func (h *Health) ReadyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.shuttingDown.Load() {
			writeHealth(w, http.StatusServiceUnavailable, healthResponse{Status: "shutting_down"})
			return
		}
		h.mu.RLock()
		names := append([]string(nil), h.names...)
		checks := make(map[string]CheckFunc, len(h.checks))
		for k, v := range h.checks {
			checks[k] = v
		}
		h.mu.RUnlock()

		ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
		defer cancel()

		results := make([]error, len(names))
		var wg sync.WaitGroup
		for i, name := range names {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i] = checks[name](ctx)
			}()
		}
		wg.Wait()

		resp := healthResponse{Status: "ok", Checks: map[string]string{}}
		code := http.StatusOK
		for i, name := range names {
			if results[i] != nil {
				resp.Checks[name] = results[i].Error()
				resp.Status = "unavailable"
				code = http.StatusServiceUnavailable
			} else {
				resp.Checks[name] = "ok"
			}
		}
		writeHealth(w, code, resp)
	})
}

func writeHealth(w http.ResponseWriter, code int, resp healthResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}
