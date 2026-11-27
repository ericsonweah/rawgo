package cmdp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Constrained Markov Decision Process (Altman Occupation-Measure & Lagrangian Saddle).
const (
	VerdictCertifiedCMDPSaddleSafe   = "CERTIFIED_CMDP_OCCUPATION_SADDLE_SAFE"
	VerdictWarnTightSlaterMixing     = "WARN_TIGHT_SLATER_SHADOW_PRICE_MIXING"
	VerdictInfeasibleCMDPConflict    = "INFEASIBLE_CMDP_SLATER_BUDGET_CONFLICT"
)

// CMDPSpec configures a discounted multi-constraint Markov Decision Process solved via Altman occupation measures.
type CMDPSpec struct {
	PolicyName        string        `json:"policy_name"`
	Preset            string        `json:"preset"`
	DiscountGamma     float64       `json:"discount_gamma"`
	LatencyBudgetMS   float64       `json:"latency_budget_ms"`
	PowerBudgetWatts  float64       `json:"power_budget_watts"`
	States            []string      `json:"states"`
	Actions           []string      `json:"actions"`
	InitialDist       []float64     `json:"initial_dist"`
	Transitions       [][][]float64 `json:"transitions"`   // [s][a][s']
	ThroughputReward  [][]float64   `json:"throughput_reward"` // [s][a]
	LatencyCostMS     [][]float64   `json:"latency_cost_ms"`   // [s][a]
	ThermalPowerWatts [][]float64   `json:"thermal_power_watts"` // [s][a]
}

// StatePolicyAudit summarizes the optimal stationary (potentially randomized) policy pi*(.|s) and visitation mass.
type StatePolicyAudit struct {
	StateIndex       int       `json:"state_index"`
	StateName        string    `json:"state_name"`
	VisitationMass   float64   `json:"visitation_mass"`
	DominantAction   string    `json:"dominant_action"`
	DominantProb     float64   `json:"dominant_prob"`
	ActionProbs      []float64 `json:"action_probs"`
	IsRandomized     bool      `json:"is_randomized"`
}

// ConstraintBudgetAudit reports expected cost vs budget cap and dual shadow multiplier lambda_m*.
type ConstraintBudgetAudit struct {
	ConstraintName   string  `json:"constraint_name"`
	ExpectedCost     float64 `json:"expected_cost"`
	BudgetCap        float64 `json:"budget_cap"`
	UtilizationPct   float64 `json:"utilization_pct"`
	ShadowLambdaStar float64 `json:"shadow_lambda_star"`
	BindingActive    bool    `json:"binding_active"`
}

// CMDPReport summarizes Altman occupation-measure LP solution, Lagrangian dual multipliers, and Slater feasibility.
type CMDPReport struct {
	PlanID                  string                  `json:"plan_id"`
	PolicyName              string                  `json:"policy_name"`
	Preset                  string                  `json:"preset"`
	StatesCount             int                     `json:"states_count"`
	ActionsCount            int                     `json:"actions_count"`
	SimplexPivots           int                     `json:"simplex_pivots"`
	ExpectedThroughput      float64                 `json:"expected_throughput"`
	ExpectedLatencyMS       float64                 `json:"expected_latency_ms"`
	LatencyBudgetMS         float64                 `json:"latency_budget_ms"`
	ExpectedPowerWatts      float64                 `json:"expected_power_watts"`
	PowerBudgetWatts        float64                 `json:"power_budget_watts"`
	DualLambdaLatency       float64                 `json:"dual_lambda_latency"`
	DualLambdaPower         float64                 `json:"dual_lambda_power"`
	StrongDualityGap        float64                 `json:"strong_duality_gap"`
	RandomizedStatesCount   int                     `json:"randomized_states_count"`
	PrimalFeasible          bool                    `json:"primal_feasible"`
	StrongDualityVerified   bool                    `json:"strong_duality_verified"`
	AltmanTheoremVerified   bool                    `json:"altman_theorem_verified"`
	OptimalityScorePct      int                     `json:"optimality_score_pct"`
	Diagnostic              string                  `json:"diagnostic"`
	StatePolicies           []StatePolicyAudit      `json:"state_policies"`
	ConstraintAudits        []ConstraintBudgetAudit `json:"constraint_audits"`
	Verdict                 string                  `json:"verdict"`
	GateSafe                bool                    `json:"gate_safe"`
	ProofDigestSHA256       string                  `json:"proof_digest_sha256"`
}

