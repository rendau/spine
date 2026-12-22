package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/rendau/spine/internal/constant"
	localConstant "github.com/rendau/spine/internal/service/router/service/constant"
)

type byteSlicePool struct {
	pool sync.Pool
}

func newByteSlicePool() *byteSlicePool {
	return &byteSlicePool{
		pool: sync.Pool{
			New: func() any {
				buf := make([]byte, localConstant.BufferSize)
				return &buf
			},
		},
	}
}

func (p *byteSlicePool) Get() []byte {
	bufPtr := p.pool.Get().(*[]byte)
	return *bufPtr
}

func (p *byteSlicePool) Put(b []byte) {
	if cap(b) < localConstant.BufferSize {
		return
	}
	b = b[:localConstant.BufferSize]
	p.pool.Put(&b)
}

func (s *Service) newReverseProxy() *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport:     s.transport,
		FlushInterval: -1,
		BufferPool:    newByteSlicePool(),
		Rewrite: func(preq *httputil.ProxyRequest) {
			preq.Out.URL.RawPath = preq.In.URL.RawPath
			preq.Out.URL.RawQuery = preq.In.URL.RawQuery
			preq.Out.Host = preq.In.Host

			// Сохраняем цепочку клиентского IP и оригинальные схему/хост от внешнего шлюза (ruto-gateway).
			if xff := preq.In.Header["X-Forwarded-For"]; len(xff) > 0 {
				preq.Out.Header["X-Forwarded-For"] = append([]string(nil), xff...)
			}
			preq.SetXForwarded()
			for _, hdr := range []string{"X-Forwarded-Proto", "X-Forwarded-Host"} {
				if vals := preq.In.Header.Values(hdr); len(vals) > 0 {
					preq.Out.Header[hdr] = append([]string(nil), vals...)
				}
			}

			// gRPC over HTTP/2 требует сохранения TE: trailers, который ReverseProxy удаляет как hop-by-hop.
			if isGRPCRequest(preq.In) || strings.EqualFold(preq.In.Header.Get("TE"), "trailers") {
				preq.Out.Header.Set("TE", "trailers")
			}

			// Сквозной проброс заголовков распределённой трассировки без изменений
			for _, hdr := range []string{"uber-trace-id", "traceparent", "tracestate"} {
				if vals := preq.In.Header.Values(hdr); len(vals) > 0 {
					preq.Out.Header[hdr] = append([]string(nil), vals...)
				}
			}
		},
		ModifyResponse: func(res *http.Response) error {
			meta, _ := res.Request.Context().Value(reqMetaKey{}).(*reqMeta)
			if meta == nil {
				return nil
			}
			meta.httpStatus.Store(int32(res.StatusCode))

			if meta.isGRPC {
				// Если gRPC сервер ответил Trailers-Only (например, ошибка с common.ErrorRep без DATA-фрейма),
				// Go http.Transport кладёт Grpc-* в res.Header. Переносим их в res.Trailer, чтобы ReverseProxy
				// отправил финальный HTTP/2 HEADERS(END_STREAM) фрейм с трейлерами, и gRPC-клиент сохранил
				// оригинальный status.Code и Grpc-Status-Details-Bin.
				if gs := res.Header.Get("Grpc-Status"); gs != "" {
					meta.setGrpcStatus(gs)
					if res.Trailer == nil {
						res.Trailer = make(http.Header, 3)
					}
					for k, vv := range res.Header {
						if strings.HasPrefix(strings.ToLower(k), "grpc-") {
							res.Trailer[k] = vv
							delete(res.Header, k)
						}
					}
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			meta, _ := r.Context().Value(reqMetaKey{}).(*reqMeta)
			if meta != nil {
				meta.proxyFailed.Store(true)
			}

			if errors.Is(err, context.Canceled) {
				if meta != nil {
					if meta.isGRPC {
						meta.setGrpcStatus(strconv.Itoa(int(codes.Canceled)))
						writeGRPCError(w, codes.Canceled, "client canceled request")
					} else {
						meta.httpStatus.Store(499)
					}
				}
				return
			}

			slog.Warn("router upstream error", "host", r.Host, "path", r.URL.Path, "error", err)

			if meta != nil && meta.isGRPC {
				code := codes.Unavailable
				msg := "upstream unavailable"
				if errors.Is(err, context.DeadlineExceeded) {
					code = codes.DeadlineExceeded
					msg = "upstream deadline exceeded"
				}
				meta.setGrpcStatus(strconv.Itoa(int(code)))
				writeGRPCError(w, code, msg)
				return
			}

			httpCode := http.StatusBadGateway
			if errors.Is(err, context.DeadlineExceeded) {
				httpCode = http.StatusGatewayTimeout
			}
			if meta != nil {
				meta.httpStatus.Store(int32(httpCode))
			}
			writeJSONError(w, httpCode, "upstream_unavailable", "failed to reach upstream service")
		},
	}
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	totalStart := time.Now()
	isGRPC := isGRPCRequest(r)
	protocol := constant.ProtocolHTTP
	if isGRPC {
		protocol = constant.ProtocolGRPC
	}

	caller := localConstant.CallerUnknown
	if s.discovery != nil {
		if c, ok := s.discovery.ResolveCaller(r.RemoteAddr); ok && c != "" {
			caller = c
		}
	}

	route, targetLabel := s.resolveRoute(r.Host)
	rawMethodLabel, httpVerb := NormalizeRouteLabel(r.Method, r.URL.Path, isGRPC)
	methodLabel := s.methodLim.resolve(targetLabel, rawMethodLabel, isGRPC, httpVerb)

	if route == nil {
		s.observeRequest(protocol, caller, localConstant.TargetUnknown, methodLabel, isGRPC, http.StatusNotFound, codes.Unimplemented, totalStart, 0, 0)
		if isGRPC {
			writeGRPCError(w, codes.Unimplemented, "unknown spine target service for authority "+r.Host)
		} else {
			writeJSONError(w, http.StatusNotFound, "target_not_found", "unknown spine target service for host "+r.Host)
		}
		return
	}

	port := route.selectPort(isGRPC)
	if port <= 0 && !hasExplicitPort(route.fallbackHost()) {
		s.observeRequest(protocol, caller, targetLabel, methodLabel, isGRPC, http.StatusBadGateway, codes.Unavailable, totalStart, 0, 0)
		if isGRPC {
			writeGRPCError(w, codes.Unavailable, "target port is not configured for "+targetLabel)
		} else {
			writeJSONError(w, http.StatusBadGateway, "port_not_configured", "target port is not configured for "+targetLabel)
		}
		return
	}

	activeGauge := s.metrics.activeRequests.WithLabelValues(protocol, targetLabel)
	activeGauge.Inc()
	defer activeGauge.Dec()

	meta := &reqMeta{
		route:  route,
		port:   port,
		isGRPC: isGRPC,
	}

	// Для HTTP/1.1 мягко закрываем keep-alive соединение заголовком ответа, чтобы клиент (например, ruto-gateway)
	// не попал в гонку переиспользования закрываемого сокета на неидемпотентном POST-запросе.
	if r.ProtoMajor == 1 && !isUpgradeRequest(r) && (s.draining.Load() || isRetiringEpoch(r.Context())) {
		w.Header().Set("Connection", "close")
	}

	ctx := context.WithValue(r.Context(), reqMetaKey{}, meta)
	s.proxy.ServeHTTP(w, r.WithContext(ctx))

	upstreamDur := time.Duration(meta.upstreamNano.Load())
	ttfbDur := min(time.Duration(meta.ttfbNano.Load()), upstreamDur)
	if isGRPC {
		grpcCode := parseGRPCCode(meta.getGrpcStatus(), meta.proxyFailed.Load())
		s.observeRequest(protocol, caller, targetLabel, methodLabel, true, int(meta.httpStatus.Load()), grpcCode, totalStart, ttfbDur, upstreamDur)
	} else {
		httpCode := int(meta.httpStatus.Load())
		if httpCode == 0 {
			httpCode = http.StatusOK
		}
		s.observeRequest(protocol, caller, targetLabel, methodLabel, false, httpCode, codes.OK, totalStart, ttfbDur, upstreamDur)
	}
}

