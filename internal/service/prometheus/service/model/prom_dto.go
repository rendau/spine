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
	Metric     map[string]string    `json:"metric"`
	Value      [2]json.RawMessage   `json:"value"`
	Values     [][2]json.RawMessage `json:"values"`
	Histogram  [2]json.RawMessage   `json:"histogram"`
	Histograms [][2]json.RawMessage `json:"histograms"`
}

type NativeHistogramRep struct {
	Count   string               `json:"count"`
	Sum     string               `json:"sum"`
	Buckets [][4]json.RawMessage `json:"buckets"`
}

type NativeBucket struct {
	Rule  int
	Lower float64
	Upper float64
	Count float64
}

type NativeHistogramSample struct {
	TsUnix  int64
	Count   float64
	Sum     float64
	Buckets []NativeBucket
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

func ParsePromHistogramPair(pair [2]json.RawMessage) (NativeHistogramSample, bool) {
	if len(pair[0]) == 0 || len(pair[1]) == 0 {
		return NativeHistogramSample{}, false
	}
	var tsFloat float64
	if err := json.Unmarshal(pair[0], &tsFloat); err != nil {
		return NativeHistogramSample{}, false
	}
	var raw NativeHistogramRep
	if err := json.Unmarshal(pair[1], &raw); err != nil {
		return NativeHistogramSample{}, false
	}

	sample := NativeHistogramSample{
		TsUnix: int64(tsFloat),
		Count:  parseFiniteFloat(raw.Count),
		Sum:    parseFiniteFloat(raw.Sum),
	}
	if len(raw.Buckets) > 0 {
		sample.Buckets = make([]NativeBucket, 0, len(raw.Buckets))
		for _, b := range raw.Buckets {
			nb, ok := parseNativeBucket(b)
			if ok {
				sample.Buckets = append(sample.Buckets, nb)
			}
		}
	}
	return sample, true
}

func parseNativeBucket(raw [4]json.RawMessage) (NativeBucket, bool) {
	var rule int
	if err := json.Unmarshal(raw[0], &rule); err != nil {
		return NativeBucket{}, false
	}
	var lowerStr, upperStr, countStr string
	if err := json.Unmarshal(raw[1], &lowerStr); err != nil {
		return NativeBucket{}, false
	}
	if err := json.Unmarshal(raw[2], &upperStr); err != nil {
		return NativeBucket{}, false
	}
	if err := json.Unmarshal(raw[3], &countStr); err != nil {
		return NativeBucket{}, false
	}
	lower, err := strconv.ParseFloat(lowerStr, 64)
	if err != nil || math.IsNaN(lower) {
		return NativeBucket{}, false
	}
	upper, err := strconv.ParseFloat(upperStr, 64)
	if err != nil || math.IsNaN(upper) {
		return NativeBucket{}, false
	}
	count, err := strconv.ParseFloat(countStr, 64)
	if err != nil || math.IsNaN(count) || math.IsInf(count, 0) || count <= 0 {
		return NativeBucket{}, false
	}
	return NativeBucket{
		Rule:  rule,
		Lower: lower,
		Upper: upper,
		Count: count,
	}, true
}

func parseFiniteFloat(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}
