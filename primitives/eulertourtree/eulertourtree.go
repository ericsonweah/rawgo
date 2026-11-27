// Package eulertourtree implements Henzinger-King (JACM 1999) Dynamic Euler-Tour
// Subtree-Aggregate Forests over implicit Splay sequence BSTs (481st RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package eulertourtree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// EulerTourOp defines one dynamic Link, Cut, UpdateLoad, or QueryComponent operation.
type EulerTourOp struct {
	Kind    string `json:"kind"` // "link", "cut", "update_load", "query_component"
	U       int    `json:"u"`
	V       int    `json:"v"`
	NewLoad int    `json:"new_load,omitempty"`
	Label   string `json:"label,omitempty"`
}

// EulerTourSpec configures a Henzinger-King Dynamic Euler-Tour Forest certification run.
type EulerTourSpec struct {
	ForestName      string        `json:"forest_name"`
	Preset          string        `json:"preset"`
	VertexNames     []string      `json:"vertex_names"`
	InitialLoads    []int         `json:"initial_loads"`
	Operations      []EulerTourOp `json:"operations"`
	MaxSplitJoinCap int           `json:"max_split_join_cap"`
}

// EulerTourComponentAudit records one dynamic O(log V) component/subtree aggregate query.
type EulerTourComponentAudit struct {
	QueryLabel           string `json:"query_label"`
	ConnectedUV          bool   `json:"connected_uv"`
	ComponentVerticesK   int    `json:"component_vertices_k"`
	TourSequenceNodes3K2 int    `json:"tour_sequence_nodes_3k2"`
	SubtreeLoadSum       int    `json:"subtree_load_sum"`
	SubtreePeakLoad      int    `json:"subtree_peak_load"`
}

// EulerTourReport summarizes a Henzinger-King Dynamic Euler-Tour Forest proof.
type EulerTourReport struct {
	ProofID                   string                    `json:"proof_id"`
	ForestName                string                    `json:"forest_name"`
	Preset                    string                    `json:"preset"`
	VerticesCount             int                       `json:"vertices_count"`
	DynamicLinksApplied       int                       `json:"dynamic_links_applied"`
	DynamicCutsApplied        int                       `json:"dynamic_cuts_applied"`
	LoadUpdatesApplied        int                       `json:"load_updates_applied"`
	ComponentQueriesVerified  int                       `json:"component_queries_verified"`
	TotalSplitJoinOps         int                       `json:"total_split_join_ops"`
	TotalSplayRotations       int                       `json:"total_splay_rotations"`
	MaxSplitJoinCap           int                       `json:"max_split_join_cap"`
	ActiveComponentsCount     int                       `json:"active_components_count"`
	SplitJoinUtilizationPct   float64                   `json:"split_join_utilization_pct"`
	ClampedChurnRingPct       int                       `json:"clamped_churn_ring_pct"`
	TourLength3KMinus2OK      bool                      `json:"tour_length_3k_minus_2_ok"`
	SubtreeAggregateOracleOK  bool                      `json:"subtree_aggregate_oracle_ok"`
	AcyclicForestComponentsOK bool                      `json:"acyclic_forest_components_ok"`
	AssuranceScorePct         int                       `json:"assurance_score_pct"`
	Diagnostic                string                    `json:"diagnostic"`
	ComponentAudits           []EulerTourComponentAudit `json:"component_audits"`
	Verdict                   string                    `json:"verdict"`
	GateEulerTourSafe         bool                      `json:"gate_euler_tour_safe"`
	ProofDigestSHA256         string                    `json:"proof_digest_sha256"`
}

type etNode struct {
	left, right, parent *etNode
	isVertex            bool
	vertexID            int
	arcFrom, arcTo      int
	selfLoad            int
	seqSize             int
	vertCount           int
	loadSum             int
	maxLoad             int
}

func (n *etNode) pull() {
	if n == nil {
		return
	}
	sz := 1
	vc := 0
	ls := 0
	mx := 0
	if n.isVertex {
		vc = 1
		ls = n.selfLoad
		mx = n.selfLoad
	}
	if n.left != nil {
		sz += n.left.seqSize
		vc += n.left.vertCount
		ls += n.left.loadSum
		if n.left.maxLoad > mx {
			mx = n.left.maxLoad
		}
	}
	if n.right != nil {
		sz += n.right.seqSize
		vc += n.right.vertCount
		ls += n.right.loadSum
		if n.right.maxLoad > mx {
			mx = n.right.maxLoad
		}
	}
	n.seqSize = sz
	n.vertCount = vc
	n.loadSum = ls
	n.maxLoad = mx
}

