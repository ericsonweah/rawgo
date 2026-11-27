// Package bellmanford implements Bellman-Ford-Moore shortest-path potential
// relaxation, exact closed negative-cycle witness extraction, and Karp's O(V E)
// minimum-mean-cycle dynamic programming for inter-AZ BGP routing loop and
// NTP clock-skew arbitrage detection.
package bellmanford

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// DriftEdge defines a directed latency-drift or routing-preference edge u -> v with signed weight (ms).
type DriftEdge struct {
	FromNode string  `json:"from_node"`
	ToNode   string  `json:"to_node"`
	WeightMS float64 `json:"weight_ms"`
}

// BellmanFordSpec configures a Bellman-Ford + Karp minimum-mean-cycle verification.
type BellmanFordSpec struct {
	MeshName            string      `json:"mesh_name"`
	Preset              string      `json:"preset"`
	Nodes               []string    `json:"nodes"`
	SourceNode          string      `json:"source_node"`
	TargetNode          string      `json:"target_node"`
	Edges               []DriftEdge `json:"edges"`
	SLALatencyBudgetMS  float64     `json:"sla_latency_budget_ms"`
	WarnMeanCycleMS     float64     `json:"warn_mean_cycle_ms"`
}

// NodePotentialItem summarizes the Bellman-Ford potential d(v) and predecessor on one node.
type NodePotentialItem struct {
	NodeName          string  `json:"node_name"`
	PotentialMS       float64 `json:"potential_ms"`
	RootedDistanceMS  float64 `json:"rooted_distance_ms"`
	PredecessorNode   string  `json:"predecessor_node"`
	InNegativeCycle   bool    `json:"in_negative_cycle"`
	ClampedDistBarPct int     `json:"clamped_dist_bar_pct"`
}

// BellmanFordReport certifies Gallai-Farkas potential feasibility, Karp minimum mean cycle,
// or an explicit negative-weight cycle witness.
type BellmanFordReport struct {
	ProofID                       string              `json:"proof_id"`
	MeshName                      string              `json:"mesh_name"`
	Preset                        string              `json:"preset"`
	NodesCount                    int                 `json:"nodes_count"`
	EdgesCount                    int                 `json:"edges_count"`
	RelaxationPasses              int                 `json:"relaxation_passes"`
	ShortestPathMS                float64             `json:"shortest_path_ms"`
	KarpMinMeanCycleMS            float64             `json:"karp_min_mean_cycle_ms"`
	MaxPotentialViolationMS       float64             `json:"max_potential_violation_ms"`
	NegativeCycleSumMS            float64             `json:"negative_cycle_sum_ms"`
	SLALatencyBudgetMS            float64             `json:"sla_latency_budget_ms"`
	BudgetUtilizationPct          float64             `json:"budget_utilization_pct"`
	ClampedBudgetRingPct          int                 `json:"clamped_budget_ring_pct"`
	ShortestPathNodes             []string            `json:"shortest_path_nodes"`
	NegativeCycleWitness          []string            `json:"negative_cycle_witness,omitempty"`
	NegativeCycleFreeVerified     bool                `json:"negative_cycle_free_verified"`
	DualPotentialFeasibleVerified bool                `json:"dual_potential_feasible_verified"`
	AssuranceScorePct             int                 `json:"assurance_score_pct"`
	Diagnostic                    string              `json:"diagnostic"`
	NodePotentials                []NodePotentialItem `json:"node_potentials"`
	Verdict                       string              `json:"verdict"`
	GateConsistent                bool                `json:"gate_consistent"`
	ProofDigestSHA256             string              `json:"proof_digest_sha256"`
}

