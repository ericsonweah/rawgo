// Package hungarian implements Harold W. Kuhn's (1955), James Munkres's (1957), and
// Jonker-Volgenant's Exact O(n^3) Primal-Dual Minimum-Cost Bipartite Assignment Solver
// with dual node potentials u_i + v_j <= C_{ij} and second-best failover sensitivity margins.
package hungarian

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// HungarianSpec configures an n x n worker-to-socket minimum-cost bipartite assignment problem.
type HungarianSpec struct {
	ClusterName   string      `json:"cluster_name"`
	Preset        string      `json:"preset"`
	WorkerNames   []string    `json:"worker_names"`
	SocketNames   []string    `json:"socket_names"`
	CostMatrix    [][]float64 `json:"cost_matrix"`
	SLACostBudget float64     `json:"sla_cost_budget"`
}

// MatchedPairItem records one optimal worker-to-socket assignment, its dual potentials, and failover cost delta.
type MatchedPairItem struct {
	WorkerName          string  `json:"worker_name"`
	AssignedSocket      string  `json:"assigned_socket"`
	EdgeCost            float64 `json:"edge_cost"`
	DualPotentialU      float64 `json:"dual_potential_u"`
	DualPotentialV      float64 `json:"dual_potential_v"`
	ReducedCostSlack    float64 `json:"reduced_cost_slack"`
	FailoverMarginDelta float64 `json:"failover_margin_delta"`
	ClampedShareBarPct  int     `json:"clamped_share_bar_pct"`
}

// HungarianReport contains optimal primal-dual assignment cost, zero-gap proof, greedy comparison, and failover sensitivity.
type HungarianReport struct {
	PlanID                       string            `json:"plan_id"`
	ClusterName                  string            `json:"cluster_name"`
	Preset                       string            `json:"preset"`
	DimensionN                   int               `json:"dimension_n"`
	OptimalPrimalCost            float64           `json:"optimal_primal_cost"`
	DualPotentialSum             float64           `json:"dual_potential_sum"`
	StrongDualityGap             float64           `json:"strong_duality_gap"`
	GreedyFirstFitCost           float64           `json:"greedy_first_fit_cost"`
	GreedySavingsPct             float64           `json:"greedy_savings_pct"`
	MinFailoverMargin            float64           `json:"min_failover_margin"`
	SLACostBudget                float64           `json:"sla_cost_budget"`
	BudgetUtilizationPct         float64           `json:"budget_utilization_pct"`
	ClampedBudgetRingPct         int               `json:"clamped_budget_ring_pct"`
	DualFeasibleVerified         bool              `json:"dual_feasible_verified"`
	StrongDualityZeroGapVerified bool              `json:"strong_duality_zero_gap_verified"`
	BijectionVerified            bool              `json:"bijection_verified"`
	AssuranceScorePct            int               `json:"assurance_score_pct"`
	Diagnostic                   string            `json:"diagnostic"`
	MatchedPairs                 []MatchedPairItem `json:"matched_pairs"`
	Verdict                      string            `json:"verdict"`
	GateSafe                     bool              `json:"gate_safe"`
	ProofDigestSHA256            string            `json:"proof_digest_sha256"`
}

// PresetHungarianSpec returns one of three canonical 5x5 NVLink GPU worker-to-socket assignment regimes.
func PresetHungarianSpec(preset, clusterName string) HungarianSpec {
	name := strings.TrimSpace(clusterName)
	if name == "" {
		name = "hungarian-nvlink-assign-v41"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_hungarian_nvlink_zero_gap"
	}

	workers := []string{"Shard-KV-0", "Tensor-Attn-1", "AllReduce-2", "MoE-Router-3", "Embed-Sync-4"}
	sockets := []string{"nvlink_gpu0", "nvlink_gpu1", "nvlink_gpu2", "nvlink_gpu3", "nvlink_gpu4"}

	// Base matrix where greedy row-by-row picks (0->0: 12), trapping later workers into expensive cross-NUMA hops (109.0),
	// whereas Kuhn-Munkres finds (0->1:14, 1->0:15, 2->3:16, 3->4:17, 4->2:16) = 78.0!
	baseCosts := [][]float64{
		{12.0, 14.0, 29.0, 31.0, 34.0},
		{15.0, 28.0, 26.0, 30.0, 33.0},
		{27.0, 25.0, 24.0, 16.0, 29.0},
		{31.0, 29.0, 27.0, 22.0, 17.0},
		{33.0, 30.0, 16.0, 28.0, 29.0},
	}

	shiftMatrix := func(delta float64) [][]float64 {
		out := make([][]float64, 5)
		for i := 0; i < 5; i++ {
			out[i] = make([]float64, 5)
			for j := 0; j < 5; j++ {
				out[i][j] = baseCosts[i][j] + delta
			}
		}
		return out
	}

	switch p {
	case "tight_failover_sensitivity_near_cap_warn":
		// +6.8ms cross-switch optical penalty shifts optimal z* = 78 + 34 = 112.0 / 120.0 (93.3% of budget)!
		return HungarianSpec{
			ClusterName:   name,
			Preset:        p,
			WorkerNames:   workers,
			SocketNames:   sockets,
			CostMatrix:    shiftMatrix(6.8),
			SLACostBudget: 120.0,
		}
	case "degraded_socket_cost_budget_breach":
		// +15.0ms PCIe downgrade penalty drives global minimum assignment z* = 153.0 > 120.0 SLA budget!
		return HungarianSpec{
			ClusterName:   name,
			Preset:        p,
			WorkerNames:   workers,
			SocketNames:   sockets,
			CostMatrix:    shiftMatrix(15.0),
			SLACostBudget: 120.0,
		}
	default:
		return HungarianSpec{
			ClusterName:   name,
			Preset:        "certified_hungarian_nvlink_zero_gap",
			WorkerNames:   workers,
			SocketNames:   sockets,
			CostMatrix:    shiftMatrix(0.0),
			SLACostBudget: 120.0,
		}
	}
}

