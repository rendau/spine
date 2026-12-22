package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	appCore "github.com/rendau/spine/internal/app/core"
	domainSessionServiceP "github.com/rendau/spine/internal/domain/session/service"
	domainSvcRepoDbP "github.com/rendau/spine/internal/domain/svc/repo/db"
	domainSvcServiceP "github.com/rendau/spine/internal/domain/svc/service"
	domainUsrRepoDbP "github.com/rendau/spine/internal/domain/usr/repo/db"
	domainUsrServiceP "github.com/rendau/spine/internal/domain/usr/service"
	handlerGrpcP "github.com/rendau/spine/internal/handler/grpc"
	serviceK8sServiceP "github.com/rendau/spine/internal/service/k8s/service"
	servicePrometheusServiceP "github.com/rendau/spine/internal/service/prometheus/service"
	serviceRouterServiceP "github.com/rendau/spine/internal/service/router/service"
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

func TestCoreAndRouterEndToEnd(t *testing.T) {
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN is not set; skipping postgres integration test")
	}

	ctx := context.Background()
	migDir, err := filepath.Abs("../../../migrations")
	require.NoError(t, err)

	mig, err := migrate.New("file://"+migDir, dsn)
	require.NoError(t, err)
	_ = mig.Down()
	require.NoError(t, mig.Up())
	_, _ = mig.Close()

	pool, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	defer pool.Close()

	// Поднимаем целевой HTTP сервис (upstream), куда должен проксировать spine-sync-router
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"upstream":"ok","path":"` + r.URL.Path + `"}`))
	}))
	defer upstreamSrv.Close()
	_, upPortStr, err := net.SplitHostPort(strings.TrimPrefix(upstreamSrv.URL, "http://"))
	require.NoError(t, err)
	upPort, err := strconv.Atoi(upPortStr)
	require.NoError(t, err)

	// Мок k8s API для GET /api/k8s-svc
	k8sMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"metadata": {"resourceVersion": "10"},
			"items": [
				{
					"metadata": {"name": "billing", "namespace": "prod"},
					"spec": {"type": "ClusterIP", "ports": [
						{"name": "http", "port": 80, "protocol": "TCP"},
						{"name": "grpc", "port": 5050, "protocol": "TCP", "appProtocol": "grpc"}
					]}
				}
			]
		}`))
	}))
	defer k8sMock.Close()

	// Мок Prometheus API для GET /api/monitoring/topology
	promMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(q, "spine_request_total") && !strings.Contains(q, `status="error"`) {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"checkout","target":"billing","protocol":"http"},"value":[1700000000,"14.5"]}
			]}}`))
			return
		}
		if strings.Contains(q, "spine_upstream_ttfb_seconds_bucket") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"checkout","target":"billing","protocol":"http","le":"0.01"},"value":[1700000000,"9.5"]},
				{"metric":{"caller":"checkout","target":"billing","protocol":"http","le":"0.05"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"billing","protocol":"http","le":"+Inf"},"value":[1700000000,"10"]}
			]}}`))
			return
		}
		if strings.Contains(q, "spine_upstream_duration_seconds_bucket") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"checkout","target":"billing","protocol":"http","le":"0.25"},"value":[1700000000,"9.5"]},
				{"metric":{"caller":"checkout","target":"billing","protocol":"http","le":"0.5"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"billing","protocol":"http","le":"+Inf"},"value":[1700000000,"10"]}
			]}}`))
			return
		}
		if strings.Contains(q, "spine_proxy_overhead_seconds_bucket") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"le":"0.00021"},"value":[1700000000,"9.5"]},
				{"metric":{"le":"0.0005"},"value":[1700000000,"10"]},
				{"metric":{"le":"+Inf"},"value":[1700000000,"10"]}
			]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer promMock.Close()

	// Сборка core (gRPC + HTTP-gateway) на свободных портах
	sessionSvc := domainSessionServiceP.New("test-jwt-secret-spine")
	usrRepo := domainUsrRepoDbP.New(pool)
	usrSvc := domainUsrServiceP.New(usrRepo)
	usrUC := usecaseUsrP.New(usrSvc, sessionSvc)

	svcRepo := domainSvcRepoDbP.New(pool)
	svcSvc := domainSvcServiceP.New(svcRepo)
	snapPub := serviceSnapshotServiceP.New(svcSvc)
	_, err = snapPub.Rebuild(ctx)
	require.NoError(t, err)

	svcUC := usecaseSvcP.New(svcSvc, sessionSvc, snapPub, "spine.dev.local")
	snapUC := usecaseSnapshotP.New(snapPub, "spine.dev.local")

	k8sDisc := serviceK8sServiceP.New(serviceK8sServiceP.Config{
		Mode:           "auto",
		WatchDataPlane: false,
		APIServerURL:   k8sMock.URL,
	})
	k8sSvcUC := usecaseK8ssvcP.New(k8sDisc, svcSvc, sessionSvc)

	routerHub := serviceRouterhubServiceP.New()
	routerUC := usecaseRouterP.New(routerHub, snapPub, sessionSvc)

	promSvc := servicePrometheusServiceP.New(promMock.URL, nil)
	monUC := usecaseMonitoringP.New(promSvc, svcSvc, sessionSvc)

	const routerSecret = "router-shared-secret"
	grpcSrv := appCore.NewGrpcServer("test-core", routerSecret, usrUC.ResolveSessionContext, func(server *grpc.Server) {
		spine_v1.RegisterUsrServiceServer(server, handlerGrpcP.NewUsr(usrUC))
		spine_v1.RegisterSvcServiceServer(server, handlerGrpcP.NewSvc(svcUC))
		spine_v1.RegisterK8SSvcServiceServer(server, handlerGrpcP.NewK8sSvc(k8sSvcUC))
		spine_v1.RegisterSnapshotServiceServer(server, handlerGrpcP.NewSnapshot(snapUC))
		spine_v1.RegisterRouterServiceServer(server, handlerGrpcP.NewRouter(routerUC))
		spine_v1.RegisterMonitoringServiceServer(server, handlerGrpcP.NewMonitoring(monUC))
	})

	grpcLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer grpcLis.Close()

	// Стартуем gRPC напрямую через внутренний сервер, или через httptest gateway:
	// в NewGrpcServer поле server приватное, поэтому выделим порт через configCore.Conf.GrpcPort
	_ = grpcSrv
	_ = grpcLis
	// Настроим порт через configCore для честной проверки полного стека NewGrpcServer.Start()!
	freeLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	_, freeGrpcPort, err := net.SplitHostPort(freeLis.Addr().String())
	require.NoError(t, err)
	_ = freeLis.Close()

	setConfGrpcPort(t, freeGrpcPort)
	realGrpcSrv := appCore.NewGrpcServer("test-core", routerSecret, usrUC.ResolveSessionContext, func(server *grpc.Server) {
		spine_v1.RegisterUsrServiceServer(server, handlerGrpcP.NewUsr(usrUC))
		spine_v1.RegisterSvcServiceServer(server, handlerGrpcP.NewSvc(svcUC))
		spine_v1.RegisterK8SSvcServiceServer(server, handlerGrpcP.NewK8sSvc(k8sSvcUC))
		spine_v1.RegisterSnapshotServiceServer(server, handlerGrpcP.NewSnapshot(snapUC))
		spine_v1.RegisterRouterServiceServer(server, handlerGrpcP.NewRouter(routerUC))
		spine_v1.RegisterMonitoringServiceServer(server, handlerGrpcP.NewMonitoring(monUC))
	})
	require.NoError(t, realGrpcSrv.Start())
	defer realGrpcSrv.Stop()

	coreAddr := "127.0.0.1:" + freeGrpcPort
	gwHandler, err := appCore.GrpcGatewayCreateHandler(func(mux *runtime.ServeMux) error {
		conn, dErr := grpc.NewClient(coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if dErr != nil {
			return dErr
		}
		for _, regFn := range []func(context.Context, *runtime.ServeMux, *grpc.ClientConn) error{
			spine_v1.RegisterUsrServiceHandler,
			spine_v1.RegisterSvcServiceHandler,
			spine_v1.RegisterK8SSvcServiceHandler,
			spine_v1.RegisterSnapshotServiceHandler,
			spine_v1.RegisterRouterServiceHandler,
			spine_v1.RegisterMonitoringServiceHandler,
		} {
			if rErr := regFn(ctx, mux, conn); rErr != nil {
				return rErr
			}
		}
		return nil
	})
	require.NoError(t, err)

	wrappedHandler, err := appCore.WebHandlerWrap(appCore.AuthCookieMiddleware(gwHandler))
	require.NoError(t, err)
	httpCore := httptest.NewServer(wrappedHandler)
	defer httpCore.Close()

	// Поднимаем реальный spine-sync-router, синхронизирующийся со spine-core по gRPC!
	routerNode, err := serviceRouterServiceP.New(serviceRouterServiceP.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		CoreGrpcAddress:   coreAddr,
		RouterToken:       routerSecret,
		RouterId:          "router-pod-1",
		PodIp:             "10.244.0.99",
		SnapshotCachePath: filepath.Join(t.TempDir(), "router-snap.json"),
	}, nil, prometheus.NewRegistry())
	require.NoError(t, err)
	require.NoError(t, routerNode.Start())
	defer func() { _ = routerNode.Stop(3 * time.Second) }()

	hc := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			TLSHandshakeTimeout: 2 * time.Second,
			MaxConnsPerHost:     20,
			MaxIdleConnsPerHost: 20,
		},
	}

	// 1. Bootstrap status -> true
	stCode, body := doJSON(t, hc, http.MethodGet, httpCore.URL+"/api/usr/bootstrap/status", nil, "")
	require.Equal(t, http.StatusOK, stCode)
	assert.Contains(t, string(body), `"can_create_first_admin":true`)

	// 2. Создаём первого администратора без авторизации
	stCode, body = doJSON(t, hc, http.MethodPost, httpCore.URL+"/api/usr", map[string]any{
		"name":     "Spine Admin",
		"username": "admin",
		"password": "spine-secret-password",
	}, "")
	require.Equal(t, http.StatusOK, stCode, string(body))

	// Повторная попытка без куки теперь запрещена -> 401
	stCode, _ = doJSON(t, hc, http.MethodPost, httpCore.URL+"/api/usr", map[string]any{
		"name":     "Hacker",
		"username": "hacker",
		"password": "password123",
	}, "")
	assert.Equal(t, http.StatusUnauthorized, stCode)

	// 3. Login -> проверяем установку HttpOnly; Secure; SameSite=Lax куки и отсутствие токена в теле/Grpc-Metadata
	loginPayload, _ := json.Marshal(map[string]string{
		"username": "admin",
		"password": "spine-secret-password",
	})
	loginReq, err := http.NewRequest(http.MethodPost, httpCore.URL+"/api/usr/login", bytes.NewReader(loginPayload))
	require.NoError(t, err)
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := hc.Do(loginReq)
	require.NoError(t, err)
	loginBody, _ := io.ReadAll(loginResp.Body)
	_ = loginResp.Body.Close()
	require.Equal(t, http.StatusOK, loginResp.StatusCode)
	assert.Empty(t, loginResp.Header.Get("Grpc-Metadata-X-Set-Auth-Cookie"))
	assert.NotContains(t, string(loginBody), "eyJ")

	var authCookie string
	for _, c := range loginResp.Cookies() {
		if c.Name == "token" {
			assert.True(t, c.HttpOnly)
			assert.True(t, c.Secure)
			assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
			authCookie = c.Value
		}
	}
	require.NotEmpty(t, authCookie)

	// 4. GET /api/k8s-svc с кукой
	stCode, body = doJSON(t, hc, http.MethodGet, httpCore.URL+"/api/k8s-svc", nil, authCookie)
	require.Equal(t, http.StatusOK, stCode, string(body))
	assert.Contains(t, string(body), `"suggested_alias":"billing"`)
	assert.Contains(t, string(body), `"suggested_grpc_port":5050`)

	// 5. Регистрируем сервис через POST /api/svc -> Snapshot должен мгновенно прилететь в router-pod-1 по Subscribe!
	stCode, body = doJSON(t, hc, http.MethodPost, httpCore.URL+"/api/svc", map[string]any{
		"alias":         "billing",
		"title":         "Billing Service",
		"kind":          "external",
		"upstream_host": "127.0.0.1",
		"http_port":     upPort,
		"enabled":       true,
	}, authCookie)
	require.Equal(t, http.StatusOK, stCode, string(body))

	require.Eventually(t, func() bool {
		snap := routerNode.CurrentSnapshot()
		return snap != nil && snap.Version == 2 && len(snap.Services) == 1
	}, 3*time.Second, 20*time.Millisecond)

	// 6. Живой запрос через spine-sync-router на billing.spine.dev.local -> 200 OK от upstreamSrv!
	proxyReq, err := http.NewRequest(http.MethodGet, "http://"+routerNode.ProxyAddr()+"/v1/invoices", nil)
	require.NoError(t, err)
	proxyReq.Host = "billing.spine.dev.local"
	proxyResp, err := hc.Do(proxyReq)
	require.NoError(t, err)
	proxyBody, _ := io.ReadAll(proxyResp.Body)
	_ = proxyResp.Body.Close()
	require.Equal(t, http.StatusOK, proxyResp.StatusCode)
	assert.Contains(t, string(proxyBody), `"path":"/v1/invoices"`)

	// 7. Проверяем GET /api/router -> router-pod-1 виден в списке живых роутеров!
	require.Eventually(t, func() bool {
		code, rBody := doJSON(t, hc, http.MethodGet, httpCore.URL+"/api/router", nil, authCookie)
		return code == http.StatusOK && strings.Contains(string(rBody), `"router_id":"router-pod-1"`)
	}, 3*time.Second, 50*time.Millisecond)

	// 8. Проверяем GET /api/monitoring/topology (по умолчанию TTFB, а также переключение на total)
	stCode, body = doJSON(t, hc, http.MethodGet, httpCore.URL+"/api/monitoring/topology?window=5m", nil, authCookie)
	require.Equal(t, http.StatusOK, stCode, string(body))
	assert.Contains(t, string(body), `"caller":"checkout"`)
	assert.Contains(t, string(body), `"target":"billing"`)
	assert.Contains(t, string(body), `"latency_mode":"ttfb"`)
	assert.Contains(t, string(body), `"p95_upstream_ms":10`)
	assert.Contains(t, string(body), `"p95_overhead_ms":0.21`)

	stCode, body = doJSON(t, hc, http.MethodGet, httpCore.URL+"/api/monitoring/topology?window=5m&latency_mode=total", nil, authCookie)
	require.Equal(t, http.StatusOK, stCode, string(body))
	assert.Contains(t, string(body), `"latency_mode":"total"`)
	assert.Contains(t, string(body), `"p95_upstream_ms":250`)

	// 9. Logout стирает куку
	logoutReq, err := http.NewRequest(http.MethodPost, httpCore.URL+"/api/usr/logout", nil)
	require.NoError(t, err)
	logoutResp, err := hc.Do(logoutReq)
	require.NoError(t, err)
	_ = logoutResp.Body.Close()
	require.Equal(t, http.StatusOK, logoutResp.StatusCode)
	var cleared bool
	for _, c := range logoutResp.Cookies() {
		if c.Name == "token" && c.MaxAge < 0 && c.Value == "" {
			cleared = true
		}
	}
	assert.True(t, cleared)
}

func doJSON(t *testing.T, hc *http.Client, method, url string, bodyObj any, cookieVal string) (int, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if bodyObj != nil {
		b, err := json.Marshal(bodyObj)
		require.NoError(t, err)
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, bodyReader)
	require.NoError(t, err)
	if bodyObj != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookieVal != "" {
		req.AddCookie(&http.Cookie{Name: "token", Value: cookieVal})
	}
	resp, err := hc.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, b
}
