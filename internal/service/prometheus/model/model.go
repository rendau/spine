package model

// Чистые контрактные модели модуля prometheus (без тегов сериализации)

type Topology struct {
	Configured   bool
	Available    bool
	ErrorMessage string
	Window       string
	LatencyMode  string
	Summary      Summary
	Edges        []Edge
	Nodes        []Node
}

type Node struct {
	Name       string
	Title      string
	Kind       string
	Registered bool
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

type SeriesFilter struct {
	Window      string
	LatencyMode string
	Caller      string
	Target      string
	Protocol    string
	Method      string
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
	P99UpstreamMs float64
	P95OverheadMs float64
}

type MethodsFilter struct {
	Window      string
	LatencyMode string
	Caller      string
	Target      string
	Protocol    string
}

type MethodsOverview struct {
	Configured   bool
	Available    bool
	ErrorMessage string
	Window       string
	LatencyMode  string
	Methods      []MethodStat
	TopRPS       []MethodStat
	TopSlow      []MethodStat
	TopErrors    []MethodStat
}

type MethodStat struct {
	Caller        string
	Target        string
	Protocol      string
	Method        string
	RPS           float64
	ErrorRPS      float64
	ErrorRate     float64
	P50UpstreamMs float64
	P95UpstreamMs float64
	P99UpstreamMs float64
	Codes         []CodeStat
}

type CodeStat struct {
	Code   string
	Status string
	RPS    float64
	Share  float64
}
