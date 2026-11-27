// Package halleyroot implements Edmond Halley's (1694) third-order (cubic p = 3)
// rational curvature-corrected root-finding optimizer:
//   x_{k+1} = x_k - (2 g(x_k) g'(x_k)) / (2 g'(x_k)^2 - g(x_k) g''(x_k))
// for nonlinear convex cloud commitment marginal-clearing equations g(x) = C'(x) = 0,
// cross-checked against pure second-order Newton-Raphson.
package halleyroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// CubicConvergenceOrder is the exact asymptotic order p = 3 of Halley's rational method.
const CubicConvergenceOrder = 3.0

// HalleyChannelSpec defines one regional commitment tariff C(x) = BaseFloorUSD + 0.5*QuadAlpha*(x-SweetSpot)^2 + HyperGamma*(cosh(HyperBeta*(x-SweetSpot)) - 1).
type HalleyChannelSpec struct {
	ChannelName  string  `json:"channel_name"`
	DomainLo     float64 `json:"domain_lo"`
	DomainHi     float64 `json:"domain_hi"`
	BaseFloorUSD float64 `json:"base_floor_usd"`
	QuadAlpha    float64 `json:"quad_alpha"`
	HyperGamma   float64 `json:"hyper_gamma"`
	HyperBeta    float64 `json:"hyper_beta"`
	SweetSpot    float64 `json:"sweet_spot"`
}

// HalleyRootSpec defines a multi-channel Halley cubic-order tariff optimization run.
type HalleyRootSpec struct {
	SolverName         string              `json:"solver_name"`
	Preset             string              `json:"preset,omitempty"`
	Channels           []HalleyChannelSpec `json:"channels"`
	ClearingTolerance  float64             `json:"clearing_tolerance"`
	MaxSteps           int                 `json:"max_steps"`
	HourlyBudgetCapUSD float64             `json:"hourly_budget_cap_usd"`
}

