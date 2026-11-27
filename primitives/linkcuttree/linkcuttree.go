// Package linkcuttree implements Sleator & Tarjan's (JCSS 1983) Dynamic Link-Cut Trees
// (477th RawGo Primitive) with preferred-path auxiliary Splay trees, Evert lazy reversal,
// and dynamic Link/Cut/PathQuery routing verification in 100% Go standard library.
package linkcuttree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// LinkCutOp defines one dynamic Link, Cut, UpdateWeight, or PathQuery operation.
type LinkCutOp struct {
	Kind      string `json:"kind"` // "link", "cut", "weight", "query"
	U         int    `json:"u"`
	V         int    `json:"v"`
	NewWeight int    `json:"new_weight,omitempty"`
}

// LinkCutSpec configures a Sleator-Tarjan Dynamic Link-Cut Forest certification run.
type LinkCutSpec struct {
	ForestName      string      `json:"forest_name"`
	Preset          string      `json:"preset"`
	NodeWeights     []int       `json:"node_weights"`
	NodeLabels      []string    `json:"node_labels"`
	Operations      []LinkCutOp `json:"operations"`
	MaxSplayRotsCap int         `json:"max_splay_rots_cap"`
}

// LinkCutPathAudit captures one dynamic path query cross-checked against BFS tree-path oracle.
type LinkCutPathAudit struct {
	QueryLabel        string `json:"query_label"`
	Connected         bool   `json:"connected"`
	PathSumLatencyMS  int    `json:"path_sum_latency_ms"`
	PathBottleneckMS  int    `json:"path_bottleneck_ms"`
	SplayRotsIncurred int    `json:"splay_rots_incurred"`
}

// LinkCutReport certifies Sleator-Tarjan Link/Cut/Evert correctness, forest acyclicity, and splay rotation budget.
type LinkCutReport struct {
	ProofID                   string             `json:"proof_id"`
	ForestName                string             `json:"forest_name"`
	Preset                    string             `json:"preset"`
	VerticesCount             int                `json:"vertices_count"`
	DynamicLinksApplied       int                `json:"dynamic_links_applied"`
	DynamicCutsApplied        int                `json:"dynamic_cuts_applied"`
	PathQueriesVerified       int                `json:"path_queries_verified"`
	TotalAccessCalls          int                `json:"total_access_calls"`
	TotalSplayRotations       int                `json:"total_splay_rotations"`
	MaxSplayRotsCap           int                `json:"max_splay_rots_cap"`
	ActiveForestTreesCount    int                `json:"active_forest_trees_count"`
	SplayUtilizationPct       float64            `json:"splay_utilization_pct"`
	ClampedSplayRingPct       int                `json:"clamped_splay_ring_pct"`
	AcyclicForestInvariantOK  bool               `json:"acyclic_forest_invariant_ok"`
	SplayPathAggExactOK       bool               `json:"splay_path_agg_exact_ok"`
	ConnectedComponentsSyncOK bool               `json:"connected_components_sync_ok"`
	AssuranceScorePct         int                `json:"assurance_score_pct"`
	Diagnostic                string             `json:"diagnostic"`
	PathAudits                []LinkCutPathAudit `json:"path_audits"`
	Verdict                   string             `json:"verdict"`
	GateLinkCutSafe           bool               `json:"gate_link_cut_safe"`
	ProofDigestSHA256         string             `json:"proof_digest_sha256"`
}

type lcNode struct {
	id     int
	weight int
	subSum int
	subMax int
	rev    bool
	ch     [2]*lcNode
	p      *lcNode
}

// Forest implements Sleator-Tarjan Link-Cut Trees over vertices 0..n-1.
type Forest struct {
	nodes       []*lcNode
	accessCalls int
	splayRots   int
}

// NewForest creates an n-vertex Link-Cut forest with initial per-vertex weights.
func NewForest(weights []int) *Forest {
	f := &Forest{nodes: make([]*lcNode, len(weights))}
	for i, w := range weights {
		f.nodes[i] = &lcNode{id: i, weight: w, subSum: w, subMax: w}
	}
	return f
}

func isSplayRoot(x *lcNode) bool {
	return x.p == nil || (x.p.ch[0] != x && x.p.ch[1] != x)
}

func pushDown(x *lcNode) {
	if x == nil || !x.rev {
		return
	}
	x.ch[0], x.ch[1] = x.ch[1], x.ch[0]
	if x.ch[0] != nil {
		x.ch[0].rev = !x.ch[0].rev
	}
	if x.ch[1] != nil {
		x.ch[1].rev = !x.ch[1].rev
	}
	x.rev = false
}

