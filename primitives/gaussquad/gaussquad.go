// Package gaussquad implements Gene H. Golub & John H. Welsch's (1969) symmetric tridiagonal
// Jacobi-matrix Gaussian quadrature generator across Legendre, Chebyshev (Type 1 & Type 2),
// Generalized Laguerre, Physicists' Hermite, and Jacobi weight families, together with an
// embedded Gauss-Kronrod G7-K15 max-heap adaptive integrator on finite intervals [a, b].
package gaussquad

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

var (
	// ErrInvalidOrder indicates quadrature order n < 1 or out of bounds.
	ErrInvalidOrder = errors.New("gaussquad: order n must be >= 1")
	// ErrInvalidFamily indicates an unrecognized orthogonal polynomial family or invalid alpha/beta <= -1.
	ErrInvalidFamily = errors.New("gaussquad: invalid orthogonal family or weight exponent <= -1")
	// ErrInvalidInterval indicates non-finite endpoints or nil integrand.
	ErrInvalidInterval = errors.New("gaussquad: invalid integration interval or nil integrand")
	// ErrQRNonConvergence indicates symmetric tridiagonal QR exceeded iteration limits.
	ErrQRNonConvergence = errors.New("gaussquad: Golub-Welsch symmetric tridiagonal QR did not converge")
	// ErrNonFiniteIntegrand indicates the integrand callback returned NaN or +-Inf at an evaluation point.
	ErrNonFiniteIntegrand = errors.New("gaussquad: integrand returned non-finite (NaN or Inf) value")
)

// Family identifies a classical orthogonal polynomial weight family.
type Family string

const (
	FamilyLegendre   Family = "legendre"   // [-1, 1], w(x) = 1
	FamilyChebyshev1 Family = "chebyshev1" // (-1, 1), w(x) = (1 - x^2)^(-1/2)
	FamilyChebyshev2 Family = "chebyshev2" // [-1, 1], w(x) = sqrt(1 - x^2)
	FamilyLaguerre   Family = "laguerre"   // [0, +inf), w(x) = x^alpha * exp(-x), alpha > -1
	FamilyHermite    Family = "hermite"    // (-inf, +inf), w(x) = exp(-x^2)
	FamilyJacobi     Family = "jacobi"     // (-1, 1), w(x) = (1 - x)^alpha * (1 + x)^beta, alpha, beta > -1
)

// RuleSpec configures a Golub-Welsch Gaussian quadrature rule.
type RuleSpec struct {
	Family Family  `json:"family"`
	OrderN int     `json:"order_n"`
	Alpha  float64 `json:"alpha,omitempty"` // used by Laguerre (default 0) and Jacobi
	Beta   float64 `json:"beta,omitempty"`  // used by Jacobi
}

// QuadratureRule holds the Golub-Welsch nodes, positive weights, Jacobi recurrence coefficients,
// and formal polynomial exactness & orthonormality Gram certificates.
type QuadratureRule struct {
	Family                               Family    `json:"family"`
	OrderN                               int       `json:"order_n"`
	Alpha                                float64   `json:"alpha"`
	Beta                                 float64   `json:"beta"`
	ZeroMomentMu0                        float64   `json:"zero_moment_mu0"`
	JacobiDiag                           []float64 `json:"jacobi_diag"`
	JacobiSubDiag                        []float64 `json:"jacobi_sub_diag"`
	Nodes                                []float64 `json:"nodes"`
	Weights                              []float64 `json:"weights"`
	WeightSumError                       float64   `json:"weight_sum_error"`
	GramIdentityFrobeniusError           float64   `json:"gram_identity_frobenius_error"`
	Degree2NMinus1AbsError               float64   `json:"degree_2n_minus_1_abs_error"`
	Degree2NSharpnessDefect              float64   `json:"degree_2n_sharpness_defect"`
	PositiveWeightsAndSortedNodesVerified bool     `json:"positive_weights_and_sorted_nodes_verified"`
	ExactPolynomialDegree2NMinus1Verified bool     `json:"exact_polynomial_degree_2n_minus_1_verified"`
	OrthogonalityGramIdentityVerified     bool     `json:"orthogonality_gram_identity_verified"`
}

