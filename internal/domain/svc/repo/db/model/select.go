package model

import (
	"time"

	domainModel "github.com/rendau/spine/internal/domain/svc/model"
)

type Select struct {
	Id           int64
	CreatedAt    time.Time
	ModifiedAt   time.Time
	Alias        string
	Title        string
	Description  string
	Kind         string
	K8sNamespace string
	K8sService   string
	UpstreamHost string
	HttpPort     int32
	GrpcPort     int32
	TlsEnabled   bool
	Enabled      bool
}

func (m *Select) ListColumnMap() map[string]any {
	return map[string]any{
		"id":            &m.Id,
		"created_at":    &m.CreatedAt,
		"modified_at":   &m.ModifiedAt,
		"alias":         &m.Alias,
		"title":         &m.Title,
		"description":   &m.Description,
		"kind":          &m.Kind,
		"k8s_namespace": &m.K8sNamespace,
		"k8s_service":   &m.K8sService,
		"upstream_host": &m.UpstreamHost,
		"http_port":     &m.HttpPort,
		"grpc_port":     &m.GrpcPort,
		"tls_enabled":   &m.TlsEnabled,
		"enabled":       &m.Enabled,
	}
}

func (m *Select) PKColumnMap() map[string]any {
	return map[string]any{"id": m.Id}
}

func (m *Select) DefaultSortColumns() []string {
	return []string{"alias ASC"}
}

func EncodeSelect(v *Select, _ int) *domainModel.Main {
	return &domainModel.Main{
		Id:           v.Id,
		CreatedAt:    v.CreatedAt,
		ModifiedAt:   v.ModifiedAt,
		Alias:        v.Alias,
		Title:        v.Title,
		Description:  v.Description,
		Kind:         v.Kind,
		K8sNamespace: v.K8sNamespace,
		K8sService:   v.K8sService,
		UpstreamHost: v.UpstreamHost,
		HttpPort:     v.HttpPort,
		GrpcPort:     v.GrpcPort,
		TlsEnabled:   v.TlsEnabled,
		Enabled:      v.Enabled,
	}
}
