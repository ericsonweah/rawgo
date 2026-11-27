package ridderroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// RidderTariffChannel defines one regional commitment pool cleared via Ridders' exponential-factor method.
type RidderTariffChannel struct {
	ChannelName    string  `json:"channel_name"`
	FixedFeeUSD    float64 `json:"fixed_fee_usd"`
	LinearRate     float64 `json:"linear_rate"`
	QuadCurvature  float64 `json:"quad_curvature"`
	TanhAmp        float64 `json:"tanh_amp"`
	TanhScale      float64 `json:"tanh_scale"`
	TanhCenter     float64 `json:"tanh_center"`
	TargetMarginal float64 `json:"target_marginal"`
	BracketLow     float64 `json:"bracket_low"`
	BracketHigh    float64 `json:"bracket_high"`
}

// RidderRootSpec configures Ridders' exponential-factor false-position tariff equilibrium optimizer.
type RidderRootSpec struct {
	SolverName        string                `json:"solver_name"`
	Preset            string                `json:"preset"`
	HourlyBudgetCap   float64               `json:"hourly_budget_cap"`
	ResidualTol       float64               `json:"residual_tol"`
	MaxIterations     int                   `json:"max_iterations"`
	Channels          []RidderTariffChannel `json:"channels"`
}

// RidderChannelResult records one channel's bracketed exponential-factor clearing equilibrium.
type RidderChannelResult struct {
	ChannelName           string  `json:"channel_name"`
	EquilibriumUnits      float64 `json:"equilibrium_units"`
	OptimalSpendUSD       float64 `json:"optimal_spend_usd"`
	MarginalResidualAbs   float64 `json:"marginal_residual_abs"`
	FinalBracketWidth     float64 `json:"final_bracket_width"`
	RidderEvalsRun        int     `json:"ridder_evals_run"`
	RegulaFalsiRefEvals   int     `json:"regula_falsi_ref_evals"`
	ClampedSpendSharePct  int     `json:"clamped_spend_share_pct"`
}

// RidderRootReport summarizes Ridders' exponential-factor (p = sqrt(2) per eval) tariff clearing.
type RidderRootReport struct {
	PlanID                   string                `json:"plan_id"`
	SolverName               string                `json:"solver_name"`
	Preset                   string                `json:"preset"`
	ChannelsCount            int                   `json:"channels_count"`
	TotalRidderEvaluations   int                   `json:"total_ridder_evaluations"`
	TotalRegulaFalsiEvals    int                   `json:"total_regula_falsi_evals"`
	SavedEvalsVsRegulaFalsi  int                   `json:"saved_evals_vs_regula_falsi"`
	PerEvalConvergenceOrderP float64               `json:"per_eval_convergence_order_p"`
	TotalEquilibriumSpendUSD float64               `json:"total_equilibrium_spend_usd"`
	HourlyBudgetCapUSD       float64               `json:"hourly_budget_cap_usd"`
	MaxMarginalResidualAbs   float64               `json:"max_marginal_residual_abs"`
	SpendUtilizationPct      float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct      int                   `json:"clamped_spend_ring_pct"`
	HardSignBracketVerified  bool                  `json:"hard_sign_bracket_verified"`
	ExponentialGainVerified  bool                  `json:"exponential_gain_verified"`
	ResidualConvergedOK      bool                  `json:"residual_converged_ok"`
	AssuranceScorePct        int                   `json:"assurance_score_pct"`
	Diagnostic               string                `json:"diagnostic"`
	ChannelResults           []RidderChannelResult `json:"channel_results"`
	Verdict                  string                `json:"verdict"`
	GateRiddersSafe          bool                  `json:"gate_ridders_safe"`
	ProofDigestSHA256        string                `json:"proof_digest_sha256"`
}

