package prometheus

import (
	"context"

	promModel "github.com/rendau/spine/internal/service/prometheus/model"
)

type Client interface {
	IsConfigured() bool
	GetTopology(ctx context.Context, window, latencyMode string) (*promModel.Topology, error)
	GetSeries(ctx context.Context, filter promModel.SeriesFilter) (*promModel.Series, error)
	GetMethods(ctx context.Context, filter promModel.MethodsFilter) (*promModel.MethodsOverview, error)
}
