// Package dualaveraging implements Xiao-Nesterov Regularized Primal-Dual Averaging (RDA)
// over the lower-bounded probability simplex with entropic Bregman prox-functions and
// exact Nesterov primal-dual subgradient lower-bound certificates for non-smooth
// multi-cloud committed-use and egress-hinge spend allocation.
package dualaveraging

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SpendScenarioPiece defines one non-smooth convex cost piece:
// f_m(w) = <BaseRateUSD, w> + HingePenalty * max(0, <EgressLoad, w> - HingeThreshold).
type SpendScenarioPiece struct {
	ScenarioLabel  string    `json:"scenario_label"`
	BaseRateUSD    []float64 `json:"base_rate_usd"`
	EgressLoad     []float64 `json:"egress_load"`
	HingeThreshold float64   `json:"hinge_threshold"`
	HingePenalty   float64   `json:"hinge_penalty"`
}

// DualAveragingSpec configures a Xiao-Nesterov Regularized Dual Averaging run over Delta_K.
type DualAveragingSpec struct {
	ControllerName string               `json:"controller_name"`
	Preset         string               `json:"preset"`
	TierNames      []string             `json:"tier_names"`
	MinTierShare   float64              `json:"min_tier_share"`
	Scenarios      []SpendScenarioPiece `json:"scenarios"`
	EntropyRegMu   float64              `json:"entropy_reg_mu"`
	StepScaleGamma float64              `json:"step_scale_gamma"`
	HorizonStepsT  int                  `json:"horizon_steps_t"`
	BudgetCapUSD   float64              `json:"budget_cap_usd"`
}

// TierWeightItem summarizes one cloud commitment/egress tier's ergodic share and cumulative subgradient.
type TierWeightItem struct {
	TierName          string  `json:"tier_name"`
	ErgodicSharePct   float64 `json:"ergodic_share_pct"`
	DualAvgGradUSD    float64 `json:"dual_avg_grad_usd"`
	BaseUnitRateUSD   float64 `json:"base_unit_rate_usd"`
	ClampedShareBarPct int    `json:"clamped_share_bar_pct"`
}

// DualAveragingReport certifies ergodic minimax spend, Nesterov saddle lower bound, and O(1/sqrt(T)) gap.
type DualAveragingReport struct {
	PlanID                    string           `json:"plan_id"`
	ControllerName            string           `json:"controller_name"`
	Preset                    string           `json:"preset"`
	TiersCount                int              `json:"tiers_count"`
	ScenariosCount            int              `json:"scenarios_count"`
	HorizonStepsT             int              `json:"horizon_steps_t"`
	ErgodicPrimalObjUSD       float64          `json:"ergodic_primal_obj_usd"`
	NesterovDualLowerUSD      float64          `json:"nesterov_dual_lower_usd"`
	ErgodicDualityGapUSD      float64          `json:"ergodic_duality_gap_usd"`
	UniformBaselineUSD        float64          `json:"uniform_baseline_usd"`
	SavingsVsUniformPct       float64          `json:"savings_vs_uniform_pct"`
	DominantScenarioLabel     string           `json:"dominant_scenario_label"`
	BudgetCapUSD              float64          `json:"budget_cap_usd"`
	BudgetUtilizationPct      float64          `json:"budget_utilization_pct"`
	ClampedBudgetRingPct      int              `json:"clamped_budget_ring_pct"`
	SimplexFeasibleVerified   bool             `json:"simplex_feasible_verified"`
	PrimalDualBracketVerified bool             `json:"primal_dual_bracket_verified"`
	SolvencyScorePct          int              `json:"solvency_score_pct"`
	Diagnostic                string           `json:"diagnostic"`
	TierAllocations           []TierWeightItem `json:"tier_allocations"`
	Verdict                   string           `json:"verdict"`
	GateSolvent               bool             `json:"gate_solvent"`
	ProofDigestSHA256         string           `json:"proof_digest_sha256"`
}