func pullUp(x *lcNode) {
	if x == nil {
		return
	}
	sum := x.weight
	mx := x.weight
	for d := 0; d < 2; d++ {
		if c := x.ch[d]; c != nil {
			sum += c.subSum
			if c.subMax > mx {
				mx = c.subMax
			}
		}
	}
	x.subSum = sum
	x.subMax = mx
}

func (f *Forest) rotate(x *lcNode) {
	y := x.p
	z := y.p
	dir := 0
	if y.ch[1] == x {
		dir = 1
	}
	if !isSplayRoot(y) {
		if z.ch[0] == y {
			z.ch[0] = x
		} else {
			z.ch[1] = x
		}
	}
	x.p = z
	b := x.ch[dir^1]
	y.ch[dir] = b
	if b != nil {
		b.p = y
	}
	x.ch[dir^1] = y
	y.p = x
	pullUp(y)
	pullUp(x)
	f.splayRots++
}

func (f *Forest) splay(x *lcNode) {
	var stk []*lcNode
	for cur := x; ; cur = cur.p {
		stk = append(stk, cur)
		if isSplayRoot(cur) {
			break
		}
	}
	for idx := len(stk) - 1; idx >= 0; idx-- {
		pushDown(stk[idx])
	}
	for !isSplayRoot(x) {
		y := x.p
		z := y.p
		if !isSplayRoot(y) {
			if (y.ch[0] == x) == (z.ch[0] == y) {
				f.rotate(y)
			} else {
				f.rotate(x)
			}
		}
		f.rotate(x)
	}
}

func (f *Forest) access(x *lcNode) {
	f.accessCalls++
	var last *lcNode
	for y := x; y != nil; y = y.p {
		f.splay(y)
		y.ch[1] = last
		pullUp(y)
		last = y
	}
	f.splay(x)
}

func (f *Forest) makeRoot(x *lcNode) {
	f.access(x)
	x.rev = !x.rev
	pushDown(x)
}

func (f *Forest) findRoot(x *lcNode) *lcNode {
	f.access(x)
	for x.ch[0] != nil {
		pushDown(x)
		x = x.ch[0]
	}
	f.splay(x)
	return x
}

// Connected reports whether u and v lie in the same tree of the dynamic forest.
func (f *Forest) Connected(u, v int) bool {
	if u == v {
		return true
	}
	return f.findRoot(f.nodes[u]) == f.findRoot(f.nodes[v])
}

// Link adds undirected edge (u, v) if u and v are currently disconnected.
func (f *Forest) Link(u, v int) bool {
	nu, nv := f.nodes[u], f.nodes[v]
	f.makeRoot(nu)
	if f.findRoot(nv) == nu {
		return false
	}
	nu.p = nv
	return true
}

// Cut removes undirected edge (u, v) if directly present.
func (f *Forest) Cut(u, v int) bool {
	nu, nv := f.nodes[u], f.nodes[v]
	f.makeRoot(nu)
	f.access(nv)
	if nv.ch[0] != nu || nu.ch[1] != nil {
		return false
	}
	nv.ch[0] = nil
	nu.p = nil
	pullUp(nv)
	return true
}

// SetWeight updates vertex u's weight in O(log N) amortized time.
func (f *Forest) SetWeight(u, w int) {
	nu := f.nodes[u]
	f.access(nu)
	nu.weight = w
	pullUp(nu)
}

// QueryPath returns (connected, pathSum, pathMax) along the unique tree path u..v.
func (f *Forest) QueryPath(u, v int) (bool, int, int) {
	if !f.Connected(u, v) {
		return false, 0, 0
	}
	nu, nv := f.nodes[u], f.nodes[v]
	f.makeRoot(nu)
	f.access(nv)
	return true, nv.subSum, nv.subMax
}

func bfsOraclePath(adj []map[int]bool, weights []int, u, v int) (bool, int, int) {
	if u == v {
		return true, weights[u], weights[u]
	}
	n := len(weights)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = -1
	}
	parent[u] = u
	q := []int{u}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur == v {
			sum, mx := 0, math.MinInt
			for x := v; ; x = parent[x] {
				sum += weights[x]
				if weights[x] > mx {
					mx = weights[x]
				}
				if x == u {
					break
				}
			}
			return true, sum, mx
		}
		for nb := range adj[cur] {
			if parent[nb] == -1 {
				parent[nb] = cur
				q = append(q, nb)
			}
		}
	}
	return false, 0, 0
}

