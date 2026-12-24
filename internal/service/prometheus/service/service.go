package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"github.com/rendau/spine/internal/constant"
	"github.com/rendau/spine/internal/errs"
	promModel "github.com/rendau/spine/internal/service/prometheus/model"
	localModel "github.com/rendau/spine/internal/service/prometheus/service/model"
)

const (
	maxReturnedMethods = 300
	topLeaderboardSize = 8
	promHTTPTimeout    = 30 * time.Second
	promQueryTimeout   = "25s"
)

type Service struct {
	baseURL    string
	httpClient *http.Client
	cache      CacheI
	sf         singleflight.Group
}

func New(prometheusURL string, cache CacheI) *Service {
	base := strings.TrimRight(strings.TrimSpace(prometheusURL), "/")
	return &Service{
		baseURL: base,
		cache:   cache,
		httpClient: &http.Client{
			Timeout: promHTTPTimeout,
			Transport: &http.Transport{
				DialContext: (&net.Dialer{
					Timeout:   2 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout: 2 * time.Second,
				MaxConnsPerHost:     20,
				MaxIdleConnsPerHost: 20,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

func (s *Service) IsConfigured() bool {
	return s.baseURL != ""
}

func (s *Service) GetTopology(ctx context.Context, window, latencyMode string) (*promModel.Topology, error) {
	win := normalizeWindow(window)
	mode := normalizeLatencyMode(latencyMode)
	if !s.IsConfigured() {
		return &promModel.Topology{
			Configured:  false,
			Window:      win,
			LatencyMode: mode,
		}, nil
	}

	cacheKey := "spine:prom:topology:" + win + ":" + mode
	if cached, ok := cacheGet[promModel.Topology](ctx, s.cache, cacheKey); ok {
		return cached, nil
	}

	val, err := doSingleflight(ctx, &s.sf, cacheKey, func(sfCtx context.Context) (*promModel.Topology, error) {
		if cached, ok := cacheGet[promModel.Topology](sfCtx, s.cache, cacheKey); ok {
			return cached, nil
		}
		res := s.fetchTopology(sfCtx, win, mode)
		if res.Available {
			cacheSet(sfCtx, s.cache, cacheKey, res, cacheTTLForWindow(win))
		}
		return res, nil
	})
	if err != nil {
		return &promModel.Topology{
			Configured:   true,
			Available:    false,
			ErrorMessage: err.Error(),
			Window:       win,
			LatencyMode:  mode,
		}, nil
	}
	return cloneTopology(val), nil
}

func (s *Service) fetchTopology(ctx context.Context, win, mode string) *promModel.Topology {
	out := &promModel.Topology{
		Configured:  true,
		Window:      win,
		LatencyMode: mode,
	}

	type edgeKey struct {
		caller   string
		target   string
		protocol string
	}
	type edgeAcc struct {
		edge      promModel.Edge
		rawRPS    float64
		rawErrRPS float64
		hist      nativeHistAcc
	}

	var mu sync.Mutex
	edgesMap := make(map[edgeKey]*edgeAcc)
	var globalUpstreamHist nativeHistAcc

	getEdgeAcc := func(m map[string]string) *edgeAcc {
		k := edgeKey{
			caller:   cmp.Or(m["caller"], "unknown"),
			target:   cmp.Or(m["target"], "unknown"),
			protocol: m["protocol"],
		}
		acc, ok := edgesMap[k]
		if !ok {
			acc = &edgeAcc{
				edge: promModel.Edge{
					Caller:   k.caller,
					Target:   k.target,
					Protocol: k.protocol,
				},
			}
			edgesMap[k] = acc
		}
		return acc
	}

	g, gCtx := errgroup.WithContext(ctx)

	// 1. RPS и Error RPS по рёбрам caller -> target за один запрос
	g.Go(func() error {
		samples, err := s.instantQuery(gCtx, fmt.Sprintf(`sum by (caller, target, protocol, status) (rate(spine_request_total[%s]))`, win))
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			if _, v, ok := localModel.ParsePromSamplePair(sm.Value); ok && v > 0 {
				acc := getEdgeAcc(sm.Metric)
				acc.rawRPS += v
				if sm.Metric["status"] == "error" {
					acc.rawErrRPS += v
				}
			}
		}
		mu.Unlock()
		return nil
	})

	// 2. Один скан нативной гистограммы задержки апстрима (TTFB или Total) и для рёбер, и для глобального Summary
	g.Go(func() error {
		expr := fmt.Sprintf(`sum by (caller, target, protocol) (rate(%s[%s]))`, upstreamHistogramMetric(mode), win)
		samples, err := s.instantQuery(gCtx, expr)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			h, ok := localModel.ParsePromHistogramPair(sm.Histogram)
			if !ok || len(h.Buckets) == 0 {
				continue
			}
			getEdgeAcc(sm.Metric).hist.addBuckets(h.Buckets)
			globalUpstreamHist.addBuckets(h.Buckets)
		}
		mu.Unlock()
		return nil
	})

	// 3. Один скан нативной гистограммы spine_proxy_overhead_seconds для p50/p95/p99
	g.Go(func() error {
		samples, err := s.instantQuery(gCtx, fmt.Sprintf(`sum(rate(spine_proxy_overhead_seconds[%s]))`, win))
		if err != nil {
			return err
		}
		var ovHist nativeHistAcc
		for _, sm := range samples {
			if h, ok := localModel.ParsePromHistogramPair(sm.Histogram); ok && len(h.Buckets) > 0 {
				ovHist.addBuckets(h.Buckets)
			}
		}
		p50, p95, p99 := quantilesMs(ovHist)
		mu.Lock()
		out.Summary.P50OverheadMs = p50
		out.Summary.P95OverheadMs = p95
		out.Summary.P99OverheadMs = p99
		mu.Unlock()
		return nil
	})

	// 4. Активные запросы
	g.Go(func() error {
		samples, err := s.instantQuery(gCtx, `sum(spine_active_requests)`)
		if err != nil {
			return err
		}
		if len(samples) > 0 {
			if _, v, ok := localModel.ParsePromSamplePair(samples[0].Value); ok && v > 0 {
				mu.Lock()
				out.Summary.ActiveRequests = round3(v)
				mu.Unlock()
			}
		}
		return nil
	})

	if err := g.Wait(); err != nil {
		out.Available = false
		out.ErrorMessage = err.Error()
		return out
	}

	out.Available = true
	out.Summary.P50UpstreamMs, out.Summary.P95UpstreamMs, out.Summary.P99UpstreamMs = quantilesMs(globalUpstreamHist)

	edges := make([]promModel.Edge, 0, len(edgesMap))
	var totalRPS, totalErrRPS float64
	for _, acc := range edgesMap {
		e := acc.edge
		e.RPS = round6(acc.rawRPS)
		e.ErrorRPS = round6(acc.rawErrRPS)
		if e.RPS <= 0 && e.ErrorRPS <= 0 {
			continue
		}
		if e.RPS > 0 {
			e.ErrorRate = round4(min(e.ErrorRPS/e.RPS, 1))
		}
		e.P50UpstreamMs, e.P95UpstreamMs, e.P99UpstreamMs = quantilesMs(acc.hist)
		totalRPS += e.RPS
		totalErrRPS += e.ErrorRPS
		edges = append(edges, e)
	}

	slices.SortFunc(edges, func(a, b promModel.Edge) int {
		if c := cmp.Compare(b.RPS, a.RPS); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Caller, b.Caller); c != 0 {
			return c
		}
		return cmp.Compare(a.Target, b.Target)
	})

	out.Edges = edges
	out.Summary.TotalRPS = round6(totalRPS)
	out.Summary.ErrorRPS = round6(totalErrRPS)
	if totalRPS > 0 {
		out.Summary.ErrorRate = round4(min(totalErrRPS/totalRPS, 1))
	}
	return out
}

func (s *Service) GetMethods(ctx context.Context, filter promModel.MethodsFilter) (*promModel.MethodsOverview, error) {
	win := normalizeWindow(filter.Window)
	mode := normalizeLatencyMode(filter.LatencyMode)
	if !s.IsConfigured() {
		return &promModel.MethodsOverview{
			Configured:  false,
			Window:      win,
			LatencyMode: mode,
		}, nil
	}

	cacheKey := methodsCacheKey(win, mode, filter)
	if cached, ok := cacheGet[promModel.MethodsOverview](ctx, s.cache, cacheKey); ok {
		return cached, nil
	}

	val, err := doSingleflight(ctx, &s.sf, cacheKey, func(sfCtx context.Context) (*promModel.MethodsOverview, error) {
		if cached, ok := cacheGet[promModel.MethodsOverview](sfCtx, s.cache, cacheKey); ok {
			return cached, nil
		}
		res := s.fetchMethods(sfCtx, win, mode, filter)
		if res.Available {
			cacheSet(sfCtx, s.cache, cacheKey, res, cacheTTLForWindow(win))
		}
		return res, nil
	})
	if err != nil {
		return &promModel.MethodsOverview{
			Configured:   true,
			Available:    false,
			ErrorMessage: err.Error(),
			Window:       win,
			LatencyMode:  mode,
		}, nil
	}
	return cloneMethodsOverview(val), nil
}

func (s *Service) fetchMethods(ctx context.Context, win, mode string, filter promModel.MethodsFilter) *promModel.MethodsOverview {
	out := &promModel.MethodsOverview{
		Configured:  true,
		Window:      win,
		LatencyMode: mode,
	}

	baseFilter := buildLabelFilter(filter.Caller, filter.Target, filter.Protocol, "")
	histFilter := appendFilter(baseFilter, `method!=""`)

	type methodKey struct {
		caller   string
		target   string
		protocol string
		method   string
	}
	type rawCode struct {
		code   string
		status string
		rps    float64
	}
	type methodAcc struct {
		stat      promModel.MethodStat
		rawRPS    float64
		rawErrRPS float64
		codes     []rawCode
		hist      nativeHistAcc
	}

	var mu sync.Mutex
	accMap := make(map[methodKey]*methodAcc)
	getAcc := func(m map[string]string) *methodAcc {
		k := methodKey{
			caller:   cmp.Or(m["caller"], "unknown"),
			target:   cmp.Or(m["target"], "unknown"),
			protocol: m["protocol"],
			method:   cmp.Or(m["method"], "OTHER"),
		}
		acc, ok := accMap[k]
		if !ok {
			acc = &methodAcc{
				stat: promModel.MethodStat{
					Caller:   k.caller,
					Target:   k.target,
					Protocol: k.protocol,
					Method:   k.method,
				},
			}
			accMap[k] = acc
		}
		return acc
	}

	g, gCtx := errgroup.WithContext(ctx)

	// 1. RPS, ошибки и коды ответов по методам за один проход
	g.Go(func() error {
		expr := fmt.Sprintf(`sum by (caller, target, protocol, method, status, code) (rate(%s[%s]))`, metricSelector("spine_request_total", baseFilter), win)
		samples, err := s.instantQuery(gCtx, expr)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			if _, v, ok := localModel.ParsePromSamplePair(sm.Value); ok && v > 0 {
				acc := getAcc(sm.Metric)
				acc.rawRPS += v
				st := sm.Metric["status"]
				if st == "error" {
					acc.rawErrRPS += v
				}
				acc.codes = append(acc.codes, rawCode{
					code:   cmp.Or(sm.Metric["code"], "unknown"),
					status: cmp.Or(st, "ok"),
					rps:    v,
				})
			}
		}
		mu.Unlock()
		return nil
	})

	// 2. Один скан нативной гистограммы для расчёта перцентилей задержек по методам (p50, p95, p99) в Go
	g.Go(func() error {
		expr := fmt.Sprintf(`sum by (caller, target, protocol, method) (rate(%s[%s]))`, metricSelector(upstreamHistogramMetric(mode), histFilter), win)
		samples, err := s.instantQuery(gCtx, expr)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			if h, ok := localModel.ParsePromHistogramPair(sm.Histogram); ok && len(h.Buckets) > 0 {
				getAcc(sm.Metric).hist.addBuckets(h.Buckets)
			}
		}
		mu.Unlock()
		return nil
	})

	if err := g.Wait(); err != nil {
		out.Available = false
		out.ErrorMessage = err.Error()
		return out
	}

	out.Available = true
	all := make([]promModel.MethodStat, 0, len(accMap))
	for _, acc := range accMap {
		if acc.rawRPS <= 0 && acc.rawErrRPS <= 0 {
			continue
		}
		acc.stat.RPS = round6(acc.rawRPS)
		acc.stat.ErrorRPS = round6(acc.rawErrRPS)
		if acc.rawRPS > 0 {
			acc.stat.ErrorRate = round4(min(acc.rawErrRPS/acc.rawRPS, 1))
		}
		acc.stat.P50UpstreamMs, acc.stat.P95UpstreamMs, acc.stat.P99UpstreamMs = quantilesMs(acc.hist)

		slices.SortFunc(acc.codes, func(a, b rawCode) int {
			if c := cmp.Compare(b.rps, a.rps); c != 0 {
				return c
			}
			return cmp.Compare(a.code, b.code)
		})

		acc.stat.Codes = lo.Map(acc.codes, func(rc rawCode, _ int) promModel.CodeStat {
			var share float64
			if acc.rawRPS > 0 {
				share = round4(min(rc.rps/acc.rawRPS, 1))
			}
			return promModel.CodeStat{
				Code:   rc.code,
				Status: rc.status,
				RPS:    round6(rc.rps),
				Share:  share,
			}
		})

		all = append(all, acc.stat)
	}

	// Основной список + Топ по нагрузке (RPS / RPM)
	byRPS := slices.Clone(all)
	slices.SortFunc(byRPS, func(a, b promModel.MethodStat) int {
		if c := cmp.Compare(b.RPS, a.RPS); c != 0 {
			return c
		}
		if c := cmp.Compare(b.P95UpstreamMs, a.P95UpstreamMs); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Caller, b.Caller); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Target, b.Target); c != 0 {
			return c
		}
		return cmp.Compare(a.Method, b.Method)
	})
	if len(byRPS) > maxReturnedMethods {
		out.Methods = byRPS[:maxReturnedMethods]
	} else {
		out.Methods = byRPS
	}
	out.TopRPS = takeFirst(byRPS, topLeaderboardSize)

	// Топ медленных запросов (по p95, затем p99)
	bySlow := lo.Filter(all, func(v promModel.MethodStat, _ int) bool {
		return v.P95UpstreamMs > 0
	})
	slices.SortFunc(bySlow, func(a, b promModel.MethodStat) int {
		if c := cmp.Compare(b.P95UpstreamMs, a.P95UpstreamMs); c != 0 {
			return c
		}
		if c := cmp.Compare(b.P99UpstreamMs, a.P99UpstreamMs); c != 0 {
			return c
		}
		return cmp.Compare(b.RPS, a.RPS)
	})
	out.TopSlow = takeFirst(bySlow, topLeaderboardSize)

	// Топ по ошибкам
	byErr := lo.Filter(all, func(v promModel.MethodStat, _ int) bool {
		return v.ErrorRPS > 0
	})
	slices.SortFunc(byErr, func(a, b promModel.MethodStat) int {
		if c := cmp.Compare(b.ErrorRPS, a.ErrorRPS); c != 0 {
			return c
		}
		if c := cmp.Compare(b.ErrorRate, a.ErrorRate); c != 0 {
			return c
		}
		return cmp.Compare(b.RPS, a.RPS)
	})
	out.TopErrors = takeFirst(byErr, topLeaderboardSize)
	return out
}

