// Package ahujaorlinflow implements Ahuja & Orlin's O(|V||E| + |V|^2 log U)
// Excess-Scaling Preflow-Push & Minimum-Cut Certifier (562nd standalone RawGo
// primitive, zero external/sibling dependencies), grounded in R. K. Ahuja &
// J. B. Orlin (Mathematical Programming 43:357-375, 1989 — "A Fast and Simple
// Algorithm for the Maximum Flow Problem").
//
// Scales excess threshold Delta = 2^floor(log2(U_0)) down to 1; in each scaling
// phase, selects an active vertex u != s, t with e(u) >= Delta of MINIMUM
// distance label d(u) and pushes delta = min(e(u), r_uw, Delta) (for w != s, t)
// along admissible arcs d(u) = d(w) + 1. Because d(w) < d(u), w satisfies
// e(w) < Delta before the push and e(w) < 2*Delta afterward, guaranteeing every
// non-saturating push moves >= Delta units of flow and bounding total
// non-saturating pushes across all O(log U) phases by O(|V|^2 log U).
package ahujaorlinflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for ahujaorlinflow.
const PrimitiveOrdinal = 562

// DirectedArc defines a directed capacitated network link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// AhujaOrlinFlowSpec configures an Ahuja-Orlin (1989) excess-scaling max-flow run.
type AhujaOrlinFlowSpec struct {
	TopologyName     string        `json:"topology_name"`
	Preset           string        `json:"preset"`
	SourceNode       string        `json:"source_node"`
	SinkNode         string        `json:"sink_node"`
	MinCutTargetGbps int64         `json:"min_cut_target_gbps"`
	Arcs             []DirectedArc `json:"arcs"`
}

// CrossingArc describes a saturated crossing arc in the certified minimum cut.
type CrossingArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// FlowCertificate captures low-level Graph.MaxFlow excess-scaling invariants.
type FlowCertificate struct {
	MaxFlow                 int64 `json:"max_flow"`
	MinCutCapacity          int64 `json:"min_cut_capacity"`
	EdmondsKarpFlow         int64 `json:"edmonds_karp_flow"`
	ScalingPhases           int   `json:"scaling_phases"`
	InitialDelta            int64 `json:"initial_delta"`
	SaturatingPushes        int   `json:"saturating_pushes"`
	NonsaturatingPushes     int   `json:"nonsaturating_pushes"`
	RelabelCount            int   `json:"relabel_count"`
	SourceSideIndices       []int `json:"source_side_indices"`
	ExcessInvariantAllOK    bool  `json:"excess_invariant_all_ok"`
	LargeNonsatPushAllOK    bool  `json:"large_nonsat_push_all_ok"`
	ScalingBoundOK          bool  `json:"scaling_bound_ok"`
	MaxFlowEqualsMinCutOK   bool  `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK bool  `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK bool  `json:"edmonds_karp_exact_match_ok"`
}

// AhujaOrlinFlowReport is the immutable SHA-256 certificate returned by CertifyAhujaOrlinFlow.
type AhujaOrlinFlowReport struct {
	ProofID                   string        `json:"proof_id"`
	PrimitiveOrdinal          int           `json:"primitive_ordinal"`
	TopologyName              string        `json:"topology_name"`
	Preset                    string        `json:"preset"`
	SourceNode                string        `json:"source_node"`
	SinkNode                  string        `json:"sink_node"`
	VerticesCount             int           `json:"vertices_count"`
	DirectedEdgesCount        int           `json:"directed_edges_count"`
	ScalingPhasesCount        int           `json:"scaling_phases_count"`
	InitialDeltaGbps          int64         `json:"initial_delta_gbps"`
	SaturatingPushesCount     int           `json:"saturating_pushes_count"`
	NonsaturatingPushesCount  int           `json:"nonsaturating_pushes_count"`
	RelabelOperationsCount    int           `json:"relabel_operations_count"`
	AhujaOrlinMaxFlowGbps     int64         `json:"ahuja_orlin_max_flow_gbps"`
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
	GateAhujaOrlinFlowSafe    bool          `json:"gate_ahuja_orlin_flow_safe"`
	ProofDigestSHA256         string        `json:"proof_digest_sha256"`
}

