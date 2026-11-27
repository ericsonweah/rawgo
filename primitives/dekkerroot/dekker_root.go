package dekkerroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// DekkerTariffChannel defines one regional commitment pool cleared via Dekker's contrapoint secant-bisection method.
type DekkerTariffChannel struct {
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

// DekkerRootSpec configures Dekker's (1969) contrapoint secant-bisection tariff equilibrium optimizer.
type DekkerRootSpec struct {
	SolverName      string                `json:"solver_name"`
	Preset          string                `json:"preset"`
	HourlyBudgetCap float64               `json:"hourly_budget_cap"`
	ResidualTol     float64               `json:"residual_tol"`
	MaxIterations   int                   `json:"max_iterations"`
	Channels        []DekkerTariffChannel `json:"channels"`
}

// DekkerChannelResult records one channel's Dekker contrapoint clearing root and step breakdown.
type DekkerChannelResult struct {
	ChannelName          string  `json:"channel_name"`
	EquilibriumUnits     float64 `json:"equilibrium_units"`
	OptimalSpendUSD      float64 `json:"optimal_spend_usd"`
	MarginalResidualAbs  float64 `json:"marginal_residual_abs"`
	FinalContrapointGap  float64 `json:"final_contrapoint_gap"`
	SecantStepsAccepted  int     `json:"secant_steps_accepted"`
	BisectionFallbacks   int     `json:"bisection_fallbacks"`
	TotalDekkerEvals     int     `json:"total_dekker_evals"`
	PureBisectionEvals   int     `json:"pure_bisection_evals"`
	ClampedSpendSharePct int     `json:"clamped_spend_share_pct"`
}

// DekkerRootReport summarizes Dekker's contrapoint secant-bisection tariff equilibrium optimization.
type DekkerRootReport struct {
	PlanID                   string                `json:"plan_id"`
	SolverName               string                `json:"solver_name"`
	Preset                   string                `json:"preset"`
	ChannelsCount            int                   `json:"channels_count"`
	TotalDekkerEvaluations   int                   `json:"total_dekker_evaluations"`
	TotalPureBisectionEvals  int                   `json:"total_pure_bisection_evals"`
	SavedEvalsVsBisection    int                   `json:"saved_evals_vs_bisection"`
	TotalSecantAccepted      int                   `json:"total_secant_accepted"`
	TotalBisectionFallbacks  int                   `json:"total_bisection_fallbacks"`
	SecantOrderGoldenPhi     float64               `json:"secant_order_golden_phi"`
	TotalEquilibriumSpendUSD float64               `json:"total_equilibrium_spend_usd"`
	HourlyBudgetCapUSD       float64               `json:"hourly_budget_cap_usd"`
	MaxMarginalResidualAbs   float64               `json:"max_marginal_residual_abs"`
	SpendUtilizationPct      float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct      int                   `json:"clamped_spend_ring_pct"`
	ContrapointInvariantOK   bool                  `json:"contrapoint_invariant_ok"`
	SuperlinearGainVerified  bool                  `json:"superlinear_gain_verified"`
	ResidualConvergedOK      bool                  `json:"residual_converged_ok"`
	AssuranceScorePct        int                   `json:"assurance_score_pct"`
	Diagnostic               string                `json:"diagnostic"`
	ChannelResults           []DekkerChannelResult `json:"channel_results"`
	Verdict                  string                `json:"verdict"`
	GateDekkerSafe           bool                  `json:"gate_dekker_safe"`
	ProofDigestSHA256        string                `json:"proof_digest_sha256"`
}

// PresetDekkerRootSpec returns deterministic 4-pool tariff portfolios for Dekker's contrapoint optimizer.
func PresetDekkerRootSpec(preset, name string) DekkerRootSpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "dekker-contrapoint-tariff-v56"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_dekker_contrapoint_secant_optimal"
	}

	switch cleanPreset {
	case "contrapoint_stall_fallback_near_cap_warn":
		return DekkerRootSpec{
			SolverName:      cleanName,
			Preset:          cleanPreset,
			HourlyBudgetCap: 575.0,
			ResidualTol:     1e-11,
			MaxIterations:   60,
			Channels: []DekkerTariffChannel{
				{ChannelName: "iad_dekker_steep", FixedFeeUSD: 28.0, LinearRate: 3.5, QuadCurvature: 0.14, TanhAmp: 2.9, TanhScale: 3.2, TanhCenter: 22.0, TargetMarginal: 3.5, BracketLow: 1.0, BracketHigh: 68.0},
				{ChannelName: "ord_dekker_steep", FixedFeeUSD: 27.0, LinearRate: 3.4, QuadCurvature: 0.14, TanhAmp: 2.8, TanhScale: 3.2, TanhCenter: 24.0, TargetMarginal: 3.4, BracketLow: 1.0, BracketHigh: 70.0},
				{ChannelName: "fra_dekker_steep", FixedFeeUSD: 30.0, LinearRate: 3.6, QuadCurvature: 0.14, TanhAmp: 3.0, TanhScale: 3.2, TanhCenter: 26.0, TargetMarginal: 3.6, BracketLow: 1.0, BracketHigh: 72.0},
				{ChannelName: "nrt_dekker_steep", FixedFeeUSD: 31.0, LinearRate: 3.5, QuadCurvature: 0.14, TanhAmp: 2.9, TanhScale: 3.2, TanhCenter: 28.0, TargetMarginal: 3.5, BracketLow: 1.0, BracketHigh: 74.0},
			},
		}
	case "dekker_unbracketed_or_surge_cap_breach":
		return DekkerRootSpec{
			SolverName:      cleanName,
			Preset:          cleanPreset,
			HourlyBudgetCap: 530.0,
			ResidualTol:     1e-11,
			MaxIterations:   60,
			Channels: []DekkerTariffChannel{
				{ChannelName: "iad_dekker_surge", FixedFeeUSD: 38.0, LinearRate: 4.0, QuadCurvature: 0.16, TanhAmp: 3.1, TanhScale: 4.8, TanhCenter: 28.0, TargetMarginal: 4.0, BracketLow: 2.0, BracketHigh: 72.0},
				{ChannelName: "ord_dekker_surge", FixedFeeUSD: 36.0, LinearRate: 3.9, QuadCurvature: 0.16, TanhAmp: 3.0, TanhScale: 4.8, TanhCenter: 30.0, TargetMarginal: 3.9, BracketLow: 2.0, BracketHigh: 74.0},
				{ChannelName: "fra_dekker_surge", FixedFeeUSD: 40.0, LinearRate: 4.1, QuadCurvature: 0.16, TanhAmp: 3.2, TanhScale: 4.8, TanhCenter: 32.0, TargetMarginal: 4.1, BracketLow: 2.0, BracketHigh: 76.0},
				{ChannelName: "nrt_dekker_surge", FixedFeeUSD: 42.0, LinearRate: 4.2, QuadCurvature: 0.16, TanhAmp: 3.3, TanhScale: 4.8, TanhCenter: 34.0, TargetMarginal: 4.2, BracketLow: 2.0, BracketHigh: 78.0},
			},
		}
	default:
		return DekkerRootSpec{
			SolverName:      cleanName,
			Preset:          "certified_dekker_contrapoint_secant_optimal",
			HourlyBudgetCap: 640.0,
			ResidualTol:     1e-11,
			MaxIterations:   60,
			Channels: []DekkerTariffChannel{
				{ChannelName: "iad_dekker_pool", FixedFeeUSD: 21.0, LinearRate: 3.2, QuadCurvature: 0.13, TanhAmp: 2.3, TanhScale: 5.5, TanhCenter: 20.0, TargetMarginal: 3.2, BracketLow: 2.0, BracketHigh: 64.0},
				{ChannelName: "ord_dekker_pool", FixedFeeUSD: 23.0, LinearRate: 3.3, QuadCurvature: 0.13, TanhAmp: 2.4, TanhScale: 5.5, TanhCenter: 22.0, TargetMarginal: 3.3, BracketLow: 2.0, BracketHigh: 66.0},
				{ChannelName: "fra_dekker_pool", FixedFeeUSD: 25.0, LinearRate: 3.4, QuadCurvature: 0.13, TanhAmp: 2.5, TanhScale: 5.5, TanhCenter: 24.0, TargetMarginal: 3.4, BracketLow: 2.0, BracketHigh: 68.0},
				{ChannelName: "nrt_dekker_pool", FixedFeeUSD: 27.0, LinearRate: 3.5, QuadCurvature: 0.13, TanhAmp: 2.6, TanhScale: 5.5, TanhCenter: 26.0, TargetMarginal: 3.5, BracketLow: 2.0, BracketHigh: 70.0},
			},
		}
	}
}

