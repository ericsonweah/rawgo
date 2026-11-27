// Package heavyedgepath implements Sleator-Tarjan Heavy-Light Path Decomposition (HLD)
// with flat segment-tree O(log^2 V) path and O(log V) subtree operators (485th RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package heavyedgepath

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// HeavyEdgeTreeEdge defines one undirected edge in the routing tree.
type HeavyEdgeTreeEdge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// HeavyEdgeOp defines one vertex weight update, subtree delta, path query, or subtree query.
type HeavyEdgeOp struct {
	Kind   string `json:"kind"` // "set_weight", "query_path", "query_subtree"
	U      int    `json:"u"`
	V      int    `json:"v"`
	Weight int    `json:"weight,omitempty"`
	Label  string `json:"label,omitempty"`
}

// HeavyEdgeSpec configures a Heavy-Light Path Decomposition certification run.
type HeavyEdgeSpec struct {
	TopologyName       string              `json:"topology_name"`
	Preset             string              `json:"preset"`
	VertexNames        []string            `json:"vertex_names"`
	InitialWeights     []int               `json:"initial_weights"`
	Edges              []HeavyEdgeTreeEdge `json:"edges"`
	Operations         []HeavyEdgeOp       `json:"operations"`
	MaxSegmentVisitsCap int                `json:"max_segment_visits_cap"`
}

// HeavyEdgeQueryAudit records one verified HLD path or subtree query.
type HeavyEdgeQueryAudit struct {
	QueryLabel         string `json:"query_label"`
	QueryKind          string `json:"query_kind"`
	ChainSegmentsCount int    `json:"chain_segments_count"`
	AggregatedSumMS    int    `json:"aggregated_sum_ms"`
	BottleneckMaxMS    int    `json:"bottleneck_max_ms"`
}

