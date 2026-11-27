// Package dijkstra implements single-source non-negative shortest-path
// arborescence synthesis via a Fredman-Sedgewick-Sleator-Tarjan Pairing Heap
// (O(1) FindMin/Meld/DecreaseKey amortized, O(log V) DeleteMin via two-pass
// pairing), LP dual node-potential feasibility pi(v) - pi(u) <= w(u, v),
// tree-edge complementary slackness, and out-eccentricity SLA certification
// using only the Go standard library.
package dijkstra

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// DijkstraDirectedEdge models a directed inter-region link (u -> v) with latency w(u, v).
type DijkstraDirectedEdge struct {
	FromNode string  `json:"from_node"`
	ToNode   string  `json:"to_node"`
	WeightMS float64 `json:"weight_ms"`
}

// DijkstraSpec configures a Pairing-Heap Dijkstra shortest-path arborescence & LP dual audit.
type DijkstraSpec struct {
	TreeName              string                 `json:"tree_name"`
	Preset                string                 `json:"preset"`
	SourceNode            string                 `json:"source_node"`
	Nodes                 []string               `json:"nodes"`
	Edges                 []DijkstraDirectedEdge `json:"edges"`
	MaxEccentricitySLAMS  float64                `json:"max_eccentricity_sla_ms"`
	WarnEccentricityRatio float64                `json:"warn_eccentricity_ratio"`
}

// DijkstraNodePotentialItem summarizes one vertex's settled distance, LP dual potential, and parent hop.
type DijkstraNodePotentialItem struct {
	NodeName          string  `json:"node_name"`
	DistanceMS        float64 `json:"distance_ms"`
	DualPotentialMS   float64 `json:"dual_potential_ms"`
	ParentNode        string  `json:"parent_node"`
	TreeEdgeWeightMS  float64 `json:"tree_edge_weight_ms"`
	HopDepth          int     `json:"hop_depth"`
	Reachable         bool    `json:"reachable"`
	ClampedDistBarPct int     `json:"clamped_dist_bar_pct"`
}

// DijkstraReport holds the Pairing-Heap arborescence, LP dual ball-packing certificate, and SLA verdict.
type DijkstraReport struct {
	ProofID                   string                      `json:"proof_id"`
	TreeName                  string                      `json:"tree_name"`
	Preset                    string                      `json:"preset"`
	SourceNode                string                      `json:"source_node"`
	NodesCount                int                         `json:"nodes_count"`
	EdgesCount                int                         `json:"edges_count"`
	ReachableNodes            int                         `json:"reachable_nodes"`
	ArborescenceEdges         int                         `json:"arborescence_edges"`
	PairingDecreaseKeyOps     int                         `json:"pairing_decrease_key_ops"`
	PairingTwoPassMelds       int                         `json:"pairing_two_pass_melds"`
	MinEdgeWeightMS           float64                     `json:"min_edge_weight_ms"`
	OutEccentricityMS         float64                     `json:"out_eccentricity_ms"`
	MaxEccentricitySLAMS      float64                     `json:"max_eccentricity_sla_ms"`
	FarthestTargetNode        string                      `json:"farthest_target_node"`
	FarthestCanonicalPath     []string                    `json:"farthest_canonical_path"`
	TotalShortestPathSumMS    float64                     `json:"total_shortest_path_sum_ms"`
	TotalDualPotentialSumMS   float64                     `json:"total_dual_potential_sum_ms"`
	MaxDualSlackViolationMS   float64                     `json:"max_dual_slack_violation_ms"`
	MaxTreeTightnessErrMS     float64                     `json:"max_tree_tightness_err_ms"`
	EccentricityUtilization   float64                     `json:"eccentricity_utilization_pct"`
	ClampedEccentricityPct    int                         `json:"clamped_eccentricity_pct"`
	NonNegativeWeightsOK      bool                        `json:"non_negative_weights_ok"`
	AllNodesReachable         bool                        `json:"all_nodes_reachable"`
	DualFeasibilityVerified   bool                        `json:"dual_feasibility_verified"`
	TreeTightnessVerified     bool                        `json:"tree_tightness_verified"`
	AssuranceScorePct         int                         `json:"assurance_score_pct"`
	Diagnostic                string                      `json:"diagnostic"`
	NodePotentials            []DijkstraNodePotentialItem `json:"node_potentials"`
	Verdict                   string                      `json:"verdict"`
	GateArborescenceSafe      bool                        `json:"gate_arborescence_safe"`
	ProofDigestSHA256         string                      `json:"proof_digest_sha256"`
}

