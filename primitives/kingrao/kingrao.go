// Package kingrao implements a Deterministic Designated-Edge Game-Strategy
// Blocking-Flow and Max-Flow / Min-Cut Certifier (542nd standalone RawGo
// primitive, zero external/sibling dependencies), grounded in V. King, S. Rao &
// R. Tarjan (Journal of Algorithms 17(3):447-474, 1994 — "A Faster
// Deterministic Maximum Flow Algorithm").
//
// In each layered residual DAG L_k, every active vertex maintains an ordered
// candidate table of admissible outgoing arcs (d(v) = d(u) + 1) and designates
// a single active outgoing edge e*(u), forming a dynamic designated-edge forest.
// Saturations and dead-end adversary updates advance designated pointers
// deterministically without revisiting retired admissible arcs, certified
// against an independent Edmonds-Karp shortest-augmenting-path oracle.
package kingrao

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for kingrao.
const PrimitiveOrdinal = 542

// DirectedArc defines a directed capacitated link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// KingRaoSpec configures a King-Rao-Tarjan (1994) max-flow / min-cut certification run.
type KingRaoSpec struct {
	TopologyName     string        `json:"topology_name"`
	Preset           string        `json:"preset"`
	SourceNode       string        `json:"source_node"`
	SinkNode         string        `json:"sink_node"`
	MinCutTargetGbps int64         `json:"min_cut_target_gbps"`
	Arcs             []DirectedArc `json:"arcs"`
}

