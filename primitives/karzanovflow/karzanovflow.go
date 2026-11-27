// Package karzanovflow implements A. V. Karzanov's O(|V|^3) Layered
// Wave-Preflow Push-and-Balance Blocking-Flow & Min-Cut Certifier (554th
// standalone RawGo primitive, zero external/sibling dependencies), grounded in
// A. V. Karzanov (Soviet Math. Dokl. 15:434-437, 1974 — "Determining the
// Maximal Flow in a Network by the Method of Preflows").
//
// In each Dinic shortest-path level-DAG phase, Karzanov's wave method alternates:
//   1. A topological Forward Push Wave (lv = 1 .. d(t)-1) pushing excess along
//      admissible arcs to unblocked vertices, recording incoming pushes on per-
//      vertex LIFO stacks and freezing any vertex that still holds excess after
//      scanning its outgoing arcs.
//   2. A reverse topological Balance Wave (lv = d(t)-1 .. 1) returning trapped
//      excess from newly/already blocked vertices along their LIFO incoming
//      history stacks until every vertex outside {s, t} returns to zero excess.
// Each vertex freezes at most once per phase, yielding a blocking flow in
// O(V^2) pushes per phase and O(V^3) total time.
package karzanovflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for karzanovflow.
const PrimitiveOrdinal = 554

