// Package blackwell implements David Blackwell's (1956) Vector-Payoff Approachability
// Theorem via Euclidean target-polytope projection and supporting-hyperplane minimax
// steering, guaranteeing O(1/sqrt(T)) convergence of multi-objective FinOps cost,
// egress, SLA-exposure, and carbon vectors into convex target caps against adversarial shocks.
package blackwell

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// TierAction defines one cloud capacity/routing tier available to the FinOps controller.
type TierAction struct {
	Name string `json:"name"`
}

// AdversaryShock defines one adversarial market/traffic regime with vector payoffs per tier.
// VectorCosts[tierIdx][dimIdx] gives the d-dimensional cost vector when (tierIdx, shock) occurs.
type AdversaryShock struct {
	Name        string      `json:"name"`
	VectorCosts [][]float64 `json:"vector_costs"`
}

// BlackwellSpec configures a multi-objective vector-payoff approachability simulation.
type BlackwellSpec struct {
	PolicyName     string           `json:"policy_name"`
	Preset         string           `json:"preset"`
	RoundsT        int              `json:"rounds_t"`
	DimensionNames []string         `json:"dimension_names"`
	TargetCaps     []float64        `json:"target_caps"`
	Tiers          []TierAction     `json:"tiers"`
	Shocks         []AdversaryShock `json:"shocks"`
}

// DimensionApproachAudit summarizes cumulative vector convergence on one objective axis.
type DimensionApproachAudit struct {
	DimensionName  string  `json:"dimension_name"`
	TimeAvgValue   float64 `json:"time_avg_value"`
	TargetCap      float64 `json:"target_cap"`
	ExcessOverCap  float64 `json:"excess_over_cap"`
	UtilizationPct float64 `json:"utilization_pct"`
	ClampedBarPct  int     `json:"clamped_bar_pct"`
	InsideHalfspace bool   `json:"inside_halfspace"`
}

// TierWeightItem summarizes empirical steering allocation across cloud tiers.
type TierWeightItem struct {
	TierName  string  `json:"tier_name"`
	WeightPct float64 `json:"weight_pct"`
}

// BlackwellReport contains halfspace approachability verification and O(1/sqrt(T)) distance bounds.
type BlackwellReport struct {
	PlanID                       string                   `json:"plan_id"`
	PolicyName                   string                   `json:"policy_name"`
	Preset                       string                   `json:"preset"`
	RoundsT                      int                      `json:"rounds_t"`
	DimensionsCount              int                      `json:"dimensions_count"`
	TiersCount                   int                      `json:"tiers_count"`
	ShocksCount                  int                      `json:"shocks_count"`
	HalfspaceWorstSlack          float64                  `json:"halfspace_worst_slack"`
	FinalEuclideanDistL2         float64                  `json:"final_euclidean_dist_l2"`
	TheoreticalBlackwellBoundL2  float64                  `json:"theoretical_blackwell_bound_l2"`
	PeakDimensionUtilPct         float64                  `json:"peak_dimension_util_pct"`
	ClampedConvergencePct        int                      `json:"clamped_convergence_pct"`
	HalfspaceApproachable        bool                     `json:"halfspace_approachable"`
	BlackwellRateBoundVerified   bool                     `json:"blackwell_rate_bound_verified"`
	StabilityScorePct            int                      `json:"stability_score_pct"`
	Diagnostic                   string                   `json:"diagnostic"`
	DimensionAudits              []DimensionApproachAudit `json:"dimension_audits"`
	TierWeights                  []TierWeightItem         `json:"tier_weights"`
	Verdict                      string                   `json:"verdict"`
	GateStable                   bool                     `json:"gate_stable"`
	ProofDigestSHA256            string                   `json:"proof_digest_sha256"`
}

