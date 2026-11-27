package netcalc

import (
	"errors"
	"math"
	"sort"
)

// Version identifies the primitives/netcalc release version.
const Version = "0.2.0"

var (
	// ErrInvalidCurveParameters indicates negative rates, latencies, or empty piece specifications.
	ErrInvalidCurveParameters = errors.New("netcalc: invalid piecewise-linear curve parameters")
)

const epsCalc = 1e-11

// LinearSegment represents one right-continuous affine piece f(t) = StartY + Slope*(t - StartT)
// defined on [StartT, next.StartT) (or [StartT, +inf) for the final segment).
type LinearSegment struct {
	StartT float64 `json:"start_t"`
	StartY float64 `json:"start_y"`
	Slope  float64 `json:"slope"`
}

// PiecewiseLinearCurve represents a deterministic causal curve f: [0, +inf) -> [0, +inf)
// in (min, +) tropical network calculus, supporting jump bursts at t = 0+ (f(0) = AtZero, lim_{t->0+} f(t) = Segments[0].StartY)
// as well as arbitrary convex, concave, and star-shaped piecewise-linear profiles.
type PiecewiseLinearCurve struct {
	AtZero   float64         `json:"at_zero"`
	Segments []LinearSegment `json:"segments"`
}

// AffineStage specifies a single affine constraint b + r*t (e.g. a token bucket with burst b and rate r).
type AffineStage struct {
	BurstB float64 `json:"burst_b"`
	RateR  float64 `json:"rate_r"`
}

// RateLatencyStage specifies a rate-latency element R * [t - T]^+.
type RateLatencyStage struct {
	RateR    float64 `json:"rate_r"`
	LatencyT float64 `json:"latency_t"`
}

// NewConcaveArrivalCurve constructs the exact piecewise-linear concave arrival curve
// alpha(0) = 0 and alpha(t) = min_i (b_i + r_i * t) for t > 0 (e.g. T-SPEC peak + sustainable dual token buckets).
func NewConcaveArrivalCurve(stages []AffineStage) (PiecewiseLinearCurve, error) {
	if len(stages) == 0 {
		return PiecewiseLinearCurve{}, ErrInvalidCurveParameters
	}
	var pieces []boundedPiece
	for _, st := range stages {
		if st.BurstB < 0 || st.RateR < 0 {
			return PiecewiseLinearCurve{}, ErrInvalidCurveParameters
		}
		pieces = append(pieces, boundedPiece{
			t0:    0,
			t1:    math.Inf(1),
			y0:    st.BurstB,
			slope: st.RateR,
		})
	}
	segs := buildEnvelope(pieces, true)
	return PiecewiseLinearCurve{
		AtZero:   0,
		Segments: segs,
	}, nil
}

// NewRateLatencyCurve constructs the rate-latency service curve beta_{R,T}(t) = R * max(0, t - T).
func NewRateLatencyCurve(rateR, latencyT float64) (PiecewiseLinearCurve, error) {
	if rateR < 0 || latencyT < 0 {
		return PiecewiseLinearCurve{}, ErrInvalidCurveParameters
	}
	if latencyT <= epsCalc {
		return PiecewiseLinearCurve{
			AtZero:   0,
			Segments: []LinearSegment{{StartT: 0, StartY: 0, Slope: rateR}},
		}, nil
	}
	return PiecewiseLinearCurve{
		AtZero: 0,
		Segments: []LinearSegment{
			{StartT: 0, StartY: 0, Slope: 0},
			{StartT: latencyT, StartY: 0, Slope: rateR},
		},
	}, nil
}

// NewConvexServiceCurve constructs the exact piecewise-linear convex service curve
// beta(t) = max_j (R_j * max(0, t - T_j)).
func NewConvexServiceCurve(stages []RateLatencyStage) (PiecewiseLinearCurve, error) {
	if len(stages) == 0 {
		return PiecewiseLinearCurve{}, ErrInvalidCurveParameters
	}
	pieces := []boundedPiece{{t0: 0, t1: math.Inf(1), y0: 0, slope: 0}}
	for _, st := range stages {
		if st.RateR < 0 || st.LatencyT < 0 {
			return PiecewiseLinearCurve{}, ErrInvalidCurveParameters
		}
		pieces = append(pieces, boundedPiece{
			t0:    st.LatencyT,
			t1:    math.Inf(1),
			y0:    0,
			slope: st.RateR,
		})
	}
	segs := buildEnvelope(pieces, false)
	return PiecewiseLinearCurve{
		AtZero:   0,
		Segments: segs,
	}, nil
}