// HalleyChannelResult captures one channel's cubic clearing root, Halley vs Newton steps, and spend.
type HalleyChannelResult struct {
	ChannelName          string  `json:"channel_name"`
	EquilibriumUnits     float64 `json:"equilibrium_units"`
	OptimalSpendUSD      float64 `json:"optimal_spend_usd"`
	MarginalResidualAbs  float64 `json:"marginal_residual_abs"`
	SecondDerivHessian   float64 `json:"second_deriv_hessian"`
	HalleyStepsRun       int     `json:"halley_steps_run"`
	NewtonRefStepsRun    int     `json:"newton_ref_steps_run"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// HalleyRootReport contains the machine-checkable Halley cubic-order tariff certificate.
type HalleyRootReport struct {
	PlanID                   string                `json:"plan_id"`
	SolverName               string                `json:"solver_name"`
	Preset                   string                `json:"preset"`
	ChannelsCount            int                   `json:"channels_count"`
	TotalHalleySteps         int                   `json:"total_halley_steps"`
	TotalNewtonRefSteps      int                   `json:"total_newton_ref_steps"`
	SavedStepsVsNewton       int                   `json:"saved_steps_vs_newton"`
	CubicOrderP              float64               `json:"cubic_order_p"`
	TotalEquilibriumSpendUSD float64               `json:"total_equilibrium_spend_usd"`
	HourlyBudgetCapUSD       float64               `json:"hourly_budget_cap_usd"`
	MaxMarginalResidualAbs   float64               `json:"max_marginal_residual_abs"`
	MinHessianCurvature      float64               `json:"min_hessian_curvature"`
	SpendUtilizationPct      float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct      int                   `json:"clamped_spend_ring_pct"`
	StrictConvexityVerified  bool                  `json:"strict_convexity_verified"`
	CubicAdvantageVerified   bool                  `json:"cubic_advantage_verified"`
	ResidualConvergedOK      bool                  `json:"residual_converged_ok"`
	AssuranceScorePct        int                   `json:"assurance_score_pct"`
	Diagnostic               string                `json:"diagnostic"`
	ChannelResults           []HalleyChannelResult `json:"channel_results"`
	Verdict                  string                `json:"verdict"`
	GateHalleySafe           bool                  `json:"gate_halley_safe"`
	ProofDigestSHA256        string                `json:"proof_digest_sha256"`
}

func evalCostHalley(ch HalleyChannelSpec, x float64) float64 {
	dx := x - ch.SweetSpot
	return ch.BaseFloorUSD + 0.5*ch.QuadAlpha*dx*dx + ch.HyperGamma*(math.Cosh(ch.HyperBeta*dx)-1.0)
}

// evalMarginalJet returns g(x)=C'(x), g'(x)=C''(x), g''(x)=C'''(x).
func evalMarginalJet(ch HalleyChannelSpec, x float64) (g, gp, gpp float64) {
	dx := x - ch.SweetSpot
	sh, chs := math.Sinh(ch.HyperBeta*dx), math.Cosh(ch.HyperBeta*dx)
	g = ch.QuadAlpha*dx + ch.HyperGamma*ch.HyperBeta*sh
	gp = ch.QuadAlpha + ch.HyperGamma*ch.HyperBeta*ch.HyperBeta*chs
	gpp = ch.HyperGamma * ch.HyperBeta * ch.HyperBeta * ch.HyperBeta * sh
	return g, gp, gpp
}

// PresetHalleyRootSpec returns deterministic 4-channel hyperbolic-quadratic commitment portfolios.
func PresetHalleyRootSpec(preset, solverName string) HalleyRootSpec {
	name := solverName
	if name == "" {
		name = "halley-cubic-tariff-v54"
	}

	switch preset {
	case "high_jerk_third_deriv_ceiling_warn":
		// High third-derivative jerk (HyperBeta = 0.16): exact optimum = 126+130+134+138 = $528.00/hr vs $580.00/hr cap (91.0% >= 85% warn).
		return HalleyRootSpec{
			SolverName:         name,
			Preset:             preset,
			ClearingTolerance:  1e-12,
			MaxSteps:           24,
			HourlyBudgetCapUSD: 580.0,
			Channels: []HalleyChannelSpec{
				{ChannelName: "iad_cubic_jerk", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 126.0, QuadAlpha: 0.18, HyperGamma: 5.0, HyperBeta: 0.16, SweetSpot: 22.0},
				{ChannelName: "ord_cubic_jerk", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 130.0, QuadAlpha: 0.18, HyperGamma: 5.0, HyperBeta: 0.16, SweetSpot: 25.0},
				{ChannelName: "fra_cubic_jerk", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 134.0, QuadAlpha: 0.18, HyperGamma: 5.0, HyperBeta: 0.16, SweetSpot: 28.0},
				{ChannelName: "nrt_cubic_jerk", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 138.0, QuadAlpha: 0.18, HyperGamma: 5.0, HyperBeta: 0.16, SweetSpot: 31.0},
			},
		}
	case "surge_cliff_or_denominator_stall_breach":
		// Surge commitment floor: exact optimum = 168+172+176+180 = $696.00/hr > $535.00/hr cap (130.1% breach).
		return HalleyRootSpec{
			SolverName:         name,
			Preset:             preset,
			ClearingTolerance:  1e-12,
			MaxSteps:           24,
			HourlyBudgetCapUSD: 535.0,
			Channels: []HalleyChannelSpec{
				{ChannelName: "iad_surge_cubic", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 168.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 23.0},
				{ChannelName: "ord_surge_cubic", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 172.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 26.0},
				{ChannelName: "fra_surge_cubic", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 176.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 29.0},
				{ChannelName: "nrt_surge_cubic", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 180.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 32.0},
			},
		}
	default:
		if preset == "" {
			preset = "certified_halley_cubic_rational_optimal"
		}
		// Balanced 4-region hyperbolic-quadratic pools: exact optimum = 108+113+118+123 = $462.00/hr vs $640.00/hr cap (72.2%).
		return HalleyRootSpec{
			SolverName:         name,
			Preset:             preset,
			ClearingTolerance:  1e-12,
			MaxSteps:           24,
			HourlyBudgetCapUSD: 640.0,
			Channels: []HalleyChannelSpec{
				{ChannelName: "iad_halley_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 108.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 22.0},
				{ChannelName: "ord_halley_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 113.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 25.0},
				{ChannelName: "fra_halley_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 118.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 28.0},
				{ChannelName: "nrt_halley_pool", DomainLo: 0, DomainHi: 60, BaseFloorUSD: 123.0, QuadAlpha: 0.20, HyperGamma: 4.5, HyperBeta: 0.13, SweetSpot: 31.0},
			},
		}
	}
}

func runPureNewtonSteps(ch HalleyChannelSpec, xStart, tol float64, maxSteps int) int {
	x := xStart
	steps := 0
	for k := 0; k < maxSteps*2; k++ {
		g, gp, _ := evalMarginalJet(ch, x)
		if math.Abs(g) <= tol {
			return steps
		}
		steps++
		if math.Abs(gp) <= 1e-24 {
			break
		}
		x -= g / gp
		if x < ch.DomainLo {
			x = ch.DomainLo
		}
		if x > ch.DomainHi {
			x = ch.DomainHi
		}
	}
	return steps
}

// SolveHalleyRootTariff executes Halley's cubic-order rational curvature-corrected
// method across all channels and certifies strict convexity and step savings vs Newton.
func SolveHalleyRootTariff(spec HalleyRootSpec) (*HalleyRootReport, error) {
	m := len(spec.Channels)
	if m == 0 {
		return nil, errors.New("halleyroot: channels must be non-empty")
	}
	if spec.HourlyBudgetCapUSD <= 0 {
		return nil, errors.New("halleyroot: hourly_budget_cap_usd must be positive")
	}
	tol := spec.ClearingTolerance
	if tol <= 0 {
		tol = 1e-12
	}
	maxSteps := spec.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 24
	}

	results := make([]HalleyChannelResult, m)
	totHalley := 0
	totNewton := 0
	totSpend := 0.0
	maxRes := 0.0
	minHess := math.Inf(1)
	convexOK := true
	convOK := true

	for idx, ch := range spec.Channels {
		if ch.DomainHi <= ch.DomainLo {
			return nil, fmt.Errorf("halleyroot: invalid domain on %q", ch.ChannelName)
		}
		lo, hi := ch.DomainLo, ch.DomainHi
		xStart := lo + 0.92*(hi-lo)
		x := xStart
		bLo, bHi := lo, hi
		fbLo, _, _ := evalMarginalJet(ch, bLo)

		steps := 0
		for k := 0; k < maxSteps; k++ {
			g, gp, gpp := evalMarginalJet(ch, x)
			if gp <= 1e-12 {
				convexOK = false
			}
			if math.Abs(g) <= tol {
				break
			}
			steps++
			denom := 2.0*gp*gp - g*gpp
			var cand float64
			if math.Abs(denom) > 1e-24 {
				cand = x - (2.0*g*gp)/denom
			} else {
				cand = 0.5 * (bLo + bHi)
			}
			if cand <= bLo || cand >= bHi {
				cand = 0.5 * (bLo + bHi)
			}
			gCand, _, _ := evalMarginalJet(ch, cand)
			if fbLo*gCand <= 0 {
				bHi = cand
			} else {
				bLo = cand
				fbLo = gCand
			}
			x = cand
		}

		gFin, gpFin, _ := evalMarginalJet(ch, x)
		if gpFin < minHess {
			minHess = gpFin
		}
		if gpFin <= 1e-9 {
			convexOK = false
		}
		resAbs := math.Abs(gFin)
		if resAbs > maxRes {
			maxRes = resAbs
		}
		if resAbs > tol*10.0 {
			convOK = false
		}
		newtonSteps := runPureNewtonSteps(ch, xStart, tol, maxSteps)
		spend := evalCostHalley(ch, x)

		totHalley += steps
		totNewton += newtonSteps
		totSpend += spend

		results[idx] = HalleyChannelResult{
			ChannelName:         ch.ChannelName,
			EquilibriumUnits:    x,
			OptimalSpendUSD:     spend,
			MarginalResidualAbs: resAbs,
			SecondDerivHessian:  gpFin,
			HalleyStepsRun:      steps,
			NewtonRefStepsRun:   newtonSteps,
		}
	}

	for i := range results {
		results[i].ClampedSpendSharePct = max(5, min(100, int(math.Round((results[i].OptimalSpendUSD/math.Max(1.0, totSpend))*100.0))))
	}

	savedSteps := max(0, totNewton-totHalley)
	cubicAdvOK := totHalley < totNewton
	utilPct := (totSpend / spec.HourlyBudgetCapUSD) * 100.0
	ringPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_HALLEY_CUBIC_RATIONAL_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Halley cubic-order solver certified (p=3): spend=$%.2f/$%.1f/hr (%.1f%%), %d Halley steps vs %d Newton (-%d saved), max_|g|=%.2e.",
		totSpend, spec.HourlyBudgetCapUSD, utilPct, totHalley, totNewton, savedSteps, maxRes)

	if !convexOK || !convOK || totSpend > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_HALLEY_BUDGET_OR_CURVATURE_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Halley cubic clearing breach: spend=$%.2f/hr vs cap $%.1f/hr (%.1f%%), convex=%v, max_|g|=%.2e.",
			totSpend, spec.HourlyBudgetCapUSD, utilPct, convexOK, maxRes)
	} else if utilPct >= 85.0 {
		verdict = "WARN_HIGH_THIRD_DERIV_JERK_NEAR_BUDGET_CAP"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Halley cubic equilibrium near budget ceiling: spend=$%.2f/$%.1f/hr (%.1f%%), %d Halley steps vs %d Newton.",
			totSpend, spec.HourlyBudgetCapUSD, utilPct, totHalley, totNewton)
	}

	name := spec.SolverName
	if name == "" {
		name = "halley-cubic-tariff"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("halleyroot|%s|%s|%d|%d|%d|%.4f|%.3e|%s",
		name, preset, m, totHalley, totNewton, totSpend, maxRes, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &HalleyRootReport{
		PlanID:                   "hly_" + digest[:12],
		SolverName:               name,
		Preset:                   preset,
		ChannelsCount:            m,
		TotalHalleySteps:         totHalley,
		TotalNewtonRefSteps:      totNewton,
		SavedStepsVsNewton:       savedSteps,
		CubicOrderP:              CubicConvergenceOrder,
		TotalEquilibriumSpendUSD: totSpend,
		HourlyBudgetCapUSD:       spec.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:   maxRes,
		MinHessianCurvature:      minHess,
		SpendUtilizationPct:      utilPct,
		ClampedSpendRingPct:      ringPct,
		StrictConvexityVerified:  convexOK,
		CubicAdvantageVerified:   cubicAdvOK,
		ResidualConvergedOK:      convOK,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		ChannelResults:           results,
		Verdict:                  verdict,
		GateHalleySafe:           gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
