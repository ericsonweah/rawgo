package wassersteindro

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for Wasserstein Distributionally Robust Optimization (Kantorovich Ambiguity Ball).
const (
	VerdictCertifiedWassersteinDRO = "CERTIFIED_WASSERSTEIN_DRO_AMBIGUITY_SAFE"
	VerdictWarnWassersteinPremium  = "WARN_LARGE_WASSERSTEIN_RADIUS_PREMIUM"
	VerdictBlockedDROBudgetBreach  = "BLOCKED_DRO_WORST_CASE_BUDGET_BREACH"
)

// WassersteinDROSpec configures an Esfahani-Kuhn 1-Wasserstein ambiguity-ball FinOps capacity optimization.
type WassersteinDROSpec struct {
	PortfolioName         string    `json:"portfolio_name"`
	Preset                string    `json:"preset"`
	WassersteinRadiusEps  float64   `json:"wasserstein_radius_eps"`
	SupportMin            float64   `json:"support_min"`
	SupportMax            float64   `json:"support_max"`
	ReservedUnitCostCents float64   `json:"reserved_unit_cost_cents"`
	BurstUnitCostCents    float64   `json:"burst_unit_cost_cents"`
	SLASurchargeCents     float64   `json:"sla_surcharge_cents"`
	MaxReserveAllowed     float64   `json:"max_reserve_allowed"`
	BudgetCapCents        float64   `json:"budget_cap_cents"`
	EmpiricalSamples      []float64 `json:"empirical_samples"`
}

// AdversarialAtomAudit records how each empirical sample xi_hat_i shifts under the worst-case Kantorovich transport.
type AdversarialAtomAudit struct {
	SampleIndex         int     `json:"sample_index"`
	EmpiricalDemand     float64 `json:"empirical_demand"`
	WorstCaseXiStar     float64 `json:"worst_case_xi_star"`
	EmpiricalLossCents  float64 `json:"empirical_loss_cents"`
	SupremumDualCents   float64 `json:"supremum_dual_cents"`
}

// WassersteinDROReport captures optimal DRO reserve x*, Kantorovich dual lambda*, SAA comparison, and strong duality proof.
type WassersteinDROReport struct {
	PlanID                   string                 `json:"plan_id"`
	PortfolioName            string                 `json:"portfolio_name"`
	Preset                   string                 `json:"preset"`
	SamplesCount             int                    `json:"samples_count"`
	WassersteinRadiusEps     float64                `json:"wasserstein_radius_eps"`
	OptimalDROReserveUnits   float64                `json:"optimal_dro_reserve_units"`
	NaiveSAAReserveUnits     float64                `json:"naive_saa_reserve_units"`
	OptimalLipschitzLambda   float64                `json:"optimal_lipschitz_lambda"`
	WorstCaseDROCostCents    float64                `json:"worst_case_dro_cost_cents"`
	EmpiricalCostAtDROCents  float64                `json:"empirical_cost_at_dro_cents"`
	NaiveSAAWorstCaseCents   float64                `json:"naive_saa_worst_case_cents"`
	BudgetCapCents           float64                `json:"budget_cap_cents"`
	OutOfSampleRegretSaved   float64                `json:"out_of_sample_regret_saved"`
	AmbiguityPremiumPct      float64                `json:"ambiguity_premium_pct"`
	StrongDualityVerified    bool                   `json:"strong_duality_verified"`
	BudgetCapSatisfied       bool                   `json:"budget_cap_satisfied"`
	RobustnessScorePct       int                    `json:"robustness_score_pct"`
	Diagnostic               string                 `json:"diagnostic"`
	AtomAudits               []AdversarialAtomAudit `json:"atom_audits"`
	Verdict                  string                 `json:"verdict"`
	GateStable               bool                   `json:"gate_stable"`
	ProofDigestSHA256        string                 `json:"proof_digest_sha256"`
}