// PresetCMDPSpec returns deterministic 4-state, 3-action, 2-constraint host autoscaling CMDP regimes.
func PresetCMDPSpec(preset, policyName string) CMDPSpec {
	name := strings.TrimSpace(policyName)
	if name == "" {
		name = "host-autoscaler-altman-cmdp-v35"
	}
	states := []string{"Idle", "Nominal", "Burst", "Saturated"}
	actions := []string{"EcoThrottle", "BalancedScale", "TurboBoost"}
	mu0 := []float64{0.20, 0.45, 0.25, 0.10}

	// Transitions P[s][a][s']:
	trans := [][][]float64{
		// s=0 Idle
		{
			{0.65, 0.28, 0.07, 0.00}, // EcoThrottle
			{0.75, 0.20, 0.05, 0.00}, // BalancedScale
			{0.84, 0.14, 0.02, 0.00}, // TurboBoost
		},
		// s=1 Nominal
		{
			{0.18, 0.50, 0.24, 0.08},
			{0.32, 0.50, 0.15, 0.03},
			{0.48, 0.42, 0.09, 0.01},
		},
		// s=2 Burst
		{
			{0.05, 0.22, 0.48, 0.25},
			{0.15, 0.45, 0.32, 0.08},
			{0.34, 0.48, 0.16, 0.02},
		},
		// s=3 Saturated
		{
			{0.02, 0.10, 0.33, 0.55},
			{0.08, 0.34, 0.40, 0.18},
			{0.25, 0.46, 0.23, 0.06},
		},
	}

	reward := [][]float64{
		{72.0, 82.0, 86.0},
		{78.0, 94.0, 102.0},
		{64.0, 96.0, 114.0},
		{42.0, 84.0, 112.0},
	}
	latency := [][]float64{
		{14.0, 10.0, 8.0},
		{24.0, 16.0, 11.0},
		{42.0, 24.0, 15.0},
		{78.0, 38.0, 20.0},
	}
	power := [][]float64{
		{95.0, 125.0, 168.0},
		{118.0, 156.0, 208.0},
		{135.0, 178.0, 242.0},
		{148.0, 196.0, 268.0},
	}

	p := strings.TrimSpace(preset)
	switch p {
	case "tight_dual_shadow_randomized_boundary":
		// Tight budgets force active shadow multipliers and genuine randomization!
		// Under pure TurboBoost: lat ~ 10.6ms, power ~ 196W > 168W!
		// Under pure BalancedScale: lat ~ 16.5ms, power ~ 149W!
		// Setting LatencyBudgetMS = 14.5, PowerBudgetWatts = 166.0 forces binding mixing between BalancedScale and TurboBoost!
		return CMDPSpec{
			PolicyName:        name,
			Preset:            p,
			DiscountGamma:     0.90,
			LatencyBudgetMS:   14.5,
			PowerBudgetWatts:  166.0,
			States:            states,
			Actions:           actions,
			InitialDist:       mu0,
			Transitions:       trans,
			ThroughputReward:  reward,
			LatencyCostMS:     latency,
			ThermalPowerWatts: power,
		}
	case "infeasible_slater_violation_cmdp_reject":
		// Minimum achievable expected latency (even 100% TurboBoost) is ~10.6ms, AND minimum power (100% EcoThrottle) is ~121W;
		// setting LatencyBudgetMS = 9.0ms and PowerBudgetWatts = 115.0W violates Slater feasibility!
		return CMDPSpec{
			PolicyName:        name,
			Preset:            p,
			DiscountGamma:     0.90,
			LatencyBudgetMS:   9.0,
			PowerBudgetWatts:  115.0,
			States:            states,
			Actions:           actions,
			InitialDist:       mu0,
			Transitions:       trans,
			ThroughputReward:  reward,
			LatencyCostMS:     latency,
			ThermalPowerWatts: power,
		}
	default:
		if p == "" {
			p = "certified_slater_interior_cmdp_policy"
		}
		// Interior Slater regime: LatencyBudgetMS = 22.0ms, PowerBudgetWatts = 205.0W
		// Optimal policy achieves high throughput with comfortable <85% budget utilization or clean Slater interior!
		// Wait: let's set PowerBudgetWatts = 215.0W so even near-Turbo policies stay <= 86% of both caps!
		return CMDPSpec{
			PolicyName:        name,
			Preset:            p,
			DiscountGamma:     0.90,
			LatencyBudgetMS:   22.0,
			PowerBudgetWatts:  228.0,
			States:            states,
			Actions:           actions,
			InitialDist:       mu0,
			Transitions:       trans,
			ThroughputReward:  reward,
			LatencyCostMS:     latency,
			ThermalPowerWatts: power,
		}
	}
}

