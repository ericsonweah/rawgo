// Package barycentric implements Jean-Paul Berrut & Lloyd N. Trefethen's
// (SIAM Review, 46(3), 2004, pp. 501-517) & H. E. Salzer's (1972) Second-Kind
// Barycentric Chebyshev Spectral Interpolation, Barycentric Spectral Differentiation
// Matrix D_ij, and Logarithmic Lebesgue Constant Certification vs Equispaced Runge
// Divergence — marking the HISTORIC 500th Standalone Zero-Dependency RawGo Primitive!
package barycentric

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// MilestoneOrdinal marks barycentric as the 500th standalone RawGo primitive.
const MilestoneOrdinal = 500

// ChebyshevInterpolant holds Second-Kind Chebyshev extrema x_j = cos(j*pi/n) on [a, b]
// and Salzer alternating weights w_j = (-1)^j * delta_j.
type ChebyshevInterpolant struct {
	DegreeN   int       `json:"degree_n"`
	LeftA     float64   `json:"left_a"`
	RightB    float64   `json:"right_b"`
	NodesX    []float64 `json:"nodes_x"`
	WeightsW  []float64 `json:"weights_w"`
	ValuesF   []float64 `json:"values_f"`
}

// TariffCurveSpec configures one non-polynomial Runge-like burst tariff curve on [0, WindowHours].
type TariffCurveSpec struct {
	CurveName        string  `json:"curve_name"`
	DegreeN          int     `json:"degree_n"`
	WindowHours      float64 `json:"window_hours"`
	BaseHourlyUSD    float64 `json:"base_hourly_usd"`
	RungePeakUSD     float64 `json:"runge_peak_usd"`     // Surge Peak / (1 + Steepness * u^2) on u in [-1, 1]
	RungeSteepness   float64 `json:"runge_steepness"`    // e.g. 25.0 (classic Runge 1/(1 + 25 u^2)!)
}

// BarycentricSpec configures a 500th-Milestone Second-Kind Barycentric Chebyshev plan.
type BarycentricSpec struct {
	PlannerName        string            `json:"planner_name"`
	Preset             string            `json:"preset"`
	Curves             []TariffCurveSpec `json:"curves"`
	WarnBudgetRatio    float64           `json:"warn_budget_ratio"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
}

// BarycentricCurveAudit summarizes spectral interpolation, derivative elasticity, and Runge suppression per curve.
type BarycentricCurveAudit struct {
	CurveName                  string  `json:"curve_name"`
	DegreeN                    int     `json:"degree_n"`
	NodesEvaluated             int     `json:"nodes_evaluated"`
	ChebyshevLebesgueLambda    float64 `json:"chebyshev_lebesgue_lambda"`
	EquispacedLebesgueLambda   float64 `json:"equispaced_lebesgue_lambda"`
	ChebyshevMaxInterpAbsErr   float64 `json:"chebyshev_max_interp_abs_err"`
	EquispacedRungeMaxAbsErr   float64 `json:"equispaced_runge_max_abs_err"`
	SpectralDerivativeMaxErr   float64 `json:"spectral_derivative_max_err"`
	SettledSpectralSpendUSD    float64 `json:"settled_spectral_spend_usd"`
	AnalyticExactSpendUSD      float64 `json:"analytic_exact_spend_usd"`
	ClampedSpendSharePct       int     `json:"clamped_spend_share_pct"`
}

// BarycentricReport holds the complete 500th-Milestone Second-Kind Barycentric Chebyshev certificate.
type BarycentricReport struct {
	PlanID                         string                  `json:"plan_id"`
	MilestoneOrdinal               int                     `json:"milestone_ordinal"`
	PlannerName                    string                  `json:"planner_name"`
	Preset                         string                  `json:"preset"`
	CurvesCount                    int                     `json:"curves_count"`
	TotalSpectralNodes             int                     `json:"total_spectral_nodes"`
	MaxChebyshevLebesgueLambda     float64                 `json:"max_chebyshev_lebesgue_lambda"`
	MaxEquispacedLebesgueLambda    float64                 `json:"max_equispaced_lebesgue_lambda"`
	MaxChebyshevInterpAbsErr       float64                 `json:"max_chebyshev_interp_abs_err"`
	MaxEquispacedRungeAbsErr       float64                 `json:"max_equispaced_runge_abs_err"`
	RungeSuppressionFactor         float64                 `json:"runge_suppression_factor"`
	MaxSpectralDerivExactPolyErr   float64                 `json:"max_spectral_deriv_exact_poly_err"`
	TotalSettledSpendUSD           float64                 `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD             float64                 `json:"window_budget_cap_usd"`
	SpendUtilizationPct            float64                 `json:"spend_utilization_pct"`
	ClampedSpendRingPct            int                     `json:"clamped_spend_ring_pct"`
	PartitionOfUnityExactOK        bool                    `json:"partition_of_unity_exact_ok"`
	LogarithmicLebesgueBoundOK     bool                    `json:"logarithmic_lebesgue_bound_ok"`
	RungePhenomenonDefeatedOK      bool                    `json:"runge_phenomenon_defeated_ok"`
	SpectralDiffMatrixExactPolyOK  bool                    `json:"spectral_diff_matrix_exact_poly_ok"`
	AssuranceScorePct              int                     `json:"assurance_score_pct"`
	Diagnostic                     string                  `json:"diagnostic"`
	CurveAudits                    []BarycentricCurveAudit `json:"curve_audits"`
	Verdict                        string                  `json:"verdict"`
	GateBarycentricSafe            bool                    `json:"gate_barycentric_safe"`
	ProofDigestSHA256              string                  `json:"proof_digest_sha256"`
}