type resEdge struct {
	from int
	to   int
	rev  int
	cap  int64
	flow int64
	orig bool
}

// Graph is a standalone directed capacitated graph for Ahuja-Orlin excess scaling.
type Graph struct {
	n     int
	adj   [][]resEdge
	edges []struct {
		u, v int
		cap  int64
	}
}

// NewGraph allocates a graph on n >= 2 vertices.
func NewGraph(n int) *Graph {
	if n < 2 {
		n = 2
	}
	return &Graph{
		n:   n,
		adj: make([][]resEdge, n),
	}
}

// AddEdge adds a directed arc u -> v with non-negative capacity cap.
func (g *Graph) AddEdge(u, v int, cap int64) error {
	if u < 0 || u >= g.n || v < 0 || v >= g.n {
		return errors.New("ahujaorlinflow: vertex index out of range")
	}
	if cap < 0 {
		return errors.New("ahujaorlinflow: negative capacity")
	}
	g.edges = append(g.edges, struct {
		u, v int
		cap  int64
	}{u: u, v: v, cap: cap})
	if u == v || cap == 0 {
		return nil
	}
	fwdIdx := len(g.adj[u])
	revIdx := len(g.adj[v])
	g.adj[u] = append(g.adj[u], resEdge{from: u, to: v, rev: revIdx, cap: cap, orig: true})
	g.adj[v] = append(g.adj[v], resEdge{from: v, to: u, rev: fwdIdx, cap: 0, orig: false})
	return nil
}

