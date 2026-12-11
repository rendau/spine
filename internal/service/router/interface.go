package router

import (
	"time"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
)

type Router interface {
	Start() error
	BeginDrain()
	Stop(timeout time.Duration) error
	IsReady() bool
	ApplySnapshot(snap *snapshotModel.Snapshot, persist bool) error
	CurrentSnapshot() *snapshotModel.Snapshot
}
