package monitoring

import (
	"context"

	promModel "github.com/rendau/spine/internal/service/prometheus/model"
)

type PrometheusClientI interface {
	GetTopology(ctx context.Context, window string) (*promModel.Topology, error)
	GetSeries(ctx context.Context, window, caller, target string) (*promModel.Series, error)
}

type SessionServiceI interface {
	CtxIsAuthed(ctx context.Context) bool
}