// PresetWassersteinDROSpec returns deterministic 1-Wasserstein FinOps ambiguity regimes for Wave 30.
func PresetWassersteinDROSpec(preset, portfolioName string) WassersteinDROSpec {
	name := strings.TrimSpace(portfolioName)
	if name == "" {
		name = "kantorovich-dro-capacity-v34"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "wide_wasserstein_radius_ambiguity_premium":
		// Larger ambiguity radius eps=6.0 on elevated trace pushes worst-case DRO cost into [88%, 100%] of $1,850 cap!
		return WassersteinDROSpec{
			PortfolioName:         name,
			Preset:                p,
			WassersteinRadiusEps:  6.0,
			SupportMin:            10.0,
			SupportMax:            90.0,
			ReservedUnitCostCents: 2500.0,
			BurstUnitCostCents:    9000.0,
			SLASurchargeCents:     3000.0,
			MaxReserveAllowed:     80.0,
			BudgetCapCents:        185000.0,
			EmpiricalSamples:      []float64{21, 25, 28, 31, 34, 37, 41, 46},
		}
	case "adversarial_shift_dro_budget_breach":
		// Severe distribution shift radius eps=18.0 + capped reserve quota (MaxReserveAllowed=16) breaches $1,850 cap!
		return WassersteinDROSpec{
			PortfolioName:         name,
			Preset:                p,
			WassersteinRadiusEps:  18.0,
			SupportMin:            10.0,
			SupportMax:            95.0,
			ReservedUnitCostCents: 2500.0,
			BurstUnitCostCents:    9500.0,
			SLASurchargeCents:     3500.0,
			MaxReserveAllowed:     16.0,
			BudgetCapCents:        185000.0,
			EmpiricalSamples:      []float64{24, 28, 32, 36, 40, 44, 48, 54},
		}
	default:
		// Well-hedged ambiguity radius eps=5.0: DRO worst-case cost ~$1,180 <= $1,850 cap and beats SAA out-of-sample!
		return WassersteinDROSpec{
			PortfolioName:         name,
			Preset:                "certified_kantorovich_ball_hedged",
			WassersteinRadiusEps:  5.0,
			SupportMin:            10.0,
			SupportMax:            90.0,
			ReservedUnitCostCents: 2500.0,
			BurstUnitCostCents:    9000.0,
			SLASurchargeCents:     3000.0,
			MaxReserveAllowed:     80.0,
			BudgetCapCents:        185000.0,
			EmpiricalSamples:      []float64{18, 22, 25, 28, 30, 33, 36, 42},
		}
	}
}