// AdaptiveOptions configures embedded G7-K15 priority-queue adaptive quadrature on [a, b].
type AdaptiveOptions struct {
	AbsTol          float64 `json:"abs_tol,omitempty"`
	RelTol          float64 `json:"rel_tol,omitempty"`
	MaxSubintervals int     `json:"max_subintervals,omitempty"`
}

// AdaptiveResult reports the G7-K15 integral estimate, error bound, evaluation count, and convergence flags.
type AdaptiveResult struct {
	Name                             string  `json:"name,omitempty"`
	DomainA                          float64 `json:"domain_a"`
	DomainB                          float64 `json:"domain_b"`
	Integral                         float64 `json:"integral"`
	EstimatedError                   float64 `json:"estimated_error"`
	ExactReference                   float64 `json:"exact_reference,omitempty"`
	ActualAbsError                   float64 `json:"actual_abs_error,omitempty"`
	SubintervalsUsed                 int     `json:"subintervals_used"`
	FunctionEvaluations              int     `json:"function_evaluations"`
	SmallestSubintervalWidth         float64 `json:"smallest_subinterval_width"`
	KronrodAdaptiveToleranceVerified bool    `json:"kronrod_adaptive_tolerance_verified"`
}

// OrthogonalFamiliesBenchmarkReport summarizes Golub-Welsch verification across all 6 classical families.
type OrthogonalFamiliesBenchmarkReport struct {
	Rules                                 []QuadratureRule `json:"rules"`
	LegendreExpIntegralAbsError           float64          `json:"legendre_exp_integral_abs_error"`
	HermiteGaussianCosIntegralAbsError    float64          `json:"hermite_gaussian_cos_integral_abs_error"`
	LaguerreDecayIntegralAbsError         float64          `json:"laguerre_decay_integral_abs_error"`
	PositiveWeightsAndSortedNodesVerified bool             `json:"positive_weights_and_sorted_nodes_verified"`
	ExactPolynomialDegree2NMinus1Verified bool             `json:"exact_polynomial_degree_2n_minus_1_verified"`
	OrthogonalityGramIdentityVerified     bool             `json:"orthogonality_gram_identity_verified"`
}

// AdaptiveBenchmarkReport summarizes embedded G7-K15 adaptive integration on cusps, spikes, and oscillations.
type AdaptiveBenchmarkReport struct {
	Cases                                 []AdaptiveResult `json:"cases"`
	G7K15Degree23ExactError               float64          `json:"g7_k15_degree_23_exact_error"`
	PositiveWeightsAndSortedNodesVerified bool             `json:"positive_weights_and_sorted_nodes_verified"`
	ExactPolynomialDegree2NMinus1Verified bool             `json:"exact_polynomial_degree_2n_minus_1_verified"`
	KronrodAdaptiveToleranceVerified      bool             `json:"kronrod_adaptive_tolerance_verified"`
}

// QUADPACK 15-point Gauss-Kronrod (G7-K15) abscissae and weights on [-1, 1] (non-negative half [0, 1]).
var (
	gk15X = [8]float64{
		0.991455371120812639206854697526329,
		0.949107912342758524526189684047851, // G7
		0.864864423359769072789712788640926,
		0.741531185599394439863864773280788, // G7
		0.586087235467691130294144838258730,
		0.405845151377397166906606412076961, // G7
		0.207784955007898467600689403773245,
		0.000000000000000000000000000000000, // G7
	}
	gk15WK = [8]float64{
		0.022935322010529224963732008058970,
		0.063092092629978553290700663189204,
		0.104790010322250183839876322541518,
		0.140653259715525918745189590510238,
		0.169004726639267902826583426598550,
		0.190350578064785409913256402421014,
		0.204432940075298892414161999234649,
		0.209482141084727828012999174891714,
	}
	gk15WG = [4]float64{
		0.129484966168869693270611432679082, // at gk15X[1]
		0.279705391489276667901467771423780, // at gk15X[3]
		0.381830050505118944950369775488975, // at gk15X[5]
		0.417959183673469387755102040816327, // at gk15X[7] == 0
	}
)

