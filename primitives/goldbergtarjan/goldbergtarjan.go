// Package goldbergtarjan implements Andrew V. Goldberg & Robert E. Tarjan's (1988)
// highest-label Push-Relabel maximum s-t flow algorithm ("A New Approach to the
// Maximum-Flow Problem", Journal of the ACM 35(4):921-940) enhanced with gap
// relabeling and periodic reverse-BFS global relabeling, cross-certified against
// an independent Edmonds-Karp oracle with zero external dependencies.
package goldbergtarjan

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// PrimitiveOrdinal marks goldbergtarjan as RawGo's 510th standalone primitive.
const PrimitiveOrdinal = 510

// ErrInvalidGoldbergTarjanSpec indicates an invalid flow network specification.
var ErrInvalidGoldbergTarjanSpec = errors.New("goldbergtarjan: invalid network specification")

// GoldbergTarjanArc defines a directed or bidirectional capacitated backbone arc.
type GoldbergTarjanArc struct {
	From          string `json:"from"`
	To            string `json:"to"`
	Capacity      int    `json:"capacity"`
	Bidirectional bool   `json:"bidirectional"`
}

// GoldbergTarjanSpec configures a Goldberg-Tarjan (1988) highest-label Push-Relabel certification run.
type GoldbergTarjanSpec struct {
	TopologyName   string              `json:"topology_name"`
	Preset         string              `json:"preset"`
	SourceNode     string              `json:"source_node"`
	SinkNode       string              `json:"sink_node"`
	TargetFlowGbps int                 `json:"target_flow_gbps"`
	Nodes          []string            `json:"nodes"`
	Arcs           []GoldbergTarjanArc `json:"arcs"`
}

// GoldbergTarjanCutArcAudit records one saturated forward arc crossing the certified min-cut (S, T).
type GoldbergTarjanCutArcAudit struct {
	FromNode    string `json:"from_node"`
	ToNode      string `json:"to_node"`
	Capacity    int    `json:"capacity"`
	FlowSent    int    `json:"flow_sent"`
	SaturatedOK bool   `json:"saturated_ok"`
}

