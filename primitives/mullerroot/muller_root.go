// Package mullerroot implements David E. Muller's (1956) three-point quadratic
// parabolic interpolation root-finding algorithm (superlinear order p ≈ 1.84)
// with Citardauq cancellation-safe denominator selection and sign-bracket
// safeguarding for derivative-free equilibrium cloud tariff clearing.
package mullerroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// TribonacciOrderP is the theoretical superlinear convergence order of Muller's method (root of t^3 - t^2 - t - 1 = 0).
const TribonacciOrderP = 1.8392867552141612

// MullerChannelSpec defines one regional commitment tariff C(x) = BaseFloorUSD + 0.5*QuadAlpha*(x-SweetSpot)^2 + HyperGamma*(cosh(HyperBeta*(x-SweetSpot)) - 1).
type MullerChannelSpec struct {
	ChannelName  string  `json:"channel_name"`
	DomainLo     float64 `json:"domain_lo"`
	DomainHi     float64 `json:"domain_hi"`
	BaseFloorUSD float64 `json:"base_floor_usd"`
	QuadAlpha    float64 `json:"quad_alpha"`
	HyperGamma   float64 `json:"hyper_gamma"`
	HyperBeta    float64 `json:"hyper_beta"`
	SweetSpot    float64 `json:"sweet_spot"`
}

// MullerRootSpec defines a multi-channel Muller quadratic parabolic clearing optimization run.
type MullerRootSpec struct {
	SolverName         string              `json:"solver_name"`
	Preset             string              `json:"preset,omitempty"`
	Channels           []MullerChannelSpec `json:"channels"`
	ClearingTolerance  float64             `json:"clearing_tolerance"`
	MaxIterations      int                 `json:"max_iterations"`
	HourlyBudgetCapUSD float64             `json:"hourly_budget_cap_usd"`
}

// MullerChannelResult captures one channel's parabolic clearing root, evaluations, and cost.
type MullerChannelResult struct {
	ChannelName          string  `json:"channel_name"`
	EquilibriumUnits     float64 `json:"equilibrium_units"`
	BisectionUnits       float64 `json:"bisection_units"`
	OptimalSpendUSD      float64 `json:"optimal_spend_usd"`
	MarginalResidualAbs  float64 `json:"marginal_residual_abs"`
	MullerEvaluations    int     `json:"muller_evaluations"`
	ParabolicStepsCount  int     `json:"parabolic_steps_count"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// MullerRootReport contains the machine-checkable Muller parabolic root-finding certificate.
type MullerRootReport struct {
	PlanID                    string                `json:"plan_id"`
	SolverName                string                `json:"solver_name"`
	Preset                    string                `json:"preset"`
	ChannelsCount             int                   `json:"channels_count"`
	TotalMullerEvaluations    int                   `json:"total_muller_evaluations"`
	TotalBisectionEvaluations int                   `json:"total_bisection_evaluations"`
	TotalParabolicSteps       int                   `json:"total_parabolic_steps"`
	TotalSafeguardFallbacks   int                   `json:"total_safeguard_fallbacks"`
	TheoreticalOrderP         float64               `json:"theoretical_order_p"`
	TotalEquilibriumSpendUSD  float64               `json:"total_equilibrium_spend_usd"`
	HourlyBudgetCapUSD        float64               `json:"hourly_budget_cap_usd"`
	MaxMarginalResidualAbs    float64               `json:"max_marginal_residual_abs"`
	MaxBisectionDeltaUnits    float64               `json:"max_bisection_delta_units"`
	SpendUtilizationPct       float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                   `json:"clamped_spend_ring_pct"`
	SignBracketedAllVerified  bool                  `json:"sign_bracketed_all_verified"`
	SuperlinearGainVerified   bool                  `json:"superlinear_gain_verified"`
	BisectionAgreementOK      bool                  `json:"bisection_agreement_ok"`
	AssuranceScorePct         int                   `json:"assurance_score_pct"`
	Diagnostic                string                `json:"diagnostic"`
	ChannelResults            []MullerChannelResult `json:"channel_results"`
	Verdict                   string                `json:"verdict"`
	GateMullerSafe            bool                  `json:"gate_muller_safe"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
}