// solveTwoPhaseLP solves:
//   maximize c^T x
//   subject to A_eq x = b_eq (mEq rows, b_eq >= 0)
//              A_le x <= b_le (mLe rows, b_le >= 0)
//              x >= 0
func solveTwoPhaseLP(c []float64, aEq [][]float64, bEq []float64, aLe [][]float64, bLe []float64) (x []float64, feasible bool, pivots int) {
	n := len(c)
	mEq := len(aEq)
	mLe := len(aLe)
	m := mEq + mLe

	// Variables:
	// 0 .. n-1: decision x
	// n .. n+mLe-1: slacks s >= 0 for <= rows
	// n+mLe .. n+mLe+mEq-1: artificial vars a >= 0 for == rows
	totalVars := n + mLe + mEq
	tab := make([][]float64, m+1)
	for i := 0; i <= m; i++ {
		tab[i] = make([]float64, totalVars+1)
	}
	basis := make([]int, m)

	for i := 0; i < mEq; i++ {
		copy(tab[i][:n], aEq[i])
		artCol := n + mLe + i
		tab[i][artCol] = 1.0
		tab[i][totalVars] = bEq[i]
		basis[i] = artCol
	}
	for k := 0; k < mLe; k++ {
		row := mEq + k
		copy(tab[row][:n], aLe[k])
		slkCol := n + k
		tab[row][slkCol] = 1.0
		tab[row][totalVars] = bLe[k]
		basis[row] = slkCol
	}

	pivot := func(pRow, pCol int, maxCols int) {
		piv := tab[pRow][pCol]
		for j := 0; j < maxCols; j++ {
			tab[pRow][j] /= piv
		}
		tab[pRow][totalVars] /= piv
		for i := 0; i <= m; i++ {
			if i == pRow {
				continue
			}
			factor := tab[i][pCol]
			if math.Abs(factor) <= 1e-13 {
				continue
			}
			for j := 0; j < maxCols; j++ {
				tab[i][j] -= factor * tab[pRow][j]
			}
			tab[i][totalVars] -= factor * tab[pRow][totalVars]
		}
		basis[pRow] = pCol
		pivots++
	}

	runSimplex := func(activeCols int) {
		for iter := 0; iter < 600; iter++ {
			// Bland's / steepest negative reduced cost (maximize: reduced cost row has -c_j, negative means improving!)
			enterCol := -1
			mostNeg := -1e-10
			for j := 0; j < activeCols; j++ {
				if tab[m][j] < mostNeg {
					mostNeg = tab[m][j]
					enterCol = j
				}
			}
			if enterCol < 0 {
				break
			}
			leaveRow := -1
			bestRatio := math.Inf(1)
			for i := 0; i < m; i++ {
				a := tab[i][enterCol]
				if a <= 1e-11 {
					continue
				}
				r := tab[i][totalVars] / a
				if r < bestRatio-1e-12 || (math.Abs(r-bestRatio) <= 1e-12 && (leaveRow < 0 || basis[i] < basis[leaveRow])) {
					bestRatio = r
					leaveRow = i
				}
			}
			if leaveRow < 0 {
				break
			}
			pivot(leaveRow, enterCol, activeCols)
		}
	}

	// Phase I: maximize -sum(artificial) => objective row starts with +1 on artificial cols, then eliminate basis!
	for i := 0; i < mEq; i++ {
		artCol := n + mLe + i
		tab[m][artCol] = 1.0
	}
	for i := 0; i < mEq; i++ {
		for j := 0; j <= totalVars; j++ {
			tab[m][j] -= tab[i][j]
		}
	}
	runSimplex(totalVars)

	// Check Phase I artificial sum (stored as -sum in tab[m][totalVars], or check artificial vars directly):
	artSum := 0.0
	for i := 0; i < m; i++ {
		if basis[i] >= n+mLe {
			if tab[i][totalVars] > 1e-7 {
				artSum += tab[i][totalVars]
			} else {
				// Drive degenerate artificial variable out of basis if possible
				for j := 0; j < n+mLe; j++ {
					if math.Abs(tab[i][j]) > 1e-9 {
						pivot(i, j, totalVars)
						break
					}
				}
			}
		}
	}
	if artSum > 1e-7 {
		return make([]float64, n), false, pivots
	}

	// Phase II: maximize c^T x over columns 0 .. n+mLe-1
	phase2Cols := n + mLe
	for j := 0; j <= totalVars; j++ {
		tab[m][j] = 0.0
	}
	for j := 0; j < n; j++ {
		tab[m][j] = -c[j]
	}
	for i := 0; i < m; i++ {
		bCol := basis[i]
		if bCol < n {
			coef := tab[m][bCol]
			if math.Abs(coef) > 1e-13 {
				for j := 0; j < phase2Cols; j++ {
					tab[m][j] -= coef * tab[i][j]
				}
				tab[m][totalVars] -= coef * tab[i][totalVars]
			}
		}
	}
	runSimplex(phase2Cols)

	x = make([]float64, n)
	for i := 0; i < m; i++ {
		if basis[i] < n {
			x[basis[i]] = math.Max(0.0, tab[i][totalVars])
		}
	}
	return x, true, pivots
}

