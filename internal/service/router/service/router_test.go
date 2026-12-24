package service_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	appCommon "github.com/rendau/spine/internal/app/common"
	appCore "github.com/rendau/spine/internal/app/core"
	"github.com/rendau/spine/internal/constant"
	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	"github.com/rendau/spine/internal/errs"
	routerSvc "github.com/rendau/spine/internal/service/router/service"
	"github.com/rendau/spine/pkg/proto/spine_v1"
)

type fakeDiscovery struct {
	mu      sync.RWMutex
	callers map[string]string
	pods    map[string][]string
}

func newFakeDiscovery() *fakeDiscovery {
	return &fakeDiscovery{
		callers: make(map[string]string),
		pods:    make(map[string][]string),
	}
}

func (f *fakeDiscovery) SetCaller(ip, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callers[ip] = name
}

func (f *fakeDiscovery) SetPods(ns, svc string, ips []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[ns+"/"+svc] = append([]string(nil), ips...)
}

func (f *fakeDiscovery) ResolveCaller(remoteAddr string) (string, bool) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	c, ok := f.callers[host]
	return c, ok
}

func (f *fakeDiscovery) ResolveEndpoints(namespace, service string, servicePort int32) []string {
	f.mu.RLock()
	ips := f.pods[namespace+"/"+service]
	f.mu.RUnlock()
	out := make([]string, 0, len(ips))
	pStr := strconv.Itoa(int(servicePort))
	for _, ip := range ips {
		out = append(out, net.JoinHostPort(ip, pStr))
	}
	return out
}

func (f *fakeDiscovery) IsConnected() bool {
	return true
}

// testGRPCServer реализует UsrService и RouterService для проверки unary, ошибок common.ErrorRep,
// больших сообщений и server-streaming через spine-sync-router.
type testGRPCServer struct {
	spine_v1.UnimplementedUsrServiceServer

	id        string
	hits      atomic.Int64
	lastTrace atomic.Value // string
}

type testStreamGRPCServer struct {
	spine_v1.UnimplementedRouterServiceServer
}

func (s *testGRPCServer) Get(ctx context.Context, req *spine_v1.UsrGetReq) (*spine_v1.UsrMain, error) {
	s.hits.Add(1)
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if vals := md.Get("traceparent"); len(vals) > 0 {
			s.lastTrace.Store(vals[0])
		}
	}

	if req.GetId() == 400 {
		return nil, errs.ErrFull{
			Err:  errs.InvalidRequest,
			Desc: "validation failed on field",
			Fields: map[string]string{
				"alias": "invalid format",
			},
		}
	}
	if req.GetId() == 401 {
		return nil, errs.NotAuthorized
	}
	if req.GetId() == 404 {
		return nil, errs.ObjectNotFound
	}

	return &spine_v1.UsrMain{
		Id:       req.GetId(),
		Name:     "served-by-" + s.id,
		Username: "user-" + strconv.FormatInt(req.GetId(), 10),
		Active:   true,
	}, nil
}

func (s *testGRPCServer) Create(_ context.Context, req *spine_v1.UsrCreateReq) (*spine_v1.UsrCreateRep, error) {
	s.hits.Add(1)
	return &spine_v1.UsrCreateRep{
		Id: int64(len(req.GetName())),
	}, nil
}

func (s *testStreamGRPCServer) Subscribe(_ *spine_v1.RouterSubscribeReq, stream grpc.ServerStreamingServer[spine_v1.RouterNotification]) error {
	for i := int64(1); i <= 3; i++ {
		if err := stream.Send(&spine_v1.RouterNotification{
			Type:            "tick",
			SnapshotVersion: i,
			SnapshotHash:    fmt.Sprintf("h%d", i),
		}); err != nil {
			return err
		}
		time.Sleep(30 * time.Millisecond)
	}
	return nil
}

func startUpstreamGRPC(t *testing.T, id string) (addr string, port int32, impl *testGRPCServer, stop func()) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	impl = &testGRPCServer{id: id}
	srv := grpc.NewServer(
		grpc.MaxRecvMsgSize(math.MaxInt32),
		grpc.MaxSendMsgSize(math.MaxInt32),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             5 * time.Second,
			PermitWithoutStream: true,
		}),
		grpc.ChainUnaryInterceptor(appCore.GrpcInterceptorError()),
	)
	spine_v1.RegisterUsrServiceServer(srv, impl)
	spine_v1.RegisterRouterServiceServer(srv, &testStreamGRPCServer{})

	go func() {
		_ = srv.Serve(lis)
	}()

	_, portStr, err := net.SplitHostPort(lis.Addr().String())
	require.NoError(t, err)
	p, err := strconv.Atoi(portStr)
	require.NoError(t, err)

	return lis.Addr().String(), int32(p), impl, func() {
		srv.Stop()
		_ = lis.Close()
	}
}

func newTestHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			TLSHandshakeTimeout: 2 * time.Second,
			MaxConnsPerHost:     20,
			MaxIdleConnsPerHost: 20,
		},
	}
}

