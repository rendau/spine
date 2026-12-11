package service

import (
	"context"

	svcModel "github.com/rendau/spine/internal/domain/svc/model"
)

type svcDomainI interface {
	List(ctx context.Context, pars *svcModel.ListReq) ([]*svcModel.Main, int64, error)
	GetSnapshotVersion(ctx context.Context) (int64, error)
}