// PresetRidderRootSpec returns deterministic 4-pool tariff portfolios for Ridders' exponential-factor optimizer.
func PresetRidderRootSpec(preset, name string) RidderRootSpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "ridders-exp-tariff-v55"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_ridders_exponential_bracket_optimal"
	}

	// Marginal equation: g_i(x) = LinearRate + QuadCurvature*(x - TanhCenter) + TanhAmp*tanh((x - TanhCenter)/TanhScale) - TargetMarginal = 0
	// Notice: at x = TanhCenter, when LinearRate == TargetMarginal, exact clearing root is x* = TanhCenter!
	// Starting from asymmetric bracket [2, 62] (where midpoint = 32 != x*) forces curved hyperbolic-quadratic root finding where Regula Falsi pins one endpoint while Ridders converges in ~4-5 steps!
	switch cleanPreset {
	case "asymmetric_curvature_near_budget_cap_warn":
		return RidderRootSpec{
			SolverName:      cleanName,
			Preset:          cleanPreset,
			HourlyBudgetCap: 580.0,
			ResidualTol:     1e-11,
			MaxIterations:   40,
			Channels: []RidderTariffChannel{
				{ChannelName: "iad_ridder_steep", FixedFeeUSD: 28.0, LinearRate: 3.5, QuadCurvature: 0.14, TanhAmp: 2.8, TanhScale: 4.5, TanhCenter: 22.0, TargetMarginal: 3.5, BracketLow: 2.0, BracketHigh: 65.0},
				{ChannelName: "ord_ridder_steep", FixedFeeUSD: 26.0, LinearRate: 3.4, QuadCurvature: 0.14, TanhAmp: 2.7, TanhScale: 4.5, TanhCenter: 24.0, TargetMarginal: 3.4, BracketLow: 2.0, BracketHigh: 66.0},
				{ChannelName: "fra_ridder_steep", FixedFeeUSD: 30.0, LinearRate: 3.6, QuadCurvature: 0.14, TanhAmp: 2.9, TanhScale: 4.5, TanhCenter: 26.0, TargetMarginal: 3.6, BracketLow: 2.0, BracketHigh: 68.0},
				{ChannelName: "nrt_ridder_steep", FixedFeeUSD: 31.0, LinearRate: 3.5, QuadCurvature: 0.14, TanhAmp: 2.8, TanhScale: 4.5, TanhCenter: 28.0, TargetMarginal: 3.5, BracketLow: 2.0, BracketHigh: 70.0},
			},
		}
	case "unbracketed_or_surge_budget_cap_breach":
		return RidderRootSpec{
			SolverName:      cleanName,
			Preset:          cleanPreset,
			HourlyBudgetCap: 530.0,
			ResidualTol:     1e-11,
			MaxIterations:   40,
			Channels: []RidderTariffChannel{
				{ChannelName: "iad_ridder_surge", FixedFeeUSD: 38.0, LinearRate: 4.0, QuadCurvature: 0.16, TanhAmp: 3.1, TanhScale: 5.0, TanhCenter: 28.0, TargetMarginal: 4.0, BracketLow: 2.0, BracketHigh: 72.0},
				{ChannelName: "ord_ridder_surge", FixedFeeUSD: 36.0, LinearRate: 3.9, QuadCurvature: 0.16, TanhAmp: 3.0, TanhScale: 5.0, TanhCenter: 30.0, TargetMarginal: 3.9, BracketLow: 2.0, BracketHigh: 74.0},
				{ChannelName: "fra_ridder_surge", FixedFeeUSD: 40.0, LinearRate: 4.1, QuadCurvature: 0.16, TanhAmp: 3.2, TanhScale: 5.0, TanhCenter: 32.0, TargetMarginal: 4.1, BracketLow: 2.0, BracketHigh: 76.0},
				{ChannelName: "nrt_ridder_surge", FixedFeeUSD: 42.0, LinearRate: 4.2, QuadCurvature: 0.16, TanhAmp: 3.3, TanhScale: 5.0, TanhCenter: 34.0, TargetMarginal: 4.2, BracketLow: 2.0, BracketHigh: 78.0},
			},
		}
	default:
		return RidderRootSpec{
			SolverName:      cleanName,
			Preset:          "certified_ridders_exponential_bracket_optimal",
			HourlyBudgetCap: 640.0,
			ResidualTol:     1e-11,
			MaxIterations:   40,
			Channels: []RidderTariffChannel{
				{ChannelName: "iad_ridder_pool", FixedFeeUSD: 20.0, LinearRate: 3.2, QuadCurvature: 0.12, TanhAmp: 2.4, TanhScale: 5.0, TanhCenter: 20.0, TargetMarginal: 3.2, BracketLow: 2.0, BracketHigh: 64.0},
				{ChannelName: "ord_ridder_pool", FixedFeeUSD: 22.0, LinearRate: 3.3, QuadCurvature: 0.12, TanhAmp: 2.5, TanhScale: 5.0, TanhCenter: 22.0, TargetMarginal: 3.3, BracketLow: 2.0, BracketHigh: 66.0},
				{ChannelName: "fra_ridder_pool", FixedFeeUSD: 24.0, LinearRate: 3.4, QuadCurvature: 0.12, TanhAmp: 2.6, TanhScale: 5.0, TanhCenter: 24.0, TargetMarginal: 3.4, BracketLow: 2.0, BracketHigh: 68.0},
				{ChannelName: "nrt_ridder_pool", FixedFeeUSD: 26.0, LinearRate: 3.5, QuadCurvature: 0.12, TanhAmp: 2.7, TanhScale: 5.0, TanhCenter: 26.0, TargetMarginal: 3.5, BracketLow: 2.0, BracketHigh: 70.0},
			},
		}
	}
}