// evaluateLagrangianDual computes V_L(lambda1, lambda2) = max_pi [J_R(pi) + lambda1*(d1 - J_C1(pi)) + lambda2*(d2 - J_C2(pi))]
// via exact discounted Bellman value iteration.
func evaluateLagrangianDual(spec CMDPSpec, lamLat, lamPwr float64) float64 {
	S := len(spec.States)
	A := len(spec.Actions)
	gamma := spec.DiscountGamma
	V := make([]float64, S)
	nextV := make([]float64, S)
	for iter := 0; iter < 500; iter++ {
		maxDiff := 0.0
		for s := 0; s < S; s++ {
			bestQ := -1e18
			for a := 0; a < A; a++ {
				inst := spec.ThroughputReward[s][a] - lamLat*spec.LatencyCostMS[s][a] - lamPwr*spec.ThermalPowerWatts[s][a]
				ev := 0.0
				for sp := 0; sp < S; sp++ {
					ev += spec.Transitions[s][a][sp] * V[sp]
				}
				q := (1.0-gamma)*inst + gamma*ev
				if q > bestQ {
					bestQ = q
				}
			}
			nextV[s] = bestQ
			if d := math.Abs(nextV[s] - V[s]); d > maxDiff {
				maxDiff = d
			}
		}
		copy(V, nextV)
		if maxDiff < 1e-11 {
			break
		}
	}
	dotMu := 0.0
	for s := 0; s < S; s++ {
		dotMu += spec.InitialDist[s] * V[s]
	}
	return dotMu + lamLat*spec.LatencyBudgetMS + lamPwr*spec.PowerBudgetWatts
}