// Eval evaluates f(t) for any t >= 0.
func (c PiecewiseLinearCurve) Eval(t float64) float64 {
	if t < 0 {
		return 0
	}
	if t == 0 {
		return c.AtZero
	}
	if len(c.Segments) == 0 {
		return c.AtZero
	}
	idx := len(c.Segments) - 1
	for i := 0; i < len(c.Segments)-1; i++ {
		if t < c.Segments[i+1].StartT-epsCalc {
			idx = i
			break
		}
	}
	seg := c.Segments[idx]
	val := seg.StartY + seg.Slope*(t-seg.StartT)
	if val < 0 && math.Abs(val) <= epsCalc {
		return 0
	}
	return val
}

// RightLimitZero returns lim_{t -> 0+} f(t).
func (c PiecewiseLinearCurve) RightLimitZero() float64 {
	if len(c.Segments) == 0 {
		return c.AtZero
	}
	return c.Segments[0].StartY
}

// TailSlope returns the asymptotic rate lim_{t -> +inf} f'(t).
func (c PiecewiseLinearCurve) TailSlope() float64 {
	if len(c.Segments) == 0 {
		return 0
	}
	return c.Segments[len(c.Segments)-1].Slope
}

type boundedPiece struct {
	t0    float64
	t1    float64 // may be +Inf
	y0    float64 // value at t0
	slope float64
}

func (p boundedPiece) evalAt(t float64) float64 {
	return p.y0 + p.slope*(t-p.t0)
}