// BuildGolubWelschRule constructs the n-point Gaussian quadrature rule for spec via
// the symmetric tridiagonal Jacobi recurrence matrix and Golub-Welsch implicit Wilkinson-shift QR.
func BuildGolubWelschRule(spec RuleSpec) (QuadratureRule, error) {
	n := spec.OrderN
	if n < 1 || n > 256 {
		return QuadratureRule{}, ErrInvalidOrder
	}
	fam := Family(strings.ToLower(strings.TrimSpace(string(spec.Family))))
	if fam == "" {
		fam = FamilyLegendre
	}

	// Build recurrence up to index n (diagonal 0..n, off-diagonal 1..n) so we can evaluate p_n(x) too!
	diagExt, subExt, mu0, lo, hi, err := jacobiRecurrenceCoefficients(fam, n+1, spec.Alpha, spec.Beta)
	if err != nil {
		return QuadratureRule{}, err
	}

	d := append([]float64(nil), diagExt[:n]...)
	e := make([]float64, n)
	if n > 1 {
		copy(e[:n-1], subExt[:n-1])
	}

	eigVals, firstRowZ, err := symmetricTridiagonalGolubWelschQR(d, e)
	if err != nil {
		return QuadratureRule{}, err
	}

	type nw struct {
		x float64
		w float64
	}
	pairs := make([]nw, n)
	for i := 0; i < n; i++ {
		pairs[i] = nw{
			x: eigVals[i],
			w: mu0 * firstRowZ[i] * firstRowZ[i],
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].x < pairs[j].x })

	nodes := make([]float64, n)
	weights := make([]float64, n)
	var wSum float64
	posAndSorted := true
	for i, p := range pairs {
		nodes[i] = p.x
		weights[i] = p.w
		wSum += p.w
		if !(p.w > 0) || p.x <= lo || p.x >= hi {
			posAndSorted = false
		}
		if i > 0 && !(nodes[i] > nodes[i-1]) {
			posAndSorted = false
		}
	}
	wSumErr := math.Abs(wSum - mu0)

	// Evaluate orthonormal polynomials p_0(x_i) .. p_n(x_i) via the 3-term recurrence:
	//   p_0(x) = 1 / sqrt(mu0)
	//   b_{k+1} * p_{k+1}(x) = (x - a_k)*p_k(x) - b_k*p_{k-1}(x)
	polyAtNode := make([][]float64, n) // [i][k] for k = 0..n
	invRootMu0 := 1.0 / math.Sqrt(mu0)
	for i, xi := range nodes {
		vals := make([]float64, n+1)
		vals[0] = invRootMu0
		if n >= 1 {
			vals[1] = (xi - diagExt[0]) * vals[0] / subExt[0]
		}
		for k := 1; k < n; k++ {
			vals[k+1] = ((xi-diagExt[k])*vals[k] - subExt[k-1]*vals[k-1]) / subExt[k]
		}
		polyAtNode[i] = vals
	}

	// Gram identity G_{j,k} = sum_i w_i * p_j(x_i) * p_k(x_i) == delta_{j,k} for 0 <= j,k < n.
	var gramErrSq float64
	for j := 0; j < n; j++ {
		for k := 0; k < n; k++ {
			var s float64
			for i := 0; i < n; i++ {
				s += weights[i] * polyAtNode[i][j] * polyAtNode[i][k]
			}
			if j == k {
				s -= 1.0
			}
			gramErrSq += s * s
		}
	}
	gramErr := math.Sqrt(gramErrSq)

	// Exact polynomial of degree 2n - 1:
	//   Q_{2n-1}(x) = 2.5*p_0(x)^2 - 1.3*p_{n-1}(x)^2 + 1.7*p_{n-1}(x)*p_n(x)
	// For n == 1, p_{n-1} == p_0 so exact integral = (2.5 - 1.3)*1 = 1.2; for n >= 2, exact integral = 2.5 - 1.3 = 1.2!
	const exactDeg2NMinus1Integral = 1.2
	var quadDeg2NMinus1, quadPnSq float64
	for i := 0; i < n; i++ {
		p0 := polyAtNode[i][0]
		pnm1 := polyAtNode[i][n-1]
		pn := polyAtNode[i][n]
		qVal := 2.5*p0*p0 - 1.3*pnm1*pnm1 + 1.7*pnm1*pn
		quadDeg2NMinus1 += weights[i] * qVal
		quadPnSq += weights[i] * pn * pn
	}
	degErr := math.Abs(quadDeg2NMinus1 - exactDeg2NMinus1Integral)
	// Sharpness at degree 2n: integral of p_n(x)^2 * w(x) dx == 1, while n-point rule evaluates at roots of p_n so sum == 0 (defect == 1)!
	sharpDefect := math.Abs(1.0 - quadPnSq)

	var subCopy []float64
	if n > 1 {
		subCopy = append([]float64(nil), subExt[:n-1]...)
	}

	return QuadratureRule{
		Family:                                fam,
		OrderN:                                n,
		Alpha:                                 spec.Alpha,
		Beta:                                  spec.Beta,
		ZeroMomentMu0:                         mu0,
		JacobiDiag:                            append([]float64(nil), diagExt[:n]...),
		JacobiSubDiag:                         subCopy,
		Nodes:                                 nodes,
		Weights:                               weights,
		WeightSumError:                        wSumErr,
		GramIdentityFrobeniusError:            gramErr,
		Degree2NMinus1AbsError:                degErr,
		Degree2NSharpnessDefect:               sharpDefect,
		PositiveWeightsAndSortedNodesVerified: posAndSorted && wSumErr <= 1e-12*(1.0+mu0),
		ExactPolynomialDegree2NMinus1Verified: degErr <= 1e-11 && math.Abs(sharpDefect-1.0) <= 1e-11,
		OrthogonalityGramIdentityVerified:     gramErr <= 1e-11*float64(n),
	}, nil
}

