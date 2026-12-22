package service

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
)

type bucketPoint struct {
	upperBound float64
	count      float64
}

type bucketAcc map[float64]float64

func (a *bucketAcc) add(le, val float64) {
	if val < 0 || math.IsNaN(val) || math.IsInf(val, 0) {
		return
	}
	if *a == nil {
		*a = make(bucketAcc, 16)
	}
	(*a)[le] += val
}

func parseBucketLE(raw string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, -1) {
		return 0, false
	}
	return v, true
}

func prepareBuckets(acc bucketAcc, buf []bucketPoint) []bucketPoint {
	if len(acc) < 2 {
		return nil
	}
	pts := buf[:0]
	for le, c := range acc {
		pts = append(pts, bucketPoint{upperBound: le, count: c})
	}
	slices.SortFunc(pts, func(a, b bucketPoint) int {
		return cmp.Compare(a.upperBound, b.upperBound)
	})
	if !math.IsInf(pts[len(pts)-1].upperBound, 1) {
		return nil
	}

	// Гарантируем монотонность кумулятивных бакетов (аналогично promql.BucketQuantile),
	// компенсируя микроскопический сдвиг экстраполяции rate() между соседними сериями.
	maxCount := 0.0
	for i := range pts {
		if pts[i].count < maxCount {
			pts[i].count = maxCount
		} else {
			maxCount = pts[i].count
		}
	}
	if pts[len(pts)-1].count <= 0 {
		return nil
	}
	return pts
}

func evalPreparedQuantileSec(pts []bucketPoint, q float64) float64 {
	if len(pts) < 2 || q < 0 || q > 1 || math.IsNaN(q) {
		return 0
	}
	rank := q * pts[len(pts)-1].count
	b := len(pts) - 1
	for i := 0; i < len(pts)-1; i++ {
		if pts[i].count >= rank {
			b = i
			break
		}
	}
	if b == len(pts)-1 {
		return pts[len(pts)-2].upperBound
	}
	if b == 0 && pts[0].upperBound <= 0 {
		return pts[0].upperBound
	}

	var bucketStart, prevCount float64
	bucketEnd := pts[b].upperBound
	if b > 0 {
		bucketStart = pts[b-1].upperBound
		prevCount = pts[b-1].count
	}
	count := pts[b].count - prevCount
	if count <= 0 {
		return bucketStart
	}
	return bucketStart + (bucketEnd-bucketStart)*((rank-prevCount)/count)
}

func quantilesMs(acc bucketAcc) (p50, p95, p99 float64) {
	var buf [16]bucketPoint
	pts := prepareBuckets(acc, buf[:])
	if len(pts) == 0 {
		return 0, 0, 0
	}
	return round3(evalPreparedQuantileSec(pts, 0.50) * 1000),
		round3(evalPreparedQuantileSec(pts, 0.95) * 1000),
		round3(evalPreparedQuantileSec(pts, 0.99) * 1000)
}

func quantileMs(acc bucketAcc, q float64) float64 {
	var buf [16]bucketPoint
	pts := prepareBuckets(acc, buf[:])
	if len(pts) == 0 {
		return 0
	}
	return round3(evalPreparedQuantileSec(pts, q) * 1000)
}
