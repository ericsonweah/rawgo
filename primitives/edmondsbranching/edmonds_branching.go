// Package edmondsbranching implements the Chu-Liu (1965) / Edmonds (1967)
// recursive cycle-contraction and entry-arc expansion algorithm for Directed
// Minimum Spanning Arborescences (Optimum Branchings) rooted at a control-plane
// leader across asymmetric bare-metal host meshes.
package edmondsbranching

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// DirectedHostArc represents an asymmetric directed broadcast link U -> V with latency/cost CostMS.
type DirectedHostArc struct {
	ArcLabel string  `json:"arc_label"`
	FromHost string  `json:"from_host"`
	ToHost   string  `json:"to_host"`
	CostMS   float64 `json:"cost_ms"`
}

// EdmondsBranchingSpec defines a rooted asymmetric host digraph and arborescence cost cap.
type EdmondsBranchingSpec struct {
	MeshName          string            `json:"mesh_name"`
	Preset            string            `json:"preset,omitempty"`
	RootHost          string            `json:"root_host"`
	Hosts             []string          `json:"hosts"`
	Arcs              []DirectedHostArc `json:"arcs"`
	MaxTotalCostCapMS float64           `json:"max_total_cost_cap_ms"`
}

// ArborescenceHostItem captures one host's unique parent arc, root hop depth, and cost share.
type ArborescenceHostItem struct {
	HostName          string  `json:"host_name"`
	ParentHost        string  `json:"parent_host"`
	IncomingArcLabel  string  `json:"incoming_arc_label"`
	IncomingCostMS    float64 `json:"incoming_cost_ms"`
	HopDepthFromRoot  int     `json:"hop_depth_from_root"`
	BranchRole        string  `json:"branch_role"`
	ClampedCostPct    int     `json:"clamped_cost_pct"`
}

// EdmondsBranchingReport contains the machine-checkable Chu-Liu / Edmonds arborescence certificate.
type EdmondsBranchingReport struct {
	ProofID                   string                 `json:"proof_id"`
	MeshName                  string                 `json:"mesh_name"`
	Preset                    string                 `json:"preset"`
	RootHost                  string                 `json:"root_host"`
	HostsCount                int                    `json:"hosts_count"`
	CandidateArcsCount        int                    `json:"candidate_arcs_count"`
	SelectedArcsCount         int                    `json:"selected_arcs_count"`
	CycleContractionsCount    int                    `json:"cycle_contractions_count"`
	MaxBroadcastHopDepth      int                    `json:"max_broadcast_hop_depth"`
	TotalArborescenceCostMS   float64                `json:"total_arborescence_cost_ms"`
	GreedyNaiveLowerBoundMS   float64                `json:"greedy_naive_lower_bound_ms"`
	CyclePenaltyDeltaMS       float64                `json:"cycle_penalty_delta_ms"`
	MaxTotalCostCapMS         float64                `json:"max_total_cost_cap_ms"`
	CostUtilizationPct        float64                `json:"cost_utilization_pct"`
	ClampedCostRingPct        int                    `json:"clamped_cost_ring_pct"`
	SelectedArcLabels         []string               `json:"selected_arc_labels"`
	RootReachableAllVerified  bool                   `json:"root_reachable_all_verified"`
	ValidArborescenceVerified bool                   `json:"valid_arborescence_verified"`
	ExactOptimalityVerified   bool                   `json:"exact_optimality_verified"`
	AssuranceScorePct         int                    `json:"assurance_score_pct"`
	Diagnostic                string                 `json:"diagnostic"`
	HostItems                 []ArborescenceHostItem `json:"host_items"`
	Verdict                   string                 `json:"verdict"`
	GateEdmondsBranchingSafe  bool                   `json:"gate_edmonds_branching_safe"`
	ProofDigestSHA256         string                 `json:"proof_digest_sha256"`
}