// PresetBellmanFordSpec returns deterministic 6-node inter-AZ clock/BGP drift presets.
func PresetBellmanFordSpec(preset, meshName string) BellmanFordSpec {
	name := strings.TrimSpace(meshName)
	if name == "" {
		name = "bellmanford-bgp-clock-mesh-v43"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_bellmanford_potential_consistent"
	}

	nodes := []string{"iad_core", "ord_hub", "dfw_hub", "sfo_edge", "fra_edge", "nrt_commit"}

	switch p {
	case "near_zero_cycle_arbitrage_drift_warn":
		return BellmanFordSpec{
			MeshName:           name,
			Preset:             p,
			Nodes:              nodes,
			SourceNode:         "iad_core",
			TargetNode:         "nrt_commit",
			SLALatencyBudgetMS: 65.0,
			WarnMeanCycleMS:    1.50,
			Edges: []DriftEdge{
				{FromNode: "iad_core", ToNode: "ord_hub", WeightMS: 16.0},
				{FromNode: "iad_core", ToNode: "dfw_hub", WeightMS: 20.0},
				{FromNode: "ord_hub", ToNode: "dfw_hub", WeightMS: 3.0},
				{FromNode: "dfw_hub", ToNode: "sfo_edge", WeightMS: 4.5},
				{FromNode: "sfo_edge", ToNode: "ord_hub", WeightMS: -6.15}, // cycle ord->dfw->sfo->ord sum = +1.35ms, mean = +0.45ms/hop!
				{FromNode: "ord_hub", ToNode: "fra_edge", WeightMS: 22.0},
				{FromNode: "dfw_hub", ToNode: "fra_edge", WeightMS: 20.5},
				{FromNode: "sfo_edge", ToNode: "nrt_commit", WeightMS: 35.0},
				{FromNode: "fra_edge", ToNode: "nrt_commit", WeightMS: 26.0},
				{FromNode: "nrt_commit", ToNode: "fra_edge", WeightMS: 9.0},
			},
		}
	case "negative_bgp_oscillation_cycle_breach":
		return BellmanFordSpec{
			MeshName:           name,
			Preset:             p,
			Nodes:              nodes,
			SourceNode:         "iad_core",
			TargetNode:         "nrt_commit",
			SLALatencyBudgetMS: 65.0,
			WarnMeanCycleMS:    1.50,
			Edges: []DriftEdge{
				{FromNode: "iad_core", ToNode: "ord_hub", WeightMS: 12.0},
				{FromNode: "iad_core", ToNode: "dfw_hub", WeightMS: 15.0},
				{FromNode: "ord_hub", ToNode: "dfw_hub", WeightMS: 2.5},
				{FromNode: "dfw_hub", ToNode: "sfo_edge", WeightMS: 3.0},
				{FromNode: "sfo_edge", ToNode: "ord_hub", WeightMS: -12.0}, // negative cycle sum = -6.5ms!
				{FromNode: "ord_hub", ToNode: "fra_edge", WeightMS: 18.0},
				{FromNode: "sfo_edge", ToNode: "nrt_commit", WeightMS: 24.0},
				{FromNode: "fra_edge", ToNode: "nrt_commit", WeightMS: 22.0},
			},
		}
	default:
		return BellmanFordSpec{
			MeshName:           name,
			Preset:             "certified_bellmanford_potential_consistent",
			Nodes:              nodes,
			SourceNode:         "iad_core",
			TargetNode:         "nrt_commit",
			SLALatencyBudgetMS: 65.0,
			WarnMeanCycleMS:    1.50,
			Edges: []DriftEdge{
				{FromNode: "iad_core", ToNode: "ord_hub", WeightMS: 11.0},
				{FromNode: "iad_core", ToNode: "dfw_hub", WeightMS: 14.5},
				{FromNode: "ord_hub", ToNode: "dfw_hub", WeightMS: 4.0},
				{FromNode: "dfw_hub", ToNode: "sfo_edge", WeightMS: 9.5},
				{FromNode: "sfo_edge", ToNode: "ord_hub", WeightMS: -2.5}, // valid NTP offset compensation, cycle sum = +11.0ms (mean +3.67ms)!
				{FromNode: "ord_hub", ToNode: "fra_edge", WeightMS: 15.0},
				{FromNode: "dfw_hub", ToNode: "fra_edge", WeightMS: 13.5},
				{FromNode: "sfo_edge", ToNode: "nrt_commit", WeightMS: 14.0},
				{FromNode: "fra_edge", ToNode: "nrt_commit", WeightMS: 16.5},
				{FromNode: "nrt_commit", ToNode: "fra_edge", WeightMS: 8.5},
			},
		}
	}
}

// computeKarpMinMeanCycle computes min_C (w(C) / |C|) in exact O(V E) DP.
func computeKarpMinMeanCycle(n int, uIdx, vIdx []int, w []float64) float64 {
	const inf = 1e18
	dp := make([][]float64, n+1)
	for k := 0; k <= n; k++ {
		dp[k] = make([]float64, n)
		if k > 0 {
			for v := 0; v < n; v++ {
				dp[k][v] = inf
			}
		}
	}
	for k := 1; k <= n; k++ {
		for e := range uIdx {
			u, v := uIdx[e], vIdx[e]
			if dp[k-1][u] < inf*0.5 {
				cand := dp[k-1][u] + w[e]
				if cand < dp[k][v] {
					dp[k][v] = cand
				}
			}
		}
	}

	minMean := math.Inf(1)
	for v := 0; v < n; v++ {
		if dp[n][v] >= inf*0.5 {
			continue
		}
		maxRatio := math.Inf(-1)
		validK := false
		for k := 0; k < n; k++ {
			if dp[k][v] < inf*0.5 {
				ratio := (dp[n][v] - dp[k][v]) / float64(n-k)
				if ratio > maxRatio {
					maxRatio = ratio
				}
				validK = true
			}
		}
		if validK && maxRatio < minMean {
			minMean = maxRatio
		}
	}
	if math.IsInf(minMean, 1) {
		return 999.0 // Acyclic graph: no directed cycles exist
	}
	return minMean
}

