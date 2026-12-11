package model

import (
	"time"

	domainModel "github.com/rendau/spine/internal/domain/svc/model"
)

type Upsert struct {
	PKId  int64
	NewId int64

	CreatedAt    *time.Time
	ModifiedAt   *time.Time
	Alias        *string
	Title        *string
	Description  *string
	Kind         *string
	K8sNamespace *string
	K8sService   *string
	UpstreamHost *string
	HttpPort     *int32
	GrpcPort     *int32
	TlsEnabled   *bool
	Enabled      *bool
}

func (m *Upsert) CreateColumnMap() map[string]any {
	result := make(map[string]any, 13)
	if m.CreatedAt != nil {
		result["created_at"] = *m.CreatedAt
	}
	if m.ModifiedAt != nil {
		result["modified_at"] = *m.ModifiedAt
	}
	if m.Alias != nil {
		result["alias"] = *m.Alias
	}
	if m.Title != nil {
		result["title"] = *m.Title
	}
	if m.Description != nil {
		result["description"] = *m.Description
	}
	if m.Kind != nil {
		result["kind"] = *m.Kind
	}
	if m.K8sNamespace != nil {
		result["k8s_namespace"] = *m.K8sNamespace
	}
	if m.K8sService != nil {
		result["k8s_service"] = *m.K8sService
	}
	if m.UpstreamHost != nil {
		result["upstream_host"] = *m.UpstreamHost
	}
	if m.HttpPort != nil {
		result["http_port"] = *m.HttpPort
	}
	if m.GrpcPort != nil {
		result["grpc_port"] = *m.GrpcPort
	}
	if m.TlsEnabled != nil {
		result["tls_enabled"] = *m.TlsEnabled
	}
	if m.Enabled != nil {
		result["enabled"] = *m.Enabled
	}
	return result
}

func (m *Upsert) UpdateColumnMap() map[string]any {
	return m.CreateColumnMap()
}

func (m *Upsert) PKColumnMap() map[string]any {
	return map[string]any{"id": m.PKId}
}

func (m *Upsert) ReturningColumnMap() map[string]any {
	return map[string]any{"id": &m.NewId}
}

func DecodeUpsert(v *domainModel.Edit) *Upsert {
	return &Upsert{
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