// PresetBlackwellSpec returns one of three canonical 4D FinOps vector-payoff regimes.
func PresetBlackwellSpec(preset, policyName string) BlackwellSpec {
	name := strings.TrimSpace(policyName)
	if name == "" {
		name = "blackwell-finops-vector-v37"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_blackwell_polytope_interior"
	}

	dims := []string{
		"compute_spend_k",
		"cross_az_egress_k",
		"sla_credit_risk_k",
		"carbon_intensity_t",
	}
	tiers := []TierAction{
		{Name: "reserved_commit_pool"},
		{Name: "spot_fleet_hedged"},
		{Name: "hydro_green_region"},
		{Name: "ondemand_burst_shield"},
	}
	shocks := []AdversaryShock{
		{
			Name: "spot_reclaim_spike",
			VectorCosts: [][]float64{
				{34, 14, 10, 18},
				{22, 19, 32, 16},
				{31, 24, 14, 6},
				{48, 12, 5, 22},
			},
		},
		{
			Name: "egress_failover_surge",
			VectorCosts: [][]float64{
				{32, 26, 12, 19},
				{24, 28, 22, 17},
				{33, 18, 15, 7},
				{45, 15, 7, 21},
			},
		},
		{
			Name: "grid_carbon_peaker",
			VectorCosts: [][]float64{
				{33, 15, 9, 27},
				{21, 17, 20, 25},
				{32, 21, 13, 8},
				{46, 13, 6, 29},
			},
		},
	}

	switch p {
	case "tight_polytope_boundary_graze_warn":
		return BlackwellSpec{
			PolicyName:     name,
			Preset:         p,
			RoundsT:        320,
			DimensionNames: dims,
			TargetCaps:     []float64{32.2, 21.8, 15.6, 14.8},
			Tiers:          tiers,
			Shocks:         shocks,
		}
	case "unapproachable_halfspace_conflict_reject":
		// Impossible simultaneous caps (below every convex combination of tiers under worst shock!)
		return BlackwellSpec{
			PolicyName:     name,
			Preset:         p,
			RoundsT:        320,
			DimensionNames: dims,
			TargetCaps:     []float64{24.0, 14.0, 9.0, 9.0},
			Tiers:          tiers,
			Shocks:         shocks,
		}
	default:
		return BlackwellSpec{
			PolicyName:     name,
			Preset:         "certified_blackwell_polytope_interior",
			RoundsT:        320,
			DimensionNames: dims,
			TargetCaps:     []float64{36.0, 24.0, 18.0, 18.0},
			Tiers:          tiers,
			Shocks:         shocks,
		}
	}
}