// PresetEdmondsBranchingSpec returns deterministic 6-host asymmetric broadcast digraphs.
func PresetEdmondsBranchingSpec(preset, meshName string) EdmondsBranchingSpec {
	name := meshName
	if name == "" {
		name = "edmonds-arborescence-v53"
	}
	hosts := []string{
		"leader_iad_0",
		"replica_ewr_1",
		"replica_ord_2",
		"replica_dfw_3",
		"replica_sfo_4",
		"replica_fra_5",
	}

	switch preset {
	case "nested_cycle_contraction_near_cap_warn":
		// Two greedy incoming cycles ({1->2->3->1} at 3.0ms each, {4<->5} at 2.0ms each);
		// Chu-Liu/Edmonds contracts both and expands optimal arborescence of 22.5ms / 25.0ms (90.0% >= 85% warn).
		return EdmondsBranchingSpec{
			MeshName:          name,
			Preset:            preset,
			RootHost:          "leader_iad_0",
			Hosts:             hosts,
			MaxTotalCostCapMS: 25.0,
			Arcs: []DirectedHostArc{
				{ArcLabel: "iad_to_ewr", FromHost: "leader_iad_0", ToHost: "replica_ewr_1", CostMS: 8.5},
				{ArcLabel: "iad_to_ord", FromHost: "leader_iad_0", ToHost: "replica_ord_2", CostMS: 7.5},
				{ArcLabel: "iad_to_dfw", FromHost: "leader_iad_0", ToHost: "replica_dfw_3", CostMS: 9.5},
				{ArcLabel: "ewr_to_ord", FromHost: "replica_ewr_1", ToHost: "replica_ord_2", CostMS: 3.0},
				{ArcLabel: "ord_to_dfw", FromHost: "replica_ord_2", ToHost: "replica_dfw_3", CostMS: 3.0},
				{ArcLabel: "dfw_to_ewr", FromHost: "replica_dfw_3", ToHost: "replica_ewr_1", CostMS: 3.0},
				{ArcLabel: "dfw_to_sfo", FromHost: "replica_dfw_3", ToHost: "replica_sfo_4", CostMS: 7.0},
				{ArcLabel: "ewr_to_fra", FromHost: "replica_ewr_1", ToHost: "replica_fra_5", CostMS: 8.5},
				{ArcLabel: "sfo_to_fra", FromHost: "replica_sfo_4", ToHost: "replica_fra_5", CostMS: 2.0},
				{ArcLabel: "fra_to_sfo", FromHost: "replica_fra_5", ToHost: "replica_sfo_4", CostMS: 2.0},
			},
		}
	case "disconnected_quorum_or_cost_breach":
		// Transoceanic degraded asymmetric links force optimal arborescence to 34.0ms > 25.0ms cap (136.0% breach).
		return EdmondsBranchingSpec{
			MeshName:          name,
			Preset:            preset,
			RootHost:          "leader_iad_0",
			Hosts:             hosts,
			MaxTotalCostCapMS: 25.0,
			Arcs: []DirectedHostArc{
				{ArcLabel: "iad_to_ord", FromHost: "leader_iad_0", ToHost: "replica_ord_2", CostMS: 12.0},
				{ArcLabel: "iad_to_ewr", FromHost: "leader_iad_0", ToHost: "replica_ewr_1", CostMS: 15.0},
				{ArcLabel: "ewr_to_ord", FromHost: "replica_ewr_1", ToHost: "replica_ord_2", CostMS: 4.0},
				{ArcLabel: "ord_to_dfw", FromHost: "replica_ord_2", ToHost: "replica_dfw_3", CostMS: 5.0},
				{ArcLabel: "dfw_to_ewr", FromHost: "replica_dfw_3", ToHost: "replica_ewr_1", CostMS: 5.0},
				{ArcLabel: "dfw_to_sfo", FromHost: "replica_dfw_3", ToHost: "replica_sfo_4", CostMS: 7.0},
				{ArcLabel: "sfo_to_fra", FromHost: "replica_sfo_4", ToHost: "replica_fra_5", CostMS: 5.0},
				{ArcLabel: "fra_to_sfo", FromHost: "replica_fra_5", ToHost: "replica_sfo_4", CostMS: 3.0},
			},
		}
	default:
		if preset == "" {
			preset = "certified_edmonds_arborescence_cycle_contracted"
		}
		// Greedy incoming choices form directed cycle {1->2->3->1} (2.0ms each);
		// Chu-Liu/Edmonds contracts cycle, enters via iad_to_ord (5.0ms), and spans all 6 hosts at 16.0ms / 25.0ms (64.0%).
		return EdmondsBranchingSpec{
			MeshName:          name,
			Preset:            preset,
			RootHost:          "leader_iad_0",
			Hosts:             hosts,
			MaxTotalCostCapMS: 25.0,
			Arcs: []DirectedHostArc{
				{ArcLabel: "iad_to_ewr", FromHost: "leader_iad_0", ToHost: "replica_ewr_1", CostMS: 6.0},
				{ArcLabel: "iad_to_ord", FromHost: "leader_iad_0", ToHost: "replica_ord_2", CostMS: 5.0},
				{ArcLabel: "iad_to_dfw", FromHost: "leader_iad_0", ToHost: "replica_dfw_3", CostMS: 7.5},
				{ArcLabel: "ewr_to_ord", FromHost: "replica_ewr_1", ToHost: "replica_ord_2", CostMS: 2.0},
				{ArcLabel: "ord_to_dfw", FromHost: "replica_ord_2", ToHost: "replica_dfw_3", CostMS: 2.0},
				{ArcLabel: "dfw_to_ewr", FromHost: "replica_dfw_3", ToHost: "replica_ewr_1", CostMS: 2.0},
				{ArcLabel: "dfw_to_fra", FromHost: "replica_dfw_3", ToHost: "replica_fra_5", CostMS: 4.5},
				{ArcLabel: "fra_to_sfo", FromHost: "replica_fra_5", ToHost: "replica_sfo_4", CostMS: 2.5},
				{ArcLabel: "iad_to_sfo", FromHost: "leader_iad_0", ToHost: "replica_sfo_4", CostMS: 8.0},
				{ArcLabel: "ord_to_sfo", FromHost: "replica_ord_2", ToHost: "replica_sfo_4", CostMS: 6.5},
			},
		}
	}
}