func (s *Service) GetSeries(ctx context.Context, filter promModel.SeriesFilter) (*promModel.Series, error) {
	if !s.IsConfigured() {
		return &promModel.Series{}, nil
	}

	win := normalizeWindow(filter.Window)
	mode := normalizeLatencyMode(filter.LatencyMode)
	cacheKey := seriesCacheKey(win, mode, filter)
	if cached, ok := cacheGet[promModel.Series](ctx, s.cache, cacheKey); ok {
		return cached, nil
	}

	val, err := doSingleflight(ctx, &s.sf, cacheKey, func(sfCtx context.Context) (*promModel.Series, error) {
		if cached, ok := cacheGet[promModel.Series](sfCtx, s.cache, cacheKey); ok {
			return cached, nil
		}
		res := s.fetchSeries(sfCtx, win, mode, filter)
		if res.Available {
			cacheSet(sfCtx, s.cache, cacheKey, res, cacheTTLForWindow(win))
		}
		return res, nil
	})
	if err != nil {
		return &promModel.Series{Available: false}, nil
	}
	return cloneSeries(val), nil
}

func (s *Service) fetchSeries(ctx context.Context, win, mode string, filter promModel.SeriesFilter) *promModel.Series {
	out := &promModel.Series{}

	winDur, stepSec, rateWin := windowRangeParams(win)
	now := time.Now()
	start := now.Add(-winDur).Unix()
	end := now.Unix()

	lblFilter := buildLabelFilter(filter.Caller, filter.Target, filter.Protocol, filter.Method)

	type rpsAcc struct {
		ok  float64
		err float64
	}
	rpsByTs := make(map[int64]*rpsAcc)
	latByTs := make(map[int64]*promModel.LatencyPoint)
	var mu sync.Mutex

	getRPSAcc := func(ts int64) *rpsAcc {
		acc, ok := rpsByTs[ts]
		if !ok {
			acc = &rpsAcc{}
			rpsByTs[ts] = acc
		}
		return acc
	}
	getLatPt := func(ts int64) *promModel.LatencyPoint {
		pt, ok := latByTs[ts]
		if !ok {
			pt = &promModel.LatencyPoint{TsUnix: ts}
			latByTs[ts] = pt
		}
		return pt
	}

	g, gCtx := errgroup.WithContext(ctx)

	// 1. Ok и Error RPS за один query_range
	g.Go(func() error {
		expr := fmt.Sprintf(`sum by (status) (rate(%s[%s]))`, metricSelector("spine_request_total", lblFilter), rateWin)
		samples, err := s.rangeQuery(gCtx, expr, start, end, stepSec)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			isErr := sm.Metric["status"] == "error"
			for _, pair := range sm.Values {
				if ts, v, ok := localModel.ParsePromSamplePair(pair); ok {
					acc := getRPSAcc(ts)
					if isErr {
						acc.err += v
					} else {
						acc.ok += v
					}
				}
			}
		}
		mu.Unlock()
		return nil
	})

	// 2. Один query_range нативной гистограммы задержки апстрима (TTFB или Total) для p50/p95/p99
	g.Go(func() error {
		expr := fmt.Sprintf(`sum(rate(%s[%s]))`, metricSelector(upstreamHistogramMetric(mode), lblFilter), rateWin)
		samples, err := s.rangeQuery(gCtx, expr, start, end, stepSec)
		if err != nil {
			return err
		}
		tsHists := make(map[int64]nativeHistAcc)
		for _, sm := range samples {
			for _, pair := range sm.Histograms {
				h, ok := localModel.ParsePromHistogramPair(pair)
				if !ok {
					continue
				}
				acc := tsHists[h.TsUnix]
				acc.addBuckets(h.Buckets)
				tsHists[h.TsUnix] = acc
			}
		}
		mu.Lock()
		for ts, hAcc := range tsHists {
			pt := getLatPt(ts)
			pt.P50UpstreamMs, pt.P95UpstreamMs, pt.P99UpstreamMs = quantilesMs(hAcc)
		}
		mu.Unlock()
		return nil
	})

	// 3. Один query_range нативной гистограммы spine_proxy_overhead_seconds для p95
	g.Go(func() error {
		ovFilter := ""
		if p, ok := quotePromLabelVal(filter.Protocol); ok {
			ovFilter = "protocol=" + p
		}
		expr := fmt.Sprintf(`sum(rate(%s[%s]))`, metricSelector("spine_proxy_overhead_seconds", ovFilter), rateWin)
		samples, err := s.rangeQuery(gCtx, expr, start, end, stepSec)
		if err != nil {
			return err
		}
		tsHists := make(map[int64]nativeHistAcc)
		for _, sm := range samples {
			for _, pair := range sm.Histograms {
				h, ok := localModel.ParsePromHistogramPair(pair)
				if !ok {
					continue
				}
				acc := tsHists[h.TsUnix]
				acc.addBuckets(h.Buckets)
				tsHists[h.TsUnix] = acc
			}
		}
		mu.Lock()
		for ts, hAcc := range tsHists {
			getLatPt(ts).P95OverheadMs = quantileMs(hAcc, 0.95)
		}
		mu.Unlock()
		return nil
	})

	if err := g.Wait(); err != nil {
		out.Available = false
		return out
	}

	out.Available = true
	for ts, acc := range rpsByTs {
		out.RPSPoints = append(out.RPSPoints, promModel.RPSPoint{
			TsUnix: ts,
			OkRPS:  round6(acc.ok),
			ErrRPS: round6(acc.err),
		})
	}
	slices.SortFunc(out.RPSPoints, func(a, b promModel.RPSPoint) int {
		return cmp.Compare(a.TsUnix, b.TsUnix)
	})

	for _, pt := range latByTs {
		out.LatencyPoints = append(out.LatencyPoints, *pt)
	}
	slices.SortFunc(out.LatencyPoints, func(a, b promModel.LatencyPoint) int {
		return cmp.Compare(a.TsUnix, b.TsUnix)
	})
	return out
}

