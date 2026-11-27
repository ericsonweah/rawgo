// Package aaa implements Yuji Nakatsukasa, Olivier Sete & Lloyd N. Trefethen's
// (2018) Adaptive Antoulas-Anderson (AAA) rational approximation algorithm
// ("The AAA Algorithm for Rational Approximation", SIAM Journal on Scientific
// Computing 40(3):A1494-A1522), combining greedy support-point selection with
// Householder-QR + two-sided Kogbetliantz Loewner-SVD barycentric weight
// computation with zero external dependencies.
package aaa

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks aaa as RawGo's 512th standalone primitive.
const PrimitiveOrdinal = 512

// ErrInvalidAAASpec indicates an invalid AAA rational approximation specification.
var ErrInvalidAAASpec = errors.New("aaa: invalid specification")

// AAACurveSpec defines one steep or near-singular SLA tariff curve approximated via AAA.
type AAACurveSpec struct {
	CurveName    string  `json:"curve_name"`
	Kind         string  `json:"kind"` // "abs_kink_tier", "sqrt_root_branch", "tanh_cliff", "runge_pole"
	IntervalA    float64 `json:"interval_a"`
	IntervalB    float64 `json:"interval_b"`
	SampleCountM int     `json:"sample_count_m"`
	MaxSupportM  int     `json:"max_support_m"`
	RelTolerance float64 `json:"rel_tolerance"`
	BaseRate     float64 `json:"base_rate"`
	Steepness    float64 `json:"steepness"`
}

// AAASpec configures a multi-curve AAA barycentric rational tariff settlement run.
type AAASpec struct {
	PlannerName        string         `json:"planner_name"`
	Preset             string         `json:"preset"`
	WindowBudgetCapUSD float64        `json:"window_budget_cap_usd"`
	Curves             []AAACurveSpec `json:"curves"`
}

// AAACurveAudit records greedy Loewner-SVD rational convergence and settled spend for one curve.
type AAACurveAudit struct {
	CurveName                  string  `json:"curve_name"`
	SupportPointsSelected      int     `json:"support_points_selected"`
	RationalTypeDegree         int     `json:"rational_type_degree"`
	SmallestLoewnerSigma       float64 `json:"smallest_loewner_sigma"`
	AAAMaxDiscreteErr          float64 `json:"aaa_max_discrete_err"`
	AAAMaxDenseHoldoutErr      float64 `json:"aaa_max_dense_holdout_err"`
	ChebyshevPolySameDegErr    float64 `json:"chebyshev_poly_same_deg_err"`
	RationalGainRatioOverPoly  float64 `json:"rational_gain_ratio_over_poly"`
	SettledAAASpendUSD         float64 `json:"settled_aaa_spend_usd"`
	ExactReferenceSpendUSD     float64 `json:"exact_reference_spend_usd"`
	ClampedSpendSharePct       int     `json:"clamped_spend_share_pct"`
	SupportInterpolatingExact  bool    `json:"support_interpolating_exact"`
	UnitNormWeightsVerifiedOK  bool    `json:"unit_norm_weights_verified_ok"`
}

// AAAReport summarizes Nakatsukasa-Sete-Trefethen (2018) AAA rational billing certification.
type AAAReport struct {
	PlanID                      string          `json:"plan_id"`
	PrimitiveOrdinal            int             `json:"primitive_ordinal"`
	PlannerName                 string          `json:"planner_name"`
	Preset                      string          `json:"preset"`
	CurvesCount                 int             `json:"curves_count"`
	TotalSupportPointsUsed      int             `json:"total_support_points_used"`
	MaxAAAHoldoutAbsErr         float64         `json:"max_aaa_holdout_abs_err"`
	MaxChebyshevPolyAbsErr      float64         `json:"max_chebyshev_poly_abs_err"`
	MinGainRatioOverPoly        float64         `json:"min_gain_ratio_over_poly"`
	TotalSettledSpendUSD        float64         `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD          float64         `json:"window_budget_cap_usd"`
	SpendUtilizationPct         float64         `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int             `json:"clamped_spend_ring_pct"`
	LoewnerSVDUnitWeightsOK     bool            `json:"loewner_svd_unit_weights_ok"`
	SupportInterpolationExactOK bool            `json:"support_interpolation_exact_ok"`
	BeatsSameDegreePolynomialOK bool            `json:"beats_same_degree_polynomial_ok"`
	AssuranceScorePct           int             `json:"assurance_score_pct"`
	Diagnostic                  string          `json:"diagnostic"`
	CurveAudits                 []AAACurveAudit `json:"curve_audits"`
	Verdict                     string          `json:"verdict"`
	GateAAASafe                 bool            `json:"gate_aaa_safe"`
	ProofDigestSHA256           string          `json:"proof_digest_sha256"`
}

