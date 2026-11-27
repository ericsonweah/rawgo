// Package lagrangiandual implements Everett's (1963) & Polyak/Nesterov's Accelerated
// Lagrangian Dual Decomposition for coupled multi-region bandwidth & latency optimization
// with exact primal-dual zero-gap and complementary-slackness certificates.
package lagrangiandual

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// RegionSubproblem defines one separable regional convex latency objective f_r(x_r) = f0 + 0.5*q*(x_r - target)^2 + c*x_r.
type RegionSubproblem struct {
	RegionName  string  `json:"region_name"`
	MinFlowGbps float64 `json:"min_flow_gbps"`
	MaxFlowGbps float64 `json:"max_flow_gbps"`
	TargetGbps  float64 `json:"target_gbps"`
	QuadWeightQ float64 `json:"quad_weight_q"`
	LinearCostC float64 `json:"linear_cost_c"`
	BaseLatMS   float64 `json:"base_lat_ms"`
}

// CoupledTrunkConstraint defines one shared inter-AZ trunk sum_r Coeffs[r]*x_r <= CapacityGbps.
type CoupledTrunkConstraint struct {
	TrunkName    string    `json:"trunk_name"`
	Coeffs       []float64 `json:"coeffs"`
	CapacityGbps float64   `json:"capacity_gbps"`
}

// LagrangianDualSpec configures a multi-region coupled Lagrangian dual decomposition.
type LagrangianDualSpec struct {
	TopologyName       string                   `json:"topology_name"`
	Preset             string                   `json:"preset"`
	MaxDualSteps       int                      `json:"max_dual_steps"`
	SLALatencyBudgetMS float64                  `json:"sla_latency_budget_ms"`
	Regions            []RegionSubproblem       `json:"regions"`
	Trunks             []CoupledTrunkConstraint `json:"trunks"`
}

// RegionPrimalItem records one region's optimal flow x_r* and decoupled latency contribution.
type RegionPrimalItem struct {
	RegionName       string  `json:"region_name"`
	OptimalFlowGbps  float64 `json:"optimal_flow_gbps"`
	TargetFlowGbps   float64 `json:"target_flow_gbps"`
	RegionalLatMS    float64 `json:"regional_lat_ms"`
}

// TrunkShadowItem records one shared inter-AZ trunk's flow utilization and optimal dual shadow price lambda_m*.
type TrunkShadowItem struct {
	TrunkName         string  `json:"trunk_name"`
	UsedFlowGbps      float64 `json:"used_flow_gbps"`
	CapacityGbps      float64 `json:"capacity_gbps"`
	ShadowPriceLambda float64 `json:"shadow_price_lambda"`
	CompSlacknessRes  float64 `json:"comp_slackness_res"`
	ClampedUtilBarPct int     `json:"clamped_util_bar_pct"`
}

// LagrangianDualReport contains primal objective, dual lower bound, relative duality gap, and trunk shadow prices.
type LagrangianDualReport struct {
	ProofID                        string             `json:"proof_id"`
	TopologyName                   string             `json:"topology_name"`
	Preset                         string             `json:"preset"`
	RegionsCount                   int                `json:"regions_count"`
	TrunksCount                    int                `json:"trunks_count"`
	DualIterations                 int                `json:"dual_iterations"`
	PrimalObjectiveMS              float64            `json:"primal_objective_ms"`
	DualLowerBoundMS               float64            `json:"dual_lower_bound_ms"`
	RelativeDualityGapPct          float64            `json:"relative_duality_gap_pct"`
	MaxPrimalViolationGbps         float64            `json:"max_primal_violation_gbps"`
	MaxShadowPrice                 float64            `json:"max_shadow_price"`
	SLALatencyBudgetMS             float64            `json:"sla_latency_budget_ms"`
	BudgetUtilizationPct           float64            `json:"budget_utilization_pct"`
	ClampedBudgetRingPct           int                `json:"clamped_budget_ring_pct"`
	SlaterFeasibleVerified         bool               `json:"slater_feasible_verified"`
	ZeroDualityGapVerified         bool               `json:"zero_duality_gap_verified"`
	ComplementarySlacknessVerified bool               `json:"complementary_slackness_verified"`
	AssuranceScorePct              int                `json:"assurance_score_pct"`
	Diagnostic                     string             `json:"diagnostic"`
	RegionAllocations              []RegionPrimalItem `json:"region_allocations"`
	TrunkShadows                   []TrunkShadowItem  `json:"trunk_shadows"`
	Verdict                        string             `json:"verdict"`
	GateFeasible                   bool               `json:"gate_feasible"`
	ProofDigestSHA256              string             `json:"proof_digest_sha256"`
}

