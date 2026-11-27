package gaussquad

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

var (
	// ErrInvalidBracket indicates nil callback, non-finite endpoints, zero-width non-root bracket, or f(a)*f(b) > 0.
	ErrInvalidBracket = errors.New("gaussquad: invalid root bracket (requires finite a, b with f(a)*f(b) <= 0)")
	// ErrRootNonConvergence indicates Brent's method reached MaxIterations without meeting stopping tolerances.
	ErrRootNonConvergence = errors.New("gaussquad: Brent root-finding did not converge within max iterations")
	// ErrInvalidInterpolationData indicates mismatched lengths, fewer than 2 knots, non-finite values, or non-strictly-increasing knots.
	ErrInvalidInterpolationData = errors.New("gaussquad: interpolation requires >= 2 finite knots in strictly increasing order")
)

// BrentOptions configures safeguarded Dekkers-Brent 1D root-finding on [a, b].
type BrentOptions struct {
	XTol          float64 `json:"x_tol,omitempty"`
	FTol          float64 `json:"f_tol,omitempty"`
	MaxIterations int     `json:"max_iterations,omitempty"`
}

// BrentResult reports the converged root, exact function residual, bracket width, and evaluation diagnostics.
type BrentResult struct {
	Root                float64 `json:"root"`
	Residual            float64 `json:"residual"`
	AbsResidual         float64 `json:"abs_residual"`
	BracketA            float64 `json:"bracket_a"`
	BracketB            float64 `json:"bracket_b"`
	BracketWidth        float64 `json:"bracket_width"`
	Iterations          int     `json:"iterations"`
	FunctionEvaluations int     `json:"function_evaluations"`
	Converged           bool    `json:"converged"`
}

// BrentRoot finds a root of fn(x) = 0 in the bracket [a, b] (or [b, a]) using Richard Brent's (1973)
// safeguarded inverse-quadratic / secant / bisection algorithm.
func BrentRoot(fn func(float64) float64, a, b float64, opts BrentOptions) (BrentResult, error) {
	if fn == nil || math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return BrentResult{}, ErrInvalidBracket
	}
	fa := fn(a)
	if math.IsNaN(fa) || math.IsInf(fa, 0) {
		return BrentResult{}, fmt.Errorf("%w at x=%.17g", ErrNonFiniteIntegrand, a)
	}
	if a == b {
		if fa == 0 {
			return BrentResult{
				Root:                a,
				Residual:            0,
				AbsResidual:         0,
				BracketA:            a,
				BracketB:            a,
				BracketWidth:        0,
				FunctionEvaluations: 1,
				Converged:           true,
			}, nil
		}
		return BrentResult{}, ErrInvalidBracket
	}

	fb := fn(b)
	if math.IsNaN(fb) || math.IsInf(fb, 0) {
		return BrentResult{}, fmt.Errorf("%w at x=%.17g", ErrNonFiniteIntegrand, b)
	}
	evals := 2
	if fa == 0 {
		return BrentResult{
			Root:                a,
			Residual:            0,
			AbsResidual:         0,
			BracketA:            a,
			BracketB:            a,
			BracketWidth:        0,
			FunctionEvaluations: evals,
			Converged:           true,
		}, nil
	}
	if fb == 0 {
		return BrentResult{
			Root:                b,
			Residual:            0,
			AbsResidual:         0,
			BracketA:            b,
			BracketB:            b,
			BracketWidth:        0,
			FunctionEvaluations: evals,
			Converged:           true,
		}, nil
	}
	if (fa > 0 && fb > 0) || (fa < 0 && fb < 0) {
		return BrentResult{}, fmt.Errorf("%w: f(%.6g)=%.6g and f(%.6g)=%.6g have same sign", ErrInvalidBracket, a, fa, b, fb)
	}

	xTol := opts.XTol
	if xTol <= 0 {
		xTol = 1e-12
	}
	fTol := opts.FTol
	if fTol < 0 {
		fTol = 0
	}
	maxIter := opts.MaxIterations
	if maxIter <= 0 {
		maxIter = 100
	}

	const machEps = 2.220446049250313e-16
	c, fc := a, fa
	d := b - a
	e := d

	buildResult := func(iter int, conv bool) BrentResult {
		lo, hi := b, c
		if hi < lo {
			lo, hi = hi, lo
		}
		return BrentResult{
			Root:                b,
			Residual:            fb,
			AbsResidual:         math.Abs(fb),
			BracketA:            lo,
			BracketB:            hi,
			BracketWidth:        hi - lo,
			Iterations:          iter,
			FunctionEvaluations: evals,
			Converged:           conv,
		}
	}

	for iter := 1; iter <= maxIter; iter++ {
		if (fb > 0 && fc > 0) || (fb < 0 && fc < 0) {
			c = a
			fc = fa
			d = b - a
			e = d
		}
		if math.Abs(fc) < math.Abs(fb) {
			a, b, c = b, c, b
			fa, fb, fc = fb, fc, fb
		}

		tol1 := 2.0*machEps*math.Abs(b) + 0.5*xTol
		xm := 0.5 * (c - b)
		if math.Abs(xm) <= tol1 || fb == 0.0 || (fTol > 0 && math.Abs(fb) <= fTol) {
			return buildResult(iter-1, true), nil
		}

		if math.Abs(e) >= tol1 && math.Abs(fa) > math.Abs(fb) {
			s := fb / fa
			var p, q float64
			if a == c {
				// Linear secant step
				p = 2.0 * xm * s
				q = 1.0 - s
			} else {
				// Inverse quadratic interpolation step
				q = fa / fc
				r := fb / fc
				p = s * (2.0*xm*q*(q-r) - (b-a)*(r-1.0))
				q = (q - 1.0) * (r - 1.0) * (s - 1.0)
			}
			if p > 0 {
				q = -q
			}
			p = math.Abs(p)
			minBound := math.Min(3.0*xm*q-math.Abs(tol1*q), math.Abs(e*q))
			if 2.0*p < minBound {
				e = d
				d = p / q
			} else {
				d = xm
				e = d
			}
		} else {
			d = xm
			e = d
		}

		a = b
		fa = fb
		if math.Abs(d) > tol1 {
			b += d
		} else {
			b += math.Copysign(tol1, xm)
		}
		fb = fn(b)
		evals++
		if math.IsNaN(fb) || math.IsInf(fb, 0) {
			return BrentResult{}, fmt.Errorf("%w at x=%.17g", ErrNonFiniteIntegrand, b)
		}

		// Re-orient contrapoint and check post-evaluation stopping rule immediately.
		if (fb > 0 && fc > 0) || (fb < 0 && fc < 0) {
			c = a
			fc = fa
			d = b - a
			e = d
		}
		if math.Abs(fc) < math.Abs(fb) {
			a, b, c = b, c, b
			fa, fb, fc = fb, fc, fb
		}
		tolPost := 2.0*machEps*math.Abs(b) + 0.5*xTol
		xmPost := 0.5 * (c - b)
		if math.Abs(xmPost) <= tolPost || fb == 0.0 || (fTol > 0 && math.Abs(fb) <= fTol) {
			return buildResult(iter, true), nil
		}
	}

	return buildResult(maxIter, false), ErrRootNonConvergence
}

