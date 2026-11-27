// Package branchbound implements Land & Doig's (1960) LP-Relaxation Branch-and-Bound
// Mixed-Integer Linear Programming (0-1 MILP) solver with minimal knapsack cover cuts,
// Two-Phase Primal Simplex node relaxations, and pseudocost variable branching.
package branchbound

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// WorkloadDemand defines one binary-assignable workload with power/NUMA memory footprint and per-host placement costs.
type WorkloadDemand struct {
	Name       string    `json:"name"`
	PowerWatts float64   `json:"power_watts"`
	NUMAMemGiB float64   `json:"numa_mem_gib"`
	HostCosts  []float64 `json:"host_costs"`
}

// HostRackCapacity defines one target host's power and NUMA memory budget.
type HostRackCapacity struct {
	HostName      string  `json:"host_name"`
	PowerCapWatts float64 `json:"power_cap_watts"`
	NUMAMemCapGiB float64 `json:"numa_mem_cap_gib"`
}

// AntiAffinityPair forbids placing WorkloadA and WorkloadB on the same host (x_{A,h} + x_{B,h} <= 1).
type AntiAffinityPair struct {
	WorkloadA int `json:"workload_a"`
	WorkloadB int `json:"workload_b"`
}

// BranchBoundSpec configures a 0-1 MILP anti-affinity & multi-resource placement solve.
type BranchBoundSpec struct {
	ClusterName   string             `json:"cluster_name"`
	Preset        string             `json:"preset"`
	SLACostBudget float64            `json:"sla_cost_budget"`
	MaxNodes      int                `json:"max_nodes"`
	Hosts         []HostRackCapacity `json:"hosts"`
	Workloads     []WorkloadDemand   `json:"workloads"`
	AntiAffinity  []AntiAffinityPair `json:"anti_affinity"`
}

// AssignmentItem records the proven optimal binary host assignment for one workload.
type AssignmentItem struct {
	WorkloadName  string  `json:"workload_name"`
	AssignedHost  string  `json:"assigned_host"`
	PlacementCost float64 `json:"placement_cost"`
	PowerWatts    float64 `json:"power_watts"`
	NUMAMemGiB    float64 `json:"numa_mem_gib"`
}

// HostLoadSummary records power and NUMA utilization on each host under the incumbent MILP solution.
type HostLoadSummary struct {
	HostName      string  `json:"host_name"`
	AssignedCount int     `json:"assigned_count"`
	PowerUsedW    float64 `json:"power_used_w"`
	PowerCapW     float64 `json:"power_cap_w"`
	PowerUtilPct  float64 `json:"power_util_pct"`
	ClampedBarPct int     `json:"clamped_bar_pct"`
	MemUsedGiB    float64 `json:"mem_used_gib"`
	MemCapGiB     float64 `json:"mem_cap_gib"`
}