// PresetLagrangianDualSpec returns one of three canonical 4-region, 3-trunk coupled capacity problems.
func PresetLagrangianDualSpec(preset, topologyName string) LagrangianDualSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "lagrangian-dual-backbone-v41"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_lagrangian_zero_gap_coupled"
	}

	mkRegions := func(minGbps float64) []RegionSubproblem {
		return []RegionSubproblem{
			{RegionName: "us-east-iad", MinFlowGbps: minGbps, MaxFlowGbps: 14.0, TargetGbps: 10.0, QuadWeightQ: 2.0, LinearCostC: 0.0, BaseLatMS: 14.0},
			{RegionName: "us-central-ord", MinFlowGbps: minGbps, MaxFlowGbps: 14.0, TargetGbps: 10.0, QuadWeightQ: 2.0, LinearCostC: 0.0, BaseLatMS: 14.0},
			{RegionName: "us-west-sfo", MinFlowGbps: minGbps, MaxFlowGbps: 14.0, TargetGbps: 10.0, QuadWeightQ: 2.0, LinearCostC: 0.0, BaseLatMS: 14.0},
			{RegionName: "eu-central-fra", MinFlowGbps: minGbps, MaxFlowGbps: 14.0, TargetGbps: 10.0, QuadWeightQ: 2.0, LinearCostC: 0.0, BaseLatMS: 14.0},
		}
	}

	switch p {
	case "binding_shadow_price_trunk_saturation_warn":
		// Tight 14.4 Gbps inter-AZ trunks force x_r = 7.2 Gbps, activating shadow prices lambda* > 0
		// and pushing optimal latency p* = d* = 87.36ms / 95.0ms (92.0% of SLA cap)!
		return LagrangianDualSpec{
			TopologyName:       name,
			Preset:             p,
			MaxDualSteps:       260,
			SLALatencyBudgetMS: 95.0,
			Regions:            mkRegions(4.0),
			Trunks: []CoupledTrunkConstraint{
				{TrunkName: "trunk_iad_ord", Coeffs: []float64{1, 1, 0, 0}, CapacityGbps: 14.4},
				{TrunkName: "trunk_ord_sfo", Coeffs: []float64{0, 1, 1, 0}, CapacityGbps: 14.4},
				{TrunkName: "trunk_sfo_fra", Coeffs: []float64{0, 0, 1, 1}, CapacityGbps: 14.4},
			},
		}
	case "infeasible_coupled_trunk_quota_breach":
		// Regional minimum floor 5.5 Gbps per region requires 11.0 Gbps on trunk_iad_ord > 9.5 Gbps cap (Slater infeasible)!
		return LagrangianDualSpec{
			TopologyName:       name,
			Preset:             p,
			MaxDualSteps:       260,
			SLALatencyBudgetMS: 95.0,
			Regions:            mkRegions(5.5),
			Trunks: []CoupledTrunkConstraint{
				{TrunkName: "trunk_iad_ord", Coeffs: []float64{1, 1, 0, 0}, CapacityGbps: 9.5},
				{TrunkName: "trunk_ord_sfo", Coeffs: []float64{0, 1, 1, 0}, CapacityGbps: 10.0},
				{TrunkName: "trunk_sfo_fra", Coeffs: []float64{0, 0, 1, 1}, CapacityGbps: 9.5},
			},
		}
	default:
		// Balanced 17.0 Gbps trunks: Lagrangian dual decomposition converges to zero gap with p* = 65.0ms <= 95.0ms (68.4%)!
		return LagrangianDualSpec{
			TopologyName:       name,
			Preset:             "certified_lagrangian_zero_gap_coupled",
			MaxDualSteps:       260,
			SLALatencyBudgetMS: 95.0,
			Regions:            mkRegions(4.0),
			Trunks: []CoupledTrunkConstraint{
				{TrunkName: "trunk_iad_ord", Coeffs: []float64{1, 1, 0, 0}, CapacityGbps: 17.0},
				{TrunkName: "trunk_ord_sfo", Coeffs: []float64{0, 1, 1, 0}, CapacityGbps: 17.0},
				{TrunkName: "trunk_sfo_fra", Coeffs: []float64{0, 0, 1, 1}, CapacityGbps: 17.0},
			},
		}
	}
}