// PresetDualAveragingSpec returns deterministic 5-tier non-smooth multi-cloud spend presets.
func PresetDualAveragingSpec(preset, controllerName string) DualAveragingSpec {
	name := strings.TrimSpace(controllerName)
	if name == "" {
		name = "dualaveraging-egress-commit-v42"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_dual_averaging_ergodic_optimal"
	}

	tiers := []string{
		"cloudflare-r2-zero-egress",
		"aws-savings-plan-3yr",
		"gcp-cud-flex-pool",
		"direct-connect-wavelength",
		"on-demand-burst-buffer",
	}

	baseScenarios := []SpendScenarioPiece{
		{
			ScenarioLabel:  "Steady_API_Traffic",
			BaseRateUSD:    []float64{620, 680, 710, 660, 1180},
			EgressLoad:     []float64{0.15, 0.70, 0.65, 0.25, 0.90},
			HingeThreshold: 0.42,
			HingePenalty:   420.0,
		},
		{
			ScenarioLabel:  "Cross_AZ_Egress_Spike",
			BaseRateUSD:    []float64{690, 740, 760, 640, 1240},
			EgressLoad:     []float64{0.10, 0.95, 0.88, 0.20, 1.15},
			HingeThreshold: 0.36,
			HingePenalty:   640.0,
		},
		{
			ScenarioLabel:  "GPU_Artifact_Distribution",
			BaseRateUSD:    []float64{650, 695, 720, 735, 1190},
			EgressLoad:     []float64{0.20, 0.55, 0.85, 0.50, 1.05},
			HingeThreshold: 0.40,
			HingePenalty:   520.0,
		},
		{
			ScenarioLabel:  "EU_Residency_Commit_Floor",
			BaseRateUSD:    []float64{775, 645, 665, 705, 1150},
			EgressLoad:     []float64{0.48, 0.30, 0.32, 0.45, 0.80},
			HingeThreshold: 0.38,
			HingePenalty:   480.0,
		},
	}

	switch p {
	case "tight_egress_hinge_kink_near_cap_warn":
		tight := make([]SpendScenarioPiece, len(baseScenarios))
		for m, sc := range baseScenarios {
			rates := make([]float64, len(sc.BaseRateUSD))
			for k, v := range sc.BaseRateUSD {
				rates[k] = v * 1.29
			}
			tight[m] = sc
			tight[m].BaseRateUSD = rates
			tight[m].HingePenalty = sc.HingePenalty * 1.25
		}
		return DualAveragingSpec{
			ControllerName: name,
			Preset:         p,
			TierNames:      tiers,
			MinTierShare:   0.03,
			Scenarios:      tight,
			EntropyRegMu:   28.0,
			StepScaleGamma: 95.0,
			HorizonStepsT:  600,
			BudgetCapUSD:   1000.0,
		}
	case "severe_egress_tariff_shock_budget_breach":
		shock := make([]SpendScenarioPiece, len(baseScenarios))
		for m, sc := range baseScenarios {
			rates := make([]float64, len(sc.BaseRateUSD))
			for k, v := range sc.BaseRateUSD {
				rates[k] = v * 1.68
			}
			shock[m] = sc
			shock[m].BaseRateUSD = rates
			shock[m].HingePenalty = sc.HingePenalty * 1.55
		}
		return DualAveragingSpec{
			ControllerName: name,
			Preset:         p,
			TierNames:      tiers,
			MinTierShare:   0.03,
			Scenarios:      shock,
			EntropyRegMu:   28.0,
			StepScaleGamma: 120.0,
			HorizonStepsT:  600,
			BudgetCapUSD:   1000.0,
		}
	default:
		return DualAveragingSpec{
			ControllerName: name,
			Preset:         "certified_dual_averaging_ergodic_optimal",
			TierNames:      tiers,
			MinTierShare:   0.03,
			Scenarios:      baseScenarios,
			EntropyRegMu:   28.0,
			StepScaleGamma: 85.0,
			HorizonStepsT:  600,
			BudgetCapUSD:   1000.0,
		}
	}
}