// NewChebyshevInterpolant constructs the Second-Kind Chebyshev extrema interpolant of degree n >= 2 on [a, b].
func NewChebyshevInterpolant(n int, a, b float64, fn func(float64) float64) (*ChebyshevInterpolant, error) {
	if n < 2 || n > 256 {
		return nil, errors.New("barycentric: degree n must be in 2..256")
	}
	if !(b > a) {
		return nil, errors.New("barycentric: interval requires b > a")
	}
	mid := 0.5 * (a + b)
	half := 0.5 * (b - a)
	xs := make([]float64, n+1)
	ws := make([]float64, n+1)
	fs := make([]float64, n+1)

	for j := 0; j <= n; j++ {
		uj := math.Cos(float64(j) * math.Pi / float64(n)) // Second-Kind Chebyshev extrema in [-1, 1]
		xs[j] = mid + half*uj
		w := 1.0
		if j == 0 || j == n {
			w = 0.5
		}
		if j%2 == 1 {
			w = -w
		}
		ws[j] = w
		fs[j] = fn(xs[j])
	}
	return &ChebyshevInterpolant{
		DegreeN:  n,
		LeftA:    a,
		RightB:   b,
		NodesX:   xs,
		WeightsW: ws,
		ValuesF:  fs,
	}, nil
}

// Eval evaluates the scale-invariant Second-Kind Barycentric formula p_n(x) in O(n) operations.
func (ci *ChebyshevInterpolant) Eval(x float64) float64 {
	var num, den float64
	for j, xj := range ci.NodesX {
		diff := x - xj
		if math.Abs(diff) <= 1e-14 {
			return ci.ValuesF[j]
		}
		q := ci.WeightsW[j] / diff
		num += q * ci.ValuesF[j]
		den += q
	}
	return num / den
}

// SpectralDerivativesAtNodes applies the Berrut-Trefethen barycentric differentiation matrix D_ij
// to compute p_n'(x_i) at all n+1 Chebyshev nodes.
func (ci *ChebyshevInterpolant) SpectralDerivativesAtNodes() []float64 {
	m := len(ci.NodesX)
	out := make([]float64, m)
	for i := 0; i < m; i++ {
		acc := 0.0
		diag := 0.0
		for j := 0; j < m; j++ {
			if i == j {
				continue
			}
			dij := (ci.WeightsW[j] / ci.WeightsW[i]) / (ci.NodesX[i] - ci.NodesX[j])
			acc += dij * ci.ValuesF[j]
			diag -= dij
		}
		out[i] = acc + diag*ci.ValuesF[i]
	}
	return out
}

