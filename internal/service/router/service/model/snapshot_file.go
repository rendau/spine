package model

import (
	"time"

	"github.com/samber/lo"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
)

type SnapshotFile struct {
	Version     int64              `json:"version"`
	Hash        string             `json:"hash"`
	GeneratedAt time.Time          `json:"generated_at"`
	Services    []ServiceRouteFile `json:"services"`
}

type ServiceRouteFile struct {
	Id           int64  `json:"id"`
	Alias        string `json:"alias"`
	Kind         string `json:"kind"`
	K8sNamespace string `json:"k8s_namespace,omitempty"`
	K8sService   string `json:"k8s_service,omitempty"`
	UpstreamHost string `json:"upstream_host,omitempty"`
	HttpPort     int32  `json:"http_port,omitempty"`
	GrpcPort     int32  `json:"grpc_port,omitempty"`
	TlsEnabled   bool   `json:"tls_enabled,omitempty"`
	Enabled      bool   `json:"enabled"`
}

func EncodeSnapshotFile(snap *snapshotModel.Snapshot) *SnapshotFile {
	if snap == nil {
		return nil
	}
	return &SnapshotFile{
		Version:     snap.Version,
		Hash:        snap.Hash,
		GeneratedAt: snap.GeneratedAt,
		Services: lo.Map(snap.Services, func(v snapshotModel.ServiceRoute, _ int) ServiceRouteFile {
			return ServiceRouteFile{
				Id:           v.Id,
				Alias:        v.Alias,
				Kind:         v.Kind,
				K8sNamespace: v.K8sNamespace,
				K8sService:   v.K8sService,
				UpstreamHost: v.UpstreamHost,
				HttpPort:     v.HttpPort,
				GrpcPort:     v.GrpcPort,
				TlsEnabled:   v.TlsEnabled,
				Enabled:      v.Enabled,
			}
		}),
	}
}

func DecodeSnapshotFile(f *SnapshotFile) *snapshotModel.Snapshot {
	if f == nil {
		return nil
	}
	return &snapshotModel.Snapshot{
		Version:     f.Version,
		Hash:        f.Hash,
		GeneratedAt: f.GeneratedAt,
		Services: lo.Map(f.Services, func(v ServiceRouteFile, _ int) snapshotModel.ServiceRoute {
			return snapshotModel.ServiceRoute{
				Id:           v.Id,
				Alias:        v.Alias,
				Kind:         v.Kind,
				K8sNamespace: v.K8sNamespace,
				K8sService:   v.K8sService,
				UpstreamHost: v.UpstreamHost,
				HttpPort:     v.HttpPort,
				GrpcPort:     v.GrpcPort,
				TlsEnabled:   v.TlsEnabled,
				Enabled:      v.Enabled,
			}
		}),
	}
}