// solveEntropicMirrorMap solves min_{w in Delta_K, w_k >= wMin} <linGrad, w> + tau * sum_k w_k ln(K * w_k).
func solveEntropicMirrorMap(linGrad []float64, tau, wMin float64) ([]float64, float64) {
	kCount := len(linGrad)
	w := make([]float64, kCount)
	if tau <= 1e-12 {
		bestIdx := 0
		for k := 1; k < kCount; k++ {
			if linGrad[k] < linGrad[bestIdx] {
				bestIdx = k
			}
		}
		rem := 1.0 - float64(kCount)*wMin
		for k := 0; k < kCount; k++ {
			w[k] = wMin
		}
		w[bestIdx] += rem
		val := 0.0
		for k := 0; k < kCount; k++ {
			val += linGrad[k] * w[k]
		}
		return w, val
	}

	// Optimality: for free coords w_k > wMin, linGrad_k + tau*(ln(K*w_k) + 1) + nu = 0
	// => w_k(nu) = max(wMin, (1/K) * exp(-(linGrad_k + nu)/tau - 1)).
	minG, maxG := linGrad[0], linGrad[0]
	for _, g := range linGrad[1:] {
		if g < minG {
			minG = g
		}
		if g > maxG {
			maxG = g
		}
	}
	lo := -maxG - 40.0*tau
	hi := -minG + 40.0*tau
	kf := float64(kCount)

	for it := 0; it < 80; it++ {
		mid := 0.5 * (lo + hi)
		sumW := 0.0
		for k := 0; k < kCount; k++ {
			cand := (1.0 / kf) * math.Exp(-(linGrad[k]+mid)/tau-1.0)
			if cand < wMin {
				cand = wMin
			}
			sumW += cand
		}
		if sumW > 1.0 {
			lo = mid // larger nu decreases w_k
		} else {
			hi = mid
		}
	}
	nu := 0.5 * (lo + hi)
	sumW := 0.0
	for k := 0; k < kCount; k++ {
		cand := (1.0 / kf) * math.Exp(-(linGrad[k]+nu)/tau-1.0)
		if cand < wMin {
			cand = wMin
		}
		w[k] = cand
		sumW += cand
	}
	// Exact normalization polish preserving wMin.
	if math.Abs(sumW-1.0) > 1e-14 {
		freeSum := 0.0
		fixedCnt := 0
		for k := 0; k < kCount; k++ {
			if w[k] > wMin+1e-13 {
				freeSum += w[k]
			} else {
				w[k] = wMin
				fixedCnt++
			}
		}
		targetFree := 1.0 - float64(fixedCnt)*wMin
		if freeSum > 0 && targetFree > 0 {
			scale := targetFree / freeSum
			for k := 0; k < kCount; k++ {
				if w[k] > wMin {
					w[k] = math.Max(wMin, w[k]*scale)
				}
			}
		}
	}

	obj := 0.0
	for k := 0; k < kCount; k++ {
		obj += linGrad[k] * w[k]
		if w[k] > 0 {
			obj += tau * w[k] * math.Log(kf*w[k])
		}
	}
	return w, obj
}

func evalNonSmoothObjective(w []float64, scenarios []SpendScenarioPiece, mu float64) (totalObj, f0Max float64, activeIdx int, subgradF0 []float64) {
	kCount := len(w)
	f0Max = math.Inf(-1)
	activeIdx = 0
	for m, sc := range scenarios {
		lin := 0.0
		eg := 0.0
		for k := 0; k < kCount; k++ {
			lin += sc.BaseRateUSD[k] * w[k]
			eg += sc.EgressLoad[k] * w[k]
		}
		hinge := 0.0
		if eg > sc.HingeThreshold {
			hinge = sc.HingePenalty * (eg - sc.HingeThreshold)
		}
		val := lin + hinge
		if val > f0Max {
			f0Max = val
			activeIdx = m
		}
	}
	scStar := scenarios[activeIdx]
	eg := 0.0
	for k := 0; k < kCount; k++ {
		eg += scStar.EgressLoad[k] * w[k]
	}
	subgradF0 = make([]float64, kCount)
	for k := 0; k < kCount; k++ {
		g := scStar.BaseRateUSD[k]
		if eg > scStar.HingeThreshold {
			g += scStar.HingePenalty * scStar.EgressLoad[k]
		}
		subgradF0[k] = g
	}
	ent := 0.0
	kf := float64(kCount)
	for k := 0; k < kCount; k++ {
		if w[k] > 0 {
			ent += mu * w[k] * math.Log(kf*w[k])
		}
	}
	return f0Max + ent, f0Max, activeIdx, subgradF0
}

