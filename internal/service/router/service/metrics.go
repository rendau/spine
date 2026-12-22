package service

import (
	"github.com/prometheus/client_golang/prometheus"
)

type routerMetrics struct {
	requestTotal     *prometheus.CounterVec
	upstreamTTFB     *prometheus.HistogramVec
	upstreamDuration *prometheus.HistogramVec
	proxyOverhead    *prometheus.HistogramVec
	activeRequests   *prometheus.GaugeVec
	snapshotVersion  prometheus.Gauge
}

func newRouterMetrics(reg prometheus.Registerer) *routerMetrics {
	m := &routerMetrics{
		requestTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spine_request_total",
			Help: "Total number of requests proxied by spine-sync-router.",
		}, []string{"protocol", "caller", "target", "method", "status", "code"}),

		upstreamTTFB: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "spine_upstream_ttfb_seconds",
			Help: "Pure upstream service time-to-first-byte (TTFB) in seconds.",
			Buckets: []float64{
				0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10,
			},
		}, []string{"protocol", "caller", "target", "method"}),

		upstreamDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "spine_upstream_duration_seconds",
			Help: "Pure upstream service response duration in seconds.",
			Buckets: []float64{
				0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10,
			},
		}, []string{"protocol", "caller", "target", "method"}),

		proxyOverhead: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "spine_proxy_overhead_seconds",
			Help: "Spine sync router own processing overhead in seconds (total - upstream).",
			Buckets: []float64{
				0.00005, 0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05,
			},
		}, []string{"protocol"}),

		activeRequests: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "spine_active_requests",
			Help: "Current number of in-flight requests.",
		}, []string{"protocol", "target"}),

		snapshotVersion: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "spine_snapshot_version",
			Help: "Currently applied snapshot version.",
		}),
	}

	if reg != nil {
		reg.MustRegister(
			m.requestTotal,
			m.upstreamTTFB,
			m.upstreamDuration,
			m.proxyOverhead,
			m.activeRequests,
			m.snapshotVersion,
		)
	}

	return m
}
