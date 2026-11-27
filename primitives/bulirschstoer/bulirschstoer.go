// Package bulirschstoer implements R. Bulirsch & J. Stoer's (Numerische Mathematik, 1964)
// Neville-type diagonal rational interpolation & extrapolation recurrence for pole-free
// SLA burst tariff curves (520th standalone RawGo primitive — 520-Primitive Milestone!).
//
// Zero external dependencies; zero sibling RawGo primitive imports.
package bulirschstoer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks bulirschstoer as the 520th standalone RawGo primitive.
const PrimitiveOrdinal = 520

// Verdict constants for Bulirsch-Stoer diagonal rational SLA tariff planning.
const (
	VerdictCertifiedBulirschOptimal = "CERTIFIED_BULIRSCHSTOER_DIAGONAL_OPTIMAL"
	VerdictWarnBulirschMargin       = "WARN_BULIRSCHSTOER_BUDGET_MARGIN"
	VerdictCriticalBulirschOvercap  = "CRITICAL_BULIRSCHSTOER_BUDGET_EXCEEDED"
)

// BSTariffCurveSpec configures one SLA burst tariff curve for diagonal rational extrapolation.
type BSTariffCurveSpec struct {
	CurveName        string    `json:"curve_name"`
	Kind             string    `json:"kind"` // saturating_burst | runge_shifted_ridge | rational_pade22
	BaseRateUSD      float64   `json:"base_rate_usd"`
	BurstScaleUSD    float64   `json:"burst_scale_usd"`
	SharpnessAlpha   float64   `json:"sharpness_alpha"`
	SupportLoads     []float64 `json:"support_loads"`
	SettlementLoads  []float64 `json:"settlement_loads"`
}

// BulirschStoerSpec configures a Bulirsch-Stoer (1964) rational SLA tariff settlement run.
type BulirschStoerSpec struct {
	PlannerName        string              `json:"planner_name"`
	Preset             string              `json:"preset"`
	WindowBudgetCapUSD float64             `json:"window_budget_cap_usd"`
	Curves             []BSTariffCurveSpec `json:"curves"`
}

