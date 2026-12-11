package router

import (
	"context"

	routerModel "github.com/rendau/spine/internal/domain/routerstate/model"
	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	snapshotFacade "github.com/rendau/spine/internal/service/snapshot"
)

type HubI interface {
	RecordHeartbeat(hb routerModel.Heartbeat)
	List(currentSnapshotVer int64, currentSnapshotHash string) []routerModel.RouterInstance
}

type SnapshotPublisherI interface {
	Current(ctx context.Context) (*snapshotModel.Snapshot, error)
	Subscribe() (<-chan snapshotFacade.Notification, func())
}

type SessionServiceI interface {
	CtxIsAuthed(ctx context.Context) bool
}
