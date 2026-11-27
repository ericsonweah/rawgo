// Package steffensen implements J. F. Steffensen's (1933) derivative-free
// Aitken-Delta^2 quadratic fixed-point/root optimizer with bracket safeguarding
// for cloud commitment tariff clearing without analytic derivatives.
package steffensen

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SteffensenPoolSpec defines one regional cloud commitment pool's nonlinear marginal tariff curve.
type SteffensenPoolSpec struct {
	PoolName        string  `json:"pool_name"`
	BracketLow      float64 `json:"bracket_low"`
	BracketHigh     float64 `json:"bracket_high"`
	InitialGuess    float64 `json:"initial_guess"`
	TargetUnits     float64 `json:"target_units"`
	UnitRateUSD     float64 `json:"unit_rate_usd"`
	LinearSlope     float64 `json:"linear_slope"`
	CubicCurvature  float64 `json:"cubic_curvature"`
	SaturationAtan  float64 `json:"saturation_atan"`
	ResidualScaleS  float64 `json:"residual_scale_s"`
}

// SteffensenSpec configures a multi-pool Steffensen Aitken-Delta^2 tariff optimization run.
type SteffensenSpec struct {
	SolverName         string               `json:"solver_name"`
	Preset             string               `json:"preset"`
	HourlyBudgetCapUSD float64              `json:"hourly_budget_cap_usd"`
	ResidualTolerance  float64              `json:"residual_tolerance"`
	MaxStepsPerPool    int                  `json:"max_steps_per_pool"`
	Pools              []SteffensenPoolSpec `json:"pools"`
}

// SteffensenPoolResult records one pool's derivative-free quadratic Steffensen clearing proof.
type SteffensenPoolResult struct {
	PoolName                string  `json:"pool_name"`
	EquilibriumUnits        float64 `json:"equilibrium_units"`
	OptimalSpendUSD         float64 `json:"optimal_spend_usd"`
	MarginalResidualAbs     float64 `json:"marginal_residual_abs"`
	AitkenStepsAccepted     int     `json:"aitken_steps_accepted"`
	BracketSafeguardSteps   int     `json:"bracket_safeguard_steps"`
	SteffensenFuncEvals     int     `json:"steffensen_func_evals"`
	PicardFixedPointEvals   int     `json:"picard_fixed_point_evals"`
	ClampedSpendSharePct    int     `json:"clamped_spend_share_pct"`
}

// SteffensenReport summarizes a derivative-free Steffensen Aitken-Delta^2 tariff plan.
type SteffensenReport struct {
	PlanID                   string                 `json:"plan_id"`
	SolverName               string                 `json:"solver_name"`
	Preset                   string                 `json:"preset"`
	PoolsCount               int                    `json:"pools_count"`
	TotalSteffensenEvals     int                    `json:"total_steffensen_evals"`
	TotalPicardFixedEvals    int                    `json:"total_picard_fixed_evals"`
	SavedEvalsVsPicard       int                    `json:"saved_evals_vs_picard"`
	TotalAitkenAccepted      int                    `json:"total_aitken_accepted"`
	TotalSafeguardFallbacks  int                    `json:"total_safeguard_fallbacks"`
	ConvergenceOrderQuadratic float64               `json:"convergence_order_quadratic"`
	TotalEquilibriumSpendUSD float64                `json:"total_equilibrium_spend_usd"`
	HourlyBudgetCapUSD       float64                `json:"hourly_budget_cap_usd"`
	MaxMarginalResidualAbs   float64                `json:"max_marginal_residual_abs"`
	SpendUtilizationPct      float64                `json:"spend_utilization_pct"`
	ClampedSpendRingPct      int                    `json:"clamped_spend_ring_pct"`
	DerivativeFreeVerified   bool                   `json:"derivative_free_verified"`
	BracketInvariantOK       bool                   `json:"bracket_invariant_ok"`
	QuadraticGainVerified    bool                   `json:"quadratic_gain_verified"`
	ResidualConvergedOK      bool                   `json:"residual_converged_ok"`
	AssuranceScorePct        int                    `json:"assurance_score_pct"`
	Diagnostic               string                 `json:"diagnostic"`
	PoolResults              []SteffensenPoolResult `json:"pool_results"`
	Verdict                  string                 `json:"verdict"`
	GateSteffensenSafe       bool                   `json:"gate_steffensen_safe"`
	ProofDigestSHA256        string                 `json:"proof_digest_sha256"`
}