// PresetLinkCutSpec returns deterministic Sleator-Tarjan Dynamic Link-Cut scenarios.
func PresetLinkCutSpec(preset, forestName string) LinkCutSpec {
	name := strings.TrimSpace(forestName)
	if name == "" {
		name = "linkcut-sleator-v68"
	}
	weights := []int{8, 12, 6, 15, 9, 11, 7, 14, 10, 13, 5, 16}
	labels := []string{
		"iad-core-0", "ewr-edge-1", "ord-hub-2", "dfw-spoke-3",
		"sjc-core-4", "sea-edge-5", "fra-core-6", "ams-edge-7",
		"lhr-hub-8", "cdg-spoke-9", "nrt-core-10", "sin-edge-11",
	}
	baseOps := []LinkCutOp{
		{Kind: "link", U: 0, V: 1}, {Kind: "link", U: 1, V: 2}, {Kind: "link", U: 2, V: 3},
		{Kind: "link", U: 0, V: 4}, {Kind: "link", U: 4, V: 5},
		{Kind: "link", U: 6, V: 7}, {Kind: "link", U: 7, V: 8}, {Kind: "link", U: 8, V: 9},
		{Kind: "link", U: 10, V: 11}, {Kind: "link", U: 5, V: 6}, {Kind: "link", U: 9, V: 10},
		{Kind: "query", U: 3, V: 11},
		{Kind: "cut", U: 5, V: 6},
		{Kind: "link", U: 2, V: 6},
		{Kind: "weight", U: 6, NewWeight: 19},
		{Kind: "query", U: 0, V: 11},
		{Kind: "cut", U: 8, V: 9},
		{Kind: "query", U: 0, V: 8},
		{Kind: "query", U: 9, V: 11},
	}

	switch strings.TrimSpace(preset) {
	case "access_reroute_rotation_near_cap_warn", "rotation_warn":
		ops := append([]LinkCutOp(nil), baseOps...)
		for r := 0; r < 6; r++ {
			ops = append(ops,
				LinkCutOp{Kind: "link", U: 8, V: 9},
				LinkCutOp{Kind: "query", U: 3, V: 11},
				LinkCutOp{Kind: "cut", U: 8, V: 9},
				LinkCutOp{Kind: "query", U: 0, V: 7},
			)
		}
		return LinkCutSpec{
			ForestName:      name,
			Preset:          "access_reroute_rotation_near_cap_warn",
			NodeWeights:     weights,
			NodeLabels:      labels,
			Operations:      ops,
			MaxSplayRotsCap: 290,
		}
	case "adversarial_flip_splay_cap_breach", "splay_breach":
		ops := append([]LinkCutOp(nil), baseOps...)
		for r := 0; r < 14; r++ {
			ops = append(ops,
				LinkCutOp{Kind: "link", U: 8, V: 9},
				LinkCutOp{Kind: "query", U: 3, V: 11},
				LinkCutOp{Kind: "cut", U: 8, V: 9},
				LinkCutOp{Kind: "query", U: 1, V: 8},
			)
		}
		return LinkCutSpec{
			ForestName:      name,
			Preset:          "adversarial_flip_splay_cap_breach",
			NodeWeights:     weights,
			NodeLabels:      labels,
			Operations:      ops,
			MaxSplayRotsCap: 180,
		}
	default:
		return LinkCutSpec{
			ForestName:      name,
			Preset:          "certified_linkcut_sleator_tarjan_optimal",
			NodeWeights:     weights,
			NodeLabels:      labels,
			Operations:      baseOps,
			MaxSplayRotsCap: 220,
		}
	}
}