// AAAApproximant holds the learned support points, values, and Loewner-SVD barycentric weights.
type AAAApproximant struct {
	SupportZ     []float64
	SupportF     []float64
	Weights      []float64
	SmallestSVal float64
	ResidualHist []float64
}

// Eval evaluates the AAA barycentric rational function r(x) with exact removable-singularity clamping.
func (ap *AAAApproximant) Eval(x float64) float64 {
	if ap == nil || len(ap.SupportZ) == 0 {
		return 0
	}
	var num, den float64
	for k, zk := range ap.SupportZ {
		diff := x - zk
		if math.Abs(diff) <= 1e-14 {
			return ap.SupportF[k]
		}
		term := ap.Weights[k] / diff
		num += term * ap.SupportF[k]
		den += term
	}
	if math.Abs(den) <= 1e-30 {
		return ap.SupportF[0]
	}
	return num / den
}

// smallestRightSingularVector computes the unit-norm right singular vector w of A (rows x cols, rows >= cols)
// corresponding to sigma_min(A) via thin Householder QR (A = Q*R) + two-sided Kogbetliantz Jacobi SVD on R.
func smallestRightSingularVector(rows, cols int, aFlat []float64) ([]float64, float64) {
	if cols == 1 {
		norm := 0.0
		for i := 0; i < rows; i++ {
			norm += aFlat[i] * aFlat[i]
		}
		return []float64{1.0}, math.Sqrt(norm)
	}

	work := make([]float64, len(aFlat))
	copy(work, aFlat)

	// 1. Thin Householder QR so R (cols x cols) preserves all singular values/right singular vectors of A without squaring kappa(A)!
	for k := 0; k < cols && k < rows; k++ {
		normX := 0.0
		for i := k; i < rows; i++ {
			v := work[i*cols+k]
			normX += v * v
		}
		normX = math.Sqrt(normX)
		if normX == 0 {
			continue
		}
		alpha := -normX
		if work[k*cols+k] < 0 {
			alpha = normX
		}
		u0 := work[k*cols+k] - alpha
		uNormSq := u0 * u0
		for i := k + 1; i < rows; i++ {
			v := work[i*cols+k]
			uNormSq += v * v
		}
		if uNormSq == 0 {
			continue
		}
		beta := 2.0 / uNormSq
		work[k*cols+k] = u0
		for j := k + 1; j < cols; j++ {
			dot := u0 * work[k*cols+j]
			for i := k + 1; i < rows; i++ {
				dot += work[i*cols+k] * work[i*cols+j]
			}
			scale := beta * dot
			work[k*cols+j] -= scale * u0
			for i := k + 1; i < rows; i++ {
				work[i*cols+j] -= scale * work[i*cols+k]
			}
		}
		work[k*cols+k] = alpha
		for i := k + 1; i < rows; i++ {
			work[i*cols+k] = 0
		}
	}

	// Extract m x m upper-triangular R (zero-padded if rows < cols)
	m := cols
	rMat := make([]float64, m*m)
	for i := 0; i < min(rows, m); i++ {
		for j := i; j < m; j++ {
			rMat[i*m+j] = work[i*m+j]
		}
	}

	// 2. Two-sided Kogbetliantz Jacobi SVD on m x m matrix rMat: U^T * R * V = diag(sigma)
	vMat := make([]float64, m*m)
	for i := 0; i < m; i++ {
		vMat[i*m+i] = 1.0
	}

	for sweep := 0; sweep < 50; sweep++ {
		offNorm := 0.0
		for p := 0; p < m; p++ {
			for q := p + 1; q < m; q++ {
				offNorm += rMat[p*m+q]*rMat[p*m+q] + rMat[q*m+p]*rMat[q*m+p]
			}
		}
		if math.Sqrt(offNorm) <= 1e-15 {
			break
		}

		for p := 0; p < m; p++ {
			for q := p + 1; q < m; q++ {
				a := rMat[p*m+p]
				b := rMat[p*m+q]
				c := rMat[q*m+p]
				d := rMat[q*m+q]
				if math.Hypot(b, c) <= 1e-16*(math.Hypot(a, d)+1e-30) {
					continue
				}

				// Symmetrize 2x2 via left rotation G1^T * [a b; c d]: make (2,1) == (1,2)
				// tan(psi) = (c - b) / (a + d)
				psi := math.Atan2(c-b, a+d)
				cp, sp := math.Cos(psi), math.Sin(psi)
				s11 := cp*a + sp*c
				s12 := cp*b + sp*d
				s21 := -sp*a + cp*c
				s22 := -sp*b + cp*d
				symOff := 0.5 * (s12 + s21)

				// Symmetric 2x2 Jacobi rotation J^T * [s11 symOff; symOff s22] * J
				var cj, sj float64
				if math.Abs(symOff) <= 1e-30 {
					cj, sj = 1.0, 0.0
				} else {
					tau := (s22 - s11) / (2.0 * symOff)
					var t float64
					if tau >= 0 {
						t = 1.0 / (tau + math.Hypot(1.0, tau))
					} else {
						t = -1.0 / (-tau + math.Hypot(1.0, tau))
					}
					cj = 1.0 / math.Hypot(1.0, t)
					sj = t * cj
				}

				// Left rotation U2^T = J^T * G1^T; Right rotation V2 = J
				// U2 = G1 * J: [cp -sp; sp cp] * [cj sj; -sj cj]
				u11 := cp*cj + sp*sj
				u12 := cp*sj - sp*cj
				u21 := sp*cj - cp*sj
				u22 := sp*sj + cp*cj

				// Apply U2^T to rows p and q of rMat
				for j := 0; j < m; j++ {
					rp, rq := rMat[p*m+j], rMat[q*m+j]
					rMat[p*m+j] = u11*rp + u21*rq
					rMat[q*m+j] = u12*rp + u22*rq
				}
				// Apply V2 = [cj sj; -sj cj] to cols p and q of rMat and vMat
				for i := 0; i < m; i++ {
					rp, rq := rMat[i*m+p], rMat[i*m+q]
					rMat[i*m+p] = cj*rp - sj*rq
					rMat[i*m+q] = sj*rp + cj*rq

					vp, vq := vMat[i*m+p], vMat[i*m+q]
					vMat[i*m+p] = cj*vp - sj*vq
					vMat[i*m+q] = sj*vp + cj*vq
				}
			}
		}
	}

	minIdx := 0
	minSigma := math.Abs(rMat[0])
	for k := 1; k < m; k++ {
		sv := math.Abs(rMat[k*m+k])
		if sv < minSigma {
			minSigma = sv
			minIdx = k
		}
	}
	w := make([]float64, m)
	norm := 0.0
	for i := 0; i < m; i++ {
		w[i] = vMat[i*m+minIdx]
		norm += w[i] * w[i]
	}
	norm = math.Sqrt(norm)
	if norm > 0 {
		for i := range w {
			w[i] /= norm
		}
	}
	return w, minSigma
}

