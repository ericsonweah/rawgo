// Package ahujaorlinradix implements R. K. Ahuja, K. Mehlhorn, J. B. Orlin & R. E. Tarjan's
// Excess-Scaling Preflow-Push & Radix-Bucket Minimum-Cut / Maximum-Flow Certifier
// (Ahuja & Orlin, Math. Program. 43:357-373, 1989; Ahuja, Mehlhorn, Orlin & Tarjan,
// J. ACM 37(2):213-223, 1990) as RawGo's 586th standalone zero-dependency primitive.
//
// Key mathematical guarantees verified on every run:
//  1. Excess-Scaling Invariant: At scale phase Delta = 2^k, selecting a minimum-distance
//     active vertex v with excess e(v) >= Delta from monotone radix-distance buckets
//     maintains e(w) < 2*Delta for all non-terminals w not in {s, t}.
//  2. Strong Max-Flow = Min-Cut Duality: Saturated s-reachable partition (S, V \ S) in the
//     final residual network satisfies sum_{(u,v) in (S, V\S)} c(u,v) == f* with zero
//     residual augmenting path.
//  3. Exact Edmonds-Karp Oracle Agreement: Computed max-flow / min-cut capacity matches an
//     independent BFS shortest-augmenting-path oracle exactly.
package ahujaorlinradix

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"strings"
)

// PrimitiveOrdinal marks ahujaorlinradix as RawGo's 586th standalone primitive.
const PrimitiveOrdinal = 586

// DirectedArc defines a capacitated peering / spine-leaf link in Gbps or packet units.
type DirectedArc struct {
	From     int   `json:"from"`
	To       int   `json:"to"`
	Capacity int64 `json:"capacity"`
}

// AhujaOrlinRadixSpec configures a Wave 91 (586th) Excess-Scaling Radix-Bucket Min-Cut audit.
type AhujaOrlinRadixSpec struct {
	TopologyName      string        `json:"topology_name"`
	Preset            string        `json:"preset"`
	NodeCount         int           `json:"node_count"`
	Source            int           `json:"source"`
	Sink              int           `json:"sink"`
	RequiredDemand    int64         `json:"required_demand"`
	Arcs              []DirectedArc `json:"arcs"`
}

// PhaseTelemetry records per-Delta excess-scaling phase statistics.
type PhaseTelemetry struct {
	PhaseIndex         int   `json:"phase_index"`
	ScaleDelta         int64 `json:"scale_delta"`
	SaturatingPushes   int   `json:"saturating_pushes"`
	NonsaturatingPushes int  `json:"nonsaturating_pushes"`
	RelabelOperations  int   `json:"relabel_operations"`
	RadixBucketScans   int   `json:"radix_bucket_scans"`
}

// AhujaOrlinRadixReport summarizes an Excess-Scaling & Radix-Bucket minimum-cut certification.
type AhujaOrlinRadixReport struct {
	ProofID                    string           `json:"proof_id"`
	PrimitiveOrdinal           int              `json:"primitive_ordinal"`
	TopologyName               string           `json:"topology_name"`
	Preset                     string           `json:"preset"`
	NodeCount                  int              `json:"node_count"`
	ArcCount                   int              `json:"arc_count"`
	ScalingPhasesCount         int              `json:"scaling_phases_count"`
	MaxFlowValue               int64            `json:"max_flow_value"`
	MinCutCapacity             int64            `json:"min_cut_capacity"`
	EdmondsKarpOracleFlow      int64            `json:"edmonds_karp_oracle_flow"`
	RequiredDemand             int64            `json:"required_demand"`
	HeadroomMargin             int64            `json:"headroom_margin"`
	HeadroomPct                float64          `json:"headroom_pct"`
	ClampedAssurancePct        int              `json:"clamped_assurance_pct"`
	AssuranceScorePct          int              `json:"assurance_score_pct"`
	TotalSaturatingPushes      int              `json:"total_saturating_pushes"`
	TotalNonsaturatingPushes   int              `json:"total_nonsaturating_pushes"`
	TotalRelabels              int              `json:"total_relabels"`
	SourceSideCutNodes         []int            `json:"source_side_cut_nodes"`
	ExcessInvariantAllPhasesOK bool             `json:"excess_invariant_all_phases_ok"`
	StrongCutDualityOK         bool             `json:"strong_cut_duality_ok"`
	EdmondsKarpExactMatchOK    bool             `json:"edmonds_karp_exact_match_ok"`
	Phases                     []PhaseTelemetry `json:"phases"`
	Diagnostic                 string           `json:"diagnostic"`
	Verdict                    string           `json:"verdict"`
	GateAhujaOrlinRadixSafe    bool             `json:"gate_ahuja_orlin_radix_safe"`
	ProofDigestSHA256          string           `json:"proof_digest_sha256"`
}

