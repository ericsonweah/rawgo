// Package orlinmaxflow implements the 538th standalone RawGo primitive:
// J. B. Orlin (Proceedings of the 45th Annual ACM Symposium on Theory of
// Computing — STOC 2013, pp. 765-774, "Max Flows in O(nm) Time, or Better")
// capacity-scaling abundant-arc supernode contraction and compact-network
// maximum-flow / minimum s-t cut certifier with exact tree-flow lifting and
// independent Edmonds-Karp oracle cross-verification.
//
// Zero third-party dependencies. Zero sibling RawGo primitive imports.
package orlinmaxflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for orlinmaxflow.
const PrimitiveOrdinal = 538

// DirectedArc defines a capacitated directed trunk link u -> v in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// OrlinMaxFlowSpec configures an Orlin (2013) compact-network max-flow / min-cut run.
type OrlinMaxFlowSpec struct {
	TopologyName     string        `json:"topology_name"`
	Preset           string        `json:"preset"`
	SourceNode       string        `json:"source_node"`
	SinkNode         string        `json:"sink_node"`
	MinCutTargetGbps int64         `json:"min_cut_target_gbps"`
	Arcs             []DirectedArc `json:"arcs"`
}

// CrossingArcAudit records a saturated forward arc crossing the certified minimum s-t cut (S, T).
type CrossingArcAudit struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// OrlinMaxFlowReport is the auditable mathematical proof artifact for the 538th primitive.
type OrlinMaxFlowReport struct {
	ProofID                     string             `json:"proof_id"`
	PrimitiveOrdinal            int                `json:"primitive_ordinal"`
	TopologyName                string             `json:"topology_name"`
	Preset                      string             `json:"preset"`
	SourceNode                  string             `json:"source_node"`
	SinkNode                    string             `json:"sink_node"`
	VerticesCount               int                `json:"vertices_count"`
	DirectedEdgesCount          int                `json:"directed_edges_count"`
	ScalingLevelsExecuted       int                `json:"scaling_levels_executed"`
	AbundantArcsDetectedCount   int                `json:"abundant_arcs_detected_count"`
	SupernodeContractionsCount  int                `json:"supernode_contractions_count"`
	CompactAugmentationsCount   int                `json:"compact_augmentations_count"`
	OrlinMaxFlowGbps            int64              `json:"orlin_max_flow_gbps"`
	CertifiedMinCutGbps         int64              `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps   int64              `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps            int64              `json:"min_cut_target_gbps"`
	PartitionSourceSideS        []string           `json:"partition_source_side_s"`
	PartitionSinkSideT          []string           `json:"partition_sink_side_t"`
	SaturatedCrossingArcs       []CrossingArcAudit `json:"saturated_crossing_arcs"`
	RiskUtilizationPct          float64            `json:"risk_utilization_pct"`
	ClampedRiskRingPct          int                `json:"clamped_risk_ring_pct"`
	AssuranceScorePct           int                `json:"assurance_score_pct"`
	MaxFlowEqualsMinCutOK       bool               `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK     bool               `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK     bool               `json:"edmonds_karp_exact_match_ok"`
	Diagnostic                  string             `json:"diagnostic"`
	Verdict                     string             `json:"verdict"`
	GateOrlinMaxFlowSafe        bool               `json:"gate_orlin_max_flow_safe"`
	ProofDigestSHA256           string             `json:"proof_digest_sha256"`
}

type resEdge struct {
	to   int
	rev  int
	cap  int64
	flow int64
	orig bool
}

type dsu struct {
	parent []int
}

func newDSU(n int) *dsu {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	return &dsu{parent: p}
}

func (d *dsu) find(x int) int {
	for d.parent[x] != x {
		d.parent[x] = d.parent[d.parent[x]]
		x = d.parent[x]
	}
	return x
}

func (d *dsu) union(a, b int) bool {
	ra, rb := d.find(a), d.find(b)
	if ra == rb {
		return false
	}
	d.parent[rb] = ra
	return true
}

