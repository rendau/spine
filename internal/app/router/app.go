package router

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	appCommon "github.com/rendau/spine/internal/app/common"
	configRouter "github.com/rendau/spine/internal/config/router"
	"github.com/rendau/spine/internal/constant"
	"github.com/rendau/spine/internal/infra/metrics"
	serviceK8sServiceP "github.com/rendau/spine/internal/service/k8s/service"
	serviceRouterServiceP "github.com/rendau/spine/internal/service/router/service"
)

type App struct {
	k8sSvc           *serviceK8sServiceP.Service
	routerSvc        *serviceRouterServiceP.Service
	systemHttpServer *http.Server

	ctx       context.Context
	ctxCancel context.CancelFunc

	exitCode int
}

func (a *App) Init() {
	var err error

	a.ctx, a.ctxCancel = context.WithCancel(context.Background())

	// logger
	appCommon.InitLogger(configRouter.Conf.Debug, configRouter.Conf.LogLevel)

	// k8s discovery
	a.k8sSvc = serviceK8sServiceP.New(serviceK8sServiceP.Config{
		Mode:           configRouter.Conf.K8sMode,
		KubeConfigPath: configRouter.Conf.KubeConfig,
		WatchDataPlane: true,
	})

	// router service
	{
		var reg prometheus.Registerer
		if configRouter.Conf.WithMetrics {
			reg = metrics.Registry
		}

		extraAddr := ""
		if configRouter.Conf.ExtraProxyPort != "" {
			extraAddr = ":" + configRouter.Conf.ExtraProxyPort
		}

		var disc serviceRouterServiceP.DiscoveryI
		if a.k8sSvc.IsAvailable() {
			disc = a.k8sSvc
		}

		a.routerSvc, err = serviceRouterServiceP.New(serviceRouterServiceP.Config{
			ProxyAddr:         ":" + configRouter.Conf.ProxyPort,
			ExtraProxyAddr:    extraAddr,
			SpineDomain:       configRouter.Conf.SpineDomain,
			CoreGrpcAddress:   configRouter.Conf.CoreGrpcAddress,
			RouterToken:       configRouter.Conf.RouterToken,
			RouterId:          configRouter.Conf.RouterId,
			PodIp:             configRouter.Conf.PodIp,
			SnapshotCachePath: configRouter.Conf.SnapshotCachePath,
			MaxConnectionAge:  configRouter.Conf.MaxConnectionAge,
			ShutdownTimeout:   configRouter.Conf.ShutdownTimeout,
			QuarantineTTL:     configRouter.Conf.QuarantineTTL,
		}, disc, reg)
		appCommon.ErrCheck(err, "routerSvc.New")
	}

	// system http server
	{
		mux := http.NewServeMux()
		mux.HandleFunc("/healthcheck", func(w http.ResponseWriter, _ *http.Request) {
			if a.routerSvc == nil || !a.routerSvc.IsReady() {
				http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		})
		mux.HandleFunc("/livez", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		if configRouter.Conf.WithMetrics {
			mux.Handle("/metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
		}
		port := configRouter.Conf.SystemPort
		if port == "" {
			port = "3003"
		}
		a.systemHttpServer = &http.Server{
			Addr:              ":" + port,
			Handler:           mux,
			ReadHeaderTimeout: 2 * time.Second,
			ReadTimeout:       time.Minute,
			MaxHeaderBytes:    300 * 1024,
		}
	}
}

func (a *App) PreStartHook() {
	slog.Info("PreStartHook")
}

func (a *App) Start() {
	slog.Info("Starting spine-sync-router", "version", constant.Version, "commit", constant.Commit, "built_at", constant.BuiltAt)

	// k8s discovery
	a.k8sSvc.Start(a.ctx)

	// router service
	{
		err := a.routerSvc.Start()
		appCommon.ErrCheck(err, "routerSvc.Start")
	}

	// system http server
	{
		go func() {
			err := a.systemHttpServer.ListenAndServe()
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("system-http-server stopped", "error", err)
			}
		}()
		slog.Info("system-http-server started " + a.systemHttpServer.Addr)
	}
}

func (a *App) Listen() {
	signalCtx, signalCtxCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer signalCtxCancel()

	<-signalCtx.Done()
}

func (a *App) Stop() {
	slog.Info("Shutting down spine-sync-router (phase 1: readiness drain)...", "drain_delay", configRouter.Conf.DrainDelay)

	// Фаза 1: переключаем readiness (/healthcheck) в 503, но продолжаем принимать трафик в течение drain_delay
	a.routerSvc.BeginDrain()
	if configRouter.Conf.DrainDelay > 0 {
		time.Sleep(configRouter.Conf.DrainDelay)
	}

	slog.Info("Shutting down spine-sync-router (phase 2: graceful connection drain)...")
	a.ctxCancel()

	// router service
	if err := a.routerSvc.Stop(configRouter.Conf.ShutdownTimeout); err != nil {
		slog.Error("routerSvc stop error", "error", err)
		a.exitCode = 1
	}

	// system http server
	{
		ctx, ctxCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer ctxCancel()

		if err := a.systemHttpServer.Shutdown(ctx); err != nil {
			slog.Error("system-http-server shutdown error", "error", err)
			a.exitCode = 1
		}
	}
}

func (a *App) WaitJobs() {
	slog.Info("waiting jobs")
	a.k8sSvc.Wait()
}

func (a *App) Exit() {
	slog.Info("Exit")
	os.Exit(a.exitCode)
}