func evalMarginal(ch RidderTariffChannel, x float64) float64 {
	// Convex exponential-hyperbolic commitment marginal where Regula Falsi pins the steep upper endpoint
	// while Ridders' exponential collinearity factor exp(Q*x) unpins both endpoints superlinearly.
	dx := x - ch.TanhCenter
	return ch.LinearRate + ch.QuadCurvature*dx + ch.TanhAmp*(math.Exp(dx/(2.2*ch.TanhScale))-1.0) - ch.TargetMarginal
}

func evalSpendUSD(ch RidderTariffChannel, x float64) float64 {
	return ch.FixedFeeUSD + ch.LinearRate*x + 0.5*ch.QuadCurvature*x*x*0.25
}

func solveRegulaFalsiRef(ch RidderTariffChannel, tol float64, maxEvals int) int {
	a, b := ch.BracketLow, ch.BracketHigh
	fa := evalMarginal(ch, a)
	fb := evalMarginal(ch, b)
	evals := 2
	if fa*fb >= 0 {
		return evals
	}
	for evals < maxEvals {
		denom := fb - fa
		if math.Abs(denom) < 1e-15 {
			break
		}
		x := b - fb*(b-a)/denom
		fx := evalMarginal(ch, x)
		evals++
		if math.Abs(fx) <= tol || math.Abs(b-a) <= 1e-12 {
			break
		}
		if fa*fx < 0 {
			b = x
			fb = fx
		} else {
			a = x
			fa = fx
		}
	}
	return evals
}