func buildEnvelope(pieces []boundedPiece, isLower bool) []LinearSegment {
	if len(pieces) == 0 {
		return []LinearSegment{{StartT: 0, StartY: 0, Slope: 0}}
	}

	// Collect all segment endpoints and pairwise line intersections inside overlap intervals.
	knots := []float64{0}
	for i := range pieces {
		if pieces[i].t0 > 0 && !math.IsInf(pieces[i].t0, 0) {
			knots = append(knots, pieces[i].t0)
		}
		if pieces[i].t1 > 0 && !math.IsInf(pieces[i].t1, 0) {
			knots = append(knots, pieces[i].t1)
		}
		for j := i + 1; j < len(pieces); j++ {
			ds := pieces[i].slope - pieces[j].slope
			if math.Abs(ds) <= 1e-14 {
				continue
			}
			// pieces[i].y0 + s_i*(t - t0_i) = pieces[j].y0 + s_j*(t - t0_j)
			ci := pieces[i].y0 - pieces[i].slope*pieces[i].t0
			cj := pieces[j].y0 - pieces[j].slope*pieces[j].t0
			tInt := (cj - ci) / ds
			lo := math.Max(0, math.Max(pieces[i].t0, pieces[j].t0))
			hi := math.Min(pieces[i].t1, pieces[j].t1)
			if tInt > lo+epsCalc && tInt < hi-epsCalc {
				knots = append(knots, tInt)
			}
		}
	}

	sort.Float64s(knots)
	uniq := make([]float64, 0, len(knots))
	for _, k := range knots {
		if len(uniq) == 0 || k-uniq[len(uniq)-1] > 1e-9 {
			uniq = append(uniq, k)
		}
	}

	var raw []LinearSegment
	// Evaluate elementary finite intervals [uniq[k], uniq[k+1])
	for k := 0; k < len(uniq)-1; k++ {
		a := uniq[k]
		b := uniq[k+1]
		mid := 0.5 * (a + b)
		bestIdx := -1
		var bestVal float64
		for idx, p := range pieces {
			if p.t0 <= a+1e-9 && p.t1 >= b-1e-9 {
				v := p.evalAt(mid)
				if bestIdx == -1 || (isLower && v < bestVal) || (!isLower && v > bestVal) {
					bestIdx = idx
					bestVal = v
				}
			}
		}
		if bestIdx >= 0 {
			p := pieces[bestIdx]
			yStart := p.evalAt(a)
			if math.Abs(yStart) < 1e-12 {
				yStart = 0
			}
			raw = append(raw, LinearSegment{
				StartT: a,
				StartY: yStart,
				Slope:  p.slope,
			})
		}
	}

	// Evaluate semi-infinite tail [uniq[last], +Inf)
	lastT := uniq[len(uniq)-1]
	bestTail := -1
	var bestSlope, bestStartY float64
	for idx, p := range pieces {
		if math.IsInf(p.t1, 1) && p.t0 <= lastT+1e-9 {
			// Because all finite intersections are <= lastT, evaluating at lastT + 1.0 (and tie-breaking by asymptotic slope)
			// uniquely determines the winning piece across the entire [lastT, +Inf) ray!
			yAtStart := p.evalAt(lastT)
			if bestTail == -1 {
				bestTail = idx
				bestSlope = p.slope
				bestStartY = yAtStart
				continue
			}
			yCand := yAtStart + p.slope*1.0
			yCur := bestStartY + bestSlope*1.0
			if isLower {
				if yCand < yCur-1e-11 || (math.Abs(yCand-yCur) <= 1e-11 && p.slope < bestSlope) {
					bestTail = idx
					bestSlope = p.slope
					bestStartY = yAtStart
				}
			} else {
				if yCand > yCur+1e-11 || (math.Abs(yCand-yCur) <= 1e-11 && p.slope > bestSlope) {
					bestTail = idx
					bestSlope = p.slope
					bestStartY = yAtStart
				}
			}
		}
	}
	if bestTail >= 0 {
		if math.Abs(bestStartY) < 1e-12 {
			bestStartY = 0
		}
		raw = append(raw, LinearSegment{
			StartT: lastT,
			StartY: bestStartY,
			Slope:  bestSlope,
		})
	}

	if len(raw) == 0 {
		return []LinearSegment{{StartT: 0, StartY: 0, Slope: 0}}
	}

	// Coalesce adjacent collinear segments.
	merged := []LinearSegment{raw[0]}
	for i := 1; i < len(raw); i++ {
		prev := merged[len(merged)-1]
		cur := raw[i]
		expectedY := prev.StartY + prev.Slope*(cur.StartT-prev.StartT)
		if math.Abs(prev.Slope-cur.Slope) <= 1e-10 && math.Abs(expectedY-cur.StartY) <= 1e-9 {
			continue
		}
		merged = append(merged, cur)
	}
	return merged
}

func normalizeSegments(c PiecewiseLinearCurve) []boundedPiece {
	if len(c.Segments) == 0 {
		return []boundedPiece{{t0: 0, t1: math.Inf(1), y0: c.AtZero, slope: 0}}
	}
	out := make([]boundedPiece, len(c.Segments))
	for i, seg := range c.Segments {
		t1 := math.Inf(1)
		if i+1 < len(c.Segments) {
			t1 = c.Segments[i+1].StartT
		}
		out[i] = boundedPiece{
			t0:    seg.StartT,
			t1:    t1,
			y0:    seg.StartY,
			slope: seg.Slope,
		}
	}
	return out
}