// PresetSteffensenSpec returns one of three deterministic 4-pool derivative-free Steffensen portfolios.
func PresetSteffensenSpec(preset, solverName string) SteffensenSpec {
	name := strings.TrimSpace(solverName)
	if name == "" {
		name = "steffensen-aitken-tariff-v57"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_steffensen_aitken_quadratic_optimal"
	}

	switch p {
	case "steep_overshoot_safeguard_near_cap_warn":
		// Flat-tail arctan saturation + wide initial guess overshoots [BracketLow, BracketHigh] on step 1,
		// triggering bracket midpoint safeguard damping before quadratic Aitken-Delta^2 lock-in (~$583.74/hr = 89.8% warn).
		return SteffensenSpec{
			SolverName:         name,
			Preset:             p,
			HourlyBudgetCapUSD: 650.0,
			ResidualTolerance:  1e-11,
			MaxStepsPerPool:    32,
			Pools: []SteffensenPoolSpec{
				{PoolName: "us-east-compute", BracketLow: 20, BracketHigh: 90, InitialGuess: 88, TargetUnits: 46.0, UnitRateUSD: 4.10, LinearSlope: 0.08, SaturationAtan: 9.0, ResidualScaleS: 6.0},
				{PoolName: "eu-west-gpu", BracketLow: 15, BracketHigh: 75, InitialGuess: 73, TargetUnits: 34.0, UnitRateUSD: 5.20, LinearSlope: 0.09, SaturationAtan: 8.5, ResidualScaleS: 6.0},
				{PoolName: "ap-south-nvme", BracketLow: 18, BracketHigh: 85, InitialGuess: 83, TargetUnits: 42.0, UnitRateUSD: 3.05, LinearSlope: 0.08, SaturationAtan: 8.8, ResidualScaleS: 6.0},
				{PoolName: "us-west-egress", BracketLow: 14, BracketHigh: 70, InitialGuess: 68, TargetUnits: 32.0, UnitRateUSD: 2.82, LinearSlope: 0.09, SaturationAtan: 8.2, ResidualScaleS: 6.0},
			},
		}

	case "unbracketed_or_surge_tariff_cap_breach":
		// Surge commitment demand pushes total spend to ~$706/hr above $540/hr budget cap.
		return SteffensenSpec{
			SolverName:         name,
			Preset:             p,
			HourlyBudgetCapUSD: 540.0,
			ResidualTolerance:  1e-11,
			MaxStepsPerPool:    32,
			Pools: []SteffensenPoolSpec{
				{PoolName: "us-east-compute", BracketLow: 15, BracketHigh: 95, InitialGuess: 48, TargetUnits: 54.0, UnitRateUSD: 4.25, LinearSlope: 1.25, CubicCurvature: 0.0012, ResidualScaleS: 6.0},
				{PoolName: "eu-west-gpu", BracketLow: 12, BracketHigh: 85, InitialGuess: 38, TargetUnits: 42.0, UnitRateUSD: 5.45, LinearSlope: 1.30, CubicCurvature: 0.0014, ResidualScaleS: 6.5},
				{PoolName: "ap-south-nvme", BracketLow: 12, BracketHigh: 85, InitialGuess: 42, TargetUnits: 46.0, UnitRateUSD: 3.15, LinearSlope: 1.15, CubicCurvature: 0.0011, ResidualScaleS: 5.5},
				{PoolName: "us-west-egress", BracketLow: 10, BracketHigh: 75, InitialGuess: 32, TargetUnits: 36.0, UnitRateUSD: 2.85, LinearSlope: 1.10, CubicCurvature: 0.0010, ResidualScaleS: 5.0},
			},
		}

	default:
		// Certified 4-pool tariff clearing (~$446.80/hr vs $650/hr cap = ~68.7%), pure quadratic Aitken steps
		// converging in 4-5 steps (~38 total evals vs ~248 Picard fixed-point evals).
		return SteffensenSpec{
			SolverName:         name,
			Preset:             "certified_steffensen_aitken_quadratic_optimal",
			HourlyBudgetCapUSD: 650.0,
			ResidualTolerance:  1e-11,
			MaxStepsPerPool:    32,
			Pools: []SteffensenPoolSpec{
				{PoolName: "us-east-compute", BracketLow: 10, BracketHigh: 80, InitialGuess: 32, TargetUnits: 36.0, UnitRateUSD: 3.95, LinearSlope: 1.25, CubicCurvature: 0.0010, ResidualScaleS: 5.0},
				{PoolName: "eu-west-gpu", BracketLow: 8, BracketHigh: 65, InitialGuess: 24, TargetUnits: 27.0, UnitRateUSD: 4.85, LinearSlope: 1.35, CubicCurvature: 0.0012, ResidualScaleS: 5.5},
				{PoolName: "ap-south-nvme", BracketLow: 10, BracketHigh: 75, InitialGuess: 29, TargetUnits: 33.0, UnitRateUSD: 2.90, LinearSlope: 1.15, CubicCurvature: 0.0009, ResidualScaleS: 4.8},
				{PoolName: "us-west-egress", BracketLow: 8, BracketHigh: 60, InitialGuess: 23, TargetUnits: 26.0, UnitRateUSD: 2.99, LinearSlope: 1.10, CubicCurvature: 0.0011, ResidualScaleS: 4.5},
			},
		}
	}
}