// MaxFlow runs Ahuja & Orlin's O(|V||E| + |V|^2 log U) excess-scaling preflow-push
// algorithm from source s to sink t and cross-verifies against Edmonds-Karp.
func (g *Graph) MaxFlow(s, t int) (*FlowCertificate, error) {
	if s < 0 || s >= g.n || t < 0 || t >= g.n || s == t {
		return nil, errors.New("ahujaorlinflow: distinct valid source and sink required")
	}

	// Clone residual graph so MaxFlow is repeatable without mutating g.edges
	n := g.n
	adj := make([][]resEdge, n)
	for u := 0; u < n; u++ {
		adj[u] = make([]resEdge, len(g.adj[u]))
		copy(adj[u], g.adj[u])
	}

	excess := make([]int64, n)
	dist := make([]int, n)
	cur := make([]int, n)

	// Saturate all arcs leaving source s first, then compute exact initial reverse-BFS
	// distance labels from sink t (0..) and source s (n..) in the initial residual graph.
	var maxInitExcess int64
	for i := range adj[s] {
		e := &adj[s][i]
		rem := e.cap - e.flow
		if rem > 0 {
			e.flow += rem
			adj[e.to][e.rev].flow -= rem
			excess[s] -= rem
			excess[e.to] += rem
			if e.to != s && e.to != t && excess[e.to] > maxInitExcess {
				maxInitExcess = excess[e.to]
			}
		}
	}

	for i := 0; i < n; i++ {
		dist[i] = 2 * n
	}
	dist[t] = 0
	queue := make([]int, 0, n)
	queue = append(queue, t)
	for head := 0; head < len(queue); head++ {
		v := queue[head]
		for _, e := range adj[v] {
			rev := adj[e.to][e.rev]
			if rev.cap-rev.flow > 0 && dist[e.to] == 2*n && e.to != s {
				dist[e.to] = dist[v] + 1
				queue = append(queue, e.to)
			}
		}
	}
	dist[s] = n
	queue = queue[:0]
	queue = append(queue, s)
	for head := 0; head < len(queue); head++ {
		v := queue[head]
		for _, e := range adj[v] {
			rev := adj[e.to][e.rev]
			if rev.cap-rev.flow > 0 && dist[e.to] == 2*n && e.to != t {
				dist[e.to] = dist[v] + 1
				queue = append(queue, e.to)
			}
		}
	}

	var delta int64 = 1
	for delta*2 <= maxInitExcess {
		delta *= 2
	}
	if maxInitExcess == 0 {
		delta = 0
	}
	initDelta := delta

	// Level buckets buckets[d] for active vertices with e[v] >= delta, 0 <= d < 2*n
	maxLabel := 2*n + 2
	buckets := make([][]int, maxLabel)
	inBucket := make([]bool, n)

	satPushes := 0
	nonsatPushes := 0
	relabels := 0
	phases := 0
	excessInvariantOK := true
	largeNonsatOK := true

	enqueue := func(v int, thr int64) {
		if v == s || v == t || inBucket[v] || excess[v] < thr || dist[v] >= maxLabel {
			return
		}
		inBucket[v] = true
		buckets[dist[v]] = append(buckets[dist[v]], v)
	}

	for delta >= 1 {
		phases++
		for i := range buckets {
			buckets[i] = buckets[i][:0]
		}
		for i := range inBucket {
			inBucket[i] = false
		}
		minB := maxLabel
		for v := 0; v < n; v++ {
			if v != s && v != t {
				if excess[v] >= 2*delta {
					excessInvariantOK = false
				}
				if excess[v] >= delta && dist[v] < maxLabel {
					enqueue(v, delta)
					if dist[v] < minB {
						minB = dist[v]
					}
				}
			}
		}

		for {
			for minB < maxLabel && len(buckets[minB]) == 0 {
				minB++
			}
			if minB >= maxLabel {
				break
			}
			bSlice := buckets[minB]
			u := bSlice[len(bSlice)-1]
			buckets[minB] = bSlice[:len(bSlice)-1]
			inBucket[u] = false

			if excess[u] < delta || dist[u] >= maxLabel {
				continue
			}

			// Discharge u while excess[u] >= delta until u drops below delta or is relabeled
			for excess[u] >= delta {
				if cur[u] < len(adj[u]) {
					e := &adj[u][cur[u]]
					rem := e.cap - e.flow
					w := e.to
					if rem > 0 && dist[u] == dist[w]+1 {
						// Minimum-distance selection guarantees w != s,t => excess[w] < delta!
						if w != s && w != t && excess[w] >= delta {
							excessInvariantOK = false
						}
						pushAmt := excess[u]
						if w != s && w != t {
							capToTwoDelta := 2*delta - 1 - excess[w]
							if capToTwoDelta < pushAmt {
								pushAmt = capToTwoDelta
							}
						}
						if pushAmt > rem {
							pushAmt = rem
						}
						if pushAmt == rem {
							satPushes++
						} else {
							nonsatPushes++
							if w != s && w != t && pushAmt < delta {
								largeNonsatOK = false
							}
						}
						e.flow += pushAmt
						adj[w][e.rev].flow -= pushAmt
						excess[u] -= pushAmt
						excess[w] += pushAmt
						if w != s && w != t && excess[w] >= 2*delta {
							excessInvariantOK = false
						}
						if pushAmt == rem {
							cur[u]++
						}
						if w != s && w != t && excess[w] >= delta {
							enqueue(w, delta)
							if dist[w] < minB {
								minB = dist[w]
							}
							if excess[u] >= delta {
								enqueue(u, delta)
							}
							break
						}
					} else {
						cur[u]++
					}
				} else {
					// Relabel u
					minD := maxLabel
					for i := range adj[u] {
						rem := adj[u][i].cap - adj[u][i].flow
						if rem > 0 && adj[u][i].to >= 0 && dist[adj[u][i].to]+1 < minD {
							minD = dist[adj[u][i].to] + 1
						}
					}
					dist[u] = minD
					cur[u] = 0
					relabels++
					if dist[u] < maxLabel {
						enqueue(u, delta)
						if dist[u] < minB {
							minB = dist[u]
						}
					}
					break
				}
			}
		}

		delta /= 2
	}

	maxFlow := excess[t]

	// Verify flow conservation & capacity bounds
	flowValid := true
	net := make([]int64, n)
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if !e.orig {
				continue
			}
			if e.flow < 0 || e.flow > e.cap {
				flowValid = false
			}
			net[u] -= e.flow
			net[e.to] += e.flow
		}
	}
	for v := 0; v < n; v++ {
		if v != s && v != t && (net[v] != 0 || excess[v] != 0) {
			flowValid = false
		}
	}
	if net[t] != maxFlow || -net[s] != maxFlow {
		flowValid = false
	}

	// Minimum (S, T)-cut via residual reachability from s
	vis := make([]bool, n)
	vis[s] = true
	bfs := []int{s}
	for head := 0; head < len(bfs); head++ {
		u := bfs[head]
		for _, e := range adj[u] {
			if !vis[e.to] && e.cap-e.flow > 0 {
				vis[e.to] = true
				bfs = append(bfs, e.to)
			}
		}
	}
	var srcSide []int
	for v := 0; v < n; v++ {
		if vis[v] {
			srcSide = append(srcSide, v)
		}
	}
	var minCutCap int64
	for _, ed := range g.edges {
		if vis[ed.u] && !vis[ed.v] {
			minCutCap += ed.cap
		}
	}

	ekFlow := g.edmondsKarp(s, t)
	logPhases := phases
	if logPhases < 1 {
		logPhases = 1
	}
	// Ahuja-Orlin Theorem 4: total non-saturating pushes <= 4 * |V|^2 * phases
	scalingBoundOK := nonsatPushes <= 4*n*n*logPhases

	return &FlowCertificate{
		MaxFlow:                 maxFlow,
		MinCutCapacity:          minCutCap,
		EdmondsKarpFlow:         ekFlow,
		ScalingPhases:           phases,
		InitialDelta:            initDelta,
		SaturatingPushes:        satPushes,
		NonsaturatingPushes:     nonsatPushes,
		RelabelCount:            relabels,
		SourceSideIndices:       srcSide,
		ExcessInvariantAllOK:    excessInvariantOK,
		LargeNonsatPushAllOK:    largeNonsatOK,
		ScalingBoundOK:          scalingBoundOK,
		MaxFlowEqualsMinCutOK:   !vis[t] && maxFlow == minCutCap,
		FlowConservationValidOK: flowValid,
		EdmondsKarpExactMatchOK: maxFlow == ekFlow,
	}, nil
}

