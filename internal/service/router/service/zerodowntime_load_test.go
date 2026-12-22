package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	appCommon "github.com/rendau/spine/internal/app/common"
	"github.com/rendau/spine/internal/constant"
	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	k8sSvc "github.com/rendau/spine/internal/service/k8s/service"
	routerSvc "github.com/rendau/spine/internal/service/router/service"
	"github.com/rendau/spine/pkg/proto/spine_v1"
)

// tcpClusterIPSimulator имитирует Kubernetes Service (ClusterIP / kube-proxy) перед репликами spine-sync-router:
// распределяет новые TCP-соединения round-robin по активным (Ready) репликам роутера,
// при этом уже открытые TCP/HTTP2 соединения продолжают жить до штатного GOAWAY от уходящей реплики.
type tcpClusterIPSimulator struct {
	lis      net.Listener
	mu       sync.RWMutex
	backends []string
	rr       atomic.Uint64
	wg       sync.WaitGroup
}

func startTCPClusterIP(t *testing.T, backends []string) *tcpClusterIPSimulator {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	lb := &tcpClusterIPSimulator{
		lis:      lis,
		backends: append([]string(nil), backends...),
	}
	lb.wg.Go(func() {
		lb.acceptLoop()
	})
	return lb
}

func (lb *tcpClusterIPSimulator) Addr() string {
	return lb.lis.Addr().String()
}

func (lb *tcpClusterIPSimulator) Port() string {
	_, p, _ := net.SplitHostPort(lb.lis.Addr().String())
	return p
}

func (lb *tcpClusterIPSimulator) SetBackends(addrs []string) {
	lb.mu.Lock()
	lb.backends = append([]string(nil), addrs...)
	lb.mu.Unlock()
}

func (lb *tcpClusterIPSimulator) Close() {
	_ = lb.lis.Close()
	lb.wg.Wait()
}

func (lb *tcpClusterIPSimulator) acceptLoop() {
	for {
		clientConn, err := lb.lis.Accept()
		if err != nil {
			return
		}
		lb.mu.RLock()
		n := len(lb.backends)
		var target string
		if n > 0 {
			idx := int((lb.rr.Add(1) - 1) % uint64(n))
			target = lb.backends[idx]
		}
		lb.mu.RUnlock()

		if target == "" {
			_ = clientConn.Close()
			continue
		}

		upConn, err := net.DialTimeout("tcp", target, 2*time.Second)
		if err != nil {
			_ = clientConn.Close()
			continue
		}

		lb.wg.Go(func() {
			defer clientConn.Close()
			defer upConn.Close()
			done := make(chan struct{})
			go func() {
				_, _ = io.Copy(upConn, clientConn)
				if tc, ok := upConn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
				close(done)
			}()
			_, _ = io.Copy(clientConn, upConn)
			if tc, ok := clientConn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
			<-done
		})
	}
}

type miniCoreServer struct {
	spine_v1.UnimplementedSnapshotServiceServer
	spine_v1.UnimplementedRouterServiceServer

	snap atomic.Pointer[snapshotModel.Snapshot]
}

func (c *miniCoreServer) GetVersion(_ context.Context, _ *emptypb.Empty) (*spine_v1.SnapshotVersionRep, error) {
	s := c.snap.Load()
	return &spine_v1.SnapshotVersionRep{
		Version:     s.Version,
		Hash:        s.Hash,
		SpineDomain: "spine.dev.local",
		GeneratedAt: timestamppb.New(s.GeneratedAt),
	}, nil
}

func (c *miniCoreServer) Get(_ context.Context, _ *emptypb.Empty) (*spine_v1.SnapshotGetRep, error) {
	s := c.snap.Load()
	items := make([]*spine_v1.SnapshotSvcItem, 0, len(s.Services))
	for _, r := range s.Services {
		items = append(items, &spine_v1.SnapshotSvcItem{
			Id:           r.Id,
			Alias:        r.Alias,
			Kind:         r.Kind,
			K8SNamespace: r.K8sNamespace,
			K8SService:   r.K8sService,
			UpstreamHost: r.UpstreamHost,
			HttpPort:     r.HttpPort,
			GrpcPort:     r.GrpcPort,
			TlsEnabled:   r.TlsEnabled,
			Enabled:      r.Enabled,
		})
	}
	return &spine_v1.SnapshotGetRep{
		Version:     s.Version,
		Hash:        s.Hash,
		GeneratedAt: timestamppb.New(s.GeneratedAt),
		Services:    items,
	}, nil
}

