package service

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"runtime"
	"time"

	"github.com/samber/lo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/rendau/spine/internal/constant"
	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	localConstant "github.com/rendau/spine/internal/service/router/service/constant"
	"github.com/rendau/spine/pkg/proto/spine_v1"
)

func (s *Service) attachToken(ctx context.Context) context.Context {
	if s.cfg.RouterToken == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, constant.RouterTokenMetadataKey, s.cfg.RouterToken)
}

func (s *Service) dialCore() (*grpc.ClientConn, error) {
	if s.cfg.CoreGrpcAddress == "" {
		return nil, nil
	}
	conn, err := grpc.NewClient(
		s.cfg.CoreGrpcAddress,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(math.MaxInt32),
			grpc.MaxCallSendMsgSize(math.MaxInt32),
		),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:                15 * time.Second,
			Timeout:             3 * time.Second,
			PermitWithoutStream: true,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("grpc.NewClient(%s): %w", s.cfg.CoreGrpcAddress, err)
	}
	return conn, nil
}

func (s *Service) fetchAndApplySnapshot(ctx context.Context) error {
	if s.coreConn == nil {
		return nil
	}
	callCtx, cancel := context.WithTimeout(s.attachToken(ctx), 5*time.Second)
	defer cancel()

	client := spine_v1.NewSnapshotServiceClient(s.coreConn)
	rep, err := client.Get(callCtx, &emptypb.Empty{})
	if err != nil {
		s.setLastError(err.Error())
		return fmt.Errorf("SnapshotService.Get: %w", err)
	}

	var genAt time.Time
	if rep.GetGeneratedAt() != nil {
		genAt = rep.GetGeneratedAt().AsTime()
	}

	snap := &snapshotModel.Snapshot{
		Version:     rep.GetVersion(),
		Hash:        rep.GetHash(),
		GeneratedAt: genAt,
		Services: lo.Map(rep.GetServices(), func(v *spine_v1.SnapshotSvcItem, _ int) snapshotModel.ServiceRoute {
			return snapshotModel.ServiceRoute{
				Id:           v.GetId(),
				Alias:        v.GetAlias(),
				Kind:         v.GetKind(),
				K8sNamespace: v.GetK8SNamespace(),
				K8sService:   v.GetK8SService(),
				UpstreamHost: v.GetUpstreamHost(),
				HttpPort:     v.GetHttpPort(),
				GrpcPort:     v.GetGrpcPort(),
				TlsEnabled:   v.GetTlsEnabled(),
				Enabled:      v.GetEnabled(),
			}
		}),
	}

	if err = s.ApplySnapshot(snap, true); err != nil {
		s.setLastError(err.Error())
		return err
	}
	s.setLastError("")
	slog.Info("snapshot applied from spine-core", "version", snap.Version, "hash", snap.Hash, "services", len(snap.Services))
	return nil
}

func (s *Service) checkAndSyncVersion(ctx context.Context) {
	if s.coreConn == nil {
		return
	}
	callCtx, cancel := context.WithTimeout(s.attachToken(ctx), 3*time.Second)
	defer cancel()

	client := spine_v1.NewSnapshotServiceClient(s.coreConn)
	verRep, err := client.GetVersion(callCtx, &emptypb.Empty{})
	if err != nil {
		s.setLastError(err.Error())
		return
	}

	cur := s.CurrentSnapshot()
	if cur == nil || cur.Version != verRep.GetVersion() || cur.Hash != verRep.GetHash() {
		if err = s.fetchAndApplySnapshot(ctx); err != nil {
			slog.Warn("failed to fetch snapshot on version change", "error", err)
		}
	} else {
		s.setLastError("")
	}
}

func (s *Service) subscribeLoop(ctx context.Context) {
	backoff := time.Second
	client := spine_v1.NewRouterServiceClient(s.coreConn)

	for {
		if ctx.Err() != nil {
			return
		}

		streamCtx := s.attachToken(ctx)
		stream, err := client.Subscribe(streamCtx, &spine_v1.RouterSubscribeReq{
			RouterId: s.routerID,
		})
		if err != nil {
			s.setLastError(err.Error())
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 10*time.Second)
			continue
		}

		backoff = time.Second
		// Сразу после подключения сверяем актуальную версию
		s.checkAndSyncVersion(ctx)

		for {
			notif, recvErr := stream.Recv()
			if recvErr != nil {
				if ctx.Err() != nil {
					return
				}
				s.setLastError(recvErr.Error())
				break
			}
			cur := s.CurrentSnapshot()
			if cur == nil || cur.Version != notif.GetSnapshotVersion() || (notif.GetSnapshotHash() != "" && cur.Hash != notif.GetSnapshotHash()) {
				if fetchErr := s.fetchAndApplySnapshot(ctx); fetchErr != nil {
					slog.Warn("failed to apply pushed snapshot", "error", fetchErr)
				}
			}
		}

		if !sleepCtx(ctx, backoff) {
			return
		}
	}
}

func (s *Service) pollAndHeartbeatLoop(ctx context.Context) {
	hbTicker := time.NewTicker(localConstant.HeartbeatInterval * time.Second)
	defer hbTicker.Stop()

	pollTicker := time.NewTicker(localConstant.FallbackPollInterval * time.Second)
	defer pollTicker.Stop()

	// Отправляем первый heartbeat сразу при старте
	s.sendHeartbeat(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-hbTicker.C:
			s.sendHeartbeat(ctx)
		case <-pollTicker.C:
			s.checkAndSyncVersion(ctx)
		}
	}
}

func (s *Service) sendHeartbeat(ctx context.Context) {
	if s.coreConn == nil {
		return
	}
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)

	cur := s.CurrentSnapshot()
	var snapVer int64
	var snapHash string
	if cur != nil {
		snapVer = cur.Version
		snapHash = cur.Hash
	}

	var lastApplyTs *timestamppb.Timestamp
	if ns := s.lastApplyUnix.Load(); ns > 0 {
		lastApplyTs = timestamppb.New(time.Unix(0, ns))
	}

	k8sConnected := s.discovery != nil && s.discovery.IsConnected()

	req := &spine_v1.RouterHeartbeatReq{
		RouterId:         s.routerID,
		HostName:         s.hostName,
		PodIp:            s.podIP,
		SnapshotVersion:  snapVer,
		SnapshotHash:     snapHash,
		LastApplyAt:      lastApplyTs,
		StartedAt:        timestamppb.New(s.startedAt),
		LastError:        s.getLastError(),
		MemoryAllocBytes: memStats.Alloc,
		GoroutinesCount:  uint32(runtime.NumGoroutine()),
		K8SConnected:     k8sConnected,
		Version:          constant.Version,
	}

	callCtx, cancel := context.WithTimeout(s.attachToken(ctx), 3*time.Second)
	defer cancel()

	client := spine_v1.NewRouterServiceClient(s.coreConn)
	_, err := client.Heartbeat(callCtx, req)
	if err != nil && ctx.Err() == nil {
		slog.Debug("heartbeat failed", "error", err)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func detectHostnameAndIP(configuredID, configuredIP string) (routerID, hostName, podIP string) {
	hostName, _ = os.Hostname()
	if hostName == "" {
		hostName = "spine-router"
	}
	routerID = configuredID
	if routerID == "" {
		routerID = hostName
	}
	podIP = configuredIP
	if podIP == "" {
		podIP = detectLocalIPv4()
	}
	return routerID, hostName, podIP
}

func detectLocalIPv4() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP.IsLoopback() {
			continue
		}
		if v4 := ipNet.IP.To4(); v4 != nil {
			return v4.String()
		}
	}
	return ""
}