func (s *Service) observeRequest(
	protocol, caller, target, method string,
	isGRPC bool,
	httpCode int,
	grpcCode codes.Code,
	totalStart time.Time,
	ttfbDur time.Duration,
	upstreamDur time.Duration,
) {
	totalDur := time.Since(totalStart)
	overhead := max(totalDur-upstreamDur, 0)

	var statusLabel, codeLabel string
	if isGRPC {
		codeLabel = grpcCode.String()
		if grpcCode == codes.OK {
			statusLabel = "ok"
		} else {
			statusLabel = "error"
		}
	} else {
		codeLabel = strconv.Itoa(httpCode)
		if httpCode == http.StatusSwitchingProtocols || (httpCode >= 200 && httpCode < 400) {
			statusLabel = "ok"
		} else {
			statusLabel = "error"
		}
	}

	s.metrics.requestTotal.WithLabelValues(protocol, caller, target, method, statusLabel, codeLabel).Inc()
	if ttfbDur > 0 {
		s.metrics.upstreamTTFB.WithLabelValues(protocol, caller, target, method).Observe(ttfbDur.Seconds())
	}
	if upstreamDur > 0 {
		s.metrics.upstreamDuration.WithLabelValues(protocol, caller, target, method).Observe(upstreamDur.Seconds())
	}
	s.metrics.proxyOverhead.WithLabelValues(protocol).Observe(overhead.Seconds())
}

