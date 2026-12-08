package app

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rendau/spine/internal/infra/metrics"
)

var (
	metricRequestCounter   *prometheus.CounterVec
	metricResponseDuration *prometheus.HistogramVec
)

func init() {
	metricRequestCounter = metrics.Factory.NewCounterVec(prometheus.CounterOpts{
		Name: "request_total",
	}, []string{
		"protocol",
		"method",
		"status",
		"code", // ok или errs.Code: сбой (errs.IsFailure) отличается от отказа по делу
	})

	metricResponseDuration = metrics.Factory.NewHistogramVec(prometheus.HistogramOpts{
		Name: "response_duration_seconds",
		Buckets: []float64{
			0.005,
			0.02,
			0.1,
			0.5,
			2,
		},
	}, []string{
		"protocol",
		"method",
	})
}
