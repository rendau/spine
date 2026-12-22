package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rendau/spine/internal/constant"
	localConstant "github.com/rendau/spine/internal/service/router/service/constant"
)

type reqMetaKey struct{}

type reqMeta struct {
	route        *compiledRoute
	port         int32
	isGRPC       bool
	ttfbNano     atomic.Int64
	upstreamNano atomic.Int64
	httpStatus   atomic.Int32
	grpcCodeStr  atomic.Value // string
	proxyFailed  atomic.Bool
}

func (m *reqMeta) setGrpcStatus(val string) {
	if val != "" {
		m.grpcCodeStr.Store(val)
	}
}

func (m *reqMeta) getGrpcStatus() string {
	v, _ := m.grpcCodeStr.Load().(string)
	return v
}

type dialConnectError struct {
	addr string
	err  error
}

func (e *dialConnectError) Error() string {
	return fmt.Sprintf("dial %s: %v", e.addr, e.err)
}

func (e *dialConnectError) Unwrap() error {
	return e.err
}

const maxReplayBodyBytes = 64 * 1024

type replaySource struct {
	mu         sync.Mutex
	rc         io.ReadCloser
	buf        []byte
	overflowed bool
}

func (s *replaySource) readAt(aborted *atomic.Bool, pos *int, p []byte) (int, error) {
	if aborted.Load() {
		return 0, net.ErrClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if aborted.Load() {
		return 0, net.ErrClosed
	}
	if !s.overflowed && *pos < len(s.buf) {
		n := copy(p, s.buf[*pos:])
		*pos += n
		return n, nil
	}
	n, err := s.rc.Read(p)
	if n > 0 && !s.overflowed {
		if len(s.buf)+n <= maxReplayBodyBytes {
			s.buf = append(s.buf, p[:n]...)
			*pos = len(s.buf)
		} else {
			s.buf = nil
			s.overflowed = true
		}
	}
	return n, err
}

func (s *replaySource) canReplay() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.overflowed
}

type attemptBody struct {
	src        *replaySource
	pos        int
	aborted    atomic.Bool
	allowClose atomic.Bool
}

func (b *attemptBody) Read(p []byte) (int, error) {
	return b.src.readAt(&b.aborted, &b.pos, p)
}

func (b *attemptBody) Close() error {
	if !b.allowClose.Load() {
		return nil
	}
	return b.src.rc.Close()
}

type trackingBody struct {
	rc   io.ReadCloser
	res  *http.Response
	meta *reqMeta
}

func (b *trackingBody) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := b.rc.Read(p)
	b.meta.upstreamNano.Add(time.Since(start).Nanoseconds())
	if errors.Is(err, io.EOF) && b.meta.isGRPC && b.res != nil {
		if gs := b.res.Trailer.Get("Grpc-Status"); gs != "" {
			b.meta.setGrpcStatus(gs)
		}
	}
	return n, err
}

func (b *trackingBody) Close() error {
	err := b.rc.Close()
	if b.meta.isGRPC && b.res != nil {
		if gs := b.res.Trailer.Get("Grpc-Status"); gs != "" {
			b.meta.setGrpcStatus(gs)
		}
	}
	return err
}

type balancingTransport struct {
	http1Transport *http.Transport
	h2cTransport   *http.Transport
	h2TLSTransport *http.Transport
	quarantine     *quarantineTracker
	discovery      DiscoveryI
}

func newBalancingTransport(quarantine *quarantineTracker, discovery DiscoveryI, maxConnsPerHost int) *balancingTransport {
	if maxConnsPerHost <= 0 {
		maxConnsPerHost = localConstant.DefaultMaxConnsPerHost
	}
	dialer := &net.Dialer{
		Timeout:   localConstant.DefaultDialTimeout * time.Millisecond,
		KeepAlive: 30 * time.Second,
	}
	dialCtx := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, &dialConnectError{addr: addr, err: err}
		}
		return conn, nil
	}

	tlsTimeout := localConstant.DefaultTLSHandshakeTimeout * time.Millisecond

	var pHTTP1 http.Protocols
	pHTTP1.SetHTTP1(true)
	pHTTP1.SetHTTP2(true)

	http1Tr := &http.Transport{
		Protocols:           &pHTTP1,
		DialContext:         dialCtx,
		TLSHandshakeTimeout: tlsTimeout,
		MaxConnsPerHost:     maxConnsPerHost,
		MaxIdleConnsPerHost: maxConnsPerHost,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}

	var pH2C http.Protocols
	pH2C.SetUnencryptedHTTP2(true)

	h2cTr := &http.Transport{
		Protocols:           &pH2C,
		DialContext:         dialCtx,
		MaxConnsPerHost:     maxConnsPerHost,
		MaxIdleConnsPerHost: maxConnsPerHost,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
		HTTP2: &http.HTTP2Config{
			SendPingTimeout: 15 * time.Second,
			PingTimeout:     5 * time.Second,
		},
	}

	var pH2TLS http.Protocols
	pH2TLS.SetHTTP2(true)

	h2TLSTr := &http.Transport{
		Protocols:           &pH2TLS,
		DialContext:         dialCtx,
		TLSHandshakeTimeout: tlsTimeout,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		MaxConnsPerHost:     maxConnsPerHost,
		MaxIdleConnsPerHost: maxConnsPerHost,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
		HTTP2: &http.HTTP2Config{
			SendPingTimeout: 15 * time.Second,
			PingTimeout:     5 * time.Second,
		},
	}

	return &balancingTransport{
		http1Transport: http1Tr,
		h2cTransport:   h2cTr,
		h2TLSTransport: h2TLSTr,
		quarantine:     quarantine,
		discovery:      discovery,
	}
}

