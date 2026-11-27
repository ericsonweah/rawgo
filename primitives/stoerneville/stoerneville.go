// Package stoerneville implements J. Stoer & R. Bulirsch's
// (Introduction to Numerical Analysis, Springer, Section 3.4) Neville-Aitken Divided-Difference
// h^2-Step-Size Polynomial Extrapolation Quadrature & Subdiagonal Asymptotic Error Controller
// (584th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package stoerneville

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks stoerneville as the 584th standalone RawGo primitive.
const PrimitiveOrdinal = 584

// ErrInvalidNevilleSpec indicates a malformed Stoer-Neville quadrature specification.
var ErrInvalidNevilleSpec = errors.New("stoerneville: invalid Neville-Aitken h^2 quadrature specification")

// StoerStepSequence is Stoer & Bulirsch's harmonic-even subdivision sequence {2, 4, 6, 8, 12, 16, 24, 32}.
var StoerStepSequence = []int{2, 4, 6, 8, 12, 16, 24, 32}

// IntensityCurve specifies a continuous FinOps billing-rate curve I(t) integrated over [0, SpanT].
type IntensityCurve struct {
	ChannelName string  `json:"channel_name"`
	CurveKind   string  `json:"curve_kind"` // "exp_growth_burst", "cosine_diurnal_wave", "rational_bell_peak", "hyperbolic_decay"
	BaseRateUSD float64 `json:"base_rate_usd"`
	ModAlpha    float64 `json:"mod_alpha"`
	SpanT       float64 `json:"span_t"`
}

// StoerNevilleSpec configures a Wave 90 (584th) Neville-Aitken h^2 quadrature FinOps plan.
type StoerNevilleSpec struct {
	PlannerName        string           `json:"planner_name"`
	Preset             string           `json:"preset"`
	TableauOrderM      int              `json:"tableau_order_m"`
	WindowBudgetCapUSD float64          `json:"window_budget_cap_usd"`
	Curves             []IntensityCurve `json:"curves"`
}

