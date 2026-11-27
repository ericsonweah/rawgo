// Package mkmflow implements Malhotra, Pramodh Kumar & Maheshwari's O(|V|^3)
// Reference-Potential Blocking-Flow & Min-Cut Certifier — the **550th
// Milestone** standalone RawGo primitive (zero external/sibling dependencies),
// grounded in V. M. Malhotra, M. Pramodh Kumar & S. N. Maheshwari (Information
// Processing Letters 7(6):277-278, 1978 — "An O(|V|^3) Algorithm for Finding
// Maximum Flows in Networks").
//
// In each Dinic shortest-path level-DAG phase, MKM computes each alive vertex's
// incoming/outgoing residual capacities in(v), out(v) and reference potential
// rho(v) = min(in(v), out(v)) (with rho(s)=out(s), rho(t)=in(t)). Repeatedly
// choosing r = argmin_v rho(v), greedily pushing rho(r) forward r -> t and
// pulling rho(r) backward s <- r across topological levels without backtracking,
// and pruning zero-potential vertices finds a blocking flow in O(V^2 + E) per
// phase and O(V^3) total time without dynamic trees.
package mkmflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for mkmflow (550th Milestone!).
const PrimitiveOrdinal = 550

// DirectedArc defines a directed capacitated network link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// MKMFlowSpec configures an MKM (1978) O(V^3) reference-potential certification run.
type MKMFlowSpec struct {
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

// MKMFlowReport is the immutable SHA-256 certificate returned by CertifyMKMFlow.
type MKMFlowReport struct {
	ProofID                   string        `json:"proof_id"`
	PrimitiveOrdinal          int           `json:"primitive_ordinal"`
	IsMilestone550            bool          `json:"is_milestone_550"`
	TopologyName              string        `json:"topology_name"`
	Preset                    string        `json:"preset"`
	SourceNode                string        `json:"source_node"`
	SinkNode                  string        `json:"sink_node"`
	VerticesCount             int           `json:"vertices_count"`
	DirectedEdgesCount        int           `json:"directed_edges_count"`
	LevelDAGPhasesCount       int           `json:"level_dag_phases_count"`
	ReferencePivotsCount      int           `json:"reference_pivots_count"`
	ZeroPotentialPrunings     int           `json:"zero_potential_prunings"`
	MKMMaxFlowGbps            int64         `json:"mkm_max_flow_gbps"`
	CertifiedMinCutGbps       int64         `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps int64         `json:"edmonds_karp_oracle_flow_gbps"`
	MinCutTargetGbps          int64         `json:"min_cut_target_gbps"`
	PartitionSourceSideS      []string      `json:"partition_source_side_s"`
	PartitionSinkSideT        []string      `json:"partition_sink_side_t"`
	SaturatedCrossingArcs     []CrossingArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct        float64       `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int           `json:"clamped_risk_ring_pct"`
	CubicPhaseBoundOK         bool          `json:"cubic_phase_bound_ok"`
	MaxFlowEqualsMinCutOK     bool          `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK   bool          `json:"flow_conservation_valid_ok"`
	EdmondsKarpExactMatchOK   bool          `json:"edmonds_karp_exact_match_ok"`
	AssuranceScorePct         int           `json:"assurance_score_pct"`
	Diagnostic                string        `json:"diagnostic"`
	Verdict                   string        `json:"verdict"`
	GateMKMFlowSafe           bool          `json:"gate_mkm_flow_safe"`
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

// PresetMKMFlowSpec returns deterministic Spine-Leaf / Core-Edge topologies for the 550th Milestone primitive.
func PresetMKMFlowSpec(preset, topologyName string) MKMFlowSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "mkmflow-milestone-550"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "mkm_potential_fabric_optimal"
	}

	switch p {
	case "warn_mkm_potential_margin":
		return MKMFlowSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "core-s",
			SinkNode:         "edge-t",
			MinCutTargetGbps: 115,
			Arcs: []DirectedArc{
				{FromNode: "core-s", ToNode: "spine-a", CapacityGbps: 55},
				{FromNode: "core-s", ToNode: "spine-b", CapacityGbps: 55},
				{FromNode: "spine-a", ToNode: "spine-b", CapacityGbps: 20},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 48},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 48},
				{FromNode: "leaf-1", ToNode: "leaf-2", CapacityGbps: 15},
				{FromNode: "leaf-1", ToNode: "edge-t", CapacityGbps: 50},
				{FromNode: "leaf-2", ToNode: "edge-t", CapacityGbps: 46},
			}, // min-cut = 48+48 = 96 Gbps vs 115 Gbps target (within >= 75% warning margin)
		}
	case "choke_mkm_potential_cut":
		return MKMFlowSpec{
			TopologyName:     name,
			Preset:           p,
			SourceNode:       "core-s",
			SinkNode:         "edge-t",
			MinCutTargetGbps: 115,
			Arcs: []DirectedArc{
				{FromNode: "core-s", ToNode: "spine-a", CapacityGbps: 60},
				{FromNode: "core-s", ToNode: "spine-b", CapacityGbps: 60},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 18},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 16},
				{FromNode: "leaf-1", ToNode: "edge-t", CapacityGbps: 60},
				{FromNode: "leaf-2", ToNode: "edge-t", CapacityGbps: 60},
			}, // min-cut = 34 Gbps << 115 Gbps target (severe choke)
		}
	default:
		return MKMFlowSpec{
			TopologyName:     name,
			Preset:           "mkm_potential_fabric_optimal",
			SourceNode:       "core-s",
			SinkNode:         "edge-t",
			MinCutTargetGbps: 115,
			Arcs: []DirectedArc{
				{FromNode: "core-s", ToNode: "spine-a", CapacityGbps: 80},
				{FromNode: "core-s", ToNode: "spine-b", CapacityGbps: 80},
				{FromNode: "spine-a", ToNode: "spine-b", CapacityGbps: 25},
				{FromNode: "spine-a", ToNode: "leaf-1", CapacityGbps: 75},
				{FromNode: "spine-b", ToNode: "leaf-2", CapacityGbps: 75},
				{FromNode: "leaf-1", ToNode: "leaf-2", CapacityGbps: 20},
				{FromNode: "leaf-1", ToNode: "edge-t", CapacityGbps: 72},
				{FromNode: "leaf-2", ToNode: "edge-t", CapacityGbps: 72},
			}, // min-cut = 144 Gbps >= 115 Gbps target (PASS)
		}
	}
}

// CertifyMKMFlow executes Malhotra-Kumar-Maheshwari (1978) O(V^3) reference-potential max-flow/min-cut.
func CertifyMKMFlow(spec MKMFlowSpec) (*MKMFlowReport, error) {
	srcName := strings.TrimSpace(spec.SourceNode)
	snkName := strings.TrimSpace(spec.SinkNode)
	if srcName == "" || snkName == "" || srcName == snkName || len(spec.Arcs) == 0 {
		return nil, errors.New("mkmflow: distinct source/sink and at least one arc required")
	}

	nodeSet := map[string]struct{}{srcName: {}, snkName: {}}
	for _, a := range spec.Arcs {
		if a.CapacityGbps < 0 || strings.TrimSpace(a.FromNode) == "" || strings.TrimSpace(a.ToNode) == "" {
			return nil, errors.New("mkmflow: invalid arc")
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
		u, ei int // adj[u][ei] -> v
		v     int
	}

	var totalFlow int64
	phases := 0
	pivots := 0
	prunings := 0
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

		// Build acyclic shortest-path level DAG restricted to vertices with 0 <= dist[v] <= dist[t]
		alive := make([]bool, n)
		for v := 0; v < n; v++ {
			if dist[v] >= 0 && dist[v] <= tDist && (v == t || dist[v] < tDist) {
				alive[v] = true
			}
		}
		outDAG := make([][]dagArc, n)
		inDAG := make([][]dagArc, n)
		inCap := make([]int64, n)
		outCap := make([]int64, n)

		for u := 0; u < n; u++ {
			if !alive[u] || u == t {
				continue
			}
			for ei, e := range adj[u] {
				rem := e.cap - e.flow
				if rem > 0 && alive[e.to] && dist[e.to] == dist[u]+1 {
					da := dagArc{u: u, ei: ei, v: e.to}
					outDAG[u] = append(outDAG[u], da)
					inDAG[e.to] = append(inDAG[e.to], da)
					outCap[u] += rem
					inCap[e.to] += rem
				}
			}
		}

		potential := func(v int) int64 {
			if v == s {
				return outCap[s]
			}
			if v == t {
				return inCap[t]
			}
			if inCap[v] < outCap[v] {
				return inCap[v]
			}
			return outCap[v]
		}

		outPtr := make([]int, n)
		inPtr := make([]int, n)

		pruneZero := func() {
			var pq []int
			for v := 0; v < n; v++ {
				if alive[v] && potential(v) == 0 {
					alive[v] = false
					pq = append(pq, v)
				}
			}
			for len(pq) > 0 {
				v := pq[0]
				pq = pq[1:]
				prunings++
				for _, da := range outDAG[v] {
					if alive[da.v] {
						rem := adj[da.u][da.ei].cap - adj[da.u][da.ei].flow
						if rem > 0 {
							inCap[da.v] -= rem
							if potential(da.v) == 0 {
								alive[da.v] = false
								pq = append(pq, da.v)
							}
						}
					}
				}
				for _, da := range inDAG[v] {
					if alive[da.u] {
						rem := adj[da.u][da.ei].cap - adj[da.u][da.ei].flow
						if rem > 0 {
							outCap[da.u] -= rem
							if potential(da.u) == 0 {
								alive[da.u] = false
								pq = append(pq, da.u)
							}
						}
					}
				}
			}
		}

		// Group vertices by BFS distance level for topological forward/backward sweeps
		byLevel := make([][]int, tDist+1)
		for v := 0; v < n; v++ {
			if alive[v] {
				byLevel[dist[v]] = append(byLevel[dist[v]], v)
			}
		}

		for {
			pruneZero()
			if !alive[s] || !alive[t] {
				break
			}
			ref := -1
			var bestRho int64 = math.MaxInt64
			for v := 0; v < n; v++ {
				if !alive[v] {
					continue
				}
				rho := potential(v)
				if rho > 0 && rho < bestRho {
					bestRho = rho
					ref = v
				}
			}
			if ref < 0 || bestRho <= 0 || bestRho == math.MaxInt64 {
				break
			}
			pivots++
			g := bestRho

			// 1. Forward push of g units from ref -> t across levels dist[ref] .. tDist-1
			fwdReq := make([]int64, n)
			fwdReq[ref] = g
			for lv := dist[ref]; lv < tDist; lv++ {
				for _, u := range byLevel[lv] {
					if !alive[u] || fwdReq[u] == 0 {
						continue
					}
					for fwdReq[u] > 0 && outPtr[u] < len(outDAG[u]) {
						da := outDAG[u][outPtr[u]]
						if !alive[da.v] {
							outPtr[u]++
							continue
						}
						rem := adj[da.u][da.ei].cap - adj[da.u][da.ei].flow
						if rem <= 0 {
							outPtr[u]++
							continue
						}
						send := fwdReq[u]
						if rem < send {
							send = rem
						}
						revIdx := adj[da.u][da.ei].rev
						adj[da.u][da.ei].flow += send
						adj[da.v][revIdx].flow -= send
						outCap[da.u] -= send
						inCap[da.v] -= send
						fwdReq[u] -= send
						fwdReq[da.v] += send
						if send == rem {
							outPtr[u]++
						}
					}
				}
			}

			// 2. Backward pull of g units from s <- ref across levels dist[ref] .. 1
			bwdReq := make([]int64, n)
			bwdReq[ref] = g
			for lv := dist[ref]; lv > 0; lv-- {
				for _, v := range byLevel[lv] {
					if !alive[v] || bwdReq[v] == 0 {
						continue
					}
					for bwdReq[v] > 0 && inPtr[v] < len(inDAG[v]) {
						da := inDAG[v][inPtr[v]]
						if !alive[da.u] {
							inPtr[v]++
							continue
						}
						rem := adj[da.u][da.ei].cap - adj[da.u][da.ei].flow
						if rem <= 0 {
							inPtr[v]++
							continue
						}
						pull := bwdReq[v]
						if rem < pull {
							pull = rem
						}
						revIdx := adj[da.u][da.ei].rev
						adj[da.u][da.ei].flow += pull
						adj[da.v][revIdx].flow -= pull
						outCap[da.u] -= pull
						inCap[da.v] -= pull
						bwdReq[v] -= pull
						bwdReq[da.u] += pull
						if pull == rem {
							inPtr[v]++
						}
					}
				}
			}

			totalFlow += g
		}
	}

	// Extract certified minimum (S, T) cut from final residual reachability dist[v] >= 0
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
	phaseBoundOK := phases <= n-1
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
		riskPct = math.Round((float64(target)/float64(minCut))*500) / 10 // <= 50% healthy risk load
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
	diag := fmt.Sprintf("MKM (550th Milestone) O(V^3) reference-potential certified min-cut=%d Gbps >= %d Gbps (%d phases, %d pivots).",
		minCut, target, phases, pivots)

	if !phaseBoundOK || !dualityOK || !conservationOK || !ekMatchOK || minCut*2 < target {
		verdict = "BLOCK_MKMFLOW_CHOKE_CUT"
		gate = false
		assurance = 24
		diag = fmt.Sprintf("MKM certified min-cut %d Gbps severely below %d Gbps SLO target.", minCut, target)
	} else if minCut < target {
		verdict = "WARN_MKMFLOW_CUT_MARGIN"
		gate = false
		assurance = 67
		diag = fmt.Sprintf("MKM certified min-cut %d Gbps within warning margin below %d Gbps target.", minCut, target)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"mkmflow:550:%s:%s:%d:%d:%d:%d:%s",
		spec.TopologyName, spec.Preset, n, len(rawArcs), minCut, pivots, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &MKMFlowReport{
		ProofID:                   "mkm_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		IsMilestone550:            true,
		TopologyName:              spec.TopologyName,
		Preset:                    spec.Preset,
		SourceNode:                srcName,
		SinkNode:                  snkName,
		VerticesCount:             n,
		DirectedEdgesCount:        len(rawArcs),
		LevelDAGPhasesCount:       phases,
		ReferencePivotsCount:      pivots,
		ZeroPotentialPrunings:     prunings,
		MKMMaxFlowGbps:            totalFlow,
		CertifiedMinCutGbps:       minCut,
		EdmondsKarpOracleFlowGbps: ekFlow,
		MinCutTargetGbps:          target,
		PartitionSourceSideS:      sideS,
		PartitionSinkSideT:        sideT,
		SaturatedCrossingArcs:     crossing,
		RiskUtilizationPct:        riskPct,
		ClampedRiskRingPct:        ringPct,
		CubicPhaseBoundOK:         phaseBoundOK,
		MaxFlowEqualsMinCutOK:     dualityOK,
		FlowConservationValidOK:   conservationOK,
		EdmondsKarpExactMatchOK:   ekMatchOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GateMKMFlowSafe:           gate,
		ProofDigestSHA256:         digest,
	}, nil
}