// DirectedArc defines a directed capacitated network link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// KarzanovFlowSpec configures a Karzanov (1974) wave-preflow network certification run.
type KarzanovFlowSpec struct {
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

// KarzanovFlowReport is the immutable SHA-256 certificate returned by CertifyKarzanovFlow.
type KarzanovFlowReport struct {
	ProofID                   string        `json:"proof_id"`
	PrimitiveOrdinal          int           `json:"primitive_ordinal"`
	TopologyName              string        `json:"topology_name"`
	Preset                    string        `json:"preset"`
	SourceNode                string        `json:"source_node"`
	SinkNode                  string        `json:"sink_node"`
	VerticesCount             int           `json:"vertices_count"`
	DirectedEdgesCount        int           `json:"directed_edges_count"`
	LevelDAGPhasesCount       int           `json:"level_dag_phases_count"`
	WaveSweepsExecuted        int           `json:"wave_sweeps_executed"`
	VerticesBalancedFrozen    int           `json:"vertices_balanced_frozen"`
	StackReturnsCount         int           `json:"stack_returns_count"`
	KarzanovMaxFlowGbps       int64         `json:"karzanov_max_flow_gbps"`
	CertifiedMinCutGbps       int64         `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps int64         `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps          int64         `json:"min_cut_target_gbps"`
	PartitionSourceSideS      []string      `json:"partition_source_side_s"`
	PartitionSinkSideT        []string      `json:"partition_sink_side_t"`
	SaturatedCrossingArcs     []CrossingArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct        float64       `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int           `json:"clamped_risk_ring_pct"`
	CubicWaveBoundOK          bool          `json:"cubic_wave_bound_ok"`
	MaxFlowEqualsMinCutOK     bool          `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK   bool          `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK   bool          `json:"edmonds_karp_exact_match_ok"`
	AssuranceScorePct         int           `json:"assurance_score_pct"`
	Diagnostic                string        `json:"diagnostic"`
	Verdict                   string        `json:"verdict"`
	GateKarzanovFlowSafe      bool          `json:"gate_karzanov_flow_safe"`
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

// PresetKarzanovFlowSpec returns deterministic spine-leaf / core-edge topologies for Karzanov (554th).
func PresetKarzanovFlowSpec(preset, topologyName string) KarzanovFlowSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "karzanovflow-554"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "karzanov_wave_fabric_optimal"
	}

	switch p {
	case "warn_karzanov_wave_margin":
		return KarzanovFlowSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "core-s",
			SinkNode:         "edge-t",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "core-s", ToNode: "spine-a", CapacityGbps: 58},
				{FromNode: "core-s", ToNode: "spine-b", CapacityGbps: 58},
				{FromNode: "spine-a", ToNode: "spine-b", CapacityGbps: 18},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 50},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 48},
				{FromNode: "leaf-1", ToNode: "leaf-2", CapacityGbps: 14},
				{FromNode: "leaf-1", ToNode: "edge-t", CapacityGbps: 52},
				{FromNode: "leaf-2", ToNode: "edge-t", CapacityGbps: 50},
			}, // min-cut = 98 Gbps vs 120 Gbps target (warning margin)
		}
	case "choke_karzanov_wave_cut":
		return KarzanovFlowSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "core-s",
			SinkNode:         "edge-t",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "core-s", ToNode: "spine-a", CapacityGbps: 65},
				{FromNode: "core-s", ToNode: "spine-b", CapacityGbps: 65},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 19},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 17},
				{FromNode: "leaf-1", ToNode: "edge-t", CapacityGbps: 65},
				{FromNode: "leaf-2", ToNode: "edge-t", CapacityGbps: 65},
			}, // min-cut = 36 Gbps << 120 Gbps target (severe choke)
		}
	default:
		return KarzanovFlowSpec{
			TopologyName:     name,
			Preset:           "karzanov_wave_fabric_optimal",
			SourceNode:       "core-s",
			SinkNode:         "edge-t",
			MinCutTargetGbps: 120,
			Arcs: []DirectedArc{
				{FromNode: "core-s", ToNode: "spine-a", CapacityGbps: 85},
				{FromNode: "core-s", ToNode: "spine-b", CapacityGbps: 85},
				{FromNode: "spine-a", ToNode: "spine-b", CapacityGbps: 25},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 78},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 78},
				{FromNode: "leaf-1", ToNode: "leaf-2", CapacityGbps: 20},
				{FromNode: "leaf-1", ToNode: "edge-t", CapacityGbps: 75},
				{FromNode: "leaf-2", ToNode: "edge-t", CapacityGbps: 75},
			}, // min-cut = 150 Gbps >= 120 Gbps target (PASS)
		}
	}
}

// CertifyKarzanovFlow executes Karzanov's (1974) O(V^3) wave-preflow blocking-flow & min-cut certifier.
func CertifyKarzanovFlow(spec KarzanovFlowSpec) (*KarzanovFlowReport, error) {
	srcName := strings.TrimSpace(spec.SourceNode)
	snkName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || snkName == "" || srcName == snkName || len(spec.Arcs) == 0 {
		return nil, errors.New("karzanovflow: distinct source/sink and at least one arc required")
	}

	nodeSet := map[string]struct{}{srcName: {}, snkName: {}}
	for _, a := range spec.Arcs {
		if a.CapacityGbps < 0 || strings.TrimSpace(a.FromNode) == "" || strings.TrimSpace(a.ToNode) == "" {
			return nil, errors.New("karzanovflow: invalid arc")
		}
		nodeSet[strings.TrimSpace(a.FromNode)] = struct{}{}
		nodeSet[strings.TrimSpace(a.ToNode)] = struct{}{}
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
	s := idOf[srcName]
	t := idOf[snkName]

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

	type dagArc struct {
		u, ei int
		v     int
	}
	type stackEntry struct {
		u, ei  int
		pushed int64
	}

	var totalFlow int64
	phases := 0
	waves := 0
	frozenCnt := 0
	stackReturns := 0
	dist := make([]int, n)

	for {
		for i := range dist {
			dist[i] = -1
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
		if dist[t] < 0 {
			break
		}
		phases++
		tDist := dist[t]

		outDAG := make([][]dagArc, n)
		byLevel := make([][]int, tDist+1)
		for u := 0; u < n; u++ {
			if dist[u] >= 0 && dist[u] <= tDist {
				byLevel[dist[u]] = append(byLevel[dist[u]], u)
			}
			if dist[u] < 0 || dist[u] >= tDist || u == t {
				continue
			}
			for ei, e := range adj[u] {
				if e.cap-e.flow > 0 && dist[e.to] == dist[u]+1 && (e.to == t || dist[e.to] < tDist) {
					outDAG[u] = append(outDAG[u], dagArc{u: u, ei: ei, v: e.to})
				}
			}
		}

		blocked := make([]bool, n)
		excess := make([]int64, n)
		nextPtr := make([]int, n)
		inStack := make([][]stackEntry, n)

		// Saturate admissible level-DAG edges out of s
		blocked[s] = true
		for _, da := range outDAG[s] {
			rem := adj[da.u][da.ei].cap - adj[da.u][da.ei].flow
			if rem <= 0 {
				continue
			}
			revIdx := adj[da.u][da.ei].rev
			adj[da.u][da.ei].flow += rem
			adj[da.v][revIdx].flow -= rem
			if da.v == t {
				totalFlow += rem
			} else {
				excess[da.v] += rem
				inStack[da.v] = append(inStack[da.v], stackEntry{u: da.u, ei: da.ei, pushed: rem})
			}
		}

		for {
			hasActive := false
			for lv := 1; lv < tDist; lv++ {
				for _, v := range byLevel[lv] {
					if excess[v] > 0 {
						hasActive = true
						break
					}
				}
				if hasActive {
					break
				}
			}
			if !hasActive {
				break
			}
			waves++

			// 1. Forward Push Wave (lv = 1 .. tDist-1)
			for lv := 1; lv < tDist; lv++ {
				for _, u := range byLevel[lv] {
					if blocked[u] || excess[u] == 0 {
						continue
					}
					for excess[u] > 0 && nextPtr[u] < len(outDAG[u]) {
						da := outDAG[u][nextPtr[u]]
						if blocked[da.v] {
							nextPtr[u]++
							continue
						}
						rem := adj[da.u][da.ei].cap - adj[da.u][da.ei].flow
						if rem <= 0 {
							nextPtr[u]++
							continue
						}
						send := excess[u]
						if rem < send {
							send = rem
						}
						revIdx := adj[da.u][da.ei].rev
						adj[da.u][da.ei].flow += send
						adj[da.v][revIdx].flow -= send
						excess[u] -= send
						if da.v == t {
							totalFlow += send
						} else {
							excess[da.v] += send
							inStack[da.v] = append(inStack[da.v], stackEntry{u: da.u, ei: da.ei, pushed: send})
						}
						if send == rem {
							nextPtr[u]++
						}
					}
					if excess[u] > 0 {
						blocked[u] = true
						frozenCnt++
					}
				}
			}

			// 2. Reverse Balance Wave (lv = tDist-1 .. 1)
			for lv := tDist - 1; lv >= 1; lv-- {
				for _, w := range byLevel[lv] {
					if !blocked[w] || excess[w] == 0 {
						continue
					}
					for excess[w] > 0 && len(inStack[w]) > 0 {
						topIdx := len(inStack[w]) - 1
						se := inStack[w][topIdx]
						ret := excess[w]
						if se.pushed < ret {
							ret = se.pushed
						}
						revIdx := adj[se.u][se.ei].rev
						adj[se.u][se.ei].flow -= ret
						adj[w][revIdx].flow += ret
						excess[w] -= ret
						if se.u != s {
							excess[se.u] += ret
						}
						stackReturns++
						if ret == se.pushed {
							inStack[w] = inStack[w][:topIdx]
						} else {
							inStack[w][topIdx].pushed -= ret
						}
					}
				}
			}
		}
	}

	var sideS, sideT []string
	inS := make([]bool, n)
	for v := 0; v < n; v++ {
		if dist[v] >= 0 {
			inS[v] = true
			sideS = append(sideS, names[v])
		} else {
			sideT = append(sideT, names[v])
		}
	}
	var minCut int64
	var crossing []CrossingArc
	conservationOK := true
	netExcess := make([]int64, n)
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if !e.orig {
				continue
			}
			if e.flow < 0 || e.flow > e.cap {
				conservationOK = false
			}
			netExcess[u] -= e.flow
			netExcess[e.to] += e.flow
			if inS[u] && !inS[e.to] {
				minCut += e.cap
				crossing = append(crossing, CrossingArc{
					FromNode:     names[u],
					ToNode:       names[e.to],
					CapacityGbps: e.cap,
				})
			}
		}
	}
	for v := 0; v < n; v++ {
		if v != s && v != t && netExcess[v] != 0 {
			conservationOK = false
		}
	}
	if -netExcess[s] != totalFlow || netExcess[t] != totalFlow {
		conservationOK = false
	}

	ekFlow := edmondsKarpOracle(n, s, t, rawArcs)
	waveBoundOK := phases <= n-1 && waves <= phases*n
	dualityOK := totalFlow == minCut
	ekMatchOK := totalFlow == ekFlow

	target := spec.MinCutTargetGbps
	if target <= 0 {
		target = 100
	}
	var riskPct float64
	if minCut <= 0 {
		riskPct = 100.0
	} else if minCut >= target {
		riskPct = math.Round((float64(target)/float64(minCut))*500) / 10
	} else {
		deficitRatio := float64(target-minCut) / float64(target)
		riskPct = math.Round((50.0+deficitRatio*75.0)*10) / 10
	}
	ringPct := int(math.Round(riskPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	assurance := 100
	diag := fmt.Sprintf("Karzanov (1974) O(V^3) wave-preflow certified min-cut=%d Gbps >= %d Gbps (%d phases, %d waves, %d balanced).",
		minCut, target, phases, waves, frozenCnt)

	if !waveBoundOK || !dualityOK || !conservationOK || !ekMatchOK || minCut*2 < target {
		verdict = "BLOCK_KARZANOVFLOW_CHOKE_CUT"
		gate = false
		assurance = 23
		diag = fmt.Sprintf("Karzanov wave-preflow certified min-cut %d Gbps severely below %d Gbps target.", minCut, target)
	} else if minCut < target {
		verdict = "WARN_KARZANOVFLOW_CUT_MARGIN"
		gate = false
		assurance = 67
		diag = fmt.Sprintf("Karzanov wave-preflow certified min-cut %d Gbps within warning margin below %d Gbps target.", minCut, target)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"karzanovflow:554:%s:%s:%d:%d:%d:%d:%s",
		spec.TopologyName, spec.Preset, n, len(rawArcs), minCut, waves, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &KarzanovFlowReport{
		ProofID:                   "krz_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              spec.TopologyName,
		Preset:                    spec.Preset,
		SourceNode:                srcName,
		SinkNode:                  snkName,
		VerticesCount:             n,
		DirectedEdgesCount:        len(rawArcs),
		LevelDAGPhasesCount:       phases,
		WaveSweepsExecuted:        waves,
		VerticesBalancedFrozen:    frozenCnt,
		StackReturnsCount:         stackReturns,
		KarzanovMaxFlowGbps:       totalFlow,
		CertifiedMinCutGbps:       minCut,
		EdmondsKarpOracleFlowGbps: ekFlow,
		MinCutTargetGbps:          target,
		PartitionSourceSideS:      sideS,
		PartitionSinkSideT:        sideT,
		SaturatedCrossingArcs:     crossing,
		RiskUtilizationPct:        riskPct,
		ClampedRiskRingPct:        ringPct,
		CubicWaveBoundOK:          waveBoundOK,
		MaxFlowEqualsMinCutOK:     dualityOK,
		FlowConservationValidOK:   conservationOK,
		EdmondsKarpExactMatchOK:   ekMatchOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GateKarzanovFlowSafe:      gate,
		ProofDigestSHA256:         digest,
	}, nil
}