// BranchBoundReport contains exact B&B tree metrics, cover cuts, LP/MIP bounds, and zero-gap optimality proof.
type BranchBoundReport struct {
	PlanID                    string            `json:"plan_id"`
	ClusterName               string            `json:"cluster_name"`
	Preset                    string            `json:"preset"`
	WorkloadsCount            int               `json:"workloads_count"`
	HostsCount                int               `json:"hosts_count"`
	BinaryVarsCount           int               `json:"binary_vars_count"`
	CoverCutsAdded            int               `json:"cover_cuts_added"`
	NodesExplored             int               `json:"nodes_explored"`
	NodesFathomedByBound      int               `json:"nodes_fathomed_by_bound"`
	NodesPrunedInfeasible     int               `json:"nodes_pruned_infeasible"`
	MaxTreeDepth              int               `json:"max_tree_depth"`
	RawRootLPBound            float64           `json:"raw_root_lp_bound"`
	CutTightenedRootLPBound   float64           `json:"cut_tightened_root_lp_bound"`
	OptimalIntegerCost        float64           `json:"optimal_integer_cost"`
	ProvenBestLowerBound      float64           `json:"proven_best_lower_bound"`
	OptimalityGapPct          float64           `json:"optimality_gap_pct"`
	SLACostBudget             float64           `json:"sla_cost_budget"`
	BudgetUtilizationPct      float64           `json:"budget_utilization_pct"`
	ClampedBudgetRingPct      int               `json:"clamped_budget_ring_pct"`
	FeasibleIntegerFound      bool              `json:"feasible_integer_found"`
	ZeroOptimalityGapVerified bool              `json:"zero_optimality_gap_verified"`
	AntiAffinityVerified      bool              `json:"anti_affinity_verified"`
	AssuranceScorePct         int               `json:"assurance_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	Assignments               []AssignmentItem  `json:"assignments"`
	HostLoads                 []HostLoadSummary `json:"host_loads"`
	Verdict                   string            `json:"verdict"`
	GateSafe                  bool              `json:"gate_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// PresetBranchBoundSpec returns one of three canonical 0-1 MILP placement regimes.
func PresetBranchBoundSpec(preset, clusterName string) BranchBoundSpec {
	name := strings.TrimSpace(clusterName)
	if name == "" {
		name = "branchbound-numa-milp-v39"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_zero_gap_anti_affinity_milp"
	}

	hosts := []HostRackCapacity{
		{HostName: "rack_iad_numa0", PowerCapWatts: 180, NUMAMemCapGiB: 64},
		{HostName: "rack_iad_numa1", PowerCapWatts: 180, NUMAMemCapGiB: 64},
		{HostName: "rack_iad_numa2", PowerCapWatts: 180, NUMAMemCapGiB: 64},
	}

	switch p {
	case "fractional_symmetry_deep_tree_warn":
		// Symmetric host costs + fractional LP relaxation push integer optimum to 128.0 / 140.0 (91.4% of SLA budget).
		return BranchBoundSpec{
			ClusterName:   name,
			Preset:        p,
			SLACostBudget: 140.0,
			MaxNodes:      250,
			Hosts:         hosts,
			Workloads: []WorkloadDemand{
				{Name: "etcd_quorum_0", PowerWatts: 95, NUMAMemGiB: 32, HostCosts: []float64{26, 26, 31}},
				{Name: "etcd_quorum_1", PowerWatts: 95, NUMAMemGiB: 32, HostCosts: []float64{26, 26, 31}},
				{Name: "wal_replica_0", PowerWatts: 80, NUMAMemGiB: 30, HostCosts: []float64{25, 25, 30}},
				{Name: "wal_replica_1", PowerWatts: 80, NUMAMemGiB: 30, HostCosts: []float64{25, 25, 30}},
				{Name: "ingress_envoy", PowerWatts: 65, NUMAMemGiB: 20, HostCosts: []float64{21, 21, 26}},
			},
			AntiAffinity: []AntiAffinityPair{
				{WorkloadA: 0, WorkloadB: 1},
				{WorkloadA: 2, WorkloadB: 3},
			},
		}
	case "infeasible_anti_affinity_pigeonhole_breach":
		// 4 mutually anti-affine consensus voters across only 3 hosts:
		// Continuous LP relaxation is FEASIBLE (x_{w,h}=1/3 satisfies 1/3+1/3 <= 1!),
		// while Land-Doig Branch-and-Bound fathoms every branch and proves exact 0-1 infeasibility!
		return BranchBoundSpec{
			ClusterName:   name,
			Preset:        p,
			SLACostBudget: 140.0,
			MaxNodes:      250,
			Hosts:         hosts,
			Workloads: []WorkloadDemand{
				{Name: "bft_signer_0", PowerWatts: 70, NUMAMemGiB: 24, HostCosts: []float64{20, 22, 24}},
				{Name: "bft_signer_1", PowerWatts: 70, NUMAMemGiB: 24, HostCosts: []float64{21, 22, 25}},
				{Name: "bft_signer_2", PowerWatts: 70, NUMAMemGiB: 24, HostCosts: []float64{20, 23, 24}},
				{Name: "bft_signer_3", PowerWatts: 70, NUMAMemGiB: 24, HostCosts: []float64{22, 21, 25}},
			},
			AntiAffinity: []AntiAffinityPair{
				{WorkloadA: 0, WorkloadB: 1},
				{WorkloadA: 0, WorkloadB: 2},
				{WorkloadA: 0, WorkloadB: 3},
				{WorkloadA: 1, WorkloadB: 2},
				{WorkloadA: 1, WorkloadB: 3},
				{WorkloadA: 2, WorkloadB: 3},
			},
		}
	default:
		// Complementary workloads where raw LP cheats fractionally on cheap host 0, cover cuts tighten the bound,
		// and B&B certifies the exact zero-gap integer placement z*=102.0 <= 140.0 (72.9% budget)!
		return BranchBoundSpec{
			ClusterName:   name,
			Preset:        "certified_zero_gap_anti_affinity_milp",
			SLACostBudget: 140.0,
			MaxNodes:      250,
			Hosts:         hosts,
			Workloads: []WorkloadDemand{
				{Name: "consensus_leader", PowerWatts: 95, NUMAMemGiB: 32, HostCosts: []float64{18, 22, 30}},
				{Name: "consensus_follower", PowerWatts: 95, NUMAMemGiB: 32, HostCosts: []float64{19, 21, 29}},
				{Name: "kv_primary_shard", PowerWatts: 80, NUMAMemGiB: 30, HostCosts: []float64{20, 24, 28}},
				{Name: "kv_standby_shard", PowerWatts: 80, NUMAMemGiB: 30, HostCosts: []float64{21, 23, 27}},
				{Name: "edge_tls_gateway", PowerWatts: 65, NUMAMemGiB: 20, HostCosts: []float64{15, 17, 20}},
			},
			AntiAffinity: []AntiAffinityPair{
				{WorkloadA: 0, WorkloadB: 1},
				{WorkloadA: 2, WorkloadB: 3},
			},
		}
	}
}

type linearConstraint struct {
	coeffs []float64 // length nVars
	rhs    float64
	isEq   bool // true: sum == rhs; false: sum <= rhs (with rhs >= 0)
}

type bbNode struct {
	depth    int
	lbBound  float64
	fixedVal []int8 // -1 free, 0 fixed-zero, 1 fixed-one
}

// SolveBranchBoundMILP executes cover-cut tightening + Land-Doig LP-relaxation Branch-and-Bound with pseudocosts.
func SolveBranchBoundMILP(spec BranchBoundSpec) (*BranchBoundReport, error) {
	nW := len(spec.Workloads)
	nH := len(spec.Hosts)
	if nW == 0 || nW > 10 || nH < 2 || nH > 8 {
		return nil, errors.New("branchbound: requires 1..10 workloads and 2..8 hosts")
	}
	if spec.SLACostBudget <= 0 {
		return nil, errors.New("branchbound: sla_cost_budget must be positive")
	}
	maxNodes := spec.MaxNodes
	if maxNodes <= 0 {
		maxNodes = 250
	}

	nVars := nW * nH
	obj := make([]float64, nVars)
	for w, wl := range spec.Workloads {
		if len(wl.HostCosts) != nH || wl.PowerWatts <= 0 || wl.NUMAMemGiB <= 0 {
			return nil, fmt.Errorf("branchbound: invalid workload %q host_costs or resources", wl.Name)
		}
		for h := 0; h < nH; h++ {
			obj[w*nH+h] = wl.HostCosts[h]
		}
	}

	baseCons := buildBaseConstraints(spec, nW, nH, nVars)
	noFixed := make([]int8, nVars)
	for i := range noFixed {
		noFixed[i] = -1
	}

	rawRootLP, _, rawFeas := solveLPRelaxation(nVars, obj, baseCons, noFixed)
	if !rawFeas {
		rawRootLP = 0
	}

	// Synthesize minimal 2- and 3-item knapsack cover cuts per host
	coverCuts := generateMinimalCoverCuts(spec, nW, nH, nVars)
	allCons := append(append([]linearConstraint(nil), baseCons...), coverCuts...)

	cutRootLP, rootSol, cutFeas := solveLPRelaxation(nVars, obj, allCons, noFixed)
	if !cutFeas {
		cutRootLP = rawRootLP
	}

	// Pseudocost accumulators (Psi^- and Psi^+)
	psiDownSum := make([]float64, nVars)
	psiDownCnt := make([]int, nVars)
	psiUpSum := make([]float64, nVars)
	psiUpCnt := make([]int, nVars)
	for j := 0; j < nVars; j++ {
		psiDownSum[j] = 1.5
		psiDownCnt[j] = 1
		psiUpSum[j] = 1.5
		psiUpCnt[j] = 1
	}

	incumbentCost := math.Inf(1)
	var incumbentSol []float64

	nodesExplored := 0
	fathomedByBound := 0
	prunedInfeasible := 0
	maxDepth := 0

	var openQueue []bbNode
	if !cutFeas {
		nodesExplored = 1
		prunedInfeasible = 1
	} else {
		openQueue = append(openQueue, bbNode{
			depth:    0,
			lbBound:  cutRootLP,
			fixedVal: noFixed,
		})
	}
	_ = rootSol

	for len(openQueue) > 0 && nodesExplored < maxNodes {
		// Best-Bound node selection (lowest parent LP lower bound first; tie-break deeper node to find incumbents fast)
		bestIdx := 0
		for i := 1; i < len(openQueue); i++ {
			if openQueue[i].lbBound < openQueue[bestIdx].lbBound-1e-9 ||
				(math.Abs(openQueue[i].lbBound-openQueue[bestIdx].lbBound) <= 1e-9 && openQueue[i].depth > openQueue[bestIdx].depth) {
				bestIdx = i
			}
		}
		node := openQueue[bestIdx]
		openQueue = append(openQueue[:bestIdx], openQueue[bestIdx+1:]...)

		if node.lbBound >= incumbentCost-1e-7 {
			fathomedByBound++
			continue
		}

		nodesExplored++
		if node.depth > maxDepth {
			maxDepth = node.depth
		}

		lpVal, xSol, feas := solveLPRelaxation(nVars, obj, allCons, node.fixedVal)
		if !feas {
			prunedInfeasible++
			continue
		}
		if lpVal >= incumbentCost-1e-7 {
			fathomedByBound++
			continue
		}

		// Check 0-1 integrality and select pseudocost branching variable if fractional
		branchVar := -1
		bestScore := -1.0
		for j := 0; j < nVars; j++ {
			f := xSol[j]
			if f > 1e-6 && f < 1.0-1e-6 {
				avgDown := psiDownSum[j] / float64(psiDownCnt[j])
				avgUp := psiUpSum[j] / float64(psiUpCnt[j])
				dDown := f * avgDown
				dUp := (1.0 - f) * avgUp
				// Achterberg product score + fractionality tie-breaker
				score := math.Max(dDown, 1e-4)*math.Max(dUp, 1e-4) + 0.1*math.Min(f, 1.0-f)
				if score > bestScore {
					bestScore = score
					branchVar = j
				}
			}
		}

		if branchVar < 0 {
			// Integral solution!
			if lpVal < incumbentCost {
				incumbentCost = lpVal
				incumbentSol = make([]float64, nVars)
				for j := 0; j < nVars; j++ {
					if xSol[j] >= 0.5 {
						incumbentSol[j] = 1.0
					}
				}
			}
			continue
		}

		frac := xSol[branchVar]
		// Evaluate down branch (x_j = 0) and up branch (x_j = 1) to update pseudocosts & enqueue live children
		fixDown := make([]int8, nVars)
		copy(fixDown, node.fixedVal)
		fixDown[branchVar] = 0
		valDown, _, feasDown := solveLPRelaxation(nVars, obj, allCons, fixDown)
		if feasDown {
			gain := math.Max(0, valDown-lpVal)
			psiDownSum[branchVar] += gain / math.Max(0.05, frac)
			psiDownCnt[branchVar]++
			if valDown < incumbentCost-1e-7 {
				openQueue = append(openQueue, bbNode{
					depth:    node.depth + 1,
					lbBound:  valDown,
					fixedVal: fixDown,
				})
			} else {
				fathomedByBound++
			}
		} else {
			prunedInfeasible++
		}

		fixUp := make([]int8, nVars)
		copy(fixUp, node.fixedVal)
		fixUp[branchVar] = 1
		valUp, _, feasUp := solveLPRelaxation(nVars, obj, allCons, fixUp)
		if feasUp {
			gain := math.Max(0, valUp-lpVal)
			psiUpSum[branchVar] += gain / math.Max(0.05, 1.0-frac)
			psiUpCnt[branchVar]++
			if valUp < incumbentCost-1e-7 {
				openQueue = append(openQueue, bbNode{
					depth:    node.depth + 1,
					lbBound:  valUp,
					fixedVal: fixUp,
				})
			} else {
				fathomedByBound++
			}
		} else {
			prunedInfeasible++
		}
	}

	feasible := incumbentSol != nil && !math.IsInf(incumbentCost, 1)
	optCost := 0.0
	bestLB := 0.0
	gapPct := 100.0
	zeroGap := false
	antiAffOK := true

	var assigns []AssignmentItem
	hostLoads := make([]HostLoadSummary, nH)
	for h := 0; h < nH; h++ {
		hostLoads[h] = HostLoadSummary{
			HostName:  spec.Hosts[h].HostName,
			PowerCapW: spec.Hosts[h].PowerCapWatts,
			MemCapGiB: spec.Hosts[h].NUMAMemCapGiB,
		}
	}

	if feasible {
		optCost = incumbentCost
		bestLB = optCost
		for _, n := range openQueue {
			if n.lbBound < bestLB {
				bestLB = n.lbBound
			}
		}
		gapPct = math.Max(0, (optCost-bestLB)/math.Max(1.0, math.Abs(optCost))*100.0)
		zeroGap = len(openQueue) == 0 && gapPct <= 1e-5

		chosenHost := make([]int, nW)
		for w := 0; w < nW; w++ {
			chosenHost[w] = -1
			for h := 0; h < nH; h++ {
				if incumbentSol[w*nH+h] >= 0.5 {
					chosenHost[w] = h
					wl := spec.Workloads[w]
					assigns = append(assigns, AssignmentItem{
						WorkloadName:  wl.Name,
						AssignedHost:  spec.Hosts[h].HostName,
						PlacementCost: wl.HostCosts[h],
						PowerWatts:    wl.PowerWatts,
						NUMAMemGiB:    wl.NUMAMemGiB,
					})
					hostLoads[h].AssignedCount++
					hostLoads[h].PowerUsedW += wl.PowerWatts
					hostLoads[h].MemUsedGiB += wl.NUMAMemGiB
				}
			}
		}
		for h := 0; h < nH; h++ {
			pct := (hostLoads[h].PowerUsedW / math.Max(1.0, hostLoads[h].PowerCapW)) * 100.0
			hostLoads[h].PowerUtilPct = pct
			hostLoads[h].ClampedBarPct = int(math.Round(math.Max(0, math.Min(100, pct))))
		}
		for _, aa := range spec.AntiAffinity {
			if aa.WorkloadA >= 0 && aa.WorkloadA < nW && aa.WorkloadB >= 0 && aa.WorkloadB < nW {
				if chosenHost[aa.WorkloadA] >= 0 && chosenHost[aa.WorkloadA] == chosenHost[aa.WorkloadB] {
					antiAffOK = false
				}
			}
		}
	} else {
		antiAffOK = false
	}

	budgetUtilPct := 100.0
	if feasible {
		budgetUtilPct = (optCost / spec.SLACostBudget) * 100.0
	}
	ringPct := int(math.Round(math.Max(0, math.Min(100, budgetUtilPct))))

	verdict := "CERTIFIED_BRANCH_BOUND_ZERO_GAP_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Certified 0-1 MILP (%d nodes, %d cover cuts): z*=%0.2f <= %.1f budget (root LP %.2f -> %.2f, gap=%.2f%%).",
		nodesExplored, len(coverCuts), optCost, spec.SLACostBudget, rawRootLP, cutRootLP, gapPct)

	if !feasible || optCost > spec.SLACostBudget || !antiAffOK || !zeroGap {
		verdict = "INFEASIBLE_MILP_PLACEMENT_CONFLICT"
		gateSafe = false
		score = 18
		if !feasible {
			diag = fmt.Sprintf("0-1 MILP INFEASIBLE after %d B&B nodes (%d pruned infeasible, raw root LP=%.2f): anti-affinity/capacity conflict.",
				nodesExplored, prunedInfeasible, rawRootLP)
		} else {
			diag = fmt.Sprintf("0-1 MILP placement z*=%.2f exceeds %.1f budget (gap=%.2f%%).", optCost, spec.SLACostBudget, gapPct)
		}
	} else if budgetUtilPct >= 88.0 {
		verdict = "WARN_SYMMETRY_INTEGRALITY_GAP_NEAR_BUDGET"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Tight symmetric MILP (%d nodes, depth %d): z*=%.2f/%.1f (%.1f%% budget, root LP=%.2f, gap=0.00%%).",
			nodesExplored, maxDepth, optCost, spec.SLACostBudget, budgetUtilPct, cutRootLP)
	}

	canon := fmt.Sprintf("branchbound:v1|cls=%s|preset=%s|nodes=%d|cuts=%d|feas=%v|opt=%.4f|verdict=%s",
		spec.ClusterName, spec.Preset, nodesExplored, len(coverCuts), feasible, optCost, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &BranchBoundReport{
		PlanID:                    "bnb_" + digest[:12],
		ClusterName:               spec.ClusterName,
		Preset:                    spec.Preset,
		WorkloadsCount:            nW,
		HostsCount:                nH,
		BinaryVarsCount:           nVars,
		CoverCutsAdded:            len(coverCuts),
		NodesExplored:             nodesExplored,
		NodesFathomedByBound:      fathomedByBound,
		NodesPrunedInfeasible:     prunedInfeasible,
		MaxTreeDepth:              maxDepth,
		RawRootLPBound:            rawRootLP,
		CutTightenedRootLPBound:   cutRootLP,
		OptimalIntegerCost:        optCost,
		ProvenBestLowerBound:      bestLB,
		OptimalityGapPct:          gapPct,
		SLACostBudget:             spec.SLACostBudget,
		BudgetUtilizationPct:      budgetUtilPct,
		ClampedBudgetRingPct:      ringPct,
		FeasibleIntegerFound:      feasible,
		ZeroOptimalityGapVerified: zeroGap,
		AntiAffinityVerified:      antiAffOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		Assignments:               assigns,
		HostLoads:                 hostLoads,
		Verdict:                   verdict,
		GateSafe:                  gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}

func buildBaseConstraints(spec BranchBoundSpec, nW, nH, nVars int) []linearConstraint {
	var cons []linearConstraint
	// 1. Exact assignment: sum_h x_{w,h} == 1
	for w := 0; w < nW; w++ {
		c := make([]float64, nVars)
		for h := 0; h < nH; h++ {
			c[w*nH+h] = 1.0
		}
		cons = append(cons, linearConstraint{coeffs: c, rhs: 1.0, isEq: true})
	}
	// 2. Host power & NUMA memory caps
	for h := 0; h < nH; h++ {
		cp := make([]float64, nVars)
		cm := make([]float64, nVars)
		for w := 0; w < nW; w++ {
			cp[w*nH+h] = spec.Workloads[w].PowerWatts
			cm[w*nH+h] = spec.Workloads[w].NUMAMemGiB
		}
		cons = append(cons, linearConstraint{coeffs: cp, rhs: spec.Hosts[h].PowerCapWatts, isEq: false})
		cons = append(cons, linearConstraint{coeffs: cm, rhs: spec.Hosts[h].NUMAMemCapGiB, isEq: false})
	}
	// 3. Anti-affinity pairs: x_{A,h} + x_{B,h} <= 1
	for _, aa := range spec.AntiAffinity {
		if aa.WorkloadA < 0 || aa.WorkloadA >= nW || aa.WorkloadB < 0 || aa.WorkloadB >= nW || aa.WorkloadA == aa.WorkloadB {
			continue
		}
		for h := 0; h < nH; h++ {
			ca := make([]float64, nVars)
			ca[aa.WorkloadA*nH+h] = 1.0
			ca[aa.WorkloadB*nH+h] = 1.0
			cons = append(cons, linearConstraint{coeffs: ca, rhs: 1.0, isEq: false})
		}
	}
	// 4. Upper bounds x_j <= 1
	for j := 0; j < nVars; j++ {
		cu := make([]float64, nVars)
		cu[j] = 1.0
		cons = append(cons, linearConstraint{coeffs: cu, rhs: 1.0, isEq: false})
	}
	return cons
}

func generateMinimalCoverCuts(spec BranchBoundSpec, nW, nH, nVars int) []linearConstraint {
	var cuts []linearConstraint
	for h := 0; h < nH; h++ {
		pCap := spec.Hosts[h].PowerCapWatts
		// Check 2-item covers
		coveredPairs := make(map[[2]int]bool)
		for i := 0; i < nW; i++ {
			for j := i + 1; j < nW; j++ {
				if spec.Workloads[i].PowerWatts+spec.Workloads[j].PowerWatts > pCap+1e-6 {
					coveredPairs[[2]int{i, j}] = true
					c := make([]float64, nVars)
					c[i*nH+h] = 1.0
					c[j*nH+h] = 1.0
					cuts = append(cuts, linearConstraint{coeffs: c, rhs: 1.0, isEq: false})
				}
			}
		}
		// Check minimal 3-item covers (where no 2-subset already exceeds pCap)
		for i := 0; i < nW; i++ {
			for j := i + 1; j < nW; j++ {
				for k := j + 1; k < nW; k++ {
					if coveredPairs[[2]int{i, j}] || coveredPairs[[2]int{i, k}] || coveredPairs[[2]int{j, k}] {
						continue
					}
					if spec.Workloads[i].PowerWatts+spec.Workloads[j].PowerWatts+spec.Workloads[k].PowerWatts > pCap+1e-6 {
						c := make([]float64, nVars)
						c[i*nH+h] = 1.0
						c[j*nH+h] = 1.0
						c[k*nH+h] = 1.0
						cuts = append(cuts, linearConstraint{coeffs: c, rhs: 2.0, isEq: false})
					}
				}
			}
		}
	}
	return cuts
}

// solveLPRelaxation solves min <obj, x> s.t. cons and fixedVal[j] in {0, 1} via Two-Phase Primal Simplex.
func solveLPRelaxation(nVars int, obj []float64, cons []linearConstraint, fixedVal []int8) (float64, []float64, bool) {
	rows := make([]linearConstraint, 0, len(cons)+nVars)
	rows = append(rows, cons...)
	for j, fv := range fixedVal {
		if fv == 0 || fv == 1 {
			c := make([]float64, nVars)
			c[j] = 1.0
			rows = append(rows, linearConstraint{coeffs: c, rhs: float64(fv), isEq: true})
		}
	}

	m := len(rows)
	nSlacks := 0
	nArt := 0
	for _, r := range rows {
		if r.isEq {
			nArt++
		} else {
			nSlacks++
		}
	}

	totalCols := nVars + nSlacks + nArt
	tab := make([][]float64, m+1)
	for i := 0; i <= m; i++ {
		tab[i] = make([]float64, totalCols+1)
	}
	basis := make([]int, m)
	sIdx := nVars
	aIdx := nVars + nSlacks

	for i, r := range rows {
		copy(tab[i][:nVars], r.coeffs)
		tab[i][totalCols] = r.rhs
		if r.isEq {
			tab[i][aIdx] = 1.0
			basis[i] = aIdx
			aIdx++
		} else {
			tab[i][sIdx] = 1.0
			basis[i] = sIdx
			sIdx++
		}
	}

	// Phase I: minimize sum of artificial variables (maximize -sum a_k)
	if nArt > 0 {
		for k := nVars + nSlacks; k < totalCols; k++ {
			tab[m][k] = 1.0
		}
		// Canonicalize Phase-I objective row against artificial basis rows
		for i := 0; i < m; i++ {
			if basis[i] >= nVars+nSlacks {
				for col := 0; col <= totalCols; col++ {
					tab[m][col] -= tab[i][col]
				}
			}
		}
		runPrimalSimplex(tab, basis, m, totalCols, totalCols)
		// Recall tab[m][totalCols] holds -PhaseI_Obj; infeasible if PhaseI_Obj > 1e-6 (i.e. tab[m][totalCols] < -1e-6)
		if -tab[m][totalCols] > 1e-6 {
			return 0, nil, false
		}

		// Pivot out any zero-level artificial variable remaining in basis if possible
		for i := 0; i < m; i++ {
			if basis[i] >= nVars+nSlacks {
				for col := 0; col < nVars+nSlacks; col++ {
					if math.Abs(tab[i][col]) > 1e-7 {
						pivotTableau(tab, basis, m, totalCols, i, col)
						break
					}
				}
			}
		}
	}

	// Phase II: minimize <obj, x> over non-artificial columns 0 .. nVars+nSlacks-1
	p2Cols := nVars + nSlacks
	for col := 0; col <= totalCols; col++ {
		tab[m][col] = 0
	}
	for j := 0; j < nVars; j++ {
		tab[m][j] = obj[j]
	}
	for i := 0; i < m; i++ {
		bCol := basis[i]
		if bCol < nVars {
			cB := tab[m][bCol]
			if math.Abs(cB) > 1e-12 {
				for col := 0; col <= totalCols; col++ {
					tab[m][col] -= cB * tab[i][col]
				}
			}
		}
	}

	runPrimalSimplex(tab, basis, m, totalCols, p2Cols)

	x := make([]float64, nVars)
	for i := 0; i < m; i++ {
		if basis[i] < nVars {
			x[basis[i]] = math.Max(0, tab[i][totalCols])
		}
	}
	val := 0.0
	for j := 0; j < nVars; j++ {
		val += obj[j] * x[j]
	}
	// Verify constraints directly to guard against degenerate numerical drift
	for _, r := range rows {
		lhs := 0.0
		for j := 0; j < nVars; j++ {
			lhs += r.coeffs[j] * x[j]
		}
		if r.isEq && math.Abs(lhs-r.rhs) > 1e-4 {
			return 0, nil, false
		}
		if !r.isEq && lhs > r.rhs+1e-4 {
			return 0, nil, false
		}
	}
	_ = sort.Ints
	return val, x, true
}

func runPrimalSimplex(tab [][]float64, basis []int, m, totalCols, activeCols int) {
	for iter := 0; iter < 600; iter++ {
		// Bland's rule: pick smallest index column with negative reduced cost tab[m][col] < -1e-8
		enterCol := -1
		for col := 0; col < activeCols; col++ {
			if tab[m][col] < -1e-8 {
				enterCol = col
				break
			}
		}
		if enterCol < 0 {
			break
		}

		leaveRow := -1
		bestRatio := math.Inf(1)
		for i := 0; i < m; i++ {
			a := tab[i][enterCol]
			if a > 1e-8 {
				ratio := math.Max(0, tab[i][totalCols]) / a
				if ratio < bestRatio-1e-11 || (math.Abs(ratio-bestRatio) <= 1e-11 && (leaveRow < 0 || basis[i] < basis[leaveRow])) {
					bestRatio = ratio
					leaveRow = i
				}
			}
		}
		if leaveRow < 0 {
			break
		}
		pivotTableau(tab, basis, m, totalCols, leaveRow, enterCol)
	}
}

func pivotTableau(tab [][]float64, basis []int, m, totalCols, pRow, pCol int) {
	piv := tab[pRow][pCol]
	invPiv := 1.0 / piv
	for col := 0; col <= totalCols; col++ {
		tab[pRow][col] *= invPiv
	}
	for i := 0; i <= m; i++ {
		if i == pRow {
			continue
		}
		factor := tab[i][pCol]
		if math.Abs(factor) > 1e-13 {
			for col := 0; col <= totalCols; col++ {
				tab[i][col] -= factor * tab[pRow][col]
			}
		}
	}
	basis[pRow] = pCol
}
