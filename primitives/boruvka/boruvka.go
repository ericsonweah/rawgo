// Package boruvka implements Boruvka-Sollin O(E log V) parallel component-hook
// minimum-spanning broadcast forest synthesis, fundamental red-blue cut
// optimality verification, cycle-property duality checking, and N-1 bridge
// reconnection slack analysis using only the Go standard library.
package boruvka

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// UndirectedFabricLink models a candidate bare-metal PXE/RDMA control link.
type UndirectedFabricLink struct {
	EndpointU     string  `json:"endpoint_u"`
	EndpointV     string  `json:"endpoint_v"`
	CostMicros    float64 `json:"cost_micros"`
	BandwidthGbps float64 `json:"bandwidth_gbps"`
}

// BoruvkaSpec configures a Boruvka-Sollin parallel MST broadcast forest synthesis.
type BoruvkaSpec struct {
	ForestName       string                 `json:"forest_name"`
	Preset           string                 `json:"preset"`
	Hosts            []string               `json:"hosts"`
	CandidateLinks   []UndirectedFabricLink `json:"candidate_links"`
	CostBudgetMicros float64                `json:"cost_budget_micros"`
	WarnCostRatio    float64                `json:"warn_cost_ratio"`
}

// BoruvkaTreeEdgeItem describes one selected MST edge, its hook round, and its N-1 cut replacement margin.
type BoruvkaTreeEdgeItem struct {
	EdgeLabel             string  `json:"edge_label"`
	BoruvkaRound          int     `json:"boruvka_round"`
	CostMicros            float64 `json:"cost_micros"`
	BandwidthGbps         float64 `json:"bandwidth_gbps"`
	HasBackupChord        bool    `json:"has_backup_chord"`
	ReplacementCostMicros float64 `json:"replacement_cost_micros"`
	CutSlackMicros        float64 `json:"cut_slack_micros"`
	ClampedCostBarPct     int     `json:"clamped_cost_bar_pct"`
}

// BoruvkaReport holds the certified Boruvka MST forest and red-blue cut-optimality proofs.
type BoruvkaReport struct {
	ProofID                string                `json:"proof_id"`
	ForestName             string                `json:"forest_name"`
	Preset                 string                `json:"preset"`
	HostsCount             int                   `json:"hosts_count"`
	CandidateLinksCount    int                   `json:"candidate_links_count"`
	TreeEdgesCount         int                   `json:"tree_edges_count"`
	ConnectedComponents    int                   `json:"connected_components"`
	BoruvkaRounds          int                   `json:"boruvka_rounds"`
	BridgeEdgesCount       int                   `json:"bridge_edges_count"`
	TotalMSTCostMicros     float64               `json:"total_mst_cost_micros"`
	CostBudgetMicros       float64               `json:"cost_budget_micros"`
	BottleneckLinkGbps     float64               `json:"bottleneck_link_gbps"`
	WorstNMinus1CostMicros float64               `json:"worst_n_minus_1_cost_micros"`
	BudgetUtilizationPct   float64               `json:"budget_utilization_pct"`
	ClampedBudgetRingPct   int                   `json:"clamped_budget_ring_pct"`
	CutOptimalityVerified  bool                  `json:"cut_optimality_verified"`
	CyclePropertyVerified  bool                  `json:"cycle_property_verified"`
	NMinus1BiconnectedOK   bool                  `json:"n_minus_1_biconnected_ok"`
	AssuranceScorePct      int                   `json:"assurance_score_pct"`
	Diagnostic             string                `json:"diagnostic"`
	SelectedTreeEdges      []BoruvkaTreeEdgeItem `json:"selected_tree_edges"`
	Verdict                string                `json:"verdict"`
	GateBroadcastSafe      bool                  `json:"gate_broadcast_safe"`
	ProofDigestSHA256      string                `json:"proof_digest_sha256"`
}

