// Package floaterhormann implements Michael S. Floater & Kai Hormann's (2007)
// guaranteed pole-free barycentric rational interpolator ("Barycentric Rational
// Interpolation with No Poles and High Rates of Approximation", Numerische
// Mathematik 107:315-331), blending local degree-d Lagrange polynomials into a
// strictly real-pole-free rational function of O(h^{d+1}) accuracy even on
// equispaced Runge surge tariff tables with zero external dependencies.
package floaterhormann

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks floaterhormann as RawGo's 508th standalone primitive.
const PrimitiveOrdinal = 508

// ErrInvalidFloaterHormannSpec indicates an invalid rational tariff specification.
var ErrInvalidFloaterHormannSpec = errors.New("floaterhormann: invalid specification")

// FloaterHormannCurveSpec defines one SLA or surge billing curve sampled on N+1 equispaced nodes.
type FloaterHormannCurveSpec struct {
	CurveName       string  `json:"curve_name"`
	Kind            string  `json:"kind"` // "runge_surge", "lorentz_spike", "exp_elasticity", "atan_tier"
	IntervalA       float64 `json:"interval_a"`
	IntervalB       float64 `json:"interval_b"`
	IntervalsCountN int     `json:"intervals_count_n"`
	BlendingDegreeD int     `json:"blending_degree_d"`
	BaseRate        float64 `json:"base_rate"`
	SharpnessGamma  float64 `json:"sharpness_gamma"`
}

// FloaterHormannSpec configures a multi-curve Floater-Hormann pole-free rational tariff run.
type FloaterHormannSpec struct {
	PlannerName        string                    `json:"planner_name"`
	Preset             string                    `json:"preset"`
	WindowBudgetCapUSD float64                   `json:"window_budget_cap_usd"`
	Curves             []FloaterHormannCurveSpec `json:"curves"`
}

// FloaterHormannCurveAudit records pole-free certificates, Runge suppression, and settled USD for one curve.
type FloaterHormannCurveAudit struct {
	CurveName                    string  `json:"curve_name"`
	NodesCount                   int     `json:"nodes_count"`
	BlendingDegreeD              int     `json:"blending_degree_d"`
	FloaterHormannMaxAbsErr      float64 `json:"floater_hormann_max_abs_err"`
	EquispacedLagrangeMaxAbsErr  float64 `json:"equispaced_lagrange_max_abs_err"`
	RungeSuppressionRatio        float64 `json:"runge_suppression_ratio"`
	MinClearedDenominatorAbs     float64 `json:"min_cleared_denominator_abs"`
	SettledRationalSpendUSD      float64 `json:"settled_rational_spend_usd"`
	ExactReferenceSpendUSD       float64 `json:"exact_reference_spend_usd"`
	ClampedSpendSharePct         int     `json:"clamped_spend_share_pct"`
	AlternatingWeightsVerifiedOK bool    `json:"alternating_weights_verified_ok"`
	PoleFreeVerifiedOK           bool    `json:"pole_free_verified_ok"`
}