// IntegrateOnInterval evaluates an n-point Gauss-Legendre rule mapped affinely from [-1, 1] to [a, b].
func IntegrateOnInterval(fn func(float64) float64, a, b float64, orderN int) (float64, error) {
	if fn == nil || math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return 0, ErrInvalidInterval
	}
	rule, err := BuildGolubWelschRule(RuleSpec{Family: FamilyLegendre, OrderN: orderN})
	if err != nil {
		return 0, err
	}
	mid := 0.5 * (a + b)
	half := 0.5 * (b - a)
	var sum float64
	for i, xi := range rule.Nodes {
		x := mid + half*xi
		fx := fn(x)
		if math.IsNaN(fx) || math.IsInf(fx, 0) {
			return 0, fmt.Errorf("%w at x=%.17g", ErrNonFiniteIntegrand, x)
		}
		sum += rule.Weights[i] * fx
	}
	return half * sum, nil
}

// IntegrateWithRule evaluates integral_a^b f(x) w(x) dx directly using precomputed weighted rule nodes/weights.
func IntegrateWithRule(rule QuadratureRule, fn func(float64) float64) float64 {
	var sum float64
	for i, xi := range rule.Nodes {
		sum += rule.Weights[i] * fn(xi)
	}
	return sum
}

// IntegrateAdaptiveG7K15 integrates fn(x) over [a, b] using embedded 7-point Gauss / 15-point Kronrod
// quadrature and a max-heap priority queue bisecting the subinterval with the largest error estimate.
func IntegrateAdaptiveG7K15(fn func(float64) float64, a, b float64, opts AdaptiveOptions) (AdaptiveResult, error) {
	if fn == nil || math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return AdaptiveResult{}, ErrInvalidInterval
	}
	if a == b {
		return AdaptiveResult{DomainA: a, DomainB: b, KronrodAdaptiveToleranceVerified: true}, nil
	}
	sign := 1.0
	lo, hi := a, b
	if b < a {
		lo, hi = b, a
		sign = -1.0
	}

	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-11
	}
	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-11
	}
	maxSubs := opts.MaxSubintervals
	if maxSubs <= 0 {
		maxSubs = 1024
	}

	i0, e0, err := evalPanelG7K15(fn, lo, hi)
	if err != nil {
		return AdaptiveResult{}, err
	}
	evals := 15
	pq := &gkHeap{{a: lo, b: hi, val: i0, err: e0}}
	heap.Init(pq)

	totalVal := i0
	totalErr := e0
	minWidth := hi - lo

	for pq.Len() < maxSubs {
		tol := math.Max(absTol, relTol*math.Abs(totalVal))
		if totalErr <= tol {
			break
		}
		worst := heap.Pop(pq).(gkSegment)
		mid := 0.5 * (worst.a + worst.b)
		if mid <= worst.a || mid >= worst.b {
			heap.Push(pq, worst)
			break
		}
		iL, eL, err := evalPanelG7K15(fn, worst.a, mid)
		if err != nil {
			return AdaptiveResult{}, err
		}
		iR, eR, err := evalPanelG7K15(fn, mid, worst.b)
		if err != nil {
			return AdaptiveResult{}, err
		}
		evals += 30

		totalVal = (totalVal - worst.val) + (iL + iR)
		totalErr = (totalErr - worst.err) + (eL + eR)
		if w := mid - worst.a; w < minWidth {
			minWidth = w
		}
		heap.Push(pq, gkSegment{a: worst.a, b: mid, val: iL, err: eL})
		heap.Push(pq, gkSegment{a: mid, b: worst.b, val: iR, err: eR})
	}

	// Re-sum segments in sorted order for clean floating-point accuracy.
	segs := make([]gkSegment, len(*pq))
	copy(segs, *pq)
	sort.Slice(segs, func(i, j int) bool { return segs[i].a < segs[j].a })
	var finalSum, finalErr float64
	for _, s := range segs {
		finalSum += s.val
		finalErr += s.err
	}
	tol := math.Max(absTol, relTol*math.Abs(finalSum))

	return AdaptiveResult{
		DomainA:                          a,
		DomainB:                          b,
		Integral:                         sign * finalSum,
		EstimatedError:                   finalErr,
		SubintervalsUsed:                 len(segs),
		FunctionEvaluations:              evals,
		SmallestSubintervalWidth:         minWidth,
		KronrodAdaptiveToleranceVerified: finalErr <= tol,
	}, nil
}