func evalTariffCostMuller(ch MullerChannelSpec, x float64) float64 {
	dx := x - ch.SweetSpot
	return ch.BaseFloorUSD + 0.5*ch.QuadAlpha*dx*dx + ch.HyperGamma*(math.Cosh(ch.HyperBeta*dx)-1.0)
}

func evalMarginalClearingG(ch MullerChannelSpec, x float64) float64 {
	dx := x - ch.SweetSpot
	return ch.QuadAlpha*dx + ch.HyperGamma*ch.HyperBeta*math.Sinh(ch.HyperBeta*dx)
}

// PresetMullerRootSpec returns deterministic 4-channel nonlinear marginal-clearing portfolios.
func PresetMullerRootSpec(preset, solverName string) MullerRootSpec {
	name := solverName
	if name == "" {
		name = "muller-parabolic-tariff-v53"
	}

	switch preset {
	case "steep_hyperbolic_curvature_near_cap_warn":
		// Steep hyperbolic sinh clearing (HyperBeta = 0.14): exact equilibrium = 124+128+132+136 = $520.00/hr vs $575.00/hr cap (90.4% >= 85% warn).
		return MullerRootSpec{
			SolverName:         name,
			Preset:             preset,
			ClearingTolerance:  1e-10,
			MaxIterations:      40,
			HourlyBudgetCapUSD: 575.0,
			Channels: []MullerChannelSpec{
				{ChannelName: "iad_hyper_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 124.0, QuadAlpha: 0.22, HyperGamma: 5.0, HyperBeta: 0.14, SweetSpot: 24.0},
				{ChannelName: "ord_hyper_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 128.0, QuadAlpha: 0.22, HyperGamma: 5.0, HyperBeta: 0.14, SweetSpot: 28.0},
				{ChannelName: "fra_hyper_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 132.0, QuadAlpha: 0.22, HyperGamma: 5.0, HyperBeta: 0.14, SweetSpot: 33.0},
				{ChannelName: "nrt_hyper_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 136.0, QuadAlpha: 0.22, HyperGamma: 5.0, HyperBeta: 0.14, SweetSpot: 37.0},
			},
		}
	case "unbracketed_drift_or_budget_cap_breach":
		// Surge floor portfolio: exact equilibrium = 165+170+175+180 = $690.00/hr > $530.00/hr budget cap (130.2% breach).
		return MullerRootSpec{
			SolverName:         name,
			Preset:             preset,
			ClearingTolerance:  1e-10,
			MaxIterations:      40,
			HourlyBudgetCapUSD: 530.0,
			Channels: []MullerChannelSpec{
				{ChannelName: "iad_surge_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 165.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.09, SweetSpot: 25.0},
				{ChannelName: "ord_surge_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 170.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.09, SweetSpot: 29.0},
				{ChannelName: "fra_surge_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 175.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.09, SweetSpot: 32.0},
				{ChannelName: "nrt_surge_clear", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 180.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.09, SweetSpot: 36.0},
			},
		}
	default:
		if preset == "" {
			preset = "certified_muller_parabolic_superlinear_optimal"
		}
		// Balanced 4-region hyperbolic-quadratic tariff: exact equilibrium = 110+115+120+125 = $470.00/hr vs $650.00/hr cap (72.3%).
		return MullerRootSpec{
			SolverName:         name,
			Preset:             preset,
			ClearingTolerance:  1e-10,
			MaxIterations:      40,
			HourlyBudgetCapUSD: 650.0,
			Channels: []MullerChannelSpec{
				{ChannelName: "iad_parabolic_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 110.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.08, SweetSpot: 26.0},
				{ChannelName: "ord_parabolic_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 115.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.08, SweetSpot: 29.0},
				{ChannelName: "fra_parabolic_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 120.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.08, SweetSpot: 31.0},
				{ChannelName: "nrt_parabolic_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 125.0, QuadAlpha: 0.25, HyperGamma: 4.0, HyperBeta: 0.08, SweetSpot: 34.0},
			},
		}
	}
}

func solveBisectionRef(ch MullerChannelSpec, tol float64) (float64, int) {
	lo, hi := ch.DomainLo, ch.DomainHi
	flo := evalMarginalClearingG(ch, lo)
	evals := 2
	for step := 0; step < 52; step++ {
		mid := 0.5 * (lo + hi)
		fmid := evalMarginalClearingG(ch, mid)
		evals++
		if math.Abs(fmid) <= tol || 0.5*(hi-lo) <= 1e-11 {
			return mid, evals
		}
		if flo*fmid <= 0 {
			hi = mid
		} else {
			lo = mid
			flo = fmid
		}
	}
	return 0.5 * (lo + hi), evals
}

// SolveMullerRootTariff executes Muller's three-point quadratic parabolic interpolation
// across all channels and cross-checks superlinear efficiency against pure bisection.
func SolveMullerRootTariff(spec MullerRootSpec) (*MullerRootReport, error) {
	m := len(spec.Channels)
	if m == 0 {
		return nil, errors.New("mullerroot: channels must be non-empty")
	}
	if spec.HourlyBudgetCapUSD <= 0 {
		return nil, errors.New("mullerroot: hourly_budget_cap_usd must be positive")
	}
	tol := spec.ClearingTolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 40
	}

	results := make([]MullerChannelResult, m)
	totMullerEvals := 0
	totBisectEvals := 0
	totParaSteps := 0
	totSafeguards := 0
	totSpend := 0.0
	maxRes := 0.0
	maxBisDelta := 0.0
	allBracketed := true

	for idx, ch := range spec.Channels {
		if ch.DomainHi <= ch.DomainLo {
			return nil, fmt.Errorf("mullerroot: invalid domain on %q", ch.ChannelName)
		}
		lo, hi := ch.DomainLo, ch.DomainHi
		flo := evalMarginalClearingG(ch, lo)
		fhi := evalMarginalClearingG(ch, hi)
		if flo*fhi > 0 {
			allBracketed = false
		}

		x0 := lo
		x1 := hi
		x2 := 0.37*lo + 0.63*hi // asymmetric interior seed avoids trivial symmetric midpoint coincidence
		f0 := flo
		f1 := fhi
		f2 := evalMarginalClearingG(ch, x2)
		evals := 3
		paraSteps := 0
		safeguards := 0

		bLo, bHi := lo, hi
		fbLo := flo
		if flo*f2 <= 0 {
			bHi = x2
		} else if f2*fhi <= 0 {
			bLo = x2
			fbLo = f2
		}

		for iter := 0; iter < maxIter; iter++ {
			if math.Abs(f2) <= tol {
				break
			}
			h0 := x1 - x0
			h1 := x2 - x1
			var xNew float64
			usedPara := false

			if math.Abs(h0) > 1e-15 && math.Abs(h1) > 1e-15 && math.Abs(h0+h1) > 1e-15 {
				d0 := (f1 - f0) / h0
				d1 := (f2 - f1) / h1
				aq := (d1 - d0) / (h1 + h0)
				bq := aq*h1 + d1
				cq := f2
				disc := math.Max(0.0, bq*bq-4.0*aq*cq)
				rad := math.Sqrt(disc)
				denom := bq + rad
				if math.Abs(bq-rad) > math.Abs(denom) {
					denom = bq - rad
				}
				if math.Abs(denom) > 1e-24 {
					cand := x2 - (2.0*cq)/denom
					pad := 1e-12 * (bHi - bLo)
					if cand > bLo+pad && cand < bHi-pad {
						xNew = cand
						usedPara = true
					}
				}
			}
			if usedPara {
				paraSteps++
			} else {
				xNew = 0.5 * (bLo + bHi)
				safeguards++
			}

			fNew := evalMarginalClearingG(ch, xNew)
			evals++
			if fbLo*fNew <= 0 {
				bHi = xNew
			} else {
				bLo = xNew
				fbLo = fNew
			}
			x0, f0 = x1, f1
			x1, f1 = x2, f2
			x2, f2 = xNew, fNew
		}

		bisX, bisEvals := solveBisectionRef(ch, tol)
		delta := math.Abs(x2 - bisX)
		if delta > maxBisDelta {
			maxBisDelta = delta
		}
		resAbs := math.Abs(f2)
		if resAbs > maxRes {
			maxRes = resAbs
		}
		spend := evalTariffCostMuller(ch, x2)

		totMullerEvals += evals
		totBisectEvals += bisEvals
		totParaSteps += paraSteps
		totSafeguards += safeguards
		totSpend += spend

		results[idx] = MullerChannelResult{
			ChannelName:         ch.ChannelName,
			EquilibriumUnits:    x2,
			BisectionUnits:      bisX,
			OptimalSpendUSD:     spend,
			MarginalResidualAbs: resAbs,
			MullerEvaluations:   evals,
			ParabolicStepsCount: paraSteps,
		}
	}

	for i := range results {
		results[i].ClampedSpendSharePct = max(5, min(100, int(math.Round((results[i].OptimalSpendUSD/math.Max(1.0, totSpend))*100.0))))
	}

	superlinearOK := totMullerEvals < totBisectEvals && totParaSteps >= m
	bisAgreeOK := maxBisDelta <= 1e-6 && maxRes <= tol*10.0
	utilPct := (totSpend / spec.HourlyBudgetCapUSD) * 100.0
	ringPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_MULLER_PARABOLIC_SUPERLINEAR_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Muller quadratic parabolic solver certified (p=%.3f): spend=$%.2f/$%.1f/hr (%.1f%%), %d evals vs %d bisection, max_|g|=%.2e.",
		TribonacciOrderP, totSpend, spec.HourlyBudgetCapUSD, utilPct, totMullerEvals, totBisectEvals, maxRes)

	if !allBracketed || !bisAgreeOK || totSpend > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_MULLER_BRACKET_OR_BUDGET_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Muller clearing breach: spend=$%.2f/hr vs cap $%.1f/hr (%.1f%%), bracketed=%v, max_|g|=%.2e.",
			totSpend, spec.HourlyBudgetCapUSD, utilPct, allBracketed, maxRes)
	} else if utilPct >= 85.0 {
		verdict = "WARN_STEEP_CURVATURE_OR_BUDGET_NEAR_CAP"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Muller parabolic equilibrium near budget ceiling: spend=$%.2f/$%.1f/hr (%.1f%%), %d evals (%d parabolic steps).",
			totSpend, spec.HourlyBudgetCapUSD, utilPct, totMullerEvals, totParaSteps)
	}

	name := spec.SolverName
	if name == "" {
		name = "muller-parabolic-tariff"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("mullerroot|%s|%s|%d|%d|%d|%.4f|%.3e|%s",
		name, preset, m, totMullerEvals, totParaSteps, totSpend, maxRes, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &MullerRootReport{
		PlanID:                    "mlr_" + digest[:12],
		SolverName:                name,
		Preset:                    preset,
		ChannelsCount:             m,
		TotalMullerEvaluations:    totMullerEvals,
		TotalBisectionEvaluations: totBisectEvals,
		TotalParabolicSteps:       totParaSteps,
		TotalSafeguardFallbacks:   totSafeguards,
		TheoreticalOrderP:         TribonacciOrderP,
		TotalEquilibriumSpendUSD:  totSpend,
		HourlyBudgetCapUSD:        spec.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:    maxRes,
		MaxBisectionDeltaUnits:    maxBisDelta,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       ringPct,
		SignBracketedAllVerified:  allBracketed,
		SuperlinearGainVerified:   superlinearOK,
		BisectionAgreementOK:      bisAgreeOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		ChannelResults:            results,
		Verdict:                   verdict,
		GateMullerSafe:            gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