// FloaterHormannReport summarizes Floater-Hormann (2007) pole-free rational billing certification.
type FloaterHormannReport struct {
	PlanID                         string                     `json:"plan_id"`
	PrimitiveOrdinal               int                        `json:"primitive_ordinal"`
	PlannerName                    string                     `json:"planner_name"`
	Preset                         string                     `json:"preset"`
	CurvesCount                    int                        `json:"curves_count"`
	TotalTariffNodes               int                        `json:"total_tariff_nodes"`
	MaxFloaterHormannAbsErr        float64                    `json:"max_floater_hormann_abs_err"`
	MaxEquispacedLagrangeAbsErr    float64                    `json:"max_equispaced_lagrange_abs_err"`
	MinRungeSuppressionRatio       float64                    `json:"min_runge_suppression_ratio"`
	TotalSettledSpendUSD           float64                    `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD             float64                    `json:"window_budget_cap_usd"`
	SpendUtilizationPct            float64                    `json:"spend_utilization_pct"`
	ClampedSpendRingPct            int                        `json:"clamped_spend_ring_pct"`
	StrictlyAlternatingWeightsOK   bool                       `json:"strictly_alternating_weights_ok"`
	GuaranteedPoleFreeRealLineOK   bool                       `json:"guaranteed_pole_free_real_line_ok"`
	HighOrderRungeDefeatedOK       bool                       `json:"high_order_runge_defeated_ok"`
	AssuranceScorePct              int                        `json:"assurance_score_pct"`
	Diagnostic                     string                     `json:"diagnostic"`
	CurveAudits                    []FloaterHormannCurveAudit `json:"curve_audits"`
	Verdict                        string                     `json:"verdict"`
	GateFloaterHormannSafe         bool                       `json:"gate_floaterhormann_safe"`
	ProofDigestSHA256              string                     `json:"proof_digest_sha256"`
}

func evalTariffCurve(cs FloaterHormannCurveSpec, x float64) float64 {
	base := cs.BaseRate
	if base <= 0 {
		base = 150.0
	}
	gamma := cs.SharpnessGamma
	if gamma <= 0 {
		gamma = 4.0
	}
	mid := 0.5 * (cs.IntervalA + cs.IntervalB)
	half := max(1e-9, 0.5*(cs.IntervalB-cs.IntervalA))
	u := (x - mid) / half

	switch strings.ToLower(strings.TrimSpace(cs.Kind)) {
	case "lorentz_spike":
		return base * (0.40 + 1.0/(1.0+gamma*gamma*(u-0.2)*(u-0.2)))
	case "atan_tier":
		return base * (1.15 + 0.55*math.Atan(gamma*u))
	case "exp_elasticity":
		return base * math.Exp(0.65*(u+1.0))
	default: // "runge_surge"
		return base * (0.35 + 1.0/(1.0+gamma*gamma*u*u))
	}
}

// ComputeFloaterHormannWeights computes exact barycentric rational weights w_0..w_N for arbitrary
// strictly increasing nodes x[0..N] and blending degree 0 <= d <= N, normalized to max|w_k| = 1.
func ComputeFloaterHormannWeights(nodes []float64, d int) ([]float64, error) {
	n := len(nodes) - 1
	if n < 1 {
		return nil, fmt.Errorf("%w: at least 2 nodes required", ErrInvalidFloaterHormannSpec)
	}
	if d < 0 || d > n {
		return nil, fmt.Errorf("%w: blending degree d=%d must be in [0, %d]", ErrInvalidFloaterHormannSpec, d, n)
	}
	for k := 0; k < n; k++ {
		if !(nodes[k+1] > nodes[k]) {
			return nil, fmt.Errorf("%w: nodes must be strictly increasing at %d", ErrInvalidFloaterHormannSpec, k)
		}
	}

	// Rescale coordinates by interval span to prevent floating-point overflow/underflow for large d.
	scale := (nodes[n] - nodes[0]) / float64(max(1, d))
	if scale <= 0 {
		scale = 1.0
	}

	w := make([]float64, n+1)
	maxAbs := 0.0
	for k := 0; k <= n; k++ {
		iMin := max(0, k-d)
		iMax := min(k, n-d)
		sum := 0.0
		for i := iMin; i <= iMax; i++ {
			prod := 1.0
			for j := i; j <= i+d; j++ {
				if j == k {
					continue
				}
				prod *= scale / math.Abs(nodes[k]-nodes[j])
			}
			sum += prod
		}
		if (k-d)%2 != 0 {
			sum = -sum
		}
		w[k] = sum
		if math.Abs(sum) > maxAbs {
			maxAbs = math.Abs(sum)
		}
	}
	if maxAbs > 0 {
		for k := range w {
			w[k] /= maxAbs
		}
	}
	return w, nil
}

// EvalBarycentric evaluates sum(w_k f_k / (x - x_k)) / sum(w_k / (x - x_k)) with exact node short-circuiting.
func EvalBarycentric(nodes, values, weights []float64, x float64) float64 {
	var num, den float64
	for k, xk := range nodes {
		diff := x - xk
		if math.Abs(diff) < 1e-14 {
			return values[k]
		}
		term := weights[k] / diff
		num += term * values[k]
		den += term
	}
	return num / den
}

// computePolynomialLagrangeWeights returns normalized barycentric weights for the full degree-N polynomial interpolant.
func computePolynomialLagrangeWeights(nodes []float64) ([]float64, error) {
	return ComputeFloaterHormannWeights(nodes, len(nodes)-1)
}

// minNormalizedClearedDenominator evaluates min_x |Q(x)| on a scaled basis to certify absence of real poles:
// Between consecutive nodes x_m < x < x_{m+1}, multiply sum_k w_k/(x - x_k) by (x - x_m)(x_{m+1} - x)/(x_{m+1} - x_m)
// which continuously equals |w_m| > 0 at x_m and |w_{m+1}| > 0 at x_{m+1}, and can vanish iff a real pole exists!
func minLocalScaledDenominatorAbs(nodes, weights []float64) float64 {
	n := len(nodes) - 1
	minAbs := math.Inf(1)
	for k := range weights {
		minAbs = min(minAbs, math.Abs(weights[k]))
	}
	const subSamples = 32
	for m := 0; m < n; m++ {
		xm, xm1 := nodes[m], nodes[m+1]
		h := xm1 - xm
		for s := 1; s < subSamples; s++ {
			t := float64(s) / float64(subSamples)
			x := xm + t*h
			rawDen := 0.0
			for k, xk := range nodes {
				rawDen += weights[k] / (x - xk)
			}
			// Scale by (x - xm)*(xm1 - x)/h: note at x -> xm+, rawDen ~ w_m/(x - xm), so scaled -> w_m*(xm1-xm)/h = w_m!
			scaled := rawDen * ((x - xm) * (xm1 - x) / h)
			minAbs = min(minAbs, math.Abs(scaled))
		}
	}
	return minAbs
}

func simpsonIntegral(fn func(float64) float64, a, b float64, panels int) float64 {
	if panels%2 != 0 {
		panels++
	}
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

// PresetFloaterHormannSpec returns deterministic FinOps presets for Floater-Hormann (2007) pole-free rational tariffs.
func PresetFloaterHormannSpec(preset, plannerName string) FloaterHormannSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "floaterhormann-polefree-v75"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_floaterhormann_polefree_optimal"
	}

	switch p {
	case "elevated_floaterhormann_margin_warn":
		return FloaterHormannSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 1480.0,
			Curves: []FloaterHormannCurveSpec{
				{CurveName: "runge-burst-equispaced-iad", Kind: "runge_surge", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 3, BaseRate: 360.0, SharpnessGamma: 5.0},
				{CurveName: "lorentz-egress-peak-fra", Kind: "lorentz_spike", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 3, BaseRate: 340.0, SharpnessGamma: 4.6},
				{CurveName: "atan-commit-step-sjc", Kind: "atan_tier", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 4, BaseRate: 210.0, SharpnessGamma: 4.5},
			},
		}

	case "critical_floaterhormann_overcap":
		return FloaterHormannSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 1350.0,
			Curves: []FloaterHormannCurveSpec{
				{CurveName: "runge-burst-equispaced-iad", Kind: "runge_surge", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 3, BaseRate: 510.0, SharpnessGamma: 5.0},
				{CurveName: "lorentz-egress-peak-fra", Kind: "lorentz_spike", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 3, BaseRate: 480.0, SharpnessGamma: 4.8},
				{CurveName: "atan-commit-step-sjc", Kind: "atan_tier", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 4, BaseRate: 295.0, SharpnessGamma: 4.8},
			},
		}

	default:
		return FloaterHormannSpec{
			PlannerName:        name,
			Preset:             "certified_floaterhormann_polefree_optimal",
			WindowBudgetCapUSD: 1850.0,
			Curves: []FloaterHormannCurveSpec{
				{CurveName: "runge-burst-equispaced-iad", Kind: "runge_surge", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 3, BaseRate: 290.0, SharpnessGamma: 5.0},
				{CurveName: "lorentz-egress-peak-fra", Kind: "lorentz_spike", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 3, BaseRate: 275.0, SharpnessGamma: 4.6},
				{CurveName: "atan-commit-step-sjc", Kind: "atan_tier", IntervalA: -1.0, IntervalB: 1.0, IntervalsCountN: 16, BlendingDegreeD: 4, BaseRate: 180.0, SharpnessGamma: 4.5},
			},
		}
	}
}

// SolveFloaterHormann evaluates Floater-Hormann (2007) pole-free rational tariff curves
// and certifies alternating weights, absence of real poles, and Runge suppression on equispaced tables.
func SolveFloaterHormann(spec FloaterHormannSpec) (*FloaterHormannReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "floaterhormann-polefree-v75"
	}
	if len(spec.Curves) == 0 {
		return nil, fmt.Errorf("%w: at least one tariff curve is required", ErrInvalidFloaterHormannSpec)
	}
	budgetCap := spec.WindowBudgetCapUSD
	if budgetCap <= 0 || math.IsNaN(budgetCap) || math.IsInf(budgetCap, 0) {
		budgetCap = 1800.0
	}

	var (
		audits         = make([]FloaterHormannCurveAudit, len(spec.Curves))
		totNodes       int
		maxFHErr       float64
		maxLagErr      float64
		minRungeRatio  = math.Inf(1)
		totSettledUSD  float64
		allAltOK       = true
		allPoleFreeOK  = true
		allRungeBeatOK = true
	)

	for i, cs := range spec.Curves {
		cName := strings.TrimSpace(cs.CurveName)
		if cName == "" {
			cName = fmt.Sprintf("fh-curve-%02d", i+1)
		}
		if !(cs.IntervalB > cs.IntervalA) || cs.IntervalsCountN < 4 {
			return nil, fmt.Errorf("%w: invalid interval or N=%d on %s", ErrInvalidFloaterHormannSpec, cs.IntervalsCountN, cName)
		}
		n := cs.IntervalsCountN
		d := cs.BlendingDegreeD
		if d < 1 || d >= n {
			d = min(3, n-1)
		}

		nodes := make([]float64, n+1)
		vals := make([]float64, n+1)
		h := (cs.IntervalB - cs.IntervalA) / float64(n)
		for k := 0; k <= n; k++ {
			x := cs.IntervalA + float64(k)*h
			nodes[k] = x
			vals[k] = evalTariffCurve(cs, x)
		}

		fhW, err := ComputeFloaterHormannWeights(nodes, d)
		if err != nil {
			return nil, err
		}
		lagW, err := computePolynomialLagrangeWeights(nodes)
		if err != nil {
			return nil, err
		}

		altOK := true
		for k := 0; k < n; k++ {
			if fhW[k]*fhW[k+1] >= 0 {
				altOK = false
				break
			}
		}
		minDen := minLocalScaledDenominatorAbs(nodes, fhW)
		poleFreeOK := minDen > 1e-6 && !math.IsNaN(minDen)

		fhMax := 0.0
		lagMax := 0.0
		const evalSamples = 1024
		for j := 0; j <= evalSamples; j++ {
			x := cs.IntervalA + (cs.IntervalB-cs.IntervalA)*float64(j)/float64(evalSamples)
			exact := evalTariffCurve(cs, x)
			fhVal := EvalBarycentric(nodes, vals, fhW, x)
			lagVal := EvalBarycentric(nodes, vals, lagW, x)
			fhMax = max(fhMax, math.Abs(exact-fhVal))
			lagMax = max(lagMax, math.Abs(exact-lagVal))
		}

		suppRatio := 1.0
		if fhMax > 1e-15 {
			suppRatio = math.Round((lagMax/fhMax)*100.0) / 100.0
		}

		settledUSD := math.Round(simpsonIntegral(func(x float64) float64 {
			return EvalBarycentric(nodes, vals, fhW, x)
		}, cs.IntervalA, cs.IntervalB, 800)*100.0) / 100.0
		exactUSD := math.Round(simpsonIntegral(func(x float64) float64 {
			return evalTariffCurve(cs, x)
		}, cs.IntervalA, cs.IntervalB, 2000)*100.0) / 100.0

		if !altOK {
			allAltOK = false
		}
		if !poleFreeOK {
			allPoleFreeOK = false
		}
		if fhMax >= lagMax {
			allRungeBeatOK = false
		}

		totNodes += n + 1
		maxFHErr = max(maxFHErr, fhMax)
		maxLagErr = max(maxLagErr, lagMax)
		minRungeRatio = min(minRungeRatio, suppRatio)
		totSettledUSD += settledUSD

		audits[i] = FloaterHormannCurveAudit{
			CurveName:                    cName,
			NodesCount:                   n + 1,
			BlendingDegreeD:              d,
			FloaterHormannMaxAbsErr:      fhMax,
			EquispacedLagrangeMaxAbsErr:  lagMax,
			RungeSuppressionRatio:        suppRatio,
			MinClearedDenominatorAbs:     minDen,
			SettledRationalSpendUSD:      settledUSD,
			ExactReferenceSpendUSD:       exactUSD,
			AlternatingWeightsVerifiedOK: altOK,
			PoleFreeVerifiedOK:           poleFreeOK,
		}
	}

	totSettledUSD = math.Round(totSettledUSD*100.0) / 100.0
	for i := range audits {
		if totSettledUSD > 0 {
			audits[i].ClampedSpendSharePct = int(math.Round(min(100.0, max(0.0, (audits[i].SettledRationalSpendUSD/totSettledUSD)*100.0))))
		}
	}
	if math.IsInf(minRungeRatio, 1) {
		minRungeRatio = 1.0
	}

	utilPct := math.Round((totSettledUSD/budgetCap)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_FLOATERHORMANN_POLEFREE_OPTIMAL"
	gateSafe := true
	score := 99
	if !allAltOK || !allPoleFreeOK || !allRungeBeatOK || totSettledUSD > budgetCap {
		verdict = "CRITICAL_FLOATERHORMANN_BUDGET_EXCEEDED"
		gateSafe = false
		score = 33
	} else if utilPct >= 82.0 {
		verdict = "WARN_FLOATERHORMANN_BUDGET_MARGIN"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"Floater-Hormann(2007) Pole-Free Rational: curves=%d nodes=%d max_FH=%.3e vs Lagrange=%.2f (min_supp=%.1fx) spend=$%.2f/$%.2f (%.1f%%) -> %s",
		len(audits), totNodes, maxFHErr, maxLagErr, minRungeRatio, totSettledUSD, budgetCap, utilPct, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "floaterhormann:v1:%d:%s:%s:%d:%d:%.6e:%.6e:%.2f:%.2f:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, len(audits), totNodes, maxFHErr, maxLagErr,
		totSettledUSD, budgetCap, allAltOK, allPoleFreeOK, allRungeBeatOK, verdict)
	for _, ca := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.6e:%.2f", ca.CurveName, ca.BlendingDegreeD, ca.FloaterHormannMaxAbsErr, ca.SettledRationalSpendUSD)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &FloaterHormannReport{
		PlanID:                       "flhm_" + digest[:12],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		PlannerName:                  name,
		Preset:                       spec.Preset,
		CurvesCount:                  len(audits),
		TotalTariffNodes:             totNodes,
		MaxFloaterHormannAbsErr:      maxFHErr,
		MaxEquispacedLagrangeAbsErr:  maxLagErr,
		MinRungeSuppressionRatio:     minRungeRatio,
		TotalSettledSpendUSD:         totSettledUSD,
		WindowBudgetCapUSD:           budgetCap,
		SpendUtilizationPct:          utilPct,
		ClampedSpendRingPct:          ringPct,
		StrictlyAlternatingWeightsOK: allAltOK,
		GuaranteedPoleFreeRealLineOK: allPoleFreeOK,
		HighOrderRungeDefeatedOK:     allRungeBeatOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		CurveAudits:                  audits,
		Verdict:                      verdict,
		GateFloaterHormannSafe:       gateSafe,
		ProofDigestSHA256:            digest,
	}, nil
}
