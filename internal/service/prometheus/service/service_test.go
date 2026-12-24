package service_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	promModel "github.com/rendau/spine/internal/service/prometheus/model"
	promSvc "github.com/rendau/spine/internal/service/prometheus/service"
)

func TestGetTopologyMethodsAndSeriesNativeHistograms(t *testing.T) {
	var mu sync.Mutex
	var seenQueries []string

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		mu.Lock()
		seenQueries = append(seenQueries, r.URL.Path+"?query="+q)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")

		if strings.HasPrefix(r.URL.Path, "/api/v1/query_range") {
			switch {
			case strings.Contains(q, "spine_request_total"):
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
					{"metric":{"status":"ok"},"values":[[1700000000,"2.5"],[1700000060,"3.1"]]},
					{"metric":{"status":"error"},"values":[[1700000000,"0.5"],[1700000060,"0"]]}
				]}}`))
			case strings.Contains(q, "spine_upstream_ttfb_seconds"):
				// Один экспоненциальный бакет (0.01, 0.1] с 10 запросами:
				// p50 = 0.01 * 10^0.5 ≈ 31.623ms, p95 = 0.01 * 10^0.95 ≈ 89.125ms
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
					{"metric":{},"histograms":[
						[1700000000,{"count":"10","sum":"0.5","buckets":[[0,"0.01","0.1","10"]]}],
						[1700000060,{"count":"0","sum":"0"}]
					]}
				]}}`))
			case strings.Contains(q, "spine_upstream_duration_seconds"):
				// (0.01, 0.1]: 2, (0.1, 0.4]: 8 (total=10):
				// p50 (rank=5, frac=3/8 в (0.1, 0.4]) = 0.1 * 4^(3/8) ≈ 168.179ms
				// p95 (rank=9.5, frac=7.5/8 в (0.1, 0.4]) = 0.1 * 4^(15/16) ≈ 366.802ms
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
					{"metric":{},"histograms":[
						[1700000000,{"count":"10","sum":"2.0","buckets":[[0,"0.01","0.1","2"],[0,"0.1","0.4","8"]]}],
						[1700000060,{"count":"0","sum":"0"}]
					]}
				]}}`))
			case strings.Contains(q, "spine_proxy_overhead_seconds"):
				// zero-bucket [-0.0005, 0.0005] с 10 запросами: линейно на [0, 0.0005] -> p95 = 0.475ms
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
					{"metric":{},"histograms":[
						[1700000000,{"count":"10","sum":"0.002","buckets":[[3,"-0.0005","0.0005","10"]]}],
						[1700000060,{"count":"0","sum":"0"}]
					]}
				]}}`))
			default:
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
			}
			return
		}

		switch {
		case strings.Contains(q, "spine_request_total") && strings.Contains(q, "method"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","status":"ok","code":"OK"},"value":[1700000000,"10.0"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","status":"error","code":"DEADLINE_EXCEEDED"},"value":[1700000000,"2.0"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id","status":"ok","code":"200"},"value":[1700000000,"25.0"]}
			]}}`))
		case strings.Contains(q, "spine_request_total"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","status":"ok"},"value":[1700000000,"10.0"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","status":"error"},"value":[1700000000,"2.0"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","status":"ok"},"value":[1700000000,"25.0"]}
			]}}`))
		case strings.Contains(q, "spine_upstream_ttfb_seconds") && strings.Contains(q, "method"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds"},"histogram":[1700000000,{"count":"10","sum":"0.5","buckets":[[0,"0.01","0.1","10"]]}]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id"},"histogram":[1700000000,{"count":"10","sum":"0.05","buckets":[[3,"-0.01","0.01","10"]]}]}
			]}}`))
		case strings.Contains(q, "spine_upstream_ttfb_seconds"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc"},"histogram":[1700000000,{"count":"10","sum":"0.5","buckets":[[0,"0.01","0.1","10"]]}]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http"},"histogram":[1700000000,{"count":"10","sum":"0.05","buckets":[[3,"-0.01","0.01","10"]]}]}
			]}}`))
		case strings.Contains(q, "spine_upstream_duration_seconds") && strings.Contains(q, "method"):
			// HoldFunds: (0.1, 0.4] с 10 запросами -> p50 = 0.1 * 4^0.5 = 200ms, p95 = 0.1 * 4^0.95 ≈ 373.213ms
			// POST /order/:id: [0, 0.1] (zero bucket) с 10 запросами -> p50 = 50ms, p95 = 95ms
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds"},"histogram":[1700000000,{"count":"10","sum":"2.5","buckets":[[0,"0.1","0.4","10"]]}]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id"},"histogram":[1700000000,{"count":"10","sum":"0.5","buckets":[[3,"-0.1","0.1","10"]]}]}
			]}}`))
		case strings.Contains(q, "spine_upstream_duration_seconds"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc"},"histogram":[1700000000,{"count":"10","sum":"2.5","buckets":[[0,"0.1","0.4","10"]]}]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http"},"histogram":[1700000000,{"count":"10","sum":"0.5","buckets":[[3,"-0.1","0.1","10"]]}]}
			]}}`))
		case strings.Contains(q, "spine_proxy_overhead_seconds"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{},"histogram":[1700000000,{"count":"10","sum":"0.002","buckets":[[3,"-0.0005","0.0005","10"]]}]}
			]}}`))
		case strings.Contains(q, "spine_active_requests"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{},"value":[1700000000,"7"]}
			]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		}
	}))
	defer mock.Close()

	svc := promSvc.New(mock.URL, nil)

	// 1a. GetTopology по умолчанию ("" -> "ttfb"): опрашивает нативную гистограмму spine_upstream_ttfb_seconds (без _bucket и histogram_quantile)
	topoTTFB, err := svc.GetTopology(context.Background(), "5m", "")
	require.NoError(t, err)
	require.True(t, topoTTFB.Available)
	assert.Equal(t, "ttfb", topoTTFB.LatencyMode)
	// Summary = [0, 0.01]:10 + (0.01, 0.1]:10 => p50 = 10ms, p95 (rank=19, frac=0.9 в (0.01, 0.1]) = 0.01*10^0.9 = 79.433ms
	assert.Equal(t, 10.0, topoTTFB.Summary.P50UpstreamMs)
	assert.InDelta(t, 79.433, topoTTFB.Summary.P95UpstreamMs, 0.001)

	mu.Lock()
	assert.Len(t, seenQueries, 4)
	joined := strings.Join(seenQueries, "\n")
	assert.Contains(t, joined, "spine_upstream_ttfb_seconds")
	assert.NotContains(t, joined, "_bucket")
	assert.NotContains(t, joined, "histogram_quantile")
	assert.NotContains(t, joined, "spine_upstream_duration_seconds")
	seenQueries = nil
	mu.Unlock()

	// 1b. GetTopology в режиме "total"
	topo, err := svc.GetTopology(context.Background(), "5m", "total")
	require.NoError(t, err)
	require.True(t, topo.Available)
	assert.Equal(t, "total", topo.LatencyMode)
	require.Len(t, topo.Edges, 2)
	assert.Equal(t, 37.0, topo.Summary.TotalRPS)
	assert.Equal(t, 2.0, topo.Summary.ErrorRPS)
	assert.Equal(t, 7.0, topo.Summary.ActiveRequests)
	// Summary: [0, 0.1]:10 + (0.1, 0.4]:10 => p50 = 100ms, p95 (rank=19, frac=0.9 в (0.1, 0.4]) = 0.1*4^0.9 ≈ 348.220ms
	assert.Equal(t, 100.0, topo.Summary.P50UpstreamMs)
	assert.InDelta(t, 348.22, topo.Summary.P95UpstreamMs, 0.001)
	assert.Equal(t, 0.25, topo.Summary.P50OverheadMs)
	assert.Equal(t, 0.475, topo.Summary.P95OverheadMs)

	mu.Lock()
	assert.Len(t, seenQueries, 4)
	for _, q := range seenQueries {
		assert.NotContains(t, q, "histogram_quantile")
		assert.NotContains(t, q, "_bucket")
	}
	seenQueries = nil
	mu.Unlock()

	// 2. GetMethods: по умолчанию "ttfb", а при "total" — полное время ответа
	resTTFB, err := svc.GetMethods(context.Background(), promModel.MethodsFilter{Window: "15m"})
	require.NoError(t, err)
	assert.Equal(t, "ttfb", resTTFB.LatencyMode)
	require.Len(t, resTTFB.TopSlow, 2)
	assert.InDelta(t, 89.125, resTTFB.TopSlow[0].P95UpstreamMs, 0.001)

	mu.Lock()
	assert.Len(t, seenQueries, 2)
	assert.Contains(t, strings.Join(seenQueries, "\n"), "spine_upstream_ttfb_seconds")
	assert.NotContains(t, strings.Join(seenQueries, "\n"), "_bucket")
	seenQueries = nil
	mu.Unlock()

	res, err := svc.GetMethods(context.Background(), promModel.MethodsFilter{Window: "15m", LatencyMode: "total"})
	require.NoError(t, err)
	require.True(t, res.Available)
	require.Len(t, res.Methods, 2)

	// TopRPS: checkout -> order (25 rps) первым
	require.Len(t, res.TopRPS, 2)
	assert.Equal(t, "POST /order/:id", res.TopRPS[0].Method)
	assert.Equal(t, 25.0, res.TopRPS[0].RPS)
	assert.Equal(t, 50.0, res.TopRPS[0].P50UpstreamMs)
	assert.Equal(t, 95.0, res.TopRPS[0].P95UpstreamMs)

	// TopSlow: HoldFunds (p50=200ms, p95≈373.213ms) первым
	require.Len(t, res.TopSlow, 2)
	assert.Equal(t, "/billing_v1.BillingService/HoldFunds", res.TopSlow[0].Method)
	assert.Equal(t, 200.0, res.TopSlow[0].P50UpstreamMs)
	assert.InDelta(t, 373.213, res.TopSlow[0].P95UpstreamMs, 0.001)

	// TopErrors: только HoldFunds
	require.Len(t, res.TopErrors, 1)
	assert.Equal(t, "/billing_v1.BillingService/HoldFunds", res.TopErrors[0].Method)
	assert.Equal(t, 2.0, res.TopErrors[0].ErrorRPS)
	assert.InDelta(t, 0.1667, res.TopErrors[0].ErrorRate, 0.0001)
	require.Len(t, res.TopErrors[0].Codes, 2)
	assert.Equal(t, "OK", res.TopErrors[0].Codes[0].Code)
	assert.Equal(t, "DEADLINE_EXCEEDED", res.TopErrors[0].Codes[1].Code)

	mu.Lock()
	assert.Len(t, seenQueries, 2)
	seenQueries = nil
	mu.Unlock()

	// 3. GetSeries: по умолчанию "ttfb", а при "total" — ровно 3 query_range запроса
	serTTFB, err := svc.GetSeries(context.Background(), promModel.SeriesFilter{Window: "15m"})
	require.NoError(t, err)
	require.Len(t, serTTFB.LatencyPoints, 2)
	assert.InDelta(t, 89.125, serTTFB.LatencyPoints[0].P95UpstreamMs, 0.001)

	mu.Lock()
	assert.Len(t, seenQueries, 3)
	assert.Contains(t, strings.Join(seenQueries, "\n"), "spine_upstream_ttfb_seconds")
	assert.NotContains(t, strings.Join(seenQueries, "\n"), "_bucket")
	seenQueries = nil
	mu.Unlock()

	ser, err := svc.GetSeries(context.Background(), promModel.SeriesFilter{
		Window:      "15m",
		LatencyMode: "total",
		Caller:      "checkout",
		Target:      "order",
		Protocol:    "http",
		Method:      "POST /order/:id",
	})
	require.NoError(t, err)
	require.True(t, ser.Available)
	require.Len(t, ser.RPSPoints, 2)
	assert.Equal(t, 2.5, ser.RPSPoints[0].OkRPS)
	assert.Equal(t, 0.5, ser.RPSPoints[0].ErrRPS)
	require.Len(t, ser.LatencyPoints, 2)
	assert.InDelta(t, 168.179, ser.LatencyPoints[0].P50UpstreamMs, 0.001)
	assert.InDelta(t, 366.802, ser.LatencyPoints[0].P95UpstreamMs, 0.001)
	assert.Equal(t, 0.475, ser.LatencyPoints[0].P95OverheadMs)
	assert.Equal(t, 0.0, ser.LatencyPoints[1].P95UpstreamMs)

	mu.Lock()
	assert.Len(t, seenQueries, 3)
	assert.Contains(t, strings.Join(seenQueries, "\n"), `method="POST /order/:id"`)
	for _, q := range seenQueries {
		assert.NotContains(t, q, "histogram_quantile")
		assert.NotContains(t, q, "_bucket")
	}
	mu.Unlock()
}

func TestNativeHistogramMergeDifferentSchemas(t *testing.T) {
	// Две серии с разным разрешением:
	// edge1: один широкий бакет (0.1, 0.4] с 10 наблюдениями (schema N)
	// edge2: два узких бакета (0.1, 0.2]:5 и (0.2, 0.4]:5 (schema N+1)
	// При экспоненциальной плотности оба бакета эквивалентны, и суммарный p50 обязан быть ровно 200ms!
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "spine_request_total"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"a","target":"coarse","protocol":"grpc","status":"ok"},"value":[1700000000,"10"]},
				{"metric":{"caller":"a","target":"fine","protocol":"http","status":"ok"},"value":[1700000000,"10"]}
			]}}`))
		case strings.Contains(q, "spine_upstream_ttfb_seconds"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"a","target":"coarse","protocol":"grpc"},"histogram":[1700000000,{"count":"10","sum":"2","buckets":[[0,"0.1","0.4","10"]]}]},
				{"metric":{"caller":"a","target":"fine","protocol":"http"},"histogram":[1700000000,{"count":"10","sum":"2","buckets":[[0,"0.1","0.2","5"],[0,"0.2","0.4","5"]]}]}
			]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		}
	}))
	defer mock.Close()

	svc := promSvc.New(mock.URL, nil)
	topo, err := svc.GetTopology(context.Background(), "5m", "")
	require.NoError(t, err)
	require.True(t, topo.Available)
	require.Len(t, topo.Edges, 2)

	assert.InDelta(t, 200.0, topo.Summary.P50UpstreamMs, 0.001)
	wantP95 := 0.1 * math.Pow(4.0, 0.95) * 1000
	assert.InDelta(t, wantP95, topo.Summary.P95UpstreamMs, 0.01)
}

