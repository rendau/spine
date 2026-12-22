package monitoring

import (
	"context"

	svcModel "github.com/rendau/spine/internal/domain/svc/model"
	promModel "github.com/rendau/spine/internal/service/prometheus/model"
)

type PrometheusClientI interface {
	GetTopology(ctx context.Context, window, latencyMode string) (*promModel.Topology, error)
	GetSeries(ctx context.Context, filter promModel.SeriesFilter) (*promModel.Series, error)
	GetMethods(ctx context.Context, filter promModel.MethodsFilter) (*promModel.MethodsOverview, error)
}

type SvcServiceI interface {
	List(ctx context.Context, pars *svcModel.ListReq) ([]*svcModel.Main, int64, error)
}

type SessionServiceI interface {
	CtxIsAuthed(ctx context.Context) bool
}