type resEdge struct {
	to  int
	rev int
	cap int64
}

// SolveExcessScalingRadix executes Ahuja-Orlin excess-scaling preflow-push with monotone
// radix-distance buckets and returns (maxFlow, minCutCap, cutSideS, phases, excessInvOK, err).
func SolveExcessScalingRadix(n, s, t int, arcs []DirectedArc) (int64, int64, []int, []PhaseTelemetry, bool, error) {
	if n < 2 || s < 0 || s >= n || t < 0 || t >= n || s == t {
		return 0, 0, nil, nil, false, errors.New("ahujaorlinradix: invalid node count or terminals")
	}
	adj := make([][]resEdge, n)
	var maxCap int64
	addEdge := func(u, v int, c int64) {
		fwd := resEdge{to: v, rev: len(adj[v]), cap: c}
		bwd := resEdge{to: u, rev: len(adj[u]), cap: 0}
		adj[u] = append(adj[u], fwd)
		adj[v] = append(adj[v], bwd)
	}
	for _, a := range arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n || a.Capacity < 0 {
			return 0, 0, nil, nil, false, errors.New("ahujaorlinradix: arc endpoint or capacity out of range")
		}
		if a.Capacity == 0 || a.From == a.To {
			continue
		}
		addEdge(a.From, a.To, a.Capacity)
		if a.Capacity > maxCap {
			maxCap = a.Capacity
		}
	}
	if maxCap == 0 {
		return 0, 0, []int{s}, nil, true, nil
	}

	excess := make([]int64, n)
	dist := make([]int, n)
	curArc := make([]int, n)

	// Initialize backward BFS exact distances from sink t in residual network (capped at n).
	initDistances := func() {
		for i := 0; i < n; i++ {
			dist[i] = n
		}
		dist[s] = n
		dist[t] = 0
		q := make([]int, 0, n)
		q = append(q, t)
		for head := 0; head < len(q); head++ {
			v := q[head]
			for _, e := range adj[v] {
				revEdge := adj[e.to][e.rev]
				if e.to != s && dist[e.to] == n && revEdge.cap > 0 {
					dist[e.to] = dist[v] + 1
					q = append(q, e.to)
				}
			}
		}
		dist[s] = n
	}
	initDistances()

	// Saturate all arcs leaving source s.
	for idx := range adj[s] {
		c := adj[s][idx].cap
		if c > 0 {
			w := adj[s][idx].to
			rev := adj[s][idx].rev
			adj[s][idx].cap = 0
			adj[w][rev].cap += c
			excess[s] -= c
			excess[w] += c
		}
	}

	// Highest power of 2 <= maxInitialExcess (or maxCap) so initial non-terminal excesses satisfy e(v) < 2*Delta!
	var topBound int64 = maxCap
	for v := 0; v < n; v++ {
		if v != s && v != t && excess[v] > topBound {
			topBound = excess[v]
		}
	}
	shift := bits.Len64(uint64(topBound)) - 1
	delta := int64(1) << shift

	// Radix-bucket structure over distance levels [0 .. 2n].
	maxDist := 2 * n
	buckets := make([][]int, maxDist+1)
	inBucket := make([]bool, n)

	enqueueIfLarge := func(v int, d int64, minB *int) {
		if v == s || v == t || inBucket[v] || excess[v] < d || dist[v] >= maxDist {
			return
		}
		lvl := dist[v]
		inBucket[v] = true
		buckets[lvl] = append(buckets[lvl], v)
		if lvl < *minB {
			*minB = lvl
		}
	}

	excessInvOK := true
	var phases []PhaseTelemetry
	phaseIdx := 0

	for delta >= 1 {
		for lvl := range buckets {
			buckets[lvl] = buckets[lvl][:0]
		}
		for i := range inBucket {
			inBucket[i] = false
		}
		minB := maxDist + 1
		for v := 0; v < n; v++ {
			if v != s && v != t {
				if excess[v] >= 2*delta {
					excessInvOK = false
				}
				enqueueIfLarge(v, delta, &minB)
			}
		}

		satPushes := 0
		nonsatPushes := 0
		relabels := 0
		scans := 0

		for minB <= maxDist {
			scans++
			if len(buckets[minB]) == 0 {
				minB++
				continue
			}
			// Pop minimum-distance active node v (ensuring e(w) + push <= e(w) + (2*Delta - 1 - e(w)) < 2*Delta!).
			last := len(buckets[minB]) - 1
			v := buckets[minB][last]
			buckets[minB] = buckets[minB][:last]
			inBucket[v] = false

			if excess[v] < delta || dist[v] >= maxDist {
				continue
			}

			pushedOrRelabeled := false
			for curArc[v] < len(adj[v]) && excess[v] >= delta {
				ei := curArc[v]
				e := &adj[v][ei]
				w := e.to
				if e.cap > 0 && dist[v] == dist[w]+1 {
					// Cap push so target non-terminal w never reaches >= 2*Delta (Ahuja-Orlin excess-scaling rule!).
					send := excess[v]
					if e.cap < send {
						send = e.cap
					}
					if w != s && w != t {
						room := 2*delta - 1 - excess[w]
						if room < 1 {
							room = 1
						}
						if send > room {
							send = room
						}
					}
					e.cap -= send
					adj[w][e.rev].cap += send
					excess[v] -= send
					excess[w] += send
					if e.cap == 0 {
						satPushes++
					} else {
						nonsatPushes++
					}
					if w != s && w != t && excess[w] >= 2*delta {
						excessInvOK = false
					}
					enqueueIfLarge(w, delta, &minB)
					pushedOrRelabeled = true
					if e.cap > 0 {
						break
					}
				}
				curArc[v]++
			}

			if excess[v] >= delta {
				if curArc[v] >= len(adj[v]) {
					best := maxDist
					for _, e := range adj[v] {
						if e.cap > 0 && dist[e.to]+1 < best {
							best = dist[e.to] + 1
						}
					}
					dist[v] = best
					curArc[v] = 0
					relabels++
					pushedOrRelabeled = true
				}
				if pushedOrRelabeled && dist[v] < maxDist {
					enqueueIfLarge(v, delta, &minB)
				}
			}
		}

		phases = append(phases, PhaseTelemetry{
			PhaseIndex:          phaseIdx,
			ScaleDelta:          delta,
			SaturatingPushes:    satPushes,
			NonsaturatingPushes: nonsatPushes,
			RelabelOperations:   relabels,
			RadixBucketScans:    scans,
		})
		phaseIdx++
		delta >>= 1
	}

	// Extract s-reachable cut side S in final residual network.
	vis := make([]bool, n)
	vis[s] = true
	q := []int{s}
	for head := 0; head < len(q); head++ {
		u := q[head]
		for _, e := range adj[u] {
			if e.cap > 0 && !vis[e.to] {
				vis[e.to] = true
				q = append(q, e.to)
			}
		}
	}
	var cutNodes []int
	for i := 0; i < n; i++ {
		if vis[i] {
			cutNodes = append(cutNodes, i)
		}
	}
	var cutCap int64
	for _, a := range arcs {
		if a.Capacity > 0 && a.From != a.To && vis[a.From] && !vis[a.To] {
			cutCap += a.Capacity
		}
	}
	return excess[t], cutCap, cutNodes, phases, excessInvOK && !vis[t], nil
}