// SolveOrlinCompactScaling executes Orlin (2013) Delta-scaling with bidirectional
// abundant-arc supernode contraction (arcs where BOTH u->v and v->u have residual
// capacity >= 2*n*Delta can be contracted into an undirected supernode spanning tree,
// augmented on the contracted compact network, and lifted back along the spanning tree
// without violating capacity!).
func SolveOrlinCompactScaling(
	n, src, sink int,
	edges [][3]int64,
) (
	maxFlow, minCut int64,
	sideS []bool,
	crossing [][3]int64,
	scalingLevels, abundantDetected, contractions, compactAugs int,
	conservationOK bool,
) {
	adj := make([][]resEdge, n)
	var maxCap int64
	for _, e := range edges {
		if e[2] <= 0 {
			continue
		}
		u, v, c := int(e[0]), int(e[1]), e[2]
		if c > maxCap {
			maxCap = c
		}
		adj[u] = append(adj[u], resEdge{to: v, rev: len(adj[v]), cap: c, orig: true})
		adj[v] = append(adj[v], resEdge{to: u, rev: len(adj[u]) - 1, cap: 0, orig: false})
	}
	if maxCap == 0 {
		sideS = make([]bool, n)
		sideS[src] = true
		return 0, 0, sideS, nil, 0, 0, 0, 0, true
	}

	delta := int64(1) << (bits.Len64(uint64(maxCap)) - 1)

	type treeHop struct {
		to      int
		edgeIdx int // index in adj[from]
	}

	for ; delta >= 1; delta >>= 1 {
		scalingLevels++
		abundantThresh := int64(2*n) * delta

		// Identify bidirectional abundant arcs (both residual directions >= abundantThresh)
		// and contract them into supernodes backed by an exact residual spanning forest!
		uf := newDSU(n)
		treeAdj := make([][]treeHop, n)

		for u := 0; u < n; u++ {
			for idx, e := range adj[u] {
				resFwd := e.cap - e.flow
				if resFwd < abundantThresh {
					continue
				}
				abundantDetected++
				revE := adj[e.to][e.rev]
				resBwd := revE.cap - revE.flow
				if resBwd >= abundantThresh {
					// Avoid merging src and sink into the same supernode
					ru, rv := uf.find(u), uf.find(e.to)
					if ru != rv && !((ru == uf.find(src) && rv == uf.find(sink)) || (ru == uf.find(sink) && rv == uf.find(src))) {
						uf.union(u, e.to)
						contractions++
						treeAdj[u] = append(treeAdj[u], treeHop{to: e.to, edgeIdx: idx})
						treeAdj[e.to] = append(treeAdj[e.to], treeHop{to: u, edgeIdx: e.rev})
					}
				}
			}
		}

		routeInsideSupernode := func(a, b int, aug int64) {
			if a == b {
				return
			}
			prevV := make([]int, n)
			prevEdge := make([]int, n)
			for i := range prevV {
				prevV[i] = -1
			}
			prevV[a] = a
			q := []int{a}
			for head := 0; head < len(q) && prevV[b] == -1; head++ {
				cur := q[head]
				for _, th := range treeAdj[cur] {
					if prevV[th.to] == -1 && adj[cur][th.edgeIdx].cap-adj[cur][th.edgeIdx].flow >= aug {
						prevV[th.to] = cur
						prevEdge[th.to] = th.edgeIdx
						q = append(q, th.to)
					}
				}
			}
			for v := b; v != a; v = prevV[v] {
				u := prevV[v]
				eIdx := prevEdge[v]
				rev := adj[u][eIdx].rev
				adj[u][eIdx].flow += aug
				adj[v][rev].flow -= aug
			}
		}

		// Augment Delta-residual paths on the contracted compact supernode graph!
		for {
			sRep := uf.find(src)
			tRep := uf.find(sink)
			parentRep := make([]int, n)
			parentOrigU := make([]int, n)
			parentOrigIdx := make([]int, n)
			for i := range parentRep {
				parentRep[i] = -1
			}
			parentRep[sRep] = sRep
			q := []int{sRep}

			for head := 0; head < len(q) && parentRep[tRep] == -1; head++ {
				rU := q[head]
				for u := 0; u < n; u++ {
					if uf.find(u) != rU {
						continue
					}
					for idx, e := range adj[u] {
						if e.cap-e.flow < delta {
							continue
						}
						rV := uf.find(e.to)
						if parentRep[rV] == -1 {
							parentRep[rV] = rU
							parentOrigU[rV] = u
							parentOrigIdx[rV] = idx
							q = append(q, rV)
						}
					}
				}
			}
			if parentRep[tRep] == -1 {
				break
			}

			// Compute bottleneck across inter-supernode arcs along the compact path.
			var aug int64 = 1<<62 - 1
			for curRep := tRep; curRep != sRep; curRep = parentRep[curRep] {
				u := parentOrigU[curRep]
				e := adj[u][parentOrigIdx[curRep]]
				if e.cap-e.flow < aug {
					aug = e.cap - e.flow
				}
			}
			if aug > abundantThresh/2 && contractions > 0 {
				aug = abundantThresh / 2
			}
			if aug <= 0 {
				break
			}

			// Lift flow across both inter-supernode arcs and intra-supernode abundant trees!
			needAt := sink
			for curRep := tRep; curRep != sRep; curRep = parentRep[curRep] {
				u := parentOrigU[curRep]
				idx := parentOrigIdx[curRep]
				v := adj[u][idx].to
				routeInsideSupernode(v, needAt, aug)
				rev := adj[u][idx].rev
				adj[u][idx].flow += aug
				adj[v][rev].flow -= aug
				needAt = u
			}
			routeInsideSupernode(src, needAt, aug)
			maxFlow += aug
			compactAugs++
		}
	}

	// Verify strict flow conservation and capacity bounds on original graph G.
	netExcess := make([]int64, n)
	conservationOK = true
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.orig {
				if e.flow < 0 || e.flow > e.cap {
					conservationOK = false
				}
				netExcess[u] -= e.flow
				netExcess[e.to] += e.flow
			}
		}
	}
	if -netExcess[src] != maxFlow || netExcess[sink] != maxFlow {
		conservationOK = false
	}
	for v := 0; v < n; v++ {
		if v != src && v != sink && netExcess[v] != 0 {
			conservationOK = false
		}
	}

	// Extract exact minimum s-t cut (S, T)
	sideS = make([]bool, n)
	sideS[src] = true
	qCut := []int{src}
	for head := 0; head < len(qCut); head++ {
		u := qCut[head]
		for _, e := range adj[u] {
			if !sideS[e.to] && e.cap-e.flow > 0 {
				sideS[e.to] = true
				qCut = append(qCut, e.to)
			}
		}
	}
	for u := 0; u < n; u++ {
		if !sideS[u] {
			continue
		}
		for _, e := range adj[u] {
			if e.orig && !sideS[e.to] {
				minCut += e.cap
				crossing = append(crossing, [3]int64{int64(u), int64(e.to), e.cap})
			}
		}
	}
	return
}

