package dto

import (
	"github.com/samber/lo"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainModel "github.com/rendau/spine/internal/domain/svc/model"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

func EncodeSvcMain(v *domainModel.Main, _ int) *proto.SvcMain {
	if v == nil {
		return nil
	}
	return &proto.SvcMain{
		Id:           v.Id,
		CreatedAt:    timestamppb.New(v.CreatedAt),
		ModifiedAt:   timestamppb.New(v.ModifiedAt),
		Alias:        v.Alias,
		Title:        v.Title,
		Description:  v.Description,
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

func DecodeSvcListReq(v *proto.SvcListReq) *domainModel.ListReq {
	return &domainModel.ListReq{
		ListParams: DecodeListParams(v.GetListParams()),
		Enabled:    v.Enabled,
		Kind:       v.Kind,
		Search:     v.Search,
		IDs:        lo.EmptyableToPtr(v.GetIds()),
	}
}

func DecodeSvcCreateReq(v *proto.SvcCreateReq) *domainModel.Edit {
	return &domainModel.Edit{
		Alias:        v.Alias,
		Title:        v.Title,
		Description:  v.Description,
		Kind:         v.Kind,
		K8sNamespace: v.K8SNamespace,
		K8sService:   v.K8SService,
		UpstreamHost: v.UpstreamHost,
		HttpPort:     v.HttpPort,
		GrpcPort:     v.GrpcPort,
		TlsEnabled:   v.TlsEnabled,
		Enabled:      v.Enabled,
	}
}

func DecodeSvcUpdateReq(v *proto.SvcUpdateReq) *domainModel.Edit {
	return &domainModel.Edit{
		Alias:        v.Alias,
		Title:        v.Title,
		Description:  v.Description,
		Kind:         v.Kind,
		K8sNamespace: v.K8SNamespace,
		K8sService:   v.K8SService,
		UpstreamHost: v.UpstreamHost,
		HttpPort:     v.HttpPort,
		GrpcPort:     v.GrpcPort,
		TlsEnabled:   v.TlsEnabled,
		Enabled:      v.Enabled,
	}
}