func dekkerMarginal(ch DekkerTariffChannel, x float64) float64 {
	dx := x - ch.TanhCenter
	return ch.LinearRate + ch.QuadCurvature*dx + ch.TanhAmp*math.Tanh(dx/ch.TanhScale) - ch.TargetMarginal
}

func dekkerSpendUSD(ch DekkerTariffChannel, x float64) float64 {
	return ch.FixedFeeUSD + ch.LinearRate*x + 0.5*ch.QuadCurvature*x*x*0.25
}

func solvePureBisection(ch DekkerTariffChannel, tol float64, maxIter int) int {
	a, b := ch.BracketLow, ch.BracketHigh
	fa := dekkerMarginal(ch, a)
	fb := dekkerMarginal(ch, b)
	evals := 2
	if fa*fb >= 0 {
		return evals
	}
	for iter := 0; iter < maxIter; iter++ {
		m := 0.5 * (a + b)
		fm := dekkerMarginal(ch, m)
		evals++
		if math.Abs(fm) <= tol || 0.5*math.Abs(b-a) <= 1e-12 {
			break
		}
		if fa*fm < 0 {
			b = m
		} else {
			a, fa = m, fm
		}
	}
	return evals
}

func strictlyBetween(val, u, v float64) bool {
	if u < v {
		return val > u && val < v
	}
	return val > v && val < u
}

