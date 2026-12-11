package core

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	configCore "github.com/rendau/spine/internal/config/core"
	"github.com/rendau/spine/internal/infra/metrics"
)

func SystemHttpServerCreate() *http.Server {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthcheck", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/livez", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	docFS := http.StripPrefix("/docs/", http.FileServer(http.Dir("./docs")))
	mux.Handle("/docs/", docFS)

	mux.Handle("/metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))

	port := configCore.Conf.SystemPort
	if port == "" {
		port = "3003"
	}

	return &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       time.Minute,
		MaxHeaderBytes:    300 * 1024,
	}
}