// ClenshawCurtisIntegral integrates the Second-Kind Chebyshev interpolant over [a, b] via Clenshaw-Curtis quadrature weights.
func (ci *ChebyshevInterpolant) ClenshawCurtisIntegral() float64 {
	n := ci.DegreeN
	half := 0.5 * (ci.RightB - ci.LeftA)
	total := 0.0
	for j := 0; j <= n; j++ {
		theta := float64(j) * math.Pi / float64(n)
		c := 1.0
		if j == 0 || j == n {
			c = 0.5
		}
		acc := 1.0
		maxK := n / 2
		for k := 1; k <= maxK; k++ {
			b := 2.0
			if 2*k == n {
				b = 1.0
			}
			acc -= b / float64(4*k*k-1) * math.Cos(2.0*float64(k)*theta)
		}
		wj := (2.0 * c / float64(n)) * acc
		total += wj * ci.ValuesF[j]
	}
	return half * total
}

// SampleLebesgueConstant estimates max_{u in [-1, 1]} sum_{j=0}^n |l_j(u)| on a dense mid-grid.
func SampleLebesgueConstant(nodes []float64, weights []float64, a, b float64) float64 {
	const samples = 401
	maxSum := 1.0
	for s := 0; s < samples; s++ {
		x := a + (b-a)*(float64(s)+0.37)/float64(samples)
		hitNode := false
		den := 0.0
		absNum := 0.0
		for j, xj := range nodes {
			d := x - xj
			if math.Abs(d) <= 1e-13 {
				hitNode = true
				break
			}
			q := weights[j] / d
			den += q
			absNum += math.Abs(q)
		}
		if hitNode || math.Abs(den) == 0 {
			continue
		}
		leb := absNum / math.Abs(den)
		if leb > maxSum {
			maxSum = leb
		}
	}
	return maxSum
}

// buildEquispacedBarycentric constructs equispaced nodes on [a, b] with binomial weights w_j = (-1)^j * C(n, j) scaled to max |w_j|=1.
func buildEquispacedBarycentric(n int, a, b float64, fn func(float64) float64) (nodes, weights, vals []float64) {
	nodes = make([]float64, n+1)
	weights = make([]float64, n+1)
	vals = make([]float64, n+1)
	maxAbs := 0.0
	binom := 1.0
	for j := 0; j <= n; j++ {
		if j > 0 {
			binom = binom * float64(n-j+1) / float64(j)
		}
		nodes[j] = a + (b-a)*float64(j)/float64(n)
		w := binom
		if j%2 == 1 {
			w = -w
		}
		weights[j] = w
		if math.Abs(w) > maxAbs {
			maxAbs = math.Abs(w)
		}
		vals[j] = fn(nodes[j])
	}
	for j := range weights {
		weights[j] /= maxAbs
	}
	return nodes, weights, vals
}

func evalRawBarycentric(nodes, weights, vals []float64, x float64) float64 {
	var num, den float64
	for j, xj := range nodes {
		d := x - xj
		if math.Abs(d) <= 1e-14 {
			return vals[j]
		}
		q := weights[j] / d
		num += q * vals[j]
		den += q
	}
	return num / den
}