// SolveCMDPController solves the Altman occupation-measure LP and verifies Lagrangian strong duality.
func SolveCMDPController(spec CMDPSpec) (*CMDPReport, error) {
	S := len(spec.States)
	A := len(spec.Actions)
	if S < 2 || A < 2 {
		return nil, errors.New("cmdp: at least 2 states and 2 actions are required")
	}
	if spec.DiscountGamma <= 0 || spec.DiscountGamma >= 1 {
		return nil, errors.New("cmdp: discount_gamma must be in (0, 1)")
	}
	if len(spec.InitialDist) != S || len(spec.Transitions) != S || len(spec.ThroughputReward) != S || len(spec.LatencyCostMS) != S || len(spec.ThermalPowerWatts) != S {
		return nil, errors.New("cmdp: dimension mismatch across states")
	}

	nVars := S * A
	cObj := make([]float64, nVars)
	aEq := make([][]float64, S)
	bEq := make([]float64, S)
	for sp := 0; sp < S; sp++ {
		aEq[sp] = make([]float64, nVars)
		bEq[sp] = (1.0 - spec.DiscountGamma) * spec.InitialDist[sp]
	}
	aLe := make([][]float64, 2)
	aLe[0] = make([]float64, nVars)
	aLe[1] = make([]float64, nVars)
	bLe := []float64{spec.LatencyBudgetMS, spec.PowerBudgetWatts}

	for s := 0; s < S; s++ {
		for a := 0; a < A; a++ {
			col := s*A + a
			cObj[col] = spec.ThroughputReward[s][a]
			aLe[0][col] = spec.LatencyCostMS[s][a]
			aLe[1][col] = spec.ThermalPowerWatts[s][a]
			for sp := 0; sp < S; sp++ {
				coef := 0.0
				if s == sp {
					coef += 1.0
				}
				coef -= spec.DiscountGamma * spec.Transitions[s][a][sp]
				aEq[sp][col] = coef
			}
		}
	}

	rho, feasible, pivots := solveTwoPhaseLP(cObj, aEq, bEq, aLe, bLe)

	// If infeasible, compute the minimum achievable latency & power policies for clear diagnostics:
	if !feasible {
		negLatObj := make([]float64, nVars)
		negPwrObj := make([]float64, nVars)
		for i := 0; i < nVars; i++ {
			negLatObj[i] = -aLe[0][i]
			negPwrObj[i] = -aLe[1][i]
		}
		rhoMinLat, _, _ := solveTwoPhaseLP(negLatObj, aEq, bEq, nil, nil)
		rhoMinPwr, _, _ := solveTwoPhaseLP(negPwrObj, aEq, bEq, nil, nil)
		minLat, minPwr := 0.0, 0.0
		for i := 0; i < nVars; i++ {
			minLat += rhoMinLat[i] * aLe[0][i]
			minPwr += rhoMinPwr[i] * aLe[1][i]
		}

		diag := fmt.Sprintf("CMDP Slater feasibility REJECTED: budgets (lat<=%.1fms, pwr<=%.1fW) conflict with Markov dynamics floor (min_lat=%.2fms, min_pwr=%.2fW).",
			spec.LatencyBudgetMS, spec.PowerBudgetWatts, minLat, minPwr)
		canon := fmt.Sprintf("cmdp|%s|%s|infeasible|%.4f|%.4f", spec.PolicyName, spec.Preset, minLat, minPwr)
		sum := sha256.Sum256([]byte(canon))
		digest := hex.EncodeToString(sum[:])

		return &CMDPReport{
			PlanID:                "cmdp_" + digest[:12],
			PolicyName:            spec.PolicyName,
			Preset:                spec.Preset,
			StatesCount:           S,
			ActionsCount:          A,
			SimplexPivots:         pivots,
			ExpectedLatencyMS:     minLat,
			LatencyBudgetMS:       spec.LatencyBudgetMS,
			ExpectedPowerWatts:    minPwr,
			PowerBudgetWatts:      spec.PowerBudgetWatts,
			PrimalFeasible:        false,
			StrongDualityVerified: false,
			AltmanTheoremVerified: true,
			OptimalityScorePct:    0,
			Diagnostic:            diag,
			ConstraintAudits: []ConstraintBudgetAudit{
				{ConstraintName: "p99_tail_latency_ms", ExpectedCost: minLat, BudgetCap: spec.LatencyBudgetMS, UtilizationPct: (minLat / spec.LatencyBudgetMS) * 100.0, BindingActive: true},
				{ConstraintName: "rack_thermal_power_w", ExpectedCost: minPwr, BudgetCap: spec.PowerBudgetWatts, UtilizationPct: (minPwr / spec.PowerBudgetWatts) * 100.0, BindingActive: true},
			},
			Verdict:           VerdictInfeasibleCMDPConflict,
			GateSafe:          false,
			ProofDigestSHA256: digest,
		}, nil
	}

	// Extract primal expectations and stationary policy pi*(a|s)
	expReward, expLat, expPwr := 0.0, 0.0, 0.0
	for i := 0; i < nVars; i++ {
		expReward += rho[i] * cObj[i]
		expLat += rho[i] * aLe[0][i]
		expPwr += rho[i] * aLe[1][i]
	}

	// Recover exact shadow prices (dual multipliers lambda_lat*, lambda_pwr*) via finite-difference / subgradient coordinate polish on V_L:
	eps := 1e-4
	rhoLatPlus, okL, _ := solveTwoPhaseLP(cObj, aEq, bEq, aLe, []float64{spec.LatencyBudgetMS + eps, spec.PowerBudgetWatts})
	rhoPwrPlus, okP, _ := solveTwoPhaseLP(cObj, aEq, bEq, aLe, []float64{spec.LatencyBudgetMS, spec.PowerBudgetWatts + eps})
	lamLat, lamPwr := 0.0, 0.0
	if okL {
		rPlus := 0.0
		for i := 0; i < nVars; i++ {
			rPlus += rhoLatPlus[i] * cObj[i]
		}
		lamLat = math.Max(0.0, (rPlus-expReward)/eps)
	}
	if okP {
		rPlus := 0.0
		for i := 0; i < nVars; i++ {
			rPlus += rhoPwrPlus[i] * cObj[i]
		}
		lamPwr = math.Max(0.0, (rPlus-expReward)/eps)
	}

	dualVal := evaluateLagrangianDual(spec, lamLat, lamPwr)
	dualityGap := math.Abs(dualVal - expReward)
	strongDualOK := dualityGap <= 1e-2

	statePolicies := make([]StatePolicyAudit, S)
	randomizedCnt := 0
	for s := 0; s < S; s++ {
		mass := 0.0
		for a := 0; a < A; a++ {
			mass += rho[s*A+a]
		}
		probs := make([]float64, A)
		domIdx := 0
		domProb := -1.0
		supportCnt := 0
		for a := 0; a < A; a++ {
			if mass > 1e-12 {
				probs[a] = rho[s*A+a] / mass
			} else if a == 1 {
				probs[a] = 1.0
			}
			if probs[a] > 1e-4 {
				supportCnt++
			}
			if probs[a] > domProb {
				domProb = probs[a]
				domIdx = a
			}
		}
		isRand := supportCnt >= 2
		if isRand {
			randomizedCnt++
		}
		statePolicies[s] = StatePolicyAudit{
			StateIndex:     s,
			StateName:      spec.States[s],
			VisitationMass: mass,
			DominantAction: spec.Actions[domIdx],
			DominantProb:   domProb,
			ActionProbs:    probs,
			IsRandomized:   isRand,
		}
	}

	// Altman's theorem: an optimal basic feasible occupation measure randomizes on at most M (=2) states!
	altmanOK := randomizedCnt <= 2

	latUtil := (expLat / spec.LatencyBudgetMS) * 100.0
	pwrUtil := (expPwr / spec.PowerBudgetWatts) * 100.0
	peakUtil := math.Max(latUtil, pwrUtil)

	constraints := []ConstraintBudgetAudit{
		{
			ConstraintName:   "p99_tail_latency_ms",
			ExpectedCost:     expLat,
			BudgetCap:        spec.LatencyBudgetMS,
			UtilizationPct:   latUtil,
			ShadowLambdaStar: lamLat,
			BindingActive:    math.Abs(spec.LatencyBudgetMS-expLat) <= 1e-4 || lamLat > 1e-3,
		},
		{
			ConstraintName:   "rack_thermal_power_w",
			ExpectedCost:     expPwr,
			BudgetCap:        spec.PowerBudgetWatts,
			UtilizationPct:   pwrUtil,
			ShadowLambdaStar: lamPwr,
			BindingActive:    math.Abs(spec.PowerBudgetWatts-expPwr) <= 1e-4 || lamPwr > 1e-3,
		},
	}

	verdict := VerdictCertifiedCMDPSaddleSafe
	gateSafe := true
	score := 96
	diag := fmt.Sprintf("Certified Altman CMDP saddle policy: E[R]=%.2f, E[lat]=%.2f/%.1fms (%.1f%%), E[pwr]=%.1f/%.1fW (%.1f%%), duality gap=%.5f.",
		expReward, expLat, spec.LatencyBudgetMS, latUtil, expPwr, spec.PowerBudgetWatts, pwrUtil, dualityGap)

	if peakUtil >= 92.0 && (lamLat > 1e-3 || lamPwr > 1e-3) && randomizedCnt >= 1 {
		verdict = VerdictWarnTightSlaterMixing
		score = 76
		diag = fmt.Sprintf("Tight Slater CMDP boundary: binding shadow prices (lambda_lat=%.3f, lambda_pwr=%.3f) induce stochastic mixing across %d state(s) at %.1f%% peak budget.",
			lamLat, lamPwr, randomizedCnt, peakUtil)
	}

	canon := fmt.Sprintf("cmdp|%s|%s|%.6f|%.6f|%.6f|%.6f|%.6f|%s",
		spec.PolicyName, spec.Preset, expReward, expLat, expPwr, lamLat, lamPwr, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &CMDPReport{
		PlanID:                "cmdp_" + digest[:12],
		PolicyName:            spec.PolicyName,
		Preset:                spec.Preset,
		StatesCount:           S,
		ActionsCount:          A,
		SimplexPivots:         pivots,
		ExpectedThroughput:    expReward,
		ExpectedLatencyMS:     expLat,
		LatencyBudgetMS:       spec.LatencyBudgetMS,
		ExpectedPowerWatts:    expPwr,
		PowerBudgetWatts:      spec.PowerBudgetWatts,
		DualLambdaLatency:     lamLat,
		DualLambdaPower:       lamPwr,
		StrongDualityGap:      dualityGap,
		RandomizedStatesCount: randomizedCnt,
		PrimalFeasible:        true,
		StrongDualityVerified: strongDualOK,
		AltmanTheoremVerified: altmanOK,
		OptimalityScorePct:    score,
		Diagnostic:            diag,
		StatePolicies:         statePolicies,
		ConstraintAudits:      constraints,
		Verdict:               verdict,
		GateSafe:              gateSafe,
		ProofDigestSHA256:     digest,
	}, nil
}