// PresetDijkstraSpec returns one of three canonical multi-region Dijkstra arborescence presets.
func PresetDijkstraSpec(preset, treeName string) DijkstraSpec {
	name := strings.TrimSpace(treeName)
	if name == "" {
		name = "dijkstra-arborescence-v46"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_dijkstra_arborescence_optimal"
	}

	nodes := []string{
		"iad_root",
		"ewr_edge",
		"atl_core",
		"ord_core",
		"lon_hub",
		"fra_core",
		"sfo_edge",
		"nrt_ap",
	}

	switch p {
	case "transpacific_eccentricity_graze_warn":
		return DijkstraSpec{
			TreeName:              name,
			Preset:                p,
			SourceNode:            "iad_root",
			Nodes:                 nodes,
			MaxEccentricitySLAMS:  95.0,
			WarnEccentricityRatio: 0.85,
			Edges: []DijkstraDirectedEdge{
				{FromNode: "iad_root", ToNode: "ewr_edge", WeightMS: 4.5},
				{FromNode: "iad_root", ToNode: "atl_core", WeightMS: 8.5},
				{FromNode: "iad_root", ToNode: "ord_core", WeightMS: 12.5},
				{FromNode: "iad_root", ToNode: "lon_hub", WeightMS: 37.0},
				{FromNode: "ewr_edge", ToNode: "ord_core", WeightMS: 6.0},
				{FromNode: "ewr_edge", ToNode: "lon_hub", WeightMS: 29.5},
				{FromNode: "ewr_edge", ToNode: "fra_core", WeightMS: 44.5},
				{FromNode: "atl_core", ToNode: "ord_core", WeightMS: 7.5},
				{FromNode: "atl_core", ToNode: "sfo_edge", WeightMS: 32.5},
				{FromNode: "ord_core", ToNode: "sfo_edge", WeightMS: 19.0},
				{FromNode: "lon_hub", ToNode: "fra_core", WeightMS: 7.5},
				{FromNode: "fra_core", ToNode: "nrt_ap", WeightMS: 51.0},
				{FromNode: "sfo_edge", ToNode: "nrt_ap", WeightMS: 56.5},
				{FromNode: "nrt_ap", ToNode: "sfo_edge", WeightMS: 57.0},
			},
		}

	case "negative_credit_or_partition_breach":
		// Misconfigured negative rebate weight (-9.5ms) on fra_core -> lon_hub plus severed nrt_ap links.
		return DijkstraSpec{
			TreeName:              name,
			Preset:                p,
			SourceNode:            "iad_root",
			Nodes:                 nodes,
			MaxEccentricitySLAMS:  95.0,
			WarnEccentricityRatio: 0.85,
			Edges: []DijkstraDirectedEdge{
				{FromNode: "iad_root", ToNode: "ewr_edge", WeightMS: 4.5},
				{FromNode: "iad_root", ToNode: "atl_core", WeightMS: 8.5},
				{FromNode: "iad_root", ToNode: "ord_core", WeightMS: 12.5},
				{FromNode: "ewr_edge", ToNode: "ord_core", WeightMS: 6.0},
				{FromNode: "ewr_edge", ToNode: "lon_hub", WeightMS: 29.5},
				{FromNode: "lon_hub", ToNode: "fra_core", WeightMS: 7.5},
				{FromNode: "fra_core", ToNode: "lon_hub", WeightMS: -9.5},
				{FromNode: "ord_core", ToNode: "sfo_edge", WeightMS: 19.0},
			},
		}

	default:
		return DijkstraSpec{
			TreeName:              name,
			Preset:                "certified_dijkstra_arborescence_optimal",
			SourceNode:            "iad_root",
			Nodes:                 nodes,
			MaxEccentricitySLAMS:  95.0,
			WarnEccentricityRatio: 0.85,
			Edges: []DijkstraDirectedEdge{
				{FromNode: "iad_root", ToNode: "ewr_edge", WeightMS: 4.5},
				{FromNode: "iad_root", ToNode: "atl_core", WeightMS: 8.5},
				{FromNode: "iad_root", ToNode: "ord_core", WeightMS: 12.5},
				{FromNode: "iad_root", ToNode: "lon_hub", WeightMS: 37.0},
				{FromNode: "ewr_edge", ToNode: "ord_core", WeightMS: 6.0},
				{FromNode: "ewr_edge", ToNode: "lon_hub", WeightMS: 29.5},
				{FromNode: "ewr_edge", ToNode: "fra_core", WeightMS: 44.5},
				{FromNode: "atl_core", ToNode: "ord_core", WeightMS: 7.5},
				{FromNode: "atl_core", ToNode: "sfo_edge", WeightMS: 32.5},
				{FromNode: "ord_core", ToNode: "sfo_edge", WeightMS: 19.0},
				{FromNode: "lon_hub", ToNode: "fra_core", WeightMS: 7.5},
				{FromNode: "fra_core", ToNode: "nrt_ap", WeightMS: 47.0},
				{FromNode: "sfo_edge", ToNode: "nrt_ap", WeightMS: 38.5},
				{FromNode: "nrt_ap", ToNode: "sfo_edge", WeightMS: 39.0},
			},
		}
	}
}