// SolveEdmondsKarpOracle computes exact max-flow via shortest-augmenting-path BFS.
func SolveEdmondsKarpOracle(n, src, sink int, edges [][3]int64) int64 {
	type ekEdge struct {
		to  int
		rev int
		cap int64
	}
	adj := make([][]ekEdge, n)
	for _, e := range edges {
		if e[2] <= 0 {
			continue
		}
		u, v, c := int(e[0]), int(e[1]), e[2]
		adj[u] = append(adj[u], ekEdge{to: v, rev: len(adj[v]), cap: c})
		adj[v] = append(adj[v], ekEdge{to: u, rev: len(adj[u]) - 1, cap: 0})
	}
	var total int64
	parentV := make([]int, n)
	parentE := make([]int, n)
	for {
		for i := range parentV {
			parentV[i] = -1
		}
		parentV[src] = src
		q := []int{src}
		for head := 0; head < len(q) && parentV[sink] == -1; head++ {
			u := q[head]
			for idx, e := range adj[u] {
				if parentV[e.to] == -1 && e.cap > 0 {
					parentV[e.to] = u
					parentE[e.to] = idx
					q = append(q, e.to)
				}
			}
		}
		if parentV[sink] == -1 {
			break
		}
		var aug int64 = 1<<62 - 1
		for v := sink; v != src; v = parentV[v] {
			u := parentV[v]
			if adj[u][parentE[v]].cap < aug {
				aug = adj[u][parentE[v]].cap
			}
		}
		for v := sink; v != src; v = parentV[v] {
			u := parentV[v]
			idx := parentE[v]
			rev := adj[u][idx].rev
			adj[u][idx].cap -= aug
			adj[v][rev].cap += aug
		}
		total += aug
	}
	return total
}

