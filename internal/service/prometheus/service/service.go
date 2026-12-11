package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/rendau/spine/internal/errs"
	promModel "github.com/rendau/spine/internal/service/prometheus/model"
	localModel "github.com/rendau/spine/internal/service/prometheus/service/model"
)

type Service struct {
	baseURL    string
	httpClient *http.Client
}

func New(prometheusURL string) *Service {
	base := strings.TrimRight(strings.TrimSpace(prometheusURL), "/")
	return &Service{
		baseURL: base,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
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

func (s *Service) GetTopology(ctx context.Context, window string) (*promModel.Topology, error) {
	win := normalizeWindow(window)
	out := &promModel.Topology{
		Configured: s.IsConfigured(),
		Window:     win,
	}
	if !s.IsConfigured() {
		return out, nil
	}

	type edgeKey struct {
		caller   string
		target   string
		protocol string
	}

	var mu sync.Mutex
	edgesMap := make(map[edgeKey]*promModel.Edge)
	getEdge := func(m map[string]string) *promModel.Edge {
		k := edgeKey{
			caller:   m["caller"],
			target:   m["target"],
			protocol: m["protocol"],
		}
		if k.caller == "" {
			k.caller = "unknown"
		}
		if k.target == "" {
			k.target = "unknown"
		}
		e, ok := edgesMap[k]
		if !ok {
			e = &promModel.Edge{
				Caller:   k.caller,
				Target:   k.target,
				Protocol: k.protocol,
			}
			edgesMap[k] = e
		}
		return e
	}

	g, gCtx := errgroup.WithContext(ctx)

	// 1. RPS по рёбрам caller -> target
	g.Go(func() error {
		samples, err := s.instantQuery(gCtx, fmt.Sprintf(`sum by (caller, target, protocol) (rate(spine_request_total[%s]))`, win))
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			if _, v, ok := localModel.ParsePromSamplePair(sm.Value); ok && v > 0 {
				getEdge(sm.Metric).RPS = round4(v)
			}
		}
		mu.Unlock()
		return nil
	})

	// 2. Error RPS по рёбрам
	g.Go(func() error {
		samples, err := s.instantQuery(gCtx, fmt.Sprintf(`sum by (caller, target, protocol) (rate(spine_request_total{status="error"}[%s]))`, win))
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			if _, v, ok := localModel.ParsePromSamplePair(sm.Value); ok && v > 0 {
				getEdge(sm.Metric).ErrorRPS = round4(v)
			}
		}
		mu.Unlock()
		return nil
	})

	// 3. Upstream latency квантили по рёбрам (p50, p95, p99)
	for _, q := range []struct {
		phi   string
		apply func(e *promModel.Edge, ms float64)
	}{
		{"0.50", func(e *promModel.Edge, ms float64) { e.P50UpstreamMs = ms }},
		{"0.95", func(e *promModel.Edge, ms float64) { e.P95UpstreamMs = ms }},
		{"0.99", func(e *promModel.Edge, ms float64) { e.P99UpstreamMs = ms }},
	} {
		g.Go(func() error {
			expr := fmt.Sprintf(`histogram_quantile(%s, sum by (caller, target, protocol, le) (rate(spine_upstream_duration_seconds_bucket[%s])))`, q.phi, win)
			samples, err := s.instantQuery(gCtx, expr)
			if err != nil {
				return err
			}
			mu.Lock()
			for _, sm := range samples {
				if _, v, ok := localModel.ParsePromSamplePair(sm.Value); ok && v > 0 {
					q.apply(getEdge(sm.Metric), round3(v*1000))
				}
			}
			mu.Unlock()
			return nil
		})
	}

	// 4. Глобальные квантили upstream и proxy_overhead + active_requests
	g.Go(func() error {
		for _, item := range []struct {
			expr string
			dest *float64
			ms   bool
		}{
			{fmt.Sprintf(`histogram_quantile(0.50, sum by (le) (rate(spine_upstream_duration_seconds_bucket[%s])))`, win), &out.Summary.P50UpstreamMs, true},
			{fmt.Sprintf(`histogram_quantile(0.95, sum by (le) (rate(spine_upstream_duration_seconds_bucket[%s])))`, win), &out.Summary.P95UpstreamMs, true},
			{fmt.Sprintf(`histogram_quantile(0.99, sum by (le) (rate(spine_upstream_duration_seconds_bucket[%s])))`, win), &out.Summary.P99UpstreamMs, true},
			{fmt.Sprintf(`histogram_quantile(0.50, sum by (le) (rate(spine_proxy_overhead_seconds_bucket[%s])))`, win), &out.Summary.P50OverheadMs, true},
			{fmt.Sprintf(`histogram_quantile(0.95, sum by (le) (rate(spine_proxy_overhead_seconds_bucket[%s])))`, win), &out.Summary.P95OverheadMs, true},
			{fmt.Sprintf(`histogram_quantile(0.99, sum by (le) (rate(spine_proxy_overhead_seconds_bucket[%s])))`, win), &out.Summary.P99OverheadMs, true},
			{`sum(spine_active_requests)`, &out.Summary.ActiveRequests, false},
		} {
			samples, err := s.instantQuery(gCtx, item.expr)
			if err != nil {
				return err
			}
			if len(samples) > 0 {
				if _, v, ok := localModel.ParsePromSamplePair(samples[0].Value); ok && v > 0 {
					mu.Lock()
					if item.ms {
						*item.dest = round3(v * 1000)
					} else {
						*item.dest = round3(v)
					}
					mu.Unlock()
				}
			}
		}
		return nil
	})

	if err := g.Wait(); err != nil {
		out.Available = false
		out.ErrorMessage = err.Error()
		return out, nil
	}

	out.Available = true
	edges := make([]promModel.Edge, 0, len(edgesMap))
	var totalRPS, totalErrRPS float64
	for _, e := range edgesMap {
		if e.RPS <= 0 && e.ErrorRPS <= 0 {
			continue
		}
		if e.RPS > 0 {
			e.ErrorRate = round4(min(e.ErrorRPS/e.RPS, 1))
		}
		totalRPS += e.RPS
		totalErrRPS += e.ErrorRPS
		edges = append(edges, *e)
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
	out.Summary.TotalRPS = round4(totalRPS)
	out.Summary.ErrorRPS = round4(totalErrRPS)
	if totalRPS > 0 {
		out.Summary.ErrorRate = round4(min(totalErrRPS/totalRPS, 1))
	}

	return out, nil
}

func (s *Service) GetSeries(ctx context.Context, window, caller, target string) (*promModel.Series, error) {
	out := &promModel.Series{}
	if !s.IsConfigured() {
		return out, nil
	}

	winDur, stepSec, rateWin := windowRangeParams(window)
	now := time.Now()
	start := now.Add(-winDur).Unix()
	end := now.Unix()

	filter := buildLabelFilter(caller, target)
	errFilter := appendFilter(filter, `status="error"`)
	okFilter := appendFilter(filter, `status="ok"`)

	rpsByTs := make(map[int64]*promModel.RPSPoint)
	latByTs := make(map[int64]*promModel.LatencyPoint)
	var mu sync.Mutex

	getRPSPt := func(ts int64) *promModel.RPSPoint {
		pt, ok := rpsByTs[ts]
		if !ok {
			pt = &promModel.RPSPoint{TsUnix: ts}
			rpsByTs[ts] = pt
		}
		return pt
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

	g.Go(func() error {
		samples, err := s.rangeQuery(gCtx, fmt.Sprintf(`sum(rate(spine_request_total{%s}[%s]))`, okFilter, rateWin), start, end, stepSec)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			for _, pair := range sm.Values {
				if ts, v, ok := localModel.ParsePromSamplePair(pair); ok {
					getRPSPt(ts).OkRPS = round4(v)
				}
			}
		}
		mu.Unlock()
		return nil
	})

	g.Go(func() error {
		samples, err := s.rangeQuery(gCtx, fmt.Sprintf(`sum(rate(spine_request_total{%s}[%s]))`, errFilter, rateWin), start, end, stepSec)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			for _, pair := range sm.Values {
				if ts, v, ok := localModel.ParsePromSamplePair(pair); ok {
					getRPSPt(ts).ErrRPS = round4(v)
				}
			}
		}
		mu.Unlock()
		return nil
	})

	g.Go(func() error {
		expr := fmt.Sprintf(`histogram_quantile(0.50, sum by (le) (rate(spine_upstream_duration_seconds_bucket{%s}[%s])))`, filter, rateWin)
		samples, err := s.rangeQuery(gCtx, expr, start, end, stepSec)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			for _, pair := range sm.Values {
				if ts, v, ok := localModel.ParsePromSamplePair(pair); ok {
					getLatPt(ts).P50UpstreamMs = round3(v * 1000)
				}
			}
		}
		mu.Unlock()
		return nil
	})

	g.Go(func() error {
		expr := fmt.Sprintf(`histogram_quantile(0.95, sum by (le) (rate(spine_upstream_duration_seconds_bucket{%s}[%s])))`, filter, rateWin)
		samples, err := s.rangeQuery(gCtx, expr, start, end, stepSec)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			for _, pair := range sm.Values {
				if ts, v, ok := localModel.ParsePromSamplePair(pair); ok {
					getLatPt(ts).P95UpstreamMs = round3(v * 1000)
				}
			}
		}
		mu.Unlock()
		return nil
	})

	g.Go(func() error {
		expr := fmt.Sprintf(`histogram_quantile(0.95, sum by (le) (rate(spine_proxy_overhead_seconds_bucket[%s])))`, rateWin)
		samples, err := s.rangeQuery(gCtx, expr, start, end, stepSec)
		if err != nil {
			return err
		}
		mu.Lock()
		for _, sm := range samples {
			for _, pair := range sm.Values {
				if ts, v, ok := localModel.ParsePromSamplePair(pair); ok {
					getLatPt(ts).P95OverheadMs = round3(v * 1000)
				}
			}
		}
		mu.Unlock()
		return nil
	})

	if err := g.Wait(); err != nil {
		out.Available = false
		return out, nil
	}

	out.Available = true
	for _, pt := range rpsByTs {
		out.RPSPoints = append(out.RPSPoints, *pt)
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

	return out, nil
}

func (s *Service) instantQuery(ctx context.Context, expr string) ([]localModel.QuerySampleRep, error) {
	vals := url.Values{}
	vals.Set("query", expr)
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

func normalizeWindow(w string) string {
	switch strings.TrimSpace(w) {
	case "5m", "15m", "1h", "24h":
		return strings.TrimSpace(w)
	default:
		return "5m"
	}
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
		return 5 * time.Minute, 10, "1m"
	}
}

func sanitizePromLabelVal(v string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(v) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func buildLabelFilter(caller, target string) string {
	var parts []string
	if c := sanitizePromLabelVal(caller); c != "" {
		parts = append(parts, fmt.Sprintf(`caller=%q`, c))
	}
	if t := sanitizePromLabelVal(target); t != "" {
		parts = append(parts, fmt.Sprintf(`target=%q`, t))
	}
	return strings.Join(parts, ",")
}

func appendFilter(base, extra string) string {
	if base == "" {
		return extra
	}
	return base + "," + extra
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