// ============================================================================
// Built-In Canonical Benchmarks (#299)
// ============================================================================

// BuildGolubWelschOrthogonalFamiliesBenchmark constructs and certifies Golub-Welsch quadrature rules
// across Legendre, Chebyshev Type 1, Chebyshev Type 2, Laguerre, Hermite, and non-symmetric Jacobi.
func BuildGolubWelschOrthogonalFamiliesBenchmark() (OrthogonalFamiliesBenchmarkReport, error) {
	specs := []RuleSpec{
		{Family: FamilyLegendre, OrderN: 12},
		{Family: FamilyChebyshev1, OrderN: 12},
		{Family: FamilyChebyshev2, OrderN: 12},
		{Family: FamilyLaguerre, OrderN: 12, Alpha: 0.0},
		{Family: FamilyHermite, OrderN: 12},
		{Family: FamilyJacobi, OrderN: 12, Alpha: 0.5, Beta: 1.25},
	}

	rules := make([]QuadratureRule, len(specs))
	allPos := true
	allDeg := true
	allGram := true

	for i, sp := range specs {
		r, err := BuildGolubWelschRule(sp)
		if err != nil {
			return OrthogonalFamiliesBenchmarkReport{}, err
		}
		rules[i] = r
		allPos = allPos && r.PositiveWeightsAndSortedNodesVerified
		allDeg = allDeg && r.ExactPolynomialDegree2NMinus1Verified
		allGram = allGram && r.OrthogonalityGramIdentityVerified
	}

	// 1. Legendre: int_{-1}^1 exp(x) dx = e - 1/e
	legExp := IntegrateWithRule(rules[0], math.Exp)
	legErr := math.Abs(legExp - (math.E - 1.0/math.E))

	// 2. Hermite: int_{-inf}^{+inf} cos(x) * exp(-x^2) dx = sqrt(pi) * exp(-1/4)
	hermCos := IntegrateWithRule(rules[4], math.Cos)
	hermErr := math.Abs(hermCos - math.Sqrt(math.Pi)*math.Exp(-0.25))

	// 3. Laguerre: int_0^{+inf} exp(-x) * exp(-x) dx = int_0^{+inf} exp(-2x) dx = 0.5
	lagDecay := IntegrateWithRule(rules[3], math.Exp) // wait: exp(-x)*w(x) uses fn(x)=exp(-x)
	_ = lagDecay
	lagVal := IntegrateWithRule(rules[3], func(x float64) float64 { return math.Exp(-x) })
	lagErr := math.Abs(lagVal - 0.5)

	return OrthogonalFamiliesBenchmarkReport{
		Rules:                                 rules,
		LegendreExpIntegralAbsError:           legErr,
		HermiteGaussianCosIntegralAbsError:    hermErr,
		LaguerreDecayIntegralAbsError:         lagErr,
		PositiveWeightsAndSortedNodesVerified: allPos,
		ExactPolynomialDegree2NMinus1Verified: allDeg,
		OrthogonalityGramIdentityVerified:     allGram,
	}, nil
}

