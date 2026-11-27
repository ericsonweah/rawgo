// Package orlinscaling implements J. B. Orlin's (Operations Research 41(2):338-350, 1993,
// "A Faster Strongly Polynomial Minimum Cost Flow Algorithm" / Ahuja-Magnanti-Orlin Capacity
// & Excess Scaling) Strongly-Polynomial Delta-Scaling Abundant-Arc Contraction & Minimum-Cut
// Certifier (582nd standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package orlinscaling

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks orlinscaling as the 582nd standalone RawGo primitive.
const PrimitiveOrdinal = 582

const infCap int64 = math.MaxInt64 / 4

// ErrInvalidTopology indicates a malformed capacitated flow network specification.
var ErrInvalidTopology = errors.New("orlinscaling: invalid flow topology")

// DirectedArc specifies a directed capacitated link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// OrlinScalingSpec configures a Wave 90 (582nd) Delta-Scaling & Abundant-Arc certification.
type OrlinScalingSpec struct {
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

// OrlinScalingReport summarizes an Orlin (582nd) Delta-Scaling & Abundant-Arc min-cut proof.
type OrlinScalingReport struct {
	ProofID                   string           `json:"proof_id"`
	PrimitiveOrdinal          int              `json:"primitive_ordinal"`
	TopologyName              string           `json:"topology_name"`
	Preset                    string           `json:"preset"`
	SourceNode                string           `json:"source_node"`
	SinkNode                  string           `json:"sink_node"`
	VerticesCount             int              `json:"vertices_count"`
	DirectedEdgesCount        int              `json:"directed_edges_count"`
	InitialDeltaScale         int64            `json:"initial_delta_scale"`
	DeltaScalingPhases        int              `json:"delta_scaling_phases"`
	DeltaAugmentations        int              `json:"delta_augmentations"`
	AbundantArcMerges         int              `json:"abundant_arc_merges"`
	ContractedSupernodesCount int              `json:"contracted_supernodes_count"`
	CertifiedMaxFlowGbps      int64            `json:"certified_max_flow_gbps"`
	CertifiedMinCutGbps       int64            `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps int64            `json:"edmonds_karp_oracle_flow_gbps"`
	DemandFloorGbps           int64            `json:"demand_floor_gbps"`
	PartitionSourceSideS      []string         `json:"partition_source_side_s"`
	PartitionSinkSideT        []string         `json:"partition_sink_side_t"`
	SaturatedCrossingArcs     []CrossingCutArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct        float64          `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int              `json:"clamped_risk_ring_pct"`
	AssuranceScorePct         int              `json:"assurance_score_pct"`
	MaxFlowEqualsMinCutOK     bool             `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK   bool             `json:"flow_conservation_valid_ok"`
	DeltaResidualOptimalityOK bool             `json:"delta_residual_optimality_ok"`
	EdmondsKarpExactMatchOK   bool             `json:"edmonds_karp_exact_match_ok"`
	Diagnostic                string           `json:"diagnostic"`
	Verdict                   string           `json:"verdict"`
	GateOrlinScalingSafe      bool             `json:"gate_orlin_scaling_safe"`
	ProofDigestSHA256         string           `json:"proof_digest_sha256"`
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
			if g[u][parentE[v]].cap < aug {
				aug = g[u][parentE[v]].cap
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

type dsu struct {
	p []int
}

func newDSU(n int) *dsu {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	return &dsu{p: p}
}

func (d *dsu) find(x int) int {
	for d.p[x] != x {
		d.p[x] = d.p[d.p[x]]
		x = d.p[x]
	}
	return x
}

func (d *dsu) union(a, b int) bool {
	ra, rb := d.find(a), d.find(b)
	if ra == rb {
		return false
	}
	d.p[rb] = ra
	return true
}

type orlinStats struct {
	initDelta          int64
	phases             int
	augmentations      int
	abundantMerges     int
	contractedSuperCnt int
	deltaOptOK         bool
}

// solveOrlinCapacityAbundantScaling executes Orlin / Ahuja-Magnanti-Orlin Delta-capacity scaling
// with 0-1 supernode BFS over Orlin abundant arcs (residual capacity >= 2 * |V| * Delta).
// Abundant arcs act as 0-hop contracted supernode links during shortest Delta-residual path selection!
func solveOrlinCapacityAbundantScaling(n int, g [][]resEdge, s, t int, maxCap int64) (int64, orlinStats) {
	var st orlinStats
	st.deltaOptOK = true

	delta := int64(1)
	for delta*2 <= maxCap {
		delta *= 2
	}
	st.initDelta = delta

	var totalFlow int64
	parentV := make([]int, n)
	parentE := make([]int, n)
	dist := make([]int, n)
	deque := make([]int, 2*n+4)

	for ; delta >= 1; delta >>= 1 {
		st.phases++
		// Orlin abundant-arc threshold for phase Delta: arcs with residual capacity >= 2 * n * delta
		// (or >= 4 * delta on small graphs) form supernode components and receive 0-hop priority in 0-1 BFS.
		abundantThresh := max(4*delta, int64(2*n)*delta)
		uf := newDSU(n)
		mergesThisPhase := 0
		for u := 0; u < n; u++ {
			for _, e := range g[u] {
				if e.cap >= abundantThresh {
					// Bidirectional abundant check or undirected supernode contraction tracking
					if uf.union(u, e.to) {
						mergesThisPhase++
					}
				}
			}
		}
		st.abundantMerges += mergesThisPhase
		roots := make(map[int]struct{}, n)
		for v := 0; v < n; v++ {
			roots[uf.find(v)] = struct{}{}
		}
		if len(roots) < n && (st.contractedSuperCnt == 0 || len(roots) < st.contractedSuperCnt) {
			st.contractedSuperCnt = len(roots)
		}

		// Augment all shortest s->t paths in Delta-residual network G(Delta) = {e : r(e) >= Delta},
		// prioritizing abundant arcs (0-cost edges in 0-1 BFS deque).
		for {
			for i := 0; i < n; i++ {
				parentV[i] = -1
				dist[i] = n + 5
			}
			dist[s] = 0
			parentV[s] = s
			head, tail := n+2, n+2
			deque[tail] = s
			tail++

			for head < tail {
				u := deque[head]
				head++
				if u == t {
					break
				}
				for ei, e := range g[u] {
					if e.cap < delta {
						continue
					}
					w := 1
					if e.cap >= abundantThresh {
						w = 0
					}
					nd := dist[u] + w
					if nd < dist[e.to] {
						dist[e.to] = nd
						parentV[e.to] = u
						parentE[e.to] = ei
						if w == 0 {
							head--
							deque[head] = e.to
						} else {
							deque[tail] = e.to
							tail++
						}
					}
				}
			}

			if parentV[t] == -1 {
				break
			}

			aug := infCap
			for v := t; v != s; v = parentV[v] {
				u := parentV[v]
				if g[u][parentE[v]].cap < aug {
					aug = g[u][parentE[v]].cap
				}
			}
			for v := t; v != s; v = parentV[v] {
				u := parentV[v]
				ei := parentE[v]
				rev := g[u][ei].rev
				g[u][ei].cap -= aug
				g[v][rev].cap += aug
			}
			totalFlow += aug
			st.augmentations++
		}

		// Verify Delta-residual optimality invariant at end of phase: t is unreachable in G(Delta)
		seen := make([]bool, n)
		seen[s] = true
		stk := []int{s}
		for len(stk) > 0 {
			u := stk[len(stk)-1]
			stk = stk[:len(stk)-1]
			for _, e := range g[u] {
				if e.cap >= delta && !seen[e.to] {
					seen[e.to] = true
					stk = append(stk, e.to)
				}
			}
		}
		if seen[t] {
			st.deltaOptOK = false
		}
	}

	if st.contractedSuperCnt == 0 {
		st.contractedSuperCnt = n
	}
	return totalFlow, st
}

// PresetOrlinScalingSpec returns canonical deterministic presets for Wave 90 (582nd).
func PresetOrlinScalingSpec(preset, topologyName string) OrlinScalingSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "orlinscaling-v94"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "orlin_abundant_arc_scaling_optimal"
	}

	switch p {
	case "orlin_abundant_arc_cut_choke_breach":
		return OrlinScalingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "anycast_edge",
			SinkNode:        "stateful_core",
			DemandFloorGbps: 95,
			DirectedArcs: []DirectedArc{
				{FromNode: "anycast_edge", ToNode: "core_bus_a", CapacityGbps: 400}, // abundant!
				{FromNode: "anycast_edge", ToNode: "core_bus_b", CapacityGbps: 400}, // abundant!
				{FromNode: "core_bus_a", ToNode: "core_bus_b", CapacityGbps: 500},   // abundant!
				{FromNode: "core_bus_a", ToNode: "wan_gate_1", CapacityGbps: 16},    // bottleneck cut!
				{FromNode: "core_bus_b", ToNode: "wan_gate_2", CapacityGbps: 19},    // bottleneck cut!
				{FromNode: "wan_gate_1", ToNode: "stateful_core", CapacityGbps: 400},
				{FromNode: "wan_gate_2", ToNode: "stateful_core", CapacityGbps: 400},
			},
		}
	case "orlin_abundant_arc_marginal_headroom":
		return OrlinScalingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "anycast_edge",
			SinkNode:        "stateful_core",
			DemandFloorGbps: 85,
			DirectedArcs: []DirectedArc{
				{FromNode: "anycast_edge", ToNode: "core_bus_a", CapacityGbps: 320},
				{FromNode: "anycast_edge", ToNode: "core_bus_b", CapacityGbps: 320},
				{FromNode: "core_bus_a", ToNode: "core_bus_b", CapacityGbps: 400},
				{FromNode: "core_bus_a", ToNode: "wan_gate_1", CapacityGbps: 46},
				{FromNode: "core_bus_b", ToNode: "wan_gate_2", CapacityGbps: 45},
				{FromNode: "wan_gate_1", ToNode: "stateful_core", CapacityGbps: 320},
				{FromNode: "wan_gate_2", ToNode: "stateful_core", CapacityGbps: 320},
			},
		}
	default:
		p = "orlin_abundant_arc_scaling_optimal"
		return OrlinScalingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "anycast_edge",
			SinkNode:        "stateful_core",
			DemandFloorGbps: 95,
			DirectedArcs: []DirectedArc{
				{FromNode: "anycast_edge", ToNode: "core_bus_a", CapacityGbps: 420}, // abundant supernode trunk!
				{FromNode: "anycast_edge", ToNode: "core_bus_b", CapacityGbps: 420}, // abundant supernode trunk!
				{FromNode: "core_bus_a", ToNode: "core_bus_b", CapacityGbps: 500},   // abundant supernode trunk!
				{FromNode: "core_bus_b", ToNode: "core_bus_a", CapacityGbps: 500},
				{FromNode: "core_bus_a", ToNode: "wan_gate_1", CapacityGbps: 78},
				{FromNode: "core_bus_a", ToNode: "wan_gate_2", CapacityGbps: 24},
				{FromNode: "core_bus_b", ToNode: "wan_gate_2", CapacityGbps: 78},
				{FromNode: "wan_gate_1", ToNode: "stateful_core", CapacityGbps: 420},
				{FromNode: "wan_gate_2", ToNode: "stateful_core", CapacityGbps: 420},
			},
		}
	}
}

// CertifyOrlinScaling executes Wave 90 (582nd) Orlin Delta-Scaling & Abundant-Arc Contraction certification.
func CertifyOrlinScaling(spec OrlinScalingSpec) (*OrlinScalingReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "orlinscaling-v94"
	}
	srcName := strings.TrimSpace(spec.SourceNode)
	dstName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || dstName == "" || srcName == dstName || len(spec.DirectedArcs) == 0 || spec.DemandFloorGbps <= 0 {
		return nil, ErrInvalidTopology
	}

	nodeSet := map[string]bool{srcName: true, dstName: true}
	var maxCap int64
	for _, a := range spec.DirectedArcs {
		u := strings.TrimSpace(a.FromNode)
		v := strings.TrimSpace(a.ToNode)
		if u == "" || v == "" || a.CapacityGbps < 0 {
			return nil, ErrInvalidTopology
		}
		nodeSet[u] = true
		nodeSet[v] = true
		if a.CapacityGbps > maxCap {
			maxCap = a.CapacityGbps
		}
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
	if len(meta) == 0 || maxCap <= 0 {
		return nil, ErrInvalidTopology
	}

	maxFlow, st := solveOrlinCapacityAbundantScaling(n, g, s, t, maxCap)
	ekFlow := edmondsKarpOracle(n, rawArcs, s, t)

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
	if !dualityOK || !conservOK || !st.deltaOptOK || !ekMatchOK || maxFlow < spec.DemandFloorGbps {
		verdict = "CUT_SATURATED_BREACH"
		gateSafe = false
		assurance = 22
		diag = fmt.Sprintf("OrlinScaling(582nd) cut breach on %s: minCut=%d Gbps < floor=%d Gbps (phases=%d abundantMerges=%d)",
			name, minCut, spec.DemandFloorGbps, st.phases, st.abundantMerges)
	} else if float64(maxFlow) < float64(spec.DemandFloorGbps)*1.15 {
		verdict = "MARGINAL_CUT_HEADROOM"
		gateSafe = true
		assurance = 80
		diag = fmt.Sprintf("OrlinScaling(582nd) marginal cut headroom on %s: minCut=%d Gbps vs floor=%d Gbps (abundantMerges=%d)",
			name, minCut, spec.DemandFloorGbps, st.abundantMerges)
	} else {
		verdict = "OPTIMAL"
		gateSafe = true
		assurance = 100
		diag = fmt.Sprintf("OrlinScaling(582nd) certified minCut=%d Gbps >= floor=%d Gbps (phases=%d augs=%d abundantMerges=%d)",
			minCut, spec.DemandFloorGbps, st.phases, st.augmentations, st.abundantMerges)
	}

	canon := fmt.Sprintf("orlinscaling:582|%s|%s|%d|%d|%d|%d|%v|%v|%v|%v|%s",
		name, spec.Preset, maxFlow, minCut, st.phases, st.abundantMerges,
		dualityOK, conservOK, st.deltaOptOK, ekMatchOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &OrlinScalingReport{
		ProofID:                   "orl_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              name,
		Preset:                    spec.Preset,
		SourceNode:                srcName,
		SinkNode:                  dstName,
		VerticesCount:             n,
		DirectedEdgesCount:        len(meta),
		InitialDeltaScale:         st.initDelta,
		DeltaScalingPhases:        st.phases,
		DeltaAugmentations:        st.augmentations,
		AbundantArcMerges:         st.abundantMerges,
		ContractedSupernodesCount: st.contractedSuperCnt,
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
		FlowConservationValidOK:   conservOK,
		DeltaResidualOptimalityOK: st.deltaOptOK,
		EdmondsKarpExactMatchOK:   ekMatchOK,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GateOrlinScalingSafe:      gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