func TestRouter_HTTPStreamingTracingAndSnapshotFallback(t *testing.T) {
	var gotTraceparent, gotUberTrace string
	payloadSize := 4 * 1024 * 1024 // 4 MiB streaming echo
	upstreamLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer upstreamLis.Close()

	upstreamSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotTraceparent = r.Header.Get("traceparent")
			gotUberTrace = r.Header.Get("uber-trace-id")
			if r.URL.Path == "/slow" {
				time.Sleep(180 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("slow-ok"))
				return
			}
			w.Header().Set("X-Query", r.URL.RawQuery)
			w.WriteHeader(http.StatusOK)
			_, copyErr := io.Copy(w, r.Body)
			if copyErr != nil {
				return
			}
		}),
	}
	go func() { _ = upstreamSrv.Serve(upstreamLis) }()
	defer upstreamSrv.Close()

	_, portStr, err := net.SplitHostPort(upstreamLis.Addr().String())
	require.NoError(t, err)
	upPort, err := strconv.Atoi(portStr)
	require.NoError(t, err)

	cachePath := filepath.Join(t.TempDir(), "snapshot.json")
	disc := newFakeDiscovery()
	disc.SetCaller("127.0.0.1", "checkout-svc")

	reg := prometheus.NewRegistry()
	rtr, err := routerSvc.New(routerSvc.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		SnapshotCachePath: cachePath,
		QuarantineTTL:     5 * time.Second,
	}, disc, reg)
	require.NoError(t, err)
	require.NoError(t, rtr.Start())
	defer func() { _ = rtr.Stop(5 * time.Second) }()

	snap := &snapshotModel.Snapshot{
		Version:     7,
		Hash:        "abc12345",
		GeneratedAt: time.Now(),
		Services: []snapshotModel.ServiceRoute{
			{
				Id:           1,
				Alias:        "billing",
				Kind:         constant.SvcKindK8s,
				K8sNamespace: "prod",
				K8sService:   "billing-api",
				UpstreamHost: "127.0.0.1",
				HttpPort:     int32(upPort),
				Enabled:      true,
			},
		},
	}
	disc.SetPods("prod", "billing-api", []string{"127.0.0.1"})
	require.NoError(t, rtr.ApplySnapshot(snap, true))

	client := newTestHTTPClient()
	bigPayload := make([]byte, payloadSize)
	_, err = rand.Read(bigPayload)
	require.NoError(t, err)

	req, err := http.NewRequest(http.MethodPost, "http://"+rtr.ProxyAddr()+"/echo?foo=bar", bytes.NewReader(bigPayload))
	require.NoError(t, err)
	req.Host = "billing.spine.dev.local"
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	req.Header.Set("uber-trace-id", "4bf92f3577b34da6:00f067aa0ba902b7:0:1")

	resp, err := client.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "foo=bar", resp.Header.Get("X-Query"))
	assert.Equal(t, bigPayload, body)
	assert.Equal(t, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", gotTraceparent)
	assert.Equal(t, "4bf92f3577b34da6:00f067aa0ba902b7:0:1", gotUberTrace)

	// Проверка маршрутизации по <service>.<namespace>.<spine_domain>
	nsReq, err := http.NewRequest(http.MethodGet, "http://"+rtr.ProxyAddr()+"/ping", nil)
	require.NoError(t, err)
	nsReq.Host = "billing-api.prod.spine.dev.local"
	nsResp, err := client.Do(nsReq)
	require.NoError(t, err)
	_ = nsResp.Body.Close()
	assert.Equal(t, http.StatusOK, nsResp.StatusCode)

	// Проверка неизвестного target -> 404
	unkReq, err := http.NewRequest(http.MethodGet, "http://"+rtr.ProxyAddr()+"/ping", nil)
	require.NoError(t, err)
	unkReq.Host = "nonexistent.spine.dev.local"
	unkResp, err := client.Do(unkReq)
	require.NoError(t, err)
	_ = unkResp.Body.Close()
	assert.Equal(t, http.StatusNotFound, unkResp.StatusCode)

	// Проверка метрик Prometheus
	mfs, err := reg.Gather()
	require.NoError(t, err)
	assert.Equal(t, float64(7), findGaugeValue(mfs, "spine_snapshot_version"))
	assert.Equal(t, float64(1), findCounterValue(mfs, "spine_request_total", map[string]string{
		"protocol": "http",
		"caller":   "checkout-svc",
		"target":   "billing",
		"method":   "POST /echo",
		"status":   "ok",
		"code":     "200",
	}))

	// Проверка холодного старта второго роутера с сохранённого fallback-файла без spine-core
	rtrCold, err := routerSvc.New(routerSvc.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		CoreGrpcAddress:   "127.0.0.1:1", // заведомо недоступный core
		SnapshotCachePath: cachePath,
	}, disc, prometheus.NewRegistry())
	require.NoError(t, err)
	require.NoError(t, rtrCold.Start())
	defer func() { _ = rtrCold.Stop(3 * time.Second) }()

	require.NotNil(t, rtrCold.CurrentSnapshot())
	assert.Equal(t, int64(7), rtrCold.CurrentSnapshot().Version)

	coldReq, err := http.NewRequest(http.MethodGet, "http://"+rtrCold.ProxyAddr()+"/ok", nil)
	require.NoError(t, err)
	coldReq.Host = "billing.spine.dev.local"
	coldResp, err := client.Do(coldReq)
	require.NoError(t, err)
	_ = coldResp.Body.Close()
	assert.Equal(t, http.StatusOK, coldResp.StatusCode)

	// Проверка 2-фазного Graceful Drain: BeginDrain -> IsReady() == false, но сокет принимает трафик,
	// а Stop дожидается завершения in-flight запроса без разрыва!
	rtr.BeginDrain()
	assert.False(t, rtr.IsReady())

	var slowErr error
	var slowCode int
	var wg sync.WaitGroup
	wg.Go(func() {
		sReq, rErr := http.NewRequest(http.MethodGet, "http://"+rtr.ProxyAddr()+"/slow", nil)
		if rErr != nil {
			slowErr = rErr
			return
		}
		sReq.Host = "billing.spine.dev.local"
		sResp, dErr := client.Do(sReq)
		if dErr != nil {
			slowErr = dErr
			return
		}
		defer sResp.Body.Close()
		slowCode = sResp.StatusCode
	})

	time.Sleep(40 * time.Millisecond)
	require.NoError(t, rtr.Stop(5*time.Second))
	wg.Wait()
	require.NoError(t, slowErr)
	assert.Equal(t, http.StatusOK, slowCode)
}