// BuildAdaptiveGaussKronrodOscillatoryCuspsBenchmark certifies embedded G7-K15 adaptive integration
// on algebraic endpoint singularities (sqrt(x)), Lorentzian interior spikes, and rapid oscillations.
func BuildAdaptiveGaussKronrodOscillatoryCuspsBenchmark() (AdaptiveBenchmarkReport, error) {
	// Verify single-panel K15 integrates x^22 + 3*x^23 - 0.5*x^14 on [-1, 1] to machine precision:
	// Exact = 2/23 + 0 - 0.5*(2/15) = 2/23 - 1/15
	iK15, _, err := evalPanelG7K15(func(x float64) float64 {
		x2 := x * x
		x7 := x2 * x2 * x2 * x
		x14 := x7 * x7
		x22 := x14 * x7 * x
		return x22 + 3.0*x22*x - 0.5*x14
	}, -1.0, 1.0)
	if err != nil {
		return AdaptiveBenchmarkReport{}, err
	}
	exactPoly23 := 2.0/23.0 - 1.0/15.0
	deg23Err := math.Abs(iK15 - exactPoly23)

	// Verify G7 nodes inside K15 match Golub-Welsch n=7 Legendre nodes
	g7Rule, err := BuildGolubWelschRule(RuleSpec{Family: FamilyLegendre, OrderN: 7})
	if err != nil {
		return AdaptiveBenchmarkReport{}, err
	}
	g7Match := math.Abs(g7Rule.Nodes[6]-gk15X[1]) < 1e-14 &&
		math.Abs(g7Rule.Nodes[5]-gk15X[3]) < 1e-14 &&
		math.Abs(g7Rule.Nodes[4]-gk15X[5]) < 1e-14 &&
		math.Abs(g7Rule.Nodes[3]-0.0) < 1e-14

	// Case 1: Algebraic endpoint cusp sqrt(x) + high-frequency cos(24*pi*x) + sharp Lorentzian peak
	c1, err := IntegrateAdaptiveG7K15(func(x float64) float64 {
		d := 20.0 * (x - 0.37)
		return math.Sqrt(x) + math.Cos(24.0*math.Pi*x) + 20.0/(1.0+d*d)
	}, 0.0, 1.0, AdaptiveOptions{AbsTol: 1e-10, RelTol: 1e-10, MaxSubintervals: 1024})
	if err != nil {
		return AdaptiveBenchmarkReport{}, err
	}
	c1.Name = "endpoint_cusp_oscillatory_lorentzian"
	c1.ExactReference = 2.0/3.0 + math.Atan(12.6) + math.Atan(7.4)
	c1.ActualAbsError = math.Abs(c1.Integral - c1.ExactReference)

	// Case 2: Rapidly oscillatory damped wave exp(-2x)*sin(30x) on [0, pi]
	c2, err := IntegrateAdaptiveG7K15(func(x float64) float64 {
		return math.Exp(-2.0*x) * math.Sin(30.0*x)
	}, 0.0, math.Pi, AdaptiveOptions{AbsTol: 1e-12, RelTol: 1e-12, MaxSubintervals: 512})
	if err != nil {
		return AdaptiveBenchmarkReport{}, err
	}
	c2.Name = "damped_high_frequency_wave"
	c2.ExactReference = 30.0 * (1.0 - math.Exp(-2.0*math.Pi)) / 904.0
	c2.ActualAbsError = math.Abs(c2.Integral - c2.ExactReference)

	// Case 3: Interior non-differentiable V-cusp |x - 1/3| + exp(x) on [0, 1]
	// int_0^1 |x - 1/3| dx = (1/3)^2 / 2 + (2/3)^2 / 2 = 1/18 + 4/18 = 5/18
	c3, err := IntegrateAdaptiveG7K15(func(x float64) float64 {
		return math.Abs(x-1.0/3.0) + math.Exp(x)
	}, 0.0, 1.0, AdaptiveOptions{AbsTol: 1e-10, RelTol: 1e-10, MaxSubintervals: 1024})
	if err != nil {
		return AdaptiveBenchmarkReport{}, err
	}
	c3.Name = "interior_nonsmooth_vcusp"
	c3.ExactReference = 5.0/18.0 + (math.E - 1.0)
	c3.ActualAbsError = math.Abs(c3.Integral - c3.ExactReference)

	tolOK := c1.KronrodAdaptiveToleranceVerified && c1.ActualAbsError <= 1e-10 &&
		c2.KronrodAdaptiveToleranceVerified && c2.ActualAbsError <= 1e-11 &&
		c3.KronrodAdaptiveToleranceVerified && c3.ActualAbsError <= 1e-10

	return AdaptiveBenchmarkReport{
		Cases:                                 []AdaptiveResult{c1, c2, c3},
		G7K15Degree23ExactError:               deg23Err,
		PositiveWeightsAndSortedNodesVerified: g7Rule.PositiveWeightsAndSortedNodesVerified && g7Match,
		ExactPolynomialDegree2NMinus1Verified: g7Rule.ExactPolynomialDegree2NMinus1Verified && deg23Err <= 1e-14,
		KronrodAdaptiveToleranceVerified:      tolOK,
	}, nil
}