// ============================================================================
// Piecewise Cubic Polynomial Core (Shared by Natural Cubic Spline & PCHIP)
// ============================================================================

type piecewiseCubic struct {
	x []float64 // length n
	a []float64 // length n-1: S_i(x) = a_i + b_i*dx + c_i*dx^2 + d_i*dx^3, dx = x - x_i
	b []float64
	c []float64
	d []float64
}

func validateKnotsAndValues(x, y []float64) error {
	n := len(x)
	if n < 2 || len(y) != n {
		return ErrInvalidInterpolationData
	}
	for i := 0; i < n; i++ {
		if math.IsNaN(x[i]) || math.IsInf(x[i], 0) || math.IsNaN(y[i]) || math.IsInf(y[i], 0) {
			return ErrInvalidInterpolationData
		}
		if i > 0 && !(x[i] > x[i-1]) {
			return ErrInvalidInterpolationData
		}
	}
	return nil
}

func (p *piecewiseCubic) findSegment(xq float64) int {
	nSeg := len(p.a)
	if xq <= p.x[1] {
		return 0
	}
	if xq >= p.x[nSeg] {
		return nSeg - 1
	}
	// Find largest i in [0, nSeg-1] with p.x[i] <= xq.
	idx := sort.Search(nSeg, func(i int) bool { return p.x[i+1] >= xq })
	if idx >= nSeg {
		idx = nSeg - 1
	}
	return idx
}

func (p *piecewiseCubic) eval(xq float64) float64 {
	if math.IsNaN(xq) {
		return math.NaN()
	}
	i := p.findSegment(xq)
	dx := xq - p.x[i]
	return p.a[i] + dx*(p.b[i]+dx*(p.c[i]+dx*p.d[i]))
}

func (p *piecewiseCubic) derivative(xq float64) float64 {
	if math.IsNaN(xq) {
		return math.NaN()
	}
	i := p.findSegment(xq)
	dx := xq - p.x[i]
	return p.b[i] + dx*(2.0*p.c[i]+3.0*p.d[i]*dx)
}