// SolveHungarianAssignment executes exact O(n^3) Kuhn-Munkres primal-dual matching and failover sensitivity analysis.
func SolveHungarianAssignment(spec HungarianSpec) (*HungarianReport, error) {
	n := len(spec.WorkerNames)
	if n < 2 || n > 64 || len(spec.SocketNames) != n || len(spec.CostMatrix) != n {
		return nil, errors.New("hungarian: requires 2..64 workers/sockets and square cost_matrix")
	}
	if spec.SLACostBudget <= 0 {
		return nil, errors.New("hungarian: sla_cost_budget must be positive")
	}
	for i := 0; i < n; i++ {
		if len(spec.CostMatrix[i]) != n {
			return nil, errors.New("hungarian: non-square cost_matrix row")
		}
		for j := 0; j < n; j++ {
			if math.IsNaN(spec.CostMatrix[i][j]) || math.IsInf(spec.CostMatrix[i][j], 0) {
				return nil, errors.New("hungarian: non-finite entry in cost_matrix")
			}
		}
	}

	assign, uPot, vPot, primalCost := hungarianKernel(spec.CostMatrix)

	// Verify bijection, dual feasibility u_i + v_j <= C_{ij}, and zero duality gap sum C_{i,pi(i)} == sum u_i + sum v_j
	seen := make([]bool, n)
	bijectionOK := true
	for _, col := range assign {
		if col < 0 || col >= n || seen[col] {
			bijectionOK = false
			break
		}
		seen[col] = true
	}

	dualFeasibleOK := true
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if uPot[i]+vPot[j] > spec.CostMatrix[i][j]+1e-9 {
				dualFeasibleOK = false
			}
		}
	}

	dualSum := 0.0
	for i := 0; i < n; i++ {
		dualSum += uPot[i] + vPot[i]
	}
	gap := math.Abs(primalCost - dualSum)
	zeroGapOK := gap <= 1e-9

	// Compare against Greedy First-Fit assignment
	usedCol := make([]bool, n)
	greedyCost := 0.0
	for i := 0; i < n; i++ {
		bestJ := -1
		bestC := math.Inf(1)
		for j := 0; j < n; j++ {
			if !usedCol[j] && spec.CostMatrix[i][j] < bestC {
				bestC = spec.CostMatrix[i][j]
				bestJ = j
			}
		}
		usedCol[bestJ] = true
		greedyCost += bestC
	}
	savingsPct := 0.0
	if greedyCost > primalCost && greedyCost > 1e-9 {
		savingsPct = ((greedyCost - primalCost) / greedyCost) * 100.0
	}

	// Compute exact single-edge failover sensitivity margin by forbidding (i, assign[i])
	const bigM = 1e9
	minMargin := math.Inf(1)
	pairs := make([]MatchedPairItem, n)
	maxEdge := 1.0
	for i := 0; i < n; i++ {
		if spec.CostMatrix[i][assign[i]] > maxEdge {
			maxEdge = spec.CostMatrix[i][assign[i]]
		}
	}

	for i := 0; i < n; i++ {
		jStar := assign[i]
		pert := make([][]float64, n)
		for r := 0; r < n; r++ {
			pert[r] = make([]float64, n)
			copy(pert[r], spec.CostMatrix[r])
		}
		pert[i][jStar] += bigM
		_, _, _, altCost := hungarianKernel(pert)
		margin := math.Max(0.0, altCost-primalCost)
		if margin < minMargin {
			minMargin = margin
		}
		cVal := spec.CostMatrix[i][jStar]
		slack := math.Abs(cVal - (uPot[i] + vPot[jStar]))
		barPct := int(math.Round(math.Max(0, math.Min(100, (cVal/maxEdge)*100.0))))
		pairs[i] = MatchedPairItem{
			WorkerName:          spec.WorkerNames[i],
			AssignedSocket:      spec.SocketNames[jStar],
			EdgeCost:            cVal,
			DualPotentialU:      uPot[i],
			DualPotentialV:      vPot[jStar],
			ReducedCostSlack:    slack,
			FailoverMarginDelta: margin,
			ClampedShareBarPct:  barPct,
		}
	}

	utilPct := (primalCost / spec.SLACostBudget) * 100.0
	ringPct := int(math.Round(math.Max(0, math.Min(100, utilPct))))

	verdict := "CERTIFIED_HUNGARIAN_PRIMAL_DUAL_OPTIMAL"
	gateSafe := true
	score := 98
	diag := fmt.Sprintf("Certified Kuhn-Munkres O(n^3) optimal: z*=%.1f <= %.1f budget (dual=%.1f, gap=%.2e, -%.1f%% vs Greedy %.1f).",
		primalCost, spec.SLACostBudget, dualSum, gap, savingsPct, greedyCost)

	if primalCost > spec.SLACostBudget || !bijectionOK || !dualFeasibleOK || !zeroGapOK {
		verdict = "VIOLATED_HUNGARIAN_BUDGET_INFEASIBLE"
		gateSafe = false
		score = 19
		diag = fmt.Sprintf("Socket assignment breaches SLA budget: optimal z*=%.1f > %.1f cap (dual=%.1f, min failover=+%.1f).",
			primalCost, spec.SLACostBudget, dualSum, minMargin)
	} else if utilPct >= 86.0 {
		verdict = "WARN_HUNGARIAN_ASSIGNMENT_NEAR_BUDGET"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Cross-socket penalty pushes optimal z*=%.1f/%.1f (%.1f%% budget, min failover delta=+%.1f, saved %.1f%% vs Greedy).",
			primalCost, spec.SLACostBudget, utilPct, minMargin, savingsPct)
	}

	canon := fmt.Sprintf("hungarian:v1|cls=%s|preset=%s|z=%.4f|dual=%.4f|greedy=%.4f|verdict=%s",
		spec.ClusterName, spec.Preset, primalCost, dualSum, greedyCost, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &HungarianReport{
		PlanID:                       "hng_" + digest[:12],
		ClusterName:                  spec.ClusterName,
		Preset:                       spec.Preset,
		DimensionN:                   n,
		OptimalPrimalCost:            primalCost,
		DualPotentialSum:             dualSum,
		StrongDualityGap:             gap,
		GreedyFirstFitCost:           greedyCost,
		GreedySavingsPct:             savingsPct,
		MinFailoverMargin:            minMargin,
		SLACostBudget:                spec.SLACostBudget,
		BudgetUtilizationPct:         utilPct,
		ClampedBudgetRingPct:         ringPct,
		DualFeasibleVerified:         dualFeasibleOK,
		StrongDualityZeroGapVerified: zeroGapOK,
		BijectionVerified:            bijectionOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		MatchedPairs:                 pairs,
		Verdict:                      verdict,
		GateSafe:                     gateSafe,
		ProofDigestSHA256:            digest,
	}, nil
}

