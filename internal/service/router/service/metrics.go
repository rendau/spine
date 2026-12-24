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
			Name:                           "spine_upstream_ttfb_seconds",
			Help:                           "Pure upstream service time-to-first-byte (TTFB) in seconds.",
			NativeHistogramBucketFactor:    1.1,
			NativeHistogramMaxBucketNumber: 160,
			NativeHistogramZeroThreshold:   0.0001,
		}, []string{"protocol", "caller", "target", "method"}),

		upstreamDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:                           "spine_upstream_duration_seconds",
			Help:                           "Pure upstream service response duration in seconds.",
			NativeHistogramBucketFactor:    1.1,
			NativeHistogramMaxBucketNumber: 160,
			NativeHistogramZeroThreshold:   0.0001,
		}, []string{"protocol", "caller", "target", "method"}),

		proxyOverhead: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:                           "spine_proxy_overhead_seconds",
			Help:                           "Spine sync router own processing overhead in seconds (total - upstream).",
			NativeHistogramBucketFactor:    1.1,
			NativeHistogramMaxBucketNumber: 160,
			NativeHistogramZeroThreshold:   0.00001,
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