// CrossingArc describes a saturated s-t min-cut crossing arc.
type CrossingArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// KingRaoReport is the immutable mathematical certificate returned by CertifyKingRao.
type KingRaoReport struct {
	ProofID                   string        `json:"proof_id"`
	PrimitiveOrdinal          int           `json:"primitive_ordinal"`
	TopologyName              string        `json:"topology_name"`
	Preset                    string        `json:"preset"`
	SourceNode                string        `json:"source_node"`
	SinkNode                  string        `json:"sink_node"`
	VerticesCount             int           `json:"vertices_count"`
	DirectedEdgesCount        int           `json:"directed_edges_count"`
	BlockingPhasesCount       int           `json:"blocking_phases_count"`
	DesignatedEdgesAssigned   int           `json:"designated_edges_assigned"`
	SaturatedDesignatedArcs   int           `json:"saturated_designated_arcs"`
	DeadVertexPruningsCount   int           `json:"dead_vertex_prunings_count"`
	AugmentingPathsPushed     int           `json:"augmenting_paths_pushed"`
	KingRaoMaxFlowGbps        int64         `json:"king_rao_max_flow_gbps"`
	CertifiedMinCutGbps       int64         `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps int64         `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps          int64         `json:"min_cut_target_gbps"`
	PartitionSourceSideS      []string      `json:"partition_source_side_s"`
	PartitionSinkSideT        []string      `json:"partition_sink_side_t"`
	SaturatedCrossingArcs     []CrossingArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct        float64       `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int           `json:"clamped_risk_ring_pct"`
	MaxFlowEqualsMinCutOK     bool          `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK   bool          `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK   bool          `json:"edmonds_karp_exact_match_ok"`
	AssuranceScorePct         int           `json:"assurance_score_pct"`
	Diagnostic                string        `json:"diagnostic"`
	Verdict                   string        `json:"verdict"`
	GateKingRaoSafe           bool          `json:"gate_king_rao_safe"`
	ProofDigestSHA256         string        `json:"proof_digest_sha256"`
}

type resEdge struct {
	to   int
	rev  int
	cap  int64
	flow int64
	orig bool
}

func edmondsKarpOracle(n, s, t int, arcs [][3]int64) int64 {
	adj := make([][]resEdge, n)
	for _, a := range arcs {
		u, v, c := int(a[0]), int(a[1]), a[2]
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], resEdge{to: v, rev: fv, cap: c})
		adj[v] = append(adj[v], resEdge{to: u, rev: fu, cap: 0})
	}
	var total int64
	parentV := make([]int, n)
	parentE := make([]int, n)
	for {
		for i := range parentV {
			parentV[i] = -1
		}
		parentV[s] = s
		q := []int{s}
		for len(q) > 0 && parentV[t] == -1 {
			u := q[0]
			q = q[1:]
			for ei, e := range adj[u] {
				if parentV[e.to] == -1 && e.cap-e.flow > 0 {
					parentV[e.to] = u
					parentE[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if parentV[t] == -1 {
			break
		}
		var push int64 = math.MaxInt64
		for cur := t; cur != s; cur = parentV[cur] {
			p := parentV[cur]
			e := adj[p][parentE[cur]]
			if rem := e.cap - e.flow; rem < push {
				push = rem
			}
		}
		for cur := t; cur != s; cur = parentV[cur] {
			p := parentV[cur]
			ei := parentE[cur]
			rev := adj[p][ei].rev
			adj[p][ei].flow += push
			adj[cur][rev].flow -= push
		}
		total += push
	}
	return total
}

// PresetKingRaoSpec returns deterministic East-West / Spine-Leaf network topologies.
func PresetKingRaoSpec(preset, topologyName string) KingRaoSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "kingrao-fabric-542"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "designated_game_fabric_optimal"
	}

	switch p {
	case "warn_designated_edge_margin":
		return KingRaoSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "edge-ingress",
			SinkNode:         "core-egress",
			MinCutTargetGbps: 90,
			Arcs: []DirectedArc{
				{FromNode: "edge-ingress", ToNode: "spine-a", CapacityGbps: 50},
				{FromNode: "edge-ingress", ToNode: "spine-b", CapacityGbps: 45},
				{FromNode: "spine-a", ToNode: "spine-b", CapacityGbps: 15},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 38},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 40},
				{FromNode: "leaf-1", ToNode: "core-egress", CapacityGbps: 38},
				{FromNode: "leaf-2", ToNode: "core-egress", CapacityGbps: 40},
			},
		}
	case "choke_designated_fabric_cut":
		return KingRaoSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "edge-ingress",
			SinkNode:         "core-egress",
			MinCutTargetGbps: 100,
			Arcs: []DirectedArc{
				{FromNode: "edge-ingress", ToNode: "spine-a", CapacityGbps: 60},
				{FromNode: "edge-ingress", ToNode: "spine-b", CapacityGbps: 60},
				{FromNode: "spine-a", ToNode: "choke-uplink", CapacityGbps: 25},
				{FromNode: "spine-b", ToNode: "choke-uplink", CapacityGbps: 20},
				{FromNode: "choke-uplink", ToNode: "core-egress", CapacityGbps: 32},
			},
		}
	default:
		return KingRaoSpec{
			TopologyName:     name,
			Preset:           "designated_game_fabric_optimal",
			SourceNode:       "edge-ingress",
			SinkNode:         "core-egress",
			MinCutTargetGbps: 100,
			Arcs: []DirectedArc{
				{FromNode: "edge-ingress", ToNode: "spine-a", CapacityGbps: 70},
				{FromNode: "edge-ingress", ToNode: "spine-b", CapacityGbps: 70},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 45},
				{FromNode: "spine-a", ToNode: "leaf-2", CapacityGbps: 30},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 35},
				{FromNode: "spine-b", ToNode: "leaf-3", CapacityGbps: 45},
				{FromNode: "leaf-1", ToNode: "core-egress", CapacityGbps: 45},
				{FromNode: "leaf-2", ToNode: "core-egress", CapacityGbps: 55},
				{FromNode: "leaf-3", ToNode: "core-egress", CapacityGbps: 45},
			},
		}
	}
}

// CertifyKingRao executes King-Rao-Tarjan designated-edge game blocking-flow phases
// and cross-checks exact max-flow == min-cut and flow conservation against Edmonds-Karp.
func CertifyKingRao(spec KingRaoSpec) (*KingRaoReport, error) {
	srcName := strings.TrimSpace(spec.SourceNode)
	dstName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || dstName == "" || srcName == dstName {
		return nil, errors.New("kingrao: distinct non-empty source_node and sink_node required")
	}
	if len(spec.Arcs) == 0 {
		return nil, errors.New("kingrao: at least one directed arc is required")
	}

	nodeSet := map[string]struct{}{srcName: {}, dstName: {}}
	for _, a := range spec.Arcs {
		if strings.TrimSpace(a.FromNode) == "" || strings.TrimSpace(a.ToNode) == "" || a.CapacityGbps < 0 {
			return nil, errors.New("kingrao: invalid arc endpoint or negative capacity")
		}
		nodeSet[a.FromNode] = struct{}{}
		nodeSet[a.ToNode] = struct{}{}
	}
	nodes := make([]string, 0, len(nodeSet))
	for k := range nodeSet {
		nodes = append(nodes, k)
	}
	sort.Strings(nodes)
	idOf := make(map[string]int, len(nodes))
	for i, nm := range nodes {
		idOf[nm] = i
	}
	n := len(nodes)
	s := idOf[srcName]
	t := idOf[dstName]

	adj := make([][]resEdge, n)
	rawArcs := make([][3]int64, 0, len(spec.Arcs))
	for _, a := range spec.Arcs {
		if a.CapacityGbps == 0 {
			continue
		}
		u, v := idOf[a.FromNode], idOf[a.ToNode]
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], resEdge{to: v, rev: fv, cap: a.CapacityGbps, orig: true})
		adj[v] = append(adj[v], resEdge{to: u, rev: fu, cap: 0, orig: false})
		rawArcs = append(rawArcs, [3]int64{int64(u), int64(v), a.CapacityGbps})
	}

	var maxFlow int64
	phases := 0
	designatedAssigned := 0
	saturatedDesignated := 0
	deadPrunings := 0
	pathsPushed := 0

	dist := make([]int, n)
	designatedIdx := make([]int, n) // index into cand[u]
	dead := make([]bool, n)

	for {
		for i := range dist {
			dist[i] = -1
			dead[i] = false
			designatedIdx[i] = 0
		}
		dist[s] = 0
		q := []int{s}
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, e := range adj[u] {
				if dist[e.to] == -1 && e.cap-e.flow > 0 {
					dist[e.to] = dist[u] + 1
					q = append(q, e.to)
				}
			}
		}
		if dist[t] == -1 {
			break
		}
		phases++

		// Build each vertex's deterministic admissible candidate table in L_k
		// and assign its initial designated outgoing edge e*(u).
		cand := make([][]int, n)
		for u := 0; u < n; u++ {
			if dist[u] < 0 || u == t {
				continue
			}
			for ei, e := range adj[u] {
				if dist[e.to] == dist[u]+1 && e.cap-e.flow > 0 {
					cand[u] = append(cand[u], ei)
				}
			}
			if len(cand[u]) > 0 {
				designatedAssigned++
			} else {
				dead[u] = true
				deadPrunings++
			}
		}

		advanceDesignated := func(u int) {
			for designatedIdx[u] < len(cand[u]) {
				ei := cand[u][designatedIdx[u]]
				e := adj[u][ei]
				if !dead[e.to] && e.cap-e.flow > 0 {
					return
				}
				designatedIdx[u]++
				if designatedIdx[u] < len(cand[u]) {
					designatedAssigned++
				}
			}
			if !dead[u] {
				dead[u] = true
				deadPrunings++
			}
		}

		// Follow designated-edge forest F from s until s becomes dead in L_k.
		pathV := make([]int, 0, n)
		pathEI := make([]int, 0, n)
		for !dead[s] {
			pathV = pathV[:0]
			pathEI = pathEI[:0]
			cur := s
			for cur != t {
				advanceDesignated(cur)
				if dead[cur] {
					break
				}
				ei := cand[cur][designatedIdx[cur]]
				pathV = append(pathV, cur)
				pathEI = append(pathEI, ei)
				cur = adj[cur][ei].to
			}
			if cur != t {
				// Adversary response: cur is dead; if parent exists on trail, its designated edge into cur is now retired.
				if len(pathV) > 0 {
					parent := pathV[len(pathV)-1]
					designatedIdx[parent]++
					advanceDesignated(parent)
				}
				continue
			}
			// Path in designated-edge forest reached t! Augment by bottleneck.
			var push int64 = math.MaxInt64
			for idx, u := range pathV {
				e := adj[u][pathEI[idx]]
				if rem := e.cap - e.flow; rem < push {
					push = rem
				}
			}
			for idx, u := range pathV {
				ei := pathEI[idx]
				v := adj[u][ei].to
				rev := adj[u][ei].rev
				adj[u][ei].flow += push
				adj[v][rev].flow -= push
				if adj[u][ei].cap-adj[u][ei].flow == 0 {
					saturatedDesignated++
					designatedIdx[u]++
					advanceDesignated(u)
				}
			}
			maxFlow += push
			pathsPushed++
		}
	}

	// Extract reachable residual partition S and sink side T = V \ S.
	reach := make([]bool, n)
	reach[s] = true
	rq := []int{s}
	for len(rq) > 0 {
		u := rq[0]
		rq = rq[1:]
		for _, e := range adj[u] {
			if !reach[e.to] && e.cap-e.flow > 0 {
				reach[e.to] = true
				rq = append(rq, e.to)
			}
		}
	}
	var sideS, sideT []string
	for i, nm := range nodes {
		if reach[i] {
			sideS = append(sideS, nm)
		} else {
			sideT = append(sideT, nm)
		}
	}

	var minCut int64
	var crossing []CrossingArc
	for u := 0; u < n; u++ {
		if !reach[u] {
			continue
		}
		for _, e := range adj[u] {
			if e.orig && !reach[e.to] {
				minCut += e.cap
				crossing = append(crossing, CrossingArc{
					FromNode:     nodes[u],
					ToNode:       nodes[e.to],
					CapacityGbps: e.cap,
				})
			}
		}
	}

	// Verify flow conservation at every intermediate vertex and capacity feasibility on all arcs.
	conservationOK := true
	netOut := make([]int64, n)
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.orig {
				if e.flow < 0 || e.flow > e.cap {
					conservationOK = false
				}
				netOut[u] += e.flow
				netOut[e.to] -= e.flow
			}
		}
	}
	if netOut[s] != maxFlow || netOut[t] != -maxFlow {
		conservationOK = false
	}
	for v := 0; v < n; v++ {
		if v != s && v != t && netOut[v] != 0 {
			conservationOK = false
		}
	}

	ekFlow := edmondsKarpOracle(n, s, t, rawArcs)
	cutEqOK := maxFlow == minCut
	ekOK := maxFlow == ekFlow

	target := spec.MinCutTargetGbps
	if target <= 0 {
		target = 100
	}
	shortfallPct := 0.0
	if minCut < target {
		shortfallPct = math.Round((float64(target-minCut)/float64(target))*1000) / 10
	}
	ringPct := int(math.Round(shortfallPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	assurance := 100
	diag := fmt.Sprintf("King-Rao-Tarjan designated-edge game certified min-cut %d Gbps >= %d Gbps in %d phases (%d designated assignments).",
		minCut, target, phases, designatedAssigned)

	if !cutEqOK || !conservationOK || !ekOK || minCut*100 < target*65 {
		verdict = "BLOCK_KINGRAO_CHOKE_CUT"
		gate = false
		assurance = 24
		diag = fmt.Sprintf("Designated-edge game detected severe bottleneck min-cut %d Gbps < 65%% of %d Gbps target.", minCut, target)
	} else if minCut < target {
		verdict = "WARN_KINGRAO_CUT_MARGIN"
		gate = false
		assurance = 66
		diag = fmt.Sprintf("Designated-edge min-cut %d Gbps below %d Gbps target margin.", minCut, target)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"kingrao:542:%s:%s:%d:%d:%d:%d:%s",
		spec.TopologyName, spec.Preset, n, maxFlow, minCut, designatedAssigned, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &KingRaoReport{
		ProofID:                   "krg_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              spec.TopologyName,
		Preset:                    spec.Preset,
		SourceNode:                srcName,
		SinkNode:                  dstName,
		VerticesCount:             n,
		DirectedEdgesCount:        len(rawArcs),
		BlockingPhasesCount:       phases,
		DesignatedEdgesAssigned:   designatedAssigned,
		SaturatedDesignatedArcs:   saturatedDesignated,
		DeadVertexPruningsCount:   deadPrunings,
		AugmentingPathsPushed:     pathsPushed,
		KingRaoMaxFlowGbps:        maxFlow,
		CertifiedMinCutGbps:       minCut,
		EdmondsKarpOracleFlowGbps: ekFlow,
		MinCutTargetGbps:          target,
		PartitionSourceSideS:      sideS,
		PartitionSinkSideT:        sideT,
		SaturatedCrossingArcs:     crossing,
		RiskUtilizationPct:        shortfallPct,
		ClampedRiskRingPct:        ringPct,
		MaxFlowEqualsMinCutOK:     cutEqOK,
		FlowConservationValidOK:   conservationOK,
		EdmondsKarpExactMatchOK:   ekOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GateKingRaoSafe:           gate,
		ProofDigestSHA256:         digest,
	}, nil
}