func (t *balancingTransport) CloseIdleConnections() {
	t.http1Transport.CloseIdleConnections()
	t.h2cTransport.CloseIdleConnections()
	t.h2TLSTransport.CloseIdleConnections()
}

type endpointCandidate struct {
	addr    string
	isPodIP bool
}

func (t *balancingTransport) selectCandidates(cr *compiledRoute, port int32) []endpointCandidate {
	portStr := strconv.Itoa(int(port))
	fbHost := cr.fallbackHost()
	var fbAddr string
	if fbHost != "" {
		fbAddr = joinHostPortSafe(fbHost, portStr)
	}

	if cr.route.Kind == constant.SvcKindK8s && t.discovery != nil {
		endpoints := t.discovery.ResolveEndpoints(cr.route.K8sNamespace, cr.route.K8sService, port)
		n := len(endpoints)
		if n > 0 {
			start := int((cr.rrCounter.Add(1) - 1) % uint64(n))
			out := make([]endpointCandidate, 0, n+1)
			for i := range n {
				addr := endpoints[(start+i)%n]
				if !t.quarantine.IsQuarantined(addr) {
					out = append(out, endpointCandidate{addr: addr, isPodIP: true})
				}
			}
			if fbAddr != "" {
				out = append(out, endpointCandidate{addr: fbAddr, isPodIP: false})
			}
			return out
		}
	}

	if fbAddr == "" {
		return nil
	}
	return []endpointCandidate{{addr: fbAddr, isPodIP: isLiteralIP(fbHost)}}
}

func (t *balancingTransport) pickBaseTransport(meta *reqMeta) (*http.Transport, string) {
	tlsOn := meta.route.route.TlsEnabled
	if meta.isGRPC {
		if tlsOn {
			return t.h2TLSTransport, "https"
		}
		return t.h2cTransport, "http"
	}
	if tlsOn {
		return t.http1Transport, "https"
	}
	return t.http1Transport, "http"
}

