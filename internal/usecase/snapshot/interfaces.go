package snapshot

import (
	"context"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
)

type PublisherI interface {
	Current(ctx context.Context) (*snapshotModel.Snapshot, error)
}