type mockCache struct {
	mu      sync.Mutex
	entries map[string][]byte
	lastTTL time.Duration
	failErr error
}

func newMockCache() *mockCache {
	return &mockCache{entries: make(map[string][]byte)}
}

func (m *mockCache) Get(_ context.Context, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failErr != nil {
		return nil, false, m.failErr
	}
	v, ok := m.entries[key]
	return v, ok, nil
}

func (m *mockCache) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failErr != nil {
		return m.failErr
	}
	cp := make([]byte, len(value))
	copy(cp, value)
	m.entries[key] = cp
	m.lastTTL = ttl
	return nil
}

func TestPrometheusCacheAdaptiveTTLAndSingleflight(t *testing.T) {
	var promCalls atomic.Int32
	gate := make(chan struct{})
	var gateOnce sync.Once

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		promCalls.Add(1)
		q := r.URL.Query().Get("query")
		if strings.Contains(q, "[24h]") {
			<-gate
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/api/v1/query_range") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
				{"metric":{"status":"ok"},"values":[[1700000000,"5.0"]]}
			]}}`))
			return
		}
		if strings.Contains(q, "spine_request_total") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"api","target":"auth","protocol":"grpc","method":"/auth.Auth/Check","status":"ok","code":"OK"},"value":[1700000000,"12.5"]}
			]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer mock.Close()

	cache := newMockCache()
	svc := promSvc.New(mock.URL, cache)

	// 1. 5m -> TTL 10s, повторный вызов из кэша с независимой копией
	topo1, err := svc.GetTopology(context.Background(), "5m", "ttfb")
	require.NoError(t, err)
	require.True(t, topo1.Available)
	assert.Equal(t, 12.5, topo1.Summary.TotalRPS)
	assert.Equal(t, int32(4), promCalls.Load())
	assert.Equal(t, 10*time.Second, cache.lastTTL)

	topo1.Nodes = []promModel.Node{{Name: "mutated"}}
	topo2, err := svc.GetTopology(context.Background(), "5m", "")
	require.NoError(t, err)
	assert.Equal(t, 12.5, topo2.Summary.TotalRPS)
	assert.Empty(t, topo2.Nodes)
	assert.Equal(t, int32(4), promCalls.Load())

	// Другой latencyMode ("total") не пересекается в кэше с "ttfb"
	_, err = svc.GetTopology(context.Background(), "5m", "total")
	require.NoError(t, err)
	assert.Equal(t, int32(8), promCalls.Load())

	// 2. Singleflight + адаптивный TTL 2m для 24h: 5 параллельных вызовов делают только 1 набор из 4 запросов в Prometheus
	promCalls.Store(0)
	const concurrency = 5
	var wg sync.WaitGroup
	results := make([]*promModel.Topology, concurrency)
	for i := range concurrency {
		wg.Go(func() {
			res, gErr := svc.GetTopology(context.Background(), "24h", "ttfb")
			require.NoError(t, gErr)
			res.Nodes = []promModel.Node{{Name: "goroutine-local"}}
			results[i] = res
		})
	}
	time.Sleep(30 * time.Millisecond)
	gateOnce.Do(func() { close(gate) })
	wg.Wait()

	assert.Equal(t, int32(4), promCalls.Load())
	assert.Equal(t, 2*time.Minute, cache.lastTTL)
	for _, r := range results {
		require.True(t, r.Available)
		assert.Equal(t, 12.5, r.Summary.TotalRPS)
	}

	// 3. GetMethods и GetSeries — промах (15m -> TTL 15s), затем попадание в кэш
	promCalls.Store(0)
	mFilter := promModel.MethodsFilter{Window: "15m", Caller: "api"}
	m1, err := svc.GetMethods(context.Background(), mFilter)
	require.NoError(t, err)
	require.True(t, m1.Available)
	require.Len(t, m1.Methods, 1)
	assert.Equal(t, int32(2), promCalls.Load())
	assert.Equal(t, 15*time.Second, cache.lastTTL)

	m2, err := svc.GetMethods(context.Background(), mFilter)
	require.NoError(t, err)
	require.Len(t, m2.Methods, 1)
	assert.Equal(t, int32(2), promCalls.Load())

	promCalls.Store(0)
	sFilter := promModel.SeriesFilter{Window: "1h", Caller: "api", Method: "POST /v1/a:b?x=1&y=2"}
	s1, err := svc.GetSeries(context.Background(), sFilter)
	require.NoError(t, err)
	require.True(t, s1.Available)
	assert.Equal(t, int32(3), promCalls.Load())
	assert.Equal(t, 30*time.Second, cache.lastTTL)

	s2, err := svc.GetSeries(context.Background(), sFilter)
	require.NoError(t, err)
	require.True(t, s2.Available)
	assert.Equal(t, int32(3), promCalls.Load())

	// 4. Fail-open: если Redis возвращает ошибку, запрос идёт напрямую в Prometheus
	cache.mu.Lock()
	cache.failErr = errors.New("redis connection refused")
	cache.mu.Unlock()

	promCalls.Store(0)
	topo3, err := svc.GetTopology(context.Background(), "5m", "")
	require.NoError(t, err)
	require.True(t, topo3.Available)
	assert.Equal(t, 12.5, topo3.Summary.TotalRPS)
	assert.Equal(t, int32(4), promCalls.Load())
}
