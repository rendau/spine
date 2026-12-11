package svc

import (
	"context"

	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	"github.com/rendau/spine/internal/domain/svc/model"
)

type ServiceI interface {
	List(ctx context.Context, pars *model.ListReq) ([]*model.Main, int64, error)
	Get(ctx context.Context, id int64, errNE bool) (*model.Main, bool, error)
	Create(ctx context.Context, obj *model.Edit) (int64, error)
	Update(ctx context.Context, id int64, obj *model.Edit) error
	Delete(ctx context.Context, id int64) error
}

type SessionServiceI interface {
	CtxIsAuthed(ctx context.Context) bool
	CtxIsAdmin(ctx context.Context) bool
}

type SnapshotPublisherI interface {
	Rebuild(ctx context.Context) (*snapshotModel.Snapshot, error)
}
