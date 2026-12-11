package grpc

import (
	"context"

	"github.com/rendau/spine/internal/handler/grpc/dto"
	usecase "github.com/rendau/spine/internal/usecase/monitoring"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

type Monitoring struct {
	proto.UnsafeMonitoringServiceServer
	usecase *usecase.Usecase
}

func NewMonitoring(uc *usecase.Usecase) *Monitoring {
	return &Monitoring{usecase: uc}
}

func (h *Monitoring) GetTopology(ctx context.Context, req *proto.MonitoringTopologyReq) (*proto.MonitoringTopologyRep, error) {
	res, err := h.usecase.GetTopology(ctx, req.GetWindow())
	if err != nil {
		return nil, err
	}
	return dto.EncodeMonitoringTopologyRep(res), nil
}

func (h *Monitoring) GetSeries(ctx context.Context, req *proto.MonitoringSeriesReq) (*proto.MonitoringSeriesRep, error) {
	res, err := h.usecase.GetSeries(ctx, req.GetWindow(), req.GetCaller(), req.GetTarget())
	if err != nil {
		return nil, err
	}
	return dto.EncodeMonitoringSeriesRep(res), nil
}
