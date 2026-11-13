// Origin: Native RawGo companion implementation aligned with github.com/ericsonweah/rawgo/primitives/gaussquad
// (Golub-Welsch Jacobi-Matrix Quadrature & Embedded Gauss-Kronrod G7-K15 Adaptive Integrator).
// Maintained independently inside primitives/fem with zero sibling-module imports per AGENTS.md.
package fem

import (
	"container/heap"
	"errors"
	"math"
	"sort"
)

// GaussKronrodReport summarizes embedded G7-K15 adaptive FEM load/energy quadrature inside primitives/fem.
type GaussKronrodReport struct {
	DomainA                          float64 `json:"domain_a"`
	DomainB                          float64 `json:"domain_b"`
	Integral                         float64 `json:"integral"`
	EstimatedError                   float64 `json:"estimated_error"`
	SubintervalsUsed                 int     `json:"subintervals_used"`
	FunctionEvaluations              int     `json:"function_evaluations"`
	KronrodAdaptiveToleranceVerified bool    `json:"kronrod_adaptive_tolerance_verified"`
}

var (
	femGKX = [8]float64{
		0.991455371120812639206854697526329,
		0.949107912342758524526189684047851,
		0.864864423359769072789712788640926,
		0.741531185599394439863864773280788,
		0.586087235467691130294144838258730,
		0.405845151377397166906606412076961,
		0.207784955007898467600689403773245,
		0.0,
	}
	femGKWK = [8]float64{
		0.022935322010529224963732008058970,
		0.063092092629978553290700663189204,
		0.104790010322250183839876322541518,
		0.140653259715525918745189590510238,
		0.169004726639267902826583426598550,
		0.190350578064785409913256402421014,
		0.204432940075298892414161999234649,
		0.209482141084727828012999174891714,
	}
	femGKWG = [4]float64{
		0.129484966168869693270611432679082,
		0.279705391489276667901467771423780,
		0.381830050505118944950369775488975,
		0.417959183673469387755102040816327,
	}
)

// IntegrateGaussKronrodG7K15 integrates fn over [a, b] using embedded 7-point Gauss / 15-point Kronrod
// adaptive interval bisection inside primitives/fem (zero sibling imports).
func IntegrateGaussKronrodG7K15(
	fn func(float64) float64,
	a, b, absTol, relTol float64,
	maxSubintervals int,
) (GaussKronrodReport, error) {
	if fn == nil || math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return GaussKronrodReport{}, errors.New("fem: invalid Gauss-Kronrod interval or integrand")
	}
	if a == b {
		return GaussKronrodReport{DomainA: a, DomainB: b, KronrodAdaptiveToleranceVerified: true}, nil
	}
	sign := 1.0
	lo, hi := a, b
	if b < a {
		lo, hi = b, a
		sign = -1.0
	}
	if absTol <= 0 {
		absTol = 1e-11
	}
	if relTol <= 0 {
		relTol = 1e-11
	}
	if maxSubintervals <= 0 {
		maxSubintervals = 1024
	}

	i0, e0 := femEvalGK15(fn, lo, hi)
	evals := 15
	pq := &femGKHeap{{a: lo, b: hi, val: i0, err: e0}}
	heap.Init(pq)
	totVal, totErr := i0, e0

	for pq.Len() < maxSubintervals {
		if totErr <= math.Max(absTol, relTol*math.Abs(totVal)) {
			break
		}
		w := heap.Pop(pq).(femGKSeg)
		mid := 0.5 * (w.a + w.b)
		if mid <= w.a || mid >= w.b {
			heap.Push(pq, w)
			break
		}
		iL, eL := femEvalGK15(fn, w.a, mid)
		iR, eR := femEvalGK15(fn, mid, w.b)
		evals += 30
		totVal = (totVal - w.val) + (iL + iR)
		totErr = (totErr - w.err) + (eL + eR)
		heap.Push(pq, femGKSeg{a: w.a, b: mid, val: iL, err: eL})
		heap.Push(pq, femGKSeg{a: mid, b: w.b, val: iR, err: eR})
	}

	segs := make([]femGKSeg, len(*pq))
	copy(segs, *pq)
	sort.Slice(segs, func(i, j int) bool { return segs[i].a < segs[j].a })
	var sumVal, sumErr float64
	for _, s := range segs {
		sumVal += s.val
		sumErr += s.err
	}

	return GaussKronrodReport{
		DomainA:                          a,
		DomainB:                          b,
		Integral:                         sign * sumVal,
		EstimatedError:                   sumErr,
		SubintervalsUsed:                 len(segs),
		FunctionEvaluations:              evals,
		KronrodAdaptiveToleranceVerified: sumErr <= math.Max(absTol, relTol*math.Abs(sumVal)),
	}, nil
}

func femEvalGK15(fn func(float64) float64, a, b float64) (float64, float64) {
	c := 0.5 * (a + b)
	h := 0.5 * (b - a)
	fc := fn(c)
	rk := femGKWK[7] * fc
	rg := femGKWG[3] * fc
	for j := 0; j < 7; j++ {
		dx := h * femGKX[j]
		fs := fn(c-dx) + fn(c+dx)
		rk += femGKWK[j] * fs
		if j%2 == 1 {
			rg += femGKWG[j/2] * fs
		}
	}
	ik := h * rk
	ig := h * rg
	return ik, math.Abs(ik - ig)
}

type femGKSeg struct {
	a, b, val, err float64
}

type femGKHeap []femGKSeg

func (h femGKHeap) Len() int           { return len(h) }
func (h femGKHeap) Less(i, j int) bool { return h[i].err > h[j].err }
func (h femGKHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *femGKHeap) Push(x any)        { *h = append(*h, x.(femGKSeg)) }
func (h *femGKHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}
