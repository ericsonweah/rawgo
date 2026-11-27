// Package gabowscaling implements Harold N. Gabow's O(|V||E| log U) Bit-Scaling
// Capacity-Doubling Maximum-Flow & Minimum-Cut Certifier (566th standalone
// RawGo primitive, zero external/sibling dependencies), grounded in H. N. Gabow
// (Journal of Computer and System Sciences 31(2):148-168, 1985 — "Scaling
// Algorithms for Network Problems").
//
// Scales integer arc capacities bit-by-bit from most-significant bit
// b = floor(log2(U)) down to 0: at phase b, doubles the valid s-t flow
// f(e) <- 2*f(e) and updates scaled capacities c_b(e) = 2*c_{b+1}(e) + ((c(e)>>b)&1).
// Because the previous phase ended with a saturated cut of capacity c_{b+1}(S, T),
// doubling and adding at most +1 per crossing arc leaves residual cut capacity
// <= |E|, bounding total phase augmentation DeltaF_b <= |E| at every bit phase!
package gabowscaling

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for gabowscaling.
const PrimitiveOrdinal = 566

// DirectedArc defines a directed capacitated network link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// GabowScalingSpec configures a Gabow (1985) bit-scaling max-flow / min-cut run.
type GabowScalingSpec struct {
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

// BitPhaseTelemetry records flow doubling and augmentation work at bit position b.
type BitPhaseTelemetry struct {
	BitIndexB        int   `json:"bit_index_b"`
	FlowAfterDouble  int64 `json:"flow_after_double"`
	PhaseAugmented   int64 `json:"phase_augmented"`
	FlowEndOfPhase   int64 `json:"flow_end_of_phase"`
	BlockingSweeps   int   `json:"blocking_sweeps"`
	BoundedByEdgesOK bool  `json:"bounded_by_edges_ok"`
}

// FlowCertificate captures low-level Graph.MaxFlow bit-scaling invariants.
type FlowCertificate struct {
	MaxFlow                      int64               `json:"max_flow"`
	MinCutCapacity               int64               `json:"min_cut_capacity"`
	EdmondsKarpFlow              int64               `json:"edmonds_karp_flow"`
	MaxArcCapacityU              int64               `json:"max_arc_capacity_u"`
	BitPhasesCount               int                 `json:"bit_phases_count"`
	TotalBlockingSweeps          int                 `json:"total_blocking_sweeps"`
	TotalAugmentingSteps         int                 `json:"total_augmenting_steps"`
	MaxSinglePhaseAugment        int64               `json:"max_single_phase_augment"`
	SourceSideIndices            []int               `json:"source_side_indices"`
	PhaseTrace                   []BitPhaseTelemetry `json:"phase_trace"`
	PhaseAugmentAtMostEdgesAllOK bool                `json:"phase_augment_at_most_edges_all_ok"`
	MaxFlowEqualsMinCutOK        bool                `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK      bool                `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK      bool                `json:"edmonds_karp_exact_match_ok"`
}

// GabowScalingReport is the immutable SHA-256 certificate returned by CertifyGabowScaling.
type GabowScalingReport struct {
	ProofID                      string              `json:"proof_id"`
	PrimitiveOrdinal             int                 `json:"primitive_ordinal"`
	TopologyName                 string              `json:"topology_name"`
	Preset                       string              `json:"preset"`
	SourceNode                   string              `json:"source_node"`
	SinkNode                     string              `json:"sink_node"`
	VerticesCount                int                 `json:"vertices_count"`
	DirectedEdgesCount           int                 `json:"directed_edges_count"`
	MaxArcCapacityGbps           int64               `json:"max_arc_capacity_gbps"`
	BitPhasesCount               int                 `json:"bit_phases_count"`
	TotalBlockingSweeps          int                 `json:"total_blocking_sweeps"`
	MaxSinglePhaseAugment        int64               `json:"max_single_phase_augment"`
	GabowMaxFlowGbps             int64               `json:"gabow_max_flow_gbps"`
	CertifiedMinCutGbps          int64               `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps    int64               `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps             int64               `json:"min_cut_target_gbps"`
	PartitionSourceSideS         []string            `json:"partition_source_side_s"`
	PartitionSinkSideT           []string            `json:"partition_sink_side_t"`
	SaturatedCrossingArcs        []CrossingArc       `json:"saturated_crossing_arcs"`
	PhaseTrace                   []BitPhaseTelemetry `json:"phase_trace"`
	RiskUtilizationPct           float64             `json:"risk_utilization_pct"`
	ClampedRiskRingPct           int                 `json:"clamped_risk_ring_pct"`
	PhaseAugmentAtMostEdgesAllOK bool                `json:"phase_augment_at_most_edges_all_ok"`
	MaxFlowEqualsMinCutOK        bool                `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK      bool                `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK      bool                `json:"edmonds_karp_exact_match_ok"`
	AssuranceScorePct            int                 `json:"assurance_score_pct"`
	Diagnostic                   string              `json:"diagnostic"`
	Verdict                      string              `json:"verdict"`
	GateGabowScalingSafe         bool                `json:"gate_gabow_scaling_safe"`
	ProofDigestSHA256            string              `json:"proof_digest_sha256"`
}

type resEdge struct {
	from    int
	to      int
	rev     int
	fullCap int64
	curCap  int64
	flow    int64
	orig    bool
}

// Graph is a standalone directed capacitated network for Gabow bit-scaling.
type Graph struct {
	n     int
	adj   [][]resEdge
	edges []struct {
		u, v int
		cap  int64
	}
}

// NewGraph allocates a directed graph on n >= 2 vertices.
func NewGraph(n int) *Graph {
	if n < 2 {
		n = 2
	}
	return &Graph{
		n:   n,
		adj: make([][]resEdge, n),
	}
}

// AddEdge adds a directed arc u -> v with non-negative integer capacity cap.
func (g *Graph) AddEdge(u, v int, cap int64) error {
	if u < 0 || u >= g.n || v < 0 || v >= g.n {
		return errors.New("gabowscaling: vertex index out of range")
	}
	if cap < 0 {
		return errors.New("gabowscaling: negative arc capacity")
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
	g.adj[u] = append(g.adj[u], resEdge{from: u, to: v, rev: revIdx, fullCap: cap, orig: true})
	g.adj[v] = append(g.adj[v], resEdge{from: v, to: u, rev: fwdIdx, fullCap: 0, orig: false})
	return nil
}

// MaxFlow executes Gabow's (1985) O(|V||E| log U) bit-scaling capacity-doubling
// maximum-flow algorithm and cross-verifies against Edmonds-Karp.
func (g *Graph) MaxFlow(s, t int) (*FlowCertificate, error) {
	if s < 0 || s >= g.n || t < 0 || t >= g.n || s == t {
		return nil, errors.New("gabowscaling: distinct valid source and sink required")
	}

	n := g.n
	adj := make([][]resEdge, n)
	var maxCap int64
	activeArcCount := int64(0)
	for u := 0; u < n; u++ {
		adj[u] = make([]resEdge, len(g.adj[u]))
		copy(adj[u], g.adj[u])
		for _, e := range adj[u] {
			if e.orig {
				activeArcCount++
				if e.fullCap > maxCap {
					maxCap = e.fullCap
				}
			}
		}
	}

	msb := -1
	for tmp := maxCap; tmp > 0; tmp >>= 1 {
		msb++
	}

	level := make([]int, n)
	ptr := make([]int, n)
	queue := make([]int, 0, n)

	bfsLevel := func() bool {
		for i := range level {
			level[i] = -1
		}
		level[s] = 0
		queue = queue[:0]
		queue = append(queue, s)
		for head := 0; head < len(queue); head++ {
			u := queue[head]
			for _, e := range adj[u] {
				if e.curCap-e.flow > 0 && level[e.to] < 0 {
					level[e.to] = level[u] + 1
					queue = append(queue, e.to)
				}
			}
		}
		return level[t] >= 0
	}

	augSteps := 0
	var dfsPush func(u int, pushed int64) int64
	dfsPush = func(u int, pushed int64) int64 {
		if pushed == 0 || u == t {
			return pushed
		}
		for ; ptr[u] < len(adj[u]); ptr[u]++ {
			idx := ptr[u]
			e := &adj[u][idx]
			rem := e.curCap - e.flow
			if rem <= 0 || level[e.to] != level[u]+1 {
				continue
			}
			send := pushed
			if rem < send {
				send = rem
			}
			tr := dfsPush(e.to, send)
			if tr == 0 {
				continue
			}
			e.flow += tr
			adj[e.to][e.rev].flow -= tr
			augSteps++
			return tr
		}
		return 0
	}

	var totalFlow int64
	totalSweeps := 0
	var maxPhaseAug int64
	phaseBoundAllOK := true
	var trace []BitPhaseTelemetry

	for b := msb; b >= 0; b-- {
		// 1. Double current flow and update scaled capacities c_b(e) = 2*c_{b+1}(e) + bit_b(c(e))
		totalFlow *= 2
		flowAfterDouble := totalFlow
		for u := 0; u < n; u++ {
			for i := range adj[u] {
				e := &adj[u][i]
				e.flow *= 2
				if e.orig {
					bit := (e.fullCap >> uint(b)) & 1
					e.curCap = 2*e.curCap + bit
				} else {
					e.curCap = 0
				}
			}
		}

		// 2. Augment via Dinic layered blocking flows in G_{f_b}
		var phaseAug int64
		sweeps := 0
		for bfsLevel() {
			sweeps++
			totalSweeps++
			for i := range ptr {
				ptr[i] = 0
			}
			for {
				pushed := dfsPush(s, math.MaxInt64/4)
				if pushed == 0 {
					break
				}
				phaseAug += pushed
				totalFlow += pushed
			}
		}
		if phaseAug > maxPhaseAug {
			maxPhaseAug = phaseAug
		}
		boundOK := phaseAug <= activeArcCount
		if !boundOK {
			phaseBoundAllOK = false
		}
		trace = append(trace, BitPhaseTelemetry{
			BitIndexB:        b,
			FlowAfterDouble:  flowAfterDouble,
			PhaseAugmented:   phaseAug,
			FlowEndOfPhase:   totalFlow,
			BlockingSweeps:   sweeps,
			BoundedByEdgesOK: boundOK,
		})
	}

	// Extract reachable source-side cut S* in final residual graph
	inS := make([]bool, n)
	inS[s] = true
	queue = queue[:0]
	queue = append(queue, s)
	for head := 0; head < len(queue); head++ {
		u := queue[head]
		for _, e := range adj[u] {
			if e.fullCap-e.flow > 0 && !inS[e.to] {
				inS[e.to] = true
				queue = append(queue, e.to)
			}
		}
	}

	var srcIndices []int
	for i := 0; i < n; i++ {
		if inS[i] {
			srcIndices = append(srcIndices, i)
		}
	}

	var minCutCap int64
	for _, ed := range g.edges {
		if ed.u != ed.v && inS[ed.u] && !inS[ed.v] {
			minCutCap += ed.cap
		}
	}

	// Verify flow conservation & capacity bounds
	netBalance := make([]int64, n)
	conserveOK := true
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if !e.orig {
				continue
			}
			if e.flow < 0 || e.flow > e.fullCap {
				conserveOK = false
			}
			netBalance[u] -= e.flow
			netBalance[e.to] += e.flow
		}
	}
	for v := 0; v < n; v++ {
		if v == s || v == t {
			continue
		}
		if netBalance[v] != 0 {
			conserveOK = false
		}
	}
	if -netBalance[s] != totalFlow || netBalance[t] != totalFlow {
		conserveOK = false
	}

	ekFlow := g.edmondsKarpOracle(s, t)

	return &FlowCertificate{
		MaxFlow:                      totalFlow,
		MinCutCapacity:               minCutCap,
		EdmondsKarpFlow:              ekFlow,
		MaxArcCapacityU:              maxCap,
		BitPhasesCount:               len(trace),
		TotalBlockingSweeps:          totalSweeps,
		TotalAugmentingSteps:         augSteps,
		MaxSinglePhaseAugment:        maxPhaseAug,
		SourceSideIndices:            srcIndices,
		PhaseTrace:                   trace,
		PhaseAugmentAtMostEdgesAllOK: phaseBoundAllOK,
		MaxFlowEqualsMinCutOK:        totalFlow == minCutCap && !inS[t],
		FlowConservationValidOK:      conserveOK,
		EdmondsKarpExactMatchOK:      totalFlow == ekFlow,
	}, nil
}