func TestRouter_GRPCUnaryStreamingErrorDetailsAndConnectionRotation(t *testing.T) {
	_, grpcPort, upImpl, stopUp := startUpstreamGRPC(t, "pod-1")
	defer stopUp()

	disc := newFakeDiscovery()
	disc.SetCaller("127.0.0.1", "order-svc")
	disc.SetPods("default", "usr-api", []string{"127.0.0.1"})

	reg := prometheus.NewRegistry()
	rtr, err := routerSvc.New(routerSvc.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		SnapshotCachePath: filepath.Join(t.TempDir(), "snap.json"),
		MaxConnectionAge:  250 * time.Millisecond, // быстрая ротация GOAWAY для теста
	}, disc, reg)
	require.NoError(t, err)
	require.NoError(t, rtr.ApplySnapshot(&snapshotModel.Snapshot{
		Version: 1,
		Hash:    "v1",
		Services: []snapshotModel.ServiceRoute{
			{
				Id:           10,
				Alias:        "usr",
				Kind:         constant.SvcKindK8s,
				K8sNamespace: "default",
				K8sService:   "usr-api",
				GrpcPort:     grpcPort,
				Enabled:      true,
			},
		},
	}, false))
	require.NoError(t, rtr.Start())
	defer func() { _ = rtr.Stop(5 * time.Second) }()

	// Подключаемся реальным NewGrpcClientConn из шаблона gotemplate!
	conn, err := appCommon.NewGrpcClientConn(
		rtr.ProxyAddr(),
		false,
		"",
		"",
		"usr: ",
		grpc.WithAuthority("usr.spine.dev.local"),
	)
	require.NoError(t, err)
	defer conn.Close()

	usrClient := spine_v1.NewUsrServiceClient(conn)

	// 1. Unary запрос + проброс traceparent в gRPC metadata
	ctx := metadata.AppendToOutgoingContext(context.Background(), "traceparent", "00-11111111111111111111111111111111-2222222222222222-01")
	rep, err := usrClient.Get(ctx, &spine_v1.UsrGetReq{Id: 42})
	require.NoError(t, err)
	assert.Equal(t, int64(42), rep.GetId())
	assert.Equal(t, "served-by-pod-1", rep.GetName())
	assert.Equal(t, "00-11111111111111111111111111111111-2222222222222222-01", upImpl.lastTrace.Load())

	// 2. Кастомная ошибка common.ErrorRep (Trailers-Only!) обязана доехать без потери полей!
	_, err = usrClient.Get(context.Background(), &spine_v1.UsrGetReq{Id: 400})
	require.Error(t, err)
	fullErr, ok := errs.AsErrFull(err)
	require.True(t, ok, "expected errs.ErrFull from Grpc-Status-Details-Bin, got %T: %v", err, err)
	assert.ErrorIs(t, fullErr.Err, errs.InvalidRequest)
	assert.Equal(t, "usr: validation failed on field", fullErr.Desc)
	assert.Equal(t, map[string]string{"alias": "invalid format"}, fullErr.Fields)

	// 3. Unauthenticated статус + ErrorRep
	_, err = usrClient.Get(context.Background(), &spine_v1.UsrGetReq{Id: 401})
	require.Error(t, err)
	fullAuthErr, ok := errs.AsErrFull(err)
	require.True(t, ok)
	assert.ErrorIs(t, fullAuthErr.Err, errs.NotAuthorized)

	// 4. Большое сообщение gRPC (3 MiB)
	largeStr := string(bytes.Repeat([]byte("A"), 3*1024*1024))
	createRep, err := usrClient.Create(context.Background(), &spine_v1.UsrCreateReq{Name: &largeStr})
	require.NoError(t, err)
	assert.Equal(t, int64(len(largeStr)), createRep.GetId())

	// 5. Server-streaming gRPC без буферизации
	rtrClient := spine_v1.NewRouterServiceClient(conn)
	stream, err := rtrClient.Subscribe(context.Background(), &spine_v1.RouterSubscribeReq{RouterId: "r1"})
	require.NoError(t, err)
	var versions []int64
	for {
		msg, sErr := stream.Recv()
		if sErr == io.EOF {
			break
		}
		require.NoError(t, sErr)
		versions = append(versions, msg.GetSnapshotVersion())
	}
	assert.Equal(t, []int64{1, 2, 3}, versions)

	// 6. Непрерывная параллельная gRPC нагрузка во время нескольких ротаций коннекта (MaxConnectionAge = 250ms)
	// Критерий: >= 3 принятых соединений (GOAWAY реально сработал), 0 потерянных RPC!
	deadline := time.Now().Add(900 * time.Millisecond)
	var totalRPCs atomic.Int64
	var g errgroup.Group
	for range 6 {
		g.Go(func() error {
			for time.Now().Before(deadline) {
				callCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				r, callErr := usrClient.Get(callCtx, &spine_v1.UsrGetReq{Id: 7})
				cancel()
				if callErr != nil {
					return callErr
				}
				if r.GetId() != 7 {
					return fmt.Errorf("unexpected id %d", r.GetId())
				}
				totalRPCs.Add(1)
				time.Sleep(5 * time.Millisecond)
			}
			return nil
		})
	}
	require.NoError(t, g.Wait())
	assert.Greater(t, totalRPCs.Load(), int64(50))
	assert.GreaterOrEqual(t, rtr.AcceptedConnections(), uint64(3), "expected GOAWAY connection rotation")

	// 7. Неизвестный gRPC target возвращает чистый codes.Unimplemented, а не HTTP 502
	badConn, err := grpc.NewClient(
		rtr.ProxyAddr(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithAuthority("unknown-svc.spine.dev.local"),
	)
	require.NoError(t, err)
	defer badConn.Close()
	_, err = spine_v1.NewSnapshotServiceClient(badConn).GetVersion(context.Background(), &emptypb.Empty{})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err))
}