// pairingNode is an intrusive Fredman-Sedgewick-Sleator-Tarjan Pairing-Heap node.
type pairingNode struct {
	vertex int
	key    float64
	child  *pairingNode
	next   *pairingNode
	prev   *pairingNode // parent if first child, else left sibling
}

type pairingHeap struct {
	root         *pairingNode
	size         int
	decreaseKeys int
	twoPassMelds int
}

func (ph *pairingHeap) less(a, b *pairingNode) bool {
	if math.Abs(a.key-b.key) > 1e-12 {
		return a.key < b.key
	}
	return a.vertex < b.vertex
}

func (ph *pairingHeap) meld(a, b *pairingNode) *pairingNode {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if ph.less(b, a) {
		a, b = b, a
	}
	// Attach b as leftmost child of a
	b.prev = a
	b.next = a.child
	if a.child != nil {
		a.child.prev = b
	}
	a.child = b
	a.prev = nil
	a.next = nil
	return a
}

func (ph *pairingHeap) insert(vertex int, key float64) *pairingNode {
	nd := &pairingNode{vertex: vertex, key: key}
	ph.root = ph.meld(ph.root, nd)
	ph.size++
	return nd
}

func (ph *pairingHeap) decreaseKey(nd *pairingNode, newKey float64) {
	nd.key = newKey
	ph.decreaseKeys++
	if nd == ph.root || nd.prev == nil {
		return
	}
	// Detach nd from its left sibling or parent
	if nd.prev.child == nd {
		nd.prev.child = nd.next
	} else {
		nd.prev.next = nd.next
	}
	if nd.next != nil {
		nd.next.prev = nd.prev
	}
	nd.prev = nil
	nd.next = nil
	ph.root = ph.meld(ph.root, nd)
}

func (ph *pairingHeap) extractMin() (int, float64) {
	minNode := ph.root
	v, k := minNode.vertex, minNode.key
	ph.size--
	ph.root = ph.mergePairs(minNode.child)
	minNode.child = nil
	return v, k
}

func (ph *pairingHeap) mergePairs(first *pairingNode) *pairingNode {
	if first == nil {
		return nil
	}
	first.prev = nil
	if first.next == nil {
		return first
	}
	// Pass 1: left-to-right pairwise meld
	var pairs []*pairingNode
	cur := first
	for cur != nil {
		a := cur
		b := cur.next
		var rest *pairingNode
		if b != nil {
			rest = b.next
			b.prev = nil
			b.next = nil
		}
		a.prev = nil
		a.next = nil
		if b != nil {
			ph.twoPassMelds++
			pairs = append(pairs, ph.meld(a, b))
		} else {
			pairs = append(pairs, a)
		}
		cur = rest
	}
	// Pass 2: right-to-left accumulator meld
	acc := pairs[len(pairs)-1]
	for i := len(pairs) - 2; i >= 0; i-- {
		ph.twoPassMelds++
		acc = ph.meld(pairs[i], acc)
	}
	return acc
}

