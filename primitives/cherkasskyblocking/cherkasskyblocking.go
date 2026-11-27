// Package cherkasskyblocking implements B. V. Cherkassky & A. V. Goldberg's
// (Algorithmica 19(4):390-410, 1997, "On Implementing the Push-Relabel Method for the
// Maximum Flow Problem") Highest-Label Push-Relabel Maximum-Flow & Minimum-Cut Certifier
// with Periodic Backward-BFS Global Relabeling and Derigs-Meier Gap Heuristic Eviction
// (578th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package cherkasskyblocking

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks cherkasskyblocking as the 578th standalone RawGo primitive.
const PrimitiveOrdinal = 578

const infCap int64 = math.MaxInt64 / 4

// ErrInvalidTopology indicates a malformed capacitated flow network specification.
var ErrInvalidTopology = errors.New("cherkasskyblocking: invalid flow topology")

// DirectedArc specifies a directed capacitated link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// CherkasskyBlockingSpec configures a Wave 89 (578th) Highest-Label Push-Relabel certification.
type CherkasskyBlockingSpec struct {
	TopologyName    string        `json:"topology_name"`
	Preset          string        `json:"preset"`
	SourceNode      string        `json:"source_node"`
	SinkNode        string        `json:"sink_node"`
	DemandFloorGbps int64         `json:"demand_floor_gbps"`
	DirectedArcs    []DirectedArc `json:"directed_arcs"`
}

// CrossingCutArc describes a saturated forward arc crossing the certified minimum (S, T) cut.
type CrossingCutArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// CherkasskyBlockingReport summarizes a Cherkassky-Goldberg (578th) Highest-Label Push-Relabel proof.
type CherkasskyBlockingReport struct {
	ProofID                     string           `json:"proof_id"`
	PrimitiveOrdinal            int              `json:"primitive_ordinal"`
	TopologyName                string           `json:"topology_name"`
	Preset                      string           `json:"preset"`
	SourceNode                  string           `json:"source_node"`
	SinkNode                    string           `json:"sink_node"`
	VerticesCount               int              `json:"vertices_count"`
	DirectedEdgesCount          int              `json:"directed_edges_count"`
	SaturatingPushesCount       int              `json:"saturating_pushes_count"`
	NonsaturatingPushesCount    int              `json:"nonsaturating_pushes_count"`
	LocalRelabelsCount          int              `json:"local_relabels_count"`
	GlobalRelabelPasses         int              `json:"global_relabel_passes"`
	GapHeuristicEvents          int              `json:"gap_heuristic_events"`
	GapEvictedVertices          int              `json:"gap_evicted_vertices"`
	CertifiedMaxFlowGbps        int64            `json:"certified_max_flow_gbps"`
	CertifiedMinCutGbps         int64            `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps   int64            `json:"edmonds_karp_oracle_flow_gbps"`
	DemandFloorGbps             int64            `json:"demand_floor_gbps"`
	PartitionSourceSideS        []string         `json:"partition_source_side_s"`
	PartitionSinkSideT          []string         `json:"partition_sink_side_t"`
	SaturatedCrossingArcs       []CrossingCutArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct          float64          `json:"risk_utilization_pct"`
	ClampedRiskRingPct          int              `json:"clamped_risk_ring_pct"`
	AssuranceScorePct           int              `json:"assurance_score_pct"`
	MaxFlowEqualsMinCutOK       bool             `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK     bool             `json:"flow_conservation_valid_ok"`
	ValidDistanceLabelingAllOK  bool             `json:"valid_distance_labeling_all_ok"`
	EdmondsKarpExactMatchOK     bool             `json:"edmonds_karp_exact_match_ok"`
	Diagnostic                  string           `json:"diagnostic"`
	Verdict                     string           `json:"verdict"`
	GateCherkasskyBlockingSafe  bool             `json:"gate_cherkassky_blocking_safe"`
	ProofDigestSHA256           string           `json:"proof_digest_sha256"`
}

type resEdge struct {
	to   int
	rev  int
	cap  int64
	orig int64
}

func addEdge(g [][]resEdge, u, v int, cap int64) {
	fwd := resEdge{to: v, rev: len(g[v]), cap: cap, orig: cap}
	bwd := resEdge{to: u, rev: len(g[u]), cap: 0, orig: 0}
	g[u] = append(g[u], fwd)
	g[v] = append(g[v], bwd)
}