type pureStreamReader struct {
	data []byte
	pos  int
}

func (r *pureStreamReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

func TestRouter_RoundRobinAndInstantTCPFailover(t *testing.T) {
	// В Kubernetes все поды одного сервиса слушают один и тот же targetPort на разных IP.
	// На loopback macOS у нас доступны 127.0.0.1 и ::1 — или поднимем два HTTP/gRPC листенера
	// на одном и том же номере порта на 127.0.0.1 и [::1]!
	lis1, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	_, portStr, err := net.SplitHostPort(lis1.Addr().String())
	require.NoError(t, err)

	lis2, err := net.Listen("tcp6", "[::1]:"+portStr)
	if err != nil {
		_ = lis1.Close()
		t.Skipf("ipv6 loopback [::1] on same port unavailable: %v", err)
	}

	portNum, err := strconv.Atoi(portStr)
	require.NoError(t, err)

	impl1 := &testGRPCServer{id: "pod-v4"}
	srv1 := grpc.NewServer()
	spine_v1.RegisterUsrServiceServer(srv1, impl1)
	go func() { _ = srv1.Serve(lis1) }()
	defer srv1.Stop()

	impl2 := &testGRPCServer{id: "pod-v6"}
	srv2 := grpc.NewServer()
	spine_v1.RegisterUsrServiceServer(srv2, impl2)
	go func() { _ = srv2.Serve(lis2) }()
	defer srv2.Stop()

	disc := newFakeDiscovery()
	disc.SetPods("prod", "order", []string{"127.0.0.1", "::1"})

	rtr, err := routerSvc.New(routerSvc.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		SnapshotCachePath: filepath.Join(t.TempDir(), "snap.json"),
		QuarantineTTL:     10 * time.Second,
	}, disc, prometheus.NewRegistry())
	require.NoError(t, err)
	require.NoError(t, rtr.ApplySnapshot(&snapshotModel.Snapshot{
		Version: 1,
		Hash:    "rr1",
		Services: []snapshotModel.ServiceRoute{
			{
				Id:           1,
				Alias:        "order",
				Kind:         constant.SvcKindK8s,
				K8sNamespace: "prod",
				K8sService:   "order",
				GrpcPort:     int32(portNum),
				HttpPort:     int32(portNum),
				Enabled:      true,
			},
		},
	}, false))
	require.NoError(t, rtr.Start())
	defer func() { _ = rtr.Stop(5 * time.Second) }()

	// Один стандартный pick_first gRPC клиент!
	conn, err := appCommon.NewGrpcClientConn(
		rtr.ProxyAddr(),
		false,
		"",
		"",
		"",
		grpc.WithAuthority("order.spine.dev.local"),
	)
	require.NoError(t, err)
	defer conn.Close()
	client := spine_v1.NewUsrServiceClient(conn)

	// 1. Проверяем равномерный round-robin по обоим подам для ОДНОГО gRPC-коннекта!
	for i := range 10 {
		_, callErr := client.Get(context.Background(), &spine_v1.UsrGetReq{Id: int64(i + 1)})
		require.NoError(t, callErr)
	}
	assert.Equal(t, int64(5), impl1.hits.Load())
	assert.Equal(t, int64(5), impl2.hits.Load())

	// 2. Внезапно убиваем pod-v4 (без удаления из EndpointSlices — имитация лага k8s при деплое без preStop!)
	// Поднимем на [::1] параллельно HTTP сервер на другом общем порту для проверки POST failover с потоковым телом,
	// а на gRPC сразу проверим 10 gRPC запросов при мёртвом 127.0.0.1!
	srv1.Stop()
	_ = lis1.Close()

	for i := range 10 {
		rep, callErr := client.Get(context.Background(), &spine_v1.UsrGetReq{Id: int64(100 + i)})
		require.NoError(t, callErr, "expected instant TCP failover on dead pod without error")
		assert.Equal(t, "served-by-pod-v6", rep.GetName())
	}

	// 3. Проверка TCP failover для HTTP POST с потоковым io.Reader телом (без GetBody и без буферизации!)
	httpLisAlive, err := net.Listen("tcp6", "[::1]:0")
	require.NoError(t, err)
	defer httpLisAlive.Close()
	_, hPortStr, err := net.SplitHostPort(httpLisAlive.Addr().String())
	require.NoError(t, err)
	hPort, _ := strconv.Atoi(hPortStr)

	// Убедимся, что 127.0.0.1:hPort закрыт (connection refused): резервируем и сразу закрываем
	deadLis, err := net.Listen("tcp4", "127.0.0.1:"+hPortStr)
	if err == nil {
		_ = deadLis.Close()
		httpSrv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(b)
			}),
		}
		go func() { _ = httpSrv.Serve(httpLisAlive) }()
		defer httpSrv.Close()

		disc.SetPods("prod", "pay", []string{"127.0.0.1", "::1"})
		require.NoError(t, rtr.ApplySnapshot(&snapshotModel.Snapshot{
			Version: 2,
			Hash:    "rr2",
			Services: []snapshotModel.ServiceRoute{
				{
					Id:           2,
					Alias:        "pay",
					Kind:         constant.SvcKindK8s,
					K8sNamespace: "prod",
					K8sService:   "pay",
					HttpPort:     int32(hPort),
					Enabled:      true,
				},
			},
		}, false))

		hc := newTestHTTPClient()
		for i := range 6 {
			want := fmt.Appendf(nil, "stream-payload-%d", i)
			// io.NopCloser(&pureStreamReader{}) не даёт net/http создать req.GetBody!
			req, rErr := http.NewRequest(http.MethodPost, "http://"+rtr.ProxyAddr()+"/pay", io.NopCloser(&pureStreamReader{data: want}))
			require.NoError(t, rErr)
			req.Host = "pay.spine.dev.local"
			resp, dErr := hc.Do(req)
			require.NoError(t, dErr)
			got, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, want, got)
		}
	}
}

