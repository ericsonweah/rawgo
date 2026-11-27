// Package thiele implements T. N. Thiele's (1909) reciprocal-difference continued-fraction
// rational interpolation primitive (Interpolationsrechnung, Teubner, 1909), pairing
// greedy residual-maximizing pivot ordering with Wallis-Euler forward continuant evaluation
// and dense denominator sign-invariance pole certification for SLA tariff settlement.
//
// Zero external or sibling RawGo dependencies.
package thiele

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is Thiele's canonical ordinal in the RawGo ecosystem.
const PrimitiveOrdinal = 516

// ThieleCurveSpec configures one tariff curve for continued-fraction rational settlement.
type ThieleCurveSpec struct {
	CurveName       string  `json:"curve_name"`
	CurveFamily     string  `json:"curve_family"` // "runge_pole", "logistic_step", "rational_tier"
	DomainMin       float64 `json:"domain_min"`
	DomainMax       float64 `json:"domain_max"`
	CandidateNodesM int     `json:"candidate_nodes_m"`
	MaxConvergentsN int     `json:"max_convergents_n"`
	EvalLoadPoint   float64 `json:"eval_load_point"`
	CommittedUnits  float64 `json:"committed_units"`
}

// ThieleSpec configures a Thiele continued-fraction billing settlement run.
type ThieleSpec struct {
	PlannerName        string            `json:"planner_name"`
	Preset             string            `json:"preset"`
	Curves             []ThieleCurveSpec `json:"curves"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
}

// ThieleCurveAudit captures per-curve continued-fraction accuracy, pole safety, and spend.
type ThieleCurveAudit struct {
	CurveName                  string  `json:"curve_name"`
	ConvergentsUsed            int     `json:"convergents_used"`
	RationalTypeDegree         string  `json:"rational_type_degree"`
	MinAbsContinuantDenom      float64 `json:"min_abs_continuant_denom"`
	ThieleMaxSupportErr        float64 `json:"thiele_max_support_err"`
	ThieleMaxDenseHoldoutErr   float64 `json:"thiele_max_dense_holdout_err"`
	NewtonPolySameOrderErr     float64 `json:"newton_poly_same_order_err"`
	ContinuedFractionGainRatio float64 `json:"continued_fraction_gain_ratio"`
	SettledThieleSpendUSD      float64 `json:"settled_thiele_spend_usd"`
	ExactReferenceSpendUSD     float64 `json:"exact_reference_spend_usd"`
	ClampedSpendSharePct       int     `json:"clamped_spend_share_pct"`
	SupportInterpolatingExact  bool    `json:"support_interpolating_exact"`
	WallisContinuantExactOK    bool    `json:"wallis_continuant_exact_ok"`
	DenominatorPoleFreeOK      bool    `json:"denominator_pole_free_ok"`
}

// ThieleReport holds the cryptographic proof and financial settlement metrics for Thiele (1909).
type ThieleReport struct {
	PlanID                      string             `json:"plan_id"`
	PrimitiveOrdinal            int                `json:"primitive_ordinal"`
	PlannerName                 string             `json:"planner_name"`
	Preset                      string             `json:"preset"`
	CurvesCount                 int                `json:"curves_count"`
	TotalConvergentsUsed        int                `json:"total_convergents_used"`
	MaxThieleHoldoutAbsErr      float64            `json:"max_thiele_holdout_abs_err"`
	MaxNewtonPolyAbsErr         float64            `json:"max_newton_poly_abs_err"`
	MinGainRatioOverPoly        float64            `json:"min_gain_ratio_over_poly"`
	TotalSettledSpendUSD        float64            `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD          float64            `json:"window_budget_cap_usd"`
	SpendUtilizationPct         float64            `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int                `json:"clamped_spend_ring_pct"`
	SupportInterpolationExactOK bool               `json:"support_interpolation_exact_ok"`
	WallisContinuantsExactOK    bool               `json:"wallis_continuants_exact_ok"`
	DenominatorPoleFreeAllOK    bool               `json:"denominator_pole_free_all_ok"`
	AssuranceScorePct           int                `json:"assurance_score_pct"`
	Diagnostic                  string             `json:"diagnostic"`
	CurveAudits                 []ThieleCurveAudit `json:"curve_audits"`
	Verdict                     string             `json:"verdict"`
	GateThieleSafe              bool               `json:"gate_thiele_safe"`
	ProofDigestSHA256           string             `json:"proof_digest_sha256"`
}

// ContinuedFraction holds ordered Thiele support nodes z[0..k-1] and inverted differences a[0..k-1].
type ContinuedFraction struct {
	NodesZ []float64
	Coeffs []float64
}

// EvalWallis evaluates R(x) = P_{k-1}(x) / Q_{k-1}(x) via Wallis-Euler forward continuants,
// returning R(x) and the normalized denominator |Q_{k-1}(x)| / max(|P_{k-1}(x)|, |Q_{k-1}(x)|, 1).
func (cf *ContinuedFraction) EvalWallis(x float64) (val, normAbsDenom float64) {
	m := len(cf.Coeffs)
	if m == 0 {
		return 0, 0
	}
	pPrev, qPrev := 1.0, 0.0
	pCur, qCur := cf.Coeffs[0], 1.0
	for k := 1; k < m; k++ {
		dx := x - cf.NodesZ[k-1]
		pNext := cf.Coeffs[k]*pCur + dx*pPrev
		qNext := cf.Coeffs[k]*qCur + dx*qPrev
		// Rescale continuants to prevent overflow/underflow at higher orders
		scale := math.Max(math.Abs(pNext), math.Abs(qNext))
		if scale > 1e60 || (scale > 0 && scale < 1e-60) {
			pCur /= scale
			qCur /= scale
			pNext /= scale
			qNext /= scale
		}
		pPrev, qPrev = pCur, qCur
		pCur, qCur = pNext, qNext
	}
	if math.Abs(qCur) < 1e-30 {
		return pCur / 1e-30, 0
	}
	denomScale := math.Max(1.0, math.Max(math.Abs(pCur), math.Abs(qCur)))
	return pCur / qCur, math.Abs(qCur) / denomScale
}

// EvalBackward evaluates R(x) via standard backward continued-fraction recurrence.
func (cf *ContinuedFraction) EvalBackward(x float64) float64 {
	m := len(cf.Coeffs)
	if m == 0 {
		return 0
	}
	acc := cf.Coeffs[m-1]
	for k := m - 2; k >= 0; k-- {
		if math.Abs(acc) < 1e-30 {
			acc = 1e-30
		}
		acc = cf.Coeffs[k] + (x-cf.NodesZ[k])/acc
	}
	return acc
}

// FitGreedyThiele builds a greedy adaptive Thiele continued fraction up to maxOrder
// or residual tolerance tol, guarding against zero reciprocal-difference denominators.
func FitGreedyThiele(xs, ys []float64, maxOrder int, tol float64) (*ContinuedFraction, error) {
	n := len(xs)
	if n == 0 || len(ys) != n {
		return nil, errors.New("thiele: xs and ys must have equal non-zero length")
	}
	if maxOrder <= 0 || maxOrder > n {
		maxOrder = n
	}
	if tol <= 0 {
		tol = 1e-12
	}

	used := make([]bool, n)
	// First node: largest |y|
	first := 0
	for i := 1; i < n; i++ {
		if math.Abs(ys[i]) > math.Abs(ys[first]) {
			first = i
		}
	}
	used[first] = true

	cf := &ContinuedFraction{
		NodesZ: []float64{xs[first]},
		Coeffs: []float64{ys[first]},
	}

	// phi[i] stores the current inverted difference at candidate i after incorporating current nodes.
	phi := make([]float64, n)
	copy(phi, ys)

	for step := 1; step < maxOrder; step++ {
		prevZ := cf.NodesZ[step-1]
		prevA := cf.Coeffs[step-1]

		// Pick unused candidate maximizing |y_i - R_{step-1}(x_i)| whose reciprocal difference is well-conditioned.
		bestIdx := -1
		bestRes := -1.0
		for i := 0; i < n; i++ {
			if used[i] {
				continue
			}
			denom := phi[i] - prevA
			if math.Abs(denom) <= 1e-12 {
				continue
			}
			val, _ := cf.EvalWallis(xs[i])
			res := math.Abs(ys[i] - val)
			if res > bestRes {
				bestRes = res
				bestIdx = i
			}
		}
		if bestIdx < 0 || bestRes <= tol {
			break
		}

		// Update inverted differences phi[i] for all remaining unused candidates (including bestIdx)
		for i := 0; i < n; i++ {
			if used[i] {
				continue
			}
			denom := phi[i] - prevA
			if math.Abs(denom) <= 1e-12 {
				used[i] = true
				continue
			}
			phi[i] = (xs[i] - prevZ) / denom
		}

		used[bestIdx] = true
		cf.NodesZ = append(cf.NodesZ, xs[bestIdx])
		cf.Coeffs = append(cf.Coeffs, phi[bestIdx])
	}
	return cf, nil
}

func evalCurveExact(family string, x float64) float64 {
	switch strings.ToLower(strings.TrimSpace(family)) {
	case "logistic_step":
		return 18.0 + 42.0/(1.0+math.Exp(-5.5*x))
	case "rational_tier":
		return (24.0 + 11.0*x + 6.5*x*x) / (1.35 + 0.45*x + 0.85*x*x)
	default: // "runge_pole"
		return 12.0 + 48.0/(1.0+25.0*x*x)
	}
}

func newtonUniformMaxHoldoutErr(family string, a, b float64, order int) float64 {
	if order < 2 {
		order = 2
	}
	nodes := make([]float64, order)
	dd := make([]float64, order)
	for i := 0; i < order; i++ {
		nodes[i] = a + (b-a)*float64(i)/float64(order-1)
		dd[i] = evalCurveExact(family, nodes[i])
	}
	for j := 1; j < order; j++ {
		for i := order - 1; i >= j; i-- {
			dd[i] = (dd[i] - dd[i-1]) / (nodes[i] - nodes[i-j])
		}
	}
	maxErr := 0.0
	const denseN = 200
	for s := 0; s <= denseN; s++ {
		x := a + (b-a)*float64(s)/float64(denseN)
		px := dd[order-1]
		for k := order - 2; k >= 0; k-- {
			px = px*(x-nodes[k]) + dd[k]
		}
		err := math.Abs(evalCurveExact(family, x) - px)
		if err > maxErr {
			maxErr = err
		}
	}
	return maxErr
}

// PresetThieleSpec returns deterministic presets for optimal, margin-warn, and overcap tariff windows.
func PresetThieleSpec(preset, plannerName string) ThieleSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "thiele-contfac-v77"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	makeCurves := func(scale float64) []ThieleCurveSpec {
		return []ThieleCurveSpec{
			{
				CurveName:       "thiele-runge-burst-iad",
				CurveFamily:     "runge_pole",
				DomainMin:       -1.0,
				DomainMax:       1.0,
				CandidateNodesM: 81,
				MaxConvergentsN: 11,
				EvalLoadPoint:   0.22,
				CommittedUnits:  16.0 * scale,
			},
			{
				CurveName:       "thiele-rational-tier-fra",
				CurveFamily:     "rational_tier",
				DomainMin:       -1.0,
				DomainMax:       1.0,
				CandidateNodesM: 81,
				MaxConvergentsN: 9,
				EvalLoadPoint:   0.45,
				CommittedUnits:  21.0 * scale,
			},
			{
				CurveName:       "thiele-logistic-sla-nrt",
				CurveFamily:     "logistic_step",
				DomainMin:       -1.0,
				DomainMax:       1.0,
				CandidateNodesM: 81,
				MaxConvergentsN: 13,
				EvalLoadPoint:   0.35,
				CommittedUnits:  14.0 * scale,
			},
		}
	}

	switch p {
	case "elevated_thiele_margin_warn", "warn":
		return ThieleSpec{
			PlannerName:        name,
			Preset:             "elevated_thiele_margin_warn",
			Curves:             makeCurves(1.36),
			WindowBudgetCapUSD: 2350.0,
		}
	case "critical_thiele_overcap", "overcap", "critical":
		return ThieleSpec{
			PlannerName:        name,
			Preset:             "critical_thiele_overcap",
			Curves:             makeCurves(1.92),
			WindowBudgetCapUSD: 2100.0,
		}
	default:
		return ThieleSpec{
			PlannerName:        name,
			Preset:             "certified_thiele_optimal",
			Curves:             makeCurves(1.0),
			WindowBudgetCapUSD: 2500.0,
		}
	}
}

// SolveThiele executes Thiele (1909) continued-fraction tariff interpolation and certifies
// exact support interpolation, Wallis-Euler continuant parity, and pole-free denominators.
func SolveThiele(spec ThieleSpec) (*ThieleReport, error) {
	if len(spec.Curves) == 0 {
		return nil, errors.New("thiele: curves must be non-empty")
	}
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "thiele-contfac-v77"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "certified_thiele_optimal"
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 2500.0
	}

	allInterpOK := true
	allWallisOK := true
	allPoleFreeOK := true

	var totalConv int
	var maxHoldoutErr, maxPolyErr, totalSpend float64
	minGain := math.MaxFloat64
	audits := make([]ThieleCurveAudit, 0, len(spec.Curves))

	for _, c := range spec.Curves {
		a, b := c.DomainMin, c.DomainMax
		if !(b > a) {
			return nil, errors.New("thiele: domain_max must exceed domain_min")
		}
		mCand := c.CandidateNodesM
		if mCand < 9 {
			mCand = 61
		}
		xs := make([]float64, mCand)
		ys := make([]float64, mCand)
		for i := 0; i < mCand; i++ {
			xs[i] = a + (b-a)*float64(i)/float64(mCand-1)
			ys[i] = evalCurveExact(c.CurveFamily, xs[i])
		}

		maxN := c.MaxConvergentsN
		if maxN <= 0 {
			maxN = 11
		}
		cf, err := FitGreedyThiele(xs, ys, maxN, 1e-12)
		if err != nil {
			return nil, err
		}
		kUsed := len(cf.Coeffs)
		totalConv += kUsed

		maxSupErr := 0.0
		for idx, z := range cf.NodesZ {
			vz, _ := cf.EvalWallis(z)
			errZ := math.Abs(evalCurveExact(c.CurveFamily, z) - vz)
			if errZ > maxSupErr {
				maxSupErr = errZ
			}
			_ = idx
		}
		interpOK := maxSupErr < 1e-8
		if !interpOK {
			allInterpOK = false
		}

		// Dense holdout verification + Wallis vs backward recurrence parity + denominator pole guard
		const denseN = 200
		holdErr := 0.0
		wallisDiff := 0.0
		minDenom := math.MaxFloat64
		for s := 0; s <= denseN; s++ {
			// Offset away from exact nodes by 0.37 step where possible to test true interior points too
			t := (float64(s) + 0.37) / float64(denseN+1)
			x := a + (b-a)*t
			vw, nd := cf.EvalWallis(x)
			vb := cf.EvalBackward(x)
			if nd < minDenom {
				minDenom = nd
			}
			if d := math.Abs(vw - vb); d > wallisDiff {
				wallisDiff = d
			}
			if e := math.Abs(evalCurveExact(c.CurveFamily, x) - vw); e > holdErr {
				holdErr = e
			}
		}
		wallisOK := wallisDiff < 1e-7
		if !wallisOK {
			allWallisOK = false
		}
		poleFreeOK := minDenom > 1e-5
		if !poleFreeOK {
			allPoleFreeOK = false
		}

		polyErr := newtonUniformMaxHoldoutErr(c.CurveFamily, a, b, kUsed)
		denomErr := holdErr
		if denomErr < 1e-15 {
			denomErr = 1e-15
		}
		gain := math.Round((polyErr/denomErr)*10) / 10
		if gain < minGain {
			minGain = gain
		}
		if holdErr > maxHoldoutErr {
			maxHoldoutErr = holdErr
		}
		if polyErr > maxPolyErr {
			maxPolyErr = polyErr
		}

		unitRate, _ := cf.EvalWallis(c.EvalLoadPoint)
		exactRate := evalCurveExact(c.CurveFamily, c.EvalLoadPoint)
		settled := math.Round(unitRate*c.CommittedUnits*100) / 100
		exactSpend := math.Round(exactRate*c.CommittedUnits*100) / 100
		totalSpend += settled

		numDeg := kUsed / 2
		denDeg := (kUsed - 1) / 2
		audits = append(audits, ThieleCurveAudit{
			CurveName:                  c.CurveName,
			ConvergentsUsed:            kUsed,
			RationalTypeDegree:         fmt.Sprintf("(%d,%d)", numDeg, denDeg),
			MinAbsContinuantDenom:      math.Round(minDenom*1e6) / 1e6,
			ThieleMaxSupportErr:        maxSupErr,
			ThieleMaxDenseHoldoutErr:   holdErr,
			NewtonPolySameOrderErr:     polyErr,
			ContinuedFractionGainRatio: gain,
			SettledThieleSpendUSD:      settled,
			ExactReferenceSpendUSD:     exactSpend,
			SupportInterpolatingExact:  interpOK,
			WallisContinuantExactOK:    wallisOK,
			DenominatorPoleFreeOK:      poleFreeOK,
		})
	}

	totalSpend = math.Round(totalSpend*100) / 100
	for i := range audits {
		if totalSpend > 0 {
			sh := int(math.Round((audits[i].SettledThieleSpendUSD / totalSpend) * 100))
			audits[i].ClampedSpendSharePct = max(0, min(100, sh))
		}
	}

	utilPct := math.Round((totalSpend/capUSD)*1000) / 10
	ringPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_THIELE_CONTFAC_OPTIMAL"
	gateSafe := allInterpOK && allWallisOK && allPoleFreeOK
	assurance := 99
	if !gateSafe || totalSpend > capUSD {
		verdict = "CRITICAL_THIELE_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 45
	} else if utilPct >= 85.0 {
		verdict = "WARN_THIELE_BUDGET_MARGIN"
		gateSafe = false
		assurance = 79
	}

	diag := fmt.Sprintf("Thiele(1909) Continued-Fraction: curves=%d conv=%d spend=$%.2f/$%.2f (%.1f%%) min_gain=%.1fx (%s)",
		len(spec.Curves), totalConv, totalSpend, capUSD, utilPct, minGain, verdict)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "thiele-v77|%d|%s|%s|%d|%.2f|%.2f|%s",
		PrimitiveOrdinal, name, preset, totalConv, totalSpend, capUSD, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &ThieleReport{
		PlanID:                      "thl_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		PlannerName:                 name,
		Preset:                      preset,
		CurvesCount:                 len(spec.Curves),
		TotalConvergentsUsed:        totalConv,
		MaxThieleHoldoutAbsErr:      maxHoldoutErr,
		MaxNewtonPolyAbsErr:         maxPolyErr,
		MinGainRatioOverPoly:        minGain,
		TotalSettledSpendUSD:        totalSpend,
		WindowBudgetCapUSD:          capUSD,
		SpendUtilizationPct:         utilPct,
		ClampedSpendRingPct:         ringPct,
		SupportInterpolationExactOK: allInterpOK,
		WallisContinuantsExactOK:    allWallisOK,
		DenominatorPoleFreeAllOK:    allPoleFreeOK,
		AssuranceScorePct:           assurance,
		Diagnostic:                  diag,
		CurveAudits:                 audits,
		Verdict:                     verdict,
		GateThieleSafe:              gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