// PresetBoruvkaSpec returns one of three canonical bare-metal broadcast fabric presets.
func PresetBoruvkaSpec(preset, forestName string) BoruvkaSpec {
	name := strings.TrimSpace(forestName)
	if name == "" {
		name = "boruvka-rdma-broadcast-v44"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_boruvka_mst_cut_optimal"
	}

	hosts := []string{
		"rack01_tor",
		"rack02_tor",
		"rack03_tor",
		"rack04_tor",
		"rack05_tor",
		"rack06_tor",
		"rack07_tor",
		"rack08_tor",
	}

	switch p {
	case "tight_bridge_reconnection_slack_warn":
		return BoruvkaSpec{
			ForestName:       name,
			Preset:           p,
			Hosts:            hosts,
			CostBudgetMicros: 120.0,
			WarnCostRatio:    0.82,
			CandidateLinks: []UndirectedFabricLink{
				{EndpointU: "rack01_tor", EndpointV: "rack02_tor", CostMicros: 12.0, BandwidthGbps: 100},
				{EndpointU: "rack02_tor", EndpointV: "rack03_tor", CostMicros: 14.0, BandwidthGbps: 100},
				{EndpointU: "rack03_tor", EndpointV: "rack04_tor", CostMicros: 15.0, BandwidthGbps: 100},
				{EndpointU: "rack04_tor", EndpointV: "rack05_tor", CostMicros: 16.0, BandwidthGbps: 100},
				{EndpointU: "rack05_tor", EndpointV: "rack06_tor", CostMicros: 15.0, BandwidthGbps: 100},
				{EndpointU: "rack06_tor", EndpointV: "rack07_tor", CostMicros: 14.0, BandwidthGbps: 100},
				// rack08_tor hangs off a single bridge link (no backup chord) and total MST = 104.0us > 98.4us warn floor
				{EndpointU: "rack07_tor", EndpointV: "rack08_tor", CostMicros: 18.0, BandwidthGbps: 40},
				{EndpointU: "rack01_tor", EndpointV: "rack04_tor", CostMicros: 24.0, BandwidthGbps: 100},
				{EndpointU: "rack03_tor", EndpointV: "rack07_tor", CostMicros: 26.0, BandwidthGbps: 100},
			},
		}

	case "disconnected_partition_spanning_breach":
		return BoruvkaSpec{
			ForestName:       name,
			Preset:           p,
			Hosts:            hosts,
			CostBudgetMicros: 120.0,
			WarnCostRatio:    0.82,
			CandidateLinks: []UndirectedFabricLink{
				// Island A: rack01..rack04
				{EndpointU: "rack01_tor", EndpointV: "rack02_tor", CostMicros: 9.0, BandwidthGbps: 100},
				{EndpointU: "rack02_tor", EndpointV: "rack03_tor", CostMicros: 10.0, BandwidthGbps: 100},
				{EndpointU: "rack03_tor", EndpointV: "rack04_tor", CostMicros: 11.0, BandwidthGbps: 100},
				{EndpointU: "rack04_tor", EndpointV: "rack01_tor", CostMicros: 14.0, BandwidthGbps: 100},
				// Island B: rack05..rack08 (zero cross-pod links -> 2 disconnected components)
				{EndpointU: "rack05_tor", EndpointV: "rack06_tor", CostMicros: 9.5, BandwidthGbps: 100},
				{EndpointU: "rack06_tor", EndpointV: "rack07_tor", CostMicros: 10.5, BandwidthGbps: 100},
				{EndpointU: "rack07_tor", EndpointV: "rack08_tor", CostMicros: 11.5, BandwidthGbps: 100},
				{EndpointU: "rack08_tor", EndpointV: "rack05_tor", CostMicros: 15.0, BandwidthGbps: 100},
			},
		}

	default:
		return BoruvkaSpec{
			ForestName:       name,
			Preset:           "certified_boruvka_mst_cut_optimal",
			Hosts:            hosts,
			CostBudgetMicros: 120.0,
			WarnCostRatio:    0.82,
			CandidateLinks: []UndirectedFabricLink{
				{EndpointU: "rack01_tor", EndpointV: "rack02_tor", CostMicros: 8.0, BandwidthGbps: 200},
				{EndpointU: "rack03_tor", EndpointV: "rack04_tor", CostMicros: 8.5, BandwidthGbps: 200},
				{EndpointU: "rack05_tor", EndpointV: "rack06_tor", CostMicros: 9.0, BandwidthGbps: 200},
				{EndpointU: "rack07_tor", EndpointV: "rack08_tor", CostMicros: 9.5, BandwidthGbps: 200},
				{EndpointU: "rack02_tor", EndpointV: "rack03_tor", CostMicros: 10.5, BandwidthGbps: 200},
				{EndpointU: "rack06_tor", EndpointV: "rack07_tor", CostMicros: 11.0, BandwidthGbps: 200},
				{EndpointU: "rack04_tor", EndpointV: "rack05_tor", CostMicros: 11.5, BandwidthGbps: 200},
				// Redundant biconnected chords ensuring zero bridges on every cut
				{EndpointU: "rack01_tor", EndpointV: "rack08_tor", CostMicros: 15.0, BandwidthGbps: 100},
				{EndpointU: "rack01_tor", EndpointV: "rack04_tor", CostMicros: 16.0, BandwidthGbps: 100},
				{EndpointU: "rack02_tor", EndpointV: "rack05_tor", CostMicros: 16.5, BandwidthGbps: 100},
				{EndpointU: "rack03_tor", EndpointV: "rack06_tor", CostMicros: 17.0, BandwidthGbps: 100},
				{EndpointU: "rack04_tor", EndpointV: "rack07_tor", CostMicros: 17.5, BandwidthGbps: 100},
				{EndpointU: "rack05_tor", EndpointV: "rack08_tor", CostMicros: 18.0, BandwidthGbps: 100},
			},
		}
	}
}

