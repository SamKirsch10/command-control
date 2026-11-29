package obs

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/samkirsch10/command-control/internal/buildinfo"
)

// MetricsNamespace prefixes every application metric (command_control_*).
const MetricsNamespace = "command_control"

// NewRegistry returns a registry with Go runtime, process and build info
// collectors. Each process uses its own registry rather than the global one.
func NewRegistry(mode string) *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	bi := buildinfo.Get()
	build := prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: MetricsNamespace,
		Name:      "build_info",
		Help:      "Build information about the running binary; always 1.",
		ConstLabels: prometheus.Labels{
			"version":    bi.Version,
			"commit":     bi.Commit,
			"go_version": bi.GoVersion,
			"mode":       mode,
		},
	})
	build.Set(1)
	reg.MustRegister(build)
	return reg
}

// MetricsHandler serves reg in the Prometheus exposition format.
func MetricsHandler(reg *prometheus.Registry) http.Handler {
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})
}