// CertifyDijkstraArborescence computes the single-source shortest-path tree and LP dual certificate.
func CertifyDijkstraArborescence(spec DijkstraSpec) (*DijkstraReport, error) {
	v := len(spec.Nodes)
	if v < 2 {
		return nil, errors.New("dijkstra: at least 2 nodes required")
	}
	if len(spec.Edges) == 0 {
		return nil, errors.New("dijkstra: at least 1 directed edge required")
	}
	sla := spec.MaxEccentricitySLAMS
	if sla <= 0 {
		sla = 95.0
	}
	warnRatio := spec.WarnEccentricityRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.85
	}

	idxOf := make(map[string]int, v)
	cleanNodes := make([]string, v)
	for i, raw := range spec.Nodes {
		nm := strings.TrimSpace(raw)
		if nm == "" {
			return nil, fmt.Errorf("dijkstra: empty node name at %d", i)
		}
		if _, dup := idxOf[nm]; dup {
			return nil, fmt.Errorf("dijkstra: duplicate node %q", nm)
		}
		idxOf[nm] = i
		cleanNodes[i] = nm
	}

	srcName := strings.TrimSpace(spec.SourceNode)
	srcIdx, ok := idxOf[srcName]
	if !ok {
		return nil, fmt.Errorf("dijkstra: source_node %q not in nodes", srcName)
	}

	type adjEdge struct {
		from int
		to   int
		w    float64
	}
	adj := make([][]adjEdge, v)
	allEdges := make([]adjEdge, 0, len(spec.Edges))
	minEdgeW := math.Inf(1)

	for _, e := range spec.Edges {
		u, okU := idxOf[strings.TrimSpace(e.FromNode)]
		toIdx, okV := idxOf[strings.TrimSpace(e.ToNode)]
		if !okU || !okV {
			return nil, fmt.Errorf("dijkstra: unknown endpoint in (%q -> %q)", e.FromNode, e.ToNode)
		}
		if math.IsNaN(e.WeightMS) || math.IsInf(e.WeightMS, 0) {
			return nil, errors.New("dijkstra: edge weight must be finite")
		}
		if e.WeightMS < minEdgeW {
			minEdgeW = e.WeightMS
		}
		ae := adjEdge{from: u, to: toIdx, w: e.WeightMS}
		allEdges = append(allEdges, ae)
		if e.WeightMS >= 0 {
			adj[u] = append(adj[u], ae)
		}
	}

	nonNegOK := minEdgeW >= -1e-12
	inf := 1e15
	dist := make([]float64, v)
	parent := make([]int, v)
	treeW := make([]float64, v)
	depth := make([]int, v)
	settled := make([]bool, v)
	handles := make([]*pairingNode, v)

	for i := 0; i < v; i++ {
		dist[i] = inf
		parent[i] = -1
	}
	dist[srcIdx] = 0

	var ph pairingHeap
	handles[srcIdx] = ph.insert(srcIdx, 0)

	for ph.size > 0 {
		u, dU := ph.extractMin()
		if settled[u] {
			continue
		}
		settled[u] = true
		for _, nb := range adj[u] {
			if settled[nb.to] {
				continue
			}
			cand := dU + nb.w
			if cand < dist[nb.to]-1e-12 {
				dist[nb.to] = cand
				parent[nb.to] = u
				treeW[nb.to] = nb.w
				depth[nb.to] = depth[u] + 1
				if handles[nb.to] == nil {
					handles[nb.to] = ph.insert(nb.to, cand)
				} else {
					ph.decreaseKey(handles[nb.to], cand)
				}
			}
		}
	}

	reachableCnt := 0
	treeEdgesCnt := 0
	maxEcc := 0.0
	farthestIdx := srcIdx
	totalDistSum := 0.0
	totalDualSum := 0.0

	for i := 0; i < v; i++ {
		if settled[i] && dist[i] < inf*0.5 {
			reachableCnt++
			totalDistSum += dist[i]
			totalDualSum += dist[i]
			if i != srcIdx && parent[i] >= 0 {
				treeEdgesCnt++
			}
			if dist[i] > maxEcc {
				maxEcc = dist[i]
				farthestIdx = i
			}
		}
	}

	allReachable := reachableCnt == v

	// Audit LP dual feasibility: pi(v) - pi(u) <= w(u, v) across all directed edges
	maxDualViol := 0.0
	for _, ae := range allEdges {
		if settled[ae.from] && settled[ae.to] {
			viol := (dist[ae.to] - dist[ae.from]) - ae.w
			if viol > maxDualViol {
				maxDualViol = viol
			}
		} else if !nonNegOK && ae.w < 0 {
			viol := -ae.w
			if viol > maxDualViol {
				maxDualViol = viol
			}
		}
	}

	// Audit complementary slackness along tree edges: |pi(v) - pi(p(v)) - w(p(v), v)| == 0
	maxTreeTightErr := 0.0
	for i := 0; i < v; i++ {
		if i != srcIdx && settled[i] && parent[i] >= 0 {
			err := math.Abs((dist[i] - dist[parent[i]]) - treeW[i])
			if err > maxTreeTightErr {
				maxTreeTightErr = err
			}
		}
	}

	dualFeasibleOK := nonNegOK && maxDualViol <= 1e-8
	treeTightOK := maxTreeTightErr <= 1e-8 && (!allReachable || treeEdgesCnt == v-1)

	var farPath []string
	if settled[farthestIdx] {
		cur := farthestIdx
		for steps := 0; steps <= v && cur >= 0; steps++ {
			farPath = append(farPath, cleanNodes[cur])
			if cur == srcIdx {
				break
			}
			cur = parent[cur]
		}
		for l, r := 0, len(farPath)-1; l < r; l, r = l+1, r-1 {
			farPath[l], farPath[r] = farPath[r], farPath[l]
		}
	}

	potentials := make([]DijkstraNodePotentialItem, v)
	for i := 0; i < v; i++ {
		dVal := 0.0
		pName := "-"
		barPct := 6
		if i == srcIdx {
			pName = "(root)"
		} else if settled[i] && parent[i] >= 0 {
			dVal = dist[i]
			pName = cleanNodes[parent[i]]
			barPct = clampInt(int(math.Round(100.0*dVal/sla)), 6, 100)
		} else if !settled[i] {
			barPct = 100
		}
		potentials[i] = DijkstraNodePotentialItem{
			NodeName:          cleanNodes[i],
			DistanceMS:        roundTo(dVal, 3),
			DualPotentialMS:   roundTo(dVal, 3),
			ParentNode:        pName,
			TreeEdgeWeightMS:  roundTo(treeW[i], 3),
			HopDepth:          depth[i],
			Reachable:         settled[i],
			ClampedDistBarPct: barPct,
		}
	}

	effEcc := maxEcc
	if !nonNegOK || !allReachable {
		effEcc = math.Max(maxEcc, sla*1.15)
	}
	utilPct := 100.0 * effEcc / sla
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !nonNegOK || !allReachable || !dualFeasibleOK || !treeTightOK || maxEcc > sla:
		verdict = "VIOLATED_NEGATIVE_EDGE_OR_UNREACHABLE"
		gateOK = false
		score = 18
		diag = fmt.Sprintf("Dijkstra arborescence audit failed: min_w=%.1fms, reachable=%d/%d, dual_viol=%.2fms, ecc=%.1fms (SLA=%.1fms).",
			minEdgeW, reachableCnt, v, maxDualViol, maxEcc, sla)
	case maxEcc >= warnRatio*sla:
		verdict = "WARN_ECCENTRICITY_NEAR_SLA_BUDGET"
		gateOK = true
		score = 82
		diag = fmt.Sprintf("Pairing-Heap arborescence & LP dual certified (%d/%d nodes, %d decrease-key ops), but farthest leaf %s=%.1fms grazes %.1fms SLA.",
			reachableCnt, v, ph.decreaseKeys, cleanNodes[farthestIdx], maxEcc, sla)
	default:
		verdict = "CERTIFIED_DIJKSTRA_ARBORESCENCE_OPTIMAL"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Pairing-Heap shortest-path arborescence (%d edges, %d decrease-keys, %d 2-pass melds): ecc=%.1fms <= %.1fms (%s), LP dual gap=0.",
			treeEdgesCnt, ph.decreaseKeys, ph.twoPassMelds, maxEcc, sla, strings.Join(farPath, " -> "))
	}

	rep := &DijkstraReport{
		TreeName:                  strings.TrimSpace(spec.TreeName),
		Preset:                    strings.TrimSpace(spec.Preset),
		SourceNode:                srcName,
		NodesCount:                v,
		EdgesCount:                len(spec.Edges),
		ReachableNodes:            reachableCnt,
		ArborescenceEdges:         treeEdgesCnt,
		PairingDecreaseKeyOps:     ph.decreaseKeys,
		PairingTwoPassMelds:       ph.twoPassMelds,
		MinEdgeWeightMS:           roundTo(minEdgeW, 3),
		OutEccentricityMS:         roundTo(maxEcc, 3),
		MaxEccentricitySLAMS:      roundTo(sla, 3),
		FarthestTargetNode:        cleanNodes[farthestIdx],
		FarthestCanonicalPath:     farPath,
		TotalShortestPathSumMS:    roundTo(totalDistSum, 3),
		TotalDualPotentialSumMS:   roundTo(totalDualSum, 3),
		MaxDualSlackViolationMS:   roundTo(maxDualViol, 5),
		MaxTreeTightnessErrMS:     roundTo(maxTreeTightErr, 5),
		EccentricityUtilization:   roundTo(utilPct, 2),
		ClampedEccentricityPct:    ringPct,
		NonNegativeWeightsOK:      nonNegOK,
		AllNodesReachable:         allReachable,
		DualFeasibilityVerified:   dualFeasibleOK,
		TreeTightnessVerified:     treeTightOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		NodePotentials:            potentials,
		Verdict:                   verdict,
		GateArborescenceSafe:      gateOK,
	}
	if rep.TreeName == "" {
		rep.TreeName = "dijkstra-arborescence-v46"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "djk_" + rep.ProofDigestSHA256[:12]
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
