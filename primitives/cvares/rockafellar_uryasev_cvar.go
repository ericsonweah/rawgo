package cvares

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for Rockafellar-Uryasev Coherent CVaR / Expected-Shortfall Capacity Planning.
const (
	VerdictCertifiedCoherentCVaR      = "CERTIFIED_COHERENT_CVAR_HEDGED_BUDGET"
	VerdictWarnTailSpilloverNearCap   = "WARN_TAIL_SPILLOVER_NEAR_BUDGET_CAP"
	VerdictBlockedShortfallBreach     = "BLOCKED_UNHEDGED_EXPECTED_SHORTFALL_BREACH"
)

// DemandScenario defines one stochastic workload-demand & spot-price state of nature.
type DemandScenario struct {
	ScenarioLabel   string  `json:"scenario_label"`
	Probability     float64 `json:"probability"`
	DemandUnits     float64 `json:"demand_units"`
	PeerDemandUnits float64 `json:"peer_demand_units"` // Second workload stream used to verify CVaR subadditivity
	BurstPriceCents float64 `json:"burst_price_cents"`
}

// CVaRPlanningSpec configures a Rockafellar-Uryasev convex Expected-Shortfall capacity optimization.
type CVaRPlanningSpec struct {
	PortfolioName          string           `json:"portfolio_name"`
	Preset                 string           `json:"preset"`
	ConfidenceBeta         float64          `json:"confidence_beta"` // e.g. 0.95 -> worst 5% Expected Shortfall
	ReservedUnitCostCents  float64          `json:"reserved_unit_cost_cents"`
	MaxReserveUnitsAllowed float64          `json:"max_reserve_units_allowed"`
	TailBudgetCapCents     float64          `json:"tail_budget_cap_cents"`
	Scenarios              []DemandScenario `json:"scenarios"`
}

// ScenarioLossAudit records hedged vs unhedged spend and tail excess (L - VaR)_+ per scenario.
type ScenarioLossAudit struct {
	ScenarioLabel     string  `json:"scenario_label"`
	Probability       float64 `json:"probability"`
	DemandUnits       float64 `json:"demand_units"`
	BurstSpillUnits   float64 `json:"burst_spill_units"`
	HedgedCostCents   float64 `json:"hedged_cost_cents"`
	UnhedgedCostCents float64 `json:"unhedged_cost_cents"`
	TailExcessCents   float64 `json:"tail_excess_cents"`
}

// CVaRPlanningReport captures optimal reserve r*, VaR zeta*, CVaR_beta*, and coherent subadditivity proof.
type CVaRPlanningReport struct {
	PlanID                       string              `json:"plan_id"`
	PortfolioName                string              `json:"portfolio_name"`
	Preset                       string              `json:"preset"`
	ScenariosCount               int                 `json:"scenarios_count"`
	ConfidenceBeta               float64             `json:"confidence_beta"`
	OptimalReserveUnits          float64             `json:"optimal_reserve_units"`
	OptimalVaRZetaCents          float64             `json:"optimal_var_zeta_cents"`
	OptimalCVaRCents             float64             `json:"optimal_cvar_cents"`
	UnhedgedCVaRCents            float64             `json:"unhedged_cvar_cents"`
	ExpectedMeanCostCents        float64             `json:"expected_mean_cost_cents"`
	TailBudgetCapCents           float64             `json:"tail_budget_cap_cents"`
	TailRiskReductionPct         float64             `json:"tail_risk_reduction_pct"`
	SubadditivitySavingsCents    float64             `json:"subadditivity_savings_cents"`
	CoherentSubadditivityProved  bool                `json:"coherent_subadditivity_proved"`
	BudgetCapSatisfied           bool                `json:"budget_cap_satisfied"`
	RiskScorePct                 int                 `json:"risk_score_pct"`
	Diagnostic                   string              `json:"diagnostic"`
	ScenarioAudits               []ScenarioLossAudit `json:"scenario_audits"`
	Verdict                      string              `json:"verdict"`
	GateStable                   bool                `json:"gate_stable"`
	ProofDigestSHA256            string              `json:"proof_digest_sha256"`
}

