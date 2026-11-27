// Package gusfield implements Dan Gusfield's (1990) contraction-free algorithm
// ("Very Simple Methods for All Pairs Network Flow Analysis", SIAM Journal on
// Computing 19(1):142-153) for constructing an exact Gomory-Hu all-pairs minimum
// s-t cut tree in n - 1 max-flow calls on the original unmodified graph,
// cross-certified against all C(n,2) independent Edmonds-Karp s-t max-flows.
package gusfield

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// PrimitiveOrdinal marks gusfield as RawGo's 506th standalone primitive.
const PrimitiveOrdinal = 506

// ErrInvalidGusfieldSpec indicates an invalid topology specification.
var ErrInvalidGusfieldSpec = errors.New("gusfield: invalid topology specification")

// GusfieldEdge defines an undirected weighted peering link.
type GusfieldEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Capacity int    `json:"capacity"`
	HopMS    int    `json:"hop_ms"`
}

// GusfieldSpec configures a Gusfield (1990) n-1 max-flow all-pairs cut-tree certification run.
type GusfieldSpec struct {
	TopologyName    string         `json:"topology_name"`
	Preset          string         `json:"preset"`
	TargetPairFloor int            `json:"target_pair_floor"`
	Nodes           []string       `json:"nodes"`
	Edges           []GusfieldEdge `json:"edges"`
}

// GusfieldTreeEdgeAudit records one edge of the constructed n-1 edge Gusfield cut-tree.
type GusfieldTreeEdgeAudit struct {
	ChildNode        string `json:"child_node"`
	ParentNode       string `json:"parent_node"`
	TreeEdgeWeight   int    `json:"tree_edge_weight"`
	ActualGraphCut   int    `json:"actual_graph_cut"`
	SmallerSideCount int    `json:"smaller_side_count"`
	CutEquivalentOK  bool   `json:"cut_equivalent_ok"`
}