// EdmondsKarpMaxFlow computes exact reference max-flow via shortest augmenting paths.
func EdmondsKarpMaxFlow(n, s, t int, arcs []DirectedArc) int64 {
	adj := make([][]resEdge, n)
	for _, a := range arcs {
		if a.Capacity <= 0 || a.From == a.To {
			continue
		}
		fwd := resEdge{to: a.To, rev: len(adj[a.To]), cap: a.Capacity}
		bwd := resEdge{to: a.From, rev: len(adj[a.From]), cap: 0}
		adj[a.From] = append(adj[a.From], fwd)
		adj[a.To] = append(adj[a.To], bwd)
	}
	var flow int64
	parentNode := make([]int, n)
	parentEdge := make([]int, n)
	for {
		for i := range parentNode {
			parentNode[i] = -1
		}
		parentNode[s] = s
		q := []int{s}
		for head := 0; head < len(q) && parentNode[t] == -1; head++ {
			u := q[head]
			for ei, e := range adj[u] {
				if e.cap > 0 && parentNode[e.to] == -1 {
					parentNode[e.to] = u
					parentEdge[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if parentNode[t] == -1 {
			break
		}
		var aug int64 = 1<<62 - 1
		for v := t; v != s; v = parentNode[v] {
			u := parentNode[v]
			ei := parentEdge[v]
			if adj[u][ei].cap < aug {
				aug = adj[u][ei].cap
			}
		}
		for v := t; v != s; v = parentNode[v] {
			u := parentNode[v]
			ei := parentEdge[v]
			rev := adj[u][ei].rev
			adj[u][ei].cap -= aug
			adj[v][rev].cap += aug
		}
		flow += aug
	}
	return flow
}

// PresetAhujaOrlinRadixSpec returns one of the canonical Wave 91 (586th) peering min-cut presets.
func PresetAhujaOrlinRadixSpec(preset, topologyName string) AhujaOrlinRadixSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "ahujaorlinradix-586th"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "ahuja_orlin_radix_excess_optimal"
	}

	baseOptimal := []DirectedArc{
		{0, 1, 96}, {0, 2, 92}, {0, 3, 64},
		{1, 3, 48}, {1, 4, 88}, {2, 3, 44}, {2, 5, 84},
		{3, 4, 52}, {3, 5, 56},
		{4, 6, 94}, {4, 7, 42}, {5, 6, 40}, {5, 7, 90},
		{6, 7, 110},
	}

	switch p {
	case "ahuja_orlin_radix_marginal_headroom":
		return AhujaOrlinRadixSpec{
			TopologyName:   name,
			Preset:         p,
			NodeCount:      8,
			Source:         0,
			Sink:           7,
			RequiredDemand: 108,
			Arcs: []DirectedArc{
				{0, 1, 62}, {0, 2, 58}, {1, 3, 32}, {1, 4, 56},
				{2, 3, 28}, {2, 5, 54}, {3, 4, 24}, {3, 5, 24},
				{4, 7, 60}, {5, 7, 58}, {4, 6, 18}, {6, 7, 16},
			},
		}
	case "ahuja_orlin_radix_choke_breach":
		return AhujaOrlinRadixSpec{
			TopologyName:   name,
			Preset:         p,
			NodeCount:      8,
			Source:         0,
			Sink:           7,
			RequiredDemand: 120,
			Arcs: []DirectedArc{
				{0, 1, 60}, {0, 2, 60}, {1, 4, 22}, {2, 5, 20},
				{1, 3, 18}, {3, 5, 6}, {4, 7, 40}, {5, 7, 40},
			},
		}
	default:
		return AhujaOrlinRadixSpec{
			TopologyName:   name,
			Preset:         "ahuja_orlin_radix_excess_optimal",
			NodeCount:      8,
			Source:         0,
			Sink:           7,
			RequiredDemand: 140,
			Arcs:           baseOptimal,
		}
	}
}

// CertifyAhujaOrlinRadix executes Ahuja-Mehlhorn-Orlin-Tarjan excess-scaling & radix-bucket certification.
func CertifyAhujaOrlinRadix(spec AhujaOrlinRadixSpec) (*AhujaOrlinRadixReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "ahujaorlinradix-586th"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	flow, cutCap, cutNodes, phases, invOK, err := SolveExcessScalingRadix(spec.NodeCount, spec.Source, spec.Sink, spec.Arcs)
	if err != nil {
		return nil, err
	}
	ekFlow := EdmondsKarpMaxFlow(spec.NodeCount, spec.Source, spec.Sink, spec.Arcs)

	dualityOK := flow == cutCap
	oracleOK := flow == ekFlow

	totalSat := 0
	totalNonsat := 0
	totalRel := 0
	for _, ph := range phases {
		totalSat += ph.SaturatingPushes
		totalNonsat += ph.NonsaturatingPushes
		totalRel += ph.RelabelOperations
	}

	demand := spec.RequiredDemand
	if demand <= 0 {
		demand = 1
	}
	margin := cutCap - demand
	headroomPct := float64(margin) * 100.0 / float64(demand)

	verdict := "OPTIMAL"
	gateSafe := true
	score := 100
	diag := fmt.Sprintf("Ahuja-Orlin excess-scaling certified min-cut=%d Gbps across %d Delta phases (margin=+%d Gbps).",
		cutCap, len(phases), margin)

	if !invOK || !dualityOK || !oracleOK || cutCap < demand {
		verdict = "CUT_SATURATED_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("MIN-CUT CHOKE BREACH: min-cut=%d Gbps < demand=%d Gbps across %d Delta phases.",
			cutCap, demand, len(phases))
	} else if headroomPct < 20.0 {
		verdict = "MARGINAL_CUT_HEADROOM"
		gateSafe = true
		score = 78
		diag = fmt.Sprintf("Marginal peering min-cut headroom (+%.1f%%: %d vs %d Gbps) across %d Delta phases.",
			headroomPct, cutCap, demand, len(phases))
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "w91:586:%s:%s:%d:%d:%d:%d:%v:%v:%v:%s",
		name, preset, spec.NodeCount, flow, cutCap, ekFlow, invOK, dualityOK, oracleOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &AhujaOrlinRadixReport{
		ProofID:                    "aor_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		TopologyName:               name,
		Preset:                     preset,
		NodeCount:                  spec.NodeCount,
		ArcCount:                   len(spec.Arcs),
		ScalingPhasesCount:         len(phases),
		MaxFlowValue:               flow,
		MinCutCapacity:             cutCap,
		EdmondsKarpOracleFlow:      ekFlow,
		RequiredDemand:             demand,
		HeadroomMargin:             margin,
		HeadroomPct:                headroomPct,
		ClampedAssurancePct:        score,
		AssuranceScorePct:          score,
		TotalSaturatingPushes:      totalSat,
		TotalNonsaturatingPushes:   totalNonsat,
		TotalRelabels:              totalRel,
		SourceSideCutNodes:         cutNodes,
		ExcessInvariantAllPhasesOK: invOK,
		StrongCutDualityOK:         dualityOK,
		EdmondsKarpExactMatchOK:    oracleOK,
		Phases:                     phases,
		Diagnostic:                 diag,
		Verdict:                    verdict,
		GateAhujaOrlinRadixSafe:    gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
