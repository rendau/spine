package service_test

import (
	"context"
	"errors"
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

func TestGetTopologyMethodsAndSeriesBuckets(t *testing.T) {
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
			case strings.Contains(q, "spine_upstream_ttfb_seconds_bucket"):
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
					{"metric":{"le":"0.1"},"values":[[1700000000,"10.0"],[1700000060,"0"]]},
					{"metric":{"le":"+Inf"},"values":[[1700000000,"10.0"],[1700000060,"0"]]}
				]}}`))
			case strings.Contains(q, "spine_upstream_duration_seconds_bucket"):
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
					{"metric":{"le":"0.1"},"values":[[1700000000,"2.0"],[1700000060,"0"]]},
					{"metric":{"le":"0.5"},"values":[[1700000000,"10.0"],[1700000060,"0"]]},
					{"metric":{"le":"+Inf"},"values":[[1700000000,"10.0"],[1700000060,"0"]]}
				]}}`))
			case strings.Contains(q, "spine_proxy_overhead_seconds_bucket"):
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
					{"metric":{"le":"0.00025"},"values":[[1700000000,"9.5"],[1700000060,"0"]]},
					{"metric":{"le":"+Inf"},"values":[[1700000000,"10.0"],[1700000060,"0"]]}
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
		case strings.Contains(q, "spine_upstream_ttfb_seconds_bucket") && strings.Contains(q, "method"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","le":"0.01"},"value":[1700000000,"0"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","le":"0.1"},"value":[1700000000,"10"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","le":"+Inf"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id","le":"0.01"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id","le":"0.1"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id","le":"+Inf"},"value":[1700000000,"10"]}
			]}}`))
		case strings.Contains(q, "spine_upstream_ttfb_seconds_bucket"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","le":"0.01"},"value":[1700000000,"0"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","le":"0.1"},"value":[1700000000,"10"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","le":"+Inf"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","le":"0.01"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","le":"0.1"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","le":"+Inf"},"value":[1700000000,"10"]}
			]}}`))
		case strings.Contains(q, "spine_upstream_duration_seconds_bucket") && strings.Contains(q, "method"):
			// HoldFunds: 10 запросов в бакете (0.1, 0.5] -> p50 = 0.300s (300ms), p95 = 0.480s (480ms)
			// POST /order/:id: 10 запросов в бакете (0, 0.1] -> p50 = 0.050s (50ms), p95 = 0.095s (95ms)
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","le":"0.1"},"value":[1700000000,"0"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","le":"0.5"},"value":[1700000000,"10"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","method":"/billing_v1.BillingService/HoldFunds","le":"+Inf"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id","le":"0.1"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","method":"POST /order/:id","le":"+Inf"},"value":[1700000000,"10"]}
			]}}`))
		case strings.Contains(q, "spine_upstream_duration_seconds_bucket"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","le":"0.1"},"value":[1700000000,"0"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","le":"0.5"},"value":[1700000000,"10"]},
				{"metric":{"caller":"order","target":"billing","protocol":"grpc","le":"+Inf"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","le":"0.1"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","le":"0.5"},"value":[1700000000,"10"]},
				{"metric":{"caller":"checkout","target":"order","protocol":"http","le":"+Inf"},"value":[1700000000,"10"]}
			]}}`))
		case strings.Contains(q, "spine_proxy_overhead_seconds_bucket"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"le":"0.0005"},"value":[1700000000,"10"]},
				{"metric":{"le":"+Inf"},"value":[1700000000,"10"]}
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

	// 1a. GetTopology по умолчанию ("" -> "ttfb"): опрашивает spine_upstream_ttfb_seconds_bucket
	topoTTFB, err := svc.GetTopology(context.Background(), "5m", "")
	require.NoError(t, err)
	require.True(t, topoTTFB.Available)
	assert.Equal(t, "ttfb", topoTTFB.LatencyMode)
	assert.Equal(t, 10.0, topoTTFB.Summary.P50UpstreamMs)
	assert.Equal(t, 91.0, topoTTFB.Summary.P95UpstreamMs)

	mu.Lock()
	assert.Len(t, seenQueries, 4)
	assert.Contains(t, strings.Join(seenQueries, "\n"), "spine_upstream_ttfb_seconds_bucket")
	assert.NotContains(t, strings.Join(seenQueries, "\n"), "spine_upstream_duration_seconds_bucket")
	seenQueries = nil
	mu.Unlock()

	// 1b. GetTopology в режиме "total": ровно 4 запроса (ни одного histogram_quantile в PromQL)
	topo, err := svc.GetTopology(context.Background(), "5m", "total")
	require.NoError(t, err)
	require.True(t, topo.Available)
	assert.Equal(t, "total", topo.LatencyMode)
	require.Len(t, topo.Edges, 2)
	assert.Equal(t, 37.0, topo.Summary.TotalRPS)
	assert.Equal(t, 2.0, topo.Summary.ErrorRPS)
	assert.Equal(t, 7.0, topo.Summary.ActiveRequests)
	// Суммарные бакеты по 2 рёбрам: le=0.1 -> 10, le=0.5 -> 20, +Inf -> 20 => p50 = 100ms, p95 = 460ms
	assert.Equal(t, 100.0, topo.Summary.P50UpstreamMs)
	assert.Equal(t, 460.0, topo.Summary.P95UpstreamMs)
	assert.Equal(t, 0.25, topo.Summary.P50OverheadMs)
	assert.Equal(t, 0.475, topo.Summary.P95OverheadMs)

	mu.Lock()
	assert.Len(t, seenQueries, 4)
	for _, q := range seenQueries {
		assert.NotContains(t, q, "histogram_quantile")
	}
	seenQueries = nil
	mu.Unlock()

	// 2. GetMethods: по умолчанию "ttfb", а при "total" — полное время ответа
	resTTFB, err := svc.GetMethods(context.Background(), promModel.MethodsFilter{Window: "15m"})
	require.NoError(t, err)
	assert.Equal(t, "ttfb", resTTFB.LatencyMode)
	require.Len(t, resTTFB.TopSlow, 2)
	assert.Equal(t, 95.5, resTTFB.TopSlow[0].P95UpstreamMs)

	mu.Lock()
	assert.Len(t, seenQueries, 2)
	assert.Contains(t, strings.Join(seenQueries, "\n"), "spine_upstream_ttfb_seconds_bucket")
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

	// TopSlow: HoldFunds (480 ms) первым
	require.Len(t, res.TopSlow, 2)
	assert.Equal(t, "/billing_v1.BillingService/HoldFunds", res.TopSlow[0].Method)
	assert.Equal(t, 300.0, res.TopSlow[0].P50UpstreamMs)
	assert.Equal(t, 480.0, res.TopSlow[0].P95UpstreamMs)

	// TopErrors: только HoldFunds (error_rps = 2.0, error_rate = 2/12 = 0.1667)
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
	assert.Equal(t, 95.0, serTTFB.LatencyPoints[0].P95UpstreamMs)

	mu.Lock()
	assert.Len(t, seenQueries, 3)
	assert.Contains(t, strings.Join(seenQueries, "\n"), "spine_upstream_ttfb_seconds_bucket")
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
	// le=0.1 -> 2, le=0.5 -> 10, +Inf -> 10: p50 (rank=5) = 0.1 + 0.4*(3/8) = 0.25s = 250ms; p95 (rank=9.5) = 0.1 + 0.4*(7.5/8) = 0.475s = 475ms
	assert.Equal(t, 250.0, ser.LatencyPoints[0].P50UpstreamMs)
	assert.Equal(t, 475.0, ser.LatencyPoints[0].P95UpstreamMs)
	assert.Equal(t, 0.25, ser.LatencyPoints[0].P95OverheadMs)
	assert.Equal(t, 0.0, ser.LatencyPoints[1].P95UpstreamMs)

	mu.Lock()
	assert.Len(t, seenQueries, 3)
	assert.Contains(t, strings.Join(seenQueries, "\n"), `method="POST /order/:id"`)
	for _, q := range seenQueries {
		assert.NotContains(t, q, "histogram_quantile")
	}
	mu.Unlock()
}