// OptimizeDualAveraging runs Xiao-Nesterov Regularized Dual Averaging with exact saddle-point lower bounds.
func OptimizeDualAveraging(spec DualAveragingSpec) (*DualAveragingReport, error) {
	kCount := len(spec.TierNames)
	mCount := len(spec.Scenarios)
	if kCount < 2 || mCount == 0 {
		return nil, errors.New("dualaveraging: at least two tiers and one spend scenario are required")
	}
	if spec.BudgetCapUSD <= 0 {
		return nil, errors.New("dualaveraging: budget cap must be positive")
	}
	wMin := spec.MinTierShare
	if wMin < 0 || float64(kCount)*wMin >= 0.99 {
		return nil, errors.New("dualaveraging: invalid minimum tier share for simplex")
	}
	for _, sc := range spec.Scenarios {
		if len(sc.BaseRateUSD) != kCount || len(sc.EgressLoad) != kCount {
			return nil, fmt.Errorf("dualaveraging: scenario %s dimension mismatch", sc.ScenarioLabel)
		}
	}

	stepsT := spec.HorizonStepsT
	if stepsT < 20 {
		stepsT = 400
	}
	mu := spec.EntropyRegMu
	if mu < 0 {
		mu = 0
	}
	gamma := spec.StepScaleGamma
	if gamma <= 0 {
		gamma = 85.0
	}

	// Uniform baseline evaluation.
	wUnif := make([]float64, kCount)
	for k := 0; k < kCount; k++ {
		wUnif[k] = 1.0 / float64(kCount)
	}
	unifObj, _, _, _ := evalNonSmoothObjective(wUnif, spec.Scenarios, mu)

	// Xiao (2010) / Nesterov (2009) Regularized Dual Averaging with step weights alpha_t = t (linearly growing weights for strongly convex regularizer!).
	wCur := append([]float64(nil), wUnif...)
	wErgodic := make([]float64, kCount)
	wBest := append([]float64(nil), wUnif...)
	bestObj := unifObj

	cumWeightedGrad := make([]float64, kCount)
	cumLinearOffset := 0.0
	totalWeight := 0.0

	for t := 1; t <= stepsT; t++ {
		totT, f0T, _, g0 := evalNonSmoothObjective(wCur, spec.Scenarios, mu)
		if totT < bestObj {
			bestObj = totT
			copy(wBest, wCur)
		}

		wt := float64(t) // Nesterov/Xiao O(1/T) strong-convexity weight schedule
		totalWeight += wt

		dotGW := 0.0
		for k := 0; k < kCount; k++ {
			cumWeightedGrad[k] += wt * g0[k]
			wErgodic[k] += wt * wCur[k]
			dotGW += g0[k] * wCur[k]
		}
		cumLinearOffset += wt * (f0T - dotGW)

		// Dual-average subgradient bar_g_t = cumWeightedGrad / totalWeight.
		barG := make([]float64, kCount)
		for k := 0; k < kCount; k++ {
			barG[k] = cumWeightedGrad[k] / totalWeight
		}
		// Proximal temperature tau_t = mu + gamma / sqrt(t).
		tauT := mu + gamma/math.Sqrt(float64(t))
		wCur, _ = solveEntropicMirrorMap(barG, tauT, wMin)
	}

	barGFinal := make([]float64, kCount)
	for k := 0; k < kCount; k++ {
		wErgodic[k] /= totalWeight
		barGFinal[k] = cumWeightedGrad[k] / totalWeight
	}

	ergObj, _, domIdx, _ := evalNonSmoothObjective(wErgodic, spec.Scenarios, mu)
	if bestObj < ergObj {
		ergObj = bestObj
		copy(wErgodic, wBest)
		_, _, domIdx, _ = evalNonSmoothObjective(wErgodic, spec.Scenarios, mu)
	}

	// Exact Nesterov convex conjugate lower bound:
	// For all w in Delta_{K,wMin}: f(w) >= (cumLinearOffset / totalWeight) + min_{u in Delta_{K,wMin}} (<barGFinal, u> + mu*h(u)).
	_, conjMinVal := solveEntropicMirrorMap(barGFinal, mu, wMin)
	dualLowerUSD := (cumLinearOffset / totalWeight) + conjMinVal
	dualityGap := math.Max(0.0, ergObj-dualLowerUSD)

	sumShare := 0.0
	minShareObs := 1.0
	tiersOut := make([]TierWeightItem, kCount)
	domSc := spec.Scenarios[domIdx]
	for k := 0; k < kCount; k++ {
		sumShare += wErgodic[k]
		if wErgodic[k] < minShareObs {
			minShareObs = wErgodic[k]
		}
		pct := wErgodic[k] * 100.0
		tiersOut[k] = TierWeightItem{
			TierName:           spec.TierNames[k],
			ErgodicSharePct:    round4(pct),
			DualAvgGradUSD:     round4(barGFinal[k]),
			BaseUnitRateUSD:    round4(domSc.BaseRateUSD[k]),
			ClampedShareBarPct: clampInt(int(math.Round(pct)), 0, 100),
		}
	}

	simplexOK := math.Abs(sumShare-1.0) <= 1e-8 && minShareObs >= wMin-1e-8
	bracketOK := dualLowerUSD <= ergObj+1e-7

	savingsPct := 0.0
	if unifObj > 0 {
		savingsPct = ((unifObj - ergObj) / unifObj) * 100.0
	}
	budgetUtilPct := (ergObj / spec.BudgetCapUSD) * 100.0
	ringPct := clampInt(int(math.Round(budgetUtilPct)), 0, 100)

	verdict := "CERTIFIED_DUAL_AVERAGING_ERGODIC_OPTIMAL"
	gateSolvent := true
	score := 98
	diag := fmt.Sprintf("Xiao-Nesterov RDA converged over T=%d steps: primal=$%.1f/hr, dual lower=$%.1f/hr (gap=$%.2f), -%.1f%% vs uniform.",
		stepsT, ergObj, dualLowerUSD, dualityGap, savingsPct)

	if ergObj > spec.BudgetCapUSD+1e-6 || !simplexOK || !bracketOK {
		verdict = "VIOLATED_DUAL_AVERAGING_BUDGET_BREACH"
		gateSolvent = false
		score = 20
		diag = fmt.Sprintf("Dual-averaging budget breach: minimax spend $%.1f/hr (certified Nesterov lower bound d*=$%.1f/hr) exceeds $%.0f/hr cap.",
			ergObj, dualLowerUSD, spec.BudgetCapUSD)
	} else if budgetUtilPct >= 85.0 {
		verdict = "WARN_DUAL_AVERAGING_HINGE_NEAR_CAP"
		gateSolvent = true
		score = 83
		diag = fmt.Sprintf("Non-smooth egress hinge kink active (%s): ergodic spend $%.1f/hr is %.1f%% of $%.0f/hr cap (gap=$%.2f).",
			domSc.ScenarioLabel, ergObj, budgetUtilPct, spec.BudgetCapUSD, dualityGap)
	}

	cname := strings.TrimSpace(spec.ControllerName)
	if cname == "" {
		cname = "dualaveraging-egress-commit-v42"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("dualaveraging|%s|%s|%d|%.4f|%.4f|%.4f|%s",
		cname, preset, stepsT, ergObj, dualLowerUSD, dualityGap, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &DualAveragingReport{
		PlanID:                    "dav_" + digestHex[:12],
		ControllerName:            cname,
		Preset:                    preset,
		TiersCount:                kCount,
		ScenariosCount:            mCount,
		HorizonStepsT:             stepsT,
		ErgodicPrimalObjUSD:       round4(ergObj),
		NesterovDualLowerUSD:      round4(dualLowerUSD),
		ErgodicDualityGapUSD:      round4(dualityGap),
		UniformBaselineUSD:        round4(unifObj),
		SavingsVsUniformPct:       round4(savingsPct),
		DominantScenarioLabel:     domSc.ScenarioLabel,
		BudgetCapUSD:              round4(spec.BudgetCapUSD),
		BudgetUtilizationPct:      round4(budgetUtilPct),
		ClampedBudgetRingPct:      ringPct,
		SimplexFeasibleVerified:   simplexOK,
		PrimalDualBracketVerified: bracketOK,
		SolvencyScorePct:          score,
		Diagnostic:                diag,
		TierAllocations:           tiersOut,
		Verdict:                   verdict,
		GateSolvent:               gateSolvent,
		ProofDigestSHA256:         digestHex,
	}, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}