// PresetOrlinMaxFlowSpec returns deterministic compact-network topologies
// ("compact_abundant_fabric", "warn_compact_edge_margin", "choke_compact_fabric_cut").
func PresetOrlinMaxFlowSpec(preset, topologyName string) OrlinMaxFlowSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "orlin-compact-fabric-538"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "compact_abundant_fabric"
	}

	var arcs []DirectedArc
	var target int64 = 90

	// Bidirectional 800-Gbps core spine ring triggers Orlin abundant-arc supernode contractions
	// during small-Delta scaling phases while edge/egress links govern the exact min-cut!
	coreAbundant := []DirectedArc{
		{FromNode: "core-ring-a", ToNode: "core-ring-b", CapacityGbps: 800},
		{FromNode: "core-ring-b", ToNode: "core-ring-a", CapacityGbps: 800},
		{FromNode: "core-ring-b", ToNode: "core-ring-c", CapacityGbps: 800},
		{FromNode: "core-ring-c", ToNode: "core-ring-b", CapacityGbps: 800},
	}

	switch p {
	case "warn_compact_edge_margin":
		// Min-cut = 96 Gbps vs 90 Gbps target (within 15% warning margin: 96 < 103.5)
		arcs = append([]DirectedArc{
			{FromNode: "edge-gateway", ToNode: "core-ring-a", CapacityGbps: 52},
			{FromNode: "edge-gateway", ToNode: "core-ring-b", CapacityGbps: 52},
			{FromNode: "core-ring-b", ToNode: "origin-cluster", CapacityGbps: 48},
			{FromNode: "core-ring-c", ToNode: "origin-cluster", CapacityGbps: 48},
		}, coreAbundant...)
	case "choke_compact_fabric_cut":
		// Min-cut = 54 Gbps < 90 Gbps target -> BLOCK_ORLINMAXFLOW_FABRIC_CHOKE
		arcs = append([]DirectedArc{
			{FromNode: "edge-gateway", ToNode: "core-ring-a", CapacityGbps: 60},
			{FromNode: "edge-gateway", ToNode: "core-ring-b", CapacityGbps: 60},
			{FromNode: "core-ring-b", ToNode: "origin-cluster", CapacityGbps: 28},
			{FromNode: "core-ring-c", ToNode: "origin-cluster", CapacityGbps: 26},
		}, coreAbundant...)
	default:
		p = "compact_abundant_fabric"
		// Min-cut = 130 Gbps >= 1.15 * 90 Gbps -> PASS
		arcs = append([]DirectedArc{
			{FromNode: "edge-gateway", ToNode: "core-ring-a", CapacityGbps: 75},
			{FromNode: "edge-gateway", ToNode: "core-ring-b", CapacityGbps: 75},
			{FromNode: "core-ring-b", ToNode: "origin-cluster", CapacityGbps: 65},
			{FromNode: "core-ring-c", ToNode: "origin-cluster", CapacityGbps: 65},
		}, coreAbundant...)
	}

	return OrlinMaxFlowSpec{
		TopologyName:     name,
		Preset:           p,
		SourceNode:       "edge-gateway",
		SinkNode:         "origin-cluster",
		MinCutTargetGbps: target,
		Arcs:             arcs,
	}
}