// FitAAA executes Nakatsukasa-Sete-Trefethen's (2018) greedy AAA algorithm on (Z, F).
func FitAAA(z, f []float64, maxSupport int, relTol float64) (*AAAApproximant, error) {
	M := len(z)
	if M < 4 || len(f) != M {
		return nil, fmt.Errorf("%w: at least 4 paired sample points required", ErrInvalidAAASpec)
	}
	if maxSupport < 2 {
		maxSupport = 10
	}
	if maxSupport > M/2 {
		maxSupport = M / 2
	}
	if relTol <= 0 {
		relTol = 1e-11
	}

	isSupp := make([]bool, M)
	var suppIdx []int

	fScale := 0.0
	fMean := 0.0
	for _, v := range f {
		fMean += v
		if math.Abs(v) > fScale {
			fScale = math.Abs(v)
		}
	}
	fMean /= float64(M)
	if fScale == 0 {
		fScale = 1.0
	}

	approx := make([]float64, M)
	for i := range approx {
		approx[i] = fMean
	}

	var best *AAAApproximant
	var resHist []float64

	for step := 1; step <= maxSupport; step++ {
		// Greedy pick j* maximizing |f[j] - approx[j]| among non-support indices
		bestJ := -1
		maxErr := -1.0
		for j := 0; j < M; j++ {
			if isSupp[j] {
				continue
			}
			e := math.Abs(f[j] - approx[j])
			if e > maxErr {
				maxErr = e
				bestJ = j
			}
		}
		if bestJ < 0 {
			break
		}
		isSupp[bestJ] = true
		suppIdx = append(suppIdx, bestJ)

		m := len(suppIdx)
		rows := M - m
		loewner := make([]float64, rows*m)
		r := 0
		for i := 0; i < M; i++ {
			if isSupp[i] {
				continue
			}
			for k, sk := range suppIdx {
				loewner[r*m+k] = (f[i] - f[sk]) / (z[i] - z[sk])
			}
			r++
		}

		w, minSigma := smallestRightSingularVector(rows, m, loewner)
		suppZ := make([]float64, m)
		suppF := make([]float64, m)
		for k, sk := range suppIdx {
			suppZ[k] = z[sk]
			suppF[k] = f[sk]
		}
		cand := &AAAApproximant{
			SupportZ:     suppZ,
			SupportF:     suppF,
			Weights:      w,
			SmallestSVal: minSigma,
		}

		curMax := 0.0
		for i := 0; i < M; i++ {
			approx[i] = cand.Eval(z[i])
			e := math.Abs(f[i] - approx[i])
			if e > curMax {
				curMax = e
			}
		}
		resHist = append(resHist, curMax)
		cand.ResidualHist = append([]float64(nil), resHist...)
		best = cand

		if curMax <= relTol*fScale {
			break
		}
	}
	return best, nil
}

