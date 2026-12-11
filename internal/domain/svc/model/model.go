package model

import (
	"time"

	commonModel "github.com/rendau/spine/internal/domain/common/model"
)

type Main struct {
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

type Edit struct {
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

type ListReq struct {
	commonModel.ListParams

	Enabled *bool
	Kind    *string
	Search  *string
	IDs     *[]int64
}