func TestHistogramQuantileEdgeCases(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "spine_request_total"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"a","target":"slow","protocol":"grpc","status":"ok"},"value":[1700000000,"10"]},
				{"metric":{"caller":"a","target":"jitter","protocol":"http","status":"ok"},"value":[1700000000,"10"]}
			]}}`))
		case strings.Contains(q, "spine_upstream_ttfb_seconds_bucket"),
			strings.Contains(q, "spine_upstream_duration_seconds_bucket"):
			// slow: 8 из 10 запросов ушли в +Inf (>10s) -> p95 должен ограничиться верхним конечным бакетом 10s (10000ms)
			// jitter: le=0.25 чуть меньше le=0.1 из-за джиттера экстраполяции rate() -> монотонность выравнивает до 5.0
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"caller":"a","target":"slow","protocol":"grpc","le":"10"},"value":[1700000000,"2"]},
				{"metric":{"caller":"a","target":"slow","protocol":"grpc","le":"+Inf"},"value":[1700000000,"10"]},
				{"metric":{"caller":"a","target":"jitter","protocol":"http","le":"0.1"},"value":[1700000000,"5.0"]},
				{"metric":{"caller":"a","target":"jitter","protocol":"http","le":"0.25"},"value":[1700000000,"4.98"]},
				{"metric":{"caller":"a","target":"jitter","protocol":"http","le":"0.5"},"value":[1700000000,"10.0"]},
				{"metric":{"caller":"a","target":"jitter","protocol":"http","le":"+Inf"},"value":[1700000000,"10.0"]}
			]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		}
	}))
	defer mock.Close()

	svc := promSvc.New(mock.URL, nil)
	topo, err := svc.GetTopology(context.Background(), "5m", "")
	require.NoError(t, err)
	require.Len(t, topo.Edges, 2)

	byTarget := map[string]promModel.Edge{}
	for _, e := range topo.Edges {
		byTarget[e.Target] = e
	}
	assert.Equal(t, 10000.0, byTarget["slow"].P95UpstreamMs)
	assert.Equal(t, 10000.0, byTarget["slow"].P99UpstreamMs)
	assert.Equal(t, 100.0, byTarget["jitter"].P50UpstreamMs)
	// rank=9.5 на интервале (0.25..0.5] с prevCount=5.0, count=5.0: 0.25 + 0.25*(4.5/5.0) = 0.475s = 475ms
	assert.Equal(t, 475.0, byTarget["jitter"].P95UpstreamMs)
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

func TestPrometheusCacheHitMissAndFailOpen(t *testing.T) {
	var promCalls atomic.Int32

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		promCalls.Add(1)
		q := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/api/v1/query_range") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
				{"metric":{"status":"ok","le":"+Inf"},"values":[[1700000000,"5.0"]]}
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

	// 1. Первый вызов GetTopology — промах кэша (4 запроса в Prometheus) + запись с TTL 5s
	topo1, err := svc.GetTopology(context.Background(), "5m", "ttfb")
	require.NoError(t, err)
	require.True(t, topo1.Available)
	assert.Equal(t, 12.5, topo1.Summary.TotalRPS)
	assert.Equal(t, int32(4), promCalls.Load())
	assert.Equal(t, 5*time.Second, cache.lastTTL)

	// Повторный вызов с тем же окном и режимом — попадание в кэш (0 новых запросов в Prometheus), возвращается независимая копия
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

	// 2. GetMethods и GetSeries — промах, затем попадание в кэш
	promCalls.Store(0)
	mFilter := promModel.MethodsFilter{Window: "15m", Caller: "api"}
	m1, err := svc.GetMethods(context.Background(), mFilter)
	require.NoError(t, err)
	require.True(t, m1.Available)
	require.Len(t, m1.Methods, 1)
	assert.Equal(t, int32(2), promCalls.Load())

	m2, err := svc.GetMethods(context.Background(), mFilter)
	require.NoError(t, err)
	require.Len(t, m2.Methods, 1)
	assert.Equal(t, int32(2), promCalls.Load())

	promCalls.Store(0)
	sFilter := promModel.SeriesFilter{Window: "15m", Caller: "api", Method: "POST /v1/a:b?x=1&y=2"}
	s1, err := svc.GetSeries(context.Background(), sFilter)
	require.NoError(t, err)
	require.True(t, s1.Available)
	assert.Equal(t, int32(3), promCalls.Load())

	s2, err := svc.GetSeries(context.Background(), sFilter)
	require.NoError(t, err)
	require.True(t, s2.Available)
	assert.Equal(t, int32(3), promCalls.Load())

	// 3. Fail-open: если Redis возвращает ошибку, запрос не падает, а идёт напрямую в Prometheus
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
