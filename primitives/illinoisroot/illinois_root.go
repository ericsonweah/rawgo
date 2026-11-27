// Package illinoisroot implements Dowell & Jarratt's (1971, BIT 11:168-174)
// Illinois 1/2-ordinate-retention Regula Falsi root-finding optimizer, eliminating
// one-sided endpoint pinning on convex cloud tariff curves while preserving strict
// sign-opposite brackets [a_k, b_k] with superlinear efficiency index 3^(1/3) ~ 1.442.
package illinoisroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// IllinoisPoolSpec defines one regional commitment pool's convex marginal tariff equation.
type IllinoisPoolSpec struct {
	PoolName      string  `json:"pool_name"`
	BracketLow    float64 `json:"bracket_low"`
	BracketHigh   float64 `json:"bracket_high"`
	TargetUnits   float64 `json:"target_units"`
	UnitRateUSD   float64 `json:"unit_rate_usd"`
	ExpConvexity  float64 `json:"exp_convexity"`
	LinearSlope   float64 `json:"linear_slope"`
}

// IllinoisRootSpec configures a multi-pool Dowell-Jarratt Illinois tariff optimization run.
type IllinoisRootSpec struct {
	SolverName         string             `json:"solver_name"`
	Preset             string             `json:"preset"`
	HourlyBudgetCapUSD float64            `json:"hourly_budget_cap_usd"`
	ResidualTolerance  float64            `json:"residual_tolerance"`
	MaxStepsPerPool    int                `json:"max_steps_per_pool"`
	Pools              []IllinoisPoolSpec `json:"pools"`
}

// IllinoisPoolResult records one pool's Illinois 1/2-retention clearing root vs plain Regula Falsi.
type IllinoisPoolResult struct {
	PoolName              string  `json:"pool_name"`
	EquilibriumUnits      float64 `json:"equilibrium_units"`
	OptimalSpendUSD       float64 `json:"optimal_spend_usd"`
	MarginalResidualAbs   float64 `json:"marginal_residual_abs"`
	FinalBracketSpan      float64 `json:"final_bracket_span"`
	HalfRetentionScalings int     `json:"half_retention_scalings"`
	IllinoisFuncEvals     int     `json:"illinois_func_evals"`
	PlainRegulaFalsiEvals int     `json:"plain_regula_falsi_evals"`
	ClampedSpendSharePct  int     `json:"clamped_spend_share_pct"`
}

// IllinoisRootReport summarizes a Dowell-Jarratt Illinois anti-stagnation tariff plan.
type IllinoisRootReport struct {
	PlanID                     string               `json:"plan_id"`
	SolverName                 string               `json:"solver_name"`
	Preset                     string               `json:"preset"`
	PoolsCount                 int                  `json:"pools_count"`
	TotalIllinoisEvals         int                  `json:"total_illinois_evals"`
	TotalPlainRegulaFalsiEvals int                  `json:"total_plain_regula_falsi_evals"`
	SavedEvalsVsRegulaFalsi    int                  `json:"saved_evals_vs_regula_falsi"`
	TotalHalfRetentionScalings int                  `json:"total_half_retention_scalings"`
	EfficiencyIndexCubeRoot3   float64              `json:"efficiency_index_cube_root_3"`
	TotalEquilibriumSpendUSD   float64              `json:"total_equilibrium_spend_usd"`
	HourlyBudgetCapUSD         float64              `json:"hourly_budget_cap_usd"`
	MaxMarginalResidualAbs     float64              `json:"max_marginal_residual_abs"`
	SpendUtilizationPct        float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                  `json:"clamped_spend_ring_pct"`
	BracketSignOppositeOK      bool                 `json:"bracket_sign_opposite_ok"`
	AntiStagnationGainOK       bool                 `json:"anti_stagnation_gain_ok"`
	ResidualConvergedOK        bool                 `json:"residual_converged_ok"`
	AssuranceScorePct          int                  `json:"assurance_score_pct"`
	Diagnostic                 string               `json:"diagnostic"`
	PoolResults                []IllinoisPoolResult `json:"pool_results"`
	Verdict                    string               `json:"verdict"`
	GateIllinoisSafe           bool                 `json:"gate_illinois_safe"`
	ProofDigestSHA256          string               `json:"proof_digest_sha256"`
}