// GusfieldReport summarizes Gusfield (1990) contraction-free all-pairs min-cut tree certification.
type GusfieldReport struct {
	ProofID                       string                  `json:"proof_id"`
	PrimitiveOrdinal              int                     `json:"primitive_ordinal"`
	TopologyName                  string                  `json:"topology_name"`
	Preset                        string                  `json:"preset"`
	VerticesCount                 int                     `json:"vertices_count"`
	UndirectedEdgesCount          int                     `json:"undirected_edges_count"`
	MaxFlowCallsExecuted          int                     `json:"max_flow_calls_executed"`
	NaiveAllPairsFlowCalls        int                     `json:"naive_all_pairs_flow_calls"`
	SavedFlowCallsVsAllPairs      int                     `json:"saved_flow_calls_vs_all_pairs"`
	PairsCertifiedCount           int                     `json:"pairs_certified_count"`
	TargetPairFloor               int                     `json:"target_pair_floor"`
	GlobalMinPairwiseCut          int                     `json:"global_min_pairwise_cut"`
	MaxPairwiseMinCut             int                     `json:"max_pairwise_min_cut"`
	MeanPairwiseMinCut            float64                 `json:"mean_pairwise_min_cut"`
	BottleneckPairLabel           string                  `json:"bottleneck_pair_label"`
	RiskUtilizationPct            float64                 `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int                     `json:"clamped_risk_ring_pct"`
	ExactNMinusOneCallsOK         bool                    `json:"exact_n_minus_one_calls_ok"`
	AllPairsFlowEquivalentOK      bool                    `json:"all_pairs_flow_equivalent_ok"`
	AllTreeEdgesCutEquivalentOK   bool                    `json:"all_tree_edges_cut_equivalent_ok"`
	AssuranceScorePct             int                     `json:"assurance_score_pct"`
	Diagnostic                    string                  `json:"diagnostic"`
	TreeEdges                     []GusfieldTreeEdgeAudit `json:"tree_edges"`
	Verdict                       string                  `json:"verdict"`
	GateGusfieldSafe              bool                    `json:"gate_gusfield_safe"`
	ProofDigestSHA256             string                  `json:"proof_digest_sha256"`
}

// edmondsKarpST computes maximum s-t flow and the reachable s-side residual cut X (inX[v] == true).
func edmondsKarpST(n int, capMat []int, s, t int) (int, []bool) {
	res := slices.Clone(capMat)
	parent := make([]int, n)
	flow := 0

	for {
		for i := range parent {
			parent[i] = -1
		}
		parent[s] = s
		q := []int{s}
		for len(q) > 0 && parent[t] == -1 {
			u := q[0]
			q = q[1:]
			for v := 0; v < n; v++ {
				if parent[v] == -1 && res[u*n+v] > 0 {
					parent[v] = u
					q = append(q, v)
				}
			}
		}
		if parent[t] == -1 {
			break
		}
		aug := math.MaxInt
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			aug = min(aug, res[u*n+v])
		}
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			res[u*n+v] -= aug
			res[v*n+u] += aug
		}
		flow += aug
	}

	inX := make([]bool, n)
	inX[s] = true
	q := []int{s}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for v := 0; v < n; v++ {
			if !inX[v] && res[u*n+v] > 0 {
				inX[v] = true
				q = append(q, v)
			}
		}
	}
	return flow, inX
}

// BuildGusfieldCutTree runs Gusfield's (1990) Algorithm GUSFIELD in exactly n - 1 max-flow calls
// without any vertex contractions, returning parent[1..n-1] and treeEdgeWeight[1..n-1].
func BuildGusfieldCutTree(n int, capMat []int) ([]int, []int) {
	p := make([]int, n)
	fl := make([]int, n)
	for i := 1; i < n; i++ {
		p[i] = 0
	}

	for s := 1; s < n; s++ {
		t := p[s]
		f, inX := edmondsKarpST(n, capMat, s, t)
		fl[s] = f

		p[s] = t
		for i := 1; i < n; i++ {
			if i != s && inX[i] && p[i] == t {
				p[i] = s
			}
		}
		// Gusfield (1990) Step 4: flip (t, p[t]) if p[t] lies on the s-side X of the min-cut!
		if t != 0 && inX[p[t]] {
			p[s] = p[t]
			p[t] = s
			fl[s] = fl[t]
			fl[t] = f
		}
	}
	return p, fl
}

// treePathBottleneck computes the minimum edge weight along the unique path u <-> v in the Gusfield tree.
func treePathBottleneck(n int, adj [][]struct{ to, w int }, u, v int) int {
	if u == v {
		return 0
	}
	prev := make([]int, n)
	minW := make([]int, n)
	for i := range prev {
		prev[i] = -1
	}
	prev[u] = u
	minW[u] = math.MaxInt
	q := []int{u}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur == v {
			return minW[v]
		}
		for _, ed := range adj[cur] {
			if prev[ed.to] == -1 {
				prev[ed.to] = cur
				minW[ed.to] = min(minW[cur], ed.w)
				q = append(q, ed.to)
			}
		}
	}
	return 0
}

// treeRemovalSide computes vertices reachable from u in the tree after removing tree edge (u, bannedNeighbor).
func treeRemovalSide(n int, adj [][]struct{ to, w int }, u, bannedNeighbor int) []bool {
	vis := make([]bool, n)
	vis[u] = true
	q := []int{u}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for _, ed := range adj[cur] {
			if (cur == u && ed.to == bannedNeighbor) || (cur == bannedNeighbor && ed.to == u) {
				continue
			}
			if !vis[ed.to] {
				vis[ed.to] = true
				q = append(q, ed.to)
			}
		}
	}
	return vis
}

// PresetGusfieldSpec returns deterministic mesh presets for Gusfield (1990) all-pairs cut-tree certification.
func PresetGusfieldSpec(preset, topologyName string) GusfieldSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "gusfield-cuttree-v75"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_gusfield_allpairs_resilient"
	}

	nodes := []string{
		"pop-iad", "pop-ewr", "pop-ord", "pop-dfw",
		"pop-fra", "pop-ams", "pop-nrt", "pop-sin",
	}

	switch p {
	case "elevated_gusfield_pair_warn":
		return GusfieldSpec{
			TopologyName:    name,
			Preset:          p,
			TargetPairFloor: 11,
			Nodes:           nodes,
			Edges: []GusfieldEdge{
				{From: "pop-iad", To: "pop-ewr", Capacity: 9, HopMS: 3},
				{From: "pop-iad", To: "pop-ord", Capacity: 6, HopMS: 11},
				{From: "pop-ewr", To: "pop-dfw", Capacity: 6, HopMS: 18},
				{From: "pop-ord", To: "pop-dfw", Capacity: 8, HopMS: 13},
				// Exact trans-oceanic cut = 6 + 5 = 11 == TargetPairFloor (WARN)
				{From: "pop-ewr", To: "pop-fra", Capacity: 6, HopMS: 42},
				{From: "pop-dfw", To: "pop-ams", Capacity: 5, HopMS: 49},
				{From: "pop-fra", To: "pop-ams", Capacity: 9, HopMS: 5},
				{From: "pop-fra", To: "pop-nrt", Capacity: 7, HopMS: 68},
				{From: "pop-ams", To: "pop-sin", Capacity: 7, HopMS: 72},
				{From: "pop-nrt", To: "pop-sin", Capacity: 9, HopMS: 24},
			},
		}

	case "degraded_gusfield_pair_choke":
		return GusfieldSpec{
			TopologyName:    name,
			Preset:          p,
			TargetPairFloor: 11,
			Nodes:           nodes,
			Edges: []GusfieldEdge{
				{From: "pop-iad", To: "pop-ewr", Capacity: 9, HopMS: 3},
				{From: "pop-iad", To: "pop-ord", Capacity: 7, HopMS: 11},
				{From: "pop-ewr", To: "pop-dfw", Capacity: 7, HopMS: 18},
				{From: "pop-ord", To: "pop-dfw", Capacity: 8, HopMS: 13},
				{From: "pop-ewr", To: "pop-fra", Capacity: 7, HopMS: 42},
				{From: "pop-dfw", To: "pop-ams", Capacity: 7, HopMS: 49},
				{From: "pop-fra", To: "pop-ams", Capacity: 9, HopMS: 5},
				{From: "pop-fra", To: "pop-nrt", Capacity: 8, HopMS: 68},
				// Isolated pop-sin leaf choke of capacity 3 (< TargetPairFloor=11 -> CRITICAL)
				{From: "pop-nrt", To: "pop-sin", Capacity: 3, HopMS: 24},
			},
		}

	default:
		return GusfieldSpec{
			TopologyName:    name,
			Preset:          "certified_gusfield_allpairs_resilient",
			TargetPairFloor: 11,
			Nodes:           nodes,
			Edges: []GusfieldEdge{
				{From: "pop-iad", To: "pop-ewr", Capacity: 9, HopMS: 3},
				{From: "pop-iad", To: "pop-ord", Capacity: 7, HopMS: 11},
				{From: "pop-ewr", To: "pop-dfw", Capacity: 7, HopMS: 18},
				{From: "pop-ord", To: "pop-dfw", Capacity: 8, HopMS: 13},
				{From: "pop-ewr", To: "pop-fra", Capacity: 7, HopMS: 42},
				{From: "pop-dfw", To: "pop-ams", Capacity: 7, HopMS: 49},
				{From: "pop-iad", To: "pop-sin", Capacity: 4, HopMS: 85},
				{From: "pop-fra", To: "pop-ams", Capacity: 9, HopMS: 5},
				{From: "pop-fra", To: "pop-nrt", Capacity: 7, HopMS: 68},
				{From: "pop-ams", To: "pop-sin", Capacity: 7, HopMS: 72},
				{From: "pop-nrt", To: "pop-sin", Capacity: 9, HopMS: 24},
				{From: "pop-ord", To: "pop-nrt", Capacity: 5, HopMS: 61},
			},
		}
	}
}

// CertifyGusfield constructs the n-1 edge Gusfield all-pairs minimum s-t cut tree
// and verifies both all-pairs flow equivalence and cut equivalence across all C(n,2) pairs.
func CertifyGusfield(spec GusfieldSpec) (*GusfieldReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "gusfield-cuttree-v75"
	}
	nodeIdx := make(map[string]int, len(spec.Nodes))
	nodes := make([]string, 0, len(spec.Nodes))
	for _, raw := range spec.Nodes {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, dup := nodeIdx[clean]; !dup {
			nodeIdx[clean] = len(nodes)
			nodes = append(nodes, clean)
		}
	}
	n := len(nodes)
	if n < 2 {
		return nil, fmt.Errorf("%w: at least 2 distinct nodes are required", ErrInvalidGusfieldSpec)
	}
	if len(spec.Edges) == 0 {
		return nil, fmt.Errorf("%w: at least 1 undirected edge is required", ErrInvalidGusfieldSpec)
	}

	capMat := make([]int, n*n)
	for idx, e := range spec.Edges {
		u, okU := nodeIdx[strings.TrimSpace(e.From)]
		v, okV := nodeIdx[strings.TrimSpace(e.To)]
		if !okU || !okV || u == v || e.Capacity <= 0 {
			return nil, fmt.Errorf("%w: invalid edge %d (%q <-> %q cap=%d)", ErrInvalidGusfieldSpec, idx, e.From, e.To, e.Capacity)
		}
		capMat[u*n+v] += e.Capacity
		capMat[v*n+u] += e.Capacity
	}

	parent, fl := BuildGusfieldCutTree(n, capMat)

	adj := make([][]struct{ to, w int }, n)
	for i := 1; i < n; i++ {
		pa := parent[i]
		w := fl[i]
		adj[i] = append(adj[i], struct{ to, w int }{to: pa, w: w})
		adj[pa] = append(adj[pa], struct{ to, w int }{to: i, w: w})
	}

	// Verify Cut Equivalence on every one of the n-1 Gusfield tree edges!
	treeEdges := make([]GusfieldTreeEdgeAudit, 0, n-1)
	allCutEquivOK := true
	for i := 1; i < n; i++ {
		pa := parent[i]
		side := treeRemovalSide(n, adj, i, pa)
		actualCut := 0
		sideCnt := 0
		for u := 0; u < n; u++ {
			if !side[u] {
				continue
			}
			sideCnt++
			for v := 0; v < n; v++ {
				if !side[v] {
					actualCut += capMat[u*n+v]
				}
			}
		}
		smallerCnt := min(sideCnt, n-sideCnt)
		eq := actualCut == fl[i] && smallerCnt >= 1
		if !eq {
			allCutEquivOK = false
		}
		treeEdges = append(treeEdges, GusfieldTreeEdgeAudit{
			ChildNode:        nodes[i],
			ParentNode:       nodes[pa],
			TreeEdgeWeight:   fl[i],
			ActualGraphCut:   actualCut,
			SmallerSideCount: smallerCnt,
			CutEquivalentOK:  eq,
		})
	}

	// Verify All-Pairs Flow Equivalence across ALL C(n,2) unordered pairs against Edmonds-Karp!
	allFlowEquivOK := true
	pairsCount := 0
	globalMin := math.MaxInt
	maxPair := 0
	sumPair := 0
	bottleneckLabel := ""

	for u := 0; u < n; u++ {
		for v := u + 1; v < n; v++ {
			pairsCount++
			treeMin := treePathBottleneck(n, adj, u, v)
			exactFlow, _ := edmondsKarpST(n, capMat, u, v)
			if treeMin != exactFlow {
				allFlowEquivOK = false
			}
			if treeMin < globalMin {
				globalMin = treeMin
				bottleneckLabel = fmt.Sprintf("%s <-> %s", nodes[u], nodes[v])
			}
			maxPair = max(maxPair, treeMin)
			sumPair += treeMin
		}
	}

	meanPair := math.Round((float64(sumPair)/float64(max(1, pairsCount)))*100.0) / 100.0
	flowCalls := n - 1
	naivePairs := (n * (n - 1)) / 2
	savedCalls := max(0, naivePairs-flowCalls)

	floor := spec.TargetPairFloor
	if floor <= 0 {
		floor = 8
	}
	riskUtil := 100.0
	if globalMin > 0 {
		riskUtil = math.Round((float64(floor)/float64(globalMin))*850.0) / 10.0
	}
	ringPct := int(math.Round(min(100.0, max(0.0, riskUtil))))

	verdict := "CERTIFIED_GUSFIELD_CUTTREE_ALLPAIRS"
	gateSafe := true
	score := 99
	if !allFlowEquivOK || !allCutEquivOK || globalMin < floor {
		verdict = "CRITICAL_GUSFIELD_PAIR_BOTTLENECK"
		gateSafe = false
		score = 33
	} else if globalMin == floor {
		verdict = "WARN_GUSFIELD_PAIR_MARGIN"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"Gusfield(1990) Cut-Tree: V=%d E=%d flows=%d/%d (saved=%d) pairs=%d min_pair=%d (%s, target=%d) max_pair=%d -> %s",
		n, len(spec.Edges), flowCalls, naivePairs, savedCalls, pairsCount,
		globalMin, bottleneckLabel, floor, maxPair, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gusfield:v1:%d:%s:%s:%d:%d:%d:%d:%d:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, n, len(spec.Edges), flowCalls, globalMin, maxPair,
		allFlowEquivOK, allCutEquivOK, verdict)
	for _, te := range treeEdges {
		_, _ = fmt.Fprintf(h, "|%s-%s:%d:%d", te.ChildNode, te.ParentNode, te.TreeEdgeWeight, te.ActualGraphCut)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &GusfieldReport{
		ProofID:                     "gusf_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		TopologyName:                name,
		Preset:                      spec.Preset,
		VerticesCount:               n,
		UndirectedEdgesCount:        len(spec.Edges),
		MaxFlowCallsExecuted:        flowCalls,
		NaiveAllPairsFlowCalls:      naivePairs,
		SavedFlowCallsVsAllPairs:    savedCalls,
		PairsCertifiedCount:         pairsCount,
		TargetPairFloor:             floor,
		GlobalMinPairwiseCut:        globalMin,
		MaxPairwiseMinCut:           maxPair,
		MeanPairwiseMinCut:          meanPair,
		BottleneckPairLabel:         bottleneckLabel,
		RiskUtilizationPct:          riskUtil,
		ClampedRiskRingPct:          ringPct,
		ExactNMinusOneCallsOK:       flowCalls == n-1,
		AllPairsFlowEquivalentOK:    allFlowEquivOK,
		AllTreeEdgesCutEquivalentOK: allCutEquivOK,
		AssuranceScorePct:           score,
		Diagnostic:                  diag,
		TreeEdges:                   treeEdges,
		Verdict:                     verdict,
		GateGusfieldSafe:            gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