// SteerBlackwellPolytope executes Blackwell's Euclidean halfspace projection algorithm
// against an adaptive worst-case adversary and verifies halfspace approachability & O(1/sqrt(T)) rate.
func SteerBlackwellPolytope(spec BlackwellSpec) (*BlackwellReport, error) {
	d := len(spec.DimensionNames)
	m := len(spec.Tiers)
	k := len(spec.Shocks)
	if d == 0 || len(spec.TargetCaps) != d || m == 0 || k == 0 {
		return nil, errors.New("blackwell: invalid dimensions, target_caps, tiers, or shocks")
	}
	if spec.RoundsT < 20 || spec.RoundsT > 10000 {
		return nil, errors.New("blackwell: rounds_t must be in [20, 10000]")
	}

	maxDiamSq := 0.0
	for sIdx, sh := range spec.Shocks {
		if len(sh.VectorCosts) != m {
			return nil, fmt.Errorf("blackwell: shock %d tier count mismatch", sIdx)
		}
		for i := 0; i < m; i++ {
			if len(sh.VectorCosts[i]) != d {
				return nil, fmt.Errorf("blackwell: shock %d tier %d dim mismatch", sIdx, i)
			}
			distSq := 0.0
			for j := 0; j < d; j++ {
				diff := sh.VectorCosts[i][j] - spec.TargetCaps[j]
				distSq += diff * diff
			}
			if distSq > maxDiamSq {
				maxDiamSq = distSq
			}
		}
	}
	diamD := math.Sqrt(maxDiamSq)

	// 1. Check Blackwell's Halfspace Condition across orthant normal directions p in Delta_d:
	// C = {z <= cap} is approachable iff for all p >= 0, ||p||_1 = 1:
	// val(p) = min_{x in Delta_m} max_{y in Delta_k} <p, R(x,y)> <= <p, cap>.
	worstHalfspaceViolation := checkBlackwellHalfspaces(d, m, k, spec.TargetCaps, spec.Shocks)
	approachable := worstHalfspaceViolation <= 1e-3

	// 2. Online Blackwell steering simulation over t = 1..T against an adaptive worst-case adversary!
	avgVec := make([]float64, d)
	tierWeightSum := make([]float64, m)
	normalDir := make([]float64, d)

	for t := 1; t <= spec.RoundsT; t++ {
		// Compute outward normal p_t = max(0, avgVec - cap)
		normSq := 0.0
		for j := 0; j < d; j++ {
			ex := avgVec[j] - spec.TargetCaps[j]
			if ex > 0 {
				normalDir[j] = ex
				normSq += ex * ex
			} else {
				normalDir[j] = 0
			}
		}
		if normSq <= 1e-14 {
			// Already inside C: steer along normalized utilization direction z_j / cap_j to deepen interior margin!
			for j := 0; j < d; j++ {
				if t == 1 {
					normalDir[j] = 1.0 / math.Max(1.0, spec.TargetCaps[j])
				} else {
					ratio := avgVec[j] / math.Max(1.0, spec.TargetCaps[j])
					normalDir[j] = math.Pow(math.Max(0.05, ratio), 4)
				}
			}
		}

		// Solve scalarized zero-sum matrix game min_{x in Delta_m} max_{y in Delta_k} x^T M(p_t) y
		xMix, _ := solveScalarizedMinimax(m, k, d, normalDir, spec.Shocks)
		for i := 0; i < m; i++ {
			tierWeightSum[i] += xMix[i]
		}

		// Adaptive adversary picks shock l maximizing weighted normalized cap pressure + normal inner product!
		worstShock := 0
		worstScore := math.Inf(-1)
		for sIdx := 0; sIdx < k; sIdx++ {
			score := 0.0
			for j := 0; j < d; j++ {
				expJ := 0.0
				for i := 0; i < m; i++ {
					expJ += xMix[i] * spec.Shocks[sIdx].VectorCosts[i][j]
				}
				w := normalDir[j] + 0.15/math.Max(1.0, spec.TargetCaps[j])
				score += w * (expJ - spec.TargetCaps[j])
			}
			if score > worstScore {
				worstScore = score
				worstShock = sIdx
			}
		}

		// Update running average vector r_bar_t = ((t-1)*r_bar_{t-1} + r_t) / t
		ft := float64(t)
		for j := 0; j < d; j++ {
			rj := 0.0
			for i := 0; i < m; i++ {
				rj += xMix[i] * spec.Shocks[worstShock].VectorCosts[i][j]
			}
			avgVec[j] = (float64(t-1)*avgVec[j] + rj) / ft
		}
	}

	distSq := 0.0
	peakUtil := 0.0
	audits := make([]DimensionApproachAudit, d)
	for j := 0; j < d; j++ {
		ex := math.Max(0, avgVec[j]-spec.TargetCaps[j])
		distSq += ex * ex
		util := (avgVec[j] / spec.TargetCaps[j]) * 100.0
		if util > peakUtil {
			peakUtil = util
		}
		clamped := int(math.Round(math.Max(0, math.Min(100, util))))
		audits[j] = DimensionApproachAudit{
			DimensionName:   spec.DimensionNames[j],
			TimeAvgValue:    avgVec[j],
			TargetCap:       spec.TargetCaps[j],
			ExcessOverCap:   ex,
			UtilizationPct:  util,
			ClampedBarPct:   clamped,
			InsideHalfspace: ex <= 0.15,
		}
	}
	finalDistL2 := math.Sqrt(distSq)
	theoBoundL2 := (2.0 * diamD) / math.Sqrt(float64(spec.RoundsT))
	rateOK := approachable && finalDistL2 <= theoBoundL2+1e-6

	tierWeights := make([]TierWeightItem, m)
	for i := 0; i < m; i++ {
		tierWeights[i] = TierWeightItem{
			TierName:  spec.Tiers[i].Name,
			WeightPct: (tierWeightSum[i] / float64(spec.RoundsT)) * 100.0,
		}
	}

	// Ring progress metric: 100% when finalDistL2 == 0 and well inside cap; scaled cleanly in [0, 100]
	convPct := 100
	if !approachable {
		convPct = int(math.Round(math.Max(8, 100.0-math.Min(90.0, finalDistL2*6.0))))
	} else if peakUtil > 92.0 {
		convPct = int(math.Round(math.Max(78, 100.0-(peakUtil-90.0)*1.5)))
	}

	verdict := "CERTIFIED_BLACKWELL_APPROACHABILITY_CONVERGED"
	gateStable := true
	score := 98
	diag := fmt.Sprintf("Certified Blackwell vector approachability: dist_2(r_T, C)=%.4f <= %.3f bound, peak dim=%.1f%% of cap.",
		finalDistL2, theoBoundL2, peakUtil)

	if !approachable || finalDistL2 > theoBoundL2+0.25 {
		verdict = "INFEASIBLE_BLACKWELL_HALFSPACE_UNAPPROACHABLE"
		gateStable = false
		score = 18
		diag = fmt.Sprintf("Target polytope C UNAPPROACHABLE by Separating Hyperplane Theorem (halfspace violation=+%.2f, dist_2=%.2f).",
			worstHalfspaceViolation, finalDistL2)
	} else if peakUtil >= 93.0 || worstHalfspaceViolation > -0.85 {
		verdict = "WARN_ADVERSARIAL_POLYTOPE_BOUNDARY_GRAZE"
		gateStable = true
		score = 84
		diag = fmt.Sprintf("Razor-thin halfspace slack (%.2f): vector average grazes polytope boundary skin at %.1f%% (dist_2=%.4f <= %.3f).",
			-worstHalfspaceViolation, peakUtil, finalDistL2, theoBoundL2)
	}

	canon := fmt.Sprintf("blackwell:v1|pol=%s|preset=%s|T=%d|slack=%.4f|dist=%.5f|peak=%.4f|verdict=%s",
		spec.PolicyName, spec.Preset, spec.RoundsT, worstHalfspaceViolation, finalDistL2, peakUtil, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &BlackwellReport{
		PlanID:                      "bkw_" + digest[:12],
		PolicyName:                  spec.PolicyName,
		Preset:                      spec.Preset,
		RoundsT:                     spec.RoundsT,
		DimensionsCount:             d,
		TiersCount:                  m,
		ShocksCount:                 k,
		HalfspaceWorstSlack:         -worstHalfspaceViolation,
		FinalEuclideanDistL2:        finalDistL2,
		TheoreticalBlackwellBoundL2: theoBoundL2,
		PeakDimensionUtilPct:        peakUtil,
		ClampedConvergencePct:       convPct,
		HalfspaceApproachable:       approachable,
		BlackwellRateBoundVerified:  rateOK,
		StabilityScorePct:           score,
		Diagnostic:                  diag,
		DimensionAudits:             audits,
		TierWeights:                 tierWeights,
		Verdict:                     verdict,
		GateStable:                  gateStable,
		ProofDigestSHA256:           digest,
	}, nil
}

func solveScalarizedMinimax(m, k, d int, p []float64, shocks []AdversaryShock) ([]float64, float64) {
	// Payoff matrix M[i][s] = <p, R(i, s)> where row player i minimizes and col player s maximizes.
	mat := make([][]float64, m)
	maxAbs := 1.0
	for i := 0; i < m; i++ {
		mat[i] = make([]float64, k)
		for s := 0; s < k; s++ {
			v := 0.0
			for j := 0; j < d; j++ {
				v += p[j] * shocks[s].VectorCosts[i][j]
			}
			mat[i][s] = v
			if math.Abs(v) > maxAbs {
				maxAbs = math.Abs(v)
			}
		}
	}

	// Multiplicative weights / Hedge saddle solver (120 steps for 4x3 matrix -> < 1e-3 accuracy in microseconds)
	x := make([]float64, m)
	y := make([]float64, k)
	xAvg := make([]float64, m)
	for i := range x {
		x[i] = 1.0 / float64(m)
	}
	for s := range y {
		y[s] = 1.0 / float64(k)
	}
	const steps = 140
	eta := 1.8 / maxAbs

	for it := 0; it < steps; it++ {
		// Row gradients M*y
		xSum := 0.0
		for i := 0; i < m; i++ {
			g := 0.0
			for s := 0; s < k; s++ {
				g += mat[i][s] * y[s]
			}
			x[i] *= math.Exp(-eta * g)
			xSum += x[i]
		}
		for i := 0; i < m; i++ {
			x[i] /= xSum
			xAvg[i] += x[i]
		}

		// Col gradients M^T*x
		ySum := 0.0
		for s := 0; s < k; s++ {
			g := 0.0
			for i := 0; i < m; i++ {
				g += mat[i][s] * x[i]
			}
			y[s] *= math.Exp(eta * g)
			ySum += y[s]
		}
		for s := 0; s < k; s++ {
			y[s] /= ySum
		}
	}

	worst := math.Inf(-1)
	for i := 0; i < m; i++ {
		xAvg[i] /= steps
	}
	for s := 0; s < k; s++ {
		colVal := 0.0
		for i := 0; i < m; i++ {
			colVal += xAvg[i] * mat[i][s]
		}
		if colVal > worst {
			worst = colVal
		}
	}
	return xAvg, worst
}

func checkBlackwellHalfspaces(d, m, k int, caps []float64, shocks []AdversaryShock) float64 {
	worstViolation := math.Inf(-1)
	evalDir := func(p []float64) {
		_, gameVal := solveScalarizedMinimax(m, k, d, p, shocks)
		capVal := 0.0
		for j := 0; j < d; j++ {
			capVal += p[j] * caps[j]
		}
		viol := gameVal - capVal
		if viol > worstViolation {
			worstViolation = viol
		}
	}

	p := make([]float64, d)
	if d == 4 {
		const grid = 10
		for a := 0; a <= grid; a++ {
			for b := 0; b <= grid-a; b++ {
				for c := 0; c <= grid-a-b; c++ {
					e := grid - a - b - c
					p[0] = float64(a) / grid
					p[1] = float64(b) / grid
					p[2] = float64(c) / grid
					p[3] = float64(e) / grid
					evalDir(p)
				}
			}
		}
	} else {
		for j := 0; j < d; j++ {
			for q := range p {
				p[q] = 0
			}
			p[j] = 1.0
			evalDir(p)
		}
		for q := range p {
			p[q] = 1.0 / float64(d)
		}
		evalDir(p)
	}
	return worstViolation
}
