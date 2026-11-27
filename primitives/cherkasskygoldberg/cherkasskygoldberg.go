// Package cherkasskygoldberg implements the 534th standalone RawGo primitive:
// B. V. Cherkassky & A. V. Goldberg (Algorithmica 19(4):390-410, 1997,
// "On Implementing the Push-Relabel Method for the Maximum Flow Problem")
// highest-label preflow push-relabel O(V^2 * sqrt(E)) maximum-flow and minimum
// s-t cut certifier equipped with both Global Relabeling (reverse BFS from t)
// and Gap Relabeling (empty distance-layer pruning) heuristics, Phase-II
// preflow-to-flow conversion, and independent Edmonds-Karp oracle verification.
//
// Zero third-party dependencies. Zero sibling RawGo primitive imports.
package cherkasskygoldberg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for cherkasskygoldberg.
const PrimitiveOrdinal = 534

// DirectedArc defines a capacitated directed trunk link u -> v in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// CherkasskyGoldbergSpec configures a Cherkassky-Goldberg (1997) max-flow / min-cut run.
type CherkasskyGoldbergSpec struct {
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

// CherkasskyGoldbergReport is the auditable mathematical proof artifact for the 534th primitive.
type CherkasskyGoldbergReport struct {
	ProofID                       string             `json:"proof_id"`
	PrimitiveOrdinal              int                `json:"primitive_ordinal"`
	TopologyName                  string             `json:"topology_name"`
	Preset                        string             `json:"preset"`
	SourceNode                    string             `json:"source_node"`
	SinkNode                      string             `json:"sink_node"`
	VerticesCount                 int                `json:"vertices_count"`
	DirectedEdgesCount            int                `json:"directed_edges_count"`
	SaturatingPushesCount         int                `json:"saturating_pushes_count"`
	NonSaturatingPushesCount      int                `json:"non_saturating_pushes_count"`
	RelabelOperationsCount        int                `json:"relabel_operations_count"`
	GlobalRelabelsCount           int                `json:"global_relabels_count"`
	GapRelabelEventsCount         int                `json:"gap_relabel_events_count"`
	GapVerticesPrunedCount        int                `json:"gap_vertices_pruned_count"`
	PushRelabelMaxFlowGbps        int64              `json:"push_relabel_max_flow_gbps"`
	CertifiedMinCutGbps           int64              `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps     int64              `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps              int64              `json:"min_cut_target_gbps"`
	PartitionSourceSideS          []string           `json:"partition_source_side_s"`
	PartitionSinkSideT            []string           `json:"partition_sink_side_t"`
	SaturatedCrossingArcs         []CrossingArcAudit `json:"saturated_crossing_arcs"`
	RiskUtilizationPct            float64            `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int                `json:"clamped_risk_ring_pct"`
	AssuranceScorePct             int                `json:"assurance_score_pct"`
	MaxFlowEqualsMinCutOK         bool               `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK       bool               `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK       bool               `json:"edmonds_karp_exact_match_ok"`
	Diagnostic                    string             `json:"diagnostic"`
	Verdict                       string             `json:"verdict"`
	GateCherkasskyGoldbergSafe    bool               `json:"gate_cherkassky_goldberg_safe"`
	ProofDigestSHA256             string             `json:"proof_digest_sha256"`
}

type resEdge struct {
	to   int
	rev  int
	cap  int64
	flow int64
	orig bool
}

// SolveHighestLabelPushRelabel runs Cherkassky & Goldberg's (1997) highest-label
// preflow push-relabel algorithm with Global Relabeling and Gap Relabeling heuristics,
// followed by Phase-II excess return to s so every internal vertex has exact 0 excess.
func SolveHighestLabelPushRelabel(
	n int,
	src, sink int,
	edges [][3]int64, // [u, v, cap]
) (
	maxFlow int64,
	minCut int64,
	sideS []bool,
	crossing [][3]int64,
	satPushes, nonSatPushes, relabels, globalRelabels, gapEvents, gapPruned int,
	conservationOK bool,
) {
	adj := make([][]resEdge, n)
	addEdge := func(u, v int, c int64) {
		fwd := resEdge{to: v, rev: len(adj[v]), cap: c, orig: true}
		bwd := resEdge{to: u, rev: len(adj[u]), cap: 0, orig: false}
		adj[u] = append(adj[u], fwd)
		adj[v] = append(adj[v], bwd)
	}
	for _, e := range edges {
		if e[2] > 0 {
			addEdge(int(e[0]), int(e[1]), e[2])
		}
	}

	excess := make([]int64, n)
	dist := make([]int, n)
	cur := make([]int, n)
	inBucket := make([]bool, n)
	buckets := make([][]int, 2*n+2)
	labelCount := make([]int, 2*n+2)
	maxActive := -1

	activate := func(v int) {
		if v == src || v == sink || inBucket[v] || excess[v] <= 0 || dist[v] >= n {
			return
		}
		inBucket[v] = true
		d := dist[v]
		buckets[d] = append(buckets[d], v)
		if d > maxActive {
			maxActive = d
		}
	}

	// Global relabeling via exact reverse BFS from sink in residual graph (e_rev.cap - e_rev.flow > 0).
	globalRelabel := func() {
		globalRelabels++
		for i := range labelCount {
			labelCount[i] = 0
		}
		for i := range buckets {
			buckets[i] = buckets[i][:0]
		}
		for v := 0; v < n; v++ {
			dist[v] = n
			inBucket[v] = false
			cur[v] = 0
		}
		maxActive = -1

		dist[sink] = 0
		q := make([]int, 0, n)
		q = append(q, sink)
		for head := 0; head < len(q); head++ {
			u := q[head]
			for _, e := range adj[u] {
				v := e.to
				if v == src || dist[v] < n {
					continue
				}
				revEdge := adj[v][e.rev]
				if revEdge.cap-revEdge.flow > 0 {
					dist[v] = dist[u] + 1
					q = append(q, v)
				}
			}
		}
		dist[src] = n
		for v := 0; v < n; v++ {
			labelCount[dist[v]]++
			activate(v)
		}
	}

	// Initial preflow saturation from src.
	for i := range adj[src] {
		e := &adj[src][i]
		if e.cap > 0 {
			delta := e.cap
			e.flow += delta
			adj[e.to][e.rev].flow -= delta
			excess[src] -= delta
			excess[e.to] += delta
			satPushes++
		}
	}

	globalRelabel()
	workSinceGlobal := 0

	push := func(u, idx int) {
		e := &adj[u][idx]
		res := e.cap - e.flow
		delta := excess[u]
		if res < delta {
			delta = res
		}
		if delta <= 0 {
			return
		}
		if delta == res {
			satPushes++
		} else {
			nonSatPushes++
		}
		e.flow += delta
		adj[e.to][e.rev].flow -= delta
		excess[u] -= delta
		excess[e.to] += delta
		activate(e.to)
	}

	relabel := func(u int) {
		oldD := dist[u]
		// Gap relabeling heuristic (Cherkassky-Goldberg 1997, Section 2.2):
		// If u was the ONLY vertex at distance oldD (< n), all vertices w with oldD <= dist[w] < n
		// are severed from sink t and can be lifted straight to n.
		if oldD < n && labelCount[oldD] == 1 {
			gapEvents++
			for w := 0; w < n; w++ {
				if w != src && w != sink && dist[w] >= oldD && dist[w] < n {
					labelCount[dist[w]]--
					dist[w] = n
					labelCount[n]++
					inBucket[w] = false
					gapPruned++
				}
			}
			return
		}

		relabels++
		workSinceGlobal++
		minD := 2 * n
		for _, e := range adj[u] {
			if e.cap-e.flow > 0 && dist[e.to]+1 < minD {
				minD = dist[e.to] + 1
			}
		}
		labelCount[oldD]--
		dist[u] = minD
		labelCount[minD]++
		cur[u] = 0
	}

	// Phase I: Highest-label active discharge to sink t.
	for maxActive >= 0 {
		if len(buckets[maxActive]) == 0 {
			maxActive--
			continue
		}
		last := len(buckets[maxActive]) - 1
		u := buckets[maxActive][last]
		buckets[maxActive] = buckets[maxActive][:last]
		inBucket[u] = false

		if dist[u] != maxActive || dist[u] >= n || excess[u] <= 0 {
			continue
		}

		for excess[u] > 0 && dist[u] < n {
			if cur[u] < len(adj[u]) {
				e := adj[u][cur[u]]
				if e.cap-e.flow > 0 && dist[u] == dist[e.to]+1 {
					push(u, cur[u])
				} else {
					cur[u]++
				}
			} else {
				relabel(u)
				if workSinceGlobal >= n {
					workSinceGlobal = 0
					globalRelabel()
					break
				}
			}
		}
		if excess[u] > 0 && dist[u] < n {
			activate(u)
		}
	}

	// Phase II: Return any unreachable internal excess (dist >= n) back to source s
	// via reverse BFS from s so the final flow obeys strict conservation at every internal node.
	for {
		hasExcess := false
		for v := 0; v < n; v++ {
			if v != src && v != sink && excess[v] > 0 {
				hasExcess = true
				break
			}
		}
		if !hasExcess {
			break
		}
		dSrc := make([]int, n)
		for v := range dSrc {
			dSrc[v] = 2 * n
		}
		dSrc[src] = 0
		q := []int{src}
		for head := 0; head < len(q); head++ {
			u := q[head]
			for _, e := range adj[u] {
				v := e.to
				if v == sink || dSrc[v] < 2*n {
					continue
				}
				revEdge := adj[v][e.rev]
				if revEdge.cap-revEdge.flow > 0 {
					dSrc[v] = dSrc[u] + 1
					q = append(q, v)
				}
			}
		}
		progressed := false
		for v := 0; v < n; v++ {
			if v == src || v == sink || excess[v] <= 0 {
				continue
			}
			for idx := range adj[v] {
				e := &adj[v][idx]
				if e.cap-e.flow > 0 && dSrc[v] == dSrc[e.to]+1 {
					delta := excess[v]
					if e.cap-e.flow < delta {
						delta = e.cap - e.flow
					}
					e.flow += delta
					adj[e.to][e.rev].flow -= delta
					excess[v] -= delta
					excess[e.to] += delta
					progressed = true
					if excess[v] == 0 {
						break
					}
				}
			}
		}
		if !progressed {
			break
		}
	}

	maxFlow = excess[sink]
	conservationOK = (-excess[src] == maxFlow)
	for v := 0; v < n; v++ {
		if v != src && v != sink && excess[v] != 0 {
			conservationOK = false
		}
		for _, e := range adj[v] {
			if e.orig && (e.flow < 0 || e.flow > e.cap) {
				conservationOK = false
			}
		}
	}

	// Extract exact minimum s-t cut (S, T) by forward BFS from src in residual graph.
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
			c := adj[u][parentE[v]].cap
			if c < aug {
				aug = c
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

// PresetCherkasskyGoldbergSpec returns deterministic topologies ("resilient_anycast_mesh",
// "warn_trunk_margin_squeeze", "choke_severed_backbone_cut") for RawXForge & MVC.
func PresetCherkasskyGoldbergSpec(preset, topologyName string) CherkasskyGoldbergSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "cherkassky-goldberg-backbone-534"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "resilient_anycast_mesh"
	}

	var arcs []DirectedArc
	var target int64 = 80

	switch p {
	case "warn_trunk_margin_squeeze":
		// Min-cut = 84 Gbps vs target 80 Gbps (within 15% warning margin: 84 < 92).
		arcs = []DirectedArc{
			{FromNode: "anycast-ingress", ToNode: "pop-us-east", CapacityGbps: 50},
			{FromNode: "anycast-ingress", ToNode: "pop-eu-central", CapacityGbps: 50},
			{FromNode: "pop-us-east", ToNode: "pop-eu-central", CapacityGbps: 20},
			{FromNode: "pop-us-east", ToNode: "spine-alpha", CapacityGbps: 42},
			{FromNode: "pop-eu-central", ToNode: "spine-beta", CapacityGbps: 42},
			{FromNode: "spine-alpha", ToNode: "spine-beta", CapacityGbps: 15},
			{FromNode: "spine-alpha", ToNode: "origin-egress", CapacityGbps: 55},
			{FromNode: "spine-beta", ToNode: "origin-egress", CapacityGbps: 55},
			// Disconnected spur that triggers Gap Relabeling once spine saturates!
			{FromNode: "pop-us-east", ToNode: "island-relay-1", CapacityGbps: 18},
			{FromNode: "island-relay-1", ToNode: "island-relay-2", CapacityGbps: 18},
		}
	case "choke_severed_backbone_cut":
		// Min-cut = 46 Gbps < target 80 Gbps -> BLOCK_CHERKASSKYGOLDBERG_TRUNK_CHOKE!
		arcs = []DirectedArc{
			{FromNode: "anycast-ingress", ToNode: "pop-us-east", CapacityGbps: 50},
			{FromNode: "anycast-ingress", ToNode: "pop-eu-central", CapacityGbps: 50},
			{FromNode: "pop-us-east", ToNode: "spine-alpha", CapacityGbps: 24},
			{FromNode: "pop-eu-central", ToNode: "spine-beta", CapacityGbps: 22},
			{FromNode: "spine-alpha", ToNode: "origin-egress", CapacityGbps: 55},
			{FromNode: "spine-beta", ToNode: "origin-egress", CapacityGbps: 55},
			{FromNode: "pop-eu-central", ToNode: "island-relay-1", CapacityGbps: 16},
			{FromNode: "island-relay-1", ToNode: "island-relay-2", CapacityGbps: 16},
		}
	default:
		p = "resilient_anycast_mesh"
		// Min-cut = 120 Gbps >= 1.15 * 80 Gbps -> PASS!
		arcs = []DirectedArc{
			{FromNode: "anycast-ingress", ToNode: "pop-us-east", CapacityGbps: 70},
			{FromNode: "anycast-ingress", ToNode: "pop-eu-central", CapacityGbps: 70},
			{FromNode: "pop-us-east", ToNode: "pop-eu-central", CapacityGbps: 25},
			{FromNode: "pop-eu-central", ToNode: "pop-us-east", CapacityGbps: 25},
			{FromNode: "pop-us-east", ToNode: "spine-alpha", CapacityGbps: 60},
			{FromNode: "pop-eu-central", ToNode: "spine-beta", CapacityGbps: 60},
			{FromNode: "spine-alpha", ToNode: "spine-beta", CapacityGbps: 20},
			{FromNode: "spine-alpha", ToNode: "origin-egress", CapacityGbps: 75},
			{FromNode: "spine-beta", ToNode: "origin-egress", CapacityGbps: 75},
			{FromNode: "pop-us-east", ToNode: "island-relay-1", CapacityGbps: 15},
			{FromNode: "island-relay-1", ToNode: "island-relay-2", CapacityGbps: 15},
		}
	}

	return CherkasskyGoldbergSpec{
		TopologyName:     name,
		Preset:           p,
		SourceNode:       "anycast-ingress",
		SinkNode:         "origin-egress",
		MinCutTargetGbps: target,
		Arcs:             arcs,
	}
}

// CertifyCherkasskyGoldberg executes Cherkassky-Goldberg (1997) highest-label push-relabel
// with global + gap relabeling and verifies duality + Edmonds-Karp oracle equality.
func CertifyCherkasskyGoldberg(spec CherkasskyGoldbergSpec) (*CherkasskyGoldbergReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "cherkassky-goldberg-backbone-534"
	}
	srcName := strings.TrimSpace(spec.SourceNode)
	sinkName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || sinkName == "" || srcName == sinkName {
		return nil, errors.New("cherkasskygoldberg: distinct non-empty source_node and sink_node required")
	}
	if len(spec.Arcs) == 0 {
		return nil, errors.New("cherkasskygoldberg: at least one directed arc required")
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

	src := nodeIdx[srcName]
	sink := nodeIdx[sinkName]

	mf, mc, sideS, crossRaw, satP, nonSatP, relabs, globRelabs, gapEv, gapPruned, consOK :=
		SolveHighestLabelPushRelabel(len(nodes), src, sink, rawEdges)
	ekFlow := SolveEdmondsKarpOracle(len(nodes), src, sink, rawEdges)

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
		target = 80
	}

	// Risk utilization reflects target demand relative to certified min-cut capacity.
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
	diag := fmt.Sprintf("Cherkassky-Goldberg (534th) certified minCut=%d Gbps >= %d Gbps (%d sat pushes, %d global relabels, %d gap-pruned nodes).",
		mc, target, satP, globRelabs, gapPruned)

	if !dualityOK || !consOK || !ekOK {
		verdict = "BLOCK_CHERKASSKYGOLDBERG_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Push-relabel duality, flow conservation, or Edmonds-Karp oracle parity failed."
	} else if mc < target {
		verdict = "BLOCK_CHERKASSKYGOLDBERG_TRUNK_CHOKE"
		gateSafe = false
		assurance = 24
		diag = fmt.Sprintf("Backbone min-cut %d Gbps below %d Gbps SLA floor (%d crossing arcs saturated).",
			mc, target, len(crossing))
	} else if mc*100 < target*115 {
		verdict = "WARN_CHERKASSKYGOLDBERG_TRUNK_MARGIN"
		gateSafe = true
		assurance = 76
		diag = fmt.Sprintf("Backbone min-cut %d Gbps within 15%% margin of %d Gbps floor (%d gap-pruned nodes).",
			mc, target, gapPruned)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"cherkasskygoldberg:534|%s|%s|%d|%d|%d|%d|%d|%s",
		name, spec.Preset, mf, mc, ekFlow, globRelabs, gapPruned, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &CherkasskyGoldbergReport{
		ProofID:                    "chg_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		TopologyName:               name,
		Preset:                     spec.Preset,
		SourceNode:                 srcName,
		SinkNode:                   sinkName,
		VerticesCount:              len(nodes),
		DirectedEdgesCount:         len(spec.Arcs),
		SaturatingPushesCount:      satP,
		NonSaturatingPushesCount:   nonSatP,
		RelabelOperationsCount:     relabs,
		GlobalRelabelsCount:        globRelabs,
		GapRelabelEventsCount:      gapEv,
		GapVerticesPrunedCount:     gapPruned,
		PushRelabelMaxFlowGbps:     mf,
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
		GateCherkasskyGoldbergSafe: gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