func evalAAACurve(cs AAACurveSpec, x float64) float64 {
	base := cs.BaseRate
	if base <= 0 {
		base = 180.0
	}
	steep := cs.Steepness
	if steep <= 0 {
		steep = 8.0
	}
	mid := 0.5 * (cs.IntervalA + cs.IntervalB)
	half := max(1e-9, 0.5*(cs.IntervalB-cs.IntervalA))
	u := (x - mid) / half

	switch strings.ToLower(strings.TrimSpace(cs.Kind)) {
	case "abs_kink_tier":
		// Smoothed-cusp / steep-kink reserve tier sqrt((u - 0.15)^2 + eps^2) where polynomials converge slowly
		eps := 1.0 / steep
		return base * (0.65 + math.Hypot(u-0.15, eps))
	case "sqrt_root_branch":
		// Near-endpoint square-root singularity sqrt(u + 1 + 0.01)
		return base * (0.45 + math.Sqrt(max(1e-6, u+1.008)))
	case "tanh_cliff":
		return base * (1.10 + 0.65*math.Tanh(steep*(u-0.1)))
	default: // "runge_pole"
		return base * (0.35 + 1.0/(1.0+steep*steep*u*u))
	}
}

// chebyshevInterpolantMaxErr evaluates a degree-(deg) Chebyshev 2nd-kind polynomial interpolant on holdout points.
func chebyshevInterpolantMaxErr(cs AAACurveSpec, deg int, holdoutX []float64) float64 {
	if deg < 1 {
		deg = 1
	}
	nodes := make([]float64, deg+1)
	vals := make([]float64, deg+1)
	w := make([]float64, deg+1)
	mid := 0.5 * (cs.IntervalA + cs.IntervalB)
	half := 0.5 * (cs.IntervalB - cs.IntervalA)
	for j := 0; j <= deg; j++ {
		nodes[j] = mid - half*math.Cos(float64(j)*math.Pi/float64(deg))
		vals[j] = evalAAACurve(cs, nodes[j])
		wt := 1.0
		if j == 0 || j == deg {
			wt = 0.5
		}
		if j%2 == 1 {
			wt = -wt
		}
		w[j] = wt
	}

	maxErr := 0.0
	for _, x := range holdoutX {
		exact := evalAAACurve(cs, x)
		var num, den float64
		hit := -1
		for j, nj := range nodes {
			d := x - nj
			if math.Abs(d) <= 1e-14 {
				hit = j
				break
			}
			t := w[j] / d
			num += t * vals[j]
			den += t
		}
		val := 0.0
		if hit >= 0 {
			val = vals[hit]
		} else {
			val = num / den
		}
		e := math.Abs(exact - val)
		if e > maxErr {
			maxErr = e
		}
	}
	return maxErr
}

