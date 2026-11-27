// Package prim implements Prim-Jarnik priority-cut minimum spanning broadcast
// tree synthesis via an indexed binary min-heap with O(log V) DecreaseKey,
// certifying fundamental cut optimality across every tree edge and the
// all-pairs minimax bottleneck path theorem B_T(u, v) = B*(u, v) using only
// the Go standard library.
package prim

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimLinkCandidate models an undirected bare-metal RDMA/NVMe fabric link.
type PrimLinkCandidate struct {
	HostA         string  `json:"host_a"`
	HostB         string  `json:"host_b"`
	WeightMicros  float64 `json:"weight_micros"`
	BandwidthGbps float64 `json:"bandwidth_gbps"`
}

// PrimSpec configures a rooted Prim-Jarnik priority-cut broadcast tree synthesis run.
type PrimSpec struct {
	TreeName               string              `json:"tree_name"`
	Preset                 string              `json:"preset"`
	RootHost               string              `json:"root_host"`
	Hosts                  []string            `json:"hosts"`
	CandidateLinks         []PrimLinkCandidate `json:"candidate_links"`
	BottleneckSLACapMicros float64             `json:"bottleneck_sla_cap_micros"`
	WarnBottleneckRatio    float64             `json:"warn_bottleneck_ratio"`
}

// PrimTreeEdgeItem summarizes one edge grown by Prim's priority-cut frontier.
type PrimTreeEdgeItem struct {
	GrowthStep               int     `json:"growth_step"`
	ParentHost               string  `json:"parent_host"`
	ChildHost                string  `json:"child_host"`
	EdgeLabel                string  `json:"edge_label"`
	WeightMicros             float64 `json:"weight_micros"`
	BandwidthGbps            float64 `json:"bandwidth_gbps"`
	RootPathBottleneckMicros float64 `json:"root_path_bottleneck_micros"`
	CutCrossingsChecked      int     `json:"cut_crossings_checked"`
	MinCutSlackMicros        float64 `json:"min_cut_slack_micros"`
	ClampedWeightBarPct      int     `json:"clamped_weight_bar_pct"`
}

// PrimReport holds the synthesized rooted broadcast MST, cut/bottleneck proofs, and SLA verdict.
type PrimReport struct {
	ProofID                     string             `json:"proof_id"`
	TreeName                    string             `json:"tree_name"`
	Preset                      string             `json:"preset"`
	RootHost                    string             `json:"root_host"`
	HostsCount                  int                `json:"hosts_count"`
	CandidateLinksCount         int                `json:"candidate_links_count"`
	VisitedHostsCount           int                `json:"visited_hosts_count"`
	TreeEdgesCount              int                `json:"tree_edges_count"`
	HeapDecreaseKeyOps          int                `json:"heap_decrease_key_ops"`
	TotalMSTWeightMicros        float64            `json:"total_mst_weight_micros"`
	MaxRootBottleneckMicros     float64            `json:"max_root_bottleneck_micros"`
	BottleneckSLACapMicros      float64            `json:"bottleneck_sla_cap_micros"`
	MinFundamentalCutSlack      float64            `json:"min_fundamental_cut_slack_micros"`
	MaxMinimaxPathDiscrepancy   float64            `json:"max_minimax_path_discrepancy_micros"`
	MinTreeBandwidthGbps        float64            `json:"min_tree_bandwidth_gbps"`
	BottleneckUtilizationPct    float64            `json:"bottleneck_utilization_pct"`
	ClampedBottleneckRingPct    int                `json:"clamped_bottleneck_ring_pct"`
	ConnectedSpanningVerified   bool               `json:"connected_spanning_verified"`
	FundamentalCutVerified      bool               `json:"fundamental_cut_verified"`
	MinimaxBottleneckVerified   bool               `json:"minimax_bottleneck_verified"`
	AssuranceScorePct           int                `json:"assurance_score_pct"`
	Diagnostic                  string             `json:"diagnostic"`
	TreeEdges                   []PrimTreeEdgeItem `json:"tree_edges"`
	Verdict                     string             `json:"verdict"`
	GateBroadcastSafe           bool               `json:"gate_broadcast_safe"`
	ProofDigestSHA256           string             `json:"proof_digest_sha256"`
}