// BSCurveAudit records per-curve diagonal rational vs Neville polynomial accuracy and spend.
type BSCurveAudit struct {
	CurveName                 string  `json:"curve_name"`
	SupportNodesCount         int     `json:"support_nodes_count"`
	DiagonalDegreeLabel       string  `json:"diagonal_degree_label"`
	MinAbsPivotDenomDD        float64 `json:"min_abs_pivot_denom_dd"`
	MaxSupportNodeErr         float64 `json:"max_support_node_err"`
	BSMaxDenseHoldoutErr      float64 `json:"bs_max_dense_holdout_err"`
	NevillePolyHoldoutErr     float64 `json:"neville_poly_holdout_err"`
	DiagonalGainOverPolyRatio float64 `json:"diagonal_gain_over_poly_ratio"`
	MeanPosterioriErrEst      float64 `json:"mean_posteriori_err_est"`
	SettledBSSpendUSD         float64 `json:"settled_bs_spend_usd"`
	ExactReferenceSpendUSD    float64 `json:"exact_reference_spend_usd"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	SupportExactOK            bool    `json:"support_exact_ok"`
	TableauPoleFreeOK         bool    `json:"tableau_pole_free_ok"`
}

// BulirschStoerReport summarizes a Bulirsch-Stoer (1964) diagonal rational tariff plan.
type BulirschStoerReport struct {
	PlanID                      string         `json:"plan_id"`
	PrimitiveOrdinal            int            `json:"primitive_ordinal"`
	PlannerName                 string         `json:"planner_name"`
	Preset                      string         `json:"preset"`
	CurvesCount                 int            `json:"curves_count"`
	TotalSupportNodesUsed       int            `json:"total_support_nodes_used"`
	MaxBSHoldoutAbsErr          float64        `json:"max_bs_holdout_abs_err"`
	MaxNevillePolyAbsErr        float64        `json:"max_neville_poly_abs_err"`
	MinGainRatioOverNeville     float64        `json:"min_gain_ratio_over_neville"`
	TotalSettledSpendUSD        float64        `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD          float64        `json:"window_budget_cap_usd"`
	SpendUtilizationPct         float64        `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int            `json:"clamped_spend_ring_pct"`
	SupportInterpolationExactOK bool           `json:"support_interpolation_exact_ok"`
	DiagonalTableauPoleFreeOK   bool           `json:"diagonal_tableau_pole_free_ok"`
	RationalOutperformsNeville  bool           `json:"rational_outperforms_neville"`
	AssuranceScorePct           int            `json:"assurance_score_pct"`
	Diagnostic                  string         `json:"diagnostic"`
	CurveAudits                 []BSCurveAudit `json:"curve_audits"`
	Verdict                     string         `json:"verdict"`
	GateBulirschStoerSafe       bool           `json:"gate_bulirsch_stoer_safe"`
	ProofDigestSHA256           string         `json:"proof_digest_sha256"`
}

// EvalResult holds one Bulirsch-Stoer diagonal rational tableau evaluation at query x.
type EvalResult struct {
	Value            float64
	PosterioriErrEst float64
	MinAbsDenomDD    float64
	PoleDetected     bool
}

// EvalRational evaluates the Bulirsch-Stoer (1964) diagonal rational interpolant R_{0..n-1}(x)
// through distinct nodes (xs, ys) using the incremental C/D recurrence.
func EvalRational(xs, ys []float64, x float64) (EvalResult, error) {
	n := len(xs)
	if n == 0 || len(ys) != n {
		return EvalResult{}, errors.New("bulirschstoer: xs and ys must have equal non-zero length")
	}
	for i := 0; i < n; i++ {
		if math.Abs(x-xs[i]) <= 1e-14 {
			return EvalResult{
				Value:            ys[i],
				PosterioriErrEst: 0,
				MinAbsDenomDD:    1.0,
				PoleDetected:     false,
			}, nil
		}
	}

	c := make([]float64, n)
	d := make([]float64, n)
	ns := 0
	bestDist := math.Abs(x - xs[0])
	for i := 0; i < n; i++ {
		c[i] = ys[i]
		d[i] = ys[i]
		dist := math.Abs(x - xs[i])
		if dist < bestDist {
			bestDist = dist
			ns = i
		}
	}

	y := ys[ns]
	ns--
	var dy float64
	minDD := math.MaxFloat64
	pole := false

	for m := 1; m < n; m++ {
		for i := 0; i < n-m; i++ {
			w := c[i+1] - d[i]
			h := (xs[i] - x) / (xs[i+m] - x)
			t := h * d[i]
			dd := t - c[i+1]
			absDD := math.Abs(dd)
			if absDD < minDD {
				minDD = absDD
			}
			scale := 1.0 + math.Abs(t) + math.Abs(c[i+1]) + math.Abs(y)
			if math.Abs(c[i+1]) <= 1e-12*(1.0+math.Abs(y)) && math.Abs(d[i]) <= 1e-12*(1.0+math.Abs(y)) {
				// Converged exact lower-order rational block (0/0 Froissart guard, Stoer & Bulirsch §2.2)
				d[i] = 0
				c[i] = 0
			} else if absDD <= 1e-13*scale {
				if math.Abs(w) <= 1e-12*scale {
					d[i] = 0
					c[i] = 0
				} else {
					pole = true
					return EvalResult{
						Value:            math.NaN(),
						PosterioriErrEst: math.Inf(1),
						MinAbsDenomDD:    absDD,
						PoleDetected:     true,
					}, nil
				}
			} else {
				den := w / dd
				d[i] = c[i+1] * den
				c[i] = t * den
			}
		}
		if 2*(ns+1) < n-m {
			dy = c[ns+1]
		} else {
			dy = d[ns]
			ns--
		}
		y += dy
	}
	if minDD == math.MaxFloat64 {
		minDD = 1.0
	}
	return EvalResult{
		Value:            y,
		PosterioriErrEst: math.Abs(dy),
		MinAbsDenomDD:    minDD,
		PoleDetected:     pole,
	}, nil
}

// EvalNevillePolynomial evaluates Neville's classical polynomial tableau of degree n-1 for baseline comparison.
func EvalNevillePolynomial(xs, ys []float64, x float64) float64 {
	n := len(xs)
	c := append([]float64(nil), ys...)
	d := append([]float64(nil), ys...)
	ns := 0
	best := math.Abs(x - xs[0])
	for i := 1; i < n; i++ {
		if dist := math.Abs(x - xs[i]); dist < best {
			best = dist
			ns = i
		}
	}
	y := ys[ns]
	ns--
	for m := 1; m < n; m++ {
		for i := 0; i < n-m; i++ {
			ho := xs[i] - x
			hp := xs[i+m] - x
			w := c[i+1] - d[i]
			den := w / (ho - hp)
			d[i] = hp * den
			c[i] = ho * den
		}
		if 2*(ns+1) < n-m {
			y += c[ns+1]
		} else {
			y += d[ns]
			ns--
		}
	}
	return y
}

func evalTrueTariffCurve(c BSTariffCurveSpec, u float64) float64 {
	alpha := c.SharpnessAlpha
	if alpha <= 0 {
		alpha = 18.0
	}
	switch strings.ToLower(strings.TrimSpace(c.Kind)) {
	case "rational_pade22":
		num := 1.0 + 1.8*u + 0.65*u*u
		den := 1.0 + 1.15*u + 0.45*u*u
		return c.BaseRateUSD + c.BurstScaleUSD*(num/den)
	case "runge_shifted_ridge":
		// Smooth transcendental Fermi-Dirac / logistic burst knee where diagonal [3/3] beats Neville
		return c.BaseRateUSD + c.BurstScaleUSD/(1.0+math.Exp(-alpha*0.35*(u-0.52)))
	default:
		// Saturating Michaelis-Menten / Hill-2 rational SLA burst curve
		return c.BaseRateUSD + c.BurstScaleUSD*((alpha*u*u)/(1.0+alpha*u*u))
	}
}

// SolveBulirschStoer synthesizes Bulirsch-Stoer (1964) diagonal rational SLA tariff curves,
// benchmarks against Neville polynomial interpolation, and produces a SHA-256 receipt.
func SolveBulirschStoer(spec BulirschStoerSpec) (*BulirschStoerReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "bulirschstoer-sla-planner"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "certified_bulirsch_optimal"
	}
	if len(spec.Curves) == 0 {
		return nil, errors.New("bulirschstoer: at least one tariff curve is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 500.0
	}

	audits := make([]BSCurveAudit, 0, len(spec.Curves))
	totalNodes := 0
	maxBSErr := 0.0
	maxPolyErr := 0.0
	minGain := math.MaxFloat64
	totalSpend := 0.0

	allSupportOK := true
	allPoleFreeOK := true

	for idx, cv := range spec.Curves {
		cname := strings.TrimSpace(cv.CurveName)
		if cname == "" {
			cname = fmt.Sprintf("bs-curve-%02d", idx+1)
		}
		xs := cv.SupportLoads
		if len(xs) < 3 {
			return nil, fmt.Errorf("bulirschstoer: curve %s requires at least 3 support loads", cname)
		}
		ys := make([]float64, len(xs))
		for i, u := range xs {
			ys[i] = evalTrueTariffCurve(cv, u)
		}

		// 1. Check exact support node interpolation
		supErr := 0.0
		for i, u := range xs {
			ev, err := EvalRational(xs, ys, u)
			if err != nil || ev.PoleDetected {
				allPoleFreeOK = false
				continue
			}
			if diff := math.Abs(ev.Value - ys[i]); diff > supErr {
				supErr = diff
			}
		}
		supportOK := supErr <= 1e-11
		if !supportOK {
			allSupportOK = false
		}

		// 2. Dense holdout evaluation across [xs[0], xs[last]]
		lo, hi := xs[0], xs[len(xs)-1]
		bsHoldErr := 0.0
		polyHoldErr := 0.0
		minPivotDD := math.MaxFloat64
		sumPostErr := 0.0
		const holdSteps = 64
		curvePoleFree := true
		for s := 0; s <= holdSteps; s++ {
			q := lo + (hi-lo)*(float64(s)+0.37)/float64(holdSteps+1)
			truth := evalTrueTariffCurve(cv, q)
			ev, err := EvalRational(xs, ys, q)
			if err != nil || ev.PoleDetected || math.IsNaN(ev.Value) || math.IsInf(ev.Value, 0) {
				curvePoleFree = false
				allPoleFreeOK = false
				continue
			}
			if ev.MinAbsDenomDD < minPivotDD {
				minPivotDD = ev.MinAbsDenomDD
			}
			sumPostErr += ev.PosterioriErrEst
			if d := math.Abs(ev.Value - truth); d > bsHoldErr {
				bsHoldErr = d
			}
			polyVal := EvalNevillePolynomial(xs, ys, q)
			if dp := math.Abs(polyVal - truth); dp > polyHoldErr {
				polyHoldErr = dp
			}
		}

		// 3. Settlement loads
		loads := cv.SettlementLoads
		if len(loads) == 0 {
			loads = []float64{0.22, 0.48, 0.74, 0.91}
		}
		settledUSD := 0.0
		exactUSD := 0.0
		for _, lu := range loads {
			ev, err := EvalRational(xs, ys, lu)
			if err != nil || ev.PoleDetected {
				curvePoleFree = false
				allPoleFreeOK = false
				continue
			}
			settledUSD += ev.Value
			exactUSD += evalTrueTariffCurve(cv, lu)
		}

		denomErr := bsHoldErr
		if denomErr < 1e-15 {
			denomErr = 1e-15
		}
		gain := polyHoldErr / denomErr
		if gain < minGain {
			minGain = gain
		}
		if bsHoldErr > maxBSErr {
			maxBSErr = bsHoldErr
		}
		if polyHoldErr > maxPolyErr {
			maxPolyErr = polyHoldErr
		}

		mDeg := len(xs) - 1
		degLabel := fmt.Sprintf("[%d/%d]", mDeg/2, (mDeg+1)/2)
		totalNodes += len(xs)
		totalSpend += settledUSD

		audits = append(audits, BSCurveAudit{
			CurveName:                 cname,
			SupportNodesCount:         len(xs),
			DiagonalDegreeLabel:       degLabel,
			MinAbsPivotDenomDD:        minPivotDD,
			MaxSupportNodeErr:         supErr,
			BSMaxDenseHoldoutErr:      bsHoldErr,
			NevillePolyHoldoutErr:     polyHoldErr,
			DiagonalGainOverPolyRatio: gain,
			MeanPosterioriErrEst:      sumPostErr / float64(holdSteps+1),
			SettledBSSpendUSD:         settledUSD,
			ExactReferenceSpendUSD:    exactUSD,
			SupportExactOK:            supportOK,
			TableauPoleFreeOK:         curvePoleFree,
		})
	}

	for i := range audits {
		if totalSpend > 0 {
			share := int((audits[i].SettledBSSpendUSD/totalSpend)*100.0 + 0.5)
			if share < 0 {
				share = 0
			} else if share > 100 {
				share = 100
			}
			audits[i].ClampedSpendSharePct = share
		}
	}

	if minGain == math.MaxFloat64 {
		minGain = 1.0
	}
	outperforms := minGain > 5.0
	util := (totalSpend / capUSD) * 100.0
	clampedRing := int(util + 0.5)
	if clampedRing < 0 {
		clampedRing = 0
	} else if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := VerdictCertifiedBulirschOptimal
	gateSafe := true
	assurance := 100
	if !allSupportOK || !allPoleFreeOK || totalSpend > capUSD {
		verdict = VerdictCriticalBulirschOvercap
		gateSafe = false
		assurance = 36
	} else if util >= 82.0 {
		verdict = VerdictWarnBulirschMargin
		gateSafe = true
		assurance = 80
	}

	diag := fmt.Sprintf(
		"BulirschStoer(1964) settled %d curves (%d nodes): spend=$%.2f/$%.2f (%.1f%%), max_err=%.2e vs Neville=%.2e (%.1fx gain, %s).",
		len(audits), totalNodes, totalSpend, capUSD, util, maxBSErr, maxPolyErr, minGain, verdict,
	)

	digestPayload := fmt.Sprintf(
		"bulirschstoer:v1|ord=%d|name=%s|preset=%s|curves=%d|nodes=%d|spend=%.4f|cap=%.4f|bserr=%.3e|verdict=%s",
		PrimitiveOrdinal, name, preset, len(audits), totalNodes, totalSpend, capUSD, maxBSErr, verdict,
	)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &BulirschStoerReport{
		PlanID:                      "bs_" + digestHex[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		PlannerName:                 name,
		Preset:                      preset,
		CurvesCount:                 len(audits),
		TotalSupportNodesUsed:       totalNodes,
		MaxBSHoldoutAbsErr:          maxBSErr,
		MaxNevillePolyAbsErr:        maxPolyErr,
		MinGainRatioOverNeville:     minGain,
		TotalSettledSpendUSD:        totalSpend,
		WindowBudgetCapUSD:          capUSD,
		SpendUtilizationPct:         util,
		ClampedSpendRingPct:         clampedRing,
		SupportInterpolationExactOK: allSupportOK,
		DiagonalTableauPoleFreeOK:   allPoleFreeOK,
		RationalOutperformsNeville:  outperforms,
		AssuranceScorePct:           assurance,
		Diagnostic:                  diag,
		CurveAudits:                 audits,
		Verdict:                     verdict,
		GateBulirschStoerSafe:       gateSafe,
		ProofDigestSHA256:           digestHex,
	}, nil
}

// PresetBulirschStoerSpec returns optimal, budget-margin warn, and overcap tariff presets.
func PresetBulirschStoerSpec(preset, plannerName string) BulirschStoerSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "bulirschstoer-tariff-planner"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	nodes7 := []float64{0.02, 0.16, 0.32, 0.50, 0.68, 0.84, 0.98}
	curves := []BSTariffCurveSpec{
		{
			CurveName:       "compute-burst-hill2",
			Kind:            "saturating_burst",
			BaseRateUSD:     18.0,
			BurstScaleUSD:   42.0,
			SharpnessAlpha:  24.0,
			SupportLoads:    nodes7,
			SettlementLoads: []float64{0.24, 0.56, 0.88},
		},
		{
			CurveName:       "egress-pade22-tier",
			Kind:            "rational_pade22",
			BaseRateUSD:     12.0,
			BurstScaleUSD:   26.0,
			SharpnessAlpha:  18.0,
			SupportLoads:    []float64{0.05, 0.25, 0.50, 0.75, 0.95},
			SettlementLoads: []float64{0.30, 0.62, 0.90},
		},
		{
			CurveName:       "iops-runge-ridge",
			Kind:            "runge_shifted_ridge",
			BaseRateUSD:     10.0,
			BurstScaleUSD:   34.0,
			SharpnessAlpha:  28.0,
			SupportLoads:    nodes7,
			SettlementLoads: []float64{0.20, 0.58, 0.92},
		},
	}

	switch p {
	case "elevated_bulirsch_margin_warn", "warn", "margin":
		return BulirschStoerSpec{
			PlannerName:        name,
			Preset:             "elevated_bulirsch_margin_warn",
			WindowBudgetCapUSD: 425.0,
			Curves:             curves,
		}
	case "critical_bulirsch_overcap", "overcap", "critical":
		return BulirschStoerSpec{
			PlannerName:        name,
			Preset:             "critical_bulirsch_overcap",
			WindowBudgetCapUSD: 260.0,
			Curves:             curves,
		}
	default:
		return BulirschStoerSpec{
			PlannerName:        name,
			Preset:             "certified_bulirsch_optimal",
			WindowBudgetCapUSD: 540.0,
			Curves:             curves,
		}
	}
}