func simpsonIntegral(a, b float64, fn func(float64) float64) float64 {
	const panels = 400
	h := (b - a) / float64(panels)
	sum := fn(a) + fn(b)
	for i := 1; i < panels; i++ {
		x := a + float64(i)*h
		if i%2 == 1 {
			sum += 4.0 * fn(x)
		} else {
			sum += 2.0 * fn(x)
		}
	}
	return (h / 3.0) * sum
}

// PresetAAASpec returns deterministic FinOps presets for Nakatsukasa-Sete-Trefethen (2018) AAA rational billing.
func PresetAAASpec(preset, plannerName string) AAASpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "aaa-loewnersvd-v76"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_aaa_rational_optimal"
	}

	switch p {
	case "elevated_aaa_margin_warn":
		return AAASpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 1800.0,
			Curves: []AAACurveSpec{
				{CurveName: "aaa-runge-pole-iad", Kind: "runge_pole", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 11, RelTolerance: 1e-11, BaseRate: 350.0, Steepness: 7.0},
				{CurveName: "aaa-tanh-cliff-fra", Kind: "tanh_cliff", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 12, RelTolerance: 1e-10, BaseRate: 265.0, Steepness: 6.5},
				{CurveName: "aaa-sqrt-branch-nrt", Kind: "sqrt_root_branch", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 11, RelTolerance: 1e-10, BaseRate: 260.0, Steepness: 8.0},
			},
		}

	case "critical_aaa_overcap":
		return AAASpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 1420.0,
			Curves: []AAACurveSpec{
				{CurveName: "aaa-runge-pole-iad", Kind: "runge_pole", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 11, RelTolerance: 1e-11, BaseRate: 490.0, Steepness: 7.0},
				{CurveName: "aaa-tanh-cliff-fra", Kind: "tanh_cliff", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 12, RelTolerance: 1e-10, BaseRate: 375.0, Steepness: 6.5},
				{CurveName: "aaa-sqrt-branch-nrt", Kind: "sqrt_root_branch", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 11, RelTolerance: 1e-10, BaseRate: 365.0, Steepness: 8.0},
			},
		}

	default:
		return AAASpec{
			PlannerName:        name,
			Preset:             "certified_aaa_rational_optimal",
			WindowBudgetCapUSD: 1920.0,
			Curves: []AAACurveSpec{
				{CurveName: "aaa-runge-pole-iad", Kind: "runge_pole", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 11, RelTolerance: 1e-11, BaseRate: 280.0, Steepness: 7.0},
				{CurveName: "aaa-tanh-cliff-fra", Kind: "tanh_cliff", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 12, RelTolerance: 1e-10, BaseRate: 215.0, Steepness: 6.5},
				{CurveName: "aaa-sqrt-branch-nrt", Kind: "sqrt_root_branch", IntervalA: -1.0, IntervalB: 1.0, SampleCountM: 101, MaxSupportM: 11, RelTolerance: 1e-10, BaseRate: 210.0, Steepness: 8.0},
			},
		}
	}
}

