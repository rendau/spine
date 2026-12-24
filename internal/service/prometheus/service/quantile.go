package service

import (
	"cmp"
	"math"
	"slices"

	localModel "github.com/rendau/spine/internal/service/prometheus/service/model"
)

type nativeBucketKey struct {
	lower float64
	upper float64
}

type nativeBucketPoint struct {
	lower float64
	upper float64
	count float64
}

type nativeHistAcc map[nativeBucketKey]float64

func (a *nativeHistAcc) addBuckets(buckets []localModel.NativeBucket) {
	for _, b := range buckets {
		if b.Count <= 0 || math.IsNaN(b.Count) || math.IsInf(b.Count, 0) {
			continue
		}
		if b.Upper <= 0 {
			continue
		}
		lo := b.Lower
		if lo < 0 {
			lo = 0
		}
		if b.Upper < lo {
			continue
		}
		if *a == nil {
			*a = make(nativeHistAcc, len(buckets))
		}
		(*a)[nativeBucketKey{lower: lo, upper: b.Upper}] += b.Count
	}
}

func prepareNativeBuckets(acc nativeHistAcc) ([]nativeBucketPoint, float64) {
	if len(acc) == 0 {
		return nil, 0
	}
	pts := make([]nativeBucketPoint, 0, len(acc))
	for k, c := range acc {
		if c > 0 {
			pts = append(pts, nativeBucketPoint{
				lower: k.lower,
				upper: k.upper,
				count: c,
			})
		}
	}
	if len(pts) == 0 {
		return nil, 0
	}

	slices.SortFunc(pts, func(a, b nativeBucketPoint) int {
		if c := cmp.Compare(a.lower, b.lower); c != 0 {
			return c
		}
		return cmp.Compare(a.upper, b.upper)
	})

	if hasOverlappingBuckets(pts) {
		pts = normalizeOverlappingBuckets(pts)
	}

	var total float64
	for _, p := range pts {
		total += p.count
	}
	if total <= 0 {
		return nil, 0
	}
	return pts, total
}

func hasOverlappingBuckets(pts []nativeBucketPoint) bool {
	for i := 1; i < len(pts); i++ {
		if pts[i].lower < pts[i-1].upper*(1-1e-12) && pts[i].lower < pts[i-1].upper-1e-15 {
			return true
		}
	}
	return false
}

// normalizeOverlappingBuckets сливает нативные гистограммы с разным разрешением (schema),
// перераспределяя плотность в логарифмической шкале (инвариантно относительно экспоненциальной интерполяции).
func normalizeOverlappingBuckets(pts []nativeBucketPoint) []nativeBucketPoint {
	rawEdges := make([]float64, 0, len(pts)*2)
	for _, p := range pts {
		if !math.IsInf(p.lower, 0) {
			rawEdges = append(rawEdges, p.lower)
		}
		if !math.IsInf(p.upper, 0) {
			rawEdges = append(rawEdges, p.upper)
		}
	}
	slices.Sort(rawEdges)

	edges := make([]float64, 0, len(rawEdges))
	for _, e := range rawEdges {
		if len(edges) == 0 {
			edges = append(edges, e)
			continue
		}
		prev := edges[len(edges)-1]
		if e-prev > 1e-15 && (prev == 0 || e > prev*(1+1e-12)) {
			edges = append(edges, e)
		}
	}
	if len(edges) < 2 {
		return pts
	}

	counts := make([]float64, len(edges)-1)
	var infCount float64
	infLower := edges[len(edges)-1]

	for _, p := range pts {
		if math.IsInf(p.upper, 1) {
			infCount += p.count
			continue
		}
		// Находим диапазон элементарных интервалов, покрытых бакетом [p.lower, p.upper].
		startIdx := 0
		for startIdx < len(edges)-1 && edges[startIdx+1] <= p.lower*(1+1e-12)+1e-15 {
			startIdx++
		}
		endIdx := startIdx
		for endIdx < len(edges)-1 && edges[endIdx] < p.upper*(1-1e-12)-1e-15 {
			endIdx++
		}
		if endIdx <= startIdx {
			continue
		}

		if p.lower <= 0 {
			span := p.upper - p.lower
			if span <= 0 {
				continue
			}
			for i := startIdx; i < endIdx; i++ {
				subLo := max(edges[i], p.lower)
				subHi := min(edges[i+1], p.upper)
				if subHi > subLo {
					counts[i] += p.count * ((subHi - subLo) / span)
				}
			}
			continue
		}

		logSpan := math.Log(p.upper / p.lower)
		if logSpan <= 0 {
			continue
		}
		for i := startIdx; i < endIdx; i++ {
			subLo := max(edges[i], p.lower)
			subHi := min(edges[i+1], p.upper)
			if subHi > subLo {
				counts[i] += p.count * (math.Log(subHi/subLo) / logSpan)
			}
		}
	}

	res := make([]nativeBucketPoint, 0, len(counts)+1)
	for i, c := range counts {
		if c > 0 {
			res = append(res, nativeBucketPoint{
				lower: edges[i],
				upper: edges[i+1],
				count: c,
			})
		}
	}
	if infCount > 0 {
		res = append(res, nativeBucketPoint{
			lower: infLower,
			upper: math.Inf(1),
			count: infCount,
		})
	}
	return res
}

// evalNativeQuantileSec вычисляет квантиль нативной гистограммы в секундах
// по формуле PromQL (линейная интерполяция в zero-бакете, экспоненциальная в положительных бакетах).
func evalNativeQuantileSec(pts []nativeBucketPoint, totalCount, q float64) float64 {
	if len(pts) == 0 || totalCount <= 0 || q < 0 || q > 1 || math.IsNaN(q) {
		return 0
	}
	rank := q * totalCount
	var cum float64
	for i, p := range pts {
		if cum+p.count >= rank || i == len(pts)-1 {
			if math.IsInf(p.upper, 1) {
				return p.lower
			}
			frac := 0.0
			if p.count > 0 {
				frac = min(max((rank-cum)/p.count, 0), 1)
			}
			if p.lower <= 0 {
				return p.upper * frac
			}
			if p.upper <= p.lower {
				return p.lower
			}
			return p.lower * math.Pow(p.upper/p.lower, frac)
		}
		cum += p.count
	}
	return 0
}

func quantilesMs(acc nativeHistAcc) (p50, p95, p99 float64) {
	pts, total := prepareNativeBuckets(acc)
	if len(pts) == 0 {
		return 0, 0, 0
	}
	return round3(evalNativeQuantileSec(pts, total, 0.50) * 1000),
		round3(evalNativeQuantileSec(pts, total, 0.95) * 1000),
		round3(evalNativeQuantileSec(pts, total, 0.99) * 1000)
}

func quantileMs(acc nativeHistAcc, q float64) float64 {
	pts, total := prepareNativeBuckets(acc)
	if len(pts) == 0 {
		return 0
	}
	return round3(evalNativeQuantileSec(pts, total, q) * 1000)
}