// CertifyOrlinMaxFlow executes Orlin (2013) compact-network max-flow / min-cut certification.
func CertifyOrlinMaxFlow(spec OrlinMaxFlowSpec) (*OrlinMaxFlowReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "orlin-compact-fabric-538"
	}
	srcName := strings.TrimSpace(spec.SourceNode)
	sinkName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || sinkName == "" || srcName == sinkName {
		return nil, errors.New("orlinmaxflow: distinct non-empty source_node and sink_node required")
	}
	if len(spec.Arcs) == 0 {
		return nil, errors.New("orlinmaxflow: at least one directed arc is required")
	}

	nodeSet := map[string]struct{}{srcName: {}, sinkName: {}}
	for _, a := range spec.Arcs {
		nodeSet[strings.TrimSpace(a.FromNode)] = struct{}{}
		nodeSet[strings.TrimSpace(a.ToNode)] = struct{}{}
	}
	nodes := make([]string, 0, len(nodeSet))
	for k := range nodeSet {
		nodes = append(nodes, k)
	}
	sort.Strings(nodes)
	nodeIdx := make(map[string]int, len(nodes))
	for i, nd := range nodes {
		nodeIdx[nd] = i
	}

	rawEdges := make([][3]int64, 0, len(spec.Arcs))
	for _, a := range spec.Arcs {
		u := nodeIdx[strings.TrimSpace(a.FromNode)]
		v := nodeIdx[strings.TrimSpace(a.ToNode)]
		rawEdges = append(rawEdges, [3]int64{int64(u), int64(v), a.CapacityGbps})
	}

	mf, mc, sideS, crossRaw, levels, abundant, contr, augs, consOK :=
		SolveOrlinCompactScaling(len(nodes), nodeIdx[srcName], nodeIdx[sinkName], rawEdges)
	ekFlow := SolveEdmondsKarpOracle(len(nodes), nodeIdx[srcName], nodeIdx[sinkName], rawEdges)

	dualityOK := mf == mc
	ekOK := mf == ekFlow

	var partS, partT []string
	for i, nd := range nodes {
		if sideS[i] {
			partS = append(partS, nd)
		} else {
			partT = append(partT, nd)
		}
	}
	crossing := make([]CrossingArcAudit, len(crossRaw))
	for i, cr := range crossRaw {
		crossing[i] = CrossingArcAudit{
			FromNode:     nodes[int(cr[0])],
			ToNode:       nodes[int(cr[1])],
			CapacityGbps: cr[2],
		}
	}

	target := spec.MinCutTargetGbps
	if target <= 0 {
		target = 90
	}
	var utilPct float64
	if mc <= 0 {
		utilPct = 100.0
	} else {
		utilPct = (float64(target) / float64(mc)) * 100.0
	}
	clampedRing := int(utilPct + 0.5)
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Orlin Compact-Flow (538th) certified minCut=%d Gbps >= %d Gbps (%d levels, %d supernode contractions).",
		mc, target, levels, contr)

	if !dualityOK || !consOK || !ekOK {
		verdict = "BLOCK_ORLINMAXFLOW_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Orlin compact-network flow conservation, min-cut duality, or Edmonds-Karp parity failed."
	} else if mc < target {
		verdict = "BLOCK_ORLINMAXFLOW_FABRIC_CHOKE"
		gateSafe = false
		assurance = 24
		diag = fmt.Sprintf("Compact fabric min-cut %d Gbps below %d Gbps floor (%d crossing arcs).",
			mc, target, len(crossing))
	} else if mc*100 < target*115 {
		verdict = "WARN_ORLINMAXFLOW_FABRIC_MARGIN"
		gateSafe = true
		assurance = 76
		diag = fmt.Sprintf("Compact fabric min-cut %d Gbps within 15%% margin of %d Gbps floor (%d contractions).",
			mc, target, contr)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"orlinmaxflow:538|%s|%s|%d|%d|%d|%d|%d|%s",
		name, spec.Preset, mf, mc, ekFlow, contr, augs, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &OrlinMaxFlowReport{
		ProofID:                    "orl_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		TopologyName:               name,
		Preset:                     spec.Preset,
		SourceNode:                 srcName,
		SinkNode:                   sinkName,
		VerticesCount:              len(nodes),
		DirectedEdgesCount:         len(spec.Arcs),
		ScalingLevelsExecuted:      levels,
		AbundantArcsDetectedCount:  abundant,
		SupernodeContractionsCount: contr,
		CompactAugmentationsCount:  augs,
		OrlinMaxFlowGbps:           mf,
		CertifiedMinCutGbps:        mc,
		EdmondsKarpOracleFlowGbps:  ekFlow,
		MinCutTargetGbps:           target,
		PartitionSourceSideS:       partS,
		PartitionSinkSideT:         partT,
		SaturatedCrossingArcs:      crossing,
		RiskUtilizationPct:         utilPct,
		ClampedRiskRingPct:         clampedRing,
		AssuranceScorePct:          assurance,
		MaxFlowEqualsMinCutOK:      dualityOK,
		FlowConservationValidOK:    consOK,
		EdmondsKarpExactMatchOK:    ekOK,
		Diagnostic:                 diag,
		Verdict:                    verdict,
		GateOrlinMaxFlowSafe:       gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
