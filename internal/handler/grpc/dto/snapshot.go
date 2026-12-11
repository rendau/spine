package dto

import (
	"github.com/samber/lo"
	"google.golang.org/protobuf/types/known/timestamppb"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

func EncodeSnapshotSvcItem(v snapshotModel.ServiceRoute, _ int) *proto.SnapshotSvcItem {
	return &proto.SnapshotSvcItem{
		Id:           v.Id,
		Alias:        v.Alias,
		Kind:         v.Kind,
		K8SNamespace: v.K8sNamespace,
		K8SService:   v.K8sService,
		UpstreamHost: v.UpstreamHost,
		HttpPort:     v.HttpPort,
		GrpcPort:     v.GrpcPort,
		TlsEnabled:   v.TlsEnabled,
		Enabled:      v.Enabled,
	}
}

func EncodeSnapshotGetRep(v *snapshotModel.Snapshot) *proto.SnapshotGetRep {
	if v == nil {
		return &proto.SnapshotGetRep{}
	}
	return &proto.SnapshotGetRep{
		Version:     v.Version,
		Hash:        v.Hash,
		GeneratedAt: timestamppb.New(v.GeneratedAt),
		Services:    lo.Map(v.Services, EncodeSnapshotSvcItem),
	}
}