// PresetBarycentricSpec returns deterministic 500th-Milestone Second-Kind Barycentric Chebyshev presets.
func PresetBarycentricSpec(preset, plannerName string) BarycentricSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "barycentric-chebyshev-500th-v73"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "milestone500_barycentric_spectral_optimal"
	}

	switch p {
	case "elevated_barycentric_elasticity_warn":
		return BarycentricSpec{
			PlannerName:        name,
			Preset:             "elevated_barycentric_elasticity_warn",
			WarnBudgetRatio:    0.82,
			WindowBudgetCapUSD: 2400.0,
			Curves: []TariffCurveSpec{
				{CurveName: "edge-tls-runge-curve", DegreeN: 18, WindowHours: 24, BaseHourlyUSD: 36.0, RungePeakUSD: 42.0, RungeSteepness: 25.0},
				{CurveName: "ai-burst-runge-curve", DegreeN: 20, WindowHours: 24, BaseHourlyUSD: 34.0, RungePeakUSD: 38.0, RungeSteepness: 16.0},
			},
		}
	case "critical_barycentric_runge_cap":
		return BarycentricSpec{
			PlannerName:        name,
			Preset:             "critical_barycentric_runge_cap",
			WarnBudgetRatio:    0.82,
			WindowBudgetCapUSD: 2100.0,
			Curves: []TariffCurveSpec{
				{CurveName: "edge-tls-runge-curve", DegreeN: 18, WindowHours: 24, BaseHourlyUSD: 48.0, RungePeakUSD: 55.0, RungeSteepness: 25.0},
				{CurveName: "ai-burst-runge-curve", DegreeN: 20, WindowHours: 24, BaseHourlyUSD: 46.0, RungePeakUSD: 50.0, RungeSteepness: 16.0},
			},
		}
	default:
		return BarycentricSpec{
			PlannerName:        name,
			Preset:             "milestone500_barycentric_spectral_optimal",
			WarnBudgetRatio:    0.82,
			WindowBudgetCapUSD: 2400.0,
			Curves: []TariffCurveSpec{
				{CurveName: "edge-tls-runge-curve", DegreeN: 18, WindowHours: 24, BaseHourlyUSD: 24.0, RungePeakUSD: 30.0, RungeSteepness: 25.0},
				{CurveName: "db-iops-runge-curve", DegreeN: 20, WindowHours: 24, BaseHourlyUSD: 22.0, RungePeakUSD: 26.0, RungeSteepness: 16.0},
			},
		}
	}
}

