package routerhub

import (
	routerModel "github.com/rendau/spine/internal/domain/routerstate/model"
)

type Hub interface {
	RecordHeartbeat(hb routerModel.Heartbeat)
	List(currentSnapshotVer int64, currentSnapshotHash string) []routerModel.RouterInstance
}
