package dto

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	routerModel "github.com/rendau/spine/internal/domain/routerstate/model"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

func DecodeRouterHeartbeatReq(v *proto.RouterHeartbeatReq) routerModel.Heartbeat {
	var lastApply, startedAt time.Time
	if v.GetLastApplyAt() != nil {
		lastApply = v.GetLastApplyAt().AsTime()
	}
	if v.GetStartedAt() != nil {
		startedAt = v.GetStartedAt().AsTime()
	}
	return routerModel.Heartbeat{
		RouterId:         v.GetRouterId(),
		HostName:         v.GetHostName(),
		PodIp:            v.GetPodIp(),
		SnapshotVersion:  v.GetSnapshotVersion(),
		SnapshotHash:     v.GetSnapshotHash(),
		LastApplyAt:      lastApply,
		StartedAt:        startedAt,
		LastError:        v.GetLastError(),
		MemoryAllocBytes: v.GetMemoryAllocBytes(),
		GoroutinesCount:  v.GetGoroutinesCount(),
		K8sConnected:     v.GetK8SConnected(),
		Version:          v.GetVersion(),
	}
}

func EncodeRouterStateItem(v routerModel.RouterInstance, _ int) *proto.RouterStateItem {
	var lastApply, startedAt *timestamppb.Timestamp
	if !v.LastApplyAt.IsZero() {
		lastApply = timestamppb.New(v.LastApplyAt)
	}
	if !v.StartedAt.IsZero() {
		startedAt = timestamppb.New(v.StartedAt)
	}
	return &proto.RouterStateItem{
		RouterId:         v.RouterId,
		HostName:         v.HostName,
		PodIp:            v.PodIp,
		SnapshotVersion:  v.SnapshotVersion,
		SnapshotHash:     v.SnapshotHash,
		LastApplyAt:      lastApply,
		StartedAt:        startedAt,
		LastSeenAt:       timestamppb.New(v.LastSeenAt),
		LastError:        v.LastError,
		MemoryAllocBytes: v.MemoryAllocBytes,
		GoroutinesCount:  v.GoroutinesCount,
		K8SConnected:     v.K8sConnected,
		Version:          v.Version,
		Status:           v.Status,
		InSync:           v.InSync,
	}
}
