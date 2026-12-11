package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	appCommon "github.com/rendau/spine/internal/app/common"
	configCore "github.com/rendau/spine/internal/config/core"
	"github.com/rendau/spine/internal/constant"
	domainSessionServiceP "github.com/rendau/spine/internal/domain/session/service"
	domainSvcRepoDbP "github.com/rendau/spine/internal/domain/svc/repo/db"
	domainSvcServiceP "github.com/rendau/spine/internal/domain/svc/service"
	domainUsrRepoDbP "github.com/rendau/spine/internal/domain/usr/repo/db"
	domainUsrServiceP "github.com/rendau/spine/internal/domain/usr/service"
	handlerGrpcP "github.com/rendau/spine/internal/handler/grpc"
	serviceK8sServiceP "github.com/rendau/spine/internal/service/k8s/service"
	servicePrometheusServiceP "github.com/rendau/spine/internal/service/prometheus/service"
	serviceRouterhubServiceP "github.com/rendau/spine/internal/service/routerhub/service"
	serviceSnapshotServiceP "github.com/rendau/spine/internal/service/snapshot/service"
	usecaseK8ssvcP "github.com/rendau/spine/internal/usecase/k8ssvc"
	usecaseMonitoringP "github.com/rendau/spine/internal/usecase/monitoring"
	usecaseRouterP "github.com/rendau/spine/internal/usecase/router"
	usecaseSnapshotP "github.com/rendau/spine/internal/usecase/snapshot"
	usecaseSvcP "github.com/rendau/spine/internal/usecase/svc"
	usecaseUsrP "github.com/rendau/spine/internal/usecase/usr"
	"github.com/rendau/spine/pkg/proto/spine_v1"
)

type App struct {
	globalTracerCloser io.Closer

	pgpool          *pgxpool.Pool
	snapshotService *serviceSnapshotServiceP.Service

	grpcServer       *GrpcServer
	httpServer       *http.Server
	systemHttpServer *http.Server

	ctx       context.Context
	ctxCancel context.CancelFunc

	exitCode int
}