func (g *Graph) edmondsKarpOracle(s, t int) int64 {
	n := g.n
	adj := make([][]resEdge, n)
	for u := 0; u < n; u++ {
		adj[u] = make([]resEdge, len(g.adj[u]))
		copy(adj[u], g.adj[u])
	}
	parentV := make([]int, n)
	parentE := make([]int, n)
	var flow int64
	for {
		for i := range parentV {
			parentV[i] = -1
		}
		parentV[s] = s
		q := []int{s}
		for head := 0; head < len(q) && parentV[t] == -1; head++ {
			u := q[head]
			for idx, e := range adj[u] {
				if e.fullCap-e.flow > 0 && parentV[e.to] == -1 {
					parentV[e.to] = u
					parentE[e.to] = idx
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
			if rem := e.fullCap - e.flow; rem < push {
				push = rem
			}
		}
		for cur := t; cur != s; cur = parentV[cur] {
			p := parentV[cur]
			idx := parentE[cur]
			adj[p][idx].flow += push
			rev := adj[p][idx].rev
			adj[cur][rev].flow -= push
		}
		flow += push
	}
	return flow
}

// PresetGabowScalingSpec returns canonical bit-scaling backbone presets for RawXForge /networking.
func PresetGabowScalingSpec(preset, topologyName string) GabowScalingSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "gabowscaling-fabric-v90"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "gabow_bit_scaling_optimal"
	}

	switch p {
	case "warn_gabow_bit_scaling_margin":
		return GabowScalingSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "anycast-ingress",
			SinkNode:         "core-mesh-sink",
			MinCutTargetGbps: 130,
			Arcs: []DirectedArc{
				{FromNode: "anycast-ingress", ToNode: "spine-west", CapacityGbps: 60},
				{FromNode: "anycast-ingress", ToNode: "spine-east", CapacityGbps: 52},
				{FromNode: "spine-west", ToNode: "spine-east", CapacityGbps: 18},
				{FromNode: "spine-west", ToNode: "leaf-alpha", CapacityGbps: 52},
				{FromNode: "spine-east", ToNode: "leaf-beta", CapacityGbps: 52},
				{FromNode: "leaf-alpha", ToNode: "core-mesh-sink", CapacityGbps: 52},
				{FromNode: "leaf-beta", ToNode: "core-mesh-sink", CapacityGbps: 52},
			},
		}
	case "choke_gabow_bit_scaling_cut":
		return GabowScalingSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "anycast-ingress",
			SinkNode:         "core-mesh-sink",
			MinCutTargetGbps: 130,
			Arcs: []DirectedArc{
				{FromNode: "anycast-ingress", ToNode: "spine-west", CapacityGbps: 80},
				{FromNode: "anycast-ingress", ToNode: "spine-east", CapacityGbps: 80},
				{FromNode: "spine-west", ToNode: "leaf-alpha", CapacityGbps: 20},
				{FromNode: "spine-east", ToNode: "leaf-beta", CapacityGbps: 18},
				{FromNode: "leaf-alpha", ToNode: "core-mesh-sink", CapacityGbps: 75},
				{FromNode: "leaf-beta", ToNode: "core-mesh-sink", CapacityGbps: 75},
			},
		}
	default:
		p = "gabow_bit_scaling_optimal"
		return GabowScalingSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "anycast-ingress",
			SinkNode:         "core-mesh-sink",
			MinCutTargetGbps: 130,
			Arcs: []DirectedArc{
				{FromNode: "anycast-ingress", ToNode: "spine-west", CapacityGbps: 96},
				{FromNode: "anycast-ingress", ToNode: "spine-east", CapacityGbps: 88},
				{FromNode: "spine-west", ToNode: "spine-east", CapacityGbps: 24},
				{FromNode: "spine-west", ToNode: "leaf-alpha", CapacityGbps: 86},
				{FromNode: "spine-east", ToNode: "leaf-beta", CapacityGbps: 86},
				{FromNode: "leaf-alpha", ToNode: "leaf-beta", CapacityGbps: 20},
				{FromNode: "leaf-alpha", ToNode: "core-mesh-sink", CapacityGbps: 86},
				{FromNode: "leaf-beta", ToNode: "core-mesh-sink", CapacityGbps: 86},
			},
		}
	}
}

