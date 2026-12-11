package model

// Чистые контрактные модели модуля prometheus (без тегов сериализации)

type Topology struct {
	Configured   bool
	Available    bool
	ErrorMessage string
	Window       string
	Summary      Summary
	Edges        []Edge
}

type Summary struct {
	TotalRPS       float64
	ErrorRPS       float64
	ErrorRate      float64
	P50UpstreamMs  float64
	P95UpstreamMs  float64
	P99UpstreamMs  float64
	P50OverheadMs  float64
	P95OverheadMs  float64
	P99OverheadMs  float64
	ActiveRequests float64
}

type Edge struct {
	Caller        string
	Target        string
	Protocol      string
	RPS           float64
	ErrorRPS      float64
	ErrorRate     float64
	P50UpstreamMs float64
	P95UpstreamMs float64
	P99UpstreamMs float64
}

type Series struct {
	Available     bool
	RPSPoints     []RPSPoint
	LatencyPoints []LatencyPoint
}

type RPSPoint struct {
	TsUnix int64
	OkRPS  float64
	ErrRPS float64
}

type LatencyPoint struct {
	TsUnix        int64
	P50UpstreamMs float64
	P95UpstreamMs float64
	P95OverheadMs float64
}