func (a *App) Init() {
	var err error

	a.ctx, a.ctxCancel = context.WithCancel(context.Background())

	// logger
	appCommon.InitLogger(configCore.Conf.Debug, configCore.Conf.LogLevel)

	if configCore.Conf.JwtSecret == "" {
		appCommon.ErrCheck(errors.New("JWT_SECRET is required"), "config")
	}
	if configCore.Conf.PgDsn == "" {
		appCommon.ErrCheck(errors.New("PG_DSN is required"), "config")
	}

	// globalTracer
	{
		if configCore.Conf.WithTracing && configCore.Conf.JaegerAddress != "" {
			slog.Info("tracing enabled")
			_, a.globalTracerCloser, err = tracerInitGlobal(configCore.Conf.JaegerAddress, constant.ServiceName+"-core")
			appCommon.ErrCheck(err, "tracerInitGlobal")
		}
	}

	// pgpool
	a.pgpool, err = initPgPool(configCore.Conf.PgDsn)
	appCommon.ErrCheck(err, "pgpool init")

	// migrations
	{
		runMigrations()
		slog.Info("PG-migrations have been successfully applied")
	}

	// session
	sessionService := domainSessionServiceP.New(configCore.Conf.JwtSecret)

	// usr
	usrRepo := domainUsrRepoDbP.New(a.pgpool)
	usrService := domainUsrServiceP.New(usrRepo)
	usrUsecase := usecaseUsrP.New(usrService, sessionService)
	usrHandler := handlerGrpcP.NewUsr(usrUsecase)

	// svc & snapshot
	svcRepo := domainSvcRepoDbP.New(a.pgpool)
	svcService := domainSvcServiceP.New(svcRepo)
	a.snapshotService = serviceSnapshotServiceP.New(svcService)
	svcUsecase := usecaseSvcP.New(svcService, sessionService, a.snapshotService, configCore.Conf.SpineDomain)
	svcHandler := handlerGrpcP.NewSvc(svcUsecase)

	// snapshot api
	snapshotUsecase := usecaseSnapshotP.New(a.snapshotService, configCore.Conf.SpineDomain)
	snapshotHandler := handlerGrpcP.NewSnapshot(snapshotUsecase)

	// k8s discovery (control-plane list services)
	k8sService := serviceK8sServiceP.New(serviceK8sServiceP.Config{
		Mode:           configCore.Conf.K8sMode,
		KubeConfigPath: configCore.Conf.KubeConfig,
		WatchDataPlane: false,
	})
	k8sSvcUsecase := usecaseK8ssvcP.New(k8sService, svcService, sessionService)
	k8sSvcHandler := handlerGrpcP.NewK8sSvc(k8sSvcUsecase)

	// router hub
	routerHubService := serviceRouterhubServiceP.New()
	routerUsecase := usecaseRouterP.New(routerHubService, a.snapshotService, sessionService)
	routerHandler := handlerGrpcP.NewRouter(routerUsecase)

	// monitoring (prometheus)
	promService := servicePrometheusServiceP.New(configCore.Conf.PrometheusUrl)
	monitoringUsecase := usecaseMonitoringP.New(promService, sessionService)
	monitoringHandler := handlerGrpcP.NewMonitoring(monitoringUsecase)

	// grpc server
	{
		a.grpcServer = NewGrpcServer("core", configCore.Conf.RouterToken, usrUsecase.ResolveSessionContext, func(server *grpc.Server) {
			spine_v1.RegisterUsrServiceServer(server, usrHandler)
			spine_v1.RegisterSvcServiceServer(server, svcHandler)
			spine_v1.RegisterK8SSvcServiceServer(server, k8sSvcHandler)
			spine_v1.RegisterSnapshotServiceServer(server, snapshotHandler)
			spine_v1.RegisterRouterServiceServer(server, routerHandler)
			spine_v1.RegisterMonitoringServiceServer(server, monitoringHandler)
		})
	}

	// http-gw server
	{
		var handler http.Handler

		handler, err = GrpcGatewayCreateHandler(func(mux *runtime.ServeMux) error {
			opts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}

			var conn *grpc.ClientConn
			conn, err = grpc.NewClient("localhost:"+configCore.Conf.GrpcPort, opts...)
			appCommon.ErrCheck(err, "grpc.Dial")

			handlers := []func(context.Context, *runtime.ServeMux, *grpc.ClientConn) error{
				spine_v1.RegisterUsrServiceHandler,
				spine_v1.RegisterSvcServiceHandler,
				spine_v1.RegisterK8SSvcServiceHandler,
				spine_v1.RegisterSnapshotServiceHandler,
				spine_v1.RegisterRouterServiceHandler,
				spine_v1.RegisterMonitoringServiceHandler,
			}
			for _, h := range handlers {
				err = h(context.Background(), mux, conn)
				if err != nil {
					return fmt.Errorf("grpc-gateway: register grpc-handler: %w", err)
				}
			}

			return nil
		})
		appCommon.ErrCheck(err, "grpcGatewayCreateHandler")

		handler, err = WebHandlerWrap(AuthCookieMiddleware(handler))
		appCommon.ErrCheck(err, "WebHandlerWrap")

		a.httpServer = &http.Server{
			Addr:              ":" + configCore.Conf.HttpPort,
			Handler:           handler,
			ReadHeaderTimeout: 2 * time.Second,
			ReadTimeout:       time.Minute,
			MaxHeaderBytes:    300 * 1024,
		}
	}

	// system http server
	{
		a.systemHttpServer = SystemHttpServerCreate()
	}
}

func (a *App) PreStartHook() {
	slog.Info("PreStartHook")
	if _, err := a.snapshotService.Rebuild(a.ctx); err != nil {
		appCommon.ErrCheck(err, "initial snapshot rebuild")
	}
}

func (a *App) Start() {
	slog.Info("Starting spine-core", "version", constant.Version, "commit", constant.Commit, "built_at", constant.BuiltAt)

	// grpc server
	{
		err := a.grpcServer.Start()
		appCommon.ErrCheck(err, "grpcServer.Start")
	}

	// http-gw server
	{
		go func() {
			err := a.httpServer.ListenAndServe()
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("http-server stopped", "error", err)
			}
		}()
		slog.Info("http-server started " + a.httpServer.Addr)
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
	slog.Info("Shutting down spine-core...")

	a.ctxCancel()

	// http-gw server
	{
		ctx, ctxCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ctxCancel()

		if err := a.httpServer.Shutdown(ctx); err != nil {
			slog.Error("http-server shutdown error", "error", err)
			a.exitCode = 1
		}
	}

	// system http server
	{
		ctx, ctxCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ctxCancel()

		if err := a.systemHttpServer.Shutdown(ctx); err != nil {
			slog.Error("system-http-server shutdown error", "error", err)
			a.exitCode = 1
		}
	}

	// grpc server
	a.grpcServer.Stop()
}

func (a *App) WaitJobs() {
	slog.Info("waiting jobs")
}

func (a *App) Exit() {
	slog.Info("Exit")

	if a.globalTracerCloser != nil {
		_ = a.globalTracerCloser.Close()
	}

	if a.pgpool != nil {
		a.pgpool.Close()
	}

	os.Exit(a.exitCode)
}