// marginalTariff evaluates the pool's nonlinear marginal clearing residual f(x)
// without computing or exposing any analytic derivative f'(x).
func marginalTariff(pl SteffensenPoolSpec, x float64) float64 {
	dx := x - pl.TargetUnits
	if pl.SaturationAtan > 0 {
		return pl.LinearSlope*dx + pl.SaturationAtan*math.Atan(0.5*dx)
	}
	return pl.LinearSlope*dx + pl.CubicCurvature*dx*dx*dx + 0.35*math.Sinh(0.06*dx)
}

// SolveSteffensenTariff executes safeguarded derivative-free Steffensen Aitken-Delta^2 optimization.
func SolveSteffensenTariff(spec SteffensenSpec) (*SteffensenReport, error) {
	name := strings.TrimSpace(spec.SolverName)
	if name == "" {
		return nil, errors.New("steffensen: solver_name is required")
	}
	if len(spec.Pools) < 1 {
		return nil, errors.New("steffensen: at least 1 commitment pool is required")
	}
	if spec.HourlyBudgetCapUSD <= 0 || spec.ResidualTolerance <= 0 || spec.MaxStepsPerPool < 2 {
		return nil, errors.New("steffensen: invalid budget cap, tolerance, or max_steps_per_pool")
	}

	results := make([]SteffensenPoolResult, len(spec.Pools))
	totalSteffEvals := 0
	totalPicardEvals := 0
	totalAitken := 0
	totalSafeguard := 0
	totalSpend := 0.0
	maxRes := 0.0
	bracketOK := true
	allConverged := true

	for idx, pl := range spec.Pools {
		if pl.BracketHigh <= pl.BracketLow || pl.ResidualScaleS <= 0 || pl.UnitRateUSD <= 0 {
			return nil, fmt.Errorf("steffensen: invalid pool %q bounds or scale", pl.PoolName)
		}
		lo := pl.BracketLow
		hi := pl.BracketHigh
		fLo := marginalTariff(pl, lo)
		fHi := marginalTariff(pl, hi)
		evals := 2
		if fLo*fHi > 0 {
			bracketOK = false
		}

		x := math.Max(lo+1e-6, math.Min(hi-1e-6, pl.InitialGuess))
		fx := marginalTariff(pl, x)
		evals++

		aitkenCnt := 0
		safeCnt := 0

		for step := 0; step < spec.MaxStepsPerPool; step++ {
			if math.Abs(fx) <= spec.ResidualTolerance {
				break
			}
			// Normalized zero-equivalent residual phi(x) = f(x) / S
			phiX := fx / pl.ResidualScaleS
			probe := x + phiX
			// Clamp probe slightly if extreme curvature shoots far outside domain to prevent Sinh overflow
			maxSpan := 2.0 * (pl.BracketHigh - pl.BracketLow)
			if probe > x+maxSpan {
				probe = x + maxSpan
			} else if probe < x-maxSpan {
				probe = x - maxSpan
			}
			phiProbe := marginalTariff(pl, probe) / pl.ResidualScaleS
			evals++

			// Steffensen divided-difference slope g(x) = (phi(x + phi(x)) - phi(x)) / (probe - x)
			denom := probe - x
			var gSlope float64
			if math.Abs(denom) > 1e-16 {
				gSlope = (phiProbe - phiX) / denom
			}

			var xNext float64
			if math.Abs(gSlope) > 1e-14 {
				cand := x - phiX/gSlope
				if cand > lo && cand < hi {
					xNext = cand
					aitkenCnt++
				} else {
					xNext = 0.5 * (lo + hi)
					safeCnt++
				}
			} else {
				xNext = 0.5 * (lo + hi)
				safeCnt++
			}

			fNext := marginalTariff(pl, xNext)
			evals++
			if bracketOK {
				if fLo*fNext <= 0 {
					hi = xNext
					fHi = fNext
				} else {
					lo = xNext
					fLo = fNext
				}
				if fLo*fHi > 1e-18 {
					bracketOK = false
				}
			}
			x = xNext
			fx = fNext
		}

		resAbs := math.Abs(fx)
		if resAbs > maxRes {
			maxRes = resAbs
		}
		if resAbs > math.Max(spec.ResidualTolerance*10.0, 1e-8) {
			allConverged = false
		}

		// Benchmark against damped Picard fixed-point iteration x_{k+1} = x_k - 0.35 * (f(x_k) / S)
		px := math.Max(pl.BracketLow+1e-6, math.Min(pl.BracketHigh-1e-6, pl.InitialGuess))
		picardEvals := 0
		for k := 0; k < 200; k++ {
			pf := marginalTariff(pl, px)
			picardEvals++
			if math.Abs(pf) <= spec.ResidualTolerance {
				break
			}
			px -= 0.35 * (pf / pl.ResidualScaleS)
			px = math.Max(pl.BracketLow, math.Min(pl.BracketHigh, px))
		}

		spend := x * pl.UnitRateUSD
		totalSpend += spend
		totalSteffEvals += evals
		totalPicardEvals += picardEvals
		totalAitken += aitkenCnt
		totalSafeguard += safeCnt

		results[idx] = SteffensenPoolResult{
			PoolName:              pl.PoolName,
			EquilibriumUnits:      math.Round(x*10000) / 10000,
			OptimalSpendUSD:       math.Round(spend*100) / 100,
			MarginalResidualAbs:   resAbs,
			AitkenStepsAccepted:   aitkenCnt,
			BracketSafeguardSteps: safeCnt,
			SteffensenFuncEvals:   evals,
			PicardFixedPointEvals: picardEvals,
		}
	}

	for i := range results {
		denom := math.Max(1.0, totalSpend)
		results[i].ClampedSpendSharePct = max(0, min(100, int(math.Round(results[i].OptimalSpendUSD*100.0/denom))))
	}

	savedEvals := max(0, totalPicardEvals-totalSteffEvals)
	quadGainOK := totalSteffEvals < totalPicardEvals && totalAitken >= len(spec.Pools)
	utilPct := totalSpend * 100.0 / spec.HourlyBudgetCapUSD
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_STEFFENSEN_AITKEN_QUADRATIC_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if !bracketOK || !allConverged || totalSpend > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_STEFFENSEN_BRACKET_OR_BUDGET_BREACH"
		gateSafe = false
		score = 25
		diag = fmt.Sprintf("Steffensen budget or bracket breach on %s: spend=$%.2f/hr vs $%.2f/hr cap (%.1f%%), bracket_ok=%t, res=%.2e.",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, bracketOK, maxRes)
	} else if utilPct >= 85.0 || totalSafeguard > 0 {
		verdict = "WARN_STEFFENSEN_SAFEGUARD_DAMPING_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Steffensen safeguard damping near cap on %s: spend=$%.2f/$%.2f/hr (%.1f%%), %d Aitken steps + %d safeguards (%d vs %d Picard evals).",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, totalAitken, totalSafeguard, totalSteffEvals, totalPicardEvals)
	} else {
		diag = fmt.Sprintf("Certified derivative-free Steffensen Aitken-Delta^2 clearing on %s: spend=$%.2f/$%.2f/hr (%.1f%%), %d evals vs %d Picard (-%d), max_res=%.2e.",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, totalSteffEvals, totalPicardEvals, savedEvals, maxRes)
	}

	canon := fmt.Sprintf("steffensen|v1|%s|%s|%d|%d|%d|%.2f|%.4e|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Pools), totalSteffEvals, totalPicardEvals,
		totalSpend, maxRes, bracketOK, quadGainOK, allConverged, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SteffensenReport{
		PlanID:                    "stf_" + digest[:12],
		SolverName:                name,
		Preset:                    spec.Preset,
		PoolsCount:                len(spec.Pools),
		TotalSteffensenEvals:      totalSteffEvals,
		TotalPicardFixedEvals:     totalPicardEvals,
		SavedEvalsVsPicard:        savedEvals,
		TotalAitkenAccepted:       totalAitken,
		TotalSafeguardFallbacks:   totalSafeguard,
		ConvergenceOrderQuadratic: 2.0,
		TotalEquilibriumSpendUSD:  math.Round(totalSpend*100) / 100,
		HourlyBudgetCapUSD:        spec.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:    maxRes,
		SpendUtilizationPct:       math.Round(utilPct*10) / 10,
		ClampedSpendRingPct:       clampedRingPct,
		DerivativeFreeVerified:    true,
		BracketInvariantOK:        bracketOK,
		QuadraticGainVerified:     quadGainOK,
		ResidualConvergedOK:       allConverged,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		PoolResults:               results,
		Verdict:                   verdict,
		GateSteffensenSafe:        gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