// SolveBarycentric executes Second-Kind Barycentric Chebyshev interpolation, spectral differentiation,
// Clenshaw-Curtis integration, and Lebesgue/Runge certification (500th Standalone RawGo Primitive).
func SolveBarycentric(spec BarycentricSpec) (*BarycentricReport, error) {
	if len(spec.Curves) == 0 {
		spec = PresetBarycentricSpec(spec.Preset, spec.PlannerName)
	}
	if strings.TrimSpace(spec.PlannerName) == "" {
		spec.PlannerName = "barycentric-chebyshev-500th-v73"
	}
	if spec.WindowBudgetCapUSD <= 0 {
		spec.WindowBudgetCapUSD = 2400.0
	}
	if spec.WarnBudgetRatio <= 0 || spec.WarnBudgetRatio >= 1.0 {
		spec.WarnBudgetRatio = 0.82
	}

	// Verify spectral differentiation matrix D_ij exactness on degree-6 polynomial p(x) = x^6 - 3x^4 + 2x^2 - x + 5 on [-1, 1]
	polyCI, err := NewChebyshevInterpolant(8, -1.0, 1.0, func(x float64) float64 {
		return math.Pow(x, 6) - 3*math.Pow(x, 4) + 2*x*x - x + 5.0
	})
	if err != nil {
		return nil, err
	}
	derivGot := polyCI.SpectralDerivativesAtNodes()
	maxPolyDerivErr := 0.0
	for i, x := range polyCI.NodesX {
		want := 6*math.Pow(x, 5) - 12*math.Pow(x, 3) + 4*x - 1.0
		if e := math.Abs(derivGot[i] - want); e > maxPolyDerivErr {
			maxPolyDerivErr = e
		}
	}

	// Verify exact partition of unity: interpolating f(x) == 1 reproduces 1.0 identically everywhere!
	unityCI, _ := NewChebyshevInterpolant(16, -1.0, 1.0, func(float64) float64 { return 1.0 })
	unityOK := true
	for s := 0; s <= 50; s++ {
		u := -1.0 + 2.0*float64(s)/50.0
		if math.Abs(unityCI.Eval(u)-1.0) > 1e-14 {
			unityOK = false
			break
		}
	}

	rep := &BarycentricReport{
		MilestoneOrdinal:              MilestoneOrdinal,
		PlannerName:                   strings.TrimSpace(spec.PlannerName),
		Preset:                        defaultStr(spec.Preset, "milestone500_barycentric_spectral_optimal"),
		CurvesCount:                   len(spec.Curves),
		MaxSpectralDerivExactPolyErr:  maxPolyDerivErr,
		WindowBudgetCapUSD:            round2(spec.WindowBudgetCapUSD),
		PartitionOfUnityExactOK:       unityOK,
		LogarithmicLebesgueBoundOK:    true,
		RungePhenomenonDefeatedOK:     true,
		SpectralDiffMatrixExactPolyOK: maxPolyDerivErr < 1e-11,
		CurveAudits:                   make([]BarycentricCurveAudit, 0, len(spec.Curves)),
	}

	for _, c := range spec.Curves {
		deg := c.DegreeN
		if deg < 10 || deg > 64 {
			deg = 18
		}
		T := c.WindowHours
		if T <= 0 {
			T = 24.0
		}
		steep := c.RungeSteepness
		if steep <= 0 {
			steep = 25.0
		}
		mid := 0.5 * T
		half := 0.5 * T

		rateFn := func(t float64) float64 {
			u := (t - mid) / half // u in [-1, 1]
			return c.BaseHourlyUSD + c.RungePeakUSD/(1.0+steep*u*u)
		}
		derivExactFn := func(t float64) float64 {
			u := (t - mid) / half
			denom := 1.0 + steep*u*u
			return (-2.0 * c.RungePeakUSD * steep * u / (denom * denom)) / half
		}

		ci, cErr := NewChebyshevInterpolant(deg, 0.0, T, rateFn)
		if cErr != nil {
			return nil, cErr
		}
		eqNodes, eqWts, eqVals := buildEquispacedBarycentric(deg, 0.0, T, rateFn)

		chebLeb := SampleLebesgueConstant(ci.NodesX, ci.WeightsW, 0.0, T)
		eqLeb := SampleLebesgueConstant(eqNodes, eqWts, 0.0, T)
		// Theoretical Chebyshev bound: Lambda_n <= (2/pi)*ln(n+1) + 1.05
		chebTheoryCap := (2.0/math.Pi)*math.Log(float64(deg+1)) + 1.05
		if chebLeb > chebTheoryCap || chebLeb >= eqLeb {
			rep.LogarithmicLebesgueBoundOK = false
		}

		chebMaxErr := 0.0
		eqMaxErr := 0.0
		for s := 0; s < 250; s++ {
			tSample := T * (float64(s) + 0.5) / 250.0
			truth := rateFn(tSample)
			if ce := math.Abs(ci.Eval(tSample) - truth); ce > chebMaxErr {
				chebMaxErr = ce
			}
			if ee := math.Abs(evalRawBarycentric(eqNodes, eqWts, eqVals, tSample) - truth); ee > eqMaxErr {
				eqMaxErr = ee
			}
		}
		if chebMaxErr >= eqMaxErr {
			rep.RungePhenomenonDefeatedOK = false
		}

		specDeriv := ci.SpectralDerivativesAtNodes()
		derivErr := 0.0
		for i, xt := range ci.NodesX {
			if de := math.Abs(specDeriv[i] - derivExactFn(xt)); de > derivErr {
				derivErr = de
			}
		}

		settledUSD := ci.ClenshawCurtisIntegral()
		// Exact analytic integral of Base + Peak/(1 + steep*u^2) over t in [0, T]:
		// int_{-1}^{1} du / (1 + s*u^2) = 2 * atan(sqrt(s)) / sqrt(s)
		sqrtS := math.Sqrt(steep)
		exactUSD := T*c.BaseHourlyUSD + half*c.RungePeakUSD*(2.0*math.Atan(sqrtS)/sqrtS)

		if chebLeb > rep.MaxChebyshevLebesgueLambda {
			rep.MaxChebyshevLebesgueLambda = round4(chebLeb)
		}
		if eqLeb > rep.MaxEquispacedLebesgueLambda {
			rep.MaxEquispacedLebesgueLambda = round2(eqLeb)
		}
		if chebMaxErr > rep.MaxChebyshevInterpAbsErr {
			rep.MaxChebyshevInterpAbsErr = chebMaxErr
		}
		if eqMaxErr > rep.MaxEquispacedRungeAbsErr {
			rep.MaxEquispacedRungeAbsErr = eqMaxErr
		}

		rep.TotalSpectralNodes += deg + 1
		rep.TotalSettledSpendUSD += settledUSD
		rep.CurveAudits = append(rep.CurveAudits, BarycentricCurveAudit{
			CurveName:                defaultStr(c.CurveName, "runge-tariff"),
			DegreeN:                  deg,
			NodesEvaluated:           deg + 1,
			ChebyshevLebesgueLambda:  round4(chebLeb),
			EquispacedLebesgueLambda: round2(eqLeb),
			ChebyshevMaxInterpAbsErr: chebMaxErr,
			EquispacedRungeMaxAbsErr: eqMaxErr,
			SpectralDerivativeMaxErr: derivErr,
			SettledSpectralSpendUSD:  round4(settledUSD),
			AnalyticExactSpendUSD:    round4(exactUSD),
		})
	}

	if rep.MaxChebyshevInterpAbsErr > 0 {
		rep.RungeSuppressionFactor = round2(rep.MaxEquispacedRungeAbsErr / rep.MaxChebyshevInterpAbsErr)
	}
	rep.TotalSettledSpendUSD = round2(rep.TotalSettledSpendUSD)
	for i := range rep.CurveAudits {
		if rep.TotalSettledSpendUSD > 0 {
			rep.CurveAudits[i].ClampedSpendSharePct = clampInt(int(math.Round(100.0*rep.CurveAudits[i].SettledSpectralSpendUSD/rep.TotalSettledSpendUSD)), 0, 100)
		}
	}

	rep.SpendUtilizationPct = round2(100.0 * rep.TotalSettledSpendUSD / rep.WindowBudgetCapUSD)
	rep.ClampedSpendRingPct = clampInt(int(math.Round(rep.SpendUtilizationPct)), 0, 100)

	invariantsOK := rep.PartitionOfUnityExactOK && rep.LogarithmicLebesgueBoundOK && rep.RungePhenomenonDefeatedOK && rep.SpectralDiffMatrixExactPolyOK
	switch {
	case !invariantsOK || rep.TotalSettledSpendUSD > rep.WindowBudgetCapUSD:
		rep.Verdict = "CRITICAL_BARYCENTRIC_CAP_EXCEEDED"
		rep.GateBarycentricSafe = false
		rep.AssuranceScorePct = 44
		rep.Diagnostic = fmt.Sprintf("500th Milestone Barycentric spend $%.2f exceeded cap $%.2f (Lebesgue %.3f vs equispaced %.1f).",
			rep.TotalSettledSpendUSD, rep.WindowBudgetCapUSD, rep.MaxChebyshevLebesgueLambda, rep.MaxEquispacedLebesgueLambda)
	case rep.TotalSettledSpendUSD >= spec.WarnBudgetRatio*rep.WindowBudgetCapUSD:
		rep.Verdict = "WARN_BARYCENTRIC_ELASTICITY_DRIFT"
		rep.GateBarycentricSafe = true
		rep.AssuranceScorePct = 86
		rep.Diagnostic = fmt.Sprintf("500th Milestone Barycentric spend $%.2f near cap $%.2f (%.1f%% utilization, %.1fx Runge suppression).",
			rep.TotalSettledSpendUSD, rep.WindowBudgetCapUSD, rep.SpendUtilizationPct, rep.RungeSuppressionFactor)
	default:
		rep.Verdict = "MILESTONE_500_BARYCENTRIC_OPTIMAL"
		rep.GateBarycentricSafe = true
		rep.AssuranceScorePct = 100
		rep.Diagnostic = fmt.Sprintf("500th Milestone Barycentric Chebyshev certified $%.2f/$%.2f (Lambda_n=%.3f vs equispaced %.1f, %.1fx Runge suppression).",
			rep.TotalSettledSpendUSD, rep.WindowBudgetCapUSD, rep.MaxChebyshevLebesgueLambda, rep.MaxEquispacedLebesgueLambda, rep.RungeSuppressionFactor)
	}

	var digestBuf strings.Builder
	fmt.Fprintf(&digestBuf, "barycentric:500th:v1:%s:%s:spend=%.2f:cap=%.2f:leb=%.4f:verdict=%s",
		rep.PlannerName, rep.Preset, rep.TotalSettledSpendUSD, rep.WindowBudgetCapUSD, rep.MaxChebyshevLebesgueLambda, rep.Verdict)
	sum := sha256.Sum256([]byte(digestBuf.String()))
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.PlanID = "brc500_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func defaultStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return strings.TrimSpace(v)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
