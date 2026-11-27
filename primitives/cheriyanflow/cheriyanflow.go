// Package cheriyanflow implements Cheriyan & Maheshwari's O(|V|^2 * sqrt(|E|))
// Highest-Label Preflow-Push & Gap-Relabeling Max-Flow / Min-Cut Certifier
// (558th standalone RawGo primitive, zero external/sibling dependencies),
// grounded in J. Cheriyan & S. N. Maheshwari (SIAM Journal on Computing
// 18(6):1057-1086, 1989 — "Analysis of Preflow Push Algorithms for Maximum
// Network Flow").
package cheriyanflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for cheriyanflow.
const PrimitiveOrdinal = 558

// DirectedArc defines a directed capacitated network link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// CheriyanFlowSpec configures a Cheriyan-Maheshwari (1989) highest-label preflow-push run.
type CheriyanFlowSpec struct {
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

// CheriyanFlowReport is the immutable SHA-256 certificate returned by CertifyCheriyanFlow.
type CheriyanFlowReport struct {
	ProofID                   string        `json:"proof_id"`
	PrimitiveOrdinal          int           `json:"primitive_ordinal"`
	TopologyName              string        `json:"topology_name"`
	Preset                    string        `json:"preset"`
	SourceNode                string        `json:"source_node"`
	SinkNode                  string        `json:"sink_node"`
	VerticesCount             int           `json:"vertices_count"`
	DirectedEdgesCount        int           `json:"directed_edges_count"`
	HighestLabelDispatches    int           `json:"highest_label_dispatches"`
	SaturatingPushesCount     int           `json:"saturating_pushes_count"`
	NonsaturatingPushesCount  int           `json:"nonsaturating_pushes_count"`
	RelabelOperationsCount    int           `json:"relabel_operations_count"`
	GapEventsCount            int           `json:"gap_events_count"`
	GapCutVerticesCount       int           `json:"gap_cut_vertices_count"`
	CheriyanMaxFlowGbps       int64         `json:"cheriyan_max_flow_gbps"`
	CertifiedMinCutGbps       int64         `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps int64         `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps          int64         `json:"min_cut_target_gbps"`
	PartitionSourceSideS      []string      `json:"partition_source_side_s"`
	PartitionSinkSideT        []string      `json:"partition_sink_side_t"`
	SaturatedCrossingArcs     []CrossingArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct        float64       `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int           `json:"clamped_risk_ring_pct"`
	CheriyanSubcubicBoundOK   bool          `json:"cheriyan_subcubic_bound_ok"`
	MaxFlowEqualsMinCutOK     bool          `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK   bool          `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK   bool          `json:"edmonds_karp_exact_match_ok"`
	AssuranceScorePct         int           `json:"assurance_score_pct"`
	Diagnostic                string        `json:"diagnostic"`
	Verdict                   string        `json:"verdict"`
	GateCheriyanFlowSafe      bool          `json:"gate_cheriyan_flow_safe"`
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

func edmondsKarpOracle(n, s, t int, arcs [][3]int64) int64 {
	adj := make([][]resEdge, n)
	for _, a := range arcs {
		u, v, c := int(a[0]), int(a[1]), a[2]
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], resEdge{from: u, to: v, rev: fv, cap: c})
		adj[v] = append(adj[v], resEdge{from: v, to: u, rev: fu, cap: 0})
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
		aug := int64(math.MaxInt64)
		for v := t; v != s; v = pv[v] {
			e := adj[pv[v]][pe[v]]
			if rem := e.cap - e.flow; rem < aug {
				aug = rem
			}
		}
		for v := t; v != s; v = pv[v] {
			u := pv[v]
			ei := pe[v]
			rv := adj[u][ei].rev
			adj[u][ei].flow += aug
			adj[v][rv].flow -= aug
		}
		total += aug
	}
	return total
}

// CertifyCheriyanFlow executes Cheriyan & Maheshwari's O(|V|^2*sqrt(|E|))
// highest-label preflow-push + gap-relabeling algorithm and converts the
// terminal preflow into a verified (s, t)-flow and minimum cut.
func CertifyCheriyanFlow(spec CheriyanFlowSpec) (*CheriyanFlowReport, error) {
	topName := strings.TrimSpace(spec.TopologyName)
	if topName == "" {
		topName = "cheriyanflow-v88"
	}
	srcName := strings.TrimSpace(spec.SourceNode)
	sinkName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || sinkName == "" || srcName == sinkName {
		return nil, errors.New("cheriyanflow: distinct non-empty source_node and sink_node required")
	}
	if len(spec.Arcs) == 0 {
		return nil, errors.New("cheriyanflow: at least one directed arc required")
	}

	nodeSet := map[string]struct{}{srcName: {}, sinkName: {}}
	for _, a := range spec.Arcs {
		u := strings.TrimSpace(a.FromNode)
		v := strings.TrimSpace(a.ToNode)
		if u == "" || v == "" || a.CapacityGbps < 0 {
			return nil, errors.New("cheriyanflow: invalid arc endpoint or negative capacity")
		}
		nodeSet[u] = struct{}{}
		nodeSet[v] = struct{}{}
	}
	names := make([]string, 0, len(nodeSet))
	for nm := range nodeSet {
		names = append(names, nm)
	}
	sort.Strings(names)
	idOf := make(map[string]int, len(names))
	for i, nm := range names {
		idOf[nm] = i
	}
	n := len(names)
	s := idOf[srcName]
	t := idOf[sinkName]

	adj := make([][]resEdge, n)
	rawArcs := make([][3]int64, 0, len(spec.Arcs))
	for _, a := range spec.Arcs {
		u := idOf[strings.TrimSpace(a.FromNode)]
		v := idOf[strings.TrimSpace(a.ToNode)]
		if u == v || a.CapacityGbps == 0 {
			continue
		}
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], resEdge{from: u, to: v, rev: fv, cap: a.CapacityGbps, orig: true})
		adj[v] = append(adj[v], resEdge{from: v, to: u, rev: fu, cap: 0, orig: false})
		rawArcs = append(rawArcs, [3]int64{int64(u), int64(v), a.CapacityGbps})
	}
	m := len(rawArcs)

	// Phase 1: Highest-Label Preflow-Push with Gap Relabeling (find max preflow into t, labels < n)
	height := make([]int, n)
	for i := range height {
		height[i] = n
	}
	height[t] = 0
	q := []int{t}
	for len(q) > 0 {
		v := q[0]
		q = q[1:]
		for _, re := range adj[v] {
			// Reverse residual arc corresponds to original arc (re.to -> v) with positive capacity
			u := re.to
			fwd := adj[u][re.rev]
			if u != s && height[u] == n && fwd.cap-fwd.flow > 0 {
				height[u] = height[v] + 1
				q = append(q, u)
			}
		}
	}
	height[s] = n

	labelCount := make([]int, 2*n+2)
	for v := 0; v < n; v++ {
		if height[v] <= 2*n {
			labelCount[height[v]]++
		}
	}

	excess := make([]int64, n)
	inBucket := make([]bool, n)
	buckets := make([][]int, 2*n+2)
	maxHeight := -1

	enqueue := func(v int) {
		if v == s || v == t || excess[v] <= 0 || height[v] >= n || inBucket[v] {
			return
		}
		inBucket[v] = true
		h := height[v]
		buckets[h] = append(buckets[h], v)
		if h > maxHeight {
			maxHeight = h
		}
	}

	ptr := make([]int, n)
	dispatches := 0
	satPushes := 0
	nonsatPushes := 0
	relabels := 0
	gapEvents := 0
	gapVertices := 0

	// Saturate all outgoing arcs from source s
	for ei := range adj[s] {
		e := &adj[s][ei]
		if e.cap > 0 {
			amt := e.cap
			e.flow += amt
			adj[e.to][e.rev].flow -= amt
			excess[s] -= amt
			excess[e.to] += amt
			satPushes++
			enqueue(e.to)
		}
	}

	for maxHeight >= 0 {
		if len(buckets[maxHeight]) == 0 {
			maxHeight--
			continue
		}
		l := len(buckets[maxHeight])
		u := buckets[maxHeight][l-1]
		buckets[maxHeight] = buckets[maxHeight][:l-1]
		inBucket[u] = false
		if excess[u] <= 0 || height[u] >= n {
			continue
		}
		dispatches++

		for excess[u] > 0 && height[u] < n {
			if ptr[u] < len(adj[u]) {
				ei := ptr[u]
				e := &adj[u][ei]
				rem := e.cap - e.flow
				if rem > 0 && height[u] == height[e.to]+1 {
					push := excess[u]
					if rem < push {
						push = rem
					}
					e.flow += push
					adj[e.to][e.rev].flow -= push
					excess[u] -= push
					excess[e.to] += push
					if push == rem {
						satPushes++
					} else {
						nonsatPushes++
					}
					enqueue(e.to)
					if rem == push {
						ptr[u]++
					}
				} else {
					ptr[u]++
				}
			} else {
				oldH := height[u]
				if oldH > 0 && oldH < n && labelCount[oldH] == 1 {
					// Gap Relabeling: lift all vertices w != s with oldH <= height[w] < n directly to n!
					gapEvents++
					for w := 0; w < n; w++ {
						if w != s && height[w] >= oldH && height[w] < n {
							labelCount[height[w]]--
							height[w] = n
							labelCount[n]++
							ptr[w] = 0
							gapVertices++
						}
					}
					break
				}
				minH := 2*n + 1
				for _, e := range adj[u] {
					if e.cap-e.flow > 0 && height[e.to]+1 < minH {
						minH = height[e.to] + 1
					}
				}
				labelCount[oldH]--
				if minH > n {
					minH = n
				}
				height[u] = minH
				labelCount[minH]++
				relabels++
				ptr[u] = 0
			}
		}
		if excess[u] > 0 && height[u] < n {
			enqueue(u)
		}
	}

	// Phase 2: Return trapped excess on vertices with height >= n back to source s
	// using standard Stage-2 preflow-to-flow conversion (labels in [n .. 2n-1] via backward BFS from s).
	for v := 0; v < n; v++ {
		if v != s && v != t && excess[v] > 0 {
			height[v] = 2 * n
		}
	}
	// Run simple cycle-free excess-return /Stage-2 relabel-to-s until all v != s,t have excess == 0:
	active2 := func() int {
		best := -1
		for v := 0; v < n; v++ {
			if v != s && v != t && excess[v] > 0 {
				if best == -1 || height[v] > height[best] {
					best = v
				}
			}
		}
		return best
	}
	// Reset stage-2 distance labels to exact backward residual distance to s + n
	for v := 0; v < n; v++ {
		if v != s && v != t {
			// keep sink-side heights < n untouched; relabel disconnected side relative to s
			if height[v] >= n {
				height[v] = 2 * n
			}
		}
	}
	height[s] = n
	q2 := []int{s}
	seenS := make([]bool, n)
	seenS[s] = true
	for len(q2) > 0 {
		v := q2[0]
		q2 = q2[1:]
		for _, re := range adj[v] {
			u := re.to
			fwd := adj[u][re.rev]
			if !seenS[u] && u != t && fwd.cap-fwd.flow > 0 && height[u] >= n {
				seenS[u] = true
				height[u] = height[v] + 1
				q2 = append(q2, u)
			}
		}
	}
	for i := range ptr {
		ptr[i] = 0
	}
	for {
		u := active2()
		if u == -1 {
			break
		}
		pushed := false
		for ptr[u] < len(adj[u]) && excess[u] > 0 {
			ei := ptr[u]
			e := &adj[u][ei]
			rem := e.cap - e.flow
			if rem > 0 && height[u] == height[e.to]+1 {
				push := excess[u]
				if rem < push {
					push = rem
				}
				e.flow += push
				adj[e.to][e.rev].flow -= push
				excess[u] -= push
				excess[e.to] += push
				pushed = true
				if rem == push {
					ptr[u]++
				}
			} else {
				ptr[u]++
			}
		}
		if !pushed && excess[u] > 0 {
			minH := 4 * n
			for _, e := range adj[u] {
				if e.cap-e.flow > 0 && height[e.to]+1 < minH {
					minH = height[e.to] + 1
				}
			}
			height[u] = minH
			ptr[u] = 0
		}
	}

	maxFlow := excess[t]

	// Compute residual reachability from s for exact min-cut partition (S, T)
	inS := make([]bool, n)
	inS[s] = true
	bfsQ := []int{s}
	for len(bfsQ) > 0 {
		u := bfsQ[0]
		bfsQ = bfsQ[1:]
		for _, e := range adj[u] {
			if !inS[e.to] && e.cap-e.flow > 0 {
				inS[e.to] = true
				bfsQ = append(bfsQ, e.to)
			}
		}
	}

	var partS, partT []string
	for i, nm := range names {
		if inS[i] {
			partS = append(partS, nm)
		} else {
			partT = append(partT, nm)
		}
	}

	var cutCap int64
	var crossArcs []CrossingArc
	conservationOK := !inS[t]
	net := make([]int64, n)
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if !e.orig {
				continue
			}
			if e.flow < 0 || e.flow > e.cap {
				conservationOK = false
			}
			net[u] -= e.flow
			net[e.to] += e.flow
			if inS[u] && !inS[e.to] {
				cutCap += e.cap
				crossArcs = append(crossArcs, CrossingArc{
					FromNode:     names[u],
					ToNode:       names[e.to],
					CapacityGbps: e.cap,
				})
			}
		}
	}
	for v := 0; v < n; v++ {
		if v != s && v != t && net[v] != 0 {
			conservationOK = false
		}
	}
	if -net[s] != maxFlow || net[t] != maxFlow {
		conservationOK = false
	}

	oracleFlow := edmondsKarpOracle(n, s, t, rawArcs)
	sqrtM := int(math.Ceil(math.Sqrt(float64(max(1, m)))))
	boundLimit := 4*n*n*sqrtM + n
	subcubicOK := nonsatPushes <= boundLimit
	maxEqMinOK := maxFlow == cutCap
	oracleOK := maxFlow == oracleFlow

	target := spec.MinCutTargetGbps
	if target <= 0 {
		target = maxFlow
	}
	var riskPct float64
	if target > 0 {
		if cutCap >= target {
			riskPct = math.Max(4.0, (1.0-float64(cutCap-target)/float64(target))*45.0)
		} else {
			deficit := float64(target-cutCap) / float64(target)
			riskPct = math.Min(100.0, 75.0+deficit*50.0)
		}
	}
	ringPct := int(math.Round(math.Max(0, math.Min(100, riskPct))))

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Cheriyan-Maheshwari highest-label preflow-push certified %d Gbps min-cut (target %d Gbps) in %d non-sat pushes & %d gap events.",
		cutCap, target, nonsatPushes, gapEvents)

	if !subcubicOK || !maxEqMinOK || !conservationOK || !oracleOK || cutCap < (target*70)/100 {
		verdict = "BLOCK_CHERIYANFLOW_CHOKE_CUT"
		gateSafe = false
		assurance = 24
		diag = fmt.Sprintf("Min-cut choke breach: certified cut %d Gbps falls critically below %d Gbps target (%d crossing arcs).",
			cutCap, target, len(crossArcs))
	} else if cutCap < target {
		verdict = "WARN_CHERIYANFLOW_GAP_MARGIN"
		gateSafe = true
		assurance = 72
		diag = fmt.Sprintf("Gap-relabel cut margin warning: certified min-cut %d Gbps is within thin margin of %d Gbps target.",
			cutCap, target)
	}

	digestPayload := fmt.Sprintf("cheriyanflow:558:%s:%s:%d:%d:%d:%d:%d:%s",
		topName, spec.Preset, n, m, maxFlow, cutCap, gapEvents, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &CheriyanFlowReport{
		ProofID:                   "chf_" + digestHex[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              topName,
		Preset:                    spec.Preset,
		SourceNode:                srcName,
		SinkNode:                  sinkName,
		VerticesCount:             n,
		DirectedEdgesCount:        m,
		HighestLabelDispatches:    dispatches,
		SaturatingPushesCount:     satPushes,
		NonsaturatingPushesCount:  nonsatPushes,
		RelabelOperationsCount:    relabels,
		GapEventsCount:            gapEvents,
		GapCutVerticesCount:       gapVertices,
		CheriyanMaxFlowGbps:       maxFlow,
		CertifiedMinCutGbps:       cutCap,
		EdmondsKarpOracleFlowGbps: oracleFlow,
		MinCutTargetGbps:          target,
		PartitionSourceSideS:      partS,
		PartitionSinkSideT:        partT,
		SaturatedCrossingArcs:     crossArcs,
		RiskUtilizationPct:        math.Round(riskPct*100) / 100,
		ClampedRiskRingPct:        ringPct,
		CheriyanSubcubicBoundOK:   subcubicOK,
		MaxFlowEqualsMinCutOK:     maxEqMinOK,
		FlowConservationValidOK:   conservationOK,
		EdmondsKarpExactMatchOK:   oracleOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GateCheriyanFlowSafe:      gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}

// PresetCheriyanFlowSpec returns deterministic Wave 84 network topologies for Cheriyan-Maheshwari (558th).
func PresetCheriyanFlowSpec(preset, topologyName string) CheriyanFlowSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "cheriyanflow-fabric-v88"
	}
	switch strings.TrimSpace(preset) {
	case "warn_cheriyan_gap_margin":
		return CheriyanFlowSpec{
			TopologyName:     name,
			Preset:           "warn_cheriyan_gap_margin",
			SourceNode:       "edge-anycast-s",
			SinkNode:         "core-quorum-t",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "edge-anycast-s", ToNode: "spine-a", CapacityGbps: 60},
				{FromNode: "edge-anycast-s", ToNode: "spine-b", CapacityGbps: 60},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 50},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 48},
				{FromNode: "spine-a", ToNode: "leaf-2", CapacityGbps: 20},
				{FromNode: "leaf-1", ToNode: "core-quorum-t", CapacityGbps: 50},
				{FromNode: "leaf-2", ToNode: "core-quorum-t", CapacityGbps: 48},
			},
		}
	case "choke_cheriyan_mincut_breach":
		return CheriyanFlowSpec{
			TopologyName:     name,
			Preset:           "choke_cheriyan_mincut_breach",
			SourceNode:       "edge-anycast-s",
			SinkNode:         "core-quorum-t",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "edge-anycast-s", ToNode: "spine-a", CapacityGbps: 80},
				{FromNode: "edge-anycast-s", ToNode: "spine-b", CapacityGbps: 80},
				{FromNode: "spine-a", ToNode: "choke-gw", CapacityGbps: 20},
				{FromNode: "spine-b", ToNode: "choke-gw", CapacityGbps: 18},
				{FromNode: "choke-gw", ToNode: "core-quorum-t", CapacityGbps: 40},
			},
		}
	default:
		return CheriyanFlowSpec{
			TopologyName:     name,
			Preset:           "cheriyan_highest_label_optimal",
			SourceNode:       "edge-anycast-s",
			SinkNode:         "core-quorum-t",
			MinCutTargetGbps: 140,
			Arcs: []DirectedArc{
				{FromNode: "edge-anycast-s", ToNode: "spine-a", CapacityGbps: 90},
				{FromNode: "edge-anycast-s", ToNode: "spine-b", CapacityGbps: 90},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 60},
				{FromNode: "spine-a", ToNode: "leaf-2", CapacityGbps: 40},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 50},
				{FromNode: "spine-b", ToNode: "leaf-3", CapacityGbps: 50},
				{FromNode: "leaf-1", ToNode: "core-quorum-t", CapacityGbps: 55},
				{FromNode: "leaf-2", ToNode: "core-quorum-t", CapacityGbps: 55},
				{FromNode: "leaf-3", ToNode: "core-quorum-t", CapacityGbps: 50},
			},
		}
	}
}
