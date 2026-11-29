// Package obs holds the observability plumbing shared by every run mode:
// structured logging (OBS-3), Prometheus metrics (OBS-1) and health checks (OBS-2).
package obs

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/samkirsch10/command-control/internal/config"
)

// NewLogger builds the process logger from the log config.
func NewLogger(cfg config.Log, w io.Writer) (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToLower(cfg.Level))); err != nil {
		return nil, fmt.Errorf("log level: %w", err)
	}
	opts := &slog.HandlerOptions{Level: level}
	switch cfg.Format {
	case "json":
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	case "text":
		return slog.New(slog.NewTextHandler(w, opts)), nil
	default:
		return nil, fmt.Errorf("log format must be json or text, got %q", cfg.Format)
	}
}
