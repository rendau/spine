package model

import (
	"encoding/json"
	"math"
	"strconv"
)

type QueryRep struct {
	Status string       `json:"status"`
	Data   QueryDataRep `json:"data"`
	Error  string       `json:"error"`
}

type QueryDataRep struct {
	ResultType string           `json:"resultType"`
	Result     []QuerySampleRep `json:"result"`
}

type QuerySampleRep struct {
	Metric map[string]string    `json:"metric"`
	Value  [2]json.RawMessage   `json:"value"`
	Values [][2]json.RawMessage `json:"values"`
}

func ParsePromSamplePair(pair [2]json.RawMessage) (ts int64, val float64, ok bool) {
	var tsFloat float64
	if err := json.Unmarshal(pair[0], &tsFloat); err != nil {
		return 0, 0, false
	}
	var valStr string
	if err := json.Unmarshal(pair[1], &valStr); err != nil {
		return 0, 0, false
	}
	f, err := strconv.ParseFloat(valStr, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return int64(tsFloat), 0, true
	}
	return int64(tsFloat), f, true
}
