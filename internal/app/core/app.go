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
	"sync"
	"syscall"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rendau/mobone/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	appCommon "github.com/rendau/spine/internal/app/common"
	configCore "github.com/rendau/spine/internal/config/core"
	"github.com/rendau/spine/internal/constant"
	domainApikeyRepoDbP "github.com/rendau/spine/internal/domain/apikey/repo/db"
	domainApikeyServiceP "github.com/rendau/spine/internal/domain/apikey/service"
	domainOauthRepoDbP "github.com/rendau/spine/internal/domain/oauth/repo/db"
	domainOauthServiceP "github.com/rendau/spine/internal/domain/oauth/service"
	domainSessionServiceP "github.com/rendau/spine/internal/domain/session/service"
	domainSvcRepoDbP "github.com/rendau/spine/internal/domain/svc/repo/db"
	domainSvcServiceP "github.com/rendau/spine/internal/domain/svc/service"
	domainUsrRepoDbP "github.com/rendau/spine/internal/domain/usr/repo/db"
	domainUsrServiceP "github.com/rendau/spine/internal/domain/usr/service"
	handlerGrpcP "github.com/rendau/spine/internal/handler/grpc"
	handlerMcpP "github.com/rendau/spine/internal/handler/mcp"
	serviceCacheServiceP "github.com/rendau/spine/internal/service/cache/service"
	serviceK8sServiceP "github.com/rendau/spine/internal/service/k8s/service"
	servicePrometheusServiceP "github.com/rendau/spine/internal/service/prometheus/service"
	serviceRouterhubServiceP "github.com/rendau/spine/internal/service/routerhub/service"
	serviceSnapshotServiceP "github.com/rendau/spine/internal/service/snapshot/service"
	usecaseApikeyP "github.com/rendau/spine/internal/usecase/apikey"
	usecaseK8ssvcP "github.com/rendau/spine/internal/usecase/k8ssvc"
	usecaseMonitoringP "github.com/rendau/spine/internal/usecase/monitoring"
	usecaseOauthP "github.com/rendau/spine/internal/usecase/oauth"
	usecaseRouterP "github.com/rendau/spine/internal/usecase/router"
	usecaseSnapshotP "github.com/rendau/spine/internal/usecase/snapshot"
	usecaseSvcP "github.com/rendau/spine/internal/usecase/svc"
	usecaseUsrP "github.com/rendau/spine/internal/usecase/usr"
	"github.com/rendau/spine/pkg/proto/spine_v1"
)

