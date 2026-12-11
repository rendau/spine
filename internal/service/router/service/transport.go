package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/rendau/spine/internal/constant"
	localConstant "github.com/rendau/spine/internal/service/router/service/constant"
)

type reqMetaKey struct{}

type reqMeta struct {
	route        *compiledRoute
	port         int32
	isGRPC       bool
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

type failoverBody struct {
	rc         io.ReadCloser
	readBytes  atomic.Bool
	allowClose atomic.Bool
}

func (b *failoverBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.readBytes.Store(true)
	}
	return n, err
}

func (b *failoverBody) Close() error {
	if !b.allowClose.Load() {
		return nil
	}
	return b.rc.Close()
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

func newBalancingTransport(quarantine *quarantineTracker, discovery DiscoveryI) *balancingTransport {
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
		MaxConnsPerHost:     localConstant.DefaultMaxConnsPerHost,
		MaxIdleConnsPerHost: localConstant.DefaultMaxIdleConnsPerHost,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}

	var pH2C http.Protocols
	pH2C.SetUnencryptedHTTP2(true)

	h2cTr := &http.Transport{
		Protocols:           &pH2C,
		DialContext:         dialCtx,
		MaxConnsPerHost:     localConstant.DefaultMaxConnsPerHost,
		MaxIdleConnsPerHost: localConstant.DefaultMaxIdleConnsPerHost,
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
		MaxConnsPerHost:     localConstant.DefaultMaxConnsPerHost,
		MaxIdleConnsPerHost: localConstant.DefaultMaxIdleConnsPerHost,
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
	var fb *failoverBody
	if origBody != nil && origBody != http.NoBody {
		fb = &failoverBody{rc: origBody}
	}

	var lastErr error
	for idx, cand := range candidates {
		attemptReq := req
		if idx > 0 {
			attemptReq = req.Clone(req.Context())
		}
		attemptReq.URL.Scheme = scheme
		attemptReq.URL.Host = cand.addr
		if meta.route.route.Kind == constant.SvcKindExternal {
			attemptReq.Host = cand.addr
		}
		if fb != nil {
			attemptReq.Body = fb
		}

		start := time.Now()
		res, err := baseTr.RoundTrip(attemptReq)
		meta.upstreamNano.Add(time.Since(start).Nanoseconds())

		if err == nil {
			if fb != nil {
				fb.allowClose.Store(true)
			}
			if res.Body != nil {
				res.Body = &trackingBody{
					rc:   res.Body,
					res:  res,
					meta: meta,
				}
			}
			return res, nil
		}

		lastErr = err

		// TCP failover разрешён только при ошибке установки соединения ДО отправки любых байтов тела
		// и пока клиентский контекст не отменён.
		if req.Context().Err() != nil {
			break
		}
		if fb != nil && fb.readBytes.Load() {
			break
		}
		if _, isDialErr := errors.AsType[*dialConnectError](err); isDialErr {
			if cand.isPodIP {
				t.quarantine.Mark(cand.addr)
			}
			continue
		}
		break
	}

	if origBody != nil {
		_ = origBody.Close()
	}
	return nil, lastErr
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