// PresetPrimSpec returns one of three canonical Prim-Jarnik broadcast tree presets.
func PresetPrimSpec(preset, treeName string) PrimSpec {
	name := strings.TrimSpace(treeName)
	if name == "" {
		name = "prim-broadcast-tree-v46"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_prim_cut_bottleneck_optimal"
	}

	hosts := []string{
		"srv_iad_coord_01",
		"srv_iad_nvme_02",
		"srv_ewr_nvme_03",
		"srv_ord_nvme_04",
		"srv_dfw_nvme_05",
		"srv_den_nvme_06",
		"srv_sfo_nvme_07",
	}

	switch p {
	case "wan_bottleneck_ceiling_graze_warn":
		return PrimSpec{
			TreeName:               name,
			Preset:                 p,
			RootHost:               "srv_iad_coord_01",
			Hosts:                  hosts,
			BottleneckSLACapMicros: 85.0,
			WarnBottleneckRatio:    0.82,
			CandidateLinks: []PrimLinkCandidate{
				{HostA: "srv_iad_coord_01", HostB: "srv_iad_nvme_02", WeightMicros: 14.0, BandwidthGbps: 100},
				{HostA: "srv_iad_coord_01", HostB: "srv_ewr_nvme_03", WeightMicros: 22.0, BandwidthGbps: 100},
				{HostA: "srv_iad_nvme_02", HostB: "srv_ewr_nvme_03", WeightMicros: 18.5, BandwidthGbps: 100},
				{HostA: "srv_iad_nvme_02", HostB: "srv_dfw_nvme_05", WeightMicros: 34.0, BandwidthGbps: 50},
				{HostA: "srv_ewr_nvme_03", HostB: "srv_ord_nvme_04", WeightMicros: 24.0, BandwidthGbps: 100},
				{HostA: "srv_ord_nvme_04", HostB: "srv_dfw_nvme_05", WeightMicros: 29.0, BandwidthGbps: 100},
				{HostA: "srv_ord_nvme_04", HostB: "srv_den_nvme_06", WeightMicros: 36.0, BandwidthGbps: 50},
				{HostA: "srv_dfw_nvme_05", HostB: "srv_den_nvme_06", WeightMicros: 33.5, BandwidthGbps: 100},
				{HostA: "srv_den_nvme_06", HostB: "srv_sfo_nvme_07", WeightMicros: 76.5, BandwidthGbps: 25},
				{HostA: "srv_ord_nvme_04", HostB: "srv_sfo_nvme_07", WeightMicros: 82.0, BandwidthGbps: 25},
				{HostA: "srv_dfw_nvme_05", HostB: "srv_sfo_nvme_07", WeightMicros: 84.0, BandwidthGbps: 25},
			},
		}

	case "disconnected_rack_or_bottleneck_breach":
		// West-coast hosts (den, sfo) severed from East/Central coordinator cut.
		return PrimSpec{
			TreeName:               name,
			Preset:                 p,
			RootHost:               "srv_iad_coord_01",
			Hosts:                  hosts,
			BottleneckSLACapMicros: 85.0,
			WarnBottleneckRatio:    0.82,
			CandidateLinks: []PrimLinkCandidate{
				{HostA: "srv_iad_coord_01", HostB: "srv_iad_nvme_02", WeightMicros: 14.0, BandwidthGbps: 100},
				{HostA: "srv_iad_coord_01", HostB: "srv_ewr_nvme_03", WeightMicros: 22.0, BandwidthGbps: 100},
				{HostA: "srv_iad_nvme_02", HostB: "srv_ewr_nvme_03", WeightMicros: 18.5, BandwidthGbps: 100},
				{HostA: "srv_ewr_nvme_03", HostB: "srv_ord_nvme_04", WeightMicros: 24.0, BandwidthGbps: 100},
				{HostA: "srv_ord_nvme_04", HostB: "srv_dfw_nvme_05", WeightMicros: 29.0, BandwidthGbps: 100},
				{HostA: "srv_den_nvme_06", HostB: "srv_sfo_nvme_07", WeightMicros: 42.0, BandwidthGbps: 50},
			},
		}

	default:
		return PrimSpec{
			TreeName:               name,
			Preset:                 "certified_prim_cut_bottleneck_optimal",
			RootHost:               "srv_iad_coord_01",
			Hosts:                  hosts,
			BottleneckSLACapMicros: 85.0,
			WarnBottleneckRatio:    0.82,
			CandidateLinks: []PrimLinkCandidate{
				{HostA: "srv_iad_coord_01", HostB: "srv_iad_nvme_02", WeightMicros: 14.0, BandwidthGbps: 100},
				{HostA: "srv_iad_coord_01", HostB: "srv_ewr_nvme_03", WeightMicros: 22.0, BandwidthGbps: 100},
				{HostA: "srv_iad_nvme_02", HostB: "srv_ewr_nvme_03", WeightMicros: 18.5, BandwidthGbps: 100},
				{HostA: "srv_iad_nvme_02", HostB: "srv_dfw_nvme_05", WeightMicros: 34.0, BandwidthGbps: 50},
				{HostA: "srv_ewr_nvme_03", HostB: "srv_ord_nvme_04", WeightMicros: 24.0, BandwidthGbps: 100},
				{HostA: "srv_ord_nvme_04", HostB: "srv_dfw_nvme_05", WeightMicros: 29.0, BandwidthGbps: 100},
				{HostA: "srv_ord_nvme_04", HostB: "srv_den_nvme_06", WeightMicros: 36.0, BandwidthGbps: 50},
				{HostA: "srv_dfw_nvme_05", HostB: "srv_den_nvme_06", WeightMicros: 33.5, BandwidthGbps: 100},
				{HostA: "srv_den_nvme_06", HostB: "srv_sfo_nvme_07", WeightMicros: 42.0, BandwidthGbps: 100},
				{HostA: "srv_ord_nvme_04", HostB: "srv_sfo_nvme_07", WeightMicros: 54.0, BandwidthGbps: 50},
				{HostA: "srv_dfw_nvme_05", HostB: "srv_sfo_nvme_07", WeightMicros: 58.0, BandwidthGbps: 50},
			},
		}
	}
}