// hungarianKernel runs the classic 1-indexed Jonker-Volgenant / Kuhn-Munkres O(n^3) potential solver.
func hungarianKernel(C [][]float64) ([]int, []float64, []float64, float64) {
	n := len(C)
	u := make([]float64, n+1)
	v := make([]float64, n+1)
	p := make([]int, n+1)
	way := make([]int, n+1)

	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		minv := make([]float64, n+1)
		used := make([]bool, n+1)
		for j := 1; j <= n; j++ {
			minv[j] = math.Inf(1)
		}
		for {
			used[j0] = true
			i0 := p[j0]
			delta := math.Inf(1)
			j1 := 0
			for j := 1; j <= n; j++ {
				if used[j] {
					continue
				}
				cur := C[i0-1][j-1] - u[i0] - v[j]
				if cur < minv[j] {
					minv[j] = cur
					way[j] = j0
				}
				if minv[j] < delta {
					delta = minv[j]
					j1 = j
				}
			}
			for j := 0; j <= n; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
			if j0 == 0 {
				break
			}
		}
	}

	assign := make([]int, n)
	total := 0.0
	for j := 1; j <= n; j++ {
		row := p[j] - 1
		assign[row] = j - 1
		total += C[row][j-1]
	}
	return assign, u[1:], v[1:], total
}
