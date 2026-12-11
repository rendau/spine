package dto

import (
	"github.com/samber/lo"

	promModel "github.com/rendau/spine/internal/service/prometheus/model"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

func EncodeMonitoringEdge(v promModel.Edge, _ int) *proto.MonitoringEdge {
	return &proto.MonitoringEdge{
		Caller:        v.Caller,
		Target:        v.Target,
		Protocol:      v.Protocol,
		Rps:           v.RPS,
		ErrorRps:      v.ErrorRPS,
		ErrorRate:     v.ErrorRate,
		P50UpstreamMs: v.P50UpstreamMs,
		P95UpstreamMs: v.P95UpstreamMs,
		P99UpstreamMs: v.P99UpstreamMs,
	}
}

func EncodeMonitoringTopologyRep(v *promModel.Topology) *proto.MonitoringTopologyRep {
	if v == nil {
		return &proto.MonitoringTopologyRep{}
	}
	return &proto.MonitoringTopologyRep{
		PrometheusConfigured: v.Configured,
		PrometheusAvailable:  v.Available,
		ErrorMessage:         v.ErrorMessage,
		Window:               v.Window,
		Summary: &proto.MonitoringSummary{
			TotalRps:       v.Summary.TotalRPS,
			ErrorRps:       v.Summary.ErrorRPS,
			ErrorRate:      v.Summary.ErrorRate,
			P50UpstreamMs:  v.Summary.P50UpstreamMs,
			P95UpstreamMs:  v.Summary.P95UpstreamMs,
			P99UpstreamMs:  v.Summary.P99UpstreamMs,
			P50OverheadMs:  v.Summary.P50OverheadMs,
			P95OverheadMs:  v.Summary.P95OverheadMs,
			P99OverheadMs:  v.Summary.P99OverheadMs,
			ActiveRequests: v.Summary.ActiveRequests,
		},
		Edges: lo.Map(v.Edges, EncodeMonitoringEdge),
	}
}

func EncodeMonitoringRpsPoint(v promModel.RPSPoint, _ int) *proto.MonitoringRpsPoint {
	return &proto.MonitoringRpsPoint{
		TsUnix: v.TsUnix,
		OkRps:  v.OkRPS,
		ErrRps: v.ErrRPS,
	}
}

func EncodeMonitoringLatencyPoint(v promModel.LatencyPoint, _ int) *proto.MonitoringLatencyPoint {
	return &proto.MonitoringLatencyPoint{
		TsUnix:        v.TsUnix,
		P50UpstreamMs: v.P50UpstreamMs,
		P95UpstreamMs: v.P95UpstreamMs,
		P95OverheadMs: v.P95OverheadMs,
	}
}

func EncodeMonitoringSeriesRep(v *promModel.Series) *proto.MonitoringSeriesRep {
	if v == nil {
		return &proto.MonitoringSeriesRep{}
	}
	return &proto.MonitoringSeriesRep{
		PrometheusAvailable: v.Available,
		RpsPoints:           lo.Map(v.RPSPoints, EncodeMonitoringRpsPoint),
		LatencyPoints:       lo.Map(v.LatencyPoints, EncodeMonitoringLatencyPoint),
	}
}