type eulerForest struct {
	vNodes        []*etNode
	arcs          map[[2]int]*etNode
	adj           []map[int]bool
	loads         []int
	splayRots     int
	splitJoinCnt  int
}

func newEulerForest(loads []int) *eulerForest {
	v := len(loads)
	ef := &eulerForest{
		vNodes: make([]*etNode, v),
		arcs:   make(map[[2]int]*etNode),
		adj:    make([]map[int]bool, v),
		loads:  make([]int, v),
	}
	for i := 0; i < v; i++ {
		ef.loads[i] = loads[i]
		ef.adj[i] = make(map[int]bool)
		nd := &etNode{
			isVertex: true,
			vertexID: i,
			selfLoad: loads[i],
		}
		nd.pull()
		ef.vNodes[i] = nd
	}
	return ef
}

func (ef *eulerForest) rotate(x *etNode) {
	p := x.parent
	g := p.parent
	if p.left == x {
		p.left = x.right
		if x.right != nil {
			x.right.parent = p
		}
		x.right = p
	} else {
		p.right = x.left
		if x.left != nil {
			x.left.parent = p
		}
		x.left = p
	}
	p.parent = x
	x.parent = g
	if g != nil {
		if g.left == p {
			g.left = x
		} else if g.right == p {
			g.right = x
		}
	}
	p.pull()
	x.pull()
	ef.splayRots++
}

func (ef *eulerForest) splay(x *etNode) {
	if x == nil {
		return
	}
	for x.parent != nil {
		p := x.parent
		g := p.parent
		if g == nil {
			ef.rotate(x)
		} else if (g.left == p) == (p.left == x) {
			ef.rotate(p)
			ef.rotate(x)
		} else {
			ef.rotate(x)
			ef.rotate(x)
		}
	}
	x.pull()
}

func (ef *eulerForest) rootOf(x *etNode) *etNode {
	ef.splay(x)
	cur := x
	for cur.left != nil {
		cur = cur.left
	}
	ef.splay(cur)
	return cur
}

func (ef *eulerForest) sameTree(u, v int) bool {
	if u == v {
		return true
	}
	return ef.rootOf(ef.vNodes[u]) == ef.rootOf(ef.vNodes[v])
}

// rankOf returns 0-based in-order position of x inside its Euler tour Splay sequence.
func (ef *eulerForest) rankOf(x *etNode) int {
	ef.splay(x)
	if x.left != nil {
		return x.left.seqSize
	}
	return 0
}

// join concatenates sequence a followed by sequence b (disjoint Splay trees).
func (ef *eulerForest) join(a, b *etNode) *etNode {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	ef.splitJoinCnt++
	ef.splay(a)
	rightmost := a
	for rightmost.right != nil {
		rightmost = rightmost.right
	}
	ef.splay(rightmost)
	ef.splay(b)
	rightmost.right = b
	b.parent = rightmost
	rightmost.pull()
	return rightmost
}

// splitBefore detaches everything strictly before x into left, and x..end into right.
func (ef *eulerForest) splitBefore(x *etNode) (left, right *etNode) {
	ef.splitJoinCnt++
	ef.splay(x)
	left = x.left
	if left != nil {
		left.parent = nil
		x.left = nil
		x.pull()
	}
	return left, x
}

// splitAfter detaches start..x into left, and everything strictly after x into right.
func (ef *eulerForest) splitAfter(x *etNode) (left, right *etNode) {
	ef.splitJoinCnt++
	ef.splay(x)
	right = x.right
	if right != nil {
		right.parent = nil
		x.right = nil
		x.pull()
	}
	return x, right
}

// reroot cyclically shifts the Euler tour of u's component so vNodes[u] is the first element.
func (ef *eulerForest) reroot(u int) *etNode {
	vu := ef.vNodes[u]
	prefix, suffix := ef.splitBefore(vu)
	return ef.join(suffix, prefix)
}