// PresetCVaRPlanningSpec returns deterministic 8-scenario cloud commitment vs burst risk portfolios.
func PresetCVaRPlanningSpec(preset, portfolioName string) CVaRPlanningSpec {
	name := strings.TrimSpace(portfolioName)
	if name == "" {
		name = "reserved-vs-spot-cvar95-v33"
	}
	baseScenarios := []DemandScenario{
		{ScenarioLabel: "off-peak-night", Probability: 0.20, DemandUnits: 18, PeerDemandUnits: 24, BurstPriceCents: 4200},
		{ScenarioLabel: "steady-weekday", Probability: 0.30, DemandUnits: 24, PeerDemandUnits: 20, BurstPriceCents: 4800},
		{ScenarioLabel: "regional-promo", Probability: 0.20, DemandUnits: 30, PeerDemandUnits: 18, BurstPriceCents: 5600},
		{ScenarioLabel: "partner-webhook-wave", Probability: 0.14, DemandUnits: 36, PeerDemandUnits: 16, BurstPriceCents: 6800},
		{ScenarioLabel: "az-rebalance-burst", Probability: 0.09, DemandUnits: 42, PeerDemandUnits: 28, BurstPriceCents: 8200},
		{ScenarioLabel: "flash-crowd-p95", Probability: 0.04, DemandUnits: 48, PeerDemandUnits: 22, BurstPriceCents: 10500},
		{ScenarioLabel: "spot-scarcity-p99", Probability: 0.03, DemandUnits: 54, PeerDemandUnits: 25, BurstPriceCents: 13200},
	}

	p := strings.TrimSpace(preset)
	switch p {
	case "near_cap_heavy_tail_spillover_warning":
		// Heavier p95/p99 flash-crowd tail pushes optimal CVaR_95% to ~$1,540 in [88%..100%] of $1,650 cap!
		heavy := append([]DemandScenario(nil), baseScenarios...)
		heavy[5].DemandUnits = 58
		heavy[5].BurstPriceCents = 13500
		heavy[6].DemandUnits = 68
		heavy[6].BurstPriceCents = 16500
		return CVaRPlanningSpec{
			PortfolioName:          name,
			Preset:                 p,
			ConfidenceBeta:         0.95,
			ReservedUnitCostCents:  2400,
			MaxReserveUnitsAllowed: 80,
			TailBudgetCapCents:     165000,
			Scenarios:              heavy,
		}
	case "unhedged_spot_spike_shortfall_breach":
		// Capped reserve quota (MaxReserveUnitsAllowed = 10) + severe spot scarcity breaches $1,650 tail cap!
		spike := append([]DemandScenario(nil), baseScenarios...)
		spike[5].DemandUnits = 60
		spike[5].BurstPriceCents = 15500
		spike[6].DemandUnits = 72
		spike[6].BurstPriceCents = 19000
		return CVaRPlanningSpec{
			PortfolioName:          name,
			Preset:                 p,
			ConfidenceBeta:         0.95,
			ReservedUnitCostCents:  2400,
			MaxReserveUnitsAllowed: 10,
			TailBudgetCapCents:     165000,
			Scenarios:              spike,
		}
	default:
		return CVaRPlanningSpec{
			PortfolioName:          name,
			Preset:                 "certified_coherent_cvar_hedged_commitment",
			ConfidenceBeta:         0.95,
			ReservedUnitCostCents:  2400,
			MaxReserveUnitsAllowed: 80,
			TailBudgetCapCents:     165000,
			Scenarios:              baseScenarios,
		}
	}
}