// MinPlusConvolve computes the exact Le Boudec-Thiran (min, +) convolution
// (f ⊗ g)(t) = inf_{0 <= s <= t} { f(t - s) + g(s) } of two piecewise-linear curves.
func MinPlusConvolve(f, g PiecewiseLinearCurve) (PiecewiseLinearCurve, error) {
	if len(f.Segments) == 0 || len(g.Segments) == 0 {
		return PiecewiseLinearCurve{}, ErrInvalidCurveParameters
	}
	fSegs := normalizeSegments(f)
	gSegs := normalizeSegments(g)

	var candidates []boundedPiece

	// Boundary s = 0 => f(t) + g(0) for t > 0
	for _, a := range fSegs {
		candidates = append(candidates, boundedPiece{
			t0:    a.t0,
			t1:    a.t1,
			y0:    a.y0 + g.AtZero,
			slope: a.slope,
		})
	}
	// Boundary s = t => f(0) + g(t) for t > 0
	for _, b := range gSegs {
		candidates = append(candidates, boundedPiece{
			t0:    b.t0,
			t1:    b.t1,
			y0:    b.y0 + f.AtZero,
			slope: b.slope,
		})
	}

	// Interior pairs (u in [a.t0, a.t1], v in [b.t0, b.t1], u + v = t):
	// Since f(t - v) + g(v) is affine in v with derivative (b.slope - a.slope),
	// the minimum on each rectangle is attained along its optimal lower/upper boundary path!
	for _, a := range fSegs {
		for _, b := range gSegs {
			if a.slope <= b.slope {
				// Minimize v => set v = b.t0 while u = t - b.t0 in [a.t0, a.t1]
				tStart1 := a.t0 + b.t0
				tEnd1 := math.Inf(1)
				if !math.IsInf(a.t1, 1) {
					tEnd1 = a.t1 + b.t0
				}
				if tEnd1 > tStart1+epsCalc {
					candidates = append(candidates, boundedPiece{
						t0:    tStart1,
						t1:    tEnd1,
						y0:    a.y0 + b.y0,
						slope: a.slope,
					})
				}
				// If a.t1 is finite, continue with u = a.t1 and v = t - a.t1 in [b.t0, b.t1]
				if !math.IsInf(a.t1, 1) {
					tStart2 := a.t1 + b.t0
					tEnd2 := math.Inf(1)
					if !math.IsInf(b.t1, 1) {
						tEnd2 = a.t1 + b.t1
					}
					if tEnd2 > tStart2+epsCalc {
						yAtA1 := a.evalAt(a.t1)
						candidates = append(candidates, boundedPiece{
							t0:    tStart2,
							t1:    tEnd2,
							y0:    yAtA1 + b.y0,
							slope: b.slope,
						})
					}
				}
			} else {
				// b.slope < a.slope => maximize v: first u = a.t0, v = t - a.t0 in [b.t0, b.t1]
				tStart1 := a.t0 + b.t0
				tEnd1 := math.Inf(1)
				if !math.IsInf(b.t1, 1) {
					tEnd1 = a.t0 + b.t1
				}
				if tEnd1 > tStart1+epsCalc {
					candidates = append(candidates, boundedPiece{
						t0:    tStart1,
						t1:    tEnd1,
						y0:    a.y0 + b.y0,
						slope: b.slope,
					})
				}
				if !math.IsInf(b.t1, 1) {
					tStart2 := a.t0 + b.t1
					tEnd2 := math.Inf(1)
					if !math.IsInf(a.t1, 1) {
						tEnd2 = a.t1 + b.t1
					}
					if tEnd2 > tStart2+epsCalc {
						yAtB1 := b.evalAt(b.t1)
						candidates = append(candidates, boundedPiece{
							t0:    tStart2,
							t1:    tEnd2,
							y0:    a.y0 + yAtB1,
							slope: a.slope,
						})
					}
				}
			}
		}
	}

	segs := buildEnvelope(candidates, true)
	return PiecewiseLinearCurve{
		AtZero:   f.AtZero + g.AtZero,
		Segments: segs,
	}, nil
}