func (t *balancingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	meta, _ := req.Context().Value(reqMetaKey{}).(*reqMeta)
	if meta == nil || meta.route == nil {
		return nil, errors.New("missing route metadata in proxy request")
	}

	candidates := t.selectCandidates(meta.route, meta.port)
	if len(candidates) == 0 {
		return nil, errors.New("no upstream address configured for target")
	}

	baseTr, scheme := t.pickBaseTransport(meta)

	origBody := req.Body
	var rs *replaySource
	if origBody != nil && origBody != http.NoBody {
		rs = &replaySource{rc: origBody}
	}

	var lastErr error
	for idx, cand := range candidates {
		sameCandRetries := 0

	retrySameCandidate:
		var connReused atomic.Bool
		var staleIdleClosed atomic.Bool
		var wroteReqErr atomic.Pointer[error]
		var wroteHeadersAt atomic.Int64
		var wroteReqAt atomic.Int64
		var firstByteAt atomic.Int64

		attemptReq := req.Clone(req.Context())
		attemptReq.URL.Scheme = scheme
		attemptReq.URL.Host = cand.addr
		if meta.route.route.Kind == constant.SvcKindExternal {
			attemptReq.Host = cand.addr
		}
		var activeAB atomic.Pointer[attemptBody]
		if rs != nil {
			firstAB := &attemptBody{src: rs}
			activeAB.Store(firstAB)
			attemptReq.Body = firstAB
			attemptReq.GetBody = func() (io.ReadCloser, error) {
				if !rs.canReplay() {
					return nil, errors.New("body exceeded replay buffer")
				}
				if prev := activeAB.Load(); prev != nil {
					prev.aborted.Store(true)
				}
				nextAB := &attemptBody{src: rs}
				activeAB.Store(nextAB)
				return nextAB, nil
			}
		}

		start := time.Now()
		sinceStart := func() int64 {
			return max(time.Since(start).Nanoseconds(), 1)
		}
		traceCtx := httptrace.WithClientTrace(attemptReq.Context(), &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) {
				connReused.Store(info.Reused)
				staleIdleClosed.Store(false)
				wroteReqErr.Store(nil)
				wroteHeadersAt.Store(0)
				wroteReqAt.Store(0)
				firstByteAt.Store(0)
				if info.Reused && !meta.isGRPC && !meta.route.route.TlsEnabled && isIdleTCPConnDead(info.Conn) {
					staleIdleClosed.Store(true)
					_ = info.Conn.Close()
				}
			},
			WroteHeaders: func() {
				wroteHeadersAt.CompareAndSwap(0, sinceStart())
			},
			WroteRequest: func(info httptrace.WroteRequestInfo) {
				if info.Err != nil {
					errCopy := info.Err
					wroteReqErr.Store(&errCopy)
				} else {
					wroteReqAt.Store(sinceStart())
				}
			},
			GotFirstResponseByte: func() {
				firstByteAt.CompareAndSwap(0, sinceStart())
			},
		})
		attemptReq = attemptReq.WithContext(traceCtx)

		res, err := baseTr.RoundTrip(attemptReq)
		rtElapsed := max(time.Since(start).Nanoseconds(), 1)
		meta.upstreamNano.Add(rtElapsed)

		calcAttemptTTFB := func() int64 {
			fb := firstByteAt.Load()
			if fb <= 0 || fb > rtElapsed {
				fb = rtElapsed
			}
			var reqSent int64
			if wr := wroteReqAt.Load(); wr > 0 && wr <= fb {
				reqSent = wr
			} else if wh := wroteHeadersAt.Load(); wh > 0 && wh <= fb {
				reqSent = wh
			}
			return max(fb-reqSent, 1)
		}

		if err == nil {
			meta.ttfbNano.Store(calcAttemptTTFB())
			if cur := activeAB.Load(); cur != nil {
				cur.allowClose.Store(true)
			}
			// Для 101 Switching Protocols (WebSocket / HTTP Upgrade) ReverseProxy требует io.ReadWriteCloser в res.Body.
			if res.Body != nil && res.StatusCode != http.StatusSwitchingProtocols {
				res.Body = &trackingBody{
					rc:   res.Body,
					res:  res,
					meta: meta,
				}
			}
			return res, nil
		}

		if cur := activeAB.Load(); cur != nil {
			cur.aborted.Store(true)
		}
		lastErr = err

		if req.Context().Err() != nil {
			break
		}
		if rs != nil && !rs.canReplay() {
			break
		}
		if _, isDialErr := errors.AsType[*dialConnectError](err); isDialErr {
			if cand.isPodIP {
				t.quarantine.Mark(cand.addr)
			}
			continue
		}

		// Если из пула досталось уже закрытое апстримом idle keep-alive соединение (FIN/RST до или во время записи запроса),
		// либо оборвалось соединение на идемпотентном запросе (GET/HEAD/... или с Idempotency-Key) до получения заголовков ответа —
		// переключаемся на живой под (а для протухшего сокета из пула на последнем кандидате — переоткрываем соединение).
		wErrPtr := wroteReqErr.Load()
		deadReusedConn := staleIdleClosed.Load() ||
			isCannotRewindErr(err) ||
			(connReused.Load() && isServerClosedIdleErr(err)) ||
			(connReused.Load() && isWriteOpDeadConnErr(err)) ||
			(connReused.Load() && wErrPtr != nil && isDeadConnWriteErr(*wErrPtr))
		idempotentConnBreak := isIdempotentHTTP(req) && isBrokenKeepAliveErr(err)
		if deadReusedConn || idempotentConnBreak {
			if (deadReusedConn || connReused.Load()) && idx == len(candidates)-1 && sameCandRetries < 2 {
				sameCandRetries++
				goto retrySameCandidate
			}
			continue
		}
		if wroteHeadersAt.Load() > 0 || wroteReqAt.Load() > 0 {
			meta.ttfbNano.Store(calcAttemptTTFB())
		}
		break
	}

	if origBody != nil {
		_ = origBody.Close()
	}
	return nil, lastErr
}

func isIdempotentHTTP(r *http.Request) bool {
	switch r.Method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	}
	return r.Header.Get("Idempotency-Key") != "" || r.Header.Get("X-Idempotency-Key") != ""
}

func isDeadConnWriteErr(err error) bool {
	return errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED)
}

func isWriteOpDeadConnErr(err error) bool {
	opErr, ok := errors.AsType[*net.OpError](err)
	return ok && opErr.Op == "write" && isDeadConnWriteErr(opErr.Err)
}

func isCannotRewindErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "cannot rewind body after connection loss")
}

func isServerClosedIdleErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "server closed idle connection")
}

func isBrokenKeepAliveErr(err error) bool {
	return isDeadConnWriteErr(err) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		isServerClosedIdleErr(err)
}

func joinHostPortSafe(host, port string) string {
	// Если в upstream_host уже явно передан host:port — уважаем его, если свой порт не переопределён,
	// либо если port == "0".
	if h, p, err := net.SplitHostPort(host); err == nil && p != "" {
		if port == "" || port == "0" {
			return net.JoinHostPort(h, p)
		}
		return net.JoinHostPort(h, port)
	}
	if port == "" || port == "0" {
		return host
	}
	return net.JoinHostPort(host, port)
}

func isLiteralIP(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	_, err := netip.ParseAddr(host)
	return err == nil
}