func findGaugeValue(mfs []*dto.MetricFamily, name string) float64 {
	for _, mf := range mfs {
		if mf.GetName() == name && len(mf.GetMetric()) > 0 {
			return mf.GetMetric()[0].GetGauge().GetValue()
		}
	}
	return -1
}

func findCounterValue(mfs []*dto.MetricFamily, name string, labels map[string]string) float64 {
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if matchLabels(m.GetLabel(), labels) {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func findHistogramSum(mfs []*dto.MetricFamily, name string, labels map[string]string) (sum float64, count uint64) {
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if matchLabels(m.GetLabel(), labels) {
				h := m.GetHistogram()
				return h.GetSampleSum(), h.GetSampleCount()
			}
		}
	}
	return 0, 0
}

func matchLabels(pairs []*dto.LabelPair, want map[string]string) bool {
	if len(pairs) < len(want) {
		return false
	}
	got := make(map[string]string, len(pairs))
	for _, p := range pairs {
		got[p.GetName()] = p.GetValue()
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

func TestRouter_EdgeGatewayIntegration_XForwardedAndWebSocketUpgrade(t *testing.T) {
	var mu sync.Mutex
	var lastXFF, lastXFP, lastXFH, lastHost string

	backendLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer backendLis.Close()

	backendSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			lastXFF = r.Header.Get("X-Forwarded-For")
			lastXFP = r.Header.Get("X-Forwarded-Proto")
			lastXFH = r.Header.Get("X-Forwarded-Host")
			lastHost = r.Host
			mu.Unlock()

			if r.URL.Path == "/ws" && r.Header.Get("Upgrade") == "websocket" {
				rc := http.NewResponseController(w)
				conn, brw, hErr := rc.Hijack()
				if hErr != nil {
					http.Error(w, hErr.Error(), http.StatusInternalServerError)
					return
				}
				defer conn.Close()

				_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
				_ = brw.Flush()

				buf := make([]byte, 64)
				for {
					n, rErr := brw.Read(buf)
					if n > 0 {
						_, _ = conn.Write(append([]byte("echo:"), buf[:n]...))
					}
					if rErr != nil {
						return
					}
				}
			}

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}),
	}
	go func() { _ = backendSrv.Serve(backendLis) }()
	defer backendSrv.Close()

	_, portStr, err := net.SplitHostPort(backendLis.Addr().String())
	require.NoError(t, err)
	upPort, err := strconv.Atoi(portStr)
	require.NoError(t, err)

	disc := newFakeDiscovery()
	disc.SetCaller("127.0.0.1", "ruto-gateway")
	disc.SetPods("default", "ws-svc", []string{"127.0.0.1"})

	reg := prometheus.NewRegistry()
	rtr, err := routerSvc.New(routerSvc.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		SnapshotCachePath: filepath.Join(t.TempDir(), "snap.json"),
		MaxConnsPerHost:   128,
	}, disc, reg)
	require.NoError(t, rtr.ApplySnapshot(&snapshotModel.Snapshot{
		Version: 1,
		Hash:    "ws1",
		Services: []snapshotModel.ServiceRoute{
			{
				Id:           1,
				Alias:        "ws-svc",
				Kind:         constant.SvcKindK8s,
				K8sNamespace: "default",
				K8sService:   "ws-svc",
				HttpPort:     int32(upPort),
				Enabled:      true,
			},
		},
	}, false))
	require.NoError(t, rtr.Start())
	defer func() { _ = rtr.Stop(5 * time.Second) }()

	// 1. Прямой внутренний вызов без входящих X-Forwarded-*
	hc := newTestHTTPClient()
	directReq, err := http.NewRequest(http.MethodGet, "http://"+rtr.ProxyAddr()+"/ping", nil)
	require.NoError(t, err)
	directReq.Host = "ws-svc.spine.dev.local"
	directResp, err := hc.Do(directReq)
	require.NoError(t, err)
	_ = directResp.Body.Close()
	require.Equal(t, http.StatusOK, directResp.StatusCode)

	mu.Lock()
	assert.Equal(t, "127.0.0.1", lastXFF)
	assert.Equal(t, "http", lastXFP)
	assert.Equal(t, "ws-svc.spine.dev.local", lastXFH)
	assert.Equal(t, "ws-svc.spine.dev.local", lastHost)
	mu.Unlock()

	// 2. Имитация ruto-gateway перед spine-router (каскадный ReverseProxy)
	spineTargetURL, err := url.Parse("http://" + rtr.ProxyAddr())
	require.NoError(t, err)
	rutoProxy := &httputil.ReverseProxy{
		Transport: hc.Transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(spineTargetURL)
			pr.Out.Host = "ws-svc.spine.dev.local"
			pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
			pr.SetXForwarded()
			for _, name := range []string{"X-Forwarded-Proto", "X-Forwarded-Host"} {
				if vals := pr.In.Header.Values(name); len(vals) > 0 {
					pr.Out.Header[name] = vals
				}
			}
		},
	}
	rutoEdgeSrv := httptest.NewServer(rutoProxy)
	defer rutoEdgeSrv.Close()

	edgeReq, err := http.NewRequest(http.MethodGet, rutoEdgeSrv.URL+"/ping", nil)
	require.NoError(t, err)
	edgeReq.Header.Set("X-Forwarded-For", "85.117.10.20")
	edgeReq.Header.Set("X-Forwarded-Proto", "https")
	edgeReq.Header.Set("X-Forwarded-Host", "api.test.mdev.kz")
	edgeResp, err := hc.Do(edgeReq)
	require.NoError(t, err)
	_ = edgeResp.Body.Close()
	require.Equal(t, http.StatusOK, edgeResp.StatusCode)

	mu.Lock()
	assert.Equal(t, "85.117.10.20, 127.0.0.1, 127.0.0.1", lastXFF)
	assert.Equal(t, "https", lastXFP)
	assert.Equal(t, "api.test.mdev.kz", lastXFH)
	mu.Unlock()

	// 3. Двунаправленный WebSocket Upgrade (101 Switching Protocols) через rutoEdge -> spine-router -> backend
	_, edgeAddr, _ := strings.Cut(rutoEdgeSrv.URL, "http://")
	rawConn, err := net.DialTimeout("tcp", edgeAddr, 2*time.Second)
	require.NoError(t, err)
	defer rawConn.Close()
	_ = rawConn.SetDeadline(time.Now().Add(5 * time.Second))

	upgradeReq := "GET /ws HTTP/1.1\r\n" +
		"Host: api.test.mdev.kz\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: websocket\r\n" +
		"X-Forwarded-For: 85.117.10.20\r\n" +
		"X-Forwarded-Proto: https\r\n" +
		"X-Forwarded-Host: api.test.mdev.kz\r\n\r\n"
	_, err = rawConn.Write([]byte(upgradeReq))
	require.NoError(t, err)

	respBuf := make([]byte, 512)
	n, err := rawConn.Read(respBuf)
	require.NoError(t, err)
	require.Contains(t, string(respBuf[:n]), "101 Switching Protocols")

	for _, msg := range []string{"frame-1", "frame-2"} {
		_, err = rawConn.Write([]byte(msg))
		require.NoError(t, err)
		rn, rErr := rawConn.Read(respBuf)
		require.NoError(t, rErr)
		assert.Equal(t, "echo:"+msg, string(respBuf[:rn]))
	}
	_ = rawConn.Close()

	// Ждём финализации метрики после закрытия upgraded-соединения
	require.Eventually(t, func() bool {
		mfs, gErr := reg.Gather()
		if gErr != nil {
			return false
		}
		return findCounterValue(mfs, "spine_request_total", map[string]string{
			"protocol": "http",
			"caller":   "ruto-gateway",
			"target":   "ws-svc",
			"status":   "ok",
			"code":     "101",
		}) == 1
	}, 2*time.Second, 20*time.Millisecond)
}