// ============================================================================
// Jacobi Matrix Recurrences & Golub-Welsch Wilkinson-Shift QR (`tql2`)
// ============================================================================

func jacobiRecurrenceCoefficients(fam Family, m int, alpha, beta float64) (diag, sub []float64, mu0, lo, hi float64, err error) {
	diag = make([]float64, m)
	sub = make([]float64, m-1)

	switch fam {
	case FamilyLegendre:
		mu0, lo, hi = 2.0, -1.0, 1.0
		for k := 1; k < m; k++ {
			fk := float64(k)
			sub[k-1] = fk / math.Sqrt(4.0*fk*fk-1.0)
		}
	case FamilyChebyshev1:
		mu0, lo, hi = math.Pi, -1.0, 1.0
		for k := 1; k < m; k++ {
			if k == 1 {
				sub[0] = math.Sqrt(0.5)
			} else {
				sub[k-1] = 0.5
			}
		}
	case FamilyChebyshev2:
		mu0, lo, hi = 0.5*math.Pi, -1.0, 1.0
		for k := 1; k < m; k++ {
			sub[k-1] = 0.5
		}
	case FamilyLaguerre:
		if alpha <= -1.0 {
			return nil, nil, 0, 0, 0, ErrInvalidFamily
		}
		lg, _ := math.Lgamma(alpha + 1.0)
		mu0 = math.Exp(lg)
		lo, hi = 0.0, math.Inf(1)
		for k := 0; k < m; k++ {
			fk := float64(k)
			diag[k] = 2.0*fk + alpha + 1.0
			if k >= 1 {
				sub[k-1] = math.Sqrt(fk * (fk + alpha))
			}
		}
	case FamilyHermite:
		mu0 = math.Sqrt(math.Pi)
		lo, hi = math.Inf(-1), math.Inf(1)
		for k := 1; k < m; k++ {
			sub[k-1] = math.Sqrt(0.5 * float64(k))
		}
	case FamilyJacobi:
		if alpha <= -1.0 || beta <= -1.0 {
			return nil, nil, 0, 0, 0, ErrInvalidFamily
		}
		ab := alpha + beta
		lgA, _ := math.Lgamma(alpha + 1.0)
		lgB, _ := math.Lgamma(beta + 1.0)
		lgAB, _ := math.Lgamma(ab + 2.0)
		mu0 = math.Pow(2.0, ab+1.0) * math.Exp(lgA+lgB-lgAB)
		lo, hi = -1.0, 1.0
		for k := 0; k < m; k++ {
			fk := float64(k)
			if k == 0 {
				diag[0] = (beta - alpha) / (ab + 2.0)
			} else {
				num := beta*beta - alpha*alpha
				if num == 0 {
					diag[k] = 0.0
				} else {
					diag[k] = num / ((2.0*fk + ab) * (2.0*fk + ab + 2.0))
				}
			}
			if k == 1 {
				b1 := 4.0 * (1.0 + alpha) * (1.0 + beta) / ((ab + 2.0) * (ab + 2.0) * (ab + 3.0))
				sub[0] = math.Sqrt(b1)
			} else if k >= 2 {
				twoKAB := 2.0*fk + ab
				bk := 4.0 * fk * (fk + alpha) * (fk + beta) * (fk + ab) / (twoKAB * twoKAB * (twoKAB*twoKAB - 1.0))
				sub[k-1] = math.Sqrt(bk)
			}
		}
	default:
		return nil, nil, 0, 0, 0, fmt.Errorf("%w: %q", ErrInvalidFamily, fam)
	}
	return diag, sub, mu0, lo, hi, nil
}