// DetectBellmanFordNegativeCycle executes Bellman-Ford potential relaxation + Karp min-mean-cycle analysis.
func DetectBellmanFordNegativeCycle(spec BellmanFordSpec) (*BellmanFordReport, error) {
	n := len(spec.Nodes)
	m := len(spec.Edges)
	if n < 2 || m == 0 {
		return nil, errors.New("bellmanford: at least two nodes and one directed edge are required")
	}
	if spec.SLALatencyBudgetMS <= 0 {
		return nil, errors.New("bellmanford: SLA latency budget must be positive")
	}
	nodeMap := make(map[string]int, n)
	for i, nd := range spec.Nodes {
		clean := strings.TrimSpace(nd)
		if clean == "" {
			return nil, errors.New("bellmanford: empty node name")
		}
		nodeMap[clean] = i
	}
	src, okS := nodeMap[strings.TrimSpace(spec.SourceNode)]
	dst, okD := nodeMap[strings.TrimSpace(spec.TargetNode)]
	if !okS || !okD {
		return nil, errors.New("bellmanford: unknown source or target node")
	}

	uIdx := make([]int, m)
	vIdx := make([]int, m)
	w := make([]float64, m)
	edgeWeightLookup := make(map[[2]int]float64, m)
	for i, ed := range spec.Edges {
		u, okU := nodeMap[strings.TrimSpace(ed.FromNode)]
		v, okV := nodeMap[strings.TrimSpace(ed.ToNode)]
		if !okU || !okV || math.IsNaN(ed.WeightMS) {
			return nil, fmt.Errorf("bellmanford: invalid edge %s->%s", ed.FromNode, ed.ToNode)
		}
		uIdx[i] = u
		vIdx[i] = v
		w[i] = ed.WeightMS
		pair := [2]int{u, v}
		if prev, exists := edgeWeightLookup[pair]; !exists || ed.WeightMS < prev {
			edgeWeightLookup[pair] = ed.WeightMS
		}
	}

	// 1. All-nodes zero-initialized super-source Bellman-Ford for global Gallai potentials & negative-cycle witness.
	pot := make([]float64, n)
	parentPot := make([]int, n)
	for i := range parentPot {
		parentPot[i] = -1
	}

	const eps = 1e-11
	passes := 0
	cycleEntry := -1
	for pass := 1; pass <= n; pass++ {
		passes = pass
		changed := false
		cycleEntry = -1
		for e := 0; e < m; e++ {
			u, v := uIdx[e], vIdx[e]
			if pot[u]+w[e] < pot[v]-eps {
				pot[v] = pot[u] + w[e]
				parentPot[v] = u
				changed = true
				cycleEntry = v
			}
		}
		if !changed {
			break
		}
	}

	negCycleFree := cycleEntry == -1
	inNegCycle := make([]bool, n)
	var negWitness []string
	negSum := 0.0

	if !negCycleFree {
		cur := cycleEntry
		for i := 0; i < n; i++ {
			cur = parentPot[cur]
		}
		// Trace closed cycle cur -> ... -> cur in forward edge direction.
		var revNodes []int
		v := cur
		for {
			revNodes = append(revNodes, v)
			v = parentPot[v]
			if v == cur || len(revNodes) > n+1 {
				revNodes = append(revNodes, cur)
				break
			}
		}
		slices.Reverse(revNodes)
		for i := 0; i < len(revNodes); i++ {
			nd := revNodes[i]
			negWitness = append(negWitness, spec.Nodes[nd])
			inNegCycle[nd] = true
			if i+1 < len(revNodes) {
				negSum += edgeWeightLookup[[2]int{revNodes[i], revNodes[i+1]}]
			}
		}
	}

	maxPotViol := 0.0
	for e := 0; e < m; e++ {
		viol := pot[vIdx[e]] - pot[uIdx[e]] - w[e]
		if viol > maxPotViol {
			maxPotViol = viol
		}
	}
	dualFeasibleOK := negCycleFree && maxPotViol <= 1e-8

	// 2. Rooted shortest-path Bellman-Ford from SourceNode (V-1 passes).
	const inf = 1e18
	dist := make([]float64, n)
	parentDist := make([]int, n)
	for i := 0; i < n; i++ {
		dist[i] = inf
		parentDist[i] = -1
	}
	dist[src] = 0
	for pass := 1; pass <= n-1; pass++ {
		changed := false
		for e := 0; e < m; e++ {
			u, v := uIdx[e], vIdx[e]
			if dist[u] < inf*0.5 && dist[u]+w[e] < dist[v]-eps {
				dist[v] = dist[u] + w[e]
				parentDist[v] = u
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	shortestMS := dist[dst]
	if shortestMS >= inf*0.5 {
		shortestMS = spec.SLALatencyBudgetMS * 2.0
	}
	var spNodes []string
	if negCycleFree && dist[dst] < inf*0.5 {
		for cur := dst; cur != -1 && len(spNodes) <= n; cur = parentDist[cur] {
			spNodes = append(spNodes, spec.Nodes[cur])
			if cur == src {
				break
			}
		}
		slices.Reverse(spNodes)
	}

	karpMean := computeKarpMinMeanCycle(n, uIdx, vIdx, w)
	warnFloor := spec.WarnMeanCycleMS
	if warnFloor <= 0 {
		warnFloor = 1.50
	}

	potItems := make([]NodePotentialItem, n)
	for i, nd := range spec.Nodes {
		pred := "root"
		if parentDist[i] >= 0 {
			pred = spec.Nodes[parentDist[i]]
		}
		dVal := dist[i]
		if dVal >= inf*0.5 {
			dVal = 0
		}
		barPct := clampInt(int(math.Round((math.Max(0, dVal)/spec.SLALatencyBudgetMS)*100.0)), 0, 100)
		potItems[i] = NodePotentialItem{
			NodeName:          nd,
			PotentialMS:       round4(pot[i]),
			RootedDistanceMS:  round4(dVal),
			PredecessorNode:   pred,
			InNegativeCycle:   inNegCycle[i],
			ClampedDistBarPct: barPct,
		}
	}

	utilPct := (math.Max(0, shortestMS) / spec.SLALatencyBudgetMS) * 100.0
	if !negCycleFree {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	verdict := "CERTIFIED_BELLMAN_FORD_POTENTIAL_CONSISTENT"
	gateConsistent := true
	score := 99
	diag := fmt.Sprintf("Gallai-Farkas potentials certified in %d passes: shortest path %.1fms / %.1fms SLA, Karp min-mean-cycle +%.2fms/hop.",
		passes, shortestMS, spec.SLALatencyBudgetMS, karpMean)

	if !negCycleFree || !dualFeasibleOK || shortestMS > spec.SLALatencyBudgetMS+1e-6 {
		verdict = "VIOLATED_NEGATIVE_CYCLE_WITNESS_FOUND"
		gateConsistent = false
		score = 16
		diag = fmt.Sprintf("Negative-weight cycle witness [%s] (sum=%.2fms, Karp mean=%.2fms/hop) refutes consistent routing/clock potentials.",
			strings.Join(negWitness, " -> "), negSum, karpMean)
	} else if karpMean <= warnFloor || utilPct >= 85.0 {
		verdict = "WARN_CYCLE_SLACK_NEAR_ARBITRAGE"
		gateConsistent = true
		score = 82
		diag = fmt.Sprintf("No negative cycle, but Karp min-mean-cycle +%.2fms/hop <= +%.2fms floor (shortest path %.1fms / %.1fms SLA).",
			karpMean, warnFloor, shortestMS, spec.SLALatencyBudgetMS)
	}

	mname := strings.TrimSpace(spec.MeshName)
	if mname == "" {
		mname = "bellmanford-bgp-clock-mesh-v43"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("bellmanford|%s|%s|%.4f|%.4f|%.4f|%s|%s",
		mname, preset, shortestMS, karpMean, negSum, strings.Join(negWitness, "->"), verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &BellmanFordReport{
		ProofID:                       "bmf_" + digestHex[:12],
		MeshName:                      mname,
		Preset:                        preset,
		NodesCount:                    n,
		EdgesCount:                    m,
		RelaxationPasses:              passes,
		ShortestPathMS:                round4(shortestMS),
		KarpMinMeanCycleMS:            round4(karpMean),
		MaxPotentialViolationMS:       maxPotViol,
		NegativeCycleSumMS:            round4(negSum),
		SLALatencyBudgetMS:            round4(spec.SLALatencyBudgetMS),
		BudgetUtilizationPct:          round4(utilPct),
		ClampedBudgetRingPct:          ringPct,
		ShortestPathNodes:             spNodes,
		NegativeCycleWitness:          negWitness,
		NegativeCycleFreeVerified:     negCycleFree,
		DualPotentialFeasibleVerified: dualFeasibleOK,
		AssuranceScorePct:             score,
		Diagnostic:                    diag,
		NodePotentials:                potItems,
		Verdict:                       verdict,
		GateConsistent:                gateConsistent,
		ProofDigestSHA256:             digestHex,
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