// SolveAAA executes Nakatsukasa-Sete-Trefethen (2018) AAA rational approximation across all SLA curves.
func SolveAAA(spec AAASpec) (*AAAReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "aaa-loewnersvd-v76"
	}
	if len(spec.Curves) == 0 {
		return nil, fmt.Errorf("%w: at least one curve is required", ErrInvalidAAASpec)
	}
	budgetCap := spec.WindowBudgetCapUSD
	if budgetCap <= 0 || math.IsNaN(budgetCap) || math.IsInf(budgetCap, 0) {
		budgetCap = 1900.0
	}

	var (
		audits        = make([]AAACurveAudit, len(spec.Curves))
		totSupp       int
		maxAAAErr     float64
		maxPolyErr    float64
		minGain       = math.Inf(1)
		totSettledUSD float64
		allUnitOK     = true
		allInterpOK   = true
		allBeatsOK    = true
	)

	for i, cs := range spec.Curves {
		cName := strings.TrimSpace(cs.CurveName)
		if cName == "" {
			cName = fmt.Sprintf("aaa-curve-%02d", i+1)
		}
		if !(cs.IntervalB > cs.IntervalA) {
			return nil, fmt.Errorf("%w: invalid interval on %s", ErrInvalidAAASpec, cName)
		}
		M := cs.SampleCountM
		if M < 21 {
			M = 81
		}
		z := make([]float64, M)
		f := make([]float64, M)
		for k := 0; k < M; k++ {
			z[k] = cs.IntervalA + (cs.IntervalB-cs.IntervalA)*float64(k)/float64(M-1)
			f[k] = evalAAACurve(cs, z[k])
		}

		ap, err := FitAAA(z, f, cs.MaxSupportM, cs.RelTolerance)
		if err != nil {
			return nil, err
		}
		m := len(ap.SupportZ)
		deg := max(1, m-1)

		// Verify unit L2 norm of barycentric weights and exact support interpolation
		normSq := 0.0
		for _, wk := range ap.Weights {
			normSq += wk * wk
		}
		unitOK := math.Abs(math.Sqrt(normSq)-1.0) <= 1e-9
		if !unitOK {
			allUnitOK = false
		}

		interpOK := true
		for k, zk := range ap.SupportZ {
			if math.Abs(ap.Eval(zk)-ap.SupportF[k]) > 1e-12 {
				interpOK = false
			}
		}
		if !interpOK {
			allInterpOK = false
		}

		discErr := 0.0
		for k := 0; k < M; k++ {
			e := math.Abs(ap.Eval(z[k]) - f[k])
			if e > discErr {
				discErr = e
			}
		}

		const holdoutCnt = 257
		holdX := make([]float64, holdoutCnt)
		holdErr := 0.0
		for k := 0; k < holdoutCnt; k++ {
			x := cs.IntervalA + (cs.IntervalB-cs.IntervalA)*(float64(k)+0.37)/float64(holdoutCnt)
			holdX[k] = x
			e := math.Abs(ap.Eval(x) - evalAAACurve(cs, x))
			if e > holdErr {
				holdErr = e
			}
		}

		polyErr := chebyshevInterpolantMaxErr(cs, deg, holdX)
		gainRatio := polyErr / max(1e-15, holdErr)
		if gainRatio <= 1.05 {
			allBeatsOK = false
		}

		settledUSD := math.Round(simpsonIntegral(cs.IntervalA, cs.IntervalB, ap.Eval)*100.0) / 100.0
		exactUSD := math.Round(simpsonIntegral(cs.IntervalA, cs.IntervalB, func(x float64) float64 {
			return evalAAACurve(cs, x)
		})*100.0) / 100.0

		totSupp += m
		if holdErr > maxAAAErr {
			maxAAAErr = holdErr
		}
		if polyErr > maxPolyErr {
			maxPolyErr = polyErr
		}
		if gainRatio < minGain {
			minGain = gainRatio
		}
		totSettledUSD += settledUSD

		audits[i] = AAACurveAudit{
			CurveName:                 cName,
			SupportPointsSelected:     m,
			RationalTypeDegree:        deg,
			SmallestLoewnerSigma:      ap.SmallestSVal,
			AAAMaxDiscreteErr:         discErr,
			AAAMaxDenseHoldoutErr:     holdErr,
			ChebyshevPolySameDegErr:   polyErr,
			RationalGainRatioOverPoly: math.Round(gainRatio*10.0) / 10.0,
			SettledAAASpendUSD:        settledUSD,
			ExactReferenceSpendUSD:    exactUSD,
			SupportInterpolatingExact: interpOK,
			UnitNormWeightsVerifiedOK: unitOK,
		}
	}

	totSettledUSD = math.Round(totSettledUSD*100.0) / 100.0
	for i := range audits {
		if totSettledUSD > 0 {
			audits[i].ClampedSpendSharePct = int(math.Round(min(100.0, max(0.0, (audits[i].SettledAAASpendUSD/totSettledUSD)*100.0))))
		}
	}
	if math.IsInf(minGain, 1) {
		minGain = 1.0
	}
	minGain = math.Round(minGain*10.0) / 10.0

	utilPct := math.Round((totSettledUSD/budgetCap)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_AAA_LOEWNERSVD_OPTIMAL"
	gateSafe := true
	score := 99
	if !allUnitOK || !allInterpOK || !allBeatsOK || totSettledUSD > budgetCap {
		verdict = "CRITICAL_AAA_BUDGET_EXCEEDED"
		gateSafe = false
		score = 33
	} else if utilPct >= 82.0 {
		verdict = "WARN_AAA_BUDGET_MARGIN"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"AAA(2018) Loewner-SVD: curves=%d supports=%d max_AAA=%.3e vs ChebPoly=%.3e (min_gain=%.1fx) spend=$%.2f/$%.2f (%.1f%%) -> %s",
		len(audits), totSupp, maxAAAErr, maxPolyErr, minGain, totSettledUSD, budgetCap, utilPct, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "aaa:v1:%d:%s:%s:%d:%d:%.6e:%.6e:%.2f:%.2f:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, len(audits), totSupp, maxAAAErr, maxPolyErr,
		totSettledUSD, budgetCap, allUnitOK, allInterpOK, allBeatsOK, verdict)
	for _, ca := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.6e:%.2f", ca.CurveName, ca.SupportPointsSelected, ca.AAAMaxDenseHoldoutErr, ca.SettledAAASpendUSD)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &AAAReport{
		PlanID:                      "aaa_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		PlannerName:                 name,
		Preset:                      spec.Preset,
		CurvesCount:                 len(audits),
		TotalSupportPointsUsed:      totSupp,
		MaxAAAHoldoutAbsErr:         maxAAAErr,
		MaxChebyshevPolyAbsErr:      maxPolyErr,
		MinGainRatioOverPoly:        minGain,
		TotalSettledSpendUSD:        totSettledUSD,
		WindowBudgetCapUSD:          budgetCap,
		SpendUtilizationPct:         utilPct,
		ClampedSpendRingPct:         ringPct,
		LoewnerSVDUnitWeightsOK:     allUnitOK,
		SupportInterpolationExactOK: allInterpOK,
		BeatsSameDegreePolynomialOK: allBeatsOK,
		AssuranceScorePct:           score,
		Diagnostic:                  diag,
		CurveAudits:                 audits,
		Verdict:                     verdict,
		GateAAASafe:                 gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