// SolveLagrangianDual executes accelerated Lagrangian dual ascent with exact separable regional minimization.
func SolveLagrangianDual(spec LagrangianDualSpec) (*LagrangianDualReport, error) {
	R := len(spec.Regions)
	M := len(spec.Trunks)
	if R < 2 || R > 32 || M < 1 || M > 32 {
		return nil, errors.New("lagrangiandual: requires 2..32 regions and 1..32 trunks")
	}
	if spec.MaxDualSteps < 20 || spec.SLALatencyBudgetMS <= 0 {
		return nil, errors.New("lagrangiandual: invalid max_dual_steps or sla_latency_budget_ms")
	}

	for _, reg := range spec.Regions {
		if reg.QuadWeightQ <= 0 || reg.MaxFlowGbps <= reg.MinFlowGbps {
			return nil, fmt.Errorf("lagrangiandual: invalid region %q bounds or curvature", reg.RegionName)
		}
	}
	for _, tr := range spec.Trunks {
		if len(tr.Coeffs) != R || tr.CapacityGbps <= 0 {
			return nil, fmt.Errorf("lagrangiandual: invalid trunk %q coeffs or capacity", tr.TrunkName)
		}
	}

	// Check Slater feasibility on minimum regional floor traffic
	slaterOK := true
	for _, tr := range spec.Trunks {
		minLoad := 0.0
		for r, reg := range spec.Regions {
			if tr.Coeffs[r] > 0 {
				minLoad += tr.Coeffs[r] * reg.MinFlowGbps
			} else {
				minLoad += tr.Coeffs[r] * reg.MaxFlowGbps
			}
		}
		if minLoad > tr.CapacityGbps+1e-9 {
			slaterOK = false
		}
	}

	evalRegionObj := func(r int, x float64) float64 {
		reg := spec.Regions[r]
		dx := x - reg.TargetGbps
		return reg.BaseLatMS + 0.5*reg.QuadWeightQ*dx*dx + reg.LinearCostC*x
	}

	solveSubproblems := func(lam []float64) ([]float64, float64, []float64) {
		x := make([]float64, R)
		primal := 0.0
		for r, reg := range spec.Regions {
			price := reg.LinearCostC
			for m, tr := range spec.Trunks {
				price += lam[m] * tr.Coeffs[r]
			}
			xr := reg.TargetGbps - price/reg.QuadWeightQ
			if xr < reg.MinFlowGbps {
				xr = reg.MinFlowGbps
			}
			if xr > reg.MaxFlowGbps {
				xr = reg.MaxFlowGbps
			}
			x[r] = xr
			primal += evalRegionObj(r, xr)
		}
		subgrad := make([]float64, M)
		dual := primal
		for m, tr := range spec.Trunks {
			used := 0.0
			for r := 0; r < R; r++ {
				used += tr.Coeffs[r] * x[r]
			}
			viol := used - tr.CapacityGbps
			subgrad[m] = viol
			dual += lam[m] * viol
		}
		return x, dual, subgrad
	}

	// Exact Lipschitz constant of smooth dual gradient grad g(lambda) = A x*(lambda) - b: L_g <= ||A Q^{-1} A^T||_F
	lip := 0.0
	for m1 := 0; m1 < M; m1++ {
		for m2 := 0; m2 < M; m2++ {
			entry := 0.0
			for r, reg := range spec.Regions {
				entry += spec.Trunks[m1].Coeffs[r] * spec.Trunks[m2].Coeffs[r] / reg.QuadWeightQ
			}
			lip += entry * entry
		}
	}
	stepEta := 1.0 / math.Max(0.25, math.Sqrt(lip))

	// Nesterov Accelerated Dual Ascent on max_{lambda >= 0} g(lambda)
	lam := make([]float64, M)
	yLam := make([]float64, M)
	prevLam := make([]float64, M)
	tNesterov := 1.0
	bestDual := math.Inf(-1)
	iters := 0

	for it := 1; it <= spec.MaxDualSteps; it++ {
		iters = it
		_, dVal, sg := solveSubproblems(yLam)
		if dVal > bestDual {
			bestDual = dVal
		}
		copy(prevLam, lam)
		maxViol := 0.0
		maxComp := 0.0
		for m := 0; m < M; m++ {
			nl := yLam[m] + stepEta*sg[m]
			if nl < 0 {
				nl = 0
			}
			lam[m] = nl
			if sg[m] > maxViol {
				maxViol = sg[m]
			}
			if c := math.Abs(nl * sg[m]); c > maxComp {
				maxComp = c
			}
		}
		if slaterOK && maxViol <= 1e-8 && maxComp <= 1e-7 && it >= 12 {
			break
		}
		tNext := 0.5 * (1.0 + math.Sqrt(1.0+4.0*tNesterov*tNesterov))
		beta := (tNesterov - 1.0) / tNext
		for m := 0; m < M; m++ {
			yLam[m] = math.Max(0.0, lam[m]+beta*(lam[m]-prevLam[m]))
		}
		tNesterov = tNext
	}

	xOpt, dualVal, sg := solveSubproblems(lam)
	if dualVal > bestDual {
		bestDual = dualVal
	}

	primalObj := 0.0
	regItems := make([]RegionPrimalItem, R)
	for r, reg := range spec.Regions {
		lat := evalRegionObj(r, xOpt[r])
		primalObj += lat
		regItems[r] = RegionPrimalItem{
			RegionName:      reg.RegionName,
			OptimalFlowGbps: xOpt[r],
			TargetFlowGbps:  reg.TargetGbps,
			RegionalLatMS:   lat,
		}
	}

	maxViol := 0.0
	maxLambda := 0.0
	maxCompSlack := 0.0
	trunkItems := make([]TrunkShadowItem, M)
	for m, tr := range spec.Trunks {
		used := tr.CapacityGbps + sg[m]
		if sg[m] > maxViol {
			maxViol = sg[m]
		}
		if lam[m] > maxLambda {
			maxLambda = lam[m]
		}
		cs := math.Abs(lam[m] * sg[m])
		if cs > maxCompSlack {
			maxCompSlack = cs
		}
		util := (used / tr.CapacityGbps) * 100.0
		trunkItems[m] = TrunkShadowItem{
			TrunkName:         tr.TrunkName,
			UsedFlowGbps:      used,
			CapacityGbps:      tr.CapacityGbps,
			ShadowPriceLambda: lam[m],
			CompSlacknessRes:  cs,
			ClampedUtilBarPct: int(math.Round(math.Max(0, math.Min(100, util)))),
		}
	}

	relGapPct := 0.0
	if primalObj > 1e-9 {
		relGapPct = (math.Abs(primalObj-bestDual) / primalObj) * 100.0
	}
	zeroGapOK := slaterOK && maxViol <= 1e-4 && relGapPct <= 0.1
	compOK := slaterOK && maxCompSlack <= 1e-3

	utilPct := (primalObj / spec.SLALatencyBudgetMS) * 100.0
	ringPct := int(math.Round(math.Max(0, math.Min(100, utilPct))))

	verdict := "CERTIFIED_LAGRANGIAN_STRONG_DUALITY_OPTIMAL"
	gateFeasible := true
	score := 98
	diag := fmt.Sprintf("Certified Lagrangian strong duality (%d steps): p*=%.2fms, d*=%.2fms (gap=%.2e%%), max lambda*=%.2f.",
		iters, primalObj, bestDual, relGapPct, maxLambda)

	if !slaterOK || maxViol > 1e-3 || primalObj > spec.SLALatencyBudgetMS || !zeroGapOK {
		verdict = "VIOLATED_LAGRANGIAN_COUPLED_CAP_BREACH"
		gateFeasible = false
		score = 19
		diag = fmt.Sprintf("Coupled trunk quota breached (Slater=%v): max trunk overflow=+%.2f Gbps, dual d*=%.1fms, max shadow lambda*=%.1f.",
			slaterOK, maxViol, bestDual, maxLambda)
	} else if utilPct >= 86.0 {
		verdict = "WARN_SHADOW_PRICE_TRUNK_CONGESTION_HIGH"
		gateFeasible = true
		score = 84
		diag = fmt.Sprintf("Binding trunk congestion activates shadow price lambda*=%.2f: coupled latency p*=%.2f/%.1fms (%.1f%% SLA).",
			maxLambda, primalObj, spec.SLALatencyBudgetMS, utilPct)
	}

	canon := fmt.Sprintf("lagrangiandual:v1|top=%s|preset=%s|p=%.4f|d=%.4f|viol=%.4f|verdict=%s",
		spec.TopologyName, spec.Preset, primalObj, bestDual, maxViol, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &LagrangianDualReport{
		ProofID:                        "lgd_" + digest[:12],
		TopologyName:                   spec.TopologyName,
		Preset:                         spec.Preset,
		RegionsCount:                   R,
		TrunksCount:                    M,
		DualIterations:                 iters,
		PrimalObjectiveMS:              primalObj,
		DualLowerBoundMS:               bestDual,
		RelativeDualityGapPct:          relGapPct,
		MaxPrimalViolationGbps:         maxViol,
		MaxShadowPrice:                 maxLambda,
		SLALatencyBudgetMS:             spec.SLALatencyBudgetMS,
		BudgetUtilizationPct:           utilPct,
		ClampedBudgetRingPct:           ringPct,
		SlaterFeasibleVerified:         slaterOK,
		ZeroDualityGapVerified:         zeroGapOK,
		ComplementarySlacknessVerified: compOK,
		AssuranceScorePct:              score,
		Diagnostic:                     diag,
		RegionAllocations:              regItems,
		TrunkShadows:                   trunkItems,
		Verdict:                        verdict,
		GateFeasible:                   gateFeasible,
		ProofDigestSHA256:              digest,
	}, nil
}
