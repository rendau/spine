package snapshot

import (
	"context"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
)

type Notification struct {
	Type    string
	Version int64
	Hash    string
}

type Publisher interface {
	Rebuild(ctx context.Context) (*snapshotModel.Snapshot, error)
	Current(ctx context.Context) (*snapshotModel.Snapshot, error)
	Subscribe() (<-chan Notification, func())
}
