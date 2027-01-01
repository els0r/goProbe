package server

import (
	"net/http"
	"net/http/pprof"

	"github.com/els0r/telemetry/metrics"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	metricsRoute   = "/metrics"
	profilingRoute = "/debug/pprof/"
)

// registerObservability installs the request metrics on the API router and serves the enabled
// observability routes: on a listener of their own if an observability address is set, on the
// API router otherwise
func (server *DefaultServer) registerObservability() {
	var metricsHandler http.Handler
	if server.metrics {
		buckets := prometheus.DefBuckets
		if len(server.requestDurationBuckets) > 0 {
			buckets = server.requestDurationBuckets
		}
		p := metrics.NewPrometheus(server.serviceName, "api", server.metricsRegistry).
			WithRequestDurationBuckets(buckets)
		p.RegisterMetrics()
		server.router.Use(p.GinHandlerFunc())
		metricsHandler = p.MetricsHandler()
	}

	handler := newObservabilityHandler(metricsHandler, server.profiling)
	if server.observabilityAddr != "" {
		server.endpoints = append(server.endpoints, newEndpoint("observability", server.observabilityAddr, handler))
		return
	}

	if server.metrics {
		server.router.GET(metricsRoute, gin.WrapH(handler))
	}
	if server.profiling {
		server.router.Any(profilingRoute+"*path", gin.WrapH(handler))
	}
}

// newObservabilityHandler returns the handler of the observability routes: /metrics if
// metricsHandler is set and /debug/pprof if profiling is enabled. Other paths are not found
func newObservabilityHandler(metricsHandler http.Handler, profiling bool) http.Handler {
	mux := http.NewServeMux()
	if metricsHandler != nil {
		mux.Handle(http.MethodGet+" "+metricsRoute, metricsHandler)
	}
	if profiling {
		// Index also serves the named profiles, e.g. /debug/pprof/heap
		mux.HandleFunc(profilingRoute, pprof.Index)
		mux.HandleFunc(profilingRoute+"cmdline", pprof.Cmdline)
		mux.HandleFunc(profilingRoute+"profile", pprof.Profile)
		mux.HandleFunc(profilingRoute+"symbol", pprof.Symbol)
		mux.HandleFunc(profilingRoute+"trace", pprof.Trace)
	}
	return mux
}
