// Package astar implements Hart-Nilsson-Raphael A* best-first shortest-path
// failover synthesis f(n) = g(n) + h(n), exact reverse-Dijkstra admissibility
// auditing h(u) <= d*(u, t), monotone triangle-consistency verification
// h(u) <= w(u, v) + h(v), and frontier-pruning certification using only the Go stdlib.
package astar

import (
	"container/heap"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// AStarNodeHeuristic pairs a backbone node with its estimated lower-bound latency h(u) to target.
type AStarNodeHeuristic struct {
	NodeName    string  `json:"node_name"`
	HeuristicMS float64 `json:"heuristic_ms"`
}

// AStarDirectedEdge models a directed failover link (u -> v) with positive latency w(u, v) > 0.
type AStarDirectedEdge struct {
	FromNode string  `json:"from_node"`
	ToNode   string  `json:"to_node"`
	WeightMS float64 `json:"weight_ms"`
}

// AStarSpec configures an A* failover path planning and heuristic consistency audit.
type AStarSpec struct {
	PlannerName        string               `json:"planner_name"`
	Preset             string               `json:"preset"`
	SourceNode         string               `json:"source_node"`
	TargetNode         string               `json:"target_node"`
	Nodes              []AStarNodeHeuristic `json:"nodes"`
	Edges              []AStarDirectedEdge  `json:"edges"`
	SLALatencyBudgetMS float64              `json:"sla_latency_budget_ms"`
	WarnLatencyRatio   float64              `json:"warn_latency_ratio"`
}

// AStarNodeAuditItem summarizes one node's settled g(u), h(u), f(u), and exact d*(u, t).
type AStarNodeAuditItem struct {
	NodeName         string  `json:"node_name"`
	GScoreMS         float64 `json:"g_score_ms"`
	HeuristicMS      float64 `json:"heuristic_ms"`
	FScoreMS         float64 `json:"f_score_ms"`
	ExactToTargetMS  float64 `json:"exact_to_target_ms"`
	ExpandedByAStar  bool    `json:"expanded_by_astar"`
	OnSelectedPath   bool    `json:"on_selected_path"`
	ClampedFBarPct   int     `json:"clamped_f_bar_pct"`
}

// AStarReport holds the synthesized failover path, consistency/admissibility proofs, and pruning metrics.
type AStarReport struct {
	ProofID                        string               `json:"proof_id"`
	PlannerName                    string               `json:"planner_name"`
	Preset                         string               `json:"preset"`
	NodesCount                     int                  `json:"nodes_count"`
	EdgesCount                     int                  `json:"edges_count"`
	AStarNodesExpanded             int                  `json:"astar_nodes_expanded"`
	DijkstraNodesExpanded          int                  `json:"dijkstra_nodes_expanded"`
	NodesReopened                  int                  `json:"nodes_reopened"`
	FrontierPruningPct             float64              `json:"frontier_pruning_pct"`
	SelectedPathLatencyMS          float64              `json:"selected_path_latency_ms"`
	ExactShortestLatencyMS         float64              `json:"exact_shortest_latency_ms"`
	SuboptimalityGapMS             float64              `json:"suboptimality_gap_ms"`
	SLALatencyBudgetMS             float64              `json:"sla_latency_budget_ms"`
	MaxAdmissibilityOverestimateMS float64              `json:"max_admissibility_overestimate_ms"`
	MaxConsistencyViolationMS      float64              `json:"max_consistency_violation_ms"`
	BudgetUtilizationPct           float64              `json:"budget_utilization_pct"`
	ClampedBudgetRingPct           int                  `json:"clamped_budget_ring_pct"`
	SelectedFailoverPath           []string             `json:"selected_failover_path"`
	AdmissibilityVerified          bool                 `json:"admissibility_verified"`
	ConsistencyVerified            bool                 `json:"consistency_verified"`
	ZeroReopeningsVerified         bool                 `json:"zero_reopenings_verified"`
	AssuranceScorePct              int                  `json:"assurance_score_pct"`
	Diagnostic                     string               `json:"diagnostic"`
	NodeAudits                     []AStarNodeAuditItem `json:"node_audits"`
	Verdict                        string               `json:"verdict"`
	GateOptimal                    bool                 `json:"gate_optimal"`
	ProofDigestSHA256              string               `json:"proof_digest_sha256"`
}

// PresetAStarSpec returns one of three canonical multi-region A* failover presets.
func PresetAStarSpec(preset, plannerName string) AStarSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "astar-geodesic-failover-v45"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_astar_admissible_consistent"
	}

	switch p {
	case "degraded_shortcut_frontier_graze_warn":
		return AStarSpec{
			PlannerName:        name,
			Preset:             p,
			SourceNode:         "iad_src",
			TargetNode:         "nrt_target",
			SLALatencyBudgetMS: 55.0,
			WarnLatencyRatio:   0.84,
			Nodes: []AStarNodeHeuristic{
				{NodeName: "iad_src", HeuristicMS: 46.0},
				{NodeName: "bos_relay", HeuristicMS: 45.0},
				{NodeName: "ord_core", HeuristicMS: 37.5},
				{NodeName: "dfw_core", HeuristicMS: 39.0},
				{NodeName: "den_hub", HeuristicMS: 31.0},
				{NodeName: "sea_edge", HeuristicMS: 22.0},
				{NodeName: "sfo_edge", HeuristicMS: 18.0},
				{NodeName: "nrt_target", HeuristicMS: 0.0},
			},
			Edges: []AStarDirectedEdge{
				{FromNode: "iad_src", ToNode: "ord_core", WeightMS: 9.5},
				{FromNode: "iad_src", ToNode: "bos_relay", WeightMS: 6.0},
				{FromNode: "iad_src", ToNode: "dfw_core", WeightMS: 11.5},
				{FromNode: "bos_relay", ToNode: "ord_core", WeightMS: 12.0},
				{FromNode: "ord_core", ToNode: "sea_edge", WeightMS: 18.0},
				{FromNode: "ord_core", ToNode: "sfo_edge", WeightMS: 20.5},
				{FromNode: "ord_core", ToNode: "den_hub", WeightMS: 11.0},
				{FromNode: "dfw_core", ToNode: "den_hub", WeightMS: 10.5},
				{FromNode: "den_hub", ToNode: "sfo_edge", WeightMS: 14.0},
				{FromNode: "sea_edge", ToNode: "nrt_target", WeightMS: 24.0},
				{FromNode: "sfo_edge", ToNode: "nrt_target", WeightMS: 19.5},
			},
		}

	case "inconsistent_overestimated_heuristic_breach":
		// Corrupted stale RTT estimate inflates h(ord_core)=58.0ms > d*(ord_core, nrt)=32.5ms,
		// breaking admissibility & consistency and steering single-pass A* onto a 58.5ms detour.
		return AStarSpec{
			PlannerName:        name,
			Preset:             p,
			SourceNode:         "iad_src",
			TargetNode:         "nrt_target",
			SLALatencyBudgetMS: 55.0,
			WarnLatencyRatio:   0.84,
			Nodes: []AStarNodeHeuristic{
				{NodeName: "iad_src", HeuristicMS: 39.5},
				{NodeName: "bos_relay", HeuristicMS: 39.0},
				{NodeName: "ord_core", HeuristicMS: 58.0},
				{NodeName: "dfw_core", HeuristicMS: 34.0},
				{NodeName: "den_hub", HeuristicMS: 28.0},
				{NodeName: "sea_edge", HeuristicMS: 13.5},
				{NodeName: "sfo_edge", HeuristicMS: 15.0},
				{NodeName: "nrt_target", HeuristicMS: 0.0},
			},
			Edges: []AStarDirectedEdge{
				{FromNode: "iad_src", ToNode: "ord_core", WeightMS: 9.5},
				{FromNode: "iad_src", ToNode: "bos_relay", WeightMS: 6.0},
				{FromNode: "iad_src", ToNode: "dfw_core", WeightMS: 14.5},
				{FromNode: "bos_relay", ToNode: "ord_core", WeightMS: 12.0},
				{FromNode: "ord_core", ToNode: "sea_edge", WeightMS: 18.0},
				{FromNode: "ord_core", ToNode: "den_hub", WeightMS: 11.0},
				{FromNode: "dfw_core", ToNode: "den_hub", WeightMS: 13.5},
				{FromNode: "den_hub", ToNode: "sfo_edge", WeightMS: 14.0},
				{FromNode: "sea_edge", ToNode: "nrt_target", WeightMS: 14.5},
				{FromNode: "sfo_edge", ToNode: "nrt_target", WeightMS: 16.5},
			},
		}

	default:
		return AStarSpec{
			PlannerName:        name,
			Preset:             "certified_astar_admissible_consistent",
			SourceNode:         "iad_src",
			TargetNode:         "nrt_target",
			SLALatencyBudgetMS: 55.0,
			WarnLatencyRatio:   0.84,
			Nodes: []AStarNodeHeuristic{
				{NodeName: "iad_src", HeuristicMS: 39.5},
				{NodeName: "bos_relay", HeuristicMS: 39.0},
				{NodeName: "ord_core", HeuristicMS: 30.5},
				{NodeName: "dfw_core", HeuristicMS: 34.0},
				{NodeName: "den_hub", HeuristicMS: 28.0},
				{NodeName: "sea_edge", HeuristicMS: 13.5},
				{NodeName: "sfo_edge", HeuristicMS: 15.0},
				{NodeName: "nrt_target", HeuristicMS: 0.0},
			},
			Edges: []AStarDirectedEdge{
				{FromNode: "iad_src", ToNode: "ord_core", WeightMS: 9.5},
				{FromNode: "iad_src", ToNode: "bos_relay", WeightMS: 6.0},
				{FromNode: "iad_src", ToNode: "dfw_core", WeightMS: 11.5},
				{FromNode: "bos_relay", ToNode: "ord_core", WeightMS: 12.0},
				{FromNode: "ord_core", ToNode: "sea_edge", WeightMS: 18.0},
				{FromNode: "ord_core", ToNode: "den_hub", WeightMS: 11.0},
				{FromNode: "dfw_core", ToNode: "den_hub", WeightMS: 10.5},
				{FromNode: "den_hub", ToNode: "sfo_edge", WeightMS: 14.0},
				{FromNode: "sea_edge", ToNode: "nrt_target", WeightMS: 14.5},
				{FromNode: "sfo_edge", ToNode: "nrt_target", WeightMS: 16.5},
			},
		}
	}
}

