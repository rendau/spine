package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/jackc/pgx/v5/pgxpool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rendau/mobone/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	appCore "github.com/rendau/spine/internal/app/core"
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

type bearerRoundTripper struct {
	base  http.RoundTripper
	token string
}

func (rt *bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+rt.token)
	return rt.base.RoundTrip(clone)
}

func newTunedHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			TLSHandshakeTimeout: 2 * time.Second,
			MaxConnsPerHost:     20,
			MaxIdleConnsPerHost: 20,
		},
	}
}

func TestMcpOAuthAndApiKeyEndToEnd(t *testing.T) {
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

	k8sMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"metadata": {"resourceVersion": "42"},
			"items": [
				{
					"metadata": {"name": "notifire", "namespace": "default"},
					"spec": {"type": "ClusterIP", "ports": [
						{"name": "http", "port": 80, "protocol": "TCP"},
						{"name": "grpc", "port": 5050, "protocol": "TCP", "appProtocol": "grpc"}
					]}
				},
				{
					"metadata": {"name": "ai-gateway", "namespace": "default"},
					"spec": {"type": "ClusterIP", "ports": [
						{"name": "http", "port": 80, "protocol": "TCP"},
						{"name": "grpc", "port": 5050, "protocol": "TCP"}
					]}
				}
			]
		}`))
	}))
	defer k8sMock.Close()

	promMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer promMock.Close()

	const jwtSecret = "test-mcp-oauth-jwt-secret"
	sessionSvc := domainSessionServiceP.New(jwtSecret)
	usrRepo := domainUsrRepoDbP.New(pool)
	usrSvc := domainUsrServiceP.New(usrRepo)
	usrUC := usecaseUsrP.New(usrSvc, sessionSvc)

	svcRepo := domainSvcRepoDbP.New(pool)
	svcSvc := domainSvcServiceP.New(svcRepo)
	snapPub := serviceSnapshotServiceP.New(svcSvc)
	_, err = snapPub.Rebuild(ctx)
	require.NoError(t, err)

	svcUC := usecaseSvcP.New(svcSvc, sessionSvc, snapPub, "spine.internal")
	snapUC := usecaseSnapshotP.New(snapPub, "spine.internal")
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

	apiKeyRepo := domainApikeyRepoDbP.New(pool)
	apiKeySvc := domainApikeyServiceP.New(apiKeyRepo)
	apiKeyUC := usecaseApikeyP.New(apiKeySvc, usrSvc, sessionSvc)

	oauthRepo := domainOauthRepoDbP.New(pool)
	oauthSvc := domainOauthServiceP.New(oauthRepo)

	// Выделяем свободные адреса для core HTTP и MCP HTTP заранее, чтобы прописать их в OAuth Config
	mcpLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	mcpPublicURL := "http://" + mcpLis.Addr().String()

	adminLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	adminPublicURL := "http://" + adminLis.Addr().String()

	oauthUC := usecaseOauthP.New(
		usecaseOauthP.Config{
			Enabled:  true,
			Issuer:   mcpPublicURL,
			AdminURL: adminPublicURL,
			RedirectUris: []string{
				"https://antigravity.google/oauth-callback",
				"http://localhost",
				"http://127.0.0.1",
			},
			AccessTTL:  time.Hour,
			RefreshTTL: 24 * time.Hour,
		},
		oauthSvc,
		domainOauthServiceP.NewClientCodec(jwtSecret),
		usrSvc,
		sessionSvc,
		mobone.NewTransactionManager(pool),
	)

	freeLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	_, freeGrpcPort, err := net.SplitHostPort(freeLis.Addr().String())
	require.NoError(t, err)
	_ = freeLis.Close()

	setConfGrpcPort(t, freeGrpcPort)
	grpcSrv := appCore.NewGrpcServer("test-mcp-core", "router-tok", usrUC.ResolveSessionContext, func(server *grpc.Server) {
		spine_v1.RegisterUsrServiceServer(server, handlerGrpcP.NewUsr(usrUC))
		spine_v1.RegisterSvcServiceServer(server, handlerGrpcP.NewSvc(svcUC))
		spine_v1.RegisterK8SSvcServiceServer(server, handlerGrpcP.NewK8sSvc(k8sSvcUC))
		spine_v1.RegisterSnapshotServiceServer(server, handlerGrpcP.NewSnapshot(snapUC))
		spine_v1.RegisterRouterServiceServer(server, handlerGrpcP.NewRouter(routerUC))
		spine_v1.RegisterMonitoringServiceServer(server, handlerGrpcP.NewMonitoring(monUC))
		spine_v1.RegisterApiKeyServiceServer(server, handlerGrpcP.NewApiKey(apiKeyUC))
		spine_v1.RegisterOAuthServiceServer(server, handlerGrpcP.NewOAuth(oauthUC))
	})
	require.NoError(t, grpcSrv.Start())
	defer grpcSrv.Stop()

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
			spine_v1.RegisterApiKeyServiceHandler,
			spine_v1.RegisterOAuthServiceHandler,
		} {
			if rErr := regFn(ctx, mux, conn); rErr != nil {
				return rErr
			}
		}
		return nil
	})
	require.NoError(t, err)

	wrappedAdmin, err := appCore.WebHandlerWrap(appCore.AuthCookieMiddleware(gwHandler))
	require.NoError(t, err)
	httpAdmin := &httptest.Server{
		Listener: adminLis,
		Config:   &http.Server{Handler: wrappedAdmin},
	}
	httpAdmin.Start()
	defer httpAdmin.Close()

	buildMcpHTTPHandler := func() http.Handler {
		return handlerMcpP.New(
			sessionSvc,
			apiKeyUC,
			oauthUC,
			svcUC,
			k8sSvcUC,
			snapUC,
			routerUC,
			monUC,
		).HTTPHandler()
	}
	var currentMcpHandler atomic.Value
	currentMcpHandler.Store(buildMcpHTTPHandler())

	httpMcp := &httptest.Server{
		Listener: mcpLis,
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			currentMcpHandler.Load().(http.Handler).ServeHTTP(w, r)
		})},
	}
	httpMcp.Start()
	defer httpMcp.Close()

	hc := newTunedHTTPClient(5 * time.Second)

	// 1. Bootstrap первого администратора и вход (получаем HttpOnly куку)
	stCode, _ := doJSON(t, hc, http.MethodPost, httpAdmin.URL+"/api/usr", map[string]any{
		"username": "admin",
		"name":     "Admin",
		"password": "admin-password-123",
	}, "")
	require.Equal(t, http.StatusOK, stCode)

	loginReq, err := http.NewRequest(http.MethodPost, httpAdmin.URL+"/api/usr/login", bytes.NewBufferString(`{"username":"admin","password":"admin-password-123"}`))
	require.NoError(t, err)
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := hc.Do(loginReq)
	require.NoError(t, err)
	_ = loginResp.Body.Close()
	require.Equal(t, http.StatusOK, loginResp.StatusCode)
	var authCookie string
	for _, c := range loginResp.Cookies() {
		if c.Name == "token" {
			authCookie = c.Value
		}
	}
	require.NotEmpty(t, authCookie)

	// 2. MCP без токена отвечает 401 с WWW-Authenticate resource_metadata
	unauthReq, err := http.NewRequest(http.MethodPost, httpMcp.URL+"/", bytes.NewBufferString(`{}`))
	require.NoError(t, err)
	unauthResp, err := hc.Do(unauthReq)
	require.NoError(t, err)
	_ = unauthResp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, unauthResp.StatusCode)
	assert.Contains(t, unauthResp.Header.Get("WWW-Authenticate"), mcpPublicURL+"/.well-known/oauth-protected-resource")

	// 3. Проверка OAuth well-known метаданных
	stCode, resMetaBody := doJSON(t, hc, http.MethodGet, httpMcp.URL+"/.well-known/oauth-protected-resource", nil, "")
	require.Equal(t, http.StatusOK, stCode)
	assert.Contains(t, string(resMetaBody), `"resource":"`+mcpPublicURL+`"`)

	stCode, asMetaBody := doJSON(t, hc, http.MethodGet, httpMcp.URL+"/.well-known/oauth-authorization-server", nil, "")
	require.Equal(t, http.StatusOK, stCode)
	assert.Contains(t, string(asMetaBody), `"authorization_endpoint":"`+adminPublicURL+`/oauth/authorize"`)

	// 4. Dynamic Client Registration (RFC 7591)
	redirectURI := "http://localhost:52199/oauth/callback"
	stCode, regBody := doJSON(t, hc, http.MethodPost, httpMcp.URL+"/register", map[string]any{
		"client_name":                "Antigravity IDE",
		"redirect_uris":              []string{redirectURI},
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	}, "")
	require.Equal(t, http.StatusCreated, stCode)
	var regOut struct {
		ClientId string `json:"client_id"`
	}
	require.NoError(t, json.Unmarshal(regBody, &regOut))
	require.True(t, strings.HasPrefix(regOut.ClientId, "spcl_"))

	// 5. Consent в админке: DescribeAuthorization + Authorize с PKCE S256
	codeVerifier := strings.Repeat("v", 48)
	vHash := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(vHash[:])

	authzPayload := map[string]any{
		"response_type":         "code",
		"client_id":             regOut.ClientId,
		"redirect_uri":          redirectURI,
		"state":                 "xyz-state",
		"code_challenge":        codeChallenge,
		"code_challenge_method": "S256",
		"scope":                 "mcp",
		"resource":              mcpPublicURL,
	}
	stCode, descBody := doJSON(t, hc, http.MethodPost, httpAdmin.URL+"/api/oauth/authorize/describe", authzPayload, authCookie)
	require.Equal(t, http.StatusOK, stCode)
	assert.Contains(t, string(descBody), `"client_name":"Antigravity IDE"`)

	authzPayload["approve"] = true
	stCode, approveBody := doJSON(t, hc, http.MethodPost, httpAdmin.URL+"/api/oauth/authorize", authzPayload, authCookie)
	require.Equal(t, http.StatusOK, stCode)
	var approveOut struct {
		RedirectUrl string `json:"redirect_url"`
	}
	require.NoError(t, json.Unmarshal(approveBody, &approveOut))
	parsedRedir, err := url.Parse(approveOut.RedirectUrl)
	require.NoError(t, err)
	code := parsedRedir.Query().Get("code")
	require.True(t, strings.HasPrefix(code, "spc_"))
	require.Equal(t, "xyz-state", parsedRedir.Query().Get("state"))

	// 6. Обмен кода на токены (POST /token) и ротация refresh_token
	tokenForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {regOut.ClientId},
		"code_verifier": {codeVerifier},
		"resource":      {mcpPublicURL},
	}
	tokResp, err := hc.PostForm(httpMcp.URL+"/token", tokenForm)
	require.NoError(t, err)
	tokBody, err := io.ReadAll(tokResp.Body)
	_ = tokResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, tokResp.StatusCode, string(tokBody))

	var tokOut struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	require.NoError(t, json.Unmarshal(tokBody, &tokOut))
	require.True(t, strings.HasPrefix(tokOut.AccessToken, "spo_"))
	require.True(t, strings.HasPrefix(tokOut.RefreshToken, "spr_"))

	// Ротация refresh_token
	refreshResp, err := hc.PostForm(httpMcp.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tokOut.RefreshToken},
		"client_id":     {regOut.ClientId},
	})
	require.NoError(t, err)
	refreshBody, err := io.ReadAll(refreshResp.Body)
	_ = refreshResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, refreshResp.StatusCode)
	var rotatedOut struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	require.NoError(t, json.Unmarshal(refreshBody, &rotatedOut))
	require.True(t, strings.HasPrefix(rotatedOut.AccessToken, "spo_"))

	// Повторное использование старого refresh_token отвергается
	oldRefreshResp, err := hc.PostForm(httpMcp.URL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tokOut.RefreshToken},
		"client_id":     {regOut.ClientId},
	})
	require.NoError(t, err)
	_ = oldRefreshResp.Body.Close()
	require.Equal(t, http.StatusBadRequest, oldRefreshResp.StatusCode)

	// 7. Подключение реального MCP SDK клиента с OAuth access-токеном и вызов инструментов
	mcpHTTPClient := &http.Client{
		Transport: &bearerRoundTripper{
			base: &http.Transport{
				DialContext:         (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
				TLSHandshakeTimeout: 2 * time.Second,
				MaxConnsPerHost:     20,
				MaxIdleConnsPerHost: 20,
			},
			token: rotatedOut.AccessToken,
		},
	}
	mcpClient := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test-agent", Version: "1.0.0"}, nil)
	mcpSess, err := mcpClient.Connect(ctx, &mcpsdk.StreamableClientTransport{
		Endpoint:   httpMcp.URL + "/",
		HTTPClient: mcpHTTPClient,
	}, nil)
	require.NoError(t, err)
	defer mcpSess.Close()

	toolsRes, err := mcpSess.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, toolsRes.Tools, 10)

	// list_k8s_svcs -> видит notifire и ai-gateway
	k8sRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "list_k8s_svcs",
		Arguments: map[string]any{"unregistered_only": true},
	})
	require.NoError(t, err)
	require.False(t, k8sRes.IsError)

	// create_svc без явных портов -> порты 80 и 5050 подтягиваются из k8s discovery автоматически
	createRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "create_svc",
		Arguments: map[string]any{"alias": "notifire"},
	})
	require.NoError(t, err)
	require.False(t, createRes.IsError)
	createText := createRes.Content[0].(*mcpsdk.TextContent).Text
	assert.Contains(t, createText, `"spine_http_url":"http://notifire.spine.internal"`)
	assert.Contains(t, createText, `"spine_grpc_addr":"notifire.spine.internal:5050"`)

	// create_svc_batch: notifire -> skipped, ai-gateway -> created
	batchRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{
		Name: "create_svc_batch",
		Arguments: map[string]any{
			"services": []map[string]any{
				{"alias": "notifire"},
				{"alias": "ai-gateway"},
			},
		},
	})
	require.NoError(t, err)
	require.False(t, batchRes.IsError)
	batchText := batchRes.Content[0].(*mcpsdk.TextContent).Text
	assert.Contains(t, batchText, `"created_count":1`)
	assert.Contains(t, batchText, `"skipped_count":1`)

	// update_svc по алиасу
	updRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{
		Name: "update_svc",
		Arguments: map[string]any{
			"svc":   "ai-gateway",
			"title": "AI Gateway Service",
		},
	})
	require.NoError(t, err)
	require.False(t, updRes.IsError)
	assert.Contains(t, updRes.Content[0].(*mcpsdk.TextContent).Text, `"title":"AI Gateway Service"`)

	// get_status + get_topology + delete_svc
	statusRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{Name: "get_status"})
	require.NoError(t, err)
	require.False(t, statusRes.IsError)
	assert.Contains(t, statusRes.Content[0].(*mcpsdk.TextContent).Text, `"active_services_count":2`)

	topoRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{Name: "get_topology"})
	require.NoError(t, err)
	require.False(t, topoRes.IsError)

	delRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "delete_svc",
		Arguments: map[string]any{"svc": "ai-gateway"},
	})
	require.NoError(t, err)
	require.False(t, delRes.IsError)

	// Stateless: GET / возвращает 405 Method Not Allowed (без standalone SSE-потока),
	// а пересоздание MCP HTTP-хендлера ("рестарт пода") не ломает уже открытый mcpSess.
	sseGetReq, err := http.NewRequest(http.MethodGet, httpMcp.URL+"/", nil)
	require.NoError(t, err)
	sseGetResp, err := mcpHTTPClient.Do(sseGetReq)
	require.NoError(t, err)
	_ = sseGetResp.Body.Close()
	require.Equal(t, http.StatusMethodNotAllowed, sseGetResp.StatusCode)

	currentMcpHandler.Store(buildMcpHTTPHandler())
	afterRestartRes, err := mcpSess.CallTool(ctx, &mcpsdk.CallToolParams{Name: "get_status"})
	require.NoError(t, err)
	require.False(t, afterRestartRes.IsError)
	assert.Contains(t, afterRestartRes.Content[0].(*mcpsdk.TextContent).Text, `"active_services_count":1`)

	// 8. Проверка API-ключа spk_...: работает на MCP-порту, отвергается на основном /api, отключается сразу при удалении
	stCode, keyBody := doJSON(t, hc, http.MethodPost, httpAdmin.URL+"/api/api-key", map[string]any{"name": "ci-key"}, authCookie)
	require.Equal(t, http.StatusOK, stCode)
	var keyOut struct {
		Id  string `json:"id"`
		Key string `json:"key"`
	}
	require.NoError(t, json.Unmarshal(keyBody, &keyOut))
	require.True(t, strings.HasPrefix(keyOut.Key, "spk_"))

	// Основной /api отвергает spk_ ключ
	apiReq, err := http.NewRequest(http.MethodGet, httpAdmin.URL+"/api/svc", nil)
	require.NoError(t, err)
	apiReq.Header.Set("Authorization", "Bearer "+keyOut.Key)
	apiResp, err := hc.Do(apiReq)
	require.NoError(t, err)
	_ = apiResp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, apiResp.StatusCode)

	// MCP-порт принимает spk_ ключ
	keyMcpClient := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "key-agent", Version: "1.0.0"}, nil)
	keySess, err := keyMcpClient.Connect(ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: httpMcp.URL + "/",
		HTTPClient: &http.Client{
			Transport: &bearerRoundTripper{
				base:  mcpHTTPClient.Transport.(*bearerRoundTripper).base,
				token: keyOut.Key,
			},
		},
	}, nil)
	require.NoError(t, err)
	listRes, err := keySess.CallTool(ctx, &mcpsdk.CallToolParams{Name: "list_svcs"})
	require.NoError(t, err)
	require.False(t, listRes.IsError)

	// Удаляем ключ -> следующий вызов инструмента в той же сессии возвращает ошибку авторизации
	stCode, _ = doJSON(t, hc, http.MethodDelete, httpAdmin.URL+"/api/api-key/"+keyOut.Id, nil, authCookie)
	require.Equal(t, http.StatusOK, stCode)

	afterDelRes, afterDelErr := keySess.CallTool(ctx, &mcpsdk.CallToolParams{Name: "list_svcs"})
	if afterDelErr == nil {
		require.True(t, afterDelRes.IsError)
	}
	_ = keySess.Close()
}