type edmondsWorkEdge struct {
	u      int
	v      int
	w      float64
	subRef int // index into current level's edges slice
}

func solveChuLiuEdmonds(n, root int, edges []edmondsWorkEdge) ([]int, int) {
	const inf = 1e30
	minIn := make([]float64, n)
	pickIdx := make([]int, n)
	for v := 0; v < n; v++ {
		minIn[v] = inf
		pickIdx[v] = -1
	}
	for idx, e := range edges {
		if e.u == e.v || e.v == root {
			continue
		}
		if e.w < minIn[e.v]-1e-12 || (math.Abs(e.w-minIn[e.v]) <= 1e-12 && (pickIdx[e.v] == -1 || e.u < edges[pickIdx[e.v]].u)) {
			minIn[e.v] = e.w
			pickIdx[e.v] = idx
		}
	}

	vis := make([]int, n)
	comp := make([]int, n)
	for i := range vis {
		vis[i] = -1
		comp[i] = -1
	}
	numCycles := 0
	for i := 0; i < n; i++ {
		if i == root {
			continue
		}
		v := i
		for v != root && v != -1 && vis[v] == -1 && comp[v] == -1 {
			vis[v] = i
			if pickIdx[v] == -1 {
				v = -1
				break
			}
			v = edges[pickIdx[v]].u
		}
		if v != root && v != -1 && vis[v] == i && comp[v] == -1 {
			cid := numCycles
			numCycles++
			cur := v
			for {
				comp[cur] = cid
				cur = edges[pickIdx[cur]].u
				if cur == v {
					break
				}
			}
		}
	}

	if numCycles == 0 {
		out := make([]int, 0, n-1)
		for v := 0; v < n; v++ {
			if v != root && pickIdx[v] >= 0 {
				out = append(out, edges[pickIdx[v]].subRef)
			}
		}
		return out, 0
	}

	newN := numCycles
	for v := 0; v < n; v++ {
		if comp[v] == -1 {
			comp[v] = newN
			newN++
		}
	}
	newRoot := comp[root]

	subEdges := make([]edmondsWorkEdge, 0, len(edges))
	for idx, e := range edges {
		if e.u == e.v || e.v == root {
			continue
		}
		cu, cv := comp[e.u], comp[e.v]
		if cu != cv && cv != newRoot {
			subEdges = append(subEdges, edmondsWorkEdge{
				u:      cu,
				v:      cv,
				w:      e.w - minIn[e.v],
				subRef: idx,
			})
		}
	}

	subChosen, subContr := solveChuLiuEdmonds(newN, newRoot, subEdges)

	entryForCycle := make([]int, numCycles)
	for i := range entryForCycle {
		entryForCycle[i] = -1
	}
	chosenRefs := make([]int, 0, n-1)
	for _, levelEdgeIdx := range subChosen {
		origE := edges[levelEdgeIdx]
		chosenRefs = append(chosenRefs, origE.subRef)
		cv := comp[origE.v]
		if cv < numCycles {
			entryForCycle[cv] = origE.v
		}
	}
	for v := 0; v < n; v++ {
		c := comp[v]
		if c < numCycles && v != entryForCycle[c] && pickIdx[v] >= 0 {
			chosenRefs = append(chosenRefs, edges[pickIdx[v]].subRef)
		}
	}

	return chosenRefs, numCycles + subContr
}