// PresetIllinoisRootSpec returns one of three deterministic 4-pool convex commitment portfolios.
func PresetIllinoisRootSpec(preset, solverName string) IllinoisRootSpec {
	name := strings.TrimSpace(solverName)
	if name == "" {
		name = "illinois-antistall-tariff-v58"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_illinois_half_retention_optimal"
	}

	switch p {
	case "high_convexity_repeated_halving_near_cap_warn":
		// Steep exponential convexity forces repeated 1/2-ordinate retention scalings near $594/hr vs $660/hr cap (90.0% warn).
		return IllinoisRootSpec{
			SolverName:         name,
			Preset:             p,
			HourlyBudgetCapUSD: 660.0,
			ResidualTolerance:  1e-11,
			MaxStepsPerPool:    60,
			Pools: []IllinoisPoolSpec{
				{PoolName: "us-east-compute", BracketLow: 8, BracketHigh: 96, TargetUnits: 46.0, UnitRateUSD: 4.15, ExpConvexity: 0.055, LinearSlope: 0.50},
				{PoolName: "eu-west-gpu", BracketLow: 6, BracketHigh: 82, TargetUnits: 35.0, UnitRateUSD: 5.20, ExpConvexity: 0.060, LinearSlope: 0.55},
				{PoolName: "ap-south-nvme", BracketLow: 8, BracketHigh: 90, TargetUnits: 42.0, UnitRateUSD: 3.10, ExpConvexity: 0.052, LinearSlope: 0.48},
				{PoolName: "us-west-egress", BracketLow: 6, BracketHigh: 78, TargetUnits: 32.0, UnitRateUSD: 2.84, ExpConvexity: 0.058, LinearSlope: 0.52},
			},
		}

	case "illinois_unbracketed_or_surge_cap_breach":
		// Surge commitment demand pushes total spend to ~$718/hr above $550/hr budget cap.
		return IllinoisRootSpec{
			SolverName:         name,
			Preset:             p,
			HourlyBudgetCapUSD: 550.0,
			ResidualTolerance:  1e-11,
			MaxStepsPerPool:    60,
			Pools: []IllinoisPoolSpec{
				{PoolName: "us-east-compute", BracketLow: 10, BracketHigh: 98, TargetUnits: 55.0, UnitRateUSD: 4.25, ExpConvexity: 0.045, LinearSlope: 0.65},
				{PoolName: "eu-west-gpu", BracketLow: 8, BracketHigh: 88, TargetUnits: 43.0, UnitRateUSD: 5.45, ExpConvexity: 0.048, LinearSlope: 0.70},
				{PoolName: "ap-south-nvme", BracketLow: 10, BracketHigh: 90, TargetUnits: 46.0, UnitRateUSD: 3.18, ExpConvexity: 0.044, LinearSlope: 0.60},
				{PoolName: "us-west-egress", BracketLow: 8, BracketHigh: 80, TargetUnits: 36.0, UnitRateUSD: 2.88, ExpConvexity: 0.046, LinearSlope: 0.62},
			},
		}

	default:
		// Certified 4-pool convex commitment clearing (~$452.25/hr vs $660/hr cap = ~68.5%),
		// where plain Regula Falsi pins on BracketHigh for 140+ steps while Illinois clears in ~11 evals/pool!
		return IllinoisRootSpec{
			SolverName:         name,
			Preset:             "certified_illinois_half_retention_optimal",
			HourlyBudgetCapUSD: 660.0,
			ResidualTolerance:  1e-11,
			MaxStepsPerPool:    60,
			Pools: []IllinoisPoolSpec{
				{PoolName: "us-east-compute", BracketLow: 8, BracketHigh: 88, TargetUnits: 36.0, UnitRateUSD: 4.00, ExpConvexity: 0.045, LinearSlope: 0.60},
				{PoolName: "eu-west-gpu", BracketLow: 6, BracketHigh: 74, TargetUnits: 27.5, UnitRateUSD: 4.90, ExpConvexity: 0.048, LinearSlope: 0.65},
				{PoolName: "ap-south-nvme", BracketLow: 8, BracketHigh: 82, TargetUnits: 33.0, UnitRateUSD: 2.95, ExpConvexity: 0.042, LinearSlope: 0.58},
				{PoolName: "us-west-egress", BracketLow: 6, BracketHigh: 68, TargetUnits: 26.0, UnitRateUSD: 2.93, ExpConvexity: 0.046, LinearSlope: 0.62},
			},
		}
	}
}