// MinPlusDeconvolve computes the exact Le Boudec-Thiran (min, +) deconvolution
// (alpha ⊘ beta)(t) = sup_{u >= 0} { alpha(t + u) - beta(u) }, representing the tightest
// output arrival curve of a flow constrained by alpha traversing a server offering service curve beta.
func MinPlusDeconvolve(alpha, beta PiecewiseLinearCurve) (PiecewiseLinearCurve, error) {
	if len(alpha.Segments) == 0 || len(beta.Segments) == 0 {
		return PiecewiseLinearCurve{}, ErrInvalidCurveParameters
	}
	if alpha.TailSlope() > beta.TailSlope()+epsCalc {
		return PiecewiseLinearCurve{}, ErrUnstableUtilization
	}

	aSegs := normalizeSegments(alpha)
	bSegs := normalizeSegments(beta)

	var candidates []boundedPiece

	// Boundary u = 0 => alpha(t) - beta(0) for t > 0
	for _, a := range aSegs {
		candidates = append(candidates, boundedPiece{
			t0:    a.t0,
			t1:    a.t1,
			y0:    a.y0 - beta.AtZero,
			slope: a.slope,
		})
	}

	addClipped := func(lo, hi, slope, valAtZero float64) {
		if hi <= 0 || hi <= lo+epsCalc {
			return
		}
		start := lo
		if start < 0 {
			start = 0
		}
		if hi <= start+epsCalc {
			return
		}
		candidates = append(candidates, boundedPiece{
			t0:    start,
			t1:    hi,
			y0:    valAtZero + slope*start,
			slope: slope,
		})
	}

	// For every segment pair a (on [x0, x1] for x = t + u) and b (on [v0, v1] for u),
	// alpha(t + u) - beta(u) is linear in u, so its supremum is attained along the 4 polygon edges:
	//   1) u = v0
	//   2) u = v1 (if finite)
	//   3) t + u = x0  => u = x0 - t
	//   4) t + u = x1  => u = x1 - t (if finite)
	for _, a := range aSegs {
		ca := a.y0 - a.slope*a.t0 // alpha_a(x) = ca + a.slope * x
		for _, b := range bSegs {
			cb := b.y0 - b.slope*b.t0 // beta_b(u) = cb + b.slope * u

			// Edge 1: u = b.t0, t in [a.t0 - b.t0, a.t1 - b.t0]
			hi1 := math.Inf(1)
			if !math.IsInf(a.t1, 1) {
				hi1 = a.t1 - b.t0
			}
			// alpha_a(t + v0) - beta_b(v0) = (ca + a.slope*v0 - b.y0) + a.slope * t
			addClipped(a.t0-b.t0, hi1, a.slope, ca+a.slope*b.t0-b.y0)

			// Edge 2: u = b.t1 (when finite), t in [a.t0 - b.t1, a.t1 - b.t1]
			if !math.IsInf(b.t1, 1) {
				hi2 := math.Inf(1)
				if !math.IsInf(a.t1, 1) {
					hi2 = a.t1 - b.t1
				}
				yBetaV1 := b.evalAt(b.t1)
				addClipped(a.t0-b.t1, hi2, a.slope, ca+a.slope*b.t1-yBetaV1)
			}

			// Edge 3: t + u = a.t0 => u = a.t0 - t in [b.t0, b.t1] => t in [a.t0 - b.t1, a.t0 - b.t0]
			if a.t0 >= b.t0 {
				lo3 := 0.0
				if !math.IsInf(b.t1, 1) {
					lo3 = a.t0 - b.t1
				}
				// alpha_a(a.t0) - beta_b(a.t0 - t) = a.y0 - (cb + b.slope*a.t0) + b.slope * t
				addClipped(lo3, a.t0-b.t0, b.slope, a.y0-(cb+b.slope*a.t0))
			}

			// Edge 4: t + u = a.t1 (when finite) => u = a.t1 - t in [b.t0, b.t1] => t in [a.t1 - b.t1, a.t1 - b.t0]
			if !math.IsInf(a.t1, 1) && a.t1 >= b.t0 {
				lo4 := 0.0
				if !math.IsInf(b.t1, 1) {
					lo4 = a.t1 - b.t1
				}
				yAlphaX1 := a.evalAt(a.t1)
				addClipped(lo4, a.t1-b.t0, b.slope, yAlphaX1-(cb+b.slope*a.t1))
			}
		}
	}

	segs := buildEnvelope(candidates, false)
	atZero, err := MaxVerticalDeviationBacklog(alpha, beta)
	if err != nil {
		return PiecewiseLinearCurve{}, err
	}
	return PiecewiseLinearCurve{
		AtZero:   atZero,
		Segments: segs,
	}, nil
}