// SolveRidderRootTariff executes Ridders' exponential-factor false-position clearing across all tariff channels.
func SolveRidderRootTariff(spec RidderRootSpec) (*RidderRootReport, error) {
	if len(spec.Channels) == 0 {
		return nil, errors.New("ridderroot: at least 1 tariff channel required")
	}
	if spec.HourlyBudgetCap <= 0 {
		return nil, errors.New("ridderroot: positive hourly_budget_cap required")
	}
	tol := spec.ResidualTol
	if tol <= 0 {
		tol = 1e-11
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 40
	}

	results := make([]RidderChannelResult, len(spec.Channels))
	totalRidderEvals := 0
	totalRegulaEvals := 0
	totalSpend := 0.0
	maxRes := 0.0
	allBracketed := true
	allConverged := true

	for idx, ch := range spec.Channels {
		if ch.TanhScale <= 0 || ch.BracketHigh <= ch.BracketLow {
			return nil, fmt.Errorf("ridderroot: invalid scale or bracket on channel %q", ch.ChannelName)
		}
		a, b := ch.BracketLow, ch.BracketHigh
		fa := evalMarginal(ch, a)
		fb := evalMarginal(ch, b)
		evals := 2
		if fa*fb >= 0 {
			allBracketed = false
			allConverged = false
			results[idx] = RidderChannelResult{
				ChannelName:         ch.ChannelName,
				EquilibriumUnits:    0.5 * (a + b),
				OptimalSpendUSD:     evalSpendUSD(ch, 0.5*(a+b)),
				MarginalResidualAbs: math.Min(math.Abs(fa), math.Abs(fb)),
				FinalBracketWidth:   b - a,
				RidderEvalsRun:      evals,
				RegulaFalsiRefEvals: evals,
			}
			totalRidderEvals += evals
			totalRegulaEvals += evals
			totalSpend += results[idx].OptimalSpendUSD
			continue
		}

		root := 0.5 * (a + b)
		fRoot := evalMarginal(ch, root)

		for iter := 0; iter < maxIter; iter++ {
			m := 0.5 * (a + b)
			fm := evalMarginal(ch, m)
			evals++
			if math.Abs(fm) <= tol || 0.5*(b-a) <= 1e-12 {
				root = m
				fRoot = fm
				break
			}

			disc := math.Sqrt(fm*fm - fa*fb)
			if disc == 0 {
				root = m
				fRoot = fm
				break
			}
			sgn := 1.0
			if fa-fb < 0 {
				sgn = -1.0
			}
			xNew := m + (m-a)*(sgn*fm)/disc
			fxNew := evalMarginal(ch, xNew)
			evals++
			root = xNew
			fRoot = fxNew

			if math.Abs(fxNew) <= tol || math.Abs(b-a) <= 1e-12 {
				break
			}

			// Tightest sign-change bracket contraction (guaranteed inside (a, b)).
			if fm*fxNew < 0 {
				if m < xNew {
					a, fa = m, fm
					b, fb = xNew, fxNew
				} else {
					a, fa = xNew, fxNew
					b, fb = m, fm
				}
			} else if fa*fxNew < 0 {
				b, fb = xNew, fxNew
			} else if fb*fxNew < 0 {
				a, fa = xNew, fxNew
			} else {
				break
			}
		}

		resAbs := math.Abs(fRoot)
		if resAbs > tol*10.0 {
			allConverged = false
		}
		if resAbs > maxRes {
			maxRes = resAbs
		}
		spend := evalSpendUSD(ch, root)
		refEvals := solveRegulaFalsiRef(ch, tol, 120)

		totalRidderEvals += evals
		totalRegulaEvals += refEvals
		totalSpend += spend

		results[idx] = RidderChannelResult{
			ChannelName:         ch.ChannelName,
			EquilibriumUnits:    root,
			OptimalSpendUSD:     spend,
			MarginalResidualAbs: resAbs,
			FinalBracketWidth:   math.Abs(b - a),
			RidderEvalsRun:      evals,
			RegulaFalsiRefEvals: refEvals,
		}
	}

	for i := range results {
		share := 0
		if totalSpend > 0 {
			share = ridderClampInt(int(math.Round(100.0*results[i].OptimalSpendUSD/spec.HourlyBudgetCap)), 6, 100)
		}
		results[i].ClampedSpendSharePct = share
	}

	savedEvals := totalRegulaEvals - totalRidderEvals
	expGainOK := savedEvals > 0
	spendUtilPct := 100.0 * totalSpend / spec.HourlyBudgetCap
	ringPct := ridderClampInt(int(math.Round(spendUtilPct)), 0, 100)
	orderP := math.Sqrt2

	verdict := "CERTIFIED_RIDDERS_EXPONENTIAL_BRACKET_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Ridders exponential-factor solver cleared %d channels at $%.2f/hr / $%.1f/hr (%.1f%%), %d evals vs %d Regula Falsi (-%d evals, p=sqrt(2)).",
		len(spec.Channels), totalSpend, spec.HourlyBudgetCap, spendUtilPct, totalRidderEvals, totalRegulaEvals, savedEvals,
	)

	if !allBracketed || !allConverged || totalSpend > spec.HourlyBudgetCap {
		verdict = "VIOLATED_RIDDERS_BRACKET_OR_BUDGET_BREACH"
		gateSafe = false
		score = 32
		diag = fmt.Sprintf(
			"Ridders tariff breach: equilibrium spend $%.2f/hr exceeds $%.1f/hr cap (%.1f%%), bracketed=%v, converged=%v.",
			totalSpend, spec.HourlyBudgetCap, spendUtilPct, allBracketed, allConverged,
		)
	} else if spendUtilPct >= 85.0 {
		verdict = "WARN_ASYMMETRIC_CURVATURE_NEAR_BUDGET_CAP"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf(
			"Ridders asymmetric curvature warning: equilibrium spend $%.2f/hr reaches %.1f%% >= 85%% of $%.1f/hr budget cap (%d vs %d Regula Falsi evals).",
			totalSpend, spendUtilPct, spec.HourlyBudgetCap, totalRidderEvals, totalRegulaEvals,
		)
	}

	cleanSolver := strings.TrimSpace(spec.SolverName)
	if cleanSolver == "" {
		cleanSolver = "ridders-exp-tariff-v55"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var db strings.Builder
	fmt.Fprintf(&db, "solver=%s|preset=%s|ch=%d|evals=%d/%d|spend=%.4f/%.2f|verdict=%s",
		cleanSolver, cleanPreset, len(spec.Channels), totalRidderEvals, totalRegulaEvals, totalSpend, spec.HourlyBudgetCap, verdict)
	for _, r := range results {
		fmt.Fprintf(&db, "|%s:%.6f:$%.4f", r.ChannelName, r.EquilibriumUnits, r.OptimalSpendUSD)
	}
	sum := sha256.Sum256([]byte(db.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &RidderRootReport{
		PlanID:                   "rdrt_" + digestHex[:12],
		SolverName:               cleanSolver,
		Preset:                   cleanPreset,
		ChannelsCount:            len(spec.Channels),
		TotalRidderEvaluations:   totalRidderEvals,
		TotalRegulaFalsiEvals:    totalRegulaEvals,
		SavedEvalsVsRegulaFalsi:  savedEvals,
		PerEvalConvergenceOrderP: orderP,
		TotalEquilibriumSpendUSD: totalSpend,
		HourlyBudgetCapUSD:       spec.HourlyBudgetCap,
		MaxMarginalResidualAbs:   maxRes,
		SpendUtilizationPct:      spendUtilPct,
		ClampedSpendRingPct:      ringPct,
		HardSignBracketVerified:  allBracketed,
		ExponentialGainVerified:  expGainOK,
		ResidualConvergedOK:      allConverged,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		ChannelResults:           results,
		Verdict:                  verdict,
		GateRiddersSafe:          gateSafe,
		ProofDigestSHA256:        digestHex,
	}, nil
}

func ridderClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