func (s *Service) instantQuery(ctx context.Context, expr string) ([]localModel.QuerySampleRep, error) {
	vals := url.Values{}
	vals.Set("query", expr)
	vals.Set("timeout", promQueryTimeout)
	var rep localModel.QueryRep
	if _, err := s.sendRequest(ctx, http.MethodGet, "/api/v1/query?"+vals.Encode(), &rep); err != nil {
		return nil, err
	}
	if rep.Status != "success" {
		return nil, fmt.Errorf("prometheus query error: %s", rep.Error)
	}
	return rep.Data.Result, nil
}

func (s *Service) rangeQuery(ctx context.Context, expr string, start, end, stepSec int64) ([]localModel.QuerySampleRep, error) {
	vals := url.Values{}
	vals.Set("query", expr)
	vals.Set("start", strconv.FormatInt(start, 10))
	vals.Set("end", strconv.FormatInt(end, 10))
	vals.Set("step", strconv.FormatInt(stepSec, 10))
	vals.Set("timeout", promQueryTimeout)
	var rep localModel.QueryRep
	if _, err := s.sendRequest(ctx, http.MethodGet, "/api/v1/query_range?"+vals.Encode(), &rep); err != nil {
		return nil, err
	}
	if rep.Status != "success" {
		return nil, fmt.Errorf("prometheus query_range error: %s", rep.Error)
	}
	return rep.Data.Result, nil
}

