package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	k8sSvc "github.com/rendau/spine/internal/service/k8s/service"
)

func TestK8sDiscovery_PodsHostNetworkUIDRaceAndEndpointSlices(t *testing.T) {
	podWatchEvents := make(chan string, 16)
	esWatchEvents := make(chan string, 16)
	var esListCalls atomic.Int32

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-sa-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/api/v1/pods":
			if r.URL.Query().Get("watch") == "true" {
				w.Header().Set("Content-Type", "application/json")
				flusher, _ := w.(http.Flusher)
				for {
					select {
					case <-r.Context().Done():
						return
					case ev, ok := <-podWatchEvents:
						if !ok {
							return
						}
						_, _ = w.Write([]byte(ev + "\n"))
						if flusher != nil {
							flusher.Flush()
						}
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"metadata": {"resourceVersion": "100"},
				"items": [
					{
						"metadata": {"name": "node-exporter-xyz", "namespace": "monitoring", "uid": "uid-host", "labels": {"app": "node-exporter"}},
						"spec": {"hostNetwork": true},
						"status": {"podIP": "192.168.1.10"}
					},
					{
						"metadata": {
							"name": "order-api-7f9c8d6b4-abc12",
							"namespace": "prod",
							"uid": "uid-old",
							"labels": {"pod-template-hash": "7f9c8d6b4"},
							"ownerReferences": [{"kind": "ReplicaSet", "name": "order-api-7f9c8d6b4"}]
						},
						"spec": {"hostNetwork": false},
						"status": {"podIP": "10.244.1.15"}
					},
					{
						"metadata": {
							"name": "billing-0",
							"namespace": "prod",
							"uid": "uid-billing",
							"labels": {"app.kubernetes.io/name": "billing-core", "app": "legacy-billing"}
						},
						"spec": {"hostNetwork": false},
						"status": {"podIP": "10.244.1.20"}
					}
				]
			}`))

		case "/apis/discovery.k8s.io/v1/endpointslices":
			if r.URL.Query().Get("watch") == "true" {
				w.Header().Set("Content-Type", "application/json")
				flusher, _ := w.(http.Flusher)
				for {
					select {
					case <-r.Context().Done():
						return
					case ev, ok := <-esWatchEvents:
						if !ok {
							return
						}
						if ev == "CLOSE" {
							return
						}
						_, _ = w.Write([]byte(ev + "\n"))
						if flusher != nil {
							flusher.Flush()
						}
					}
				}
			}

			callNum := esListCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if callNum == 1 {
				_, _ = w.Write([]byte(`{
					"metadata": {"resourceVersion": "200"},
					"items": [
						{
							"metadata": {"name": "pay-slice-1", "namespace": "prod", "labels": {"kubernetes.io/service-name": "pay"}},
							"endpoints": [
								{"addresses": ["10.244.2.1"], "conditions": {"ready": true, "terminating": false}},
								{"addresses": ["10.244.2.2"], "conditions": {"ready": false, "terminating": false}},
								{"addresses": ["10.244.2.3"], "conditions": {"ready": true, "terminating": true}}
							]
						},
						{
							"metadata": {"name": "pay-slice-2", "namespace": "prod", "labels": {"kubernetes.io/service-name": "pay"}},
							"endpoints": [
								{"addresses": ["10.244.2.4"], "conditions": {}}
							]
						}
					]
				}`))
			} else {
				// После 410 Gone пере-LIST отдаёт обновлённый список
				_, _ = w.Write([]byte(`{
					"metadata": {"resourceVersion": "300"},
					"items": [
						{
							"metadata": {"name": "pay-slice-1", "namespace": "prod", "labels": {"kubernetes.io/service-name": "pay"}},
							"endpoints": [
								{"addresses": ["10.244.2.9"], "conditions": {"ready": true}}
							]
						}
					]
				}`))
			}

		case "/api/v1/services":
			if r.URL.Query().Get("watch") == "true" {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"metadata": {"resourceVersion": "50"},
				"items": [
					{
						"metadata": {"name": "kube-dns", "namespace": "kube-system"},
						"spec": {"type": "ClusterIP", "ports": [{"name": "dns", "port": 53, "protocol": "UDP"}]}
					},
					{
						"metadata": {"name": "kubernetes", "namespace": "default"},
						"spec": {"type": "ClusterIP", "ports": [{"name": "https", "port": 443, "protocol": "TCP"}]}
					},
					{
						"metadata": {"name": "order", "namespace": "prod"},
						"spec": {"type": "ClusterIP", "ports": [
							{"name": "http", "port": 80, "protocol": "TCP"},
							{"name": "grpc", "port": 5050, "protocol": "TCP", "appProtocol": "grpc"}
						]}
					}
				]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	svc := k8sSvc.New(k8sSvc.Config{
		Mode:           "auto",
		WatchDataPlane: true,
		APIServerURL:   apiSrv.URL,
		BearerToken:    "test-sa-token",
	})
	require.True(t, svc.IsAvailable())

	ctx, cancel := context.WithCancel(context.Background())
	svc.Start(ctx)
	defer func() {
		cancel()
		svc.Wait()
	}()

	require.Eventually(t, func() bool {
		return svc.IsConnected()
	}, 3*time.Second, 20*time.Millisecond)

	// 1. hostNetwork под обязан игнорироваться
	_, known := svc.ResolveCaller("192.168.1.10:44321")
	assert.False(t, known)

	// 2. ReplicaSet без pod-template-hash -> "order-api", а app.kubernetes.io/name приоритетнее app -> "billing-core"
	caller, known := svc.ResolveCaller("10.244.1.15:51234")
	require.True(t, known)
	assert.Equal(t, "order-api", caller)

	caller, known = svc.ResolveCaller("10.244.1.20:39000")
	require.True(t, known)
	assert.Equal(t, "billing-core", caller)

	// 3. Гонка переиспользования IP: новый под uid-new получил IP 10.244.1.15 до прихода DELETED от uid-old!
	mustPushEvent(t, podWatchEvents, "ADDED", map[string]any{
		"metadata": map[string]any{
			"name":      "payment-worker-1",
			"namespace": "prod",
			"uid":       "uid-new",
			"labels":    map[string]string{"app": "payment"},
		},
		"spec":   map[string]any{"hostNetwork": false},
		"status": map[string]any{"podIP": "10.244.1.15"},
	})

	require.Eventually(t, func() bool {
		c, ok := svc.ResolveCaller("10.244.1.15:40000")
		return ok && c == "payment"
	}, 2*time.Second, 15*time.Millisecond)

	// Теперь долетает запаздывающий DELETED старого пода uid-old с тем же IP 10.244.1.15:
	// запись нового пода uid-new ("payment") НЕ должна удалиться!
	mustPushEvent(t, podWatchEvents, "DELETED", map[string]any{
		"metadata": map[string]any{
			"name":      "order-api-7f9c8d6b4-abc12",
			"namespace": "prod",
			"uid":       "uid-old",
		},
		"status": map[string]any{"podIP": "10.244.1.15"},
	})
	time.Sleep(60 * time.Millisecond)
	caller, known = svc.ResolveCaller("10.244.1.15:40000")
	require.True(t, known)
	assert.Equal(t, "payment", caller)

	// А при удалении самого uid-new запись корректно очищается!
	mustPushEvent(t, podWatchEvents, "DELETED", map[string]any{
		"metadata": map[string]any{
			"name":      "payment-worker-1",
			"namespace": "prod",
			"uid":       "uid-new",
		},
		"status": map[string]any{"podIP": "10.244.1.15"},
	})
	require.Eventually(t, func() bool {
		_, ok := svc.ResolveCaller("10.244.1.15:40000")
		return !ok
	}, 2*time.Second, 15*time.Millisecond)

	// 4. EndpointSlices: склеены два слайса, исключены ready=false (10.244.2.2) и terminating=true (10.244.2.3)
	assert.Equal(t, []string{"10.244.2.1", "10.244.2.4"}, svc.ResolvePodIPs("prod", "pay"))

	// 5. Эмуляция 410 Gone (ERROR event) -> автоматический пере-LIST и обновление состояния до 10.244.2.9
	mustPushEvent(t, esWatchEvents, "ERROR", map[string]any{
		"code":    410,
		"reason":  "Expired",
		"message": "too old resource version",
	})
	esWatchEvents <- "CLOSE"

	require.Eventually(t, func() bool {
		ips := svc.ResolvePodIPs("prod", "pay")
		return len(ips) == 1 && ips[0] == "10.244.2.9"
	}, 3*time.Second, 25*time.Millisecond)

	// 6. ListServices фильтрует kube-system и default/kubernetes
	clusterSvcs, err := svc.ListServices(ctx)
	require.NoError(t, err)
	require.Len(t, clusterSvcs, 1)
	assert.Equal(t, "prod", clusterSvcs[0].Namespace)
	assert.Equal(t, "order", clusterSvcs[0].Name)
	require.Len(t, clusterSvcs[0].Ports, 2)
	assert.Equal(t, int32(80), clusterSvcs[0].Ports[0].Port)
	assert.Equal(t, int32(5050), clusterSvcs[0].Ports[1].Port)
	assert.Equal(t, "grpc", clusterSvcs[0].Ports[1].AppProtocol)
}

func mustPushEvent(t *testing.T, ch chan<- string, evType string, obj any) {
	t.Helper()
	rawObj, err := json.Marshal(obj)
	require.NoError(t, err)
	ev := map[string]any{
		"type":   evType,
		"object": json.RawMessage(rawObj),
	}
	b, err := json.Marshal(ev)
	require.NoError(t, err)
	ch <- string(b)
}
