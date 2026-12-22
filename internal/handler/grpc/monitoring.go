package grpc

import (
	"context"

	"github.com/rendau/spine/internal/handler/grpc/dto"
	promModel "github.com/rendau/spine/internal/service/prometheus/model"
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
	res, err := h.usecase.GetTopology(ctx, req.GetWindow(), req.GetLatencyMode())
	if err != nil {
		return nil, err
	}
	return dto.EncodeMonitoringTopologyRep(res), nil
}

func (h *Monitoring) GetSeries(ctx context.Context, req *proto.MonitoringSeriesReq) (*proto.MonitoringSeriesRep, error) {
	res, err := h.usecase.GetSeries(ctx, promModel.SeriesFilter{
		Window:      req.GetWindow(),
		LatencyMode: req.GetLatencyMode(),
		Caller:      req.GetCaller(),
		Target:      req.GetTarget(),
		Protocol:    req.GetProtocol(),
		Method:      req.GetMethod(),
	})
	if err != nil {
		return nil, err
	}
	return dto.EncodeMonitoringSeriesRep(res), nil
}

func (h *Monitoring) GetMethods(ctx context.Context, req *proto.MonitoringMethodsReq) (*proto.MonitoringMethodsRep, error) {
	res, err := h.usecase.GetMethods(ctx, promModel.MethodsFilter{
		Window:      req.GetWindow(),
		LatencyMode: req.GetLatencyMode(),
		Caller:      req.GetCaller(),
		Target:      req.GetTarget(),
		Protocol:    req.GetProtocol(),
	})
	if err != nil {
		return nil, err
	}
	return dto.EncodeMonitoringMethodsRep(res), nil
}