// CertifyLinkCutTree executes dynamic Link/Cut/Evert/Query operations and cross-certifies against a BFS forest oracle.
func CertifyLinkCutTree(spec LinkCutSpec) (*LinkCutReport, error) {
	name := strings.TrimSpace(spec.ForestName)
	if name == "" {
		name = "linkcut-sleator-v68"
	}
	vCnt := len(spec.NodeWeights)
	if vCnt < 2 {
		return nil, errors.New("linkcuttree: at least 2 vertices are required")
	}
	rotCap := spec.MaxSplayRotsCap
	if rotCap <= 0 {
		rotCap = 220
	}

	weights := append([]int(nil), spec.NodeWeights...)
	adj := make([]map[int]bool, vCnt)
	for i := 0; i < vCnt; i++ {
		adj[i] = make(map[int]bool)
	}
	forest := NewForest(weights)

	linksOK := 0
	cutsOK := 0
	queriesOK := 0
	edgeCnt := 0
	acyclicOK := true
	aggExactOK := true

	var audits []LinkCutPathAudit
	for _, op := range spec.Operations {
		if op.U < 0 || op.U >= vCnt || (op.Kind != "weight" && (op.V < 0 || op.V >= vCnt)) {
			return nil, errors.New("linkcuttree: vertex index out of range")
		}
		switch op.Kind {
		case "link":
			oConn, _, _ := bfsOraclePath(adj, weights, op.U, op.V)
			gotLink := forest.Link(op.U, op.V)
			if gotLink == oConn {
				acyclicOK = false
			}
			if gotLink {
				adj[op.U][op.V] = true
				adj[op.V][op.U] = true
				edgeCnt++
				linksOK++
			}
		case "cut":
			hasEdge := adj[op.U][op.V]
			gotCut := forest.Cut(op.U, op.V)
			if gotCut != hasEdge {
				acyclicOK = false
			}
			if gotCut {
				delete(adj[op.U], op.V)
				delete(adj[op.V], op.U)
				edgeCnt--
				cutsOK++
			}
		case "weight":
			weights[op.U] = op.NewWeight
			forest.SetWeight(op.U, op.NewWeight)
		case "query":
			beforeRots := forest.splayRots
			gotConn, gotSum, gotMax := forest.QueryPath(op.U, op.V)
			wantConn, wantSum, wantMax := bfsOraclePath(adj, weights, op.U, op.V)
			if gotConn != wantConn || gotSum != wantSum || gotMax != wantMax {
				aggExactOK = false
			}
			queriesOK++
			if len(audits) < 4 {
				uLbl := fmt.Sprintf("v%d", op.U)
				vLbl := fmt.Sprintf("v%d", op.V)
				if op.U < len(spec.NodeLabels) {
					uLbl = spec.NodeLabels[op.U]
				}
				if op.V < len(spec.NodeLabels) {
					vLbl = spec.NodeLabels[op.V]
				}
				audits = append(audits, LinkCutPathAudit{
					QueryLabel:        uLbl + " <-> " + vLbl,
					Connected:         gotConn,
					PathSumLatencyMS:  gotSum,
					PathBottleneckMS:  gotMax,
					SplayRotsIncurred: forest.splayRots - beforeRots,
				})
			}
		}
	}

	// Snapshot workload operation counters before running the post-audit all-pairs connectivity check
	workloadAccessCalls := forest.accessCalls
	workloadSplayRots := forest.splayRots

	// Verify all-pairs connectivity parity & Euler forest identity (trees = V - E)
	compSyncOK := true
	roots := make(map[*lcNode]bool)
	for u := 0; u < vCnt; u++ {
		roots[forest.findRoot(forest.nodes[u])] = true
		for v := u + 1; v < vCnt; v++ {
			gotC := forest.Connected(u, v)
			wantC, _, _ := bfsOraclePath(adj, weights, u, v)
			if gotC != wantC {
				compSyncOK = false
			}
		}
	}
	treesCount := len(roots)
	if treesCount != vCnt-edgeCnt {
		acyclicOK = false
	}

	totalRots := workloadSplayRots
	util := math.Round((float64(totalRots)/float64(rotCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	verdict := "CERTIFIED_LINKCUT_SLEATOR_TARJAN_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !acyclicOK || !aggExactOK || !compSyncOK || totalRots > rotCap {
		verdict = "BREACH_LINKCUT_SPLAY_CAP_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if util >= 68.0 {
		verdict = "WARN_LINKCUT_ACCESS_ROTATION_NEAR_CAP"
		gateSafe = true
		assurance = 85
	}

	canon := fmt.Sprintf("linkcuttree:v1|name=%s|preset=%s|v=%d|links=%d|cuts=%d|q=%d|rots=%d/%d|trees=%d|verdict=%s",
		name, spec.Preset, vCnt, linksOK, cutsOK, queriesOK, totalRots, rotCap, treesCount, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Sleator-Tarjan Link-Cut %s on %s: V=%d, links=%d, cuts=%d, queries=%d, splayRots=%d/%d, trees=%d.",
		verdict, name, vCnt, linksOK, cutsOK, queriesOK, totalRots, rotCap, treesCount)

	return &LinkCutReport{
		ProofID:                   "lct_" + digestHex[:12],
		ForestName:                name,
		Preset:                    spec.Preset,
		VerticesCount:             vCnt,
		DynamicLinksApplied:       linksOK,
		DynamicCutsApplied:        cutsOK,
		PathQueriesVerified:       queriesOK,
		TotalAccessCalls:          workloadAccessCalls,
		TotalSplayRotations:       totalRots,
		MaxSplayRotsCap:           rotCap,
		ActiveForestTreesCount:    treesCount,
		SplayUtilizationPct:       util,
		ClampedSplayRingPct:       clampedRing,
		AcyclicForestInvariantOK:  acyclicOK,
		SplayPathAggExactOK:       aggExactOK,
		ConnectedComponentsSyncOK: compSyncOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		PathAudits:                audits,
		Verdict:                   verdict,
		GateLinkCutSafe:           gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
