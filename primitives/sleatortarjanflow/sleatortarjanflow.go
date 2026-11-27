// Package sleatortarjanflow implements D. D. Sleator & R. E. Tarjan's
// (J. Comput. System Sci. 26(3):362-391, 1983, "A Data Structure for Dynamic Trees")
// O(|V||E| log |V|) Dynamic-Tree Path-Aggregation Blocking-Flow & Minimum-Cut Certifier
// (570th standalone RawGo primitive — 570-Primitive Milestone!).
//
// Zero external or sibling RawGo dependencies.
package sleatortarjanflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks sleatortarjanflow as the 570th standalone RawGo primitive (570th Milestone!).
const PrimitiveOrdinal = 570

const infCap int64 = math.MaxInt64 / 4

// ErrInvalidTopology indicates an invalid capacitated flow network specification.
var ErrInvalidTopology = errors.New("sleatortarjanflow: invalid flow topology")

// DirectedArc specifies a directed capacitated link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// SleatorTarjanFlowSpec configures a Sleator-Tarjan (570th) dynamic-tree flow certification.
type SleatorTarjanFlowSpec struct {
	TopologyName     string        `json:"topology_name"`
	Preset           string        `json:"preset"`
	SourceNode       string        `json:"source_node"`
	SinkNode         string        `json:"sink_node"`
	DemandFloorGbps  int64         `json:"demand_floor_gbps"`
	DirectedArcs     []DirectedArc `json:"directed_arcs"`
}