func TestRouter_StaleKeepAliveFailoverOnStreamingPost(t *testing.T) {
	lis1, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	_, portStr, err := net.SplitHostPort(lis1.Addr().String())
	require.NoError(t, err)

	lis2, err := net.Listen("tcp6", "[::1]:"+portStr)
	if err != nil {
		_ = lis1.Close()
		t.Skipf("ipv6 loopback [::1] on same port unavailable: %v", err)
	}
	portNum, _ := strconv.Atoi(portStr)

	newEchoSrv := func(tag string) *http.Server {
		return &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(append([]byte(tag+":"), b...))
			}),
		}
	}
	srv1 := newEchoSrv("pod1")
	srv2 := newEchoSrv("pod2")
	go func() { _ = srv1.Serve(lis1) }()
	go func() { _ = srv2.Serve(lis2) }()
	defer srv1.Close()
	defer srv2.Close()

	disc := newFakeDiscovery()
	disc.SetPods("prod", "checkout", []string{"127.0.0.1", "::1"})

	rtr, err := routerSvc.New(routerSvc.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		SnapshotCachePath: filepath.Join(t.TempDir(), "snap.json"),
		QuarantineTTL:     10 * time.Second,
	}, disc, prometheus.NewRegistry())
	require.NoError(t, err)
	require.NoError(t, rtr.ApplySnapshot(&snapshotModel.Snapshot{
		Version: 1,
		Hash:    "ka1",
		Services: []snapshotModel.ServiceRoute{
			{
				Id:           1,
				Alias:        "checkout",
				Kind:         constant.SvcKindK8s,
				K8sNamespace: "prod",
				K8sService:   "checkout",
				HttpPort:     int32(portNum),
				Enabled:      true,
			},
		},
	}, false))
	require.NoError(t, rtr.Start())
	defer func() { _ = rtr.Stop(5 * time.Second) }()

	hc := newTestHTTPClient()

	// 1. Прогреваем пул keep-alive соединений роутера к обоим подам
	for i := range 6 {
		payload := fmt.Appendf(nil, "warm-%d", i)
		req, rErr := http.NewRequest(http.MethodPost, "http://"+rtr.ProxyAddr()+"/orders", io.NopCloser(&pureStreamReader{data: payload}))
		require.NoError(t, rErr)
		req.Host = "checkout.spine.dev.local"
		resp, dErr := hc.Do(req)
		require.NoError(t, dErr)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	}

	// 2. Штатно закрываем pod1 (Shutdown закрывает его idle keep-alive сокеты с FIN, пока pod1 ещё числится в discovery)
	shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	require.NoError(t, srv1.Shutdown(shCtx))
	cancel()

	// 3. Немедленно шлём неидемпотентные потоковые POST-запросы без GetBody: ни один не должен упасть в 502!
	for i := range 10 {
		payload := fmt.Appendf(nil, `{"order":%d}`, i)
		req, rErr := http.NewRequest(http.MethodPost, "http://"+rtr.ProxyAddr()+"/orders", io.NopCloser(&pureStreamReader{data: payload}))
		require.NoError(t, rErr)
		req.Host = "checkout.spine.dev.local"
		resp, dErr := hc.Do(req)
		require.NoError(t, dErr)
		got, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "pod2:"+string(payload), string(got))
	}
}