func (s *Service) sendRequest(
	ctx context.Context,
	method, path string,
	repObj any,
) ([]byte, error) {
	uri := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		uri = s.baseURL + path
	}

	req, err := http.NewRequestWithContext(ctx, method, uri, nil)
	if err != nil {
		return nil, fmt.Errorf("http.NewRequestWithContext: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: prometheus Do: %w", errs.ServiceNA, err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: prometheus ReadAll: %w", errs.ServiceNA, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return rawBody, fmt.Errorf("%w: prometheus status %d: %s", errs.ServiceNA, resp.StatusCode, string(rawBody))
	}

	if repObj != nil && len(rawBody) > 0 {
		if err = json.Unmarshal(rawBody, repObj); err != nil {
			return rawBody, fmt.Errorf("prometheus json.Unmarshal: %w", err)
		}
	}
	return rawBody, nil
}

func doSingleflight[T any](ctx context.Context, sf *singleflight.Group, key string, fn func(context.Context) (T, error)) (T, error) {
	ch := sf.DoChan(key, func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), promHTTPTimeout)
		defer cancel()
		return fn(sfCtx)
	})
	select {
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			var zero T
			return zero, res.Err
		}
		return res.Val.(T), nil
	}
}

func normalizeWindow(w string) string {
	switch strings.TrimSpace(w) {
	case "5m", "15m", "1h", "24h":
		return strings.TrimSpace(w)
	default:
		return "1h"
	}
}