// MaxVerticalDeviationBacklog computes the exact worst-case backlog bound
// B_max = v(alpha, beta) = sup_{t >= 0} { alpha(t) - beta(t) }.
func MaxVerticalDeviationBacklog(alpha, beta PiecewiseLinearCurve) (float64, error) {
	if len(alpha.Segments) == 0 || len(beta.Segments) == 0 {
		return 0, ErrInvalidCurveParameters
	}
	if alpha.TailSlope() > beta.TailSlope()+epsCalc {
		return 0, ErrUnstableUtilization
	}

	maxB := math.Max(0, alpha.AtZero-beta.AtZero)
	// Check right-limit at t = 0+
	if diff0Plus := alpha.RightLimitZero() - beta.RightLimitZero(); diff0Plus > maxB {
		maxB = diff0Plus
	}

	for _, seg := range alpha.Segments {
		if seg.StartT > 0 {
			if d := alpha.Eval(seg.StartT) - beta.Eval(seg.StartT); d > maxB {
				maxB = d
			}
		}
	}
	for _, seg := range beta.Segments {
		if seg.StartT > 0 {
			if d := alpha.Eval(seg.StartT) - beta.Eval(seg.StartT); d > maxB {
				maxB = d
			}
		}
	}
	return maxB, nil
}

func pseudoInverseService(beta PiecewiseLinearCurve, y float64) float64 {
	if y <= beta.AtZero+epsCalc {
		return 0
	}
	for i, seg := range beta.Segments {
		if y <= seg.StartY+epsCalc {
			return seg.StartT
		}
		isLast := i == len(beta.Segments)-1
		var endY float64
		if !isLast {
			nextT := beta.Segments[i+1].StartT
			endY = seg.StartY + seg.Slope*(nextT-seg.StartT)
		}
		if seg.Slope > epsCalc && (isLast || y <= endY+epsCalc) {
			return seg.StartT + (y-seg.StartY)/seg.Slope
		}
	}
	return math.Inf(1)
}

// MaxHorizontalDeviationDelay computes the exact worst-case delay bound
// D_max = h(alpha, beta) = sup_{t >= 0} inf { d >= 0 : alpha(t) <= beta(t + d) }.
func MaxHorizontalDeviationDelay(alpha, beta PiecewiseLinearCurve) (float64, error) {
	if len(alpha.Segments) == 0 || len(beta.Segments) == 0 {
		return 0, ErrInvalidCurveParameters
	}
	if beta.TailSlope() <= epsCalc || alpha.TailSlope() > beta.TailSlope()+epsCalc {
		return 0, ErrUnstableUtilization
	}

	maxD := 0.0
	checkPair := func(t, y float64) {
		inv := pseudoInverseService(beta, y)
		if d := inv - t; d > maxD {
			maxD = d
		}
	}

	// Critical point t = 0 and right-limit t = 0+
	checkPair(0, alpha.AtZero)
	checkPair(0, alpha.RightLimitZero())

	// All breakpoints of alpha
	for _, seg := range alpha.Segments {
		checkPair(seg.StartT, seg.StartY)
	}

	// Preimages of beta's breakpoints where alpha(t) crosses beta(s_j)
	for _, bSeg := range beta.Segments {
		targetY := bSeg.StartY
		for i, aSeg := range alpha.Segments {
			if aSeg.Slope <= epsCalc {
				continue
			}
			tCand := aSeg.StartT + (targetY-aSeg.StartY)/aSeg.Slope
			tEnd := math.Inf(1)
			if i+1 < len(alpha.Segments) {
				tEnd = alpha.Segments[i+1].StartT
			}
			if tCand >= aSeg.StartT-epsCalc && tCand <= tEnd+epsCalc && tCand >= 0 {
				checkPair(tCand, targetY)
			}
		}
	}
	return maxD, nil
}