func (p *piecewiseCubic) secondDerivative(xq float64) float64 {
	if math.IsNaN(xq) {
		return math.NaN()
	}
	i := p.findSegment(xq)
	dx := xq - p.x[i]
	return 2.0*p.c[i] + 6.0*p.d[i]*dx
}

func (p *piecewiseCubic) integrate(a, b float64) float64 {
	if math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return math.NaN()
	}
	if a == b {
		return 0.0
	}
	sign := 1.0
	lo, hi := a, b
	if hi < lo {
		lo, hi = hi, lo
		sign = -1.0
	}

	nSeg := len(p.a)
	iStart := p.findSegment(lo)
	var sum float64
	for i := iStart; i < nSeg; i++ {
		segLo := p.x[i]
		if i == 0 {
			segLo = math.Inf(-1)
		}
		segHi := p.x[i+1]
		if i == nSeg-1 {
			segHi = math.Inf(1)
		}
		if segLo >= hi {
			break
		}
		uA := math.Max(lo, segLo)
		uB := math.Min(hi, segHi)
		if uB <= uA {
			continue
		}
		t0 := uA - p.x[i]
		t1 := uB - p.x[i]
		dt := uB - uA
		tSum := t0 + t1
		tSqSum := t0*t0 + t1*t1
		sum += dt * (p.a[i] +
			0.5*p.b[i]*tSum +
			(1.0/3.0)*p.c[i]*(tSqSum+t0*t1) +
			0.25*p.d[i]*tSum*tSqSum)
	}
	return sign * sum
}

// ============================================================================
// Natural Cubic Spline (C^2 Smoothness, S''(x_0) = S''(x_{n-1}) = 0)
// ============================================================================

// NaturalCubicSpline represents a C^2 natural cubic spline with zero boundary second derivatives.
type NaturalCubicSpline struct {
	poly piecewiseCubic
}

// NewNaturalCubicSpline constructs a C^2 natural cubic spline through (x[i], y[i]).
func NewNaturalCubicSpline(x, y []float64) (*NaturalCubicSpline, error) {
	if err := validateKnotsAndValues(x, y); err != nil {
		return nil, err
	}
	n := len(x)
	xs := append([]float64(nil), x...)
	nSeg := n - 1

	h := make([]float64, nSeg)
	slope := make([]float64, nSeg)
	for i := 0; i < nSeg; i++ {
		h[i] = xs[i+1] - xs[i]
		slope[i] = (y[i+1] - y[i]) / h[i]
	}

	cFull := make([]float64, n)
	if n >= 3 {
		// Solve symmetric tridiagonal system for interior c[1..n-2] via Thomas algorithm.
		m := n - 2
		diag := make([]float64, m)
		rhs := make([]float64, m)
		for k := 0; k < m; k++ {
			i := k + 1
			diag[k] = 2.0 * (h[i-1] + h[i])
			rhs[k] = 3.0 * (slope[i] - slope[i-1])
		}
		for k := 1; k < m; k++ {
			sub := h[k] // h[(k+1)-1] = h[k]
			w := sub / diag[k-1]
			diag[k] -= w * h[k] // superdiagonal at k-1 is also h[k]
			rhs[k] -= w * rhs[k-1]
		}
		cFull[n-2] = rhs[m-1] / diag[m-1]
		for k := m - 2; k >= 0; k-- {
			cFull[k+1] = (rhs[k] - h[k+1]*cFull[k+2]) / diag[k]
		}
	}

	a := make([]float64, nSeg)
	b := make([]float64, nSeg)
	c := make([]float64, nSeg)
	d := make([]float64, nSeg)
	for i := 0; i < nSeg; i++ {
		a[i] = y[i]
		c[i] = cFull[i]
		b[i] = slope[i] - (h[i]/3.0)*(2.0*cFull[i]+cFull[i+1])
		d[i] = (cFull[i+1] - cFull[i]) / (3.0 * h[i])
	}

	return &NaturalCubicSpline{
		poly: piecewiseCubic{x: xs, a: a, b: b, c: c, d: d},
	}, nil
}

// Eval evaluates the natural cubic spline S(x) at x.
func (s *NaturalCubicSpline) Eval(x float64) float64 { return s.poly.eval(x) }

// Derivative evaluates the first derivative S'(x) at x.
func (s *NaturalCubicSpline) Derivative(x float64) float64 { return s.poly.derivative(x) }

// SecondDerivative evaluates the second derivative S''(x) at x.
func (s *NaturalCubicSpline) SecondDerivative(x float64) float64 {
	return s.poly.secondDerivative(x)
}