// indexedMinHeap supports O(log V) Insert, ExtractMin, and DecreaseKey by vertex index.
type indexedMinHeap struct {
	order        []int
	pos          []int
	key          []float64
	decreaseKeys int
}

func newIndexedMinHeap(v int) *indexedMinHeap {
	pos := make([]int, v)
	key := make([]float64, v)
	for i := 0; i < v; i++ {
		pos[i] = -1
		key[i] = math.Inf(1)
	}
	return &indexedMinHeap{
		order: make([]int, 0, v),
		pos:   pos,
		key:   key,
	}
}

func (h *indexedMinHeap) lessPos(i, j int) bool {
	u, w := h.order[i], h.order[j]
	if math.Abs(h.key[u]-h.key[w]) > 1e-12 {
		return h.key[u] < h.key[w]
	}
	return u < w
}

func (h *indexedMinHeap) swapPos(i, j int) {
	u, w := h.order[i], h.order[j]
	h.order[i], h.order[j] = w, u
	h.pos[u], h.pos[w] = j, i
}

func (h *indexedMinHeap) siftUp(idx int) {
	for idx > 0 {
		p := (idx - 1) / 2
		if !h.lessPos(idx, p) {
			break
		}
		h.swapPos(idx, p)
		idx = p
	}
}

func (h *indexedMinHeap) siftDown(idx int) {
	n := len(h.order)
	for {
		l := 2*idx + 1
		if l >= n {
			break
		}
		best := l
		if r := l + 1; r < n && h.lessPos(r, l) {
			best = r
		}
		if !h.lessPos(best, idx) {
			break
		}
		h.swapPos(idx, best)
		idx = best
	}
}

func (h *indexedMinHeap) pushOrDecrease(vertex int, newKey float64) {
	if h.pos[vertex] < 0 {
		h.key[vertex] = newKey
		idx := len(h.order)
		h.order = append(h.order, vertex)
		h.pos[vertex] = idx
		h.siftUp(idx)
		return
	}
	if newKey < h.key[vertex]-1e-12 {
		h.key[vertex] = newKey
		h.decreaseKeys++
		h.siftUp(h.pos[vertex])
	}
}