func isArborescenceValid(n, root int, arcs []DirectedHostArc, idxOf map[string]int, chosen []int) (bool, []int) {
	if len(chosen) != n-1 {
		return false, nil
	}
	inDeg := make([]int, n)
	adj := make([][]int, n)
	for _, eid := range chosen {
		u := idxOf[arcs[eid].FromHost]
		v := idxOf[arcs[eid].ToHost]
		if u == v || v == root {
			return false, nil
		}
		inDeg[v]++
		if inDeg[v] > 1 {
			return false, nil
		}
		adj[u] = append(adj[u], v)
	}
	for v := 0; v < n; v++ {
		if v != root && inDeg[v] != 1 {
			return false, nil
		}
	}
	depth := make([]int, n)
	for i := range depth {
		depth[i] = -1
	}
	depth[root] = 0
	q := []int{root}
	reached := 1
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, nxt := range adj[u] {
			if depth[nxt] == -1 {
				depth[nxt] = depth[u] + 1
				reached++
				q = append(q, nxt)
			}
		}
	}
	return reached == n, depth
}

// CertifyEdmondsBranching executes Chu-Liu / Edmonds directed cycle-contraction
// and certifies minimum-cost directed broadcast arborescence optimality.
func CertifyEdmondsBranching(spec EdmondsBranchingSpec) (*EdmondsBranchingReport, error) {
	n := len(spec.Hosts)
	if n < 2 {
		return nil, errors.New("edmondsbranching: at least 2 hosts are required")
	}
	if spec.MaxTotalCostCapMS <= 0 {
		return nil, errors.New("edmondsbranching: max_total_cost_cap_ms must be positive")
	}
	idxOf := make(map[string]int, n)
	for i, h := range spec.Hosts {
		if h == "" {
			return nil, errors.New("edmondsbranching: empty host name")
		}
		if _, dup := idxOf[h]; dup {
			return nil, fmt.Errorf("edmondsbranching: duplicate host %q", h)
		}
		idxOf[h] = i
	}
	rootIdx, okRoot := idxOf[spec.RootHost]
	if !okRoot {
		return nil, fmt.Errorf("edmondsbranching: root_host %q not in hosts", spec.RootHost)
	}

	fullAdj := make([][]int, n)
	baseEdges := make([]edmondsWorkEdge, 0, len(spec.Arcs))
	for i, a := range spec.Arcs {
		u, okU := idxOf[a.FromHost]
		v, okV := idxOf[a.ToHost]
		if !okU || !okV {
			return nil, fmt.Errorf("edmondsbranching: unknown endpoint on arc %q", a.ArcLabel)
		}
		if math.IsNaN(a.CostMS) || math.IsInf(a.CostMS, 0) || a.CostMS < 0 {
			return nil, fmt.Errorf("edmondsbranching: invalid cost on arc %q", a.ArcLabel)
		}
		if u != v && v != rootIdx {
			fullAdj[u] = append(fullAdj[u], v)
			baseEdges = append(baseEdges, edmondsWorkEdge{u: u, v: v, w: a.CostMS, subRef: i})
		}
	}

	// Verify full graph reachability from root
	visR := make([]bool, n)
	visR[rootIdx] = true
	qR := []int{rootIdx}
	reachCnt := 1
	for len(qR) > 0 {
		u := qR[0]
		qR = qR[1:]
		for _, v := range fullAdj[u] {
			if !visR[v] {
				visR[v] = true
				reachCnt++
				qR = append(qR, v)
			}
		}
	}
	allReachable := reachCnt == n

	// Compute naive greedy incoming lower bound sum_{v != r} min_{u->v} w(u,v)
	greedyLB := 0.0
	for v := 0; v < n; v++ {
		if v == rootIdx {
			continue
		}
		best := math.Inf(1)
		for _, e := range baseEdges {
			if e.v == v && e.w < best {
				best = e.w
			}
		}
		if !math.IsInf(best, 1) {
			greedyLB += best
		}
	}

	var chosenOrig []int
	contractions := 0
	if allReachable {
		chosenOrig, contractions = solveChuLiuEdmonds(n, rootIdx, baseEdges)
	}

	validArb, hopDepths := isArborescenceValid(n, rootIdx, spec.Arcs, idxOf, chosenOrig)
	totCost := 0.0
	selectedLabels := make([]string, 0, len(chosenOrig))
	inArcForHost := make([]int, n)
	for i := range inArcForHost {
		inArcForHost[i] = -1
	}
	for _, eid := range chosenOrig {
		totCost += spec.Arcs[eid].CostMS
		selectedLabels = append(selectedLabels, spec.Arcs[eid].ArcLabel)
		v := idxOf[spec.Arcs[eid].ToHost]
		inArcForHost[v] = eid
	}

	// Exact brute-force cross-check across all valid (n-1)-arc arborescences when small
	optOK := validArb
	if allReachable && validArb && n <= 7 && len(spec.Arcs) <= 16 {
		m := len(spec.Arcs)
		bestBrute := math.Inf(1)
		comb := make([]int, 0, n-1)
		var dfsBrute func(start int, curCost float64)
		dfsBrute = func(start int, curCost float64) {
			if curCost >= bestBrute+1e-9 {
				return
			}
			rem := (n - 1) - len(comb)
			if rem == 0 {
				if ok, _ := isArborescenceValid(n, rootIdx, spec.Arcs, idxOf, comb); ok && curCost < bestBrute {
					bestBrute = curCost
				}
				return
			}
			for i := start; i <= m-rem; i++ {
				a := spec.Arcs[i]
				if a.FromHost == a.ToHost || a.ToHost == spec.RootHost {
					continue
				}
				comb = append(comb, i)
				dfsBrute(i+1, curCost+a.CostMS)
				comb = comb[:len(comb)-1]
			}
		}
		dfsBrute(0, 0.0)
		if math.Abs(totCost-bestBrute) > 1e-7 {
			optOK = false
		}
	}

	maxDepth := 0
	maxArcCost := 1e-9
	for _, eid := range chosenOrig {
		if spec.Arcs[eid].CostMS > maxArcCost {
			maxArcCost = spec.Arcs[eid].CostMS
		}
	}

	items := make([]ArborescenceHostItem, n)
	for i := 0; i < n; i++ {
		if i == rootIdx {
			items[i] = ArborescenceHostItem{
				HostName:         spec.Hosts[i],
				ParentHost:       "ROOT_LEADER",
				IncomingArcLabel: "root_origin",
				IncomingCostMS:   0,
				HopDepthFromRoot: 0,
				BranchRole:       "ARBORESCENCE_ROOT",
				ClampedCostPct:   10,
			}
			continue
		}
		d := 0
		if hopDepths != nil && hopDepths[i] > 0 {
			d = hopDepths[i]
			if d > maxDepth {
				maxDepth = d
			}
		}
		eid := inArcForHost[i]
		if eid < 0 {
			items[i] = ArborescenceHostItem{
				HostName:         spec.Hosts[i],
				ParentHost:       "UNREACHABLE",
				IncomingArcLabel: "none",
				IncomingCostMS:   0,
				HopDepthFromRoot: -1,
				BranchRole:       "ORPHAN_UNREACHABLE",
				ClampedCostPct:   100,
			}
			continue
		}
		arc := spec.Arcs[eid]
		role := "DIRECT_TREE_REPLICA"
		if contractions > 0 && d >= 2 {
			role = "EXPANDED_CYCLE_REPLICA"
		}
		items[i] = ArborescenceHostItem{
			HostName:         spec.Hosts[i],
			ParentHost:       arc.FromHost,
			IncomingArcLabel: arc.ArcLabel,
			IncomingCostMS:   arc.CostMS,
			HopDepthFromRoot: d,
			BranchRole:       role,
			ClampedCostPct:   max(8, min(100, int(math.Round((arc.CostMS/maxArcCost)*100.0)))),
		}
	}

	cyclePenalty := math.Max(0.0, totCost-greedyLB)
	utilPct := (totCost / spec.MaxTotalCostCapMS) * 100.0
	if !allReachable || !validArb {
		utilPct = 100.0
	}
	ringPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_EDMONDS_ARBORESCENCE_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Chu-Liu/Edmonds optimum branching certified: cost=%.2f/%.1fms (%.1f%%), contractions=%d, max_depth=%d, exact_opt=%v.",
		totCost, spec.MaxTotalCostCapMS, utilPct, contractions, maxDepth, optOK)

	if !allReachable || !validArb || !optOK || totCost > spec.MaxTotalCostCapMS {
		verdict = "VIOLATED_ARBORESCENCE_UNREACHABLE_OR_BUDGET_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Chu-Liu/Edmonds arborescence breach: reachable=%v, valid=%v, cost=%.2fms vs cap %.1fms (%.1f%%).",
			allReachable, validArb, totCost, spec.MaxTotalCostCapMS, utilPct)
	} else if utilPct >= 85.0 {
		verdict = "WARN_DEEP_CYCLE_CONTRACTION_NEAR_COST_CAP"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Chu-Liu/Edmonds arborescence valid near cost ceiling: cost=%.2f/%.1fms (%.1f%%), contractions=%d, cycle_delta=+%.2fms.",
			totCost, spec.MaxTotalCostCapMS, utilPct, contractions, cyclePenalty)
	}

	name := spec.MeshName
	if name == "" {
		name = "edmonds-arborescence"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("edmondsbranching|%s|%s|%s|%d|%d|%.4f|%.2f|%s",
		name, preset, spec.RootHost, n, contractions, totCost, utilPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &EdmondsBranchingReport{
		ProofID:                   "edb_" + digest[:12],
		MeshName:                  name,
		Preset:                    preset,
		RootHost:                  spec.RootHost,
		HostsCount:                n,
		CandidateArcsCount:        len(spec.Arcs),
		SelectedArcsCount:         len(chosenOrig),
		CycleContractionsCount:    contractions,
		MaxBroadcastHopDepth:      maxDepth,
		TotalArborescenceCostMS:   totCost,
		GreedyNaiveLowerBoundMS:   greedyLB,
		CyclePenaltyDeltaMS:       cyclePenalty,
		MaxTotalCostCapMS:         spec.MaxTotalCostCapMS,
		CostUtilizationPct:        utilPct,
		ClampedCostRingPct:        ringPct,
		SelectedArcLabels:         selectedLabels,
		RootReachableAllVerified:  allReachable,
		ValidArborescenceVerified: validArb,
		ExactOptimalityVerified:   optOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		HostItems:                 items,
		Verdict:                   verdict,
		GateEdmondsBranchingSafe:  gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