// SolveDekkerRootTariff executes Theodorus Dekker's (1969) contrapoint secant-bisection method across all channels.
func SolveDekkerRootTariff(spec DekkerRootSpec) (*DekkerRootReport, error) {
	if len(spec.Channels) == 0 {
		return nil, errors.New("dekkerroot: at least 1 tariff channel required")
	}
	if spec.HourlyBudgetCap <= 0 {
		return nil, errors.New("dekkerroot: positive hourly_budget_cap required")
	}
	tol := spec.ResidualTol
	if tol <= 0 {
		tol = 1e-11
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 60
	}

	results := make([]DekkerChannelResult, len(spec.Channels))
	totalDekkerEvals := 0
	totalBisectEvals := 0
	totalSecant := 0
	totalBisectSteps := 0
	totalSpend := 0.0
	maxRes := 0.0
	contrapointOK := true
	allConverged := true

	for idx, ch := range spec.Channels {
		if ch.TanhScale <= 0 || ch.BracketHigh <= ch.BracketLow {
			return nil, fmt.Errorf("dekkerroot: invalid scale or bracket on channel %q", ch.ChannelName)
		}
		// Initialize Dekker state:
		// b_k = current best iterate, a_k = previous iterate, c_k = contrapoint with f(b_k)*f(c_k) <= 0 and |f(b_k)| <= |f(c_k)|.
		a := ch.BracketLow
		b := ch.BracketHigh
		fa := dekkerMarginal(ch, a)
		fb := dekkerMarginal(ch, b)
		evals := 2
		if fa*fb >= 0 {
			contrapointOK = false
			allConverged = false
			mid := 0.5 * (a + b)
			results[idx] = DekkerChannelResult{
				ChannelName:         ch.ChannelName,
				EquilibriumUnits:    mid,
				OptimalSpendUSD:     dekkerSpendUSD(ch, mid),
				MarginalResidualAbs: math.Min(math.Abs(fa), math.Abs(fb)),
				FinalContrapointGap: b - a,
				TotalDekkerEvals:    evals,
				PureBisectionEvals:  evals,
			}
			totalDekkerEvals += evals
			totalBisectEvals += evals
			totalSpend += results[idx].OptimalSpendUSD
			continue
		}

		c, fc := a, fa
		if math.Abs(fc) < math.Abs(fb) {
			b, c = c, b
			fb, fc = fc, fb
			a, fa = c, fc
		}

		secAccepted := 0
		bisFallbacks := 0

		for iter := 0; iter < maxIter; iter++ {
			if math.Abs(fb) <= tol || 0.5*math.Abs(c-b) <= 1e-12 {
				break
			}
			// Verify contrapoint invariant at start of step: opposite sign and |f(b)| <= |f(c)|.
			if fb*fc > 0 || math.Abs(fb) > math.Abs(fc)+1e-15 {
				contrapointOK = false
			}

			m := 0.5 * (b + c)
			var nextB float64
			if math.Abs(fb-fa) > 1e-15 {
				s := b - fb*(b-a)/(fb-fa)
				if strictlyBetween(s, b, m) {
					nextB = s
					secAccepted++
				} else {
					nextB = m
					bisFallbacks++
				}
			} else {
				nextB = m
				bisFallbacks++
			}

			// Enforce Dekker minimum step delta = 1e-12 so |b_{k+1} - b_k| never stalls below precision.
			const deltaFloor = 1e-12
			if math.Abs(nextB-b) < deltaFloor {
				if c > b {
					nextB = b + deltaFloor
				} else {
					nextB = b - deltaFloor
				}
			}

			a, fa = b, fb
			b = nextB
			fb = dekkerMarginal(ch, b)
			evals++

			// Update contrapoint c: if new f(b) has same sign as f(c), replace contrapoint c with previous iterate a!
			if (fb > 0 && fc > 0) || (fb < 0 && fc < 0) {
				c, fc = a, fa
			}
			// Maintain |f(b)| <= |f(c)| by swapping b and c if needed.
			if math.Abs(fc) < math.Abs(fb) {
				a, fa = b, fb
				b, c = c, b
				fb, fc = fc, fb
			}
		}

		resAbs := math.Abs(fb)
		if resAbs > tol*10.0 {
			allConverged = false
		}
		if resAbs > maxRes {
			maxRes = resAbs
		}
		spend := dekkerSpendUSD(ch, b)
		bisRef := solvePureBisection(ch, tol, 80)

		totalDekkerEvals += evals
		totalBisectEvals += bisRef
		totalSecant += secAccepted
		totalBisectSteps += bisFallbacks
		totalSpend += spend

		results[idx] = DekkerChannelResult{
			ChannelName:         ch.ChannelName,
			EquilibriumUnits:    b,
			OptimalSpendUSD:     spend,
			MarginalResidualAbs: resAbs,
			FinalContrapointGap: math.Abs(c - b),
			SecantStepsAccepted: secAccepted,
			BisectionFallbacks:  bisFallbacks,
			TotalDekkerEvals:    evals,
			PureBisectionEvals:  bisRef,
		}
	}

	for i := range results {
		share := 0
		if totalSpend > 0 {
			share = dekkerClampInt(int(math.Round(100.0*results[i].OptimalSpendUSD/spec.HourlyBudgetCap)), 6, 100)
		}
		results[i].ClampedSpendSharePct = share
	}

	savedEvals := totalBisectEvals - totalDekkerEvals
	superlinearOK := savedEvals > 0 && totalSecant > 0
	spendUtilPct := 100.0 * totalSpend / spec.HourlyBudgetCap
	ringPct := dekkerClampInt(int(math.Round(spendUtilPct)), 0, 100)
	goldenPhi := 0.5 * (1.0 + math.Sqrt(5.0))

	verdict := "CERTIFIED_DEKKER_CONTRAPOINT_SECANT_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Dekker contrapoint solver cleared %d channels at $%.2f/hr / $%.1f/hr (%.1f%%), %d evals vs %d bisection (-%d evals, %d secant / %d bisect).",
		len(spec.Channels), totalSpend, spec.HourlyBudgetCap, spendUtilPct, totalDekkerEvals, totalBisectEvals, savedEvals, totalSecant, totalBisectSteps,
	)

	if !contrapointOK || !allConverged || totalSpend > spec.HourlyBudgetCap {
		verdict = "VIOLATED_DEKKER_BRACKET_OR_BUDGET_BREACH"
		gateSafe = false
		score = 32
		diag = fmt.Sprintf(
			"Dekker tariff breach: equilibrium spend $%.2f/hr exceeds $%.1f/hr cap (%.1f%%), contrapoint_ok=%v, converged=%v.",
			totalSpend, spec.HourlyBudgetCap, spendUtilPct, contrapointOK, allConverged,
		)
	} else if spendUtilPct >= 85.0 {
		verdict = "WARN_CONTRAPOINT_STALL_FALLBACK_NEAR_CAP"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf(
			"Dekker contrapoint warning: equilibrium spend $%.2f/hr reaches %.1f%% >= 85%% of $%.1f/hr cap (%d secant / %d bisect fallbacks).",
			totalSpend, spendUtilPct, spec.HourlyBudgetCap, totalSecant, totalBisectSteps,
		)
	}

	cleanSolver := strings.TrimSpace(spec.SolverName)
	if cleanSolver == "" {
		cleanSolver = "dekker-contrapoint-tariff-v56"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var db strings.Builder
	fmt.Fprintf(&db, "solver=%s|preset=%s|ch=%d|evals=%d/%d|sec=%d|bis=%d|spend=%.4f/%.2f|verdict=%s",
		cleanSolver, cleanPreset, len(spec.Channels), totalDekkerEvals, totalBisectEvals, totalSecant, totalBisectSteps, totalSpend, spec.HourlyBudgetCap, verdict)
	for _, r := range results {
		fmt.Fprintf(&db, "|%s:%.6f:$%.4f", r.ChannelName, r.EquilibriumUnits, r.OptimalSpendUSD)
	}
	sum := sha256.Sum256([]byte(db.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &DekkerRootReport{
		PlanID:                   "dkrt_" + digestHex[:12],
		SolverName:               cleanSolver,
		Preset:                   cleanPreset,
		ChannelsCount:            len(spec.Channels),
		TotalDekkerEvaluations:   totalDekkerEvals,
		TotalPureBisectionEvals:  totalBisectEvals,
		SavedEvalsVsBisection:    savedEvals,
		TotalSecantAccepted:      totalSecant,
		TotalBisectionFallbacks:  totalBisectSteps,
		SecantOrderGoldenPhi:     goldenPhi,
		TotalEquilibriumSpendUSD: totalSpend,
		HourlyBudgetCapUSD:       spec.HourlyBudgetCap,
		MaxMarginalResidualAbs:   maxRes,
		SpendUtilizationPct:      spendUtilPct,
		ClampedSpendRingPct:      ringPct,
		ContrapointInvariantOK:   contrapointOK,
		SuperlinearGainVerified:  superlinearOK,
		ResidualConvergedOK:      allConverged,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		ChannelResults:           results,
		Verdict:                  verdict,
		GateDekkerSafe:           gateSafe,
		ProofDigestSHA256:        digestHex,
	}, nil
}

func dekkerClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