func (g *Graph) edmondsKarp(s, t int) int64 {
	n := g.n
	adj := make([][]resEdge, n)
	for u := 0; u < n; u++ {
		adj[u] = make([]resEdge, len(g.adj[u]))
		copy(adj[u], g.adj[u])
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
		for head := 0; head < len(q) && parentV[t] == -1; head++ {
			u := q[head]
			for idx, e := range adj[u] {
				if parentV[e.to] == -1 && e.cap-e.flow > 0 {
					parentV[e.to] = u
					parentE[e.to] = idx
					q = append(q, e.to)
				}
			}
		}
		if parentV[t] == -1 {
			break
		}
		var aug int64 = math.MaxInt64
		for v := t; v != s; v = parentV[v] {
			u := parentV[v]
			e := adj[u][parentE[v]]
			if rem := e.cap - e.flow; rem < aug {
				aug = rem
			}
		}
		for v := t; v != s; v = parentV[v] {
			u := parentV[v]
			idx := parentE[v]
			rev := adj[u][idx].rev
			adj[u][idx].flow += aug
			adj[v][rev].flow -= aug
		}
		total += aug
	}
	return total
}

// PresetAhujaOrlinFlowSpec returns canonical fabric presets for ahujaorlinflow (562nd).
func PresetAhujaOrlinFlowSpec(preset, topologyName string) AhujaOrlinFlowSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "ahujaorlin-fabric-562"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "ahuja_orlin_excess_scaling_optimal"
	}

	switch p {
	case "warn_ahuja_orlin_scaling_margin":
		return AhujaOrlinFlowSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "edge_ingress",
			SinkNode:         "core_egress",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "edge_ingress", ToNode: "spine_a", CapacityGbps: 64},
				{FromNode: "edge_ingress", ToNode: "spine_b", CapacityGbps: 48},
				{FromNode: "spine_a", ToNode: "spine_b", CapacityGbps: 16},
				{FromNode: "spine_a", ToNode: "leaf_east", CapacityGbps: 52},
				{FromNode: "spine_b", ToNode: "leaf_west", CapacityGbps: 48},
				{FromNode: "leaf_east", ToNode: "core_egress", CapacityGbps: 52},
				{FromNode: "leaf_west", ToNode: "core_egress", CapacityGbps: 48},
			}, // Max-flow / min-cut = 100 Gbps (< 120 target, >= 75% margin)
		}
	case "choke_ahuja_orlin_mincut_breach":
		return AhujaOrlinFlowSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "edge_ingress",
			SinkNode:         "core_egress",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "edge_ingress", ToNode: "spine_a", CapacityGbps: 80},
				{FromNode: "edge_ingress", ToNode: "spine_b", CapacityGbps: 80},
				{FromNode: "spine_a", ToNode: "choke_bridge", CapacityGbps: 22},
				{FromNode: "spine_b", ToNode: "choke_bridge", CapacityGbps: 20},
				{FromNode: "choke_bridge", ToNode: "core_egress", CapacityGbps: 36},
			}, // Choke min-cut = 36 Gbps (<< 120 target -> BLOCK)
		}
	default:
		return AhujaOrlinFlowSpec{
			TopologyName:     name,
			Preset:           "ahuja_orlin_excess_scaling_optimal",
			SourceNode:       "edge_ingress",
			SinkNode:         "core_egress",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "edge_ingress", ToNode: "spine_a", CapacityGbps: 96},
				{FromNode: "edge_ingress", ToNode: "spine_b", CapacityGbps: 84},
				{FromNode: "spine_a", ToNode: "spine_b", CapacityGbps: 24},
				{FromNode: "spine_a", ToNode: "leaf_east", CapacityGbps: 88},
				{FromNode: "spine_b", ToNode: "leaf_west", CapacityGbps: 84},
				{FromNode: "leaf_east", ToNode: "leaf_west", CapacityGbps: 20},
				{FromNode: "leaf_east", ToNode: "core_egress", CapacityGbps: 84},
				{FromNode: "leaf_west", ToNode: "core_egress", CapacityGbps: 80},
			}, // Max-flow / min-cut = 164 Gbps (>= 120 target -> PASS)
		}
	}
}