// GoldbergTarjanReport summarizes Goldberg-Tarjan (1988) highest-label Push-Relabel certification.
type GoldbergTarjanReport struct {
	ProofID                       string                      `json:"proof_id"`
	PrimitiveOrdinal              int                         `json:"primitive_ordinal"`
	TopologyName                  string                      `json:"topology_name"`
	Preset                        string                      `json:"preset"`
	SourceNode                    string                      `json:"source_node"`
	SinkNode                      string                      `json:"sink_node"`
	VerticesCount                 int                         `json:"vertices_count"`
	DirectedArcsCount             int                         `json:"directed_arcs_count"`
	SaturatingPushesCount         int                         `json:"saturating_pushes_count"`
	NonsaturatingPushesCount      int                         `json:"nonsaturating_pushes_count"`
	RelabelOperationsCount        int                         `json:"relabel_operations_count"`
	GapPrunedVerticesCount        int                         `json:"gap_pruned_vertices_count"`
	GlobalRelabelSweepsCount      int                         `json:"global_relabel_sweeps_count"`
	TargetFlowGbps                int                         `json:"target_flow_gbps"`
	MaxFlowValueGbps              int                         `json:"max_flow_value_gbps"`
	MinCutCapacityGbps            int                         `json:"min_cut_capacity_gbps"`
	EdmondsKarpOracleFlowGbps     int                         `json:"edmonds_karp_oracle_flow_gbps"`
	SourceSideVertices            []string                    `json:"source_side_vertices"`
	SinkSideVertices              []string                    `json:"sink_side_vertices"`
	RiskUtilizationPct            float64                     `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int                         `json:"clamped_risk_ring_pct"`
	FlowConservationExactOK       bool                        `json:"flow_conservation_exact_ok"`
	MaxFlowMinCutStrongDualityOK  bool                        `json:"max_flow_min_cut_strong_duality_ok"`
	EdmondsKarpOracleExactOK      bool                        `json:"edmonds_karp_oracle_exact_ok"`
	AssuranceScorePct             int                         `json:"assurance_score_pct"`
	Diagnostic                    string                      `json:"diagnostic"`
	SaturatedCutArcs              []GoldbergTarjanCutArcAudit `json:"saturated_cut_arcs"`
	Verdict                       string                      `json:"verdict"`
	GateGoldbergTarjanSafe        bool                        `json:"gate_goldbergtarjan_safe"`
	ProofDigestSHA256             string                      `json:"proof_digest_sha256"`
}

// HLPPMetrics captures internal push/relabel/gap telemetry from Highest-Label Push-Relabel.
type HLPPMetrics struct {
	MaxFlow             int
	Residual            []int
	SourceCut           []bool
	SaturatingPushes    int
	NonsaturatingPushes int
	Relabels            int
	GapPruned           int
	GlobalRelabels      int
}

// SolveHighestLabelPushRelabel executes Goldberg-Tarjan's Two-Phase Highest-Label Push-Relabel
// with gap relabeling (Phase I) and excess drain back to s (Phase II), returning an exact feasible flow.
func SolveHighestLabelPushRelabel(n int, capMat []int, s, t int) HLPPMetrics {
	res := slices.Clone(capMat)
	excess := make([]int, n)
	height := make([]int, n)
	curArc := make([]int, n)
	inQueue := make([]bool, n)

	maxB := 2*n + 2
	buckets := make([][]int, maxB)
	count := make([]int, maxB)
	highest := -1

	var m HLPPMetrics

	enqueue := func(u int) {
		if u == s || u == t || excess[u] <= 0 || inQueue[u] {
			return
		}
		hu := height[u]
		if hu >= maxB {
			return
		}
		inQueue[u] = true
		buckets[hu] = append(buckets[hu], u)
		if hu > highest {
			highest = hu
		}
	}

	// Periodic reverse BFS from sink t (Phase I exact distance labels <= n)
	globalRelabel := func() {
		m.GlobalRelabels++
		for i := range buckets {
			buckets[i] = buckets[i][:0]
		}
		for i := range count {
			count[i] = 0
		}
		for i := 0; i < n; i++ {
			inQueue[i] = false
			curArc[i] = 0
			if i != s && i != t {
				height[i] = n
			}
		}
		height[s] = n
		height[t] = 0

		vis := make([]bool, n)
		vis[t] = true
		vis[s] = true
		q := []int{t}
		for len(q) > 0 {
			v := q[0]
			q = q[1:]
			for u := 0; u < n; u++ {
				if !vis[u] && res[u*n+v] > 0 {
					vis[u] = true
					height[u] = height[v] + 1
					q = append(q, u)
				}
			}
		}
		highest = -1
		for i := 0; i < n; i++ {
			count[height[i]]++
			if i != s && i != t && excess[i] > 0 && height[i] < n {
				enqueue(i)
			}
		}
	}

	// Saturate all outgoing arcs from source s
	height[s] = n
	for v := 0; v < n; v++ {
		c := res[s*n+v]
		if v != s && c > 0 {
			res[s*n+v] -= c
			res[v*n+s] += c
			excess[v] += c
			excess[s] -= c
			m.SaturatingPushes++
		}
	}
	globalRelabel()

	push := func(u, v int, phaseOne bool) {
		send := min(excess[u], res[u*n+v])
		if send <= 0 {
			return
		}
		if send == res[u*n+v] {
			m.SaturatingPushes++
		} else {
			m.NonsaturatingPushes++
		}
		res[u*n+v] -= send
		res[v*n+u] += send
		excess[u] -= send
		excess[v] += send
		if !phaseOne || height[v] < n {
			enqueue(v)
		}
	}

	workSinceGlobal := 0

	// Phase I: Route maximum possible preflow into sink t (active vertices with height[u] < n)
	for highest >= 0 {
		if len(buckets[highest]) == 0 {
			highest--
			continue
		}
		u := buckets[highest][len(buckets[highest])-1]
		buckets[highest] = buckets[highest][:len(buckets[highest])-1]
		inQueue[u] = false

		if excess[u] <= 0 || height[u] >= n {
			continue
		}

		for excess[u] > 0 && height[u] < n {
			if curArc[u] < n {
				v := curArc[u]
				if res[u*n+v] > 0 && height[u] == height[v]+1 {
					push(u, v, true)
					if excess[u] == 0 {
						break
					}
				}
				curArc[u]++
			} else {
				// Relabel u with gap heuristic
				oldH := height[u]
				minH := maxB
				for v := 0; v < n; v++ {
					if res[u*n+v] > 0 && height[v]+1 < minH {
						minH = height[v] + 1
					}
				}
				m.Relabels++
				workSinceGlobal++
				count[oldH]--
				if oldH > 0 && oldH < n && count[oldH] == 0 {
					// Gap at oldH: lift every vertex with oldH < h[w] < n directly to n!
					for w := 0; w < n; w++ {
						if w != s && w != t && height[w] > oldH && height[w] < n {
							count[height[w]]--
							height[w] = n
							count[n]++
							m.GapPruned++
						}
					}
					minH = max(minH, n)
				}
				height[u] = min(minH, maxB-1)
				count[height[u]]++
				curArc[u] = 0
			}
		}

		if excess[u] > 0 && height[u] < n {
			enqueue(u)
		}
		if workSinceGlobal >= 4*n {
			workSinceGlobal = 0
			globalRelabel()
		}
	}

	// Phase II: Drain remaining preflow excess (height[u] >= n) back to source s so excess[v] == 0 for all v != s, t!
	highest = -1
	for i := range buckets {
		buckets[i] = buckets[i][:0]
	}
	for i := 0; i < n; i++ {
		inQueue[i] = false
		curArc[i] = 0
		if i != s && i != t && excess[i] > 0 {
			// Ensure u is at least n so it only pushes back toward s (height[s] == n)
			if height[i] < n {
				height[i] = n
			}
			enqueue(i)
		}
	}

	for highest >= 0 {
		if len(buckets[highest]) == 0 {
			highest--
			continue
		}
		u := buckets[highest][len(buckets[highest])-1]
		buckets[highest] = buckets[highest][:len(buckets[highest])-1]
		inQueue[u] = false
		if excess[u] <= 0 {
			continue
		}
		for excess[u] > 0 {
			if curArc[u] < n {
				v := curArc[u]
				if res[u*n+v] > 0 && height[u] == height[v]+1 {
					push(u, v, false)
					if excess[u] == 0 {
						break
					}
				}
				curArc[u]++
			} else {
				minH := maxB - 1
				for v := 0; v < n; v++ {
					if res[u*n+v] > 0 && height[v]+1 < minH {
						minH = height[v] + 1
					}
				}
				m.Relabels++
				height[u] = minH
				curArc[u] = 0
			}
		}
	}

	inS := make([]bool, n)
	inS[s] = true
	q := []int{s}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for v := 0; v < n; v++ {
			if !inS[v] && res[u*n+v] > 0 {
				inS[v] = true
				q = append(q, v)
			}
		}
	}

	m.MaxFlow = excess[t]
	m.Residual = res
	m.SourceCut = inS
	return m
}

func edmondsKarpOracle(n int, capMat []int, s, t int) int {
	res := slices.Clone(capMat)
	parent := make([]int, n)
	flow := 0
	for {
		for i := range parent {
			parent[i] = -1
		}
		parent[s] = s
		q := []int{s}
		for len(q) > 0 && parent[t] == -1 {
			u := q[0]
			q = q[1:]
			for v := 0; v < n; v++ {
				if parent[v] == -1 && res[u*n+v] > 0 {
					parent[v] = u
					q = append(q, v)
				}
			}
		}
		if parent[t] == -1 {
			break
		}
		aug := math.MaxInt
		for v := t; v != s; v = parent[v] {
			aug = min(aug, res[parent[v]*n+v])
		}
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			res[u*n+v] -= aug
			res[v*n+u] += aug
		}
		flow += aug
	}
	return flow
}

// PresetGoldbergTarjanSpec returns deterministic backbone presets for Goldberg-Tarjan (1988) Push-Relabel.
func PresetGoldbergTarjanSpec(preset, topologyName string) GoldbergTarjanSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "goldbergtarjan-hlpp-v76"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_goldbergtarjan_hlpp_resilient"
	}

	nodes := []string{
		"pop-sjc", "pop-sea", "pop-ord", "pop-iad",
		"pop-lhr", "pop-fra", "pop-sin", "pop-nrt",
	}

	switch p {
	case "elevated_goldbergtarjan_margin_warn":
		return GoldbergTarjanSpec{
			TopologyName:   name,
			Preset:         p,
			SourceNode:     "pop-sjc",
			SinkNode:       "pop-nrt",
			TargetFlowGbps: 18,
			Nodes:          nodes,
			Arcs: []GoldbergTarjanArc{
				{From: "pop-sjc", To: "pop-sea", Capacity: 12, Bidirectional: true},
				{From: "pop-sjc", To: "pop-ord", Capacity: 11, Bidirectional: true},
				{From: "pop-sea", To: "pop-iad", Capacity: 10, Bidirectional: true},
				{From: "pop-ord", To: "pop-iad", Capacity: 10, Bidirectional: true},
				// Exact trans-Atlantic bottleneck = 10 + 8 = 18 == TargetFlowGbps (WARN)
				{From: "pop-iad", To: "pop-lhr", Capacity: 10, Bidirectional: false},
				{From: "pop-ord", To: "pop-fra", Capacity: 8, Bidirectional: false},
				{From: "pop-lhr", To: "pop-fra", Capacity: 9, Bidirectional: true},
				{From: "pop-lhr", To: "pop-sin", Capacity: 11, Bidirectional: false},
				{From: "pop-fra", To: "pop-nrt", Capacity: 11, Bidirectional: false},
				{From: "pop-sin", To: "pop-nrt", Capacity: 12, Bidirectional: true},
			},
		}

	case "degraded_goldbergtarjan_cut_choke":
		return GoldbergTarjanSpec{
			TopologyName:   name,
			Preset:         p,
			SourceNode:     "pop-sjc",
			SinkNode:       "pop-nrt",
			TargetFlowGbps: 18,
			Nodes:          nodes,
			Arcs: []GoldbergTarjanArc{
				{From: "pop-sjc", To: "pop-sea", Capacity: 12, Bidirectional: true},
				{From: "pop-sjc", To: "pop-ord", Capacity: 11, Bidirectional: true},
				{From: "pop-sea", To: "pop-iad", Capacity: 10, Bidirectional: true},
				{From: "pop-ord", To: "pop-iad", Capacity: 10, Bidirectional: true},
				// Choked trans-Atlantic cut = 5 + 4 = 9 < 18 (CRITICAL)
				{From: "pop-iad", To: "pop-lhr", Capacity: 5, Bidirectional: false},
				{From: "pop-ord", To: "pop-fra", Capacity: 4, Bidirectional: false},
				{From: "pop-lhr", To: "pop-fra", Capacity: 9, Bidirectional: true},
				{From: "pop-lhr", To: "pop-sin", Capacity: 11, Bidirectional: false},
				{From: "pop-fra", To: "pop-nrt", Capacity: 11, Bidirectional: false},
				{From: "pop-sin", To: "pop-nrt", Capacity: 12, Bidirectional: true},
			},
		}

	default:
		return GoldbergTarjanSpec{
			TopologyName:   name,
			Preset:         "certified_goldbergtarjan_hlpp_resilient",
			SourceNode:     "pop-sjc",
			SinkNode:       "pop-nrt",
			TargetFlowGbps: 18,
			Nodes:          nodes,
			Arcs: []GoldbergTarjanArc{
				{From: "pop-sjc", To: "pop-sea", Capacity: 14, Bidirectional: true},
				{From: "pop-sjc", To: "pop-ord", Capacity: 13, Bidirectional: true},
				{From: "pop-sea", To: "pop-iad", Capacity: 12, Bidirectional: true},
				{From: "pop-ord", To: "pop-iad", Capacity: 12, Bidirectional: true},
				{From: "pop-iad", To: "pop-lhr", Capacity: 13, Bidirectional: false},
				{From: "pop-ord", To: "pop-fra", Capacity: 12, Bidirectional: false},
				{From: "pop-sea", To: "pop-nrt", Capacity: 6, Bidirectional: false},
				{From: "pop-lhr", To: "pop-fra", Capacity: 10, Bidirectional: true},
				{From: "pop-lhr", To: "pop-sin", Capacity: 13, Bidirectional: false},
				{From: "pop-fra", To: "pop-nrt", Capacity: 14, Bidirectional: false},
				{From: "pop-sin", To: "pop-nrt", Capacity: 14, Bidirectional: true},
			},
		}
	}
}

// CertifyGoldbergTarjan runs Goldberg-Tarjan (1988) Highest-Label Push-Relabel and verifies
// flow conservation, strong max-flow/min-cut duality, and Edmonds-Karp oracle parity.
func CertifyGoldbergTarjan(spec GoldbergTarjanSpec) (*GoldbergTarjanReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "goldbergtarjan-hlpp-v76"
	}
	nodeIdx := make(map[string]int, len(spec.Nodes))
	nodes := make([]string, 0, len(spec.Nodes))
	for _, raw := range spec.Nodes {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, dup := nodeIdx[clean]; !dup {
			nodeIdx[clean] = len(nodes)
			nodes = append(nodes, clean)
		}
	}
	n := len(nodes)
	if n < 2 {
		return nil, fmt.Errorf("%w: at least 2 distinct nodes required", ErrInvalidGoldbergTarjanSpec)
	}
	if len(spec.Arcs) == 0 {
		return nil, fmt.Errorf("%w: at least 1 arc required", ErrInvalidGoldbergTarjanSpec)
	}

	sName := strings.TrimSpace(spec.SourceNode)
	if sName == "" {
		sName = nodes[0]
	}
	tName := strings.TrimSpace(spec.SinkNode)
	if tName == "" {
		tName = nodes[n-1]
	}
	sIdx, okS := nodeIdx[sName]
	tIdx, okT := nodeIdx[tName]
	if !okS || !okT || sIdx == tIdx {
		return nil, fmt.Errorf("%w: invalid source %q or sink %q", ErrInvalidGoldbergTarjanSpec, sName, tName)
	}

	capMat := make([]int, n*n)
	dirArcsCnt := 0
	for idx, a := range spec.Arcs {
		u, okU := nodeIdx[strings.TrimSpace(a.From)]
		v, okV := nodeIdx[strings.TrimSpace(a.To)]
		if !okU || !okV || u == v || a.Capacity <= 0 {
			return nil, fmt.Errorf("%w: invalid arc %d (%q -> %q cap=%d)", ErrInvalidGoldbergTarjanSpec, idx, a.From, a.To, a.Capacity)
		}
		capMat[u*n+v] += a.Capacity
		dirArcsCnt++
		if a.Bidirectional {
			capMat[v*n+u] += a.Capacity
			dirArcsCnt++
		}
	}

	hlpp := SolveHighestLabelPushRelabel(n, capMat, sIdx, tIdx)
	oracleFlow := edmondsKarpOracle(n, capMat, sIdx, tIdx)

	// Net flow on directed pair (u, v): netFlow(u,v) = cap(u,v) - res(u,v)
	conservationOK := true
	for u := 0; u < n; u++ {
		if u == sIdx || u == tIdx {
			continue
		}
		net := 0
		for v := 0; v < n; v++ {
			net += capMat[u*n+v] - hlpp.Residual[u*n+v]
		}
		if net != 0 {
			conservationOK = false
		}
	}

	minCutCap := 0
	var sSide, tSide []string
	var cutArcs []GoldbergTarjanCutArcAudit
	for u := 0; u < n; u++ {
		if hlpp.SourceCut[u] {
			sSide = append(sSide, nodes[u])
			for v := 0; v < n; v++ {
				if !hlpp.SourceCut[v] && capMat[u*n+v] > 0 {
					c := capMat[u*n+v]
					sent := c - hlpp.Residual[u*n+v]
					minCutCap += c
					cutArcs = append(cutArcs, GoldbergTarjanCutArcAudit{
						FromNode:    nodes[u],
						ToNode:      nodes[v],
						Capacity:    c,
						FlowSent:    sent,
						SaturatedOK: hlpp.Residual[u*n+v] == 0,
					})
				}
			}
		} else {
			tSide = append(tSide, nodes[u])
		}
	}

	strongDualityOK := hlpp.MaxFlow == minCutCap
	oracleOK := hlpp.MaxFlow == oracleFlow

	target := spec.TargetFlowGbps
	if target <= 0 {
		target = 12
	}
	riskUtil := 100.0
	if hlpp.MaxFlow > 0 {
		riskUtil = math.Round((float64(target)/float64(hlpp.MaxFlow))*850.0) / 10.0
	}
	ringPct := int(math.Round(min(100.0, max(0.0, riskUtil))))

	verdict := "CERTIFIED_GOLDBERGTARJAN_HLPP_MAXFLOW"
	gateSafe := true
	score := 99
	if !conservationOK || !strongDualityOK || !oracleOK || hlpp.MaxFlow < target {
		verdict = "CRITICAL_GOLDBERGTARJAN_CUT_CHOKE"
		gateSafe = false
		score = 33
	} else if hlpp.MaxFlow == target {
		verdict = "WARN_GOLDBERGTARJAN_FLOW_MARGIN"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"Goldberg-Tarjan(1988) HLPP: V=%d A=%d flow=%d (cut=%d, target=%d) pushes=%d+%d relabels=%d gap_pruned=%d -> %s",
		n, dirArcsCnt, hlpp.MaxFlow, minCutCap, target,
		hlpp.SaturatingPushes, hlpp.NonsaturatingPushes, hlpp.Relabels, hlpp.GapPruned, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "goldbergtarjan:v1:%d:%s:%s:%s->%s:%d:%d:%d:%d:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, sName, tName, n, dirArcsCnt, hlpp.MaxFlow, minCutCap,
		conservationOK, strongDualityOK, oracleOK, verdict)
	for _, ca := range cutArcs {
		_, _ = fmt.Fprintf(h, "|%s->%s:%d:%d", ca.FromNode, ca.ToNode, ca.Capacity, ca.FlowSent)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &GoldbergTarjanReport{
		ProofID:                      "gt88_" + digest[:12],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		TopologyName:                 name,
		Preset:                       spec.Preset,
		SourceNode:                   sName,
		SinkNode:                     tName,
		VerticesCount:                n,
		DirectedArcsCount:            dirArcsCnt,
		SaturatingPushesCount:        hlpp.SaturatingPushes,
		NonsaturatingPushesCount:     hlpp.NonsaturatingPushes,
		RelabelOperationsCount:       hlpp.Relabels,
		GapPrunedVerticesCount:       hlpp.GapPruned,
		GlobalRelabelSweepsCount:     hlpp.GlobalRelabels,
		TargetFlowGbps:               target,
		MaxFlowValueGbps:             hlpp.MaxFlow,
		MinCutCapacityGbps:           minCutCap,
		EdmondsKarpOracleFlowGbps:    oracleFlow,
		SourceSideVertices:           sSide,
		SinkSideVertices:             tSide,
		RiskUtilizationPct:           riskUtil,
		ClampedRiskRingPct:           ringPct,
		FlowConservationExactOK:      conservationOK,
		MaxFlowMinCutStrongDualityOK: strongDualityOK,
		EdmondsKarpOracleExactOK:     oracleOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		SaturatedCutArcs:             cutArcs,
		Verdict:                      verdict,
		GateGoldbergTarjanSafe:       gateSafe,
		ProofDigestSHA256:            digest,
	}, nil
}
