// Package preflowpush implements Ahuja & Orlin's Deterministic Excess-Scaling
// Push-Relabel Max-Flow / Min-Cut Certifier (546th standalone RawGo primitive,
// zero external/sibling dependencies), grounded in R. K. Ahuja & J. B. Orlin
// (Operations Research 37(5):748-756, 1989 — "A Fast and Simple Algorithm for
// the Maximum Flow Problem").
//
// Across geometric excess-scaling phases Delta = 2^k .. 1, the algorithm
// selects among active vertices {v != s,t : e(v) > Delta/2} one with MINIMUM
// distance label d(u). Because d(w) = d(u) - 1 implies w is not large-excess
// (e(w) <= Delta/2), capping non-saturating pushes by Delta - e(w) preserves
// e(v) <= Delta at every interior vertex and guarantees every non-saturating
// push carries >= Delta/2 units of flow, running in O(nm + n^2 log U) time.
package preflowpush

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for preflowpush.
const PrimitiveOrdinal = 546

// DirectedArc defines a directed capacitated link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// PreflowPushSpec configures an Ahuja-Orlin (1989) excess-scaling certification run.
type PreflowPushSpec struct {
	TopologyName     string        `json:"topology_name"`
	Preset           string        `json:"preset"`
	SourceNode       string        `json:"source_node"`
	SinkNode         string        `json:"sink_node"`
	MinCutTargetGbps int64         `json:"min_cut_target_gbps"`
	Arcs             []DirectedArc `json:"arcs"`
}

