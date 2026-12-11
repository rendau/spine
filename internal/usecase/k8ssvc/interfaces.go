package k8ssvc

import (
	"context"

	svcModel "github.com/rendau/spine/internal/domain/svc/model"
	k8sModel "github.com/rendau/spine/internal/service/k8s/model"
)

type K8sDiscoveryI interface {
	IsAvailable() bool
	ListServices(ctx context.Context) ([]k8sModel.ClusterService, error)
}

type SvcDomainI interface {
	List(ctx context.Context, pars *svcModel.ListReq) ([]*svcModel.Main, int64, error)
}

type SessionServiceI interface {
	CtxIsAuthed(ctx context.Context) bool
}
