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

func EncodeMonitoringNode(v promModel.Node, _ int) *proto.MonitoringNode {
	return &proto.MonitoringNode{
		Name:       v.Name,
		Title:      v.Title,
		Kind:       v.Kind,
		Registered: v.Registered,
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
		LatencyMode:          v.LatencyMode,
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
		Nodes: lo.Map(v.Nodes, EncodeMonitoringNode),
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
		P99UpstreamMs: v.P99UpstreamMs,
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

func EncodeMonitoringCodeStat(v promModel.CodeStat, _ int) *proto.MonitoringCodeStat {
	return &proto.MonitoringCodeStat{
		Code:   v.Code,
		Status: v.Status,
		Rps:    v.RPS,
		Share:  v.Share,
	}
}

func EncodeMonitoringMethodStat(v promModel.MethodStat, _ int) *proto.MonitoringMethodStat {
	return &proto.MonitoringMethodStat{
		Caller:        v.Caller,
		Target:        v.Target,
		Protocol:      v.Protocol,
		Method:        v.Method,
		Rps:           v.RPS,
		ErrorRps:      v.ErrorRPS,
		ErrorRate:     v.ErrorRate,
		P50UpstreamMs: v.P50UpstreamMs,
		P95UpstreamMs: v.P95UpstreamMs,
		P99UpstreamMs: v.P99UpstreamMs,
		Codes:         lo.Map(v.Codes, EncodeMonitoringCodeStat),
	}
}

func EncodeMonitoringMethodsRep(v *promModel.MethodsOverview) *proto.MonitoringMethodsRep {
	if v == nil {
		return &proto.MonitoringMethodsRep{}
	}
	return &proto.MonitoringMethodsRep{
		PrometheusConfigured: v.Configured,
		PrometheusAvailable:  v.Available,
		ErrorMessage:         v.ErrorMessage,
		Window:               v.Window,
		LatencyMode:          v.LatencyMode,
		Methods:              lo.Map(v.Methods, EncodeMonitoringMethodStat),
		TopRps:               lo.Map(v.TopRPS, EncodeMonitoringMethodStat),
		TopSlow:              lo.Map(v.TopSlow, EncodeMonitoringMethodStat),
		TopErrors:            lo.Map(v.TopErrors, EncodeMonitoringMethodStat),
	}
}