// NevilleChannelAudit captures per-channel Stoer-Neville quadrature accuracy & subdiagonal error-control invariants.
type NevilleChannelAudit struct {
	ChannelName               string  `json:"channel_name"`
	CurveKind                 string  `json:"curve_kind"`
	OrderUsedM                int     `json:"order_used_m"`
	FinestPanelsNM            int     `json:"finest_panels_n_m"`
	CoarseTrapezoidUSD        float64 `json:"coarse_trapezoid_usd"`
	CompositeSimpsonUSD       float64 `json:"composite_simpson_usd"`
	StoerNevilleExtrapolated  float64 `json:"stoer_neville_extrapolated"`
	AnalyticalExactUSD        float64 `json:"analytical_exact_usd"`
	PosterioriSubdiagEstErr   float64 `json:"posteriori_subdiag_est_err"`
	CoarseTrapezoidAbsErr     float64 `json:"coarse_trapezoid_abs_err"`
	CompositeSimpsonAbsErr    float64 `json:"composite_simpson_abs_err"`
	StoerNevilleAbsErr        float64 `json:"stoer_neville_abs_err"`
	GainOverSimpsonRatio      float64 `json:"gain_over_simpson_ratio"`
	PosterioriErrorEnclosesOK bool    `json:"posteriori_error_encloses_ok"`
	OutperformsSimpsonOK      bool    `json:"outperforms_simpson_ok"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
}

// StoerNevilleReport summarizes a certified Wave 90 (584th) Stoer-Neville FinOps quadrature plan.
type StoerNevilleReport struct {
	PlanID                     string                `json:"plan_id"`
	PrimitiveOrdinal           int                   `json:"primitive_ordinal"`
	PlannerName                string                `json:"planner_name"`
	Preset                     string                `json:"preset"`
	ChannelsCount              int                   `json:"channels_count"`
	TableauOrderM              int                   `json:"tableau_order_m"`
	DividedDiffCellsEvaluated  int                   `json:"divided_diff_cells_evaluated"`
	TotalCoarseTrapezoidUSD    float64               `json:"total_coarse_trapezoid_usd"`
	ProjectedIntegralSpendUSD  float64               `json:"projected_integral_spend_usd"`
	WindowBudgetCapUSD         float64               `json:"window_budget_cap_usd"`
	MaxNevilleAbsErr           float64               `json:"max_neville_abs_err"`
	MinGainOverSimpsonRatio    float64               `json:"min_gain_over_simpson_ratio"`
	SpendUtilizationPct        float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                   `json:"clamped_spend_ring_pct"`
	AssuranceScorePct          int                   `json:"assurance_score_pct"`
	PosterioriBoundsAllOK      bool                  `json:"posteriori_bounds_all_ok"`
	NevilleOutperformsAllOK    bool                  `json:"neville_outperforms_all_ok"`
	Diagnostic                 string                `json:"diagnostic"`
	ChannelAudits              []NevilleChannelAudit `json:"channel_audits"`
	Verdict                    string                `json:"verdict"`
	GateStoerNevilleSafe       bool                  `json:"gate_stoer_neville_safe"`
	ProofDigestSHA256          string                `json:"proof_digest_sha256"`
}

func evalIntensity(c IntensityCurve, t float64) float64 {
	switch c.CurveKind {
	case "exp_growth_burst":
		// I(t) = B * exp(alpha * t), exact integral_0^T = (B / alpha) * (exp(alpha*T) - 1)
		return c.BaseRateUSD * math.Exp(c.ModAlpha*t)
	case "cosine_diurnal_wave":
		// I(t) = B * (1 + 0.4 * cos(alpha * t)), exact integral_0^T = B * (T + (0.4/alpha)*sin(alpha*T))
		return c.BaseRateUSD * (1.0 + 0.4*math.Cos(c.ModAlpha*t))
	case "rational_bell_peak":
		// I(t) = B / (1 + (alpha * t)^2), exact integral_0^T = (B / alpha) * atan(alpha * T)
		u := c.ModAlpha * t
		return c.BaseRateUSD / (1.0 + u*u)
	default: // "hyperbolic_decay"
		// I(t) = B / (1 + alpha * t), exact integral_0^T = (B / alpha) * ln(1 + alpha * T)
		return c.BaseRateUSD / (1.0 + c.ModAlpha*t)
	}
}

func exactIntegral(c IntensityCurve) float64 {
	b := c.BaseRateUSD
	a := c.ModAlpha
	t := c.SpanT
	switch c.CurveKind {
	case "exp_growth_burst":
		return (b / a) * (math.Exp(a*t) - 1.0)
	case "cosine_diurnal_wave":
		return b * (t + (0.4/a)*math.Sin(a*t))
	case "rational_bell_peak":
		return (b / a) * math.Atan(a*t)
	default:
		return (b / a) * math.Log(1.0+a*t)
	}
}

func compositeTrapezoid(c IntensityCurve, panels int) float64 {
	h := c.SpanT / float64(panels)
	sum := 0.5 * (evalIntensity(c, 0) + evalIntensity(c, c.SpanT))
	for i := 1; i < panels; i++ {
		sum += evalIntensity(c, float64(i)*h)
	}
	return h * sum
}

func compositeSimpson(c IntensityCurve, evenPanels int) float64 {
	h := c.SpanT / float64(evenPanels)
	sum := evalIntensity(c, 0) + evalIntensity(c, c.SpanT)
	for i := 1; i < evenPanels; i++ {
		w := 2.0
		if i%2 == 1 {
			w = 4.0
		}
		sum += w * evalIntensity(c, float64(i)*h)
	}
	return (h / 3.0) * sum
}

// stoerNevilleExtrapolate constructs the M-row Neville-Aitken polynomial extrapolation tableau
// P[i][k] in x_i = h_i^2 at x = 0, returning P[M-1][M-1], coarse P[0][0], subdiagonal asymptotic
// error estimate |P[M-1][M-1] - P[M-1][M-2]|, and total divided-difference cells evaluated.
func stoerNevilleExtrapolate(c IntensityCurve, orderM int) (best, coarse, subdiagEst float64, cells int) {
	P := make([][]float64, orderM)
	for i := 0; i < orderM; i++ {
		P[i] = make([]float64, i+1)
		P[i][0] = compositeTrapezoid(c, StoerStepSequence[i])
	}
	coarse = P[0][0]

	for i := 1; i < orderM; i++ {
		ni := float64(StoerStepSequence[i])
		for k := 1; k <= i; k++ {
			cells++
			nik := float64(StoerStepSequence[i-k])
			// Ratio of step-size squares: h_{i-k}^2 / h_i^2 = (n_i / n_{i-k})^2
			ratioSq := (ni / nik) * (ni / nik)
			P[i][k] = P[i][k-1] + (P[i][k-1]-P[i-1][k-1])/(ratioSq-1.0)
		}
	}
	best = P[orderM-1][orderM-1]
	subdiagEst = math.Abs(P[orderM-1][orderM-1] - P[orderM-1][orderM-2])
	return best, coarse, subdiagEst, cells
}

// PresetStoerNevilleSpec returns canonical deterministic presets for Wave 90 (584th).
func PresetStoerNevilleSpec(preset, plannerName string) StoerNevilleSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "stoerneville-v94"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "stoer_neville_quadrature_equilibrium"
	}

	switch p {
	case "stoer_neville_quadrature_overcap_breach":
		return StoerNevilleSpec{
			PlannerName:        name,
			Preset:             p,
			TableauOrderM:      8,
			WindowBudgetCapUSD: 980.0,
			Curves: []IntensityCurve{
				{ChannelName: "gpu_burst_pool", CurveKind: "exp_growth_burst", BaseRateUSD: 290.0, ModAlpha: 0.75, SpanT: 1.25},
				{ChannelName: "cdn_diurnal_wave", CurveKind: "cosine_diurnal_wave", BaseRateUSD: 260.0, ModAlpha: 1.40, SpanT: 1.30},
				{ChannelName: "nvme_iops_peak", CurveKind: "rational_bell_peak", BaseRateUSD: 340.0, ModAlpha: 0.90, SpanT: 1.20},
			},
		}
	case "stoer_neville_quadrature_elevated_warn":
		return StoerNevilleSpec{
			PlannerName:        name,
			Preset:             p,
			TableauOrderM:      8,
			WindowBudgetCapUSD: 1080.0,
			Curves: []IntensityCurve{
				{ChannelName: "gpu_burst_pool", CurveKind: "exp_growth_burst", BaseRateUSD: 230.0, ModAlpha: 0.65, SpanT: 1.15},
				{ChannelName: "cdn_diurnal_wave", CurveKind: "cosine_diurnal_wave", BaseRateUSD: 240.0, ModAlpha: 1.30, SpanT: 1.20},
				{ChannelName: "nvme_iops_peak", CurveKind: "rational_bell_peak", BaseRateUSD: 295.0, ModAlpha: 0.85, SpanT: 1.15},
			},
		}
	default:
		p = "stoer_neville_quadrature_equilibrium"
		return StoerNevilleSpec{
			PlannerName:        name,
			Preset:             p,
			TableauOrderM:      8,
			WindowBudgetCapUSD: 1420.0,
			Curves: []IntensityCurve{
				{ChannelName: "gpu_burst_pool", CurveKind: "exp_growth_burst", BaseRateUSD: 195.0, ModAlpha: 0.60, SpanT: 1.10},
				{ChannelName: "cdn_diurnal_wave", CurveKind: "cosine_diurnal_wave", BaseRateUSD: 215.0, ModAlpha: 1.25, SpanT: 1.15},
				{ChannelName: "nvme_iops_peak", CurveKind: "rational_bell_peak", BaseRateUSD: 260.0, ModAlpha: 0.80, SpanT: 1.10},
				{ChannelName: "archive_cold_tier", CurveKind: "hyperbolic_decay", BaseRateUSD: 180.0, ModAlpha: 0.70, SpanT: 1.10},
			},
		}
	}
}

// SolveStoerNeville executes Wave 90 (584th) Stoer-Bulirsch Neville-Aitken h^2 quadrature certification.
func SolveStoerNeville(spec StoerNevilleSpec) (*StoerNevilleReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "stoerneville-v94"
	}
	orderM := spec.TableauOrderM
	if orderM <= 0 {
		orderM = 8
	}
	if orderM < 3 || orderM > len(StoerStepSequence) || len(spec.Curves) == 0 || spec.WindowBudgetCapUSD <= 0 {
		return nil, ErrInvalidNevilleSpec
	}

	var (
		audits             = make([]NevilleChannelAudit, 0, len(spec.Curves))
		totalCells         int
		totalCoarseUSD     float64
		projectedUSD       float64
		maxNevilleErr      float64
		minGainOverSimpson = math.MaxFloat64
		postAllOK          = true
		beatsAllOK         = true
	)

	for _, c := range spec.Curves {
		if strings.TrimSpace(c.ChannelName) == "" || c.BaseRateUSD <= 0 || c.ModAlpha <= 0 || c.SpanT <= 0 {
			return nil, ErrInvalidNevilleSpec
		}
		nevVal, coarseVal, postEst, cells := stoerNevilleExtrapolate(c, orderM)
		simpVal := compositeSimpson(c, 4) // 4 panels classical Simpson 1/3 baseline
		exactVal := exactIntegral(c)

		trapErr := math.Abs(coarseVal - exactVal)
		simpErr := math.Abs(simpVal - exactVal)
		nevErr := math.Abs(nevVal - exactVal)

		denom := math.Max(nevErr, 1e-16)
		gainSimp := simpErr / denom

		// Stoer-Bulirsch asymptotic subdiagonal enclosure modulo IEEE-754 float64 rounding floor:
		// once |P_{m,m} - P_{m,m-1}| reaches O(eps_mach * |I|), hardware rounding bounds residual ULPs.
		roundFloor := 32.0 * 2.220446049250313e-16 * math.Max(1.0, math.Abs(exactVal))
		postOK := nevErr <= math.Max(4.0*postEst, roundFloor)
		beatsOK := nevErr < simpErr && nevErr < 1e-11

		if !postOK {
			postAllOK = false
		}
		if !beatsOK {
			beatsAllOK = false
		}
		if nevErr > maxNevilleErr {
			maxNevilleErr = nevErr
		}
		if gainSimp < minGainOverSimpson {
			minGainOverSimpson = gainSimp
		}

		totalCells += cells
		totalCoarseUSD += coarseVal
		projectedUSD += nevVal

		audits = append(audits, NevilleChannelAudit{
			ChannelName:               c.ChannelName,
			CurveKind:                 c.CurveKind,
			OrderUsedM:                orderM,
			FinestPanelsNM:            StoerStepSequence[orderM-1],
			CoarseTrapezoidUSD:        math.Round(coarseVal*1e4) / 1e4,
			CompositeSimpsonUSD:       math.Round(simpVal*1e4) / 1e4,
			StoerNevilleExtrapolated:  math.Round(nevVal*1e6) / 1e6,
			AnalyticalExactUSD:        math.Round(exactVal*1e6) / 1e6,
			PosterioriSubdiagEstErr:   postEst,
			CoarseTrapezoidAbsErr:     trapErr,
			CompositeSimpsonAbsErr:    simpErr,
			StoerNevilleAbsErr:        nevErr,
			GainOverSimpsonRatio:      math.Round(gainSimp*100) / 100,
			PosterioriErrorEnclosesOK: postOK,
			OutperformsSimpsonOK:      beatsOK,
		})
	}

	for i := range audits {
		if projectedUSD > 0 {
			audits[i].ClampedSpendSharePct = int(math.Round(math.Min(100, math.Max(0, (audits[i].StoerNevilleExtrapolated/projectedUSD)*100))))
		}
	}

	totalCoarseUSD = math.Round(totalCoarseUSD*100) / 100
	projectedUSD = math.Round(projectedUSD*100) / 100
	utilPct := math.Round((projectedUSD/spec.WindowBudgetCapUSD)*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(0, utilPct))))

	verdict := "EQUILIBRIUM_CERTIFIED"
	gateSafe := false
	assurance := 100
	var diag string
	if !postAllOK || !beatsAllOK || projectedUSD > spec.WindowBudgetCapUSD {
		verdict = "BUDGET_CAP_BREACH"
		gateSafe = false
		assurance = 25
		diag = fmt.Sprintf("StoerNeville(584th) cap breach on %s: projected=$%.2f > cap=$%.2f (maxErr=%.2e)",
			name, projectedUSD, spec.WindowBudgetCapUSD, maxNevilleErr)
	} else if utilPct >= 82.0 {
		verdict = "ELEVATED_QUADRATURE_WARN"
		gateSafe = true
		assurance = 82
		diag = fmt.Sprintf("StoerNeville(584th) elevated spend on %s: $%.2f / $%.2f (%.1f%%, minSimpGain=%.0fx)",
			name, projectedUSD, spec.WindowBudgetCapUSD, utilPct, minGainOverSimpson)
	} else {
		verdict = "EQUILIBRIUM_CERTIFIED"
		gateSafe = true
		assurance = 100
		diag = fmt.Sprintf("StoerNeville(584th) certified %d curves: $%.2f / $%.2f (maxErr=%.2e, minSimpGain=%.0fx)",
			len(spec.Curves), projectedUSD, spec.WindowBudgetCapUSD, maxNevilleErr, minGainOverSimpson)
	}

	canon := fmt.Sprintf("stoerneville:584|%s|%s|%d|%d|%.2f|%.2f|%v|%v|%s",
		name, spec.Preset, len(spec.Curves), totalCells, projectedUSD, spec.WindowBudgetCapUSD,
		postAllOK, beatsAllOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &StoerNevilleReport{
		PlanID:                    "stn_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               name,
		Preset:                    spec.Preset,
		ChannelsCount:             len(spec.Curves),
		TableauOrderM:             orderM,
		DividedDiffCellsEvaluated: totalCells,
		TotalCoarseTrapezoidUSD:   totalCoarseUSD,
		ProjectedIntegralSpendUSD: projectedUSD,
		WindowBudgetCapUSD:        spec.WindowBudgetCapUSD,
		MaxNevilleAbsErr:          maxNevilleErr,
		MinGainOverSimpsonRatio:   math.Round(minGainOverSimpson*100) / 100,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       clampedRing,
		AssuranceScorePct:         assurance,
		PosterioriBoundsAllOK:     postAllOK,
		NevilleOutperformsAllOK:   beatsAllOK,
		Diagnostic:                diag,
		ChannelAudits:             audits,
		Verdict:                   verdict,
		GateStoerNevilleSafe:      gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