func (s *Service) resolveRoute(hostHeader string) (*compiledRoute, string) {
	cs := s.snapshot.Load()
	if cs == nil {
		return nil, localConstant.TargetUnknown
	}

	host := stripPortAndDot(hostHeader)
	if host == "" {
		return nil, localConstant.TargetUnknown
	}

	var prefix string
	if s.domainSuffix != "" && strings.HasSuffix(host, s.domainSuffix) {
		prefix = strings.TrimSuffix(host, s.domainSuffix)
	} else {
		// На случай прямого обращения с коротким именем alias в Host
		prefix = host
	}
	if prefix == "" {
		return nil, localConstant.TargetUnknown
	}

	if cr, ok := cs.byAlias[prefix]; ok {
		return cr, cr.route.Alias
	}

	// Поддержка <service>.<namespace>.<spine_domain>
	if svcName, nsName, hasDot := strings.Cut(prefix, "."); hasDot && svcName != "" && nsName != "" && !strings.Contains(nsName, ".") {
		if cr, ok := cs.byK8sKey[nsName+"/"+svcName]; ok {
			return cr, cr.route.Alias
		}
	}

	return nil, localConstant.TargetUnknown
}

func isGRPCRequest(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	return len(ct) >= 16 && strings.EqualFold(ct[:16], "application/grpc")
}

func isUpgradeRequest(r *http.Request) bool {
	return r.Header.Get("Upgrade") != ""
}

func stripPortAndDot(hostport string) string {
	host := strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if idx := strings.LastIndexByte(host, ':'); idx > 0 && !strings.Contains(host, "]") {
		host = host[:idx]
	}
	host = strings.TrimSuffix(host, ".")
	return strings.ToLower(host)
}

func hasExplicitPort(host string) bool {
	_, p, err := net.SplitHostPort(host)
	return err == nil && p != ""
}

func parseGRPCCode(gs string, proxyFailed bool) codes.Code {
	if gs == "" {
		if proxyFailed {
			return codes.Unavailable
		}
		return codes.OK
	}
	n, err := strconv.ParseUint(gs, 10, 32)
	if err != nil {
		return codes.Unknown
	}
	return codes.Code(n)
}

func writeGRPCError(w http.ResponseWriter, code codes.Code, msg string) {
	h := w.Header()
	h.Set("Content-Type", "application/grpc")
	h.Set("Trailer", "Grpc-Status, Grpc-Message")
	w.WriteHeader(http.StatusOK)
	h.Set("Grpc-Status", strconv.Itoa(int(code)))
	h.Set("Grpc-Message", msg)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func writeJSONError(w http.ResponseWriter, httpStatus int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    code,
		"message": msg,
	})
}