// CrossingArc describes a saturated crossing arc in the certified min-cut.
type CrossingArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// PreflowPushReport is the immutable SHA-256 certificate returned by CertifyPreflowPush.
type PreflowPushReport struct {
	ProofID                   string        `json:"proof_id"`
	PrimitiveOrdinal          int           `json:"primitive_ordinal"`
	TopologyName              string        `json:"topology_name"`
	Preset                    string        `json:"preset"`
	SourceNode                string        `json:"source_node"`
	SinkNode                  string        `json:"sink_node"`
	VerticesCount             int           `json:"vertices_count"`
	DirectedEdgesCount        int           `json:"directed_edges_count"`
	ScalingPhasesExecuted     int           `json:"scaling_phases_executed"`
	SaturatingPushesCount     int           `json:"saturating_pushes_count"`
	NonSaturatingPushesCount  int           `json:"non_saturating_pushes_count"`
	DistanceRelabelsCount     int           `json:"distance_relabels_count"`
	PreflowMaxFlowGbps        int64         `json:"preflow_max_flow_gbps"`
	CertifiedMinCutGbps       int64         `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps int64         `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps          int64         `json:"min_cut_target_gbps"`
	PartitionSourceSideS      []string      `json:"partition_source_side_s"`
	PartitionSinkSideT        []string      `json:"partition_sink_side_t"`
	SaturatedCrossingArcs     []CrossingArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct        float64       `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int           `json:"clamped_risk_ring_pct"`
	ExcessScalingBoundOK      bool          `json:"excess_scaling_bound_ok"`
	MaxFlowEqualsMinCutOK     bool          `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK   bool          `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK   bool          `json:"edmonds_karp_exact_match_ok"`
	AssuranceScorePct         int           `json:"assurance_score_pct"`
	Diagnostic                string        `json:"diagnostic"`
	Verdict                   string        `json:"verdict"`
	GatePreflowPushSafe       bool          `json:"gate_preflow_push_safe"`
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
	pv := make([]int, n)
	pe := make([]int, n)
	for {
		for i := range pv {
			pv[i] = -1
		}
		pv[s] = s
		q := []int{s}
		for len(q) > 0 && pv[t] == -1 {
			u := q[0]
			q = q[1:]
			for ei, e := range adj[u] {
				if pv[e.to] == -1 && e.cap-e.flow > 0 {
					pv[e.to] = u
					pe[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if pv[t] == -1 {
			break
		}
		var push int64 = math.MaxInt64
		for cur := t; cur != s; cur = pv[cur] {
			p := pv[cur]
			if rem := adj[p][pe[cur]].cap - adj[p][pe[cur]].flow; rem < push {
				push = rem
			}
		}
		for cur := t; cur != s; cur = pv[cur] {
			p := pv[cur]
			ei := pe[cur]
			rev := adj[p][ei].rev
			adj[p][ei].flow += push
			adj[cur][rev].flow -= push
		}
		total += push
	}
	return total
}

// PresetPreflowPushSpec returns deterministic Spine-Leaf / Core-Edge network topologies.
func PresetPreflowPushSpec(preset, topologyName string) PreflowPushSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "preflowpush-fabric-546"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "excess_scaling_fabric_optimal"
	}

	switch p {
	case "warn_excess_scaling_margin":
		return PreflowPushSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "edge-ingress",
			SinkNode:         "core-egress",
			MinCutTargetGbps: 110,
			Arcs: []DirectedArc{
				{FromNode: "edge-ingress", ToNode: "spine-1", CapacityGbps: 60},
				{FromNode: "edge-ingress", ToNode: "spine-2", CapacityGbps: 55},
				{FromNode: "spine-1", ToNode: "leaf-a", CapacityGbps: 48},
				{FromNode: "spine-2", ToNode: "leaf-b", CapacityGbps: 46},
				{FromNode: "leaf-a", ToNode: "core-egress", CapacityGbps: 48},
				{FromNode: "leaf-b", ToNode: "core-egress", CapacityGbps: 46},
			},
		}
	case "choke_excess_scaling_cut":
		return PreflowPushSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "edge-ingress",
			SinkNode:         "core-egress",
			MinCutTargetGbps: 110,
			Arcs: []DirectedArc{
				{FromNode: "edge-ingress", ToNode: "spine-1", CapacityGbps: 70},
				{FromNode: "edge-ingress", ToNode: "spine-2", CapacityGbps: 70},
				{FromNode: "spine-1", ToNode: "transit-gate", CapacityGbps: 28},
				{FromNode: "spine-2", ToNode: "transit-gate", CapacityGbps: 24},
				{FromNode: "transit-gate", ToNode: "core-egress", CapacityGbps: 36},
			},
		}
	default:
		return PreflowPushSpec{
			TopologyName:     name,
			Preset:           "excess_scaling_fabric_optimal",
			SourceNode:       "edge-ingress",
			SinkNode:         "core-egress",
			MinCutTargetGbps: 110,
			Arcs: []DirectedArc{
				{FromNode: "edge-ingress", ToNode: "spine-1", CapacityGbps: 80},
				{FromNode: "edge-ingress", ToNode: "spine-2", CapacityGbps: 80},
				{FromNode: "spine-1", ToNode: "leaf-a", CapacityGbps: 50},
				{FromNode: "spine-1", ToNode: "leaf-b", CapacityGbps: 35},
				{FromNode: "spine-2", ToNode: "leaf-b", CapacityGbps: 35},
				{FromNode: "spine-2", ToNode: "leaf-c", CapacityGbps: 50},
				{FromNode: "leaf-a", ToNode: "core-egress", CapacityGbps: 50},
				{FromNode: "leaf-b", ToNode: "core-egress", CapacityGbps: 60},
				{FromNode: "leaf-c", ToNode: "core-egress", CapacityGbps: 50},
			},
		}
	}
}

// CertifyPreflowPush executes Ahuja-Orlin excess-scaling push-relabel and cross-checks Edmonds-Karp.
func CertifyPreflowPush(spec PreflowPushSpec) (*PreflowPushReport, error) {
	srcName := strings.TrimSpace(spec.SourceNode)
	dstName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || dstName == "" || srcName == dstName || len(spec.Arcs) == 0 {
		return nil, errors.New("preflowpush: distinct source/sink and non-empty arcs required")
	}

	nodeSet := map[string]struct{}{srcName: {}, dstName: {}}
	for _, a := range spec.Arcs {
		if strings.TrimSpace(a.FromNode) == "" || strings.TrimSpace(a.ToNode) == "" || a.CapacityGbps < 0 {
			return nil, errors.New("preflowpush: invalid arc")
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
	s, t := idOf[srcName], idOf[dstName]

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

	excess := make([]int64, n)
	dist := make([]int, n)
	curArc := make([]int, n)
	dist[s] = n

	// Saturate all outgoing arcs from source s.
	var maxInitExcess int64
	for ei := range adj[s] {
		c := adj[s][ei].cap
		if c > 0 {
			v := adj[s][ei].to
			rev := adj[s][ei].rev
			adj[s][ei].flow += c
			adj[v][rev].flow -= c
			excess[s] -= c
			excess[v] += c
			if v != s && v != t && excess[v] > maxInitExcess {
				maxInitExcess = excess[v]
			}
		}
	}

	var delta int64 = 1
	for delta < maxInitExcess {
		delta <<= 1
	}

	phases := 0
	satPushes := 0
	nonSatPushes := 0
	relabels := 0
	excessBoundOK := true

	for delta >= 1 {
		phases++
		half := delta / 2 // when delta==1, half==0, so e(u) > 0

		// Verify Ahuja-Orlin excess invariant at start of phase: all interior vertices have e(v) <= delta.
		for v := 0; v < n; v++ {
			if v != s && v != t && excess[v] > delta {
				excessBoundOK = false
			}
		}

		for {
			// Pick active vertex u != s,t with e(u) > half and MINIMUM distance label d(u).
			pick := -1
			bestD := math.MaxInt
			for v := 0; v < n; v++ {
				if v == s || v == t || excess[v] <= half {
					continue
				}
				if dist[v] < bestD {
					bestD = dist[v]
					pick = v
				}
			}
			if pick == -1 {
				break
			}

			u := pick
			pushedOrRelabeled := false
			for curArc[u] < len(adj[u]) {
				ei := curArc[u]
				e := adj[u][ei]
				rem := e.cap - e.flow
				if rem > 0 && dist[u] == dist[e.to]+1 {
					w := e.to
					pushAmt := excess[u]
					if rem < pushAmt {
						pushAmt = rem
					}
					if w != s && w != t {
						room := delta - excess[w]
						if room < pushAmt {
							pushAmt = room
						}
					}
					if pushAmt > 0 {
						rev := e.rev
						adj[u][ei].flow += pushAmt
						adj[w][rev].flow -= pushAmt
						excess[u] -= pushAmt
						excess[w] += pushAmt
						if w != s && w != t && excess[w] > delta {
							excessBoundOK = false
						}
						if pushAmt == rem {
							satPushes++
						} else {
							nonSatPushes++
						}
						pushedOrRelabeled = true
						break
					}
				}
				curArc[u]++
			}
			if !pushedOrRelabeled {
				minNeighborD := math.MaxInt
				for _, e := range adj[u] {
					if e.cap-e.flow > 0 && dist[e.to] < minNeighborD {
						minNeighborD = dist[e.to]
					}
				}
				if minNeighborD < math.MaxInt {
					dist[u] = minNeighborD + 1
				} else {
					dist[u] = 2 * n
				}
				curArc[u] = 0
				relabels++
			}
		}

		if delta == 1 {
			break
		}
		delta >>= 1
	}

	maxFlow := excess[t]

	// Extract reachable source-side partition S in final residual network.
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
		if v != s && v != t && (netOut[v] != 0 || excess[v] != 0) {
			conservationOK = false
		}
	}

	ekFlow := edmondsKarpOracle(n, s, t, rawArcs)
	cutEqOK := maxFlow == minCut
	ekOK := maxFlow == ekFlow

	target := spec.MinCutTargetGbps
	if target <= 0 {
		target = 110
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
	diag := fmt.Sprintf("Ahuja-Orlin excess-scaling certified min-cut %d Gbps >= %d Gbps across %d Delta-phases (%d non-sat pushes).",
		minCut, target, phases, nonSatPushes)

	if !excessBoundOK || !cutEqOK || !conservationOK || !ekOK || minCut*100 < target*65 {
		verdict = "BLOCK_PREFLOWPUSH_CHOKE_CUT"
		gate = false
		assurance = 24
		diag = fmt.Sprintf("Excess-scaling detected severe bottleneck min-cut %d Gbps < 65%% of %d Gbps target.", minCut, target)
	} else if minCut < target {
		verdict = "WARN_PREFLOWPUSH_CUT_MARGIN"
		gate = false
		assurance = 67
		diag = fmt.Sprintf("Excess-scaling min-cut %d Gbps below %d Gbps target margin.", minCut, target)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"preflowpush:546:%s:%s:%d:%d:%d:%d:%s",
		spec.TopologyName, spec.Preset, n, maxFlow, minCut, phases, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &PreflowPushReport{
		ProofID:                   "pfp_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              spec.TopologyName,
		Preset:                    spec.Preset,
		SourceNode:                srcName,
		SinkNode:                  dstName,
		VerticesCount:             n,
		DirectedEdgesCount:        len(rawArcs),
		ScalingPhasesExecuted:     phases,
		SaturatingPushesCount:     satPushes,
		NonSaturatingPushesCount:  nonSatPushes,
		DistanceRelabelsCount:     relabels,
		PreflowMaxFlowGbps:        maxFlow,
		CertifiedMinCutGbps:       minCut,
		EdmondsKarpOracleFlowGbps: ekFlow,
		MinCutTargetGbps:          target,
		PartitionSourceSideS:      sideS,
		PartitionSinkSideT:        sideT,
		SaturatedCrossingArcs:     crossing,
		RiskUtilizationPct:        shortfallPct,
		ClampedRiskRingPct:        ringPct,
		ExcessScalingBoundOK:      excessBoundOK,
		MaxFlowEqualsMinCutOK:     cutEqOK,
		FlowConservationValidOK:   conservationOK,
		EdmondsKarpExactMatchOK:   ekOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GatePreflowPushSafe:       gate,
		ProofDigestSHA256:         digest,
	}, nil
}