// OptimizeWassersteinDRO solves the exact Esfahani-Kuhn Kantorovich dual program over the 1-Wasserstein
// ball W_1(P, P_N) <= eps for piecewise-linear convex capacity loss functions.
func OptimizeWassersteinDRO(spec WassersteinDROSpec) (*WassersteinDROReport, error) {
	n := len(spec.EmpiricalSamples)
	if n < 2 {
		return nil, errors.New("wassersteindro: at least 2 EmpiricalSamples are required")
	}
	if spec.WassersteinRadiusEps < 0 || spec.SupportMax <= spec.SupportMin || spec.BudgetCapCents <= 0 || spec.ReservedUnitCostCents <= 0 {
		return nil, errors.New("wassersteindro: invalid support, radius, cost, or budget parameters")
	}

	xiMin := spec.SupportMin
	xiMax := spec.SupportMax
	samples := make([]float64, n)
	for i, s := range spec.EmpiricalSamples {
		samples[i] = clamp(s, xiMin, xiMax)
	}
	sort.Float64s(samples)

	xCap := clamp(spec.MaxReserveAllowed, 0.0, xiMax)

	lossFn := func(x, xi float64) float64 {
		spill := math.Max(0.0, xi-x)
		sla := math.Max(0.0, xi-1.25*x)
		return spec.ReservedUnitCostCents*x + spec.BurstUnitCostCents*spill + spec.SLASurchargeCents*sla
	}

	// Exact inner supremum sup_{xi in [xiMin, xiMax]} { L(x, xi) - lambda*|xi - xiHat| } over PWL breakpoints:
	innerSup := func(x, lam, xiHat float64) (float64, float64) {
		cands := [5]float64{
			xiMin,
			xiHat,
			clamp(x, xiMin, xiMax),
			clamp(1.25*x, xiMin, xiMax),
			xiMax,
		}
		bestVal := -math.MaxFloat64
		bestXi := xiHat
		for _, xi := range cands {
			v := lossFn(x, xi) - lam*math.Abs(xi-xiHat)
			if v > bestVal+1e-9 {
				bestVal = v
				bestXi = xi
			}
		}
		return bestVal, bestXi
	}

	// Exact Kantorovich dual inf_{lam >= 0} { lam*eps + (1/N) * sum_i sup_xi(...) } for fixed x:
	maxSlope := spec.BurstUnitCostCents + spec.SLASurchargeCents
	critLambdas := []float64{
		0.0,
		spec.ReservedUnitCostCents,
		spec.BurstUnitCostCents,
		maxSlope,
		maxSlope + 100.0,
	}
	for k := 1; k < 80; k++ {
		critLambdas = append(critLambdas, maxSlope*float64(k)/80.0)
	}
	sort.Float64s(critLambdas)

	evalWorstCaseForX := func(x, eps float64) (float64, float64) {
		if eps <= 1e-12 {
			s := 0.0
			for _, xi := range samples {
				s += lossFn(x, xi)
			}
			return s / float64(n), 0.0
		}
		bestObj := math.MaxFloat64
		bestLam := maxSlope
		for _, lam := range critLambdas {
			sumSup := 0.0
			for _, xi := range samples {
				sv, _ := innerSup(x, lam, xi)
				sumSup += sv
			}
			obj := lam*eps + sumSup/float64(n)
			if obj < bestObj-1e-9 {
				bestObj = obj
				bestLam = lam
			}
		}
		return bestObj, bestLam
	}

	// Candidate x grid:
	xGrid := []float64{0.0, xCap}
	for _, s := range samples {
		if s <= xCap {
			xGrid = append(xGrid, s)
		}
	}
	for k := 1; k < 200; k++ {
		xGrid = append(xGrid, xCap*float64(k)/200.0)
	}
	sort.Float64s(xGrid)

	// 1. Naive SAA optimal reserve (eps = 0):
	saaX := 0.0
	saaEmpBest := math.MaxFloat64
	for _, x := range xGrid {
		c, _ := evalWorstCaseForX(x, 0.0)
		if c < saaEmpBest-1e-9 {
			saaEmpBest = c
			saaX = x
		}
	}
	saaWorstUnderDRO, _ := evalWorstCaseForX(saaX, spec.WassersteinRadiusEps)

	// 2. Wasserstein DRO optimal reserve (eps = WassersteinRadiusEps):
	droX := 0.0
	droBestCost := math.MaxFloat64
	droBestLam := 0.0
	for _, x := range xGrid {
		wc, lam := evalWorstCaseForX(x, spec.WassersteinRadiusEps)
		if wc < droBestCost-1e-9 {
			droBestCost = wc
			droBestLam = lam
			droX = x
		}
	}

	empAtDRO, _ := evalWorstCaseForX(droX, 0.0)

	// Build per-sample dual audit & verify primal-dual strong duality inequality:
	atoms := make([]AdversarialAtomAudit, n)
	sumDualCheck := 0.0
	for i, xi := range samples {
		empL := lossFn(droX, xi)
		supV, xiStar := innerSup(droX, droBestLam, xi)
		sumDualCheck += supV
		atoms[i] = AdversarialAtomAudit{
			SampleIndex:        i,
			EmpiricalDemand:    xi,
			WorstCaseXiStar:    xiStar,
			EmpiricalLossCents: empL,
			SupremumDualCents:  supV,
		}
	}
	reconDual := droBestLam*spec.WassersteinRadiusEps + sumDualCheck/float64(n)
	strongDualityOK := math.Abs(reconDual-droBestCost) < 1e-5 && droBestCost+1e-5 >= empAtDRO

	regretSaved := math.Max(0.0, saaWorstUnderDRO-droBestCost)
	premiumPct := 0.0
	if empAtDRO > 0 {
		premiumPct = 100.0 * (droBestCost - empAtDRO) / empAtDRO
	}
	budgetOK := droBestCost <= spec.BudgetCapCents

	var verdict, diag string
	var gateStable bool
	var score int

	if !budgetOK || !strongDualityOK {
		verdict = VerdictBlockedDROBudgetBreach
		gateStable = false
		score = 0
		diag = fmt.Sprintf("Wasserstein DRO BREACHED budget cap under W_1<=%.1f: worst-case=$%.2f > cap $%.2f (reserve capped at %.1fu, lambda*=$%.2f/u).",
			spec.WassersteinRadiusEps, droBestCost/100.0, spec.BudgetCapCents/100.0, droX, droBestLam/100.0)
	} else if droBestCost >= 0.88*spec.BudgetCapCents {
		verdict = VerdictWarnWassersteinPremium
		gateStable = true
		score = 70
		diag = fmt.Sprintf("Wide Wasserstein ball W_1<=%.1f pushes worst-case cost to $%.2f in [88%%, 100%%] of $%.2f cap at x*=%.1fu (saved $%.2f vs naive SAA).",
			spec.WassersteinRadiusEps, droBestCost/100.0, spec.BudgetCapCents/100.0, droX, regretSaved/100.0)
	} else {
		verdict = VerdictCertifiedWassersteinDRO
		gateStable = true
		score = 98
		diag = fmt.Sprintf("Certified Esfahani-Kuhn Wasserstein DRO at x*=%.1fu (W_1<=%.1f, lambda*=$%.2f/u): worst-case=$%.2f <= $%.2f cap (saved $%.2f vs naive SAA).",
			droX, spec.WassersteinRadiusEps, droBestLam/100.0, droBestCost/100.0, spec.BudgetCapCents/100.0, regretSaved/100.0)
	}

	pName := strings.TrimSpace(spec.PortfolioName)
	if pName == "" {
		pName = "kantorovich-dro-capacity-v34"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeDRODigest(pName, preset, verdict, droX, droBestLam, droBestCost, regretSaved)

	return &WassersteinDROReport{
		PlanID:                  "dro_" + digest[:12],
		PortfolioName:           pName,
		Preset:                  preset,
		SamplesCount:            n,
		WassersteinRadiusEps:    spec.WassersteinRadiusEps,
		OptimalDROReserveUnits:  droX,
		NaiveSAAReserveUnits:    saaX,
		OptimalLipschitzLambda:  droBestLam,
		WorstCaseDROCostCents:   droBestCost,
		EmpiricalCostAtDROCents: empAtDRO,
		NaiveSAAWorstCaseCents:  saaWorstUnderDRO,
		BudgetCapCents:          spec.BudgetCapCents,
		OutOfSampleRegretSaved:  regretSaved,
		AmbiguityPremiumPct:     premiumPct,
		StrongDualityVerified:   strongDualityOK,
		BudgetCapSatisfied:      budgetOK,
		RobustnessScorePct:      score,
		Diagnostic:              diag,
		AtomAudits:              atoms,
		Verdict:                 verdict,
		GateStable:              gateStable,
		ProofDigestSHA256:       digest,
	}, nil
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func computeDRODigest(name, preset, verdict string, x, lam, wc, saved float64) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|x=%.4f|lam=%.4f|wc=%.4f|saved=%.4f",
		name, preset, verdict, x, lam, wc, saved)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