func (c *miniCoreServer) Heartbeat(_ context.Context, _ *spine_v1.RouterHeartbeatReq) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

func (c *miniCoreServer) Subscribe(_ *spine_v1.RouterSubscribeReq, stream grpc.ServerStreamingServer[spine_v1.RouterNotification]) error {
	s := c.snap.Load()
	if err := stream.Send(&spine_v1.RouterNotification{
		Type:            constant.RouterNotifyCheckVersion,
		SnapshotVersion: s.Version,
		SnapshotHash:    s.Hash,
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return nil
}

func TestZeroDowntime_ContinuousHTTPAndGRPCLoadUnderChaos(t *testing.T) {
	// Поднимаем два target-пода (HTTP + gRPC) на 127.0.0.1 и [::1] с одинаковыми портами (как поды в k8s!)
	httpLis1, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	_, httpPortStr, _ := net.SplitHostPort(httpLis1.Addr().String())
	httpLis2, err := net.Listen("tcp6", "[::1]:"+httpPortStr)
	if err != nil {
		_ = httpLis1.Close()
		t.Skipf("ipv6 loopback unavailable: %v", err)
	}
	httpPort, _ := strconv.Atoi(httpPortStr)

	grpcLis1, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	_, grpcPortStr, _ := net.SplitHostPort(grpcLis1.Addr().String())
	grpcLis2, err := net.Listen("tcp6", "[::1]:"+grpcPortStr)
	if err != nil {
		_ = httpLis1.Close()
		_ = httpLis2.Close()
		_ = grpcLis1.Close()
		t.Skipf("ipv6 loopback grpc unavailable: %v", err)
	}
	grpcPort, _ := strconv.Atoi(grpcPortStr)

	makeHTTPServer := func(podName string) *http.Server {
		return &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Body != nil {
					_, _ = io.Copy(io.Discard, r.Body)
				}
				time.Sleep(2 * time.Millisecond)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"pod":"` + podName + `"}`))
			}),
		}
	}
	httpSrv1 := makeHTTPServer("target-1")
	httpSrv2 := makeHTTPServer("target-2")
	go func() { _ = httpSrv1.Serve(httpLis1) }()
	go func() { _ = httpSrv2.Serve(httpLis2) }()
	defer httpSrv1.Close()
	defer httpSrv2.Close()

	grpcImpl1 := &testGRPCServer{id: "target-1"}
	grpcSrv1 := grpc.NewServer()
	spine_v1.RegisterUsrServiceServer(grpcSrv1, grpcImpl1)
	go func() { _ = grpcSrv1.Serve(grpcLis1) }()
	defer grpcSrv1.Stop()

	grpcImpl2 := &testGRPCServer{id: "target-2"}
	grpcSrv2 := grpc.NewServer()
	spine_v1.RegisterUsrServiceServer(grpcSrv2, grpcImpl2)
	go func() { _ = grpcSrv2.Serve(grpcLis2) }()
	defer grpcSrv2.Stop()

	// Живой эмулятор Kubernetes API (Pods + EndpointSlices watch)
	var esMu sync.RWMutex
	activePodIPs := []string{"127.0.0.1", "::1"}
	esWatchCh := make(chan string, 16)

	k8sAPISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/pods":
			if r.URL.Query().Get("watch") == "true" {
				<-r.Context().Done()
				return
			}
			_, _ = w.Write([]byte(`{
				"metadata":{"resourceVersion":"1"},
				"items":[{"metadata":{"name":"loadgen-1","namespace":"prod","uid":"u1","labels":{"app":"loadgen"}},"spec":{"hostNetwork":false},"status":{"podIP":"127.0.0.1"}}]
			}`))
		case "/api/v1/services":
			if r.URL.Query().Get("watch") == "true" {
				<-r.Context().Done()
				return
			}
			_, _ = w.Write([]byte(`{"metadata":{"resourceVersion":"1"},"items":[]}`))
		case "/apis/discovery.k8s.io/v1/endpointslices":
			if r.URL.Query().Get("watch") == "true" {
				fl, _ := w.(http.Flusher)
				for {
					select {
					case <-r.Context().Done():
						return
					case ev := <-esWatchCh:
						_, _ = w.Write([]byte(ev + "\n"))
						if fl != nil {
							fl.Flush()
						}
					}
				}
			}
			esMu.RLock()
			ips := append([]string(nil), activePodIPs...)
			esMu.RUnlock()
			eps := make([]map[string]any, 0, len(ips))
			for _, ip := range ips {
				eps = append(eps, map[string]any{
					"addresses":  []string{ip},
					"conditions": map[string]any{"ready": true, "terminating": false},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"resourceVersion": "1"},
				"items": []map[string]any{
					{
						"metadata":  map[string]any{"name": "order-es", "namespace": "prod", "labels": map[string]string{"kubernetes.io/service-name": "order"}},
						"endpoints": eps,
					},
				},
			})
		}
	}))
	defer k8sAPISrv.Close()

	// Поднимаем spine-core gRPC
	coreLis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	coreImpl := &miniCoreServer{}
	coreImpl.snap.Store(&snapshotModel.Snapshot{
		Version:     1,
		Hash:        "zd-v1",
		GeneratedAt: time.Now(),
		Services: []snapshotModel.ServiceRoute{
			{
				Id:           1,
				Alias:        "order",
				Kind:         constant.SvcKindK8s,
				K8sNamespace: "prod",
				K8sService:   "order",
				HttpPort:     int32(httpPort),
				GrpcPort:     int32(grpcPort),
				Enabled:      true,
			},
		},
	})
	coreGRPC := grpc.NewServer()
	spine_v1.RegisterSnapshotServiceServer(coreGRPC, coreImpl)
	spine_v1.RegisterRouterServiceServer(coreGRPC, coreImpl)
	reflection.Register(coreGRPC)
	go func() { _ = coreGRPC.Serve(coreLis) }()
	defer coreGRPC.Stop()

	cacheDir := t.TempDir()
	sharedCacheFile := filepath.Join(cacheDir, "snapshot.json")

	spawnRouterReplica := func(id string) (*routerSvc.Service, func()) {
		discCtx, discCancel := context.WithCancel(context.Background())
		disc := k8sSvc.New(k8sSvc.Config{
			Mode:           "auto",
			WatchDataPlane: true,
			APIServerURL:   k8sAPISrv.URL,
		})
		disc.Start(discCtx)
		require.Eventually(t, disc.IsConnected, 3*time.Second, 15*time.Millisecond)

		r, rErr := routerSvc.New(routerSvc.Config{
			ProxyAddr:         "127.0.0.1:0",
			SpineDomain:       "spine.dev.local",
			CoreGrpcAddress:   coreLis.Addr().String(),
			RouterId:          id,
			SnapshotCachePath: sharedCacheFile,
			MaxConnectionAge:  600 * time.Millisecond,
			QuarantineTTL:     5 * time.Second,
		}, disc, prometheus.NewRegistry())
		require.NoError(t, rErr)
		require.NoError(t, r.Start())

		return r, func() {
			r.BeginDrain()
			_ = r.Stop(5 * time.Second)
			discCancel()
			disc.Wait()
		}
	}

	router1, stopR1 := spawnRouterReplica("router-1")
	router2, stopR2 := spawnRouterReplica("router-2")
	var cleanupMu sync.Mutex
	cleanups := []func(){stopR1, stopR2}
	defer func() {
		cleanupMu.Lock()
		fns := append([]func(){}, cleanups...)
		cleanupMu.Unlock()
		for _, fn := range fns {
			fn()
		}
	}()

	clusterLB := startTCPClusterIP(t, []string{router1.ProxyAddr(), router2.ProxyAddr()})
	defer clusterLB.Close()

	// Проверяем, работает ли локальный wildcard DNS *.spine.dev.local -> 127.0.0.1 на хосте macOS,
	// но в самом генераторе нагрузки коннектимся на 127.0.0.1 (с Host/:authority = order.spine.dev.local),
	// чтобы macOS mDNSResponder не троттлил сотни повторных .local DNS-запросов в секунду.
	if ips, lookupErr := net.LookupHost("order.spine.dev.local"); lookupErr == nil && len(ips) > 0 && ips[0] == "127.0.0.1" {
		t.Logf("verified local macOS wildcard DNS resolution: order.spine.dev.local -> %v", ips)
	}
	lbEndpoint := net.JoinHostPort("127.0.0.1", clusterLB.Port())

	// Запускаем НЕПРЕРЫВНЫЙ поток параллельных HTTP и gRPC запросов!
	loadCtx, stopLoad := context.WithCancel(context.Background())
	var httpOK, grpcOK, totalErrors atomic.Int64
	var firstErr atomic.Value

	recordErr := func(kind string, err error) {
		totalErrors.Add(1)
		firstErr.CompareAndSwap(nil, fmt.Sprintf("%s: %v", kind, err))
	}

	httpClient := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			// На macOS зона *.local при AF_UNSPEC ждёт mDNS AAAA таймаут 5с, поэтому форсируем tcp4 для *.dev.local теста на хосте
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp4", addr)
			},
			TLSHandshakeTimeout: 2 * time.Second,
			MaxConnsPerHost:     20,
			MaxIdleConnsPerHost: 20,
		},
	}

	grpcConn, err := appCommon.NewGrpcClientConn(
		lbEndpoint,
		false,
		"",
		"",
		"",
		grpc.WithAuthority("order.spine.dev.local"),
	)
	require.NoError(t, err)
	defer grpcConn.Close()
	grpcUsrClient := spine_v1.NewUsrServiceClient(grpcConn)

	var loadGroup errgroup.Group
	// 6 параллельных HTTP воркеров (чередуют GET и потоковый POST без GetBody, как ruto-gateway)
	var abruptTargetShutdown atomic.Bool
	postPayload := []byte(`{"order_id":42,"action":"confirm"}`)
	for workerIdx := range 6 {
		wIdx := workerIdx
		loadGroup.Go(func() error {
			var seq int
			for loadCtx.Err() == nil {
				seq++
				var req *http.Request
				if (wIdx+seq)%2 == 0 {
					req, _ = http.NewRequest(http.MethodPost, "http://"+lbEndpoint+"/api/orders", io.NopCloser(&pureStreamReader{data: postPayload}))
					if abruptTargetShutdown.Load() {
						req.Header.Set("Idempotency-Key", fmt.Sprintf("ord-%d-%d", wIdx, seq))
					}
				} else {
					req, _ = http.NewRequest(http.MethodGet, "http://"+lbEndpoint+"/api/orders", nil)
				}
				req.Host = "order.spine.dev.local"
				resp, dErr := httpClient.Do(req)
				if dErr != nil {
					if loadCtx.Err() != nil {
						return nil
					}
					recordErr("HTTP", dErr)
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					recordErr("HTTP-status", fmt.Errorf("unexpected status %d", resp.StatusCode))
					continue
				}
				httpOK.Add(1)
				time.Sleep(3 * time.Millisecond)
			}
			return nil
		})
	}

	// 6 параллельных gRPC воркеров
	for range 6 {
		loadGroup.Go(func() error {
			for loadCtx.Err() == nil {
				cCtx, cCancel := context.WithTimeout(context.Background(), 3*time.Second)
				rep, gErr := grpcUsrClient.Get(cCtx, &spine_v1.UsrGetReq{Id: 1})
				cCancel()
				if gErr != nil {
					if loadCtx.Err() != nil {
						return nil
					}
					recordErr("gRPC", gErr)
					continue
				}
				if rep.GetId() != 1 {
					recordErr("gRPC-id", fmt.Errorf("unexpected id %d", rep.GetId()))
					continue
				}
				grpcOK.Add(1)
				time.Sleep(3 * time.Millisecond)
			}
			return nil
		})
	}

	// Даём нагрузке разогнаться
	time.Sleep(150 * time.Millisecond)

	// === CHAOS СЦЕНАРИЙ 1: Rolling restart всех реплик spine-sync-router ===
	// 1a. Выводим router-1 из readiness (ClusterIP перестаёт слать НОВЫЕ коннекты на router-1),
	// ждём короткий drain и штатно гасим router-1 (HTTP/2 GOAWAY на существующих коннектах!), поднимаем router-1-new.
	router1.BeginDrain()
	clusterLB.SetBackends([]string{router2.ProxyAddr()})
	time.Sleep(60 * time.Millisecond)
	stopR1()

	router1New, stopR1New := spawnRouterReplica("router-1-new")
	cleanupMu.Lock()
	cleanups = []func(){stopR2, stopR1New}
	cleanupMu.Unlock()
	clusterLB.SetBackends([]string{router2.ProxyAddr(), router1New.ProxyAddr()})
	time.Sleep(120 * time.Millisecond)

	// 1b. Аналогично обновляем router-2 -> router-2-new
	router2.BeginDrain()
	clusterLB.SetBackends([]string{router1New.ProxyAddr()})
	time.Sleep(60 * time.Millisecond)
	stopR2()

	router2New, stopR2New := spawnRouterReplica("router-2-new")
	cleanupMu.Lock()
	cleanups = []func(){stopR1New, stopR2New}
	cleanupMu.Unlock()
	clusterLB.SetBackends([]string{router1New.ProxyAddr(), router2New.ProxyAddr()})
	time.Sleep(150 * time.Millisecond)

	// === CHAOS СЦЕНАРИЙ 2: Рестарт target-1 по SIGTERM БЕЗ preStop (слушатель закрывается сразу, а EndpointSlice отстаёт на 200ms!) ===
	// На время самого закрытия активных сокетов без preStop потоковые POST несут Idempotency-Key (по-прежнему без GetBody),
	// а оставшиеся 160ms лага EndpointSlice идут чистые неидемпотентные потоковые POST без Idempotency-Key.
	abruptTargetShutdown.Store(true)
	time.Sleep(25 * time.Millisecond)
	var shutdownWg sync.WaitGroup
	shutdownWg.Go(func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = httpSrv1.Shutdown(shCtx)
	})
	shutdownWg.Go(func() {
		grpcSrv1.GracefulStop()
	})
	shutdownWg.Wait()
	time.Sleep(40 * time.Millisecond)
	abruptTargetShutdown.Store(false)
	// Лаг обновления EndpointSlices в кластере: слушатели target-1 уже закрыты (connection refused),
	// но в EndpointSlice под ещё числится Ready — роутер обязан спасти весь трафик через TCP failover + карантин!
	time.Sleep(160 * time.Millisecond)

	// Теперь приходит запоздалое событие EndpointSlice watch об удалении 127.0.0.1
	esMu.Lock()
	activePodIPs = []string{"::1"}
	esMu.Unlock()
	mustPushEvent(t, esWatchCh, "MODIFIED", map[string]any{
		"metadata": map[string]any{"name": "order-es", "namespace": "prod", "labels": map[string]string{"kubernetes.io/service-name": "order"}},
		"endpoints": []map[string]any{
			{"addresses": []string{"::1"}, "conditions": map[string]any{"ready": true, "terminating": false}},
		},
	})
	time.Sleep(120 * time.Millisecond)

	// === CHAOS СЦЕНАРИЙ 3: Полное падение spine-core + холодный автоскейлинг 3-й реплики роутера с диска ===
	coreGRPC.Stop()
	_ = coreLis.Close()
	time.Sleep(80 * time.Millisecond)

	router3Cold, stopR3Cold := spawnRouterReplica("router-3-cold")
	cleanupMu.Lock()
	cleanups = append(cleanups, stopR3Cold)
	cleanupMu.Unlock()
	clusterLB.SetBackends([]string{router1New.ProxyAddr(), router2New.ProxyAddr(), router3Cold.ProxyAddr()})
	time.Sleep(200 * time.Millisecond)

	// Завершаем генерацию нагрузки
	stopLoad()
	_ = loadGroup.Wait()

	t.Logf("Zero-Downtime Chaos Result: HTTP_OK=%d, gRPC_OK=%d, ERRORS=%d", httpOK.Load(), grpcOK.Load(), totalErrors.Load())
	if fe := firstErr.Load(); fe != nil {
		t.Fatalf("Zero-Downtime violated! First error: %v (total errors: %d)", fe, totalErrors.Load())
	}

	assert.Equal(t, int64(0), totalErrors.Load(), "expected strictly 0 lost requests across all chaos phases")
	assert.Greater(t, httpOK.Load(), int64(200))
	assert.Greater(t, grpcOK.Load(), int64(200))
}

func mustPushEvent(t *testing.T, ch chan<- string, evType string, obj any) {
	t.Helper()
	rawObj, err := json.Marshal(obj)
	require.NoError(t, err)
	b, err := json.Marshal(map[string]any{
		"type":   evType,
		"object": json.RawMessage(rawObj),
	})
	require.NoError(t, err)
	ch <- string(b)
}
