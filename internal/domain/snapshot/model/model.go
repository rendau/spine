package model

import "time"

type Snapshot struct {
	Version     int64
	Hash        string
	GeneratedAt time.Time
	Services    []ServiceRoute
}

type ServiceRoute struct {
	Id           int64
	Alias        string
	Kind         string
	K8sNamespace string
	K8sService   string
	UpstreamHost string
	HttpPort     int32
	GrpcPort     int32
	TlsEnabled   bool
	Enabled      bool
}