// CertifyAhujaOrlinFlow executes Ahuja & Orlin's excess-scaling algorithm on spec
// and produces a deterministic SHA-256 min-cut proof report.
func CertifyAhujaOrlinFlow(spec AhujaOrlinFlowSpec) (*AhujaOrlinFlowReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		return nil, errors.New("ahujaorlinflow: topology_name is required")
	}
	srcName := strings.TrimSpace(spec.SourceNode)
	dstName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || dstName == "" || srcName == dstName {
		return nil, errors.New("ahujaorlinflow: distinct source_node and sink_node required")
	}
	if len(spec.Arcs) == 0 {
		return nil, errors.New("ahujaorlinflow: at least one directed arc required")
	}
	target := spec.MinCutTargetGbps
	if target <= 0 {
		target = 100
	}

	nodeSet := map[string]struct{}{srcName: {}, dstName: {}}
	for _, a := range spec.Arcs {
		nodeSet[strings.TrimSpace(a.FromNode)] = struct{}{}
		nodeSet[strings.TrimSpace(a.ToNode)] = struct{}{}
	}
	names := make([]string, 0, len(nodeSet))
	for k := range nodeSet {
		if k != "" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	idxOf := make(map[string]int, len(names))
	for i, nm := range names {
		idxOf[nm] = i
	}

	g := NewGraph(len(names))
	for _, a := range spec.Arcs {
		u, okU := idxOf[strings.TrimSpace(a.FromNode)]
		v, okV := idxOf[strings.TrimSpace(a.ToNode)]
		if !okU || !okV {
			return nil, errors.New("ahujaorlinflow: invalid arc endpoint")
		}
		if err := g.AddEdge(u, v, a.CapacityGbps); err != nil {
			return nil, err
		}
	}

	cert, err := g.MaxFlow(idxOf[srcName], idxOf[dstName])
	if err != nil {
		return nil, err
	}

	inSrc := make([]bool, len(names))
	for _, v := range cert.SourceSideIndices {
		inSrc[v] = true
	}
	var partS, partT []string
	for i, nm := range names {
		if inSrc[i] {
			partS = append(partS, nm)
		} else {
			partT = append(partT, nm)
		}
	}

	var crossing []CrossingArc
	for _, a := range spec.Arcs {
		u := idxOf[strings.TrimSpace(a.FromNode)]
		v := idxOf[strings.TrimSpace(a.ToNode)]
		if inSrc[u] && !inSrc[v] && a.CapacityGbps > 0 {
			crossing = append(crossing, CrossingArc{
				FromNode:     strings.TrimSpace(a.FromNode),
				ToNode:       strings.TrimSpace(a.ToNode),
				CapacityGbps: a.CapacityGbps,
			})
		}
	}

	var riskPct float64
	if cert.MinCutCapacity >= target {
		riskPct = math.Round((float64(target)/float64(cert.MinCutCapacity))*500) / 10
	} else {
		deficit := float64(target-cert.MinCutCapacity) / float64(target)
		riskPct = math.Round((50.0+deficit*100.0)*10) / 10
	}
	ringPct := int(math.Round(riskPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	scalingAllOK := cert.ExcessInvariantAllOK && cert.LargeNonsatPushAllOK && cert.ScalingBoundOK

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Ahuja-Orlin excess-scaling certified min-cut %d Gbps >= %d Gbps (%d phases, %d nonsat pushes, EK=%d Gbps)",
		cert.MinCutCapacity, target, cert.ScalingPhases, cert.NonsaturatingPushes, cert.EdmondsKarpFlow)

	switch {
	case !scalingAllOK || !cert.MaxFlowEqualsMinCutOK || !cert.FlowConservationValidOK || !cert.EdmondsKarpExactMatchOK:
		verdict = "BLOCK_AHUJAORLINFLOW_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Excess-scaling invariant, flow conservation, or Edmonds-Karp equivalence failed"
	case cert.MinCutCapacity*4 < target*3:
		verdict = "BLOCK_AHUJAORLINFLOW_CHOKE_CUT"
		gateSafe = false
		assurance = 20
		diag = fmt.Sprintf("Choke cut %d Gbps breaches 75%% fabric floor for %d Gbps target", cert.MinCutCapacity, target)
	case cert.MinCutCapacity < target:
		verdict = "WARN_AHUJAORLINFLOW_SCALING_MARGIN"
		gateSafe = true
		assurance = 76
		diag = fmt.Sprintf("Min-cut %d Gbps below nominal %d Gbps target but above 75%% resilience floor", cert.MinCutCapacity, target)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "ahujaorlinflow:%d:%s:%s:%d:%d:%d:%s:%v",
		PrimitiveOrdinal, name, spec.Preset, cert.MaxFlow, cert.MinCutCapacity, cert.ScalingPhases, verdict, gateSafe)
	digest := hex.EncodeToString(h.Sum(nil))

	return &AhujaOrlinFlowReport{
		ProofID:                   "aof_" + digest[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              name,
		Preset:                    spec.Preset,
		SourceNode:                srcName,
		SinkNode:                  dstName,
		VerticesCount:             len(names),
		DirectedEdgesCount:        len(spec.Arcs),
		ScalingPhasesCount:        cert.ScalingPhases,
		InitialDeltaGbps:          cert.InitialDelta,
		SaturatingPushesCount:     cert.SaturatingPushes,
		NonsaturatingPushesCount:  cert.NonsaturatingPushes,
		RelabelOperationsCount:    cert.RelabelCount,
		AhujaOrlinMaxFlowGbps:     cert.MaxFlow,
		CertifiedMinCutGbps:       cert.MinCutCapacity,
		EdmondsKarpOracleFlowGbps: cert.EdmondsKarpFlow,
		MinCutTargetGbps:          target,
		PartitionSourceSideS:      partS,
		PartitionSinkSideT:        partT,
		SaturatedCrossingArcs:     crossing,
		RiskUtilizationPct:        riskPct,
		ClampedRiskRingPct:        ringPct,
		ExcessScalingBoundOK:      scalingAllOK,
		MaxFlowEqualsMinCutOK:     cert.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   cert.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:   cert.EdmondsKarpExactMatchOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GateAhujaOrlinFlowSafe:    gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
