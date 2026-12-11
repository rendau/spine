package service

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

type chanListener struct {
	addr   net.Addr
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{
		addr:   addr,
		conns:  make(chan net.Conn, 128),
		closed: make(chan struct{}),
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c, ok := <-l.conns:
		if !ok {
			return nil, net.ErrClosed
		}
		return c, nil
	case <-l.closed:
		// Дочитываем уже положенные в буфер соединения, чтобы ни одно принятое соединение не потерялось
		select {
		case c, ok := <-l.conns:
			if ok {
				return c, nil
			}
		default:
		}
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() {
		close(l.closed)
	})
	return nil
}

func (l *chanListener) Addr() net.Addr {
	return l.addr
}

type serverEpoch struct {
	id        uint64
	srv       *http.Server
	lis       *chanListener
	expiresAt time.Time
}

// managedServer принимает как HTTP/1.1, так и Unencrypted HTTP/2 (h2c) на одном TCP-порту
// и мягко ротирует долгоживущие соединения по MaxConnectionAge (±10% джиттер) через штатный
// HTTP/2 GOAWAY (http.Server.Shutdown эпохи), не прерывая активные запросы и стримы.
type managedServer struct {
	addr             string
	handler          http.Handler
	maxConnectionAge time.Duration
	shutdownTimeout  time.Duration

	tcpLis        net.Listener
	acceptedConns atomic.Uint64

	mu      sync.Mutex
	epochs  map[uint64]*serverEpoch
	current *serverEpoch
	nextID  uint64
	stopped bool

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func newManagedServer(addr string, handler http.Handler, maxConnAge, shutdownTimeout time.Duration) *managedServer {
	if shutdownTimeout <= 0 {
		shutdownTimeout = 30 * time.Second
	}
	return &managedServer{
		addr:             addr,
		handler:          handler,
		maxConnectionAge: maxConnAge,
		shutdownTimeout:  shutdownTimeout,
		epochs:           make(map[uint64]*serverEpoch),
		stopCh:           make(chan struct{}),
	}
}

func (m *managedServer) Start() error {
	lis, err := net.Listen("tcp", m.addr)
	if err != nil {
		return err
	}
	m.tcpLis = lis

	m.mu.Lock()
	m.current = m.spawnEpochLocked()
	m.mu.Unlock()

	m.wg.Go(func() {
		m.acceptLoop()
	})
	if m.maxConnectionAge > 0 {
		m.wg.Go(func() {
			m.rotationLoop()
		})
	}
	return nil
}

func (m *managedServer) Addr() string {
	if m.tcpLis == nil {
		return m.addr
	}
	return m.tcpLis.Addr().String()
}

func (m *managedServer) AcceptedConnections() uint64 {
	return m.acceptedConns.Load()
}

func (m *managedServer) buildHTTPServer() *http.Server {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	return &http.Server{
		Handler:           m.handler,
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    512 * 1024,
		HTTP2: &http.HTTP2Config{
			MaxConcurrentStreams:          1000,
			MaxReceiveBufferPerConnection: 2 * 1024 * 1024,
			MaxReceiveBufferPerStream:     1 * 1024 * 1024,
			PingTimeout:                   15 * time.Second,
		},
	}
}

func (m *managedServer) jitteredAge() time.Duration {
	if m.maxConnectionAge <= 0 {
		return 0
	}
	// ±10% джиттер: [0.9, 1.1) * maxConnectionAge
	factor := 0.9 + rand.Float64()*0.2
	return time.Duration(float64(m.maxConnectionAge) * factor)
}

func (m *managedServer) spawnEpochLocked() *serverEpoch {
	m.nextID++
	id := m.nextID
	cl := newChanListener(m.tcpLis.Addr())
	srv := m.buildHTTPServer()

	var exp time.Time
	if m.maxConnectionAge > 0 {
		exp = time.Now().Add(m.jitteredAge())
	}

	ep := &serverEpoch{
		id:        id,
		srv:       srv,
		lis:       cl,
		expiresAt: exp,
	}
	m.epochs[id] = ep

	m.wg.Go(func() {
		_ = srv.Serve(cl)
	})

	return ep
}

func (m *managedServer) acceptLoop() {
	for {
		conn, err := m.tcpLis.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		m.acceptedConns.Add(1)

		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(30 * time.Second)
		}

		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			_ = conn.Close()
			return
		}
		ep := m.current
		// Если текущая эпоха уже приблизилась к своему возрасту ротации, новые коннекты пускаем в свежую эпоху
		if m.maxConnectionAge > 0 && time.Now().After(ep.expiresAt) {
			old := ep
			ep = m.spawnEpochLocked()
			m.current = ep
			m.retireEpochAsync(old)
		}
		select {
		case ep.lis.conns <- conn:
			m.mu.Unlock()
		default:
			m.mu.Unlock()
			// Канал переполнен при резком всплеске — обрабатываем в отдельной горутине доставки без блокировки мутекса
			go func(e *serverEpoch, c net.Conn) {
				select {
				case e.lis.conns <- c:
				case <-e.lis.closed:
					_ = c.Close()
				}
			}(ep, conn)
		}
	}
}

func (m *managedServer) rotationLoop() {
	tick := m.maxConnectionAge / 4
	if tick < 25*time.Millisecond {
		tick = 25 * time.Millisecond
	}
	if tick > 5*time.Second {
		tick = 5 * time.Second
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case now := <-ticker.C:
			m.mu.Lock()
			if m.stopped || m.current == nil {
				m.mu.Unlock()
				continue
			}
			if !m.current.expiresAt.IsZero() && now.After(m.current.expiresAt) {
				old := m.current
				m.current = m.spawnEpochLocked()
				m.retireEpochAsync(old)
			}
			m.mu.Unlock()
		}
	}
}

func (m *managedServer) retireEpochAsync(ep *serverEpoch) {
	m.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), m.shutdownTimeout)
		defer cancel()

		_ = ep.srv.Shutdown(ctx)

		m.mu.Lock()
		delete(m.epochs, ep.id)
		m.mu.Unlock()
	})
}

func (m *managedServer) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil
	}
	m.stopped = true
	close(m.stopCh)

	epochs := make([]*serverEpoch, 0, len(m.epochs))
	for _, ep := range m.epochs {
		epochs = append(epochs, ep)
	}
	m.mu.Unlock()

	if m.tcpLis != nil {
		_ = m.tcpLis.Close()
	}

	g, gCtx := errgroup.WithContext(ctx)
	for _, ep := range epochs {
		g.Go(func() error {
			return ep.srv.Shutdown(gCtx)
		})
	}
	err := g.Wait()
	m.wg.Wait()
	return err
}