// Integrate computes the exact definite integral of the spline polynomial over [a, b].
func (s *NaturalCubicSpline) Integrate(a, b float64) float64 { return s.poly.integrate(a, b) }

// ============================================================================
// Fritsch-Carlson Monotone Piecewise Cubic Hermite Interpolator (PCHIP)
// ============================================================================

// PCHIPInterpolator represents a C^1 shape- and monotonicity-preserving Fritsch-Carlson cubic Hermite interpolator.
type PCHIPInterpolator struct {
	poly piecewiseCubic
}

// NewPCHIPInterpolator constructs a Fritsch-Carlson / Brodlie monotone piecewise cubic Hermite interpolant.
func NewPCHIPInterpolator(x, y []float64) (*PCHIPInterpolator, error) {
	if err := validateKnotsAndValues(x, y); err != nil {
		return nil, err
	}
	n := len(x)
	xs := append([]float64(nil), x...)
	nSeg := n - 1

	h := make([]float64, nSeg)
	delta := make([]float64, nSeg)
	for i := 0; i < nSeg; i++ {
		h[i] = xs[i+1] - xs[i]
		delta[i] = (y[i+1] - y[i]) / h[i]
	}

	slopes := make([]float64, n)
	if n == 2 {
		slopes[0] = delta[0]
		slopes[1] = delta[0]
	} else {
		// Interior slopes via Fritsch-Butland / Brodlie weighted harmonic mean
		for k := 1; k < n-1; k++ {
			dPrev, dCurr := delta[k-1], delta[k]
			if dPrev == 0.0 || dCurr == 0.0 || (dPrev > 0) != (dCurr > 0) {
				slopes[k] = 0.0
			} else {
				w1 := 2.0*h[k] + h[k-1]
				w2 := h[k] + 2.0*h[k-1]
				slopes[k] = (w1 + w2) / (w1/dPrev + w2/dCurr)
			}
		}
		// Shape-preserving three-point endpoint derivatives
		slopes[0] = pchipEndpointSlope(h[0], h[1], delta[0], delta[1])
		slopes[n-1] = pchipEndpointSlope(h[n-2], h[n-3], delta[n-2], delta[n-3])
	}

	// Fritsch-Carlson circle safeguard (alpha^2 + beta^2 <= 9) on every subinterval
	for i := 0; i < nSeg; i++ {
		if delta[i] == 0.0 {
			slopes[i] = 0.0
			slopes[i+1] = 0.0
			continue
		}
		alpha := slopes[i] / delta[i]
		beta := slopes[i+1] / delta[i]
		radSq := alpha*alpha + beta*beta
		if radSq > 9.0 {
			tau := 3.0 / math.Sqrt(radSq)
			slopes[i] = tau * alpha * delta[i]
			slopes[i+1] = tau * beta * delta[i]
		}
	}

	a := make([]float64, nSeg)
	b := make([]float64, nSeg)
	c := make([]float64, nSeg)
	d := make([]float64, nSeg)
	for i := 0; i < nSeg; i++ {
		a[i] = y[i]
		b[i] = slopes[i]
		c[i] = (3.0*delta[i] - 2.0*slopes[i] - slopes[i+1]) / h[i]
		d[i] = (slopes[i] + slopes[i+1] - 2.0*delta[i]) / (h[i] * h[i])
	}

	return &PCHIPInterpolator{
		poly: piecewiseCubic{x: xs, a: a, b: b, c: c, d: d},
	}, nil
}

func pchipEndpointSlope(h1, h2, del1, del2 float64) float64 {
	d := ((2.0*h1+h2)*del1 - h1*del2) / (h1 + h2)
	if d*del1 <= 0.0 {
		return 0.0
	}
	if del1*del2 < 0.0 && math.Abs(d) > 3.0*math.Abs(del1) {
		return 3.0 * del1
	}
	return d
}

// Eval evaluates the PCHIP interpolant P(x) at x.
func (p *PCHIPInterpolator) Eval(x float64) float64 { return p.poly.eval(x) }

// Derivative evaluates the first derivative P'(x) at x.
func (p *PCHIPInterpolator) Derivative(x float64) float64 { return p.poly.derivative(x) }

// SecondDerivative evaluates the second derivative P''(x) at x.
func (p *PCHIPInterpolator) SecondDerivative(x float64) float64 {
	return p.poly.secondDerivative(x)
}

// Integrate computes the exact definite integral of the PCHIP polynomial over [a, b].
func (p *PCHIPInterpolator) Integrate(a, b float64) float64 { return p.poly.integrate(a, b) }
