package model

import "time"

type Heartbeat struct {
	RouterId         string
	HostName         string
	PodIp            string
	SnapshotVersion  int64
	SnapshotHash     string
	LastApplyAt      time.Time
	StartedAt        time.Time
	LastError        string
	MemoryAllocBytes uint64
	GoroutinesCount  uint32
	K8sConnected     bool
	Version          string
}

type RouterInstance struct {
	Heartbeat
	LastSeenAt time.Time
	Status     string
	InSync     bool
}