type App struct {
	globalTracerCloser io.Closer

	pgpool          *pgxpool.Pool
	cacheService    *serviceCacheServiceP.Service
	snapshotService *serviceSnapshotServiceP.Service
	oauthUsecase    *usecaseOauthP.Usecase

	grpcServer       *GrpcServer
	httpServer       *http.Server
	mcpServer        *http.Server
	systemHttpServer *http.Server

	wg        sync.WaitGroup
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
	if configCore.Conf.McpOAuthEnabled {
		if !configCore.Conf.McpEnabled {
			appCommon.ErrCheck(errors.New("MCP_ENABLED=true is required when MCP_OAUTH_ENABLED=true"), "config")
		}
		if configCore.Conf.McpPublicURL == "" || configCore.Conf.McpOAuthAdminURL == "" {
			appCommon.ErrCheck(errors.New("MCP_PUBLIC_URL and MCP_OAUTH_ADMIN_URL are required when MCP_OAUTH_ENABLED=true"), "config")
		}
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

	// cache (optional redis)
	var promCache servicePrometheusServiceP.CacheI
	if configCore.Conf.RedisAddr != "" {
		a.cacheService = serviceCacheServiceP.New(
			configCore.Conf.RedisAddr,
			configCore.Conf.RedisDB,
			configCore.Conf.RedisPassword,
		)
		promCache = a.cacheService
		slog.Info("redis cache enabled", "addr", configCore.Conf.RedisAddr, "db", configCore.Conf.RedisDB)
	}

	// monitoring (prometheus)
	promService := servicePrometheusServiceP.New(configCore.Conf.PrometheusUrl, promCache)
	monitoringUsecase := usecaseMonitoringP.New(promService, svcService, sessionService)
	monitoringHandler := handlerGrpcP.NewMonitoring(monitoringUsecase)

	// api key
	apiKeyRepo := domainApikeyRepoDbP.New(a.pgpool)
	apiKeyService := domainApikeyServiceP.New(apiKeyRepo)
	apiKeyUsecase := usecaseApikeyP.New(apiKeyService, usrService, sessionService)
	apiKeyHandler := handlerGrpcP.NewApiKey(apiKeyUsecase)

	// oauth
	oauthRepo := domainOauthRepoDbP.New(a.pgpool)
	oauthService := domainOauthServiceP.New(oauthRepo)
	a.oauthUsecase = usecaseOauthP.New(
		usecaseOauthP.Config{
			Enabled:      configCore.Conf.McpOAuthEnabled,
			Issuer:       configCore.Conf.McpPublicURL,
			AdminURL:     configCore.Conf.McpOAuthAdminURL,
			RedirectUris: configCore.Conf.McpOAuthRedirectURIs,
			AccessTTL:    configCore.Conf.McpOAuthAccessTTL,
			RefreshTTL:   configCore.Conf.McpOAuthRefreshTTL,
		},
		oauthService,
		domainOauthServiceP.NewClientCodec(configCore.Conf.JwtSecret),
		usrService,
		sessionService,
		mobone.NewTransactionManager(a.pgpool),
	)
	oauthHandler := handlerGrpcP.NewOAuth(a.oauthUsecase)

	// mcp server
	if configCore.Conf.McpEnabled {
		mcpHandler := handlerMcpP.New(
			sessionService,
			apiKeyUsecase,
			a.oauthUsecase,
			svcUsecase,
			k8sSvcUsecase,
			snapshotUsecase,
			routerUsecase,
			monitoringUsecase,
		)
		a.mcpServer = &http.Server{
			Addr:              ":" + configCore.Conf.McpPort,
			Handler:           mcpHandler.HTTPHandler(),
			ReadHeaderTimeout: 2 * time.Second,
			MaxHeaderBytes:    300 * 1024,
		}
	}

	// grpc server
	{
		a.grpcServer = NewGrpcServer("core", configCore.Conf.RouterToken, usrUsecase.ResolveSessionContext, func(server *grpc.Server) {
			spine_v1.RegisterUsrServiceServer(server, usrHandler)
			spine_v1.RegisterSvcServiceServer(server, svcHandler)
			spine_v1.RegisterK8SSvcServiceServer(server, k8sSvcHandler)
			spine_v1.RegisterSnapshotServiceServer(server, snapshotHandler)
			spine_v1.RegisterRouterServiceServer(server, routerHandler)
			spine_v1.RegisterMonitoringServiceServer(server, monitoringHandler)
			spine_v1.RegisterApiKeyServiceServer(server, apiKeyHandler)
			spine_v1.RegisterOAuthServiceServer(server, oauthHandler)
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
				spine_v1.RegisterApiKeyServiceHandler,
				spine_v1.RegisterOAuthServiceHandler,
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

	// oauth cleanup
	if configCore.Conf.McpOAuthEnabled && a.oauthUsecase != nil {
		a.wg.Go(func() {
			a.oauthUsecase.RunCleanup(a.ctx, time.Hour)
		})
	}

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

	// mcp server
	if a.mcpServer != nil {
		go func() {
			err := a.mcpServer.ListenAndServe()
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("mcp-http-server stopped", "error", err)
			}
		}()
		slog.Info("mcp-http-server started " + a.mcpServer.Addr)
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

	// mcp server
	if a.mcpServer != nil {
		ctx, ctxCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ctxCancel()

		if err := a.mcpServer.Shutdown(ctx); err != nil {
			slog.Error("mcp-http-server shutdown error", "error", err)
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
	a.wg.Wait()
}

func (a *App) Exit() {
	slog.Info("Exit")

	if a.globalTracerCloser != nil {
		_ = a.globalTracerCloser.Close()
	}

	if a.cacheService != nil {
		_ = a.cacheService.Close()
	}

	if a.pgpool != nil {
		a.pgpool.Close()
	}

	os.Exit(a.exitCode)
}
