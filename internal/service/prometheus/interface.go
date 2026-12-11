package prometheus

import (
	"context"

	promModel "github.com/rendau/spine/internal/service/prometheus/model"
)

type Client interface {
	IsConfigured() bool
	GetTopology(ctx context.Context, window string) (*promModel.Topology, error)
	GetSeries(ctx context.Context, window, caller, target string) (*promModel.Series, error)
}