// symmetricTridiagonalGolubWelschQR computes eigenvalues d[0..n-1] and first-row eigenvector entries z0[0..n-1]
// via Bowdler-Martin-Reinsch-Wilkinson / Golub-Welsch implicit shifted QR (`tql2`).
func symmetricTridiagonalGolubWelschQR(dIn, eIn []float64) ([]float64, []float64, error) {
	n := len(dIn)
	d := append([]float64(nil), dIn...)
	e := append([]float64(nil), eIn...)
	e[n-1] = 0.0

	z0 := make([]float64, n)
	z0[0] = 1.0
	if n == 1 {
		return d, z0, nil
	}

	const eps = 2.220446049250313e-16
	for l := 0; l < n; l++ {
		iter := 0
		for {
			m := l
			for m < n-1 {
				dd := math.Abs(d[m]) + math.Abs(d[m+1])
				if math.Abs(e[m]) <= eps*dd+1e-300 {
					break
				}
				m++
			}
			if m == l {
				break
			}
			iter++
			if iter > 80 {
				return nil, nil, ErrQRNonConvergence
			}

			g := (d[l+1] - d[l]) / (2.0 * e[l])
			r := math.Hypot(g, 1.0)
			if g >= 0 {
				g = d[m] - d[l] + e[l]/(g+r)
			} else {
				g = d[m] - d[l] + e[l]/(g-r)
			}

			s, c, p := 1.0, 1.0, 0.0
			underflowBreak := false
			for i := m - 1; i >= l; i-- {
				f := s * e[i]
				b := c * e[i]
				r = math.Hypot(f, g)
				e[i+1] = r
				if r == 0.0 {
					d[i+1] -= p
					e[m] = 0.0
					underflowBreak = true
					break
				}
				s = f / r
				c = g / r
				g = d[i+1] - p
				r = (d[i]-g)*s + 2.0*c*b
				p = s * r
				d[i+1] = g + p
				g = c*r - b

				fZ := z0[i+1]
				z0[i+1] = s*z0[i] + c*fZ
				z0[i] = c*z0[i] - s*fZ
			}
			if !underflowBreak {
				d[l] -= p
				e[l] = g
				e[m] = 0.0
			}
		}
	}
	return d, z0, nil
}

// ============================================================================
// Embedded G7-K15 Panel Evaluator & Max-Heap Priority Queue
// ============================================================================

func evalPanelG7K15(fn func(float64) float64, a, b float64) (iK15, errEst float64, err error) {
	center := 0.5 * (a + b)
	half := 0.5 * (b - a)

	fc := fn(center)
	if math.IsNaN(fc) || math.IsInf(fc, 0) {
		return 0, 0, fmt.Errorf("%w at x=%.17g", ErrNonFiniteIntegrand, center)
	}
	resK := gk15WK[7] * fc
	resG := gk15WG[3] * fc

	for j := 0; j < 7; j++ {
		dx := half * gk15X[j]
		xL := center - dx
		fL := fn(xL)
		if math.IsNaN(fL) || math.IsInf(fL, 0) {
			return 0, 0, fmt.Errorf("%w at x=%.17g", ErrNonFiniteIntegrand, xL)
		}
		xR := center + dx
		fR := fn(xR)
		if math.IsNaN(fR) || math.IsInf(fR, 0) {
			return 0, 0, fmt.Errorf("%w at x=%.17g", ErrNonFiniteIntegrand, xR)
		}
		fSum := fL + fR
		resK += gk15WK[j] * fSum
		if j%2 == 1 {
			resG += gk15WG[j/2] * fSum
		}
	}
	iK15 = half * resK
	iG7 := half * resG
	if math.IsNaN(iK15) || math.IsInf(iK15, 0) || math.IsNaN(iG7) || math.IsInf(iG7, 0) {
		return 0, 0, ErrNonFiniteIntegrand
	}
	return iK15, math.Abs(iK15 - iG7), nil
}

type gkSegment struct {
	a, b float64
	val  float64
	err  float64
}

type gkHeap []gkSegment

func (h gkHeap) Len() int           { return len(h) }
func (h gkHeap) Less(i, j int) bool { return h[i].err > h[j].err }
func (h gkHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *gkHeap) Push(x any)        { *h = append(*h, x.(gkSegment)) }
func (h *gkHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}
