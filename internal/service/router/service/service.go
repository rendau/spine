package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
)

type Config struct {
	ProxyAddr         string
	ExtraProxyAddr    string
	SpineDomain       string
	CoreGrpcAddress   string
	RouterToken       string
	RouterId          string
	PodIp             string
	SnapshotCachePath string
	MaxConnectionAge  time.Duration
	ShutdownTimeout   time.Duration
	QuarantineTTL     time.Duration
}

type Service struct {
	cfg          Config
	domainSuffix string

	routerID  string
	hostName  string
	podIP     string
	startedAt time.Time
	nowFn     func() time.Time

	discovery  DiscoveryI
	quarantine *quarantineTracker
	transport  *balancingTransport
	proxy      *httputil.ReverseProxy
	metrics    *routerMetrics

	snapshot         atomic.Pointer[compiledSnapshot]
	lastApplyUnix    atomic.Int64
	lastErrVal       atomic.Value // string
	started          atomic.Bool
	draining         atomic.Bool
	hasInitialConfig atomic.Bool

	servers []*managedServer

	coreConn   *grpc.ClientConn
	syncCtx    context.Context
	syncCancel context.CancelFunc
	syncWg     sync.WaitGroup
}

func New(cfg Config, discovery DiscoveryI, reg prometheus.Registerer) (*Service, error) {
	domain := strings.ToLower(strings.Trim(strings.TrimSpace(cfg.SpineDomain), "."))
	var suffix string
	if domain != "" {
		suffix = "." + domain
	}

	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 30 * time.Second
	}

	routerID, hostName, podIP := detectHostnameAndIP(cfg.RouterId, cfg.PodIp)

	quarantine := newQuarantineTracker(cfg.QuarantineTTL)
	transport := newBalancingTransport(quarantine, discovery)
	m := newRouterMetrics(reg)

	syncCtx, syncCancel := context.WithCancel(context.Background())

	s := &Service{
		cfg:          cfg,
		domainSuffix: suffix,
		routerID:     routerID,
		hostName:     hostName,
		podIP:        podIP,
		startedAt:    time.Now(),
		nowFn:        time.Now,
		discovery:    discovery,
		quarantine:   quarantine,
		transport:    transport,
		metrics:      m,
		syncCtx:      syncCtx,
		syncCancel:   syncCancel,
	}
	s.proxy = s.newReverseProxy()

	// Сначала загружаем локальный fallback-снапшот с диска (холодный старт без spine-core)
	cachedSnap, err := loadSnapshotFromDisk(cfg.SnapshotCachePath)
	if err != nil {
		slog.Warn("failed to load snapshot cache from disk, starting with empty snapshot", "path", cfg.SnapshotCachePath, "error", err)
	}
	if cachedSnap != nil {
		s.hasInitialConfig.Store(true)
		_ = s.ApplySnapshot(cachedSnap, false)
		slog.Info("loaded fallback snapshot from local cache", "version", cachedSnap.Version, "services", len(cachedSnap.Services))
	} else {
		if cfg.CoreGrpcAddress == "" {
			s.hasInitialConfig.Store(true)
		}
		_ = s.ApplySnapshot(&snapshotModel.Snapshot{Version: 0}, false)
	}

	if cfg.ProxyAddr != "" {
		s.servers = append(s.servers, newManagedServer(cfg.ProxyAddr, s, cfg.MaxConnectionAge, cfg.ShutdownTimeout))
	}
	if cfg.ExtraProxyAddr != "" && cfg.ExtraProxyAddr != cfg.ProxyAddr {
		s.servers = append(s.servers, newManagedServer(cfg.ExtraProxyAddr, s, cfg.MaxConnectionAge, cfg.ShutdownTimeout))
	}

	return s, nil
}

func (s *Service) Start() error {
	if s.cfg.CoreGrpcAddress != "" {
		conn, err := s.dialCore()
		if err != nil {
			slog.Warn("failed to init core grpc client, continuing in autonomous mode", "error", err)
		} else {
			s.coreConn = conn
			// Быстрая попытка получить свежий снапшот на старте (не блокирует старт дольше 2 секунд, если core лежит)
			initCtx, cancel := context.WithTimeout(s.syncCtx, 2*time.Second)
			if fetchErr := s.fetchAndApplySnapshot(initCtx); fetchErr != nil {
				slog.Warn("core is unreachable on startup, running with fallback snapshot", "error", fetchErr)
			}
			cancel()

			s.syncWg.Go(func() {
				s.subscribeLoop(s.syncCtx)
			})
			s.syncWg.Go(func() {
				s.pollAndHeartbeatLoop(s.syncCtx)
			})
		}
	}

	for _, srv := range s.servers {
		if err := srv.Start(); err != nil {
			return fmt.Errorf("start proxy listener %s: %w", srv.addr, err)
		}
		slog.Info("spine-sync-router proxy listener started", "addr", srv.Addr())
	}

	s.started.Store(true)
	return nil
}

// ProxyAddr возвращает фактический адрес первого прокси-слушателя (полезно в тестах при :0).
func (s *Service) ProxyAddr() string {
	if len(s.servers) == 0 {
		return ""
	}
	return s.servers[0].Addr()
}

func (s *Service) AcceptedConnections() uint64 {
	var total uint64
	for _, srv := range s.servers {
		total += srv.AcceptedConnections()
	}
	return total
}

func (s *Service) IsReady() bool {
	return s.started.Load() && !s.draining.Load() && s.hasInitialConfig.Load()
}

// BeginDrain — Фаза 1 graceful shutdown: мгновенно переводит /healthcheck в 503,
// но оставляет входные сокеты открытыми для трафика на время обновления Endpoints в k8s.
func (s *Service) BeginDrain() {
	s.draining.Store(true)
}

// Stop — Фаза 2 graceful shutdown: рассылает HTTP/2 GOAWAY, перестаёт принимать новые соединения
// и дожидается завершения всех активных in-flight запросов.
func (s *Service) Stop(timeout time.Duration) error {
	s.draining.Store(true)
	s.syncCancel()

	if timeout <= 0 {
		timeout = s.cfg.ShutdownTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	g, _ := errgroup.WithContext(ctx)
	for _, srv := range s.servers {
		g.Go(func() error {
			return srv.Shutdown(ctx)
		})
	}
	err := g.Wait()

	s.syncWg.Wait()
	if s.coreConn != nil {
		_ = s.coreConn.Close()
	}
	s.transport.CloseIdleConnections()

	return err
}

func (s *Service) setLastError(msg string) {
	s.lastErrVal.Store(msg)
}

func (s *Service) getLastError() string {
	v, _ := s.lastErrVal.Load().(string)
	return v
}