func (ef *eulerForest) link(u, v int) bool {
	if u == v || ef.sameTree(u, v) {
		return false
	}
	tu := ef.reroot(u)
	tv := ef.reroot(v)
	arcUV := &etNode{arcFrom: u, arcTo: v}
	arcUV.pull()
	arcVU := &etNode{arcFrom: v, arcTo: u}
	arcVU.pull()
	ef.arcs[[2]int{u, v}] = arcUV
	ef.arcs[[2]int{v, u}] = arcVU
	ef.adj[u][v] = true
	ef.adj[v][u] = true
	ef.join(ef.join(tu, arcUV), ef.join(tv, arcVU))
	return true
}

func (ef *eulerForest) cut(u, v int) bool {
	arcUV := ef.arcs[[2]int{u, v}]
	arcVU := ef.arcs[[2]int{v, u}]
	if arcUV == nil || arcVU == nil {
		return false
	}
	first, second := arcUV, arcVU
	if ef.rankOf(arcVU) < ef.rankOf(arcUV) {
		first, second = arcVU, arcUV
	}
	// Sequence is [L, first, M, second, R] -> M is inner tour; join(R, L) is outer tour!
	L, rest1 := ef.splitBefore(first)
	_, afterFirst := ef.splitAfter(rest1) // detaches first from M..R; note rest1 == first
	_ = afterFirst
	M, rest2 := ef.splitBefore(second)
	_, R := ef.splitAfter(rest2) // detaches second from R
	_ = M
	ef.join(R, L)

	delete(ef.arcs, [2]int{u, v})
	delete(ef.arcs, [2]int{v, u})
	delete(ef.adj[u], v)
	delete(ef.adj[v], u)
	return true
}

func (ef *eulerForest) updateLoad(u, newLoad int) {
	vu := ef.vNodes[u]
	ef.splay(vu)
	vu.selfLoad = newLoad
	vu.pull()
	ef.loads[u] = newLoad
}

func (ef *eulerForest) queryComponent(u int) (vertK, seqLen, loadSum, maxLoad int) {
	vu := ef.vNodes[u]
	ef.splay(vu)
	return vu.vertCount, vu.seqSize, vu.loadSum, vu.maxLoad
}

func (ef *eulerForest) bfsComponentOracle(start int) (vertK, edgesCnt, loadSum, maxLoad int, visited map[int]bool) {
	visited = map[int]bool{start: true}
	q := []int{start}
	degSum := 0
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		vertK++
		loadSum += ef.loads[cur]
		if vertK == 1 || ef.loads[cur] > maxLoad {
			maxLoad = ef.loads[cur]
		}
		degSum += len(ef.adj[cur])
		for nb := range ef.adj[cur] {
			if !visited[nb] {
				visited[nb] = true
				q = append(q, nb)
			}
		}
	}
	return vertK, degSum / 2, loadSum, maxLoad, visited
}

