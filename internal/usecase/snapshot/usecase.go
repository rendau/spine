package snapshot

import (
	"context"
	"fmt"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
)

type Usecase struct {
	pub         PublisherI
	spineDomain string
}

func New(pub PublisherI, spineDomain string) *Usecase {
	return &Usecase{
		pub:         pub,
		spineDomain: spineDomain,
	}
}

func (u *Usecase) SpineDomain() string {
	return u.spineDomain
}

func (u *Usecase) Get(ctx context.Context) (*snapshotModel.Snapshot, error) {
	snap, err := u.pub.Current(ctx)
	if err != nil {
		return nil, fmt.Errorf("pub.Current: %w", err)
	}
	return snap, nil
}