func cacheTTLForWindow(win string) time.Duration {
	switch normalizeWindow(win) {
	case "5m":
		return 10 * time.Second
	case "15m":
		return 15 * time.Second
	case "24h":
		return 2 * time.Minute
	default:
		return 30 * time.Second
	}
}

func normalizeLatencyMode(m string) string {
	if strings.EqualFold(strings.TrimSpace(m), constant.LatencyModeTotal) {
		return constant.LatencyModeTotal
	}
	return constant.LatencyModeTTFB
}

func upstreamHistogramMetric(latencyMode string) string {
	if latencyMode == constant.LatencyModeTotal {
		return "spine_upstream_duration_seconds"
	}
	return "spine_upstream_ttfb_seconds"
}

func metricSelector(metric, filter string) string {
	if filter == "" {
		return metric
	}
	return metric + "{" + filter + "}"
}

func windowRangeParams(w string) (dur time.Duration, stepSec int64, rateWin string) {
	switch normalizeWindow(w) {
	case "15m":
		return 15 * time.Minute, 15, "2m"
	case "1h":
		return time.Hour, 60, "3m"
	case "24h":
		return 24 * time.Hour, 900, "15m"
	default:
		return 5 * time.Minute, 15, "2m"
	}
}

func quotePromLabelVal(v string) (string, bool) {
	s := strings.TrimSpace(v)
	if s == "" || len(s) > 200 {
		return "", false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return strconv.Quote(s), true
}

func buildLabelFilter(caller, target, protocol, method string) string {
	var parts []string
	if q, ok := quotePromLabelVal(caller); ok {
		parts = append(parts, "caller="+q)
	}
	if q, ok := quotePromLabelVal(target); ok {
		parts = append(parts, "target="+q)
	}
	if q, ok := quotePromLabelVal(protocol); ok {
		parts = append(parts, "protocol="+q)
	}
	if q, ok := quotePromLabelVal(method); ok {
		parts = append(parts, "method="+q)
	}
	return strings.Join(parts, ",")
}

func appendFilter(base, extra string) string {
	if base == "" {
		return extra
	}
	return base + "," + extra
}

func takeFirst[T any](items []T, n int) []T {
	if len(items) <= n {
		return items
	}
	return items[:n]
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

func cloneTopology(src *promModel.Topology) *promModel.Topology {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Edges = slices.Clone(src.Edges)
	cp.Nodes = slices.Clone(src.Nodes)
	return &cp
}

func cloneMethodsOverview(src *promModel.MethodsOverview) *promModel.MethodsOverview {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Methods = slices.Clone(src.Methods)
	cp.TopRPS = slices.Clone(src.TopRPS)
	cp.TopSlow = slices.Clone(src.TopSlow)
	cp.TopErrors = slices.Clone(src.TopErrors)
	return &cp
}

func cloneSeries(src *promModel.Series) *promModel.Series {
	if src == nil {
		return nil
	}
	cp := *src
	cp.RPSPoints = slices.Clone(src.RPSPoints)
	cp.LatencyPoints = slices.Clone(src.LatencyPoints)
	return &cp
}

func cacheGet[T any](ctx context.Context, c CacheI, key string) (*T, bool) {
	if c == nil {
		return nil, false
	}
	raw, ok, err := c.Get(ctx, key)
	if err != nil {
		slog.Warn("prometheus cache get failed", "key", key, "error", err)
		return nil, false
	}
	if !ok {
		return nil, false
	}
	var val T
	if err := json.Unmarshal(raw, &val); err != nil {
		slog.Warn("prometheus cache unmarshal failed", "key", key, "error", err)
		return nil, false
	}
	return &val, true
}

func cacheSet(ctx context.Context, c CacheI, key string, val any, ttl time.Duration) {
	if c == nil {
		return
	}
	raw, err := json.Marshal(val)
	if err != nil {
		slog.Warn("prometheus cache marshal failed", "key", key, "error", err)
		return
	}
	if err := c.Set(ctx, key, raw, ttl); err != nil {
		slog.Warn("prometheus cache set failed", "key", key, "error", err)
	}
}

func methodsCacheKey(win, mode string, f promModel.MethodsFilter) string {
	v := url.Values{}
	v.Set("w", win)
	v.Set("lm", mode)
	v.Set("c", strings.TrimSpace(f.Caller))
	v.Set("t", strings.TrimSpace(f.Target))
	v.Set("p", strings.TrimSpace(f.Protocol))
	return "spine:prom:methods:" + v.Encode()
}

func seriesCacheKey(win, mode string, f promModel.SeriesFilter) string {
	v := url.Values{}
	v.Set("w", win)
	v.Set("lm", mode)
	v.Set("c", strings.TrimSpace(f.Caller))
	v.Set("t", strings.TrimSpace(f.Target))
	v.Set("p", strings.TrimSpace(f.Protocol))
	v.Set("m", strings.TrimSpace(f.Method))
	return "spine:prom:series:" + v.Encode()
}