// convexMarginalTariff evaluates strictly convex f(x) = (exp(k*(x - x*)) - 1)/k + slope*(x - x*)
// where f''(x) > 0 everywhere so classical Regula Falsi pins its right endpoint while Illinois unpins in O(1) halvings!
func convexMarginalTariff(pl IllinoisPoolSpec, x float64) float64 {
	dx := x - pl.TargetUnits
	k := math.Max(1e-4, pl.ExpConvexity)
	return (math.Exp(k*dx)-1.0)/k + pl.LinearSlope*dx
}

// SolveIllinoisRootTariff executes Dowell-Jarratt Illinois 1/2-retention clearing vs plain Regula Falsi.
func SolveIllinoisRootTariff(spec IllinoisRootSpec) (*IllinoisRootReport, error) {
	name := strings.TrimSpace(spec.SolverName)
	if name == "" {
		return nil, errors.New("illinoisroot: solver_name is required")
	}
	if len(spec.Pools) < 1 {
		return nil, errors.New("illinoisroot: at least 1 pool is required")
	}
	if spec.HourlyBudgetCapUSD <= 0 || spec.ResidualTolerance <= 0 || spec.MaxStepsPerPool < 4 {
		return nil, errors.New("illinoisroot: invalid budget cap, tolerance, or max_steps_per_pool")
	}

	results := make([]IllinoisPoolResult, len(spec.Pools))
	totalIllEvals := 0
	totalPlainEvals := 0
	totalHalvings := 0
	totalSpend := 0.0
	maxRes := 0.0
	bracketOK := true
	allConverged := true

	for idx, pl := range spec.Pools {
		if pl.BracketHigh <= pl.BracketLow || pl.UnitRateUSD <= 0 {
			return nil, fmt.Errorf("illinoisroot: invalid pool %q bounds or rate", pl.PoolName)
		}
		a := pl.BracketLow
		b := pl.BracketHigh
		faTrue := convexMarginalTariff(pl, a)
		fbTrue := convexMarginalTariff(pl, b)
		if faTrue*fbTrue > 0 {
			bracketOK = false
		}

		fa := faTrue
		fb := fbTrue
		evals := 2
		halvings := 0
		lastSide := 0 // -1 = replaced a (b retained), +1 = replaced b (a retained)
		root := 0.5 * (a + b)
		fRoot := convexMarginalTariff(pl, root)

		for step := 0; step < spec.MaxStepsPerPool; step++ {
			denom := fb - fa
			if math.Abs(denom) < 1e-18 {
				root = 0.5 * (a + b)
			} else {
				root = (a*fb - b*fa) / denom
				if root <= a || root >= b {
					root = 0.5 * (a + b)
				}
			}
			fc := convexMarginalTariff(pl, root)
			fRoot = fc
			evals++
			if math.Abs(fc) <= spec.ResidualTolerance || math.Abs(b-a) <= 1e-13 {
				break
			}

			if fc*fb < 0 {
				// Root lies in (root, b): advance a -> root, b is retained!
				a = root
				fa = fc
				faTrue = fc
				if lastSide == -1 {
					fb *= 0.5
					halvings++
				}
				lastSide = -1
			} else {
				// Root lies in (a, root): advance b -> root, a is retained!
				b = root
				fb = fc
				fbTrue = fc
				if lastSide == 1 {
					fa *= 0.5
					halvings++
				}
				lastSide = 1
			}
			if faTrue*fbTrue > 1e-18 {
				bracketOK = false
			}
		}

		resAbs := math.Abs(fRoot)
		if resAbs > maxRes {
			maxRes = resAbs
		}
		if resAbs > math.Max(spec.ResidualTolerance*10.0, 1e-8) {
			allConverged = false
		}

		// Benchmark against plain unaccelerated Regula Falsi (capped at 180 evals)
		pa, pb := pl.BracketLow, pl.BracketHigh
		pfa := convexMarginalTariff(pl, pa)
		pfb := convexMarginalTariff(pl, pb)
		plainEvals := 2
		for k := 0; k < 178; k++ {
			if math.Abs(pfb-pfa) < 1e-18 {
				break
			}
			pc := (pa*pfb - pb*pfa) / (pfb - pfa)
			pfc := convexMarginalTariff(pl, pc)
			plainEvals++
			if math.Abs(pfc) <= spec.ResidualTolerance {
				break
			}
			if pfc*pfb < 0 {
				pa = pc
				pfa = pfc
			} else {
				pb = pc
				pfb = pfc
			}
		}

		spend := root * pl.UnitRateUSD
		totalSpend += spend
		totalIllEvals += evals
		totalPlainEvals += plainEvals
		totalHalvings += halvings

		results[idx] = IllinoisPoolResult{
			PoolName:              pl.PoolName,
			EquilibriumUnits:      math.Round(root*10000) / 10000,
			OptimalSpendUSD:       math.Round(spend*100) / 100,
			MarginalResidualAbs:   resAbs,
			FinalBracketSpan:      math.Abs(b - a),
			HalfRetentionScalings: halvings,
			IllinoisFuncEvals:     evals,
			PlainRegulaFalsiEvals: plainEvals,
		}
	}

	for i := range results {
		denom := math.Max(1.0, totalSpend)
		results[i].ClampedSpendSharePct = max(0, min(100, int(math.Round(results[i].OptimalSpendUSD*100.0/denom))))
	}

	savedEvals := max(0, totalPlainEvals-totalIllEvals)
	antiStallOK := totalIllEvals < totalPlainEvals && totalHalvings >= len(spec.Pools)
	effIndex := math.Round(math.Cbrt(3.0)*10000) / 10000
	utilPct := totalSpend * 100.0 / spec.HourlyBudgetCapUSD
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_ILLINOIS_HALF_RETENTION_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if !bracketOK || !allConverged || totalSpend > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_ILLINOIS_BRACKET_OR_BUDGET_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Illinois tariff budget or bracket breach on %s: spend=$%.2f/hr vs $%.2f/hr cap (%.1f%%), bracket_ok=%t.",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, bracketOK)
	} else if utilPct >= 85.0 {
		verdict = "WARN_ILLINOIS_HEAVY_CURVATURE_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Illinois 1/2-retention near budget cap on %s: spend=$%.2f/$%.2f/hr (%.1f%%), %d evals vs %d Regula Falsi (%d halvings).",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, totalIllEvals, totalPlainEvals, totalHalvings)
	} else {
		diag = fmt.Sprintf("Certified Dowell-Jarratt Illinois clearing on %s: spend=$%.2f/$%.2f/hr (%.1f%%), %d evals vs %d Regula Falsi (-%d).",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, totalIllEvals, totalPlainEvals, savedEvals)
	}

	canon := fmt.Sprintf("illinoisroot|v1|%s|%s|%d|%d|%d|%d|%.2f|%.4e|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Pools), totalIllEvals, totalPlainEvals, totalHalvings,
		totalSpend, maxRes, bracketOK, antiStallOK, allConverged, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &IllinoisRootReport{
		PlanID:                     "ilr_" + digest[:12],
		SolverName:                 name,
		Preset:                     spec.Preset,
		PoolsCount:                 len(spec.Pools),
		TotalIllinoisEvals:         totalIllEvals,
		TotalPlainRegulaFalsiEvals: totalPlainEvals,
		SavedEvalsVsRegulaFalsi:    savedEvals,
		TotalHalfRetentionScalings: totalHalvings,
		EfficiencyIndexCubeRoot3:   effIndex,
		TotalEquilibriumSpendUSD:   math.Round(totalSpend*100) / 100,
		HourlyBudgetCapUSD:         spec.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:     maxRes,
		SpendUtilizationPct:        math.Round(utilPct*10) / 10,
		ClampedSpendRingPct:        clampedRingPct,
		BracketSignOppositeOK:      bracketOK,
		AntiStagnationGainOK:       antiStallOK,
		ResidualConvergedOK:        allConverged,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		PoolResults:                results,
		Verdict:                    verdict,
		GateIllinoisSafe:           gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