type parsedLink struct {
	idx  int
	u, v int
	lo   int
	hi   int
	cost float64
	bw   float64
}

type adjEdge struct {
	to int
	ei int
	w  float64
}

func lessEdge(a, b parsedLink) bool {
	if math.Abs(a.cost-b.cost) > 1e-12 {
		return a.cost < b.cost
	}
	if a.lo != b.lo {
		return a.lo < b.lo
	}
	if a.hi != b.hi {
		return a.hi < b.hi
	}
	return a.idx < b.idx
}

// SynthesizeBoruvkaForest runs parallel Boruvka-Sollin rounds and certifies cut & cycle optimality.
func SynthesizeBoruvkaForest(spec BoruvkaSpec) (*BoruvkaReport, error) {
	v := len(spec.Hosts)
	if v < 2 {
		return nil, errors.New("boruvka: at least 2 hosts required")
	}
	if len(spec.CandidateLinks) == 0 {
		return nil, errors.New("boruvka: at least 1 candidate link required")
	}
	budget := spec.CostBudgetMicros
	if budget <= 0 {
		budget = 120.0
	}
	warnRatio := spec.WarnCostRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.82
	}

	idxOf := make(map[string]int, v)
	for i, raw := range spec.Hosts {
		nm := strings.TrimSpace(raw)
		if nm == "" {
			return nil, fmt.Errorf("boruvka: empty host at index %d", i)
		}
		if _, dup := idxOf[nm]; dup {
			return nil, fmt.Errorf("boruvka: duplicate host %q", nm)
		}
		idxOf[nm] = i
	}

	edges := make([]parsedLink, 0, len(spec.CandidateLinks))
	for i, lk := range spec.CandidateLinks {
		u, okU := idxOf[strings.TrimSpace(lk.EndpointU)]
		wIdx, okV := idxOf[strings.TrimSpace(lk.EndpointV)]
		if !okU || !okV {
			return nil, fmt.Errorf("boruvka: unknown endpoint in (%q -- %q)", lk.EndpointU, lk.EndpointV)
		}
		if u == wIdx {
			continue
		}
		if lk.CostMicros <= 0 || math.IsNaN(lk.CostMicros) || math.IsInf(lk.CostMicros, 0) {
			return nil, errors.New("boruvka: link cost must be positive and finite")
		}
		bw := lk.BandwidthGbps
		if bw <= 0 {
			bw = 100.0
		}
		lo, hi := u, wIdx
		if lo > hi {
			lo, hi = hi, lo
		}
		edges = append(edges, parsedLink{
			idx:  i,
			u:    u,
			v:    wIdx,
			lo:   lo,
			hi:   hi,
			cost: lk.CostMicros,
			bw:   bw,
		})
	}
	if len(edges) == 0 {
		return nil, errors.New("boruvka: no non-loop candidate links")
	}

	parent := make([]int, v)
	rank := make([]int, v)
	for i := 0; i < v; i++ {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) bool {
		ra, rb := find(a), find(b)
		if ra == rb {
			return false
		}
		if rank[ra] < rank[rb] {
			ra, rb = rb, ra
		}
		parent[rb] = ra
		if rank[ra] == rank[rb] {
			rank[ra]++
		}
		return true
	}

	inTree := make([]bool, len(edges))
	edgeRound := make([]int, len(edges))
	var selectedOrder []int
	components := v
	rounds := 0

	for components > 1 {
		cheapest := make([]int, v)
		for i := range cheapest {
			cheapest[i] = -1
		}
		for ei, e := range edges {
			cu, cv := find(e.u), find(e.v)
			if cu == cv {
				continue
			}
			if cheapest[cu] == -1 || lessEdge(e, edges[cheapest[cu]]) {
				cheapest[cu] = ei
			}
			if cheapest[cv] == -1 || lessEdge(e, edges[cheapest[cv]]) {
				cheapest[cv] = ei
			}
		}

		mergedThisRound := 0
		roundNum := rounds + 1
		for c := 0; c < v; c++ {
			ei := cheapest[c]
			if ei < 0 {
				continue
			}
			e := edges[ei]
			if union(e.u, e.v) {
				inTree[ei] = true
				edgeRound[ei] = roundNum
				selectedOrder = append(selectedOrder, ei)
				components--
				mergedThisRound++
			}
		}
		if mergedThisRound == 0 {
			break
		}
		rounds = roundNum
	}

	// Build forest adjacency for cut & cycle optimality checks
	treeAdj := make([][]adjEdge, v)
	totalCost := 0.0
	bottleneckGbps := math.Inf(1)
	for _, ei := range selectedOrder {
		e := edges[ei]
		totalCost += e.cost
		if e.bw < bottleneckGbps {
			bottleneckGbps = e.bw
		}
		treeAdj[e.u] = append(treeAdj[e.u], adjEdge{to: e.v, ei: ei, w: e.cost})
		treeAdj[e.v] = append(treeAdj[e.v], adjEdge{to: e.u, ei: ei, w: e.cost})
	}
	if math.IsInf(bottleneckGbps, 1) {
		bottleneckGbps = 0
	}

	cutOptOK := true
	bridges := 0
	worstNMinus1 := totalCost
	treeItems := make([]BoruvkaTreeEdgeItem, 0, len(selectedOrder))

	for _, ei := range selectedOrder {
		e := edges[ei]
		// Mark side S reachable from e.u without crossing ei
		sideU := make([]bool, v)
		q := []int{e.u}
		sideU[e.u] = true
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, nb := range treeAdj[cur] {
				if nb.ei == ei || sideU[nb.to] {
					continue
				}
				sideU[nb.to] = true
				q = append(q, nb.to)
			}
		}

		bestRepl := math.Inf(1)
		for fj, f := range edges {
			if fj == ei || inTree[fj] {
				continue
			}
			// Must stay within the same connected component of the forest and cross (sideU, !sideU)
			if find(f.u) != find(e.u) {
				continue
			}
			if sideU[f.u] != sideU[f.v] {
				if f.cost+1e-9 < e.cost {
					cutOptOK = false
				}
				if f.cost < bestRepl {
					bestRepl = f.cost
				}
			}
		}

		hasChord := !math.IsInf(bestRepl, 1)
		replCost := 0.0
		slack := 0.0
		if hasChord {
			replCost = roundTo(bestRepl, 3)
			slack = roundTo(bestRepl-e.cost, 3)
			candTreeCost := totalCost - e.cost + bestRepl
			if candTreeCost > worstNMinus1 {
				worstNMinus1 = candTreeCost
			}
		} else {
			bridges++
		}

		barPct := clampInt(int(math.Round(100.0*e.cost/math.Max(1.0, budget/float64(maxInt(1, v-1))*2.0))), 8, 100)
		treeItems = append(treeItems, BoruvkaTreeEdgeItem{
			EdgeLabel:             fmt.Sprintf("%s -- %s", spec.Hosts[e.u], spec.Hosts[e.v]),
			BoruvkaRound:          edgeRound[ei],
			CostMicros:            roundTo(e.cost, 3),
			BandwidthGbps:         roundTo(e.bw, 1),
			HasBackupChord:        hasChord,
			ReplacementCostMicros: replCost,
			CutSlackMicros:        slack,
			ClampedCostBarPct:     barPct,
		})
	}

	// Verify Cycle Property: every non-tree edge f=(x,y) in same component has w(f) >= max edge weight on T-path(x,y)
	cyclePropOK := true
	for fj, f := range edges {
		if inTree[fj] || find(f.u) != find(f.v) {
			continue
		}
		maxOnPath, found := maxWeightOnTreePath(v, treeAdj, f.u, f.v)
		if found && f.cost+1e-9 < maxOnPath {
			cyclePropOK = false
		}
	}

	spanningConnected := components == 1 && len(selectedOrder) == v-1
	biconnectedOK := spanningConnected && bridges == 0
	utilPct := 100.0 * totalCost / budget
	if !spanningConnected {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !spanningConnected || totalCost > budget || !cutOptOK || !cyclePropOK:
		verdict = "VIOLATED_DISCONNECTED_SPANNING_FOREST"
		gateOK = false
		score = 18
		diag = fmt.Sprintf("Boruvka broadcast forest failed spanning/budget gate: components=%d (tree_edges=%d/%d), cost=%.1fus/%.1fus.",
			components, len(selectedOrder), v-1, totalCost, budget)
	case bridges > 0 || totalCost >= warnRatio*budget:
		verdict = "WARN_MST_RECONNECT_SLACK_TIGHT"
		gateOK = true
		score = 79
		diag = fmt.Sprintf("Boruvka MST cut-optimal in %d rounds (%.1fus/%.1fus), but %d SPOF bridge edge(s) or tight cost margin detected.",
			rounds, totalCost, budget, bridges)
	default:
		verdict = "CERTIFIED_BORUVKA_MST_CUT_OPTIMAL"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Boruvka-Sollin MST in %d parallel rounds: cost=%.1fus <= %.1fus, 0 SPOF bridges (worst N-1=%.1fus), cut/cycle optimal.",
			rounds, totalCost, budget, worstNMinus1)
	}

	rep := &BoruvkaReport{
		ForestName:             strings.TrimSpace(spec.ForestName),
		Preset:                 strings.TrimSpace(spec.Preset),
		HostsCount:             v,
		CandidateLinksCount:    len(edges),
		TreeEdgesCount:         len(selectedOrder),
		ConnectedComponents:    components,
		BoruvkaRounds:          rounds,
		BridgeEdgesCount:       bridges,
		TotalMSTCostMicros:     roundTo(totalCost, 3),
		CostBudgetMicros:       roundTo(budget, 3),
		BottleneckLinkGbps:     roundTo(bottleneckGbps, 1),
		WorstNMinus1CostMicros: roundTo(worstNMinus1, 3),
		BudgetUtilizationPct:   roundTo(utilPct, 2),
		ClampedBudgetRingPct:   ringPct,
		CutOptimalityVerified:  cutOptOK,
		CyclePropertyVerified:  cyclePropOK,
		NMinus1BiconnectedOK:   biconnectedOK,
		AssuranceScorePct:      score,
		Diagnostic:             diag,
		SelectedTreeEdges:      treeItems,
		Verdict:                verdict,
		GateBroadcastSafe:      gateOK,
	}
	if rep.ForestName == "" {
		rep.ForestName = "boruvka-rdma-broadcast-v44"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "brv_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func maxWeightOnTreePath(v int, adj [][]adjEdge, src, dst int) (float64, bool) {
	type state struct {
		node int
		maxW float64
	}
	seen := make([]bool, v)
	q := []state{{node: src, maxW: 0}}
	seen[src] = true
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur.node == dst {
			return cur.maxW, true
		}
		for _, nb := range adj[cur.node] {
			if seen[nb.to] {
				continue
			}
			seen[nb.to] = true
			mw := cur.maxW
			if nb.w > mw {
				mw = nb.w
			}
			q = append(q, state{node: nb.to, maxW: mw})
		}
	}
	return 0, false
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

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