// PresetEulerTourSpec returns deterministic Henzinger-King Dynamic Euler-Tour presets.
func PresetEulerTourSpec(preset, forestName string) EulerTourSpec {
	name := strings.TrimSpace(forestName)
	if name == "" {
		name = "euler-tour-v69"
	}
	sites := []string{
		"iad-core-0", "ewr-edge-1", "ord-hub-2", "dfw-spoke-3",
		"sjc-west-4", "sea-pop-5", "fra-eu-6", "ams-eu-7",
		"lhr-uk-8", "nrt-apac-9", "sin-edge-10", "syd-anz-11",
	}
	loads := []int{42, 28, 35, 19, 31, 24, 46, 29, 33, 38, 27, 22}

	baseOps := []EulerTourOp{
		{Kind: "link", U: 0, V: 1},
		{Kind: "link", U: 0, V: 2},
		{Kind: "link", U: 2, V: 3},
		{Kind: "link", U: 1, V: 4},
		{Kind: "link", U: 4, V: 5},
		{Kind: "link", U: 6, V: 7},
		{Kind: "link", U: 6, V: 8},
		{Kind: "link", U: 7, V: 9},
		{Kind: "link", U: 9, V: 10},
		{Kind: "link", U: 10, V: 11},
		{Kind: "link", U: 2, V: 6},
		{Kind: "update_load", U: 6, NewLoad: 54},
		{Kind: "query_component", U: 0, V: 10, Label: "iad-core-0 <-> sin-edge-10"},
		{Kind: "cut", U: 2, V: 6},
		{Kind: "link", U: 4, V: 8},
		{Kind: "update_load", U: 9, NewLoad: 49},
		{Kind: "query_component", U: 3, V: 11, Label: "dfw-spoke-3 <-> syd-anz-11"},
		{Kind: "cut", U: 9, V: 10},
		{Kind: "query_component", U: 0, V: 9, Label: "iad-core-0 <-> nrt-apac-9"},
		{Kind: "query_component", U: 10, V: 11, Label: "sin-edge-10 <-> syd-anz-11"},
	}

	switch strings.TrimSpace(preset) {
	case "subtree_cut_rejoin_near_cap_warn":
		ops := append([]EulerTourOp{}, baseOps...)
		for r := 0; r < 5; r++ {
			ops = append(ops,
				EulerTourOp{Kind: "link", U: 9, V: 10},
				EulerTourOp{Kind: "cut", U: 4, V: 8},
				EulerTourOp{Kind: "link", U: 3, V: 7},
				EulerTourOp{Kind: "query_component", U: 0, V: 11, Label: fmt.Sprintf("reroute-wave-%d", r+1)},
				EulerTourOp{Kind: "cut", U: 3, V: 7},
				EulerTourOp{Kind: "link", U: 4, V: 8},
				EulerTourOp{Kind: "cut", U: 9, V: 10},
			)
		}
		return EulerTourSpec{
			ForestName:      name,
			Preset:          "subtree_cut_rejoin_near_cap_warn",
			VertexNames:     sites,
			InitialLoads:    loads,
			Operations:      ops,
			MaxSplitJoinCap: 290,
		}
	case "adversarial_tour_churn_cap_breach":
		ops := append([]EulerTourOp{}, baseOps...)
		for r := 0; r < 9; r++ {
			ops = append(ops,
				EulerTourOp{Kind: "link", U: 9, V: 10},
				EulerTourOp{Kind: "cut", U: 0, V: 2},
				EulerTourOp{Kind: "link", U: 3, V: 11},
				EulerTourOp{Kind: "cut", U: 4, V: 8},
				EulerTourOp{Kind: "link", U: 0, V: 2},
				EulerTourOp{Kind: "cut", U: 3, V: 11},
				EulerTourOp{Kind: "link", U: 4, V: 8},
				EulerTourOp{Kind: "cut", U: 9, V: 10},
			)
		}
		return EulerTourSpec{
			ForestName:      name,
			Preset:          "adversarial_tour_churn_cap_breach",
			VertexNames:     sites,
			InitialLoads:    loads,
			Operations:      ops,
			MaxSplitJoinCap: 220,
		}
	default:
		return EulerTourSpec{
			ForestName:      name,
			Preset:          "certified_euler_tour_henzinger_king_optimal",
			VertexNames:     sites,
			InitialLoads:    loads,
			Operations:      baseOps,
			MaxSplitJoinCap: 260,
		}
	}
}