func (h *indexedMinHeap) popMin() (int, float64) {
	top := h.order[0]
	val := h.key[top]
	last := len(h.order) - 1
	h.swapPos(0, last)
	h.order = h.order[:last]
	h.pos[top] = -1
	if len(h.order) > 0 {
		h.siftDown(0)
	}
	return top, val
}

// SynthesizePrimBroadcastTree executes rooted Prim-Jarnik priority-cut MST synthesis and audits cut/minimax theorems.
func SynthesizePrimBroadcastTree(spec PrimSpec) (*PrimReport, error) {
	v := len(spec.Hosts)
	if v < 2 {
		return nil, errors.New("prim: at least 2 hosts required")
	}
	if len(spec.CandidateLinks) == 0 {
		return nil, errors.New("prim: at least 1 candidate link required")
	}
	capMicros := spec.BottleneckSLACapMicros
	if capMicros <= 0 {
		capMicros = 85.0
	}
	warnRatio := spec.WarnBottleneckRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.82
	}

	idxOf := make(map[string]int, v)
	cleanHosts := make([]string, v)
	for i, raw := range spec.Hosts {
		nm := strings.TrimSpace(raw)
		if nm == "" {
			return nil, fmt.Errorf("prim: empty host name at %d", i)
		}
		if _, dup := idxOf[nm]; dup {
			return nil, fmt.Errorf("prim: duplicate host %q", nm)
		}
		idxOf[nm] = i
		cleanHosts[i] = nm
	}

	rootName := strings.TrimSpace(spec.RootHost)
	rootIdx, ok := idxOf[rootName]
	if !ok {
		return nil, fmt.Errorf("prim: root_host %q not in hosts", rootName)
	}

	type rawEdge struct {
		id int
		u  int
		v  int
		w  float64
		bw float64
	}
	edges := make([]rawEdge, len(spec.CandidateLinks))
	adj := make([][]rawEdge, v)
	for i, lk := range spec.CandidateLinks {
		a, okA := idxOf[strings.TrimSpace(lk.HostA)]
		b, okB := idxOf[strings.TrimSpace(lk.HostB)]
		if !okA || !okB || a == b {
			return nil, fmt.Errorf("prim: invalid link endpoints (%q <-> %q)", lk.HostA, lk.HostB)
		}
		if lk.WeightMicros <= 0 || math.IsNaN(lk.WeightMicros) || math.IsInf(lk.WeightMicros, 0) {
			return nil, errors.New("prim: link weight_micros must be > 0 and finite")
		}
		bw := lk.BandwidthGbps
		if bw <= 0 {
			bw = 10.0
		}
		re := rawEdge{id: i, u: a, v: b, w: lk.WeightMicros, bw: bw}
		edges[i] = re
		adj[a] = append(adj[a], re)
		adj[b] = append(adj[b], rawEdge{id: i, u: b, v: a, w: lk.WeightMicros, bw: bw})
	}

	inTree := make([]bool, v)
	parent := make([]int, v)
	parentEdgeID := make([]int, v)
	parentW := make([]float64, v)
	parentBW := make([]float64, v)
	rootBottleneck := make([]float64, v)
	for i := 0; i < v; i++ {
		parent[i] = -1
		parentEdgeID[i] = -1
	}

	pq := newIndexedMinHeap(v)
	pq.pushOrDecrease(rootIdx, 0)

	visitedCnt := 0
	var chosenOrder []int
	inMSTEdge := make([]bool, len(edges))

	for len(pq.order) > 0 {
		u, _ := pq.popMin()
		if inTree[u] {
			continue
		}
		inTree[u] = true
		visitedCnt++
		if u != rootIdx && parent[u] >= 0 {
			chosenOrder = append(chosenOrder, u)
			inMSTEdge[parentEdgeID[u]] = true
			rootBottleneck[u] = math.Max(rootBottleneck[parent[u]], parentW[u])
		}
		for _, nb := range adj[u] {
			if inTree[nb.v] {
				continue
			}
			prevKey := pq.key[nb.v]
			if nb.w < prevKey-1e-12 || (math.Abs(nb.w-prevKey) <= 1e-12 && (parent[nb.v] < 0 || u < parent[nb.v])) {
				parent[nb.v] = u
				parentEdgeID[nb.v] = nb.id
				parentW[nb.v] = nb.w
				parentBW[nb.v] = nb.bw
				pq.pushOrDecrease(nb.v, nb.w)
			}
		}
	}

	connectedOK := visitedCnt == v && len(chosenOrder) == v-1

	// Build tree adjacency for fundamental cut & minimax path verification
	type treeAdj struct {
		to     int
		edgeID int
		w      float64
	}
	tAdj := make([][]treeAdj, v)
	for _, child := range chosenOrder {
		p := parent[child]
		eid := parentEdgeID[child]
		w := parentW[child]
		tAdj[p] = append(tAdj[p], treeAdj{to: child, edgeID: eid, w: w})
		tAdj[child] = append(tAdj[child], treeAdj{to: p, edgeID: eid, w: w})
	}

	// 1. Fundamental Cut Optimality check for each tree edge
	cutOK := connectedOK
	globalMinCutSlack := math.Inf(1)
	totalWeight := 0.0
	maxRootBneck := 0.0
	minTreeBW := math.Inf(1)

	treeItems := make([]PrimTreeEdgeItem, len(chosenOrder))
	for stepIdx, child := range chosenOrder {
		p := parent[child]
		eid := parentEdgeID[child]
		ew := parentW[child]
		ebw := parentBW[child]
		totalWeight += ew
		if rootBottleneck[child] > maxRootBneck {
			maxRootBneck = rootBottleneck[child]
		}
		if ebw < minTreeBW {
			minTreeBW = ebw
		}

		// BFS in T \ {eid} from child to mark side S_e
		side := make([]bool, v)
		q := []int{child}
		side[child] = true
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, tn := range tAdj[cur] {
				if tn.edgeID == eid || side[tn.to] {
					continue
				}
				side[tn.to] = true
				q = append(q, tn.to)
			}
		}

		crossings := 0
		minSlack := math.Inf(1)
		for _, cand := range edges {
			if cand.id == eid {
				continue
			}
			if side[cand.u] != side[cand.v] {
				crossings++
				slack := cand.w - ew
				if slack < -1e-9 {
					cutOK = false
				}
				if slack < minSlack {
					minSlack = slack
				}
			}
		}
		if crossings == 0 {
			minSlack = 0
		} else if minSlack < globalMinCutSlack {
			globalMinCutSlack = minSlack
		}

		barPct := clampInt(int(math.Round(100.0*rootBottleneck[child]/capMicros)), 8, 100)
		treeItems[stepIdx] = PrimTreeEdgeItem{
			GrowthStep:               stepIdx + 1,
			ParentHost:               cleanHosts[p],
			ChildHost:                cleanHosts[child],
			EdgeLabel:                cleanHosts[p] + " -> " + cleanHosts[child],
			WeightMicros:             roundTo(ew, 2),
			BandwidthGbps:            roundTo(ebw, 1),
			RootPathBottleneckMicros: roundTo(rootBottleneck[child], 2),
			CutCrossingsChecked:      crossings,
			MinCutSlackMicros:        roundTo(math.Max(0, minSlack), 2),
			ClampedWeightBarPct:      barPct,
		}
	}
	if math.IsInf(globalMinCutSlack, 1) {
		globalMinCutSlack = 0
	}
	if math.IsInf(minTreeBW, 1) {
		minTreeBW = 0
	}

	// 2. All-Pairs Minimax Bottleneck Path Theorem check: B_T(u, w) == B*(u, w)
	inf := 1e15
	optBneck := make([][]float64, v)
	for i := 0; i < v; i++ {
		optBneck[i] = make([]float64, v)
		for j := 0; j < v; j++ {
			if i != j {
				optBneck[i][j] = inf
			}
		}
	}
	for _, e := range edges {
		if e.w < optBneck[e.u][e.v] {
			optBneck[e.u][e.v] = e.w
			optBneck[e.v][e.u] = e.w
		}
	}
	for k := 0; k < v; k++ {
		for i := 0; i < v; i++ {
			for j := 0; j < v; j++ {
				via := math.Max(optBneck[i][k], optBneck[k][j])
				if via < optBneck[i][j] {
					optBneck[i][j] = via
				}
			}
		}
	}

	maxMinimaxErr := 0.0
	minimaxOK := connectedOK
	if connectedOK {
		for s := 0; s < v; s++ {
			tBneck := make([]float64, v)
			vis := make([]bool, v)
			vis[s] = true
			q := []int{s}
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				for _, tn := range tAdj[cur] {
					if vis[tn.to] {
						continue
					}
					vis[tn.to] = true
					tBneck[tn.to] = math.Max(tBneck[cur], tn.w)
					q = append(q, tn.to)
				}
			}
			for t := 0; t < v; t++ {
				diff := math.Abs(tBneck[t] - optBneck[s][t])
				if diff > maxMinimaxErr {
					maxMinimaxErr = diff
				}
			}
		}
		if maxMinimaxErr > 1e-8 {
			minimaxOK = false
		}
	}

	effBneck := maxRootBneck
	if !connectedOK {
		effBneck = capMicros * 1.2
	}
	utilPct := 100.0 * effBneck / capMicros
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !connectedOK || !cutOK || !minimaxOK || maxRootBneck > capMicros:
		verdict = "VIOLATED_DISCONNECTED_OR_BOTTLENECK_BREACH"
		gateOK = false
		score = 17
		diag = fmt.Sprintf("Prim broadcast tree failed safety gate: visited=%d/%d hosts, cut_ok=%v, minimax_ok=%v, bottleneck=%.1fus (cap=%.1fus).",
			visitedCnt, v, cutOK, minimaxOK, maxRootBneck, capMicros)
	case maxRootBneck >= warnRatio*capMicros:
		verdict = "WARN_BOTTLENECK_NEAR_SLA_CEILING"
		gateOK = true
		score = 81
		diag = fmt.Sprintf("Prim-Jarnik MST & minimax bottleneck certified (%d/%d hosts, total=%.1fus), but root bottleneck %.1fus grazes %.1fus SLA.",
			visitedCnt, v, totalWeight, maxRootBneck, capMicros)
	default:
		verdict = "CERTIFIED_PRIM_CUT_BOTTLENECK_OPTIMAL"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Prim-Jarnik broadcast MST from %s (%d edges, total=%.1fus): root bottleneck %.1fus <= %.1fus, min cut slack +%.1fus, minimax err=0.",
			rootName, len(chosenOrder), totalWeight, maxRootBneck, capMicros, globalMinCutSlack)
	}

	rep := &PrimReport{
		TreeName:                  strings.TrimSpace(spec.TreeName),
		Preset:                    strings.TrimSpace(spec.Preset),
		RootHost:                  rootName,
		HostsCount:                v,
		CandidateLinksCount:       len(edges),
		VisitedHostsCount:         visitedCnt,
		TreeEdgesCount:            len(chosenOrder),
		HeapDecreaseKeyOps:        pq.decreaseKeys,
		TotalMSTWeightMicros:      roundTo(totalWeight, 2),
		MaxRootBottleneckMicros:   roundTo(maxRootBneck, 2),
		BottleneckSLACapMicros:    roundTo(capMicros, 2),
		MinFundamentalCutSlack:    roundTo(globalMinCutSlack, 2),
		MaxMinimaxPathDiscrepancy: roundTo(maxMinimaxErr, 5),
		MinTreeBandwidthGbps:      roundTo(minTreeBW, 1),
		BottleneckUtilizationPct:  roundTo(utilPct, 2),
		ClampedBottleneckRingPct:  ringPct,
		ConnectedSpanningVerified: connectedOK,
		FundamentalCutVerified:    cutOK,
		MinimaxBottleneckVerified: minimaxOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		TreeEdges:                 treeItems,
		Verdict:                   verdict,
		GateBroadcastSafe:         gateOK,
	}
	if rep.TreeName == "" {
		rep.TreeName = "prim-broadcast-tree-v46"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "prm_" + rep.ProofDigestSHA256[:12]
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