type pqItem struct {
	node int
	f    float64
	g    float64
}

type minPQ []pqItem

func (h minPQ) Len() int { return len(h) }
func (h minPQ) Less(i, j int) bool {
	if math.Abs(h[i].f-h[j].f) > 1e-12 {
		return h[i].f < h[j].f
	}
	if math.Abs(h[i].g-h[j].g) > 1e-12 {
		return h[i].g < h[j].g
	}
	return h[i].node < h[j].node
}
func (h minPQ) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *minPQ) Push(x any)         { *h = append(*h, x.(pqItem)) }
func (h *minPQ) Pop() any           { old := *h; n := len(old); it := old[n-1]; *h = old[:n-1]; return it }

// PlanAStarFailover executes A* search alongside reverse-Dijkstra admissibility & consistency audits.
func PlanAStarFailover(spec AStarSpec) (*AStarReport, error) {
	v := len(spec.Nodes)
	if v < 2 {
		return nil, errors.New("astar: at least 2 nodes required")
	}
	if len(spec.Edges) == 0 {
		return nil, errors.New("astar: at least 1 directed edge required")
	}
	budget := spec.SLALatencyBudgetMS
	if budget <= 0 {
		budget = 55.0
	}
	warnRatio := spec.WarnLatencyRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.84
	}

	idxOf := make(map[string]int, v)
	hVec := make([]float64, v)
	for i, nd := range spec.Nodes {
		nm := strings.TrimSpace(nd.NodeName)
		if nm == "" {
			return nil, fmt.Errorf("astar: empty node name at %d", i)
		}
		if _, dup := idxOf[nm]; dup {
			return nil, fmt.Errorf("astar: duplicate node %q", nm)
		}
		if nd.HeuristicMS < 0 || math.IsNaN(nd.HeuristicMS) || math.IsInf(nd.HeuristicMS, 0) {
			return nil, fmt.Errorf("astar: heuristic at %q must be >= 0 and finite", nm)
		}
		idxOf[nm] = i
		hVec[i] = nd.HeuristicMS
	}

	srcIdx, okS := idxOf[strings.TrimSpace(spec.SourceNode)]
	dstIdx, okT := idxOf[strings.TrimSpace(spec.TargetNode)]
	if !okS || !okT {
		return nil, errors.New("astar: source_node and target_node must exist in nodes")
	}

	type edge struct {
		to int
		w  float64
	}
	adj := make([][]edge, v)
	revAdj := make([][]edge, v)
	maxConsViol := 0.0

	for _, e := range spec.Edges {
		u, okU := idxOf[strings.TrimSpace(e.FromNode)]
		wIdx, okV := idxOf[strings.TrimSpace(e.ToNode)]
		if !okU || !okV {
			return nil, fmt.Errorf("astar: unknown endpoint in (%q -> %q)", e.FromNode, e.ToNode)
		}
		if e.WeightMS <= 0 || math.IsNaN(e.WeightMS) || math.IsInf(e.WeightMS, 0) {
			return nil, errors.New("astar: edge weights must be > 0 and finite")
		}
		adj[u] = append(adj[u], edge{to: wIdx, w: e.WeightMS})
		revAdj[wIdx] = append(revAdj[wIdx], edge{to: u, w: e.WeightMS})

		viol := hVec[u] - (e.WeightMS + hVec[wIdx])
		if viol > maxConsViol {
			maxConsViol = viol
		}
	}

	inf := 1e15
	// 1. Reverse Dijkstra from target to compute exact d*(u, t) for all u
	exactToDst := make([]float64, v)
	for i := range exactToDst {
		exactToDst[i] = inf
	}
	exactToDst[dstIdx] = 0
	revPQ := &minPQ{{node: dstIdx, f: 0, g: 0}}
	heap.Init(revPQ)
	for revPQ.Len() > 0 {
		cur := heap.Pop(revPQ).(pqItem)
		if cur.g > exactToDst[cur.node]+1e-12 {
			continue
		}
		for _, nb := range revAdj[cur.node] {
			cand := cur.g + nb.w
			if cand < exactToDst[nb.to]-1e-12 {
				exactToDst[nb.to] = cand
				heap.Push(revPQ, pqItem{node: nb.to, f: cand, g: cand})
			}
		}
	}

	// 2. Forward Dijkstra from source (h = 0) to measure unpruned baseline expansions
	dijkDist := make([]float64, v)
	for i := range dijkDist {
		dijkDist[i] = inf
	}
	dijkDist[srcIdx] = 0
	dijkClosed := make([]bool, v)
	dijkExpansions := 0
	dijkPQ := &minPQ{{node: srcIdx, f: 0, g: 0}}
	heap.Init(dijkPQ)
	for dijkPQ.Len() > 0 {
		cur := heap.Pop(dijkPQ).(pqItem)
		if dijkClosed[cur.node] {
			continue
		}
		dijkClosed[cur.node] = true
		dijkExpansions++
		if cur.node == dstIdx {
			break
		}
		for _, nb := range adj[cur.node] {
			cand := cur.g + nb.w
			if cand < dijkDist[nb.to]-1e-12 {
				dijkDist[nb.to] = cand
				heap.Push(dijkPQ, pqItem{node: nb.to, f: cand, g: cand})
			}
		}
	}

	maxAdmOver := 0.0
	if hVec[dstIdx] > maxAdmOver {
		maxAdmOver = hVec[dstIdx]
	}
	for i := 0; i < v; i++ {
		if exactToDst[i] < inf*0.5 {
			over := hVec[i] - exactToDst[i]
			if over > maxAdmOver {
				maxAdmOver = over
			}
		}
	}
	admissibleOK := maxAdmOver <= 1e-8 && hVec[dstIdx] <= 1e-8
	consistentOK := admissibleOK && maxConsViol <= 1e-8

	// 3. A* Search stopping at first target settlement
	gScore := make([]float64, v)
	pred := make([]int, v)
	for i := range gScore {
		gScore[i] = inf
		pred[i] = -1
	}
	gScore[srcIdx] = 0
	closed := make([]bool, v)
	expandedEver := make([]bool, v)
	astarExpansions := 0
	reopened := 0

	openPQ := &minPQ{{node: srcIdx, f: hVec[srcIdx], g: 0}}
	heap.Init(openPQ)
	for openPQ.Len() > 0 {
		cur := heap.Pop(openPQ).(pqItem)
		if cur.g > gScore[cur.node]+1e-12 {
			continue
		}
		if closed[cur.node] {
			continue
		}
		closed[cur.node] = true
		expandedEver[cur.node] = true
		astarExpansions++
		if cur.node == dstIdx {
			break
		}
		for _, nb := range adj[cur.node] {
			candG := cur.g + nb.w
			if candG < gScore[nb.to]-1e-12 {
				if closed[nb.to] {
					reopened++
					closed[nb.to] = false
				}
				gScore[nb.to] = candG
				pred[nb.to] = cur.node
				heap.Push(openPQ, pqItem{node: nb.to, f: candG + hVec[nb.to], g: candG})
			}
		}
	}

	reachable := gScore[dstIdx] < inf*0.5 && exactToDst[srcIdx] < inf*0.5
	selCost := gScore[dstIdx]
	exactCost := exactToDst[srcIdx]
	if !reachable {
		selCost = budget * 1.5
		exactCost = budget * 1.5
	}
	suboptGap := math.Max(0, selCost-exactCost)

	onPath := make([]bool, v)
	var path []string
	if reachable {
		cur := dstIdx
		for steps := 0; steps <= v && cur >= 0; steps++ {
			onPath[cur] = true
			path = append(path, spec.Nodes[cur].NodeName)
			if cur == srcIdx {
				break
			}
			cur = pred[cur]
		}
		for l, r := 0, len(path)-1; l < r; l, r = l+1, r-1 {
			path[l], path[r] = path[r], path[l]
		}
	}

	pruningPct := 0.0
	if dijkExpansions > 0 && astarExpansions <= dijkExpansions {
		pruningPct = 100.0 * float64(dijkExpansions-astarExpansions) / float64(dijkExpansions)
	}

	audits := make([]AStarNodeAuditItem, v)
	for i := 0; i < v; i++ {
		gs := gScore[i]
		if gs >= inf*0.5 {
			gs = 0
		}
		ex := exactToDst[i]
		if ex >= inf*0.5 {
			ex = 0
		}
		fs := gs + hVec[i]
		barPct := clampInt(int(math.Round(100.0*fs/budget)), 6, 100)
		audits[i] = AStarNodeAuditItem{
			NodeName:        spec.Nodes[i].NodeName,
			GScoreMS:        roundTo(gs, 3),
			HeuristicMS:     roundTo(hVec[i], 3),
			FScoreMS:        roundTo(fs, 3),
			ExactToTargetMS: roundTo(ex, 3),
			ExpandedByAStar: expandedEver[i],
			OnSelectedPath:  onPath[i],
			ClampedFBarPct:  barPct,
		}
	}

	utilPct := 100.0 * selCost / budget
	if !reachable || !admissibleOK || !consistentOK {
		if utilPct < 100.0 && (!admissibleOK || !consistentOK) {
			utilPct = math.Max(utilPct, 100.0)
		}
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !reachable || !admissibleOK || !consistentOK || suboptGap > 1e-6 || selCost > budget:
		verdict = "VIOLATED_INCONSISTENT_HEURISTIC_OR_SLA"
		gateOK = false
		score = 16
		diag = fmt.Sprintf("A* heuristic/SLA audit failed: overest=%.2fms, cons_viol=%.2fms, path=%.1fms (exact=%.1fms, budget=%.1fms).",
			maxAdmOver, maxConsViol, selCost, exactCost, budget)
	case selCost >= warnRatio*budget:
		verdict = "WARN_ASTAR_FRONTIER_NEAR_BUDGET"
		gateOK = true
		score = 80
		diag = fmt.Sprintf("A* heuristic admissible & consistent (0 reopenings), but optimal failover path %.1fms (%s) grazes %.1fms SLA.",
			selCost, strings.Join(path, " -> "), budget)
	default:
		verdict = "CERTIFIED_ASTAR_ADMISSIBLE_OPTIMAL"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified A* optimal path %.1fms <= %.1fms (%s): expanded %d/%d nodes (%.0f%% pruned vs Dijkstra), 0 reopenings.",
			selCost, budget, strings.Join(path, " -> "), astarExpansions, dijkExpansions, pruningPct)
	}

	rep := &AStarReport{
		PlannerName:                    strings.TrimSpace(spec.PlannerName),
		Preset:                         strings.TrimSpace(spec.Preset),
		NodesCount:                     v,
		EdgesCount:                     len(spec.Edges),
		AStarNodesExpanded:             astarExpansions,
		DijkstraNodesExpanded:          dijkExpansions,
		NodesReopened:                  reopened,
		FrontierPruningPct:             roundTo(pruningPct, 2),
		SelectedPathLatencyMS:          roundTo(selCost, 3),
		ExactShortestLatencyMS:         roundTo(exactCost, 3),
		SuboptimalityGapMS:             roundTo(suboptGap, 4),
		SLALatencyBudgetMS:             roundTo(budget, 3),
		MaxAdmissibilityOverestimateMS: roundTo(maxAdmOver, 4),
		MaxConsistencyViolationMS:      roundTo(maxConsViol, 4),
		BudgetUtilizationPct:           roundTo(utilPct, 2),
		ClampedBudgetRingPct:           ringPct,
		SelectedFailoverPath:           path,
		AdmissibilityVerified:          admissibleOK,
		ConsistencyVerified:            consistentOK,
		ZeroReopeningsVerified:         reopened == 0,
		AssuranceScorePct:              score,
		Diagnostic:                     diag,
		NodeAudits:                     audits,
		Verdict:                        verdict,
		GateOptimal:                    gateOK,
	}
	if rep.PlannerName == "" {
		rep.PlannerName = "astar-geodesic-failover-v45"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "ast_" + rep.ProofDigestSHA256[:12]
	return rep, nil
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

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