type slowChunkReader struct {
	chunks int
	sent   int
	delay  time.Duration
}

func (r *slowChunkReader) Read(p []byte) (int, error) {
	if r.sent >= r.chunks {
		return 0, io.EOF
	}
	time.Sleep(r.delay)
	r.sent++
	n := copy(p, "chunk-data;")
	return n, nil
}

func TestRouter_TTFBExcludesBodyDownloadAndUpload(t *testing.T) {
	upstreamLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer upstreamLis.Close()

	upstreamSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/download":
				time.Sleep(15 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				for range 3 {
					time.Sleep(60 * time.Millisecond)
					_, _ = w.Write([]byte("stream-part\n"))
					if f, ok := w.(http.Flusher); ok {
						f.Flush()
					}
				}
			case "/upload":
				_, _ = io.Copy(io.Discard, r.Body)
				time.Sleep(10 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("uploaded"))
			}
		}),
	}
	go func() { _ = upstreamSrv.Serve(upstreamLis) }()
	defer upstreamSrv.Close()

	_, portStr, err := net.SplitHostPort(upstreamLis.Addr().String())
	require.NoError(t, err)
	upPort, _ := strconv.Atoi(portStr)

	disc := newFakeDiscovery()
	disc.SetCaller("127.0.0.1", "media-caller")
	disc.SetPods("prod", "storage", []string{"127.0.0.1"})

	reg := prometheus.NewRegistry()
	rtr, err := routerSvc.New(routerSvc.Config{
		ProxyAddr:         "127.0.0.1:0",
		SpineDomain:       "spine.dev.local",
		SnapshotCachePath: filepath.Join(t.TempDir(), "snap.json"),
	}, disc, reg)
	require.NoError(t, err)
	require.NoError(t, rtr.ApplySnapshot(&snapshotModel.Snapshot{
		Version: 1,
		Hash:    "ttfb1",
		Services: []snapshotModel.ServiceRoute{
			{
				Id:           1,
				Alias:        "storage",
				Kind:         constant.SvcKindK8s,
				K8sNamespace: "prod",
				K8sService:   "storage",
				HttpPort:     int32(upPort),
				Enabled:      true,
			},
		},
	}, false))
	require.NoError(t, rtr.Start())
	defer func() { _ = rtr.Stop(5 * time.Second) }()

	hc := newTestHTTPClient()

	// 1. Быстрый TTFB (~15ms), но долгое скачивание тела ответа (~195ms)
	dlReq, err := http.NewRequest(http.MethodGet, "http://"+rtr.ProxyAddr()+"/download", nil)
	require.NoError(t, err)
	dlReq.Host = "storage.spine.dev.local"
	dlResp, err := hc.Do(dlReq)
	require.NoError(t, err)
	_, err = io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, dlResp.StatusCode)

	// 2. Медленный upload тела запроса клиентом (~150ms), но быстрый ответ сервиса (~10ms)
	upReq, err := http.NewRequest(http.MethodPost, "http://"+rtr.ProxyAddr()+"/upload", &slowChunkReader{
		chunks: 3,
		delay:  50 * time.Millisecond,
	})
	require.NoError(t, err)
	upReq.Host = "storage.spine.dev.local"
	upResp, err := hc.Do(upReq)
	require.NoError(t, err)
	_, err = io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, upResp.StatusCode)

	mfs, err := reg.Gather()
	require.NoError(t, err)

	dlLabels := map[string]string{
		"protocol": "http",
		"caller":   "media-caller",
		"target":   "storage",
		"method":   "GET /download",
	}
	dlTTFB, dlTTFBCount := findHistogramSum(mfs, "spine_upstream_ttfb_seconds", dlLabels)
	dlTotal, dlTotalCount := findHistogramSum(mfs, "spine_upstream_duration_seconds", dlLabels)
	require.Equal(t, uint64(1), dlTTFBCount)
	require.Equal(t, uint64(1), dlTotalCount)
	assert.Less(t, dlTTFB, 0.09, "TTFB must exclude body download duration")
	assert.GreaterOrEqual(t, dlTotal, 0.18, "total upstream duration must include body download")

	upLabels := map[string]string{
		"protocol": "http",
		"caller":   "media-caller",
		"target":   "storage",
		"method":   "POST /upload",
	}
	upTTFB, upTTFBCount := findHistogramSum(mfs, "spine_upstream_ttfb_seconds", upLabels)
	upTotal, upTotalCount := findHistogramSum(mfs, "spine_upstream_duration_seconds", upLabels)
	require.Equal(t, uint64(1), upTTFBCount)
	require.Equal(t, uint64(1), upTotalCount)
	assert.Less(t, upTTFB, 0.08, "TTFB must exclude client request body upload duration")
	assert.GreaterOrEqual(t, upTotal, 0.15, "total upstream duration includes full RoundTrip")

	// Проверяем, что гистограммы экспонируются только в нативном формате (без классических _bucket)
	for _, metricName := range []string{"spine_upstream_ttfb_seconds", "spine_upstream_duration_seconds", "spine_proxy_overhead_seconds"} {
		found := false
		for _, mf := range mfs {
			if mf.GetName() != metricName {
				continue
			}
			for _, m := range mf.GetMetric() {
				found = true
				h := m.GetHistogram()
				require.NotNil(t, h, metricName)
				assert.Empty(t, h.GetBucket(), "%s must not emit classic buckets", metricName)
				assert.Greater(t, h.GetSchema(), int32(0), "%s must expose native histogram schema", metricName)
			}
		}
		assert.True(t, found, "expected native histogram metric %s", metricName)
	}
}