func edmondsKarpOracle(n int, arcs [][3]int64, s, t int) int64 {
	g := make([][]resEdge, n)
	for _, a := range arcs {
		addEdge(g, int(a[0]), int(a[1]), a[2])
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
		q = q[:0]
		q = append(q, s)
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
			e := g[u][parentE[v]]
			if e.cap < aug {
				aug = e.cap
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

type pushRelabelStats struct {
	satPushes      int
	nonsatPushes   int
	localRelabels  int
	globalRelabels int
	gapEvents      int
	gapEvicted     int
	validLabelsOK  bool
}

// solveCherkasskyGoldberg runs two-phase Highest-Label Push-Relabel:
//   Phase 1: Computes maximum preflow into sink t using Highest-Label bucket selection,
//            Derigs-Meier Gap Heuristic on height strata [0..n-1], and Cherkassky-Goldberg
//            periodic backward-BFS Global Relabeling from t.
//   Phase 2: Converts maximum preflow into a strictly conserved maximum flow by routing any
//            stranded excess on V \ {s, t} back to source s via backward BFS from s.
func solveCherkasskyGoldberg(n int, g [][]resEdge, s, t int) (int64, pushRelabelStats) {
	var st pushRelabelStats
	st.validLabelsOK = true

	maxH := 2*n + 2
	height := make([]int, n)
	excess := make([]int64, n)
	curArc := make([]int, n)
	active := make([]bool, n)
	buckets := make([][]int, maxH)
	heightCnt := make([]int, maxH)

	enqueue := func(v int, maxAct *int, limitH int) {
		if v == s || v == t || active[v] || excess[v] <= 0 || height[v] >= limitH {
			return
		}
		active[v] = true
		h := height[v]
		buckets[h] = append(buckets[h], v)
		if h > *maxAct {
			*maxAct = h
		}
	}

	// Saturate all outgoing arcs from source s
	height[s] = n
	for ei := range g[s] {
		cap := g[s][ei].cap
		if cap <= 0 {
			continue
		}
		v := g[s][ei].to
		rev := g[s][ei].rev
		g[s][ei].cap = 0
		g[v][rev].cap += cap
		excess[v] += cap
		excess[s] -= cap
		st.satPushes++
	}

	maxAct := -1
	bfsQ := make([]int, 0, n)

	// Phase-1 Global Relabeling: exact reverse-residual shortest hop distance to sink t
	globalRelabelPhase1 := func() {
		st.globalRelabels++
		for i := range buckets {
			buckets[i] = buckets[i][:0]
		}
		for i := range heightCnt {
			heightCnt[i] = 0
		}
		for v := 0; v < n; v++ {
			active[v] = false
			curArc[v] = 0
			if v == s {
				height[v] = n
			} else {
				height[v] = n // unreachable from t in Phase 1 => dormant in Phase 1
			}
		}
		height[t] = 0
		heightCnt[0] = 1
		visited := make([]bool, n)
		visited[t] = true
		visited[s] = true
		bfsQ = bfsQ[:0]
		bfsQ = append(bfsQ, t)
		for head := 0; head < len(bfsQ); head++ {
			u := bfsQ[head]
			for _, back := range g[u] {
				v := back.to
				if visited[v] {
					continue
				}
				// Residual arc v -> u exists iff reverse entry g[v][back.rev].cap > 0
				if g[v][back.rev].cap > 0 {
					visited[v] = true
					height[v] = height[u] + 1
					if height[v] < n {
						heightCnt[height[v]]++
					}
					bfsQ = append(bfsQ, v)
				}
			}
		}
		for v := 0; v < n; v++ {
			if height[v] >= n {
				heightCnt[height[v]]++
			}
		}
		maxAct = -1
		for v := 0; v < n; v++ {
			enqueue(v, &maxAct, n)
		}
	}

	globalRelabelPhase1()
	relabelSinceGlobal := 0
	relabelThreshold := max(6, n)

	// Phase 1: Reach maximum preflow at sink t (active vertices strictly with height[u] < n)
	for maxAct >= 0 {
		if len(buckets[maxAct]) == 0 {
			maxAct--
			continue
		}
		last := len(buckets[maxAct]) - 1
		u := buckets[maxAct][last]
		buckets[maxAct] = buckets[maxAct][:last]
		active[u] = false

		if excess[u] <= 0 || height[u] >= n {
			continue
		}

		for excess[u] > 0 && height[u] < n {
			if curArc[u] < len(g[u]) {
				ei := curArc[u]
				e := g[u][ei]
				if e.cap > 0 && height[u] == height[e.to]+1 {
					send := excess[u]
					if e.cap < send {
						send = e.cap
					}
					g[u][ei].cap -= send
					g[e.to][e.rev].cap += send
					excess[u] -= send
					excess[e.to] += send
					if send == e.cap {
						st.satPushes++
					} else {
						st.nonsatPushes++
					}
					enqueue(e.to, &maxAct, n)
					if g[u][ei].cap == 0 {
						curArc[u]++
					}
				} else {
					curArc[u]++
				}
			} else {
				// Relabel u with Derigs-Meier Gap Heuristic
				oldH := height[u]
				minNeighborH := maxH - 1
				for _, e := range g[u] {
					if e.cap > 0 && height[e.to]+1 < minNeighborH {
						minNeighborH = height[e.to] + 1
					}
				}
				heightCnt[oldH]--
				if oldH > 0 && oldH < n && heightCnt[oldH] == 0 {
					// Gap at stratum oldH! Evict all vertices with oldH <= h < n (including u) to height n.
					st.gapEvents++
					height[u] = n
					heightCnt[n]++
					st.gapEvicted++
					for v := 0; v < n; v++ {
						if v != s && v != t && height[v] > oldH && height[v] < n {
							heightCnt[height[v]]--
							height[v] = n
							heightCnt[n]++
							st.gapEvicted++
						}
					}
					curArc[u] = 0
					break
				}
				if minNeighborH > n {
					minNeighborH = n
				}
				height[u] = minNeighborH
				heightCnt[minNeighborH]++
				curArc[u] = 0
				st.localRelabels++
				relabelSinceGlobal++
				if height[u] < n && height[u] > maxAct {
					maxAct = height[u]
				}
				if relabelSinceGlobal >= relabelThreshold {
					relabelSinceGlobal = 0
					globalRelabelPhase1()
					break
				}
			}
		}
		if excess[u] > 0 && height[u] < n {
			enqueue(u, &maxAct, n)
		}
	}

	// Verify valid distance labeling invariant after Phase 1 for all sink-reaching vertices:
	// no residual arc (u -> v) may violate height[u] <= height[v] + 1 when height[u] < n.
	for u := 0; u < n; u++ {
		if height[u] >= n {
			continue
		}
		for _, e := range g[u] {
			if e.cap > 0 && height[u] > height[e.to]+1 {
				st.validLabelsOK = false
			}
		}
	}

	// Phase 2: Return any stranded preflow excess on V \ {s, t} back to source s so flow conservation holds strictly!
	globalRelabelPhase2 := func() {
		st.globalRelabels++
		for i := range buckets {
			buckets[i] = buckets[i][:0]
		}
		for v := 0; v < n; v++ {
			active[v] = false
			curArc[v] = 0
			if v != t && height[v] >= n {
				height[v] = 2 * n
			}
		}
		height[s] = n
		visited := make([]bool, n)
		visited[s] = true
		visited[t] = true
		bfsQ = bfsQ[:0]
		bfsQ = append(bfsQ, s)
		for head := 0; head < len(bfsQ); head++ {
			u := bfsQ[head]
			for _, back := range g[u] {
				v := back.to
				if visited[v] {
					continue
				}
				if g[v][back.rev].cap > 0 {
					visited[v] = true
					height[v] = height[u] + 1
					bfsQ = append(bfsQ, v)
				}
			}
		}
		maxAct = -1
		for v := 0; v < n; v++ {
			enqueue(v, &maxAct, 2*n)
		}
	}

	hasStranded := false
	for v := 0; v < n; v++ {
		if v != s && v != t && excess[v] > 0 {
			hasStranded = true
			break
		}
	}
	if hasStranded {
		globalRelabelPhase2()
		p2Relabels := 0
		for maxAct >= 0 {
			if len(buckets[maxAct]) == 0 {
				maxAct--
				continue
			}
			last := len(buckets[maxAct]) - 1
			u := buckets[maxAct][last]
			buckets[maxAct] = buckets[maxAct][:last]
			active[u] = false
			if excess[u] <= 0 || height[u] >= 2*n {
				continue
			}
			for excess[u] > 0 && height[u] < 2*n {
				if curArc[u] < len(g[u]) {
					ei := curArc[u]
					e := g[u][ei]
					if e.cap > 0 && height[u] == height[e.to]+1 {
						send := excess[u]
						if e.cap < send {
							send = e.cap
						}
						g[u][ei].cap -= send
						g[e.to][e.rev].cap += send
						excess[u] -= send
						excess[e.to] += send
						if send == e.cap {
							st.satPushes++
						} else {
							st.nonsatPushes++
						}
						enqueue(e.to, &maxAct, 2*n)
						if g[u][ei].cap == 0 {
							curArc[u]++
						}
					} else {
						curArc[u]++
					}
				} else {
					minH := 2 * n
					for _, e := range g[u] {
						if e.cap > 0 && height[e.to]+1 < minH {
							minH = height[e.to] + 1
						}
					}
					height[u] = minH
					curArc[u] = 0
					st.localRelabels++
					p2Relabels++
					if height[u] < 2*n && height[u] > maxAct {
						maxAct = height[u]
					}
					if p2Relabels >= relabelThreshold {
						p2Relabels = 0
						globalRelabelPhase2()
						break
					}
				}
			}
			if excess[u] > 0 && height[u] < 2*n {
				enqueue(u, &maxAct, 2*n)
			}
		}
	}

	return excess[t], st
}

// PresetCherkasskyBlockingSpec returns canonical deterministic presets for Wave 89 (578th).
func PresetCherkasskyBlockingSpec(preset, topologyName string) CherkasskyBlockingSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "cherkasskyblocking-v93"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "cherkassky_goldberg_push_relabel_optimal"
	}

	switch p {
	case "cherkassky_goldberg_cut_saturation_breach":
		return CherkasskyBlockingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "ingress_pop",
			SinkNode:        "origin_quorum",
			DemandFloorGbps: 90,
			DirectedArcs: []DirectedArc{
				{FromNode: "ingress_pop", ToNode: "spine_a", CapacityGbps: 50},
				{FromNode: "ingress_pop", ToNode: "spine_b", CapacityGbps: 45},
				{FromNode: "spine_a", ToNode: "spine_b", CapacityGbps: 25},
				{FromNode: "spine_a", ToNode: "leaf_east", CapacityGbps: 14}, // throttled cut!
				{FromNode: "spine_b", ToNode: "leaf_west", CapacityGbps: 18}, // throttled cut!
				{FromNode: "leaf_east", ToNode: "origin_quorum", CapacityGbps: 60},
				{FromNode: "leaf_west", ToNode: "origin_quorum", CapacityGbps: 60},
			},
		}
	case "cherkassky_goldberg_marginal_headroom_drift":
		return CherkasskyBlockingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "ingress_pop",
			SinkNode:        "origin_quorum",
			DemandFloorGbps: 80,
			DirectedArcs: []DirectedArc{
				{FromNode: "ingress_pop", ToNode: "spine_a", CapacityGbps: 55},
				{FromNode: "ingress_pop", ToNode: "spine_b", CapacityGbps: 50},
				{FromNode: "spine_a", ToNode: "spine_b", CapacityGbps: 20},
				{FromNode: "spine_a", ToNode: "leaf_east", CapacityGbps: 44},
				{FromNode: "spine_b", ToNode: "leaf_west", CapacityGbps: 42},
				{FromNode: "leaf_east", ToNode: "origin_quorum", CapacityGbps: 50},
				{FromNode: "leaf_west", ToNode: "origin_quorum", CapacityGbps: 50},
			},
		}
	default:
		p = "cherkassky_goldberg_push_relabel_optimal"
		return CherkasskyBlockingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "ingress_pop",
			SinkNode:        "origin_quorum",
			DemandFloorGbps: 90,
			DirectedArcs: []DirectedArc{
				{FromNode: "ingress_pop", ToNode: "spine_a", CapacityGbps: 85},
				{FromNode: "ingress_pop", ToNode: "spine_b", CapacityGbps: 80},
				{FromNode: "spine_a", ToNode: "spine_b", CapacityGbps: 35},
				{FromNode: "spine_b", ToNode: "spine_a", CapacityGbps: 30},
				{FromNode: "spine_a", ToNode: "leaf_east", CapacityGbps: 70},
				{FromNode: "spine_a", ToNode: "leaf_west", CapacityGbps: 25},
				{FromNode: "spine_b", ToNode: "leaf_west", CapacityGbps: 70},
				{FromNode: "spine_b", ToNode: "dead_island", CapacityGbps: 40}, // triggers gap eviction when isolated from sink!
				{FromNode: "dead_island", ToNode: "dead_spur", CapacityGbps: 30},
				{FromNode: "leaf_east", ToNode: "origin_quorum", CapacityGbps: 75},
				{FromNode: "leaf_west", ToNode: "origin_quorum", CapacityGbps: 75},
			},
		}
	}
}