// HeavyEdgeReport summarizes a Heavy-Light Path Decomposition proof (485th Primitive).
type HeavyEdgeReport struct {
	ProofID                   string                `json:"proof_id"`
	TopologyName              string                `json:"topology_name"`
	Preset                    string                `json:"preset"`
	VerticesCount             int                   `json:"vertices_count"`
	HeavyChainsCount          int                   `json:"heavy_chains_count"`
	MaxLightEdgesRootToLeaf   int                   `json:"max_light_edges_root_to_leaf"`
	FloorLog2VCap             int                   `json:"floor_log2_v_cap"`
	UpdatesApplied            int                   `json:"updates_applied"`
	QueriesVerified           int                   `json:"queries_verified"`
	TotalChainSegmentsVisited int                   `json:"total_chain_segments_visited"`
	TotalSegTreeNodeVisits    int                   `json:"total_segtree_node_visits"`
	MaxSegmentVisitsCap       int                   `json:"max_segment_visits_cap"`
	SegmentUtilizationPct     float64               `json:"segment_utilization_pct"`
	ClampedSegmentRingPct     int                   `json:"clamped_segment_ring_pct"`
	LightEdgeLogBoundOK       bool                  `json:"light_edge_log_bound_ok"`
	ContiguousDFSIntervalOK   bool                  `json:"contiguous_dfs_interval_ok"`
	BFSPathSubtreeOracleOK    bool                  `json:"bfs_path_subtree_oracle_ok"`
	AssuranceScorePct         int                   `json:"assurance_score_pct"`
	Diagnostic                string                `json:"diagnostic"`
	QueryAudits               []HeavyEdgeQueryAudit `json:"query_audits"`
	Verdict                   string                `json:"verdict"`
	GateHeavyEdgeSafe         bool                  `json:"gate_heavy_edge_safe"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
}

type hldTree struct {
	n          int
	adj        [][]int
	parent     []int
	depth      []int
	heavy      []int
	subSize    []int
	head       []int
	tin        []int
	tout       []int
	weights    []int
	segSum     []int
	segMax     []int
	segVisits  int
	chainCount int
}

func newHLDTree(n int, edges []HeavyEdgeTreeEdge, initWeights []int) (*hldTree, error) {
	if len(edges) != n-1 {
		return nil, fmt.Errorf("heavyedgepath: tree on %d vertices requires %d edges, got %d", n, n-1, len(edges))
	}
	h := &hldTree{
		n:       n,
		adj:     make([][]int, n),
		parent:  make([]int, n),
		depth:   make([]int, n),
		heavy:   make([]int, n),
		subSize: make([]int, n),
		head:    make([]int, n),
		tin:     make([]int, n),
		tout:    make([]int, n),
		weights: append([]int(nil), initWeights...),
		segSum:  make([]int, 2*n),
		segMax:  make([]int, 2*n),
	}
	for i := 0; i < n; i++ {
		h.heavy[i] = -1
		h.parent[i] = -1
	}
	for _, e := range edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n || e.U == e.V {
			return nil, fmt.Errorf("heavyedgepath: invalid edge %+v", e)
		}
		h.adj[e.U] = append(h.adj[e.U], e.V)
		h.adj[e.V] = append(h.adj[e.V], e.U)
	}

	vis := make([]bool, n)
	var dfsSize func(u, p int) int
	dfsSize = func(u, p int) int {
		vis[u] = true
		h.parent[u] = p
		sz := 1
		maxChildSz := 0
		for _, v := range h.adj[u] {
			if v == p {
				continue
			}
			if vis[v] {
				return -1 // cycle
			}
			h.depth[v] = h.depth[u] + 1
			csz := dfsSize(v, u)
			if csz < 0 {
				return -1
			}
			sz += csz
			if csz > maxChildSz {
				maxChildSz = csz
				h.heavy[u] = v
			}
		}
		h.subSize[u] = sz
		return sz
	}
	if dfsSize(0, -1) != n {
		return nil, errors.New("heavyedgepath: edges do not form a connected tree")
	}

	timer := 0
	var dfsHLD func(u, hd int)
	dfsHLD = func(u, hd int) {
		if u == hd {
			h.chainCount++
		}
		h.head[u] = hd
		h.tin[u] = timer
		timer++
		if h.heavy[u] != -1 {
			dfsHLD(h.heavy[u], hd)
		}
		for _, v := range h.adj[u] {
			if v != h.parent[u] && v != h.heavy[u] {
				dfsHLD(v, v)
			}
		}
		h.tout[u] = timer
	}
	dfsHLD(0, 0)

	for u := 0; u < n; u++ {
		idx := h.n + h.tin[u]
		h.segSum[idx] = h.weights[u]
		h.segMax[idx] = h.weights[u]
	}
	for i := h.n - 1; i >= 1; i-- {
		h.segSum[i] = h.segSum[2*i] + h.segSum[2*i+1]
		mx := h.segMax[2*i]
		if h.segMax[2*i+1] > mx {
			mx = h.segMax[2*i+1]
		}
		h.segMax[i] = mx
	}
	return h, nil
}

func (h *hldTree) setVertexWeight(u, val int) {
	h.weights[u] = val
	i := h.n + h.tin[u]
	h.segSum[i] = val
	h.segMax[i] = val
	h.segVisits++
	for i >>= 1; i >= 1; i >>= 1 {
		h.segVisits++
		h.segSum[i] = h.segSum[2*i] + h.segSum[2*i+1]
		mx := h.segMax[2*i]
		if h.segMax[2*i+1] > mx {
			mx = h.segMax[2*i+1]
		}
		h.segMax[i] = mx
	}
}

func (h *hldTree) segRangeQuery(l, r int) (sumVal, maxVal int) {
	first := true
	for l, r = l+h.n, r+h.n; l < r; l, r = l>>1, r>>1 {
		if l&1 == 1 {
			h.segVisits++
			sumVal += h.segSum[l]
			if first || h.segMax[l] > maxVal {
				maxVal = h.segMax[l]
				first = false
			}
			l++
		}
		if r&1 == 1 {
			r--
			h.segVisits++
			sumVal += h.segSum[r]
			if first || h.segMax[r] > maxVal {
				maxVal = h.segMax[r]
				first = false
			}
		}
	}
	return sumVal, maxVal
}

func (h *hldTree) queryPath(u, v int) (sumVal, maxVal, segments int) {
	first := true
	for h.head[u] != h.head[v] {
		if h.depth[h.head[u]] < h.depth[h.head[v]] {
			u, v = v, u
		}
		s, mx := h.segRangeQuery(h.tin[h.head[u]], h.tin[u]+1)
		segments++
		sumVal += s
		if first || mx > maxVal {
			maxVal = mx
			first = false
		}
		u = h.parent[h.head[u]]
	}
	if h.depth[u] > h.depth[v] {
		u, v = v, u
	}
	s, mx := h.segRangeQuery(h.tin[u], h.tin[v]+1)
	segments++
	sumVal += s
	if first || mx > maxVal {
		maxVal = mx
	}
	return sumVal, maxVal, segments
}

func (h *hldTree) querySubtree(u int) (sumVal, maxVal int) {
	return h.segRangeQuery(h.tin[u], h.tout[u])
}

func (h *hldTree) oraclePath(u, v int) (sumVal, maxVal int) {
	uu, vv := u, v
	first := true
	acc := func(x int) {
		sumVal += h.weights[x]
		if first || h.weights[x] > maxVal {
			maxVal = h.weights[x]
			first = false
		}
	}
	for h.depth[uu] > h.depth[vv] {
		acc(uu)
		uu = h.parent[uu]
	}
	for h.depth[vv] > h.depth[uu] {
		acc(vv)
		vv = h.parent[vv]
	}
	for uu != vv {
		acc(uu)
		acc(vv)
		uu = h.parent[uu]
		vv = h.parent[vv]
	}
	acc(uu)
	return sumVal, maxVal
}

func (h *hldTree) oracleSubtree(u int) (sumVal, maxVal int) {
	first := true
	var dfs func(x, p int)
	dfs = func(x, p int) {
		sumVal += h.weights[x]
		if first || h.weights[x] > maxVal {
			maxVal = h.weights[x]
			first = false
		}
		for _, y := range h.adj[x] {
			if y != p {
				dfs(y, x)
			}
		}
	}
	dfs(u, h.parent[u])
	return sumVal, maxVal
}

// PresetHeavyEdgeSpec returns deterministic Heavy-Light Path Decomposition presets.
func PresetHeavyEdgeSpec(preset, topologyName string) HeavyEdgeSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "hld-backbone-v70"
	}
	verts := []string{
		"iad-root-0", "ewr-agg-1", "ord-agg-2", "fra-agg-3",
		"bos-leaf-4", "atl-leaf-5", "dfw-mid-6", "sjc-mid-7",
		"ams-leaf-8", "lhr-leaf-9", "den-leaf-10", "sea-leaf-11",
		"lax-leaf-12", "nrt-edge-13", "sin-edge-14", "syd-leaf-15",
	}
	weights := []int{12, 18, 15, 21, 9, 14, 19, 16, 11, 13, 10, 17, 14, 22, 20, 15}
	edges := []HeavyEdgeTreeEdge{
		{0, 1}, {0, 2}, {0, 3},
		{1, 4}, {1, 5},
		{2, 6}, {2, 7},
		{3, 8}, {3, 9},
		{6, 10}, {7, 11}, {7, 12},
		{9, 13}, {13, 14}, {14, 15},
	}

	baseOps := []HeavyEdgeOp{
		{Kind: "query_path", U: 4, V: 15, Label: "bos-leaf-4 <-> syd-leaf-15"},
		{Kind: "set_weight", U: 13, Weight: 29},
		{Kind: "query_path", U: 10, V: 15, Label: "den-leaf-10 <-> syd-leaf-15"},
		{Kind: "query_subtree", U: 2, Label: "subtree(ord-agg-2)"},
		{Kind: "set_weight", U: 7, Weight: 24},
		{Kind: "query_path", U: 12, V: 8, Label: "lax-leaf-12 <-> ams-leaf-8"},
		{Kind: "query_subtree", U: 3, Label: "subtree(fra-agg-3)"},
	}

	switch strings.TrimSpace(preset) {
	case "cross_chain_reroute_near_cap_warn":
		ops := append([]HeavyEdgeOp{}, baseOps...)
		for r := 0; r < 6; r++ {
			ops = append(ops,
				HeavyEdgeOp{Kind: "set_weight", U: 6, Weight: 18 + r},
				HeavyEdgeOp{Kind: "query_path", U: 10, V: 15, Label: fmt.Sprintf("cross-chain-%d", r+1)},
				HeavyEdgeOp{Kind: "query_path", U: 4, V: 12, Label: fmt.Sprintf("west-east-%d", r+1)},
			)
		}
		return HeavyEdgeSpec{
			TopologyName:        name,
			Preset:              "cross_chain_reroute_near_cap_warn",
			VertexNames:         verts,
			InitialWeights:      weights,
			Edges:               edges,
			Operations:          ops,
			MaxSegmentVisitsCap: 56,
		}
	case "adversarial_light_hop_cap_breach":
		ops := append([]HeavyEdgeOp{}, baseOps...)
		for r := 0; r < 11; r++ {
			ops = append(ops,
				HeavyEdgeOp{Kind: "query_path", U: 10, V: 15, Label: fmt.Sprintf("burst-hop-%d", r+1)},
				HeavyEdgeOp{Kind: "query_path", U: 5, V: 12, Label: fmt.Sprintf("leaf-hop-%d", r+1)},
			)
		}
		return HeavyEdgeSpec{
			TopologyName:        name,
			Preset:              "adversarial_light_hop_cap_breach",
			VertexNames:         verts,
			InitialWeights:      weights,
			Edges:               edges,
			Operations:          ops,
			MaxSegmentVisitsCap: 60,
		}
	default:
		return HeavyEdgeSpec{
			TopologyName:        name,
			Preset:              "certified_heavy_light_sleator_tarjan_optimal",
			VertexNames:         verts,
			InitialWeights:      weights,
			Edges:               edges,
			Operations:          baseOps,
			MaxSegmentVisitsCap: 60,
		}
	}
}

// CertifyHeavyEdgePath executes HLD path/subtree operations and verifies Sleator-Tarjan logarithmic bounds.
func CertifyHeavyEdgePath(spec HeavyEdgeSpec) (*HeavyEdgeReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		return nil, errors.New("heavyedgepath: topology_name is required")
	}
	vCount := len(spec.VertexNames)
	if vCount < 2 || len(spec.InitialWeights) != vCount {
		return nil, errors.New("heavyedgepath: vertex_names and matching initial_weights (>=2) are required")
	}
	capSeg := spec.MaxSegmentVisitsCap
	if capSeg <= 0 {
		capSeg = 60
	}

	h, err := newHLDTree(vCount, spec.Edges, spec.InitialWeights)
	if err != nil {
		return nil, err
	}

	floorLog2 := 0
	for (1 << (floorLog2 + 1)) <= vCount {
		floorLog2++
	}

	// Verify contiguous DFS interval bijection and light-edge root-to-vertex bound <= floor(log2 V).
	seenTin := make([]bool, vCount)
	contigOK := true
	lightBoundOK := true
	maxLightRoot := 0
	for u := 0; u < vCount; u++ {
		if h.tin[u] < 0 || h.tin[u] >= vCount || seenTin[h.tin[u]] {
			contigOK = false
		} else {
			seenTin[h.tin[u]] = true
		}
		if h.tout[u]-h.tin[u] != h.subSize[u] {
			contigOK = false
		}
		lightCnt := 0
		cur := u
		for cur != 0 {
			p := h.parent[cur]
			if h.heavy[p] != cur {
				lightCnt++
			}
			cur = p
		}
		if lightCnt > maxLightRoot {
			maxLightRoot = lightCnt
		}
		if lightCnt > floorLog2 {
			lightBoundOK = false
		}
	}

	oracleOK := true
	updatesCnt := 0
	queriesCnt := 0
	totalChainSegs := 0
	var audits []HeavyEdgeQueryAudit

	for _, op := range spec.Operations {
		if op.U < 0 || op.U >= vCount || op.V < 0 || op.V >= vCount {
			return nil, fmt.Errorf("heavyedgepath: vertex index out of range in %+v", op)
		}
		switch op.Kind {
		case "set_weight":
			h.setVertexWeight(op.U, op.Weight)
			updatesCnt++
		case "query_path":
			queriesCnt++
			gotSum, gotMax, segs := h.queryPath(op.U, op.V)
			wantSum, wantMax := h.oraclePath(op.U, op.V)
			if gotSum != wantSum || gotMax != wantMax {
				oracleOK = false
			}
			if segs > 2*floorLog2+2 {
				lightBoundOK = false
			}
			totalChainSegs += segs
			lbl := op.Label
			if lbl == "" {
				lbl = fmt.Sprintf("%s <-> %s", spec.VertexNames[op.U], spec.VertexNames[op.V])
			}
			audits = append(audits, HeavyEdgeQueryAudit{
				QueryLabel:         lbl,
				QueryKind:          "path",
				ChainSegmentsCount: segs,
				AggregatedSumMS:    gotSum,
				BottleneckMaxMS:    gotMax,
			})
		case "query_subtree":
			queriesCnt++
			gotSum, gotMax := h.querySubtree(op.U)
			wantSum, wantMax := h.oracleSubtree(op.U)
			if gotSum != wantSum || gotMax != wantMax {
				oracleOK = false
			}
			totalChainSegs++
			lbl := op.Label
			if lbl == "" {
				lbl = fmt.Sprintf("subtree(%s)", spec.VertexNames[op.U])
			}
			audits = append(audits, HeavyEdgeQueryAudit{
				QueryLabel:         lbl,
				QueryKind:          "subtree",
				ChainSegmentsCount: 1,
				AggregatedSumMS:    gotSum,
				BottleneckMaxMS:    gotMax,
			})
		default:
			return nil, fmt.Errorf("heavyedgepath: unknown operation kind %q", op.Kind)
		}
	}

	utilPct := (float64(totalChainSegs) * 100.0) / float64(capSeg)
	ringPct := int(utilPct + 0.5)
	if ringPct < 0 {
		ringPct = 0
	} else if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_HEAVY_LIGHT_PATH_OPTIMAL"
	safe := true
	if !lightBoundOK || !contigOK || !oracleOK || totalChainSegs > capSeg {
		verdict = "BREACH_HEAVY_LIGHT_SEGMENT_CAP"
		safe = false
	} else if utilPct >= 75.0 {
		verdict = "WARN_HEAVY_LIGHT_CHAIN_NEAR_CAP"
		safe = true
	}

	assurance := 100
	if !safe {
		assurance = 27
	} else if verdict == "WARN_HEAVY_LIGHT_CHAIN_NEAR_CAP" {
		assurance = 85
	}

	diag := fmt.Sprintf("Heavy-Light Path %s on %s: V=%d, chains=%d, maxLight=%d<=%d, chainSegs=%d/%d, segVisits=%d.",
		verdict, name, vCount, h.chainCount, maxLightRoot, floorLog2, totalChainSegs, capSeg, h.segVisits)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, vCount, h.chainCount, totalChainSegs, h.segVisits, lightBoundOK, contigOK, oracleOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &HeavyEdgeReport{
		ProofID:                   "hld_" + digest[:12],
		TopologyName:              name,
		Preset:                    spec.Preset,
		VerticesCount:             vCount,
		HeavyChainsCount:          h.chainCount,
		MaxLightEdgesRootToLeaf:   maxLightRoot,
		FloorLog2VCap:             floorLog2,
		UpdatesApplied:            updatesCnt,
		QueriesVerified:           queriesCnt,
		TotalChainSegmentsVisited: totalChainSegs,
		TotalSegTreeNodeVisits:    h.segVisits,
		MaxSegmentVisitsCap:       capSeg,
		SegmentUtilizationPct:     utilPct,
		ClampedSegmentRingPct:     ringPct,
		LightEdgeLogBoundOK:       lightBoundOK,
		ContiguousDFSIntervalOK:   contigOK,
		BFSPathSubtreeOracleOK:    oracleOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		QueryAudits:               audits,
		Verdict:                   verdict,
		GateHeavyEdgeSafe:         safe,
		ProofDigestSHA256:         digest,
	}, nil
}
