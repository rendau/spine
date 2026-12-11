package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rendau/spine/internal/errs"
)

type Config struct {
	Mode           string // auto | incluster | kubeconfig | disabled
	KubeConfigPath string
	WatchDataPlane bool

	// Поля для автотестов (httptest.Server)
	APIServerURL string
	BearerToken  string
	TLSConfig    *tls.Config
}

type Service struct {
	cfg  Config
	auth *apiAuthConfig

	httpClient  *http.Client
	watchClient *http.Client

	podsIdx      *podsIndex
	endpointsIdx *endpointsIndex
	servicesIdx  *servicesIndex

	callersByIP   atomic.Pointer[map[string]string]
	podsByService atomic.Pointer[map[string]svcSlicesView]
	servicePorts  atomic.Pointer[map[string]map[int32]string]

	podsConnected      atomic.Bool
	endpointsConnected atomic.Bool

	wg sync.WaitGroup
}

func New(cfg Config) *Service {
	auth, err := resolveAuthConfig(cfg)
	if err != nil {
		slog.Warn("k8s discovery disabled: failed to load cluster config", "error", err)
	}

	s := &Service{
		cfg:          cfg,
		auth:         auth,
		podsIdx:      newPodsIndex(),
		endpointsIdx: newEndpointsIndex(),
		servicesIdx:  newServicesIndex(),
	}

	emptyCallers := make(map[string]string)
	emptyPods := make(map[string]svcSlicesView)
	emptySvcPorts := make(map[string]map[int32]string)
	s.callersByIP.Store(&emptyCallers)
	s.podsByService.Store(&emptyPods)
	s.servicePorts.Store(&emptySvcPorts)

	if auth != nil {
		transport := &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   2 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout: 2 * time.Second,
			TLSClientConfig:     auth.tlsConfig,
			MaxConnsPerHost:     20,
			MaxIdleConnsPerHost: 20,
			IdleConnTimeout:     90 * time.Second,
		}

		s.httpClient = &http.Client{
			Timeout:   15 * time.Second,
			Transport: transport,
		}
		s.watchClient = &http.Client{
			Timeout:   0,
			Transport: transport,
		}
	}

	return s
}

func (s *Service) IsAvailable() bool {
	return s.auth != nil
}

func (s *Service) IsConnected() bool {
	if s.auth == nil {
		return false
	}
	if !s.cfg.WatchDataPlane {
		return true
	}
	return s.podsConnected.Load() && s.endpointsConnected.Load()
}

func (s *Service) Start(ctx context.Context) {
	if s.auth == nil {
		slog.Info("k8s integration disabled (running outside kubernetes)")
		return
	}
	if !s.cfg.WatchDataPlane {
		slog.Info("k8s client initialized for control-plane service discovery", "api", s.auth.baseURL)
		return
	}

	slog.Info("starting k8s data-plane watchers (Pods, EndpointSlices & Services)", "api", s.auth.baseURL)
	s.wg.Go(func() {
		s.watchPodsLoop(ctx)
	})
	s.wg.Go(func() {
		s.watchEndpointSlicesLoop(ctx)
	})
	s.wg.Go(func() {
		s.watchServicesLoop(ctx)
	})
}

func (s *Service) Wait() {
	s.wg.Wait()
}

func (s *Service) ResolveCaller(remoteAddr string) (string, bool) {
	if s.auth == nil {
		return "", false
	}
	ip := extractIPFromRemoteAddr(remoteAddr)
	if ip == "" {
		return "", false
	}
	m := s.callersByIP.Load()
	if m == nil {
		return "", false
	}
	caller, ok := (*m)[ip]
	return caller, ok
}

func (s *Service) ResolvePodIPs(namespace, service string) []string {
	if s.auth == nil || namespace == "" || service == "" {
		return nil
	}
	m := s.podsByService.Load()
	if m == nil {
		return nil
	}
	key := strings.ToLower(namespace + "/" + service)
	return (*m)[key].ips
}

func (s *Service) ResolveEndpoints(namespace, service string, servicePort int32) []string {
	if s.auth == nil || namespace == "" || service == "" || servicePort <= 0 {
		return nil
	}
	m := s.podsByService.Load()
	if m == nil {
		return nil
	}
	key := strings.ToLower(namespace + "/" + service)
	view, ok := (*m)[key]
	if !ok {
		return nil
	}
	var svcPorts map[int32]string
	if spMap := s.servicePorts.Load(); spMap != nil {
		svcPorts = (*spMap)[key]
	}
	return buildResolvedEndpoints(view, svcPorts, servicePort)
}

func (s *Service) sendRequest(
	ctx context.Context,
	method, path string,
	reqObj, repObj any,
) ([]byte, error) {
	if s.auth == nil || s.httpClient == nil {
		return nil, errs.ServiceNA
	}

	uri := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		uri = s.auth.baseURL + path
	}

	var reqBody io.Reader
	if reqObj != nil {
		b, err := json.Marshal(reqObj)
		if err != nil {
			return nil, fmt.Errorf("json.Marshal: %w", err)
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, uri, reqBody)
	if err != nil {
		return nil, fmt.Errorf("http.NewRequestWithContext: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if reqObj != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := s.auth.tokenFn(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: http.Do %s: %w", errs.ServiceNA, path, err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: io.ReadAll: %w", errs.ServiceNA, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return rawBody, fmt.Errorf("%w: k8s %s status %d: %s", errs.ServiceNA, path, resp.StatusCode, string(rawBody))
	}

	if repObj != nil && len(rawBody) > 0 {
		if err = json.Unmarshal(rawBody, repObj); err != nil {
			return rawBody, fmt.Errorf("json.Unmarshal %s: %w", path, err)
		}
	}

	return rawBody, nil
}

func (s *Service) openWatchStream(ctx context.Context, path string) (io.ReadCloser, error) {
	if s.auth == nil || s.watchClient == nil {
		return nil, errs.ServiceNA
	}

	uri := s.auth.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, fmt.Errorf("http.NewRequestWithContext: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if tok := s.auth.tokenFn(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := s.watchClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("watch Do %s: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("watch %s status %d: %s", path, resp.StatusCode, string(body))
	}

	return resp.Body, nil
}

func extractIPFromRemoteAddr(remoteAddr string) string {
	raw := strings.TrimSpace(remoteAddr)
	if raw == "" {
		return ""
	}
	if ap, err := netip.ParseAddrPort(raw); err == nil {
		return ap.Addr().Unmap().String()
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	if addr, err := netip.ParseAddr(raw); err == nil {
		return addr.Unmap().String()
	}
	return ""
}

func sleepWithCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
