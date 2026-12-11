package service

import (
	"context"

	"github.com/rendau/spine/internal/domain/svc/model"
)

type RepoDbI interface {
	List(ctx context.Context, pars *model.ListReq) ([]*model.Main, int64, error)
	Get(ctx context.Context, id int64) (*model.Main, bool, error)
	Create(ctx context.Context, obj *model.Edit) (int64, error)
	Update(ctx context.Context, id int64, obj *model.Edit) error
	Delete(ctx context.Context, id int64) error
	BumpSnapshotVersion(ctx context.Context) (int64, error)
	GetSnapshotVersion(ctx context.Context) (int64, error)
}