// CertifyCherkasskyBlocking executes Wave 89 (578th) Highest-Label Push-Relabel + Global Relabel + Gap certification.
func CertifyCherkasskyBlocking(spec CherkasskyBlockingSpec) (*CherkasskyBlockingReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "cherkasskyblocking-v93"
	}
	srcName := strings.TrimSpace(spec.SourceNode)
	dstName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || dstName == "" || srcName == dstName || len(spec.DirectedArcs) == 0 || spec.DemandFloorGbps <= 0 {
		return nil, ErrInvalidTopology
	}

	nodeSet := map[string]bool{srcName: true, dstName: true}
	for _, a := range spec.DirectedArcs {
		u := strings.TrimSpace(a.FromNode)
		v := strings.TrimSpace(a.ToNode)
		if u == "" || v == "" || a.CapacityGbps < 0 {
			return nil, ErrInvalidTopology
		}
		nodeSet[u] = true
		nodeSet[v] = true
	}
	nodes := make([]string, 0, len(nodeSet))
	for nd := range nodeSet {
		nodes = append(nodes, nd)
	}
	sort.Strings(nodes)
	idOf := make(map[string]int, len(nodes))
	for i, nd := range nodes {
		idOf[nd] = i
	}

	n := len(nodes)
	s := idOf[srcName]
	t := idOf[dstName]

	g := make([][]resEdge, n)
	rawArcs := make([][3]int64, 0, len(spec.DirectedArcs))
	type origArcMeta struct {
		u, v   int
		idxInG int
		cap    int64
	}
	meta := make([]origArcMeta, 0, len(spec.DirectedArcs))

	for _, a := range spec.DirectedArcs {
		u := idOf[strings.TrimSpace(a.FromNode)]
		v := idOf[strings.TrimSpace(a.ToNode)]
		if u == v || a.CapacityGbps == 0 {
			continue
		}
		meta = append(meta, origArcMeta{u: u, v: v, idxInG: len(g[u]), cap: a.CapacityGbps})
		addEdge(g, u, v, a.CapacityGbps)
		rawArcs = append(rawArcs, [3]int64{int64(u), int64(v), a.CapacityGbps})
	}
	if len(meta) == 0 {
		return nil, ErrInvalidTopology
	}

	maxFlow, st := solveCherkasskyGoldberg(n, g, s, t)
	ekFlow := edmondsKarpOracle(n, rawArcs, s, t)

	// Extract minimum (S, T) cut via forward residual reachability from s
	inS := make([]bool, n)
	inS[s] = true
	q := []int{s}
	for head := 0; head < len(q); head++ {
		u := q[head]
		for _, e := range g[u] {
			if e.cap > 0 && !inS[e.to] {
				inS[e.to] = true
				q = append(q, e.to)
			}
		}
	}

	var partS, partT []string
	for i, nd := range nodes {
		if inS[i] {
			partS = append(partS, nd)
		} else {
			partT = append(partT, nd)
		}
	}

	var minCut int64
	var crossing []CrossingCutArc
	netBalance := make([]int64, n)
	capValid := true
	for _, m := range meta {
		rem := g[m.u][m.idxInG].cap
		flowOnArc := m.cap - rem
		if flowOnArc < 0 || flowOnArc > m.cap {
			capValid = false
		}
		netBalance[m.u] -= flowOnArc
		netBalance[m.v] += flowOnArc
		if inS[m.u] && !inS[m.v] {
			minCut += m.cap
			crossing = append(crossing, CrossingCutArc{
				FromNode:     nodes[m.u],
				ToNode:       nodes[m.v],
				CapacityGbps: m.cap,
			})
		}
	}

	conservOK := capValid && -netBalance[s] == maxFlow && netBalance[t] == maxFlow
	for v := 0; v < n; v++ {
		if v != s && v != t && netBalance[v] != 0 {
			conservOK = false
		}
	}

	dualityOK := !inS[t] && maxFlow == minCut
	ekMatchOK := maxFlow == ekFlow

	var riskPct float64
	if maxFlow <= 0 {
		riskPct = 100
	} else {
		riskPct = math.Round((float64(spec.DemandFloorGbps)/float64(maxFlow))*10000) / 100
	}
	clampedRing := int(math.Round(math.Min(100, math.Max(0, riskPct))))

	verdict := "OPTIMAL"
	gateSafe := false
	assurance := 100
	var diag string
	if !dualityOK || !conservOK || !st.validLabelsOK || !ekMatchOK || maxFlow < spec.DemandFloorGbps {
		verdict = "CUT_SATURATED_BREACH"
		gateSafe = false
		assurance = 24
		diag = fmt.Sprintf("CherkasskyBlocking(578th) cut breach on %s: minCut=%d Gbps < floor=%d Gbps (satPush=%d gapEvict=%d)",
			name, minCut, spec.DemandFloorGbps, st.satPushes, st.gapEvicted)
	} else if float64(maxFlow) < float64(spec.DemandFloorGbps)*1.15 {
		verdict = "MARGINAL_CUT_HEADROOM"
		gateSafe = true
		assurance = 79
		diag = fmt.Sprintf("CherkasskyBlocking(578th) marginal cut headroom on %s: minCut=%d Gbps vs floor=%d Gbps (globalRelabels=%d)",
			name, minCut, spec.DemandFloorGbps, st.globalRelabels)
	} else {
		verdict = "OPTIMAL"
		gateSafe = true
		assurance = 100
		diag = fmt.Sprintf("CherkasskyBlocking(578th) certified minCut=%d Gbps >= floor=%d Gbps (satPush=%d nonsatPush=%d gapEvict=%d globalBFS=%d)",
			minCut, spec.DemandFloorGbps, st.satPushes, st.nonsatPushes, st.gapEvicted, st.globalRelabels)
	}

	canon := fmt.Sprintf("cherkasskyblocking:578|%s|%s|%d|%d|%d|%d|%d|%v|%v|%v|%v|%s",
		name, spec.Preset, maxFlow, minCut, st.satPushes, st.globalRelabels, st.gapEvicted,
		dualityOK, conservOK, st.validLabelsOK, ekMatchOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &CherkasskyBlockingReport{
		ProofID:                    "chk_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		TopologyName:               name,
		Preset:                     spec.Preset,
		SourceNode:                 srcName,
		SinkNode:                   dstName,
		VerticesCount:              n,
		DirectedEdgesCount:         len(meta),
		SaturatingPushesCount:      st.satPushes,
		NonsaturatingPushesCount:   st.nonsatPushes,
		LocalRelabelsCount:         st.localRelabels,
		GlobalRelabelPasses:        st.globalRelabels,
		GapHeuristicEvents:         st.gapEvents,
		GapEvictedVertices:         st.gapEvicted,
		CertifiedMaxFlowGbps:       maxFlow,
		CertifiedMinCutGbps:        minCut,
		EdmondsKarpOracleFlowGbps:  ekFlow,
		DemandFloorGbps:            spec.DemandFloorGbps,
		PartitionSourceSideS:       partS,
		PartitionSinkSideT:         partT,
		SaturatedCrossingArcs:      crossing,
		RiskUtilizationPct:         riskPct,
		ClampedRiskRingPct:         clampedRing,
		AssuranceScorePct:          assurance,
		MaxFlowEqualsMinCutOK:      dualityOK,
		FlowConservationValidOK:    conservOK,
		ValidDistanceLabelingAllOK: st.validLabelsOK,
		EdmondsKarpExactMatchOK:    ekMatchOK,
		Diagnostic:                 diag,
		Verdict:                    verdict,
		GateCherkasskyBlockingSafe: gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