// CrossingCutArc describes a saturated forward arc crossing the certified minimum (S, T) cut.
type CrossingCutArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// SleatorTarjanFlowReport summarizes a Sleator-Tarjan (570th Milestone) dynamic-tree flow & min-cut proof.
type SleatorTarjanFlowReport struct {
	ProofID                       string           `json:"proof_id"`
	PrimitiveOrdinal              int              `json:"primitive_ordinal"`
	TopologyName                  string           `json:"topology_name"`
	Preset                        string           `json:"preset"`
	SourceNode                    string           `json:"source_node"`
	SinkNode                      string           `json:"sink_node"`
	VerticesCount                 int              `json:"vertices_count"`
	DirectedEdgesCount            int              `json:"directed_edges_count"`
	LevelGraphPhases              int              `json:"level_graph_phases"`
	DynamicTreeLinkOps            int              `json:"dynamic_tree_link_ops"`
	DynamicTreeCutOps             int              `json:"dynamic_tree_cut_ops"`
	DynamicTreeSplayRotations     int              `json:"dynamic_tree_splay_rotations"`
	DynamicTreePathAugments       int              `json:"dynamic_tree_path_augments"`
	CertifiedMaxFlowGbps          int64            `json:"certified_max_flow_gbps"`
	CertifiedMinCutGbps           int64            `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps     int64            `json:"edmonds_karp_oracle_flow_gbps"`
	DemandFloorGbps               int64            `json:"demand_floor_gbps"`
	PartitionSourceSideS          []string         `json:"partition_source_side_s"`
	PartitionSinkSideT            []string         `json:"partition_sink_side_t"`
	SaturatedCrossingArcs         []CrossingCutArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct            float64          `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int              `json:"clamped_risk_ring_pct"`
	AssuranceScorePct             int              `json:"assurance_score_pct"`
	MaxFlowEqualsMinCutOK         bool             `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK       bool             `json:"flow_conservation_valid_ok"`
	DynamicTreeInvariantsAllOK    bool             `json:"dynamic_tree_invariants_all_ok"`
	EdmondsKarpExactMatchOK       bool             `json:"edmonds_karp_exact_match_ok"`
	Diagnostic                    string           `json:"diagnostic"`
	Verdict                       string           `json:"verdict"`
	GateSleatorTarjanSafe         bool             `json:"gate_sleator_tarjan_safe"`
	ProofDigestSHA256             string           `json:"proof_digest_sha256"`
}

type resEdge struct {
	to   int
	rev  int
	cap  int64
	orig int64
}

// lctNode represents a Sleator-Tarjan (1983) Link-Cut Dynamic Tree node keyed by depth along
// solid paths (left = shallower towards root of represented tree, right = deeper towards s).
type lctNode struct {
	left    int
	right   int
	parent  int
	val     int64 // residual capacity of outgoing tree edge from this vertex (infCap if tree root)
	minVal  int64 // minimum val in this solid splay subtree
	minNode int   // vertex index achieving minVal in this solid splay subtree
	lazy    int64 // additive delta pending for this solid splay subtree
	edgeParent int // represented-tree parent vertex (-1 if root)
	edgeIdx    int // adjacency index in graph[v] for tree edge v -> edgeParent (-1 if root)
}

type dynamicTreeForest struct {
	nodes          []lctNode
	children       [][]int // represented-tree incoming children for flushing on dead-vertex cut
	linkOps        int
	cutOps         int
	splayRotations int
}

func newDynamicTreeForest(n int) *dynamicTreeForest {
	f := &dynamicTreeForest{
		nodes:    make([]lctNode, n),
		children: make([][]int, n),
	}
	f.reset()
	return f
}

func (f *dynamicTreeForest) reset() {
	for i := range f.nodes {
		f.nodes[i] = lctNode{
			left:       -1,
			right:      -1,
			parent:     -1,
			val:        infCap,
			minVal:     infCap,
			minNode:    i,
			lazy:       0,
			edgeParent: -1,
			edgeIdx:    -1,
		}
		f.children[i] = f.children[i][:0]
	}
}

func (f *dynamicTreeForest) isSplayRoot(x int) bool {
	p := f.nodes[x].parent
	return p == -1 || (f.nodes[p].left != x && f.nodes[p].right != x)
}

func (f *dynamicTreeForest) applyAdd(x int, delta int64) {
	if x == -1 {
		return
	}
	if f.nodes[x].val < infCap/2 {
		f.nodes[x].val += delta
	}
	if f.nodes[x].minVal < infCap/2 {
		f.nodes[x].minVal += delta
	}
	f.nodes[x].lazy += delta
}

func (f *dynamicTreeForest) pushDown(x int) {
	lz := f.nodes[x].lazy
	if lz != 0 {
		if f.nodes[x].left != -1 {
			f.applyAdd(f.nodes[x].left, lz)
		}
		if f.nodes[x].right != -1 {
			f.applyAdd(f.nodes[x].right, lz)
		}
		f.nodes[x].lazy = 0
	}
}

func (f *dynamicTreeForest) pullUp(x int) {
	mv := f.nodes[x].val
	mn := x
	// Prefer leftmost (shallowest, closest to represented-tree root t) minimum via <= on left child:
	// cutting the shallowest saturated edge first keeps s connected to all deeper saturated edges on the path!
	if l := f.nodes[x].left; l != -1 && f.nodes[l].minVal <= mv {
		mv = f.nodes[l].minVal
		mn = f.nodes[l].minNode
	}
	if r := f.nodes[x].right; r != -1 && f.nodes[r].minVal < mv {
		mv = f.nodes[r].minVal
		mn = f.nodes[r].minNode
	}
	f.nodes[x].minVal = mv
	f.nodes[x].minNode = mn
}

func (f *dynamicTreeForest) rotate(x int) {
	p := f.nodes[x].parent
	g := f.nodes[p].parent
	if !f.isSplayRoot(p) {
		if f.nodes[g].left == p {
			f.nodes[g].left = x
		} else {
			f.nodes[g].right = x
		}
	}
	f.nodes[x].parent = g
	if f.nodes[p].left == x {
		b := f.nodes[x].right
		f.nodes[x].right = p
		f.nodes[p].left = b
		if b != -1 {
			f.nodes[b].parent = p
		}
	} else {
		b := f.nodes[x].left
		f.nodes[x].left = p
		f.nodes[p].right = b
		if b != -1 {
			f.nodes[b].parent = p
		}
	}
	f.nodes[p].parent = x
	f.pullUp(p)
	f.pullUp(x)
	f.splayRotations++
}

func (f *dynamicTreeForest) pushPath(x int) {
	if !f.isSplayRoot(x) {
		f.pushPath(f.nodes[x].parent)
	}
	f.pushDown(x)
}

func (f *dynamicTreeForest) splay(x int) {
	f.pushPath(x)
	for !f.isSplayRoot(x) {
		p := f.nodes[x].parent
		g := f.nodes[p].parent
		if !f.isSplayRoot(p) {
			if (f.nodes[p].left == x) == (f.nodes[g].left == p) {
				f.rotate(p)
			} else {
				f.rotate(x)
			}
		}
		f.rotate(x)
	}
}

// access makes the root-to-x path in the represented tree a single solid splay tree rooted at x.
func (f *dynamicTreeForest) access(x int) {
	last := -1
	for y := x; y != -1; y = f.nodes[y].parent {
		f.splay(y)
		f.nodes[y].right = last
		f.pullUp(y)
		last = y
	}
	f.splay(x)
}

func (f *dynamicTreeForest) findRoot(x int) int {
	f.access(x)
	u := x
	for {
		f.pushDown(u)
		if f.nodes[u].left == -1 {
			break
		}
		u = f.nodes[u].left
	}
	f.splay(u)
	return u
}

// link attaches tree root u as a child of w with outgoing residual capacity capUW.
func (f *dynamicTreeForest) link(u, w int, capUW int64, edgeIdx int) {
	f.access(u)
	// u is a represented-tree root, so f.nodes[u].left == -1
	f.nodes[u].parent = w
	f.nodes[u].val = capUW
	f.nodes[u].edgeParent = w
	f.nodes[u].edgeIdx = edgeIdx
	f.pullUp(u)
	f.children[w] = append(f.children[w], u)
	f.linkOps++
}

// cut detaches u from its represented-tree parent, writing back its current residual capacity into g.
func (f *dynamicTreeForest) cut(u int, g [][]resEdge) {
	w := f.nodes[u].edgeParent
	if w == -1 {
		return
	}
	f.access(u)
	// After access(u), left subtree of u is the path from tree root to w!
	curVal := f.nodes[u].val
	eIdx := f.nodes[u].edgeIdx
	if l := f.nodes[u].left; l != -1 {
		f.nodes[l].parent = -1
		f.nodes[u].left = -1
	}
	f.nodes[u].val = infCap
	f.nodes[u].edgeParent = -1
	f.nodes[u].edgeIdx = -1
	f.pullUp(u)

	// Synchronize residual capacity back to residual graph g
	e := &g[u][eIdx]
	used := e.cap - curVal
	if used != 0 {
		e.cap = curVal
		g[e.to][e.rev].cap += used
	}

	ch := f.children[w]
	for i := range ch {
		if ch[i] == u {
			ch[i] = ch[len(ch)-1]
			f.children[w] = ch[:len(ch)-1]
			break
		}
	}
	f.cutOps++
}

func edmondsKarpOracle(n, s, t int, arcs [][3]int64) int64 {
	g := make([][]resEdge, n)
	for _, a := range arcs {
		u, v, c := int(a[0]), int(a[1]), a[2]
		if c <= 0 || u == v {
			continue
		}
		fu := len(g[u])
		fv := len(g[v])
		g[u] = append(g[u], resEdge{to: v, rev: fv, cap: c, orig: c})
		g[v] = append(g[v], resEdge{to: u, rev: fu, cap: 0, orig: 0})
	}
	var total int64
	parentV := make([]int, n)
	parentE := make([]int, n)
	q := make([]int, 0, n)
	for {
		for i := range parentV {
			parentV[i] = -1
		}
		parentV[s] = s
		q = append(q[:0], s)
		for head := 0; head < len(q) && parentV[t] == -1; head++ {
			u := q[head]
			for ei, e := range g[u] {
				if e.cap > 0 && parentV[e.to] == -1 {
					parentV[e.to] = u
					parentE[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if parentV[t] == -1 {
			break
		}
		aug := infCap
		for v := t; v != s; v = parentV[v] {
			u := parentV[v]
			if c := g[u][parentE[v]].cap; c < aug {
				aug = c
			}
		}
		for v := t; v != s; v = parentV[v] {
			u := parentV[v]
			ei := parentE[v]
			rev := g[u][ei].rev
			g[u][ei].cap -= aug
			g[v][rev].cap += aug
		}
		total += aug
	}
	return total
}

// PresetSleatorTarjanFlowSpec returns canonical deterministic presets for Wave 87 (570th Milestone).
func PresetSleatorTarjanFlowSpec(preset, topologyName string) SleatorTarjanFlowSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "sleatortarjan-570th-v91"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "sleator_tarjan_dynamic_tree_optimal"
	}

	switch p {
	case "warn_sleator_tarjan_tree_margin":
		return SleatorTarjanFlowSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "edge-anycast-s",
			SinkNode:        "app-cluster-t",
			DemandFloorGbps: 140,
			DirectedArcs: []DirectedArc{
				{FromNode: "edge-anycast-s", ToNode: "pop-iad-1", CapacityGbps: 64},
				{FromNode: "edge-anycast-s", ToNode: "pop-fra-2", CapacityGbps: 60},
				{FromNode: "pop-iad-1", ToNode: "spine-a", CapacityGbps: 58},
				{FromNode: "pop-iad-1", ToNode: "spine-b", CapacityGbps: 18},
				{FromNode: "pop-fra-2", ToNode: "spine-b", CapacityGbps: 56},
				{FromNode: "spine-a", ToNode: "app-cluster-t", CapacityGbps: 60},
				{FromNode: "spine-b", ToNode: "app-cluster-t", CapacityGbps: 58},
			},
		}
	case "choke_sleator_tarjan_cut_breach":
		return SleatorTarjanFlowSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "edge-anycast-s",
			SinkNode:        "app-cluster-t",
			DemandFloorGbps: 140,
			DirectedArcs: []DirectedArc{
				{FromNode: "edge-anycast-s", ToNode: "pop-iad-1", CapacityGbps: 80},
				{FromNode: "edge-anycast-s", ToNode: "pop-fra-2", CapacityGbps: 80},
				{FromNode: "pop-iad-1", ToNode: "spine-choke", CapacityGbps: 24},
				{FromNode: "pop-fra-2", ToNode: "spine-choke", CapacityGbps: 18},
				{FromNode: "spine-choke", ToNode: "app-cluster-t", CapacityGbps: 42},
			},
		}
	default:
		return SleatorTarjanFlowSpec{
			TopologyName:    name,
			Preset:          "sleator_tarjan_dynamic_tree_optimal",
			SourceNode:      "edge-anycast-s",
			SinkNode:        "app-cluster-t",
			DemandFloorGbps: 140,
			DirectedArcs: []DirectedArc{
				{FromNode: "edge-anycast-s", ToNode: "pop-iad-1", CapacityGbps: 100},
				{FromNode: "edge-anycast-s", ToNode: "pop-fra-2", CapacityGbps: 96},
				{FromNode: "pop-iad-1", ToNode: "spine-a", CapacityGbps: 76},
				{FromNode: "pop-iad-1", ToNode: "spine-b", CapacityGbps: 32},
				{FromNode: "pop-fra-2", ToNode: "spine-a", CapacityGbps: 28},
				{FromNode: "pop-fra-2", ToNode: "spine-b", CapacityGbps: 74},
				{FromNode: "spine-a", ToNode: "app-cluster-t", CapacityGbps: 94},
				{FromNode: "spine-b", ToNode: "app-cluster-t", CapacityGbps: 92},
			},
		}
	}
}

// CertifyIngressDynamicTree certifies a preset topology using Sleator-Tarjan (570th) dynamic trees.
func CertifyIngressDynamicTree(preset string) (*SleatorTarjanFlowReport, error) {
	return CertifySleatorTarjanFlow(PresetSleatorTarjanFlowSpec(preset, "ingress-570th-"+preset))
}

// CertifySleatorTarjanFlow executes Sleator & Tarjan's (1983) O(|V||E| log |V|) dynamic-tree
// blocking-flow algorithm and certifies exact max-flow / min-cut duality.
func CertifySleatorTarjanFlow(spec SleatorTarjanFlowSpec) (*SleatorTarjanFlowReport, error) {
	if strings.TrimSpace(spec.TopologyName) == "" ||
		strings.TrimSpace(spec.SourceNode) == "" ||
		strings.TrimSpace(spec.SinkNode) == "" ||
		spec.SourceNode == spec.SinkNode ||
		spec.DemandFloorGbps <= 0 ||
		len(spec.DirectedArcs) == 0 {
		return nil, ErrInvalidTopology
	}

	nodeSet := map[string]struct{}{
		spec.SourceNode: {},
		spec.SinkNode:   {},
	}
	for _, a := range spec.DirectedArcs {
		if strings.TrimSpace(a.FromNode) == "" || strings.TrimSpace(a.ToNode) == "" || a.CapacityGbps < 0 {
			return nil, ErrInvalidTopology
		}
		nodeSet[a.FromNode] = struct{}{}
		nodeSet[a.ToNode] = struct{}{}
	}
	names := make([]string, 0, len(nodeSet))
	for k := range nodeSet {
		names = append(names, k)
	}
	sort.Strings(names)
	idOf := make(map[string]int, len(names))
	for i, nm := range names {
		idOf[nm] = i
	}

	n := len(names)
	s := idOf[spec.SourceNode]
	t := idOf[spec.SinkNode]

	g := make([][]resEdge, n)
	rawArcs := make([][3]int64, 0, len(spec.DirectedArcs))
	validEdges := 0
	for _, a := range spec.DirectedArcs {
		u := idOf[a.FromNode]
		v := idOf[a.ToNode]
		if u == v || a.CapacityGbps <= 0 {
			continue
		}
		fu := len(g[u])
		fv := len(g[v])
		g[u] = append(g[u], resEdge{to: v, rev: fv, cap: a.CapacityGbps, orig: a.CapacityGbps})
		g[v] = append(g[v], resEdge{to: u, rev: fu, cap: 0, orig: 0})
		rawArcs = append(rawArcs, [3]int64{int64(u), int64(v), a.CapacityGbps})
		validEdges++
	}
	if validEdges == 0 {
		return nil, ErrInvalidTopology
	}

	lct := newDynamicTreeForest(n)
	level := make([]int, n)
	curArc := make([]int, n)
	bfsQ := make([]int, 0, n)

	var maxFlow int64
	phases := 0
	pathAugments := 0
	treeInvOK := true

	for {
		for i := range level {
			level[i] = -1
		}
		level[s] = 0
		bfsQ = append(bfsQ[:0], s)
		for head := 0; head < len(bfsQ); head++ {
			u := bfsQ[head]
			for _, e := range g[u] {
				if e.cap > 0 && level[e.to] == -1 {
					level[e.to] = level[u] + 1
					bfsQ = append(bfsQ, e.to)
				}
			}
		}
		if level[t] == -1 {
			break
		}

		phases++
		lct.reset()
		for i := range curArc {
			curArc[i] = 0
		}

		for {
			r := lct.findRoot(s)
			if r == t {
				// Exposed s->t path in dynamic tree! Query bottleneck & subtract along entire s->t solid path in O(log |V|)
				lct.access(s)
				bottleneck := lct.nodes[s].minVal
				if bottleneck <= 0 || bottleneck >= infCap/2 {
					treeInvOK = false
					break
				}
				lct.applyAdd(s, -bottleneck)
				maxFlow += bottleneck
				pathAugments++

				// Cut all saturated tree edges (minVal == 0) along the s->t path
				for {
					lct.access(s)
					if lct.nodes[s].minVal > 0 {
						break
					}
					satNode := lct.nodes[s].minNode
					if satNode < 0 || satNode >= n || lct.nodes[satNode].edgeParent == -1 {
						treeInvOK = false
						break
					}
					lct.cut(satNode, g)
				}
				continue
			}

			// Advance admissible arc pointer from tree root r
			advanced := false
			for curArc[r] < len(g[r]) {
				ei := curArc[r]
				e := g[r][ei]
				if e.cap > 0 && level[e.to] == level[r]+1 {
					lct.link(r, e.to, e.cap, ei)
					advanced = true
					break
				}
				curArc[r]++
			}
			if !advanced {
				if r == s {
					// Flush all remaining dynamic-tree edges back into g before ending the blocking-flow phase
					for u := 0; u < n; u++ {
						if lct.nodes[u].edgeParent != -1 {
							lct.cut(u, g)
						}
					}
					break
				}
				level[r] = -1
				// Cut all incoming dynamic-tree edges (u -> r)
				for len(lct.children[r]) > 0 {
					child := lct.children[r][len(lct.children[r])-1]
					lct.cut(child, g)
				}
			}
		}
	}

	// Extract reachable source-side partition S in final residual network
	reach := make([]bool, n)
	reach[s] = true
	bfsQ = append(bfsQ[:0], s)
	for head := 0; head < len(bfsQ); head++ {
		u := bfsQ[head]
		for _, e := range g[u] {
			if e.cap > 0 && !reach[e.to] {
				reach[e.to] = true
				bfsQ = append(bfsQ, e.to)
			}
		}
	}

	var partS, partT []string
	for i, nm := range names {
		if reach[i] {
			partS = append(partS, nm)
		} else {
			partT = append(partT, nm)
		}
	}

	var minCut int64
	var crossing []CrossingCutArc
	for u := 0; u < n; u++ {
		if !reach[u] {
			continue
		}
		for _, e := range g[u] {
			if e.orig > 0 && !reach[e.to] {
				minCut += e.orig
				crossing = append(crossing, CrossingCutArc{
					FromNode:     names[u],
					ToNode:       names[e.to],
					CapacityGbps: e.orig,
				})
			}
		}
	}

	// Verify flow conservation at every vertex v != s, t and capacity bounds on every arc
	netExcess := make([]int64, n)
	flowValid := true
	for u := 0; u < n; u++ {
		for _, e := range g[u] {
			if e.orig > 0 {
				sent := e.orig - e.cap
				if sent < 0 || sent > e.orig {
					flowValid = false
				}
				netExcess[u] -= sent
				netExcess[e.to] += sent
			}
		}
	}
	for v := 0; v < n; v++ {
		if v == s {
			if -netExcess[v] != maxFlow {
				flowValid = false
			}
		} else if v == t {
			if netExcess[v] != maxFlow {
				flowValid = false
			}
		} else if netExcess[v] != 0 {
			flowValid = false
		}
	}

	ekFlow := edmondsKarpOracle(n, s, t, rawArcs)
	dualityOK := maxFlow == minCut
	ekMatchOK := maxFlow == ekFlow

	riskPct := 100.0
	if minCut > 0 {
		riskPct = math.Round((float64(spec.DemandFloorGbps)/float64(minCut))*10000) / 100
	}
	clampedRing := int(math.Round(math.Min(100, math.Max(8, riskPct))))

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	if !dualityOK || !flowValid || !treeInvOK || !ekMatchOK || minCut < (spec.DemandFloorGbps*75)/100 {
		verdict = "BLOCK_SLEATORTARJAN_CHOKE_CUT"
		gateSafe = false
		assurance = 24
	} else if minCut < spec.DemandFloorGbps {
		verdict = "WARN_SLEATORTARJAN_TREE_MARGIN"
		gateSafe = false
		assurance = 69
	} else {
		clampedRing = 100
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "sleatortarjanflow:570:%s:%s:%d:%d:%d:%d:%d:%d:%s",
		spec.TopologyName, spec.Preset, n, validEdges, maxFlow, minCut, lct.linkOps, lct.cutOps, verdict)
	for _, c := range crossing {
		_, _ = fmt.Fprintf(h, "|%s->%s:%d", c.FromNode, c.ToNode, c.CapacityGbps)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"SleatorTarjanFlow(570th Milestone) |V|=%d |E|=%d phases=%d link=%d cut=%d splay=%d minCut=%d/%d Gbps (EK=%d) verdict=%s · sha256=%s…",
		n, validEdges, phases, lct.linkOps, lct.cutOps, lct.splayRotations,
		minCut, spec.DemandFloorGbps, ekFlow, verdict, digest[:12],
	)

	return &SleatorTarjanFlowReport{
		ProofID:                   "stf_" + digest[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              spec.TopologyName,
		Preset:                    spec.Preset,
		SourceNode:                spec.SourceNode,
		SinkNode:                  spec.SinkNode,
		VerticesCount:             n,
		DirectedEdgesCount:        validEdges,
		LevelGraphPhases:          phases,
		DynamicTreeLinkOps:        lct.linkOps,
		DynamicTreeCutOps:         lct.cutOps,
		DynamicTreeSplayRotations: lct.splayRotations,
		DynamicTreePathAugments:   pathAugments,
		CertifiedMaxFlowGbps:      maxFlow,
		CertifiedMinCutGbps:       minCut,
		EdmondsKarpOracleFlowGbps: ekFlow,
		DemandFloorGbps:           spec.DemandFloorGbps,
		PartitionSourceSideS:      partS,
		PartitionSinkSideT:        partT,
		SaturatedCrossingArcs:     crossing,
		RiskUtilizationPct:        riskPct,
		ClampedRiskRingPct:        clampedRing,
		AssuranceScorePct:         assurance,
		MaxFlowEqualsMinCutOK:     dualityOK,
		FlowConservationValidOK:   flowValid,
		DynamicTreeInvariantsAllOK: treeInvOK,
		EdmondsKarpExactMatchOK:   ekMatchOK,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GateSleatorTarjanSafe:     gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