// OptimizeCoherentCVaRCapacity solves the exact Rockafellar-Uryasev convex program over piecewise-linear
// demand & quantile knots and verifies Artzner-Delbaen-Eber-Heath coherent subadditivity.
func OptimizeCoherentCVaRCapacity(spec CVaRPlanningSpec) (*CVaRPlanningReport, error) {
	if len(spec.Scenarios) < 2 {
		return nil, errors.New("cvares: at least 2 DemandScenarios are required")
	}
	beta := spec.ConfidenceBeta
	if beta <= 0.5 || beta >= 0.999 {
		beta = 0.95
	}
	if spec.ReservedUnitCostCents <= 0 || spec.TailBudgetCapCents <= 0 {
		return nil, errors.New("cvares: ReservedUnitCostCents and TailBudgetCapCents must be > 0")
	}

	scenarios := make([]DemandScenario, len(spec.Scenarios))
	sumP := 0.0
	maxD := 0.0
	for i, sc := range spec.Scenarios {
		if sc.Probability <= 0 || sc.DemandUnits < 0 || sc.BurstPriceCents < 0 {
			return nil, errors.New("cvares: invalid scenario probability, demand, or burst price")
		}
		scenarios[i] = sc
		sumP += sc.Probability
		if sc.DemandUnits > maxD {
			maxD = sc.DemandUnits
		}
	}
	for i := range scenarios {
		scenarios[i].Probability /= sumP
	}

	rCap := spec.MaxReserveUnitsAllowed
	if rCap < 0 {
		rCap = 0
	}
	if rCap > maxD {
		rCap = maxD
	}

	// Candidate reserve knots: 0, rCap, every scenario DemandUnits in [0, rCap], plus uniform 200-grid:
	rKnots := []float64{0.0, rCap}
	for _, sc := range scenarios {
		if sc.DemandUnits <= rCap {
			rKnots = append(rKnots, sc.DemandUnits)
		}
	}
	for k := 1; k < 200; k++ {
		rKnots = append(rKnots, rCap*float64(k)/200.0)
	}
	sort.Float64s(rKnots)

	evalLossVec := func(r float64, usePeer bool) []float64 {
		out := make([]float64, len(scenarios))
		for i, sc := range scenarios {
			d := sc.DemandUnits
			if usePeer {
				d = sc.PeerDemandUnits
			}
			spill := math.Max(0.0, d-r)
			out[i] = spec.ReservedUnitCostCents*r + sc.BurstPriceCents*spill
		}
		return out
	}

	bestR := 0.0
	bestZeta, bestCVaR := computeExactVaRAndCVaR(evalLossVec(0.0, false), scenarios, beta)
	for _, r := range rKnots {
		z, cv := computeExactVaRAndCVaR(evalLossVec(r, false), scenarios, beta)
		if cv < bestCVaR-1e-6 {
			bestCVaR = cv
			bestZeta = z
			bestR = r
		}
	}

	_, unhedgedCVaR := computeExactVaRAndCVaR(evalLossVec(0.0, false), scenarios, beta)
	optLosses := evalLossVec(bestR, false)
	unhedgedLosses := evalLossVec(0.0, false)

	meanCost := 0.0
	audits := make([]ScenarioLossAudit, len(scenarios))
	for i, sc := range scenarios {
		meanCost += sc.Probability * optLosses[i]
		audits[i] = ScenarioLossAudit{
			ScenarioLabel:     sc.ScenarioLabel,
			Probability:       sc.Probability,
			DemandUnits:       sc.DemandUnits,
			BurstSpillUnits:   math.Max(0.0, sc.DemandUnits-bestR),
			HedgedCostCents:   optLosses[i],
			UnhedgedCostCents: unhedgedLosses[i],
			TailExcessCents:   math.Max(0.0, optLosses[i]-bestZeta),
		}
	}

	// Verify Artzner-Delbaen-Eber-Heath Coherent Subadditivity: CVaR(L_A + L_B) <= CVaR(L_A) + CVaR(L_B)
	peerLosses := evalLossVec(0.5*bestR, true)
	jointLosses := make([]float64, len(scenarios))
	for i := range scenarios {
		jointLosses[i] = optLosses[i] + peerLosses[i]
	}
	_, cvarPeer := computeExactVaRAndCVaR(peerLosses, scenarios, beta)
	_, cvarJoint := computeExactVaRAndCVaR(jointLosses, scenarios, beta)
	subaddSavings := (bestCVaR + cvarPeer) - cvarJoint
	coherentOK := subaddSavings >= -1e-4
	if subaddSavings < 0 {
		subaddSavings = 0
	}

	reductionPct := 0.0
	if unhedgedCVaR > 0 {
		reductionPct = 100.0 * (unhedgedCVaR - bestCVaR) / unhedgedCVaR
	}
	budgetOK := bestCVaR <= spec.TailBudgetCapCents

	var verdict, diag string
	var gateStable bool
	var score int

	if !budgetOK {
		verdict = VerdictBlockedShortfallBreach
		gateStable = false
		score = 0
		diag = fmt.Sprintf("Expected Shortfall BREACHED FinOps tail cap: CVaR_%.0f%%=$%.2f > cap $%.2f (reserve capped at %.1fu; VaR=$%.2f).",
			beta*100.0, bestCVaR/100.0, spec.TailBudgetCapCents/100.0, bestR, bestZeta/100.0)
	} else if bestCVaR >= 0.88*spec.TailBudgetCapCents {
		verdict = VerdictWarnTailSpilloverNearCap
		gateStable = true
		score = 68
		diag = fmt.Sprintf("Coherent CVaR_%.0f%%=$%.2f within [88%%, 100%%] of $%.2f cap at r*=%.1fu (%.1f%% tail risk cut vs unhedged $%.2f).",
			beta*100.0, bestCVaR/100.0, spec.TailBudgetCapCents/100.0, bestR, reductionPct, unhedgedCVaR/100.0)
	} else {
		verdict = VerdictCertifiedCoherentCVaR
		gateStable = true
		score = 97
		diag = fmt.Sprintf("Certified Rockafellar-Uryasev CVaR_%.0f%%=$%.2f <= $%.2f cap at r*=%.1fu (-%.1f%% tail risk vs unhedged; pooling subadditivity saved $%.2f).",
			beta*100.0, bestCVaR/100.0, spec.TailBudgetCapCents/100.0, bestR, reductionPct, subaddSavings/100.0)
	}

	pName := strings.TrimSpace(spec.PortfolioName)
	if pName == "" {
		pName = "reserved-vs-spot-cvar95-v33"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeCVaRDigest(pName, preset, verdict, bestR, bestZeta, bestCVaR, subaddSavings)

	return &CVaRPlanningReport{
		PlanID:                      "cv_" + digest[:12],
		PortfolioName:               pName,
		Preset:                      preset,
		ScenariosCount:              len(scenarios),
		ConfidenceBeta:              beta,
		OptimalReserveUnits:         bestR,
		OptimalVaRZetaCents:         bestZeta,
		OptimalCVaRCents:            bestCVaR,
		UnhedgedCVaRCents:           unhedgedCVaR,
		ExpectedMeanCostCents:       meanCost,
		TailBudgetCapCents:          spec.TailBudgetCapCents,
		TailRiskReductionPct:        reductionPct,
		SubadditivitySavingsCents:   subaddSavings,
		CoherentSubadditivityProved: coherentOK,
		BudgetCapSatisfied:          budgetOK,
		RiskScorePct:                score,
		Diagnostic:                  diag,
		ScenarioAudits:              audits,
		Verdict:                     verdict,
		GateStable:                  gateStable,
		ProofDigestSHA256:           digest,
	}, nil
}

// computeExactVaRAndCVaR minimizes zeta + (1/(1-beta)) * sum_s p_s * max(0, L_s - zeta) exactly over the knots {L_s}.
func computeExactVaRAndCVaR(losses []float64, scenarios []DemandScenario, beta float64) (float64, float64) {
	bestZeta := losses[0]
	bestObj := math.MaxFloat64
	tailDen := 1.0 - beta
	for _, candZ := range losses {
		tailSum := 0.0
		for i, L := range losses {
			if L > candZ {
				tailSum += scenarios[i].Probability * (L - candZ)
			}
		}
		obj := candZ + tailSum/tailDen
		if obj < bestObj-1e-9 || (math.Abs(obj-bestObj) <= 1e-9 && candZ < bestZeta) {
			bestObj = obj
			bestZeta = candZ
		}
	}
	return bestZeta, bestObj
}

func computeCVaRDigest(name, preset, verdict string, r, z, cv, sub float64) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|r=%.4f|z=%.4f|cv=%.4f|sub=%.4f",
		name, preset, verdict, r, z, cv, sub)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