// CertifyGabowScaling runs Gabow's (1985) O(|V||E| log U) bit-scaling max-flow
// & min-cut certifier on spec and emits a deterministic SHA-256 certificate.
func CertifyGabowScaling(spec GabowScalingSpec) (*GabowScalingReport, error) {
	if len(spec.Arcs) == 0 {
		return nil, errors.New("gabowscaling: at least one directed arc is required")
	}
	srcName := strings.TrimSpace(spec.SourceNode)
	dstName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || dstName == "" || srcName == dstName {
		return nil, errors.New("gabowscaling: distinct non-empty source_node and sink_node required")
	}

	nodeSet := map[string]struct{}{srcName: {}, dstName: {}}
	for _, a := range spec.Arcs {
		u := strings.TrimSpace(a.FromNode)
		v := strings.TrimSpace(a.ToNode)
		if u == "" || v == "" || a.CapacityGbps < 0 {
			return nil, errors.New("gabowscaling: invalid arc endpoint or capacity")
		}
		nodeSet[u] = struct{}{}
		nodeSet[v] = struct{}{}
	}
	names := make([]string, 0, len(nodeSet))
	for k := range nodeSet {
		names = append(names, k)
	}
	sort.Strings(names)
	idxOf := make(map[string]int, len(names))
	for i, nm := range names {
		idxOf[nm] = i
	}

	g := NewGraph(len(names))
	for _, a := range spec.Arcs {
		if err := g.AddEdge(idxOf[strings.TrimSpace(a.FromNode)], idxOf[strings.TrimSpace(a.ToNode)], a.CapacityGbps); err != nil {
			return nil, err
		}
	}

	cert, err := g.MaxFlow(idxOf[srcName], idxOf[dstName])
	if err != nil {
		return nil, err
	}

	inS := make(map[int]bool, len(cert.SourceSideIndices))
	for _, id := range cert.SourceSideIndices {
		inS[id] = true
	}
	var partS, partT []string
	for i, nm := range names {
		if inS[i] {
			partS = append(partS, nm)
		} else {
			partT = append(partT, nm)
		}
	}
	var crossing []CrossingArc
	for _, a := range spec.Arcs {
		u := idxOf[strings.TrimSpace(a.FromNode)]
		v := idxOf[strings.TrimSpace(a.ToNode)]
		if inS[u] && !inS[v] && a.CapacityGbps > 0 {
			crossing = append(crossing, CrossingArc{
				FromNode:     strings.TrimSpace(a.FromNode),
				ToNode:       strings.TrimSpace(a.ToNode),
				CapacityGbps: a.CapacityGbps,
			})
		}
	}

	target := spec.MinCutTargetGbps
	if target <= 0 {
		target = 130
	}
	riskPct := 0.0
	if cert.MinCutCapacity < target {
		riskPct = math.Round((float64(target-cert.MinCutCapacity)/float64(target))*10000) / 100
	} else {
		riskPct = math.Round((float64(target)/float64(cert.MinCutCapacity))*3500) / 100
	}
	clampedRing := int(math.Round(riskPct))
	if clampedRing < 0 {
		clampedRing = 0
	} else if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 99
	switch {
	case !cert.PhaseAugmentAtMostEdgesAllOK || !cert.MaxFlowEqualsMinCutOK || !cert.FlowConservationValidOK || !cert.EdmondsKarpExactMatchOK:
		verdict = "BLOCK_GABOWSCALING_INVARIANT_FAULT"
		gateSafe = false
		assurance = 15
	case cert.MinCutCapacity*2 < target:
		verdict = "BLOCK_GABOWSCALING_CHOKE_CUT"
		gateSafe = false
		assurance = 25
	case cert.MinCutCapacity < target:
		verdict = "WARN_GABOWSCALING_BIT_MARGIN"
		gateSafe = true
		assurance = 81
	}

	topoName := strings.TrimSpace(spec.TopologyName)
	if topoName == "" {
		topoName = "gabowscaling-fabric-v90"
	}
	diag := fmt.Sprintf("GabowScaling(566th) |V|=%d |E|=%d bitPhases=%d sweeps=%d maxPhaseAug=%d<=|E| minCut=%d/%d Gbps (EK=%d) verdict=%s",
		len(names), len(spec.Arcs), cert.BitPhasesCount, cert.TotalBlockingSweeps, cert.MaxSinglePhaseAugment,
		cert.MinCutCapacity, target, cert.EdmondsKarpFlow, verdict)

	digestInput := fmt.Sprintf("gabowscaling:566:%s:%s:%d:%d:%d:%d:%v:%v:%s",
		topoName, spec.Preset, cert.MaxFlow, cert.MinCutCapacity, cert.BitPhasesCount, cert.TotalBlockingSweeps,
		cert.PhaseAugmentAtMostEdgesAllOK, cert.EdmondsKarpExactMatchOK, verdict)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &GabowScalingReport{
		ProofID:                      "gbw_" + digestHex[:16],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		TopologyName:                 topoName,
		Preset:                       spec.Preset,
		SourceNode:                   srcName,
		SinkNode:                     dstName,
		VerticesCount:                len(names),
		DirectedEdgesCount:           len(spec.Arcs),
		MaxArcCapacityGbps:           cert.MaxArcCapacityU,
		BitPhasesCount:               cert.BitPhasesCount,
		TotalBlockingSweeps:          cert.TotalBlockingSweeps,
		MaxSinglePhaseAugment:        cert.MaxSinglePhaseAugment,
		GabowMaxFlowGbps:             cert.MaxFlow,
		CertifiedMinCutGbps:          cert.MinCutCapacity,
		EdmondsKarpOracleFlowGbps:    cert.EdmondsKarpFlow,
		MinCutTargetGbps:             target,
		PartitionSourceSideS:         partS,
		PartitionSinkSideT:           partT,
		SaturatedCrossingArcs:        crossing,
		PhaseTrace:                   cert.PhaseTrace,
		RiskUtilizationPct:           riskPct,
		ClampedRiskRingPct:           clampedRing,
		PhaseAugmentAtMostEdgesAllOK: cert.PhaseAugmentAtMostEdgesAllOK,
		MaxFlowEqualsMinCutOK:        cert.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:      cert.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:      cert.EdmondsKarpExactMatchOK,
		AssuranceScorePct:            assurance,
		Diagnostic:                   diag,
		Verdict:                      verdict,
		GateGabowScalingSafe:         gateSafe,
		ProofDigestSHA256:            digestHex,
	}, nil
}