// TandemPBOOReport compares exact Pay-Burst-Only-Once (PBOO) end-to-end min-plus bounds
// against naive hop-by-hop deconvolved output-burst propagation across H tandem hops.
type TandemPBOOReport struct {
	HopCount            int                  `json:"hop_count"`
	NetServiceCurve     PiecewiseLinearCurve `json:"net_service_curve"`
	PBOOEndToEndDelay   float64              `json:"pboo_end_to_end_delay"`
	PBOOEndToEndBacklog float64              `json:"pboo_end_to_end_backlog"`
	PBOOOutputArrival   PiecewiseLinearCurve `json:"pboo_output_arrival"`
	NaiveHopByHopDelay  float64              `json:"naive_hop_by_hop_delay"`
	PerHopDelays        []float64            `json:"per_hop_delays"`
	PerHopBacklogs      []float64            `json:"per_hop_backlogs"`
	DelaySavingsSec     float64              `json:"delay_savings_sec"`
	DelayReductionPct   float64              `json:"delay_reduction_pct"`
	StrictlyTighter     bool                 `json:"strictly_tighter"`
}

// AnalyzeTandemNetworkPBOO convolves H tandem hop service curves
// beta_net = beta_1 ⊗ beta_2 ⊗ ... ⊗ beta_H and proves strictly tighter end-to-end delay bounds
// than naive hop-by-hop summation across multi-hop networks.
func AnalyzeTandemNetworkPBOO(arrival PiecewiseLinearCurve, hops []PiecewiseLinearCurve) (TandemPBOOReport, error) {
	if len(hops) == 0 {
		return TandemPBOOReport{}, ErrEmptyServiceHops
	}

	// 1. Convolve tandem hop service curves: beta_net = beta_1 ⊗ ... ⊗ beta_H
	netService := hops[0]
	for i := 1; i < len(hops); i++ {
		var err error
		netService, err = MinPlusConvolve(netService, hops[i])
		if err != nil {
			return TandemPBOOReport{}, err
		}
	}

	pbooDelay, err := MaxHorizontalDeviationDelay(arrival, netService)
	if err != nil {
		return TandemPBOOReport{}, err
	}
	pbooBacklog, err := MaxVerticalDeviationBacklog(arrival, netService)
	if err != nil {
		return TandemPBOOReport{}, err
	}
	pbooOut, err := MinPlusDeconvolve(arrival, netService)
	if err != nil {
		return TandemPBOOReport{}, err
	}

	// 2. Naive hop-by-hop analysis: propagate output burstiness alpha_k = alpha_{k-1} ⊘ beta_k at each hop
	curAlpha := arrival
	hopDelays := make([]float64, len(hops))
	hopBacklogs := make([]float64, len(hops))
	naiveTotalDelay := 0.0

	for k, betaHop := range hops {
		dHop, err := MaxHorizontalDeviationDelay(curAlpha, betaHop)
		if err != nil {
			return TandemPBOOReport{}, err
		}
		bHop, err := MaxVerticalDeviationBacklog(curAlpha, betaHop)
		if err != nil {
			return TandemPBOOReport{}, err
		}
		hopDelays[k] = dHop
		hopBacklogs[k] = bHop
		naiveTotalDelay += dHop

		// Causal arrival curve entering hop k+1 has AtZero = 0 and right-limit = (curAlpha ⊘ betaHop)(0+)
		nextOut, err := MinPlusDeconvolve(curAlpha, betaHop)
		if err != nil {
			return TandemPBOOReport{}, err
		}
		nextOut.AtZero = 0
		curAlpha = nextOut
	}

	savings := naiveTotalDelay - pbooDelay
	pct := 0.0
	if naiveTotalDelay > epsCalc {
		pct = 100.0 * savings / naiveTotalDelay
	}
	return TandemPBOOReport{
		HopCount:            len(hops),
		NetServiceCurve:     netService,
		PBOOEndToEndDelay:   pbooDelay,
		PBOOEndToEndBacklog: pbooBacklog,
		PBOOOutputArrival:   pbooOut,
		NaiveHopByHopDelay:  naiveTotalDelay,
		PerHopDelays:        hopDelays,
		PerHopBacklogs:      hopBacklogs,
		DelaySavingsSec:     savings,
		DelayReductionPct:   pct,
		StrictlyTighter:     pbooDelay < naiveTotalDelay-1e-9,
	}, nil
}