// CertifyEulerTourTree executes dynamic Euler-Tour forest operations and verifies Henzinger-King invariants.
func CertifyEulerTourTree(spec EulerTourSpec) (*EulerTourReport, error) {
	name := strings.TrimSpace(spec.ForestName)
	if name == "" {
		return nil, errors.New("eulertourtree: forest_name is required")
	}
	vCount := len(spec.VertexNames)
	if vCount < 2 || len(spec.InitialLoads) != vCount {
		return nil, errors.New("eulertourtree: vertex_names and matching initial_loads (>=2) are required")
	}
	capSJ := spec.MaxSplitJoinCap
	if capSJ <= 0 {
		capSJ = 260
	}

	ef := newEulerForest(spec.InitialLoads)
	linksCnt := 0
	cutsCnt := 0
	updatesCnt := 0
	queriesCnt := 0
	tourLenOK := true
	aggOracleOK := true
	acyclicOK := true
	var audits []EulerTourComponentAudit

	for _, op := range spec.Operations {
		if op.U < 0 || op.U >= vCount || op.V < 0 || op.V >= vCount {
			return nil, fmt.Errorf("eulertourtree: vertex index out of range in %+v", op)
		}
		switch op.Kind {
		case "link":
			if ef.link(op.U, op.V) {
				linksCnt++
			}
		case "cut":
			if ef.cut(op.U, op.V) {
				cutsCnt++
			}
		case "update_load":
			ef.updateLoad(op.U, op.NewLoad)
			updatesCnt++
		case "query_component":
			queriesCnt++
			conn := ef.sameTree(op.U, op.V)
			vk, seqLen, lSum, lMax := ef.queryComponent(op.U)
			bVK, bEdges, bSum, bMax, vis := ef.bfsComponentOracle(op.U)
			if seqLen != 3*vk-2 {
				tourLenOK = false
			}
			if conn != vis[op.V] || vk != bVK || lSum != bSum || lMax != bMax {
				aggOracleOK = false
			}
			if bEdges != bVK-1 {
				acyclicOK = false
			}
			lbl := op.Label
			if lbl == "" {
				lbl = fmt.Sprintf("%s <-> %s", spec.VertexNames[op.U], spec.VertexNames[op.V])
			}
			audits = append(audits, EulerTourComponentAudit{
				QueryLabel:           lbl,
				ConnectedUV:          conn,
				ComponentVerticesK:   vk,
				TourSequenceNodes3K2: seqLen,
				SubtreeLoadSum:       lSum,
				SubtreePeakLoad:      lMax,
			})
		default:
			return nil, fmt.Errorf("eulertourtree: unknown operation kind %q", op.Kind)
		}
	}

	// Snapshot workload churn counters BEFORE full-forest post-audit sweep!
	workloadSplitJoins := ef.splitJoinCnt
	workloadSplayRots := ef.splayRots

	seenGlobal := make(map[int]bool, vCount)
	components := 0
	totalEdges := 0
	for i := 0; i < vCount; i++ {
		totalEdges += len(ef.adj[i])
		if !seenGlobal[i] {
			components++
			vk, seqLen, lSum, lMax := ef.queryComponent(i)
			bVK, bEdges, bSum, bMax, vis := ef.bfsComponentOracle(i)
			if seqLen != 3*vk-2 {
				tourLenOK = false
			}
			if vk != bVK || lSum != bSum || lMax != bMax {
				aggOracleOK = false
			}
			if bEdges != bVK-1 {
				acyclicOK = false
			}
			for m := range vis {
				seenGlobal[m] = true
			}
		}
	}
	totalEdges /= 2
	if components != vCount-totalEdges {
		acyclicOK = false
	}

	utilPct := (float64(workloadSplitJoins) * 100.0) / float64(capSJ)
	ringPct := int(utilPct + 0.5)
	if ringPct < 0 {
		ringPct = 0
	} else if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_EULER_TOUR_SUBTREE_OPTIMAL"
	safe := true
	if !tourLenOK || !aggOracleOK || !acyclicOK || workloadSplitJoins > capSJ {
		verdict = "BREACH_EULER_TOUR_CHURN_EXCEEDED"
		safe = false
	} else if utilPct >= 75.0 {
		verdict = "WARN_EULER_TOUR_REJOIN_NEAR_CAP"
		safe = true
	}

	assurance := 100
	if !safe {
		assurance = 28
	} else if verdict == "WARN_EULER_TOUR_REJOIN_NEAR_CAP" {
		assurance = 85
	}

	diag := fmt.Sprintf("Henzinger-King Euler-Tour %s on %s: V=%d, links=%d, cuts=%d, splitJoins=%d/%d, rots=%d, components=%d.",
		verdict, name, vCount, linksCnt, cutsCnt, workloadSplitJoins, capSJ, workloadSplayRots, components)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, vCount, linksCnt, cutsCnt, workloadSplitJoins, tourLenOK, aggOracleOK, acyclicOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &EulerTourReport{
		ProofID:                   "ett_" + digest[:12],
		ForestName:                name,
		Preset:                    spec.Preset,
		VerticesCount:             vCount,
		DynamicLinksApplied:       linksCnt,
		DynamicCutsApplied:        cutsCnt,
		LoadUpdatesApplied:        updatesCnt,
		ComponentQueriesVerified:  queriesCnt,
		TotalSplitJoinOps:         workloadSplitJoins,
		TotalSplayRotations:       workloadSplayRots,
		MaxSplitJoinCap:           capSJ,
		ActiveComponentsCount:     components,
		SplitJoinUtilizationPct:   utilPct,
		ClampedChurnRingPct:       ringPct,
		TourLength3KMinus2OK:      tourLenOK,
		SubtreeAggregateOracleOK:  aggOracleOK,
		AcyclicForestComponentsOK: acyclicOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		ComponentAudits:           audits,
		Verdict:                   verdict,
		GateEulerTourSafe:         safe,
		ProofDigestSHA256:         digest,
	}, nil
}
