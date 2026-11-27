// Package edmondskarp implements Edmonds-Karp O(V E^2) shortest-augmenting-path
// and Dinic level-graph blocking-flow maximum-flow solvers with exact Ford-Fulkerson
// minimum-s-t-cut partition certificates and N-1 single-link survivability analysis.
package edmondskarp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// FabricLink defines a directed inter-AZ backbone edge u -> v with capacity Gbps.
type FabricLink struct {
	FromNode     string  `json:"from_node"`
	ToNode       string  `json:"to_node"`
	CapacityGbps float64 `json:"capacity_gbps"`
}

// EdmondsKarpSpec configures a directed max-flow / min-cut fabric verification.
type EdmondsKarpSpec struct {
	FabricName       string       `json:"fabric_name"`
	Preset           string       `json:"preset"`
	Nodes            []string     `json:"nodes"`
	SourceNode       string       `json:"source_node"`
	SinkNode         string       `json:"sink_node"`
	Links            []FabricLink `json:"links"`
	RequiredSLAGbps  float64      `json:"required_sla_gbps"`
}

// LinkFlowItem summarizes optimal flow, saturation, and s-t cut membership for one fiber link.
type LinkFlowItem struct {
	EdgeLabel         string  `json:"edge_label"`
	FromNode          string  `json:"from_node"`
	ToNode            string  `json:"to_node"`
	FlowGbps          float64 `json:"flow_gbps"`
	CapacityGbps      float64 `json:"capacity_gbps"`
	UtilizationPct    float64 `json:"utilization_pct"`
	InMinCutForward   bool    `json:"in_min_cut_forward"`
	NMinus1MaxFlow    float64 `json:"n_minus_1_max_flow_gbps"`
	ClampedUtilBarPct int     `json:"clamped_util_bar_pct"`
}

// EdmondsKarpReport certifies Ford-Fulkerson Max-Flow = Min-Cut strong duality and N-1 resilience.
type EdmondsKarpReport struct {
	ProofID                       string         `json:"proof_id"`
	FabricName                    string         `json:"fabric_name"`
	Preset                        string         `json:"preset"`
	NodesCount                    int            `json:"nodes_count"`
	LinksCount                    int            `json:"links_count"`
	AugmentingPathsCount          int            `json:"augmenting_paths_count"`
	MaxFlowGbps                   float64        `json:"max_flow_gbps"`
	DinicCrossCheckGbps           float64        `json:"dinic_cross_check_gbps"`
	MinCutCapacityGbps            float64        `json:"min_cut_capacity_gbps"`
	StrongDualityGapGbps          float64        `json:"strong_duality_gap_gbps"`
	RequiredSLAGbps               float64        `json:"required_sla_gbps"`
	WorstNMinus1FlowGbps          float64        `json:"worst_n_minus_1_flow_gbps"`
	CriticalBottleneckEdge        string         `json:"critical_bottleneck_edge"`
	SLAUtilizationPct             float64        `json:"sla_utilization_pct"`
	ClampedDemandRingPct          int            `json:"clamped_demand_ring_pct"`
	SourceSideNodes               []string       `json:"source_side_nodes"`
	SinkSideNodes                 []string       `json:"sink_side_nodes"`
	MinCutEdges                   []string       `json:"min_cut_edges"`
	FlowConservationVerified      bool           `json:"flow_conservation_verified"`
	MaxFlowMinCutZeroGapVerified  bool           `json:"max_flow_min_cut_zero_gap_verified"`
	DinicAgreementVerified        bool           `json:"dinic_agreement_verified"`
	AssuranceScorePct             int            `json:"assurance_score_pct"`
	Diagnostic                    string         `json:"diagnostic"`
	LinkFlows                     []LinkFlowItem `json:"link_flows"`
	Verdict                       string         `json:"verdict"`
	GatePassable                  bool           `json:"gate_passable"`
	ProofDigestSHA256             string         `json:"proof_digest_sha256"`
}

// PresetEdmondsKarpSpec returns deterministic 6-node inter-AZ optical fabric presets.
func PresetEdmondsKarpSpec(preset, fabricName string) EdmondsKarpSpec {
	name := strings.TrimSpace(fabricName)
	if name == "" {
		name = "edmondskarp-interaz-mincut-v42"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_maxflow_mincut_fabric_optimal"
	}

	nodes := []string{"iad_ingress", "ord_spine", "dfw_spine", "sfo_agg", "fra_agg", "global_commit"}

	switch p {
	case "tight_mincut_n1_bottleneck_warn":
		return EdmondsKarpSpec{
			FabricName:      name,
			Preset:          p,
			Nodes:           nodes,
			SourceNode:      "iad_ingress",
			SinkNode:        "global_commit",
			RequiredSLAGbps: 42.0,
			Links: []FabricLink{
				{FromNode: "iad_ingress", ToNode: "ord_spine", CapacityGbps: 26.0},
				{FromNode: "iad_ingress", ToNode: "dfw_spine", CapacityGbps: 24.0},
				{FromNode: "ord_spine", ToNode: "dfw_spine", CapacityGbps: 10.0},
				{FromNode: "ord_spine", ToNode: "sfo_agg", CapacityGbps: 18.0},
				{FromNode: "ord_spine", ToNode: "fra_agg", CapacityGbps: 10.0},
				{FromNode: "dfw_spine", ToNode: "sfo_agg", CapacityGbps: 8.0},
				{FromNode: "dfw_spine", ToNode: "fra_agg", CapacityGbps: 16.0},
				{FromNode: "sfo_agg", ToNode: "global_commit", CapacityGbps: 24.0},
				{FromNode: "fra_agg", ToNode: "global_commit", CapacityGbps: 22.0},
			},
		}
	case "severed_backbone_mincut_deficit_breach":
		return EdmondsKarpSpec{
			FabricName:      name,
			Preset:          p,
			Nodes:           nodes,
			SourceNode:      "iad_ingress",
			SinkNode:        "global_commit",
			RequiredSLAGbps: 42.0,
			Links: []FabricLink{
				{FromNode: "iad_ingress", ToNode: "ord_spine", CapacityGbps: 24.0},
				{FromNode: "iad_ingress", ToNode: "dfw_spine", CapacityGbps: 22.0},
				{FromNode: "ord_spine", ToNode: "dfw_spine", CapacityGbps: 8.0},
				{FromNode: "ord_spine", ToNode: "sfo_agg", CapacityGbps: 11.0},
				{FromNode: "ord_spine", ToNode: "fra_agg", CapacityGbps: 6.0},
				{FromNode: "dfw_spine", ToNode: "sfo_agg", CapacityGbps: 5.0},
				{FromNode: "dfw_spine", ToNode: "fra_agg", CapacityGbps: 9.0},
				{FromNode: "sfo_agg", ToNode: "global_commit", CapacityGbps: 25.0},
				{FromNode: "fra_agg", ToNode: "global_commit", CapacityGbps: 25.0},
			},
		}
	default:
		return EdmondsKarpSpec{
			FabricName:      name,
			Preset:          "certified_maxflow_mincut_fabric_optimal",
			Nodes:           nodes,
			SourceNode:      "iad_ingress",
			SinkNode:        "global_commit",
			RequiredSLAGbps: 42.0,
			Links: []FabricLink{
				{FromNode: "iad_ingress", ToNode: "ord_spine", CapacityGbps: 30.0},
				{FromNode: "iad_ingress", ToNode: "dfw_spine", CapacityGbps: 28.0},
				{FromNode: "iad_ingress", ToNode: "sfo_agg", CapacityGbps: 20.0},
				{FromNode: "ord_spine", ToNode: "dfw_spine", CapacityGbps: 12.0},
				{FromNode: "ord_spine", ToNode: "sfo_agg", CapacityGbps: 14.0},
				{FromNode: "ord_spine", ToNode: "fra_agg", CapacityGbps: 16.0},
				{FromNode: "dfw_spine", ToNode: "sfo_agg", CapacityGbps: 12.0},
				{FromNode: "dfw_spine", ToNode: "fra_agg", CapacityGbps: 22.0},
				{FromNode: "ord_spine", ToNode: "global_commit", CapacityGbps: 20.0},
				{FromNode: "sfo_agg", ToNode: "global_commit", CapacityGbps: 26.0},
				{FromNode: "fra_agg", ToNode: "global_commit", CapacityGbps: 26.0},
			},
		}
	}
}

type resEdge struct {
	to  int
	rev int
	cap float64
}

func solveEdmondsKarpGraph(n, src, snk int, links [] [2]int, caps []float64, skipIdx int) (float64, int, []float64, []bool) {
	adj := make([][]resEdge, n)
	edgeNode := make([]int, len(links))
	edgePos := make([]int, len(links))

	for i, lk := range links {
		c := caps[i]
		if i == skipIdx {
			c = 0
		}
		u, v := lk[0], lk[1]
		uPos := len(adj[u])
		vPos := len(adj[v])
		adj[u] = append(adj[u], resEdge{to: v, rev: vPos, cap: c})
		adj[v] = append(adj[v], resEdge{to: u, rev: uPos, cap: 0})
		edgeNode[i] = u
		edgePos[i] = uPos
	}

	maxFlow := 0.0
	augPaths := 0
	const eps = 1e-11

	for {
		parentNode := make([]int, n)
		parentEdge := make([]int, n)
		for i := range parentNode {
			parentNode[i] = -1
		}
		parentNode[src] = src
		q := []int{src}
		for len(q) > 0 && parentNode[snk] == -1 {
			u := q[0]
			q = q[1:]
			for ei, e := range adj[u] {
				if parentNode[e.to] == -1 && e.cap > eps {
					parentNode[e.to] = u
					parentEdge[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if parentNode[snk] == -1 {
			break
		}
		bottleneck := math.Inf(1)
		for v := snk; v != src; v = parentNode[v] {
			u := parentNode[v]
			ei := parentEdge[v]
			if adj[u][ei].cap < bottleneck {
				bottleneck = adj[u][ei].cap
			}
		}
		for v := snk; v != src; v = parentNode[v] {
			u := parentNode[v]
			ei := parentEdge[v]
			rev := adj[u][ei].rev
			adj[u][ei].cap -= bottleneck
			adj[v][rev].cap += bottleneck
		}
		maxFlow += bottleneck
		augPaths++
	}

	// Reachability in residual graph defines exact minimum s-t cut (S, V \ S).
	inS := make([]bool, n)
	inS[src] = true
	q := []int{src}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, e := range adj[u] {
			if !inS[e.to] && e.cap > eps {
				inS[e.to] = true
				q = append(q, e.to)
			}
		}
	}

	flows := make([]float64, len(links))
	for i := range links {
		c := caps[i]
		if i == skipIdx {
			c = 0
		}
		rem := adj[edgeNode[i]][edgePos[i]].cap
		flows[i] = c - rem
	}
	return maxFlow, augPaths, flows, inS
}

func solveDinicCrossCheck(n, src, snk int, links [][2]int, caps []float64) float64 {
	adj := make([][]resEdge, n)
	for i, lk := range links {
		u, v := lk[0], lk[1]
		uPos := len(adj[u])
		vPos := len(adj[v])
		adj[u] = append(adj[u], resEdge{to: v, rev: vPos, cap: caps[i]})
		adj[v] = append(adj[v], resEdge{to: u, rev: uPos, cap: 0})
	}
	const eps = 1e-11
	level := make([]int, n)
	iter := make([]int, n)

	var dfs func(u int, pushed float64) float64
	dfs = func(u int, pushed float64) float64 {
		if pushed <= eps || u == snk {
			return pushed
		}
		for ; iter[u] < len(adj[u]); iter[u]++ {
			ei := iter[u]
			e := adj[u][ei]
			if level[e.to] != level[u]+1 || e.cap <= eps {
				continue
			}
			tr := dfs(e.to, math.Min(pushed, e.cap))
			if tr > eps {
				adj[u][ei].cap -= tr
				adj[e.to][e.rev].cap += tr
				return tr
			}
		}
		return 0
	}

	total := 0.0
	for {
		for i := range level {
			level[i] = -1
		}
		level[src] = 0
		q := []int{src}
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, e := range adj[u] {
				if e.cap > eps && level[e.to] == -1 {
					level[e.to] = level[u] + 1
					q = append(q, e.to)
				}
			}
		}
		if level[snk] == -1 {
			break
		}
		for i := range iter {
			iter[i] = 0
		}
		for {
			pushed := dfs(src, math.Inf(1))
			if pushed <= eps {
				break
			}
			total += pushed
		}
	}
	return total
}

// CertifyEdmondsKarpMaxFlow solves Edmonds-Karp + Dinic cross-verification and certifies the minimum s-t cut.
func CertifyEdmondsKarpMaxFlow(spec EdmondsKarpSpec) (*EdmondsKarpReport, error) {
	if len(spec.Nodes) < 2 || len(spec.Links) == 0 {
		return nil, errors.New("edmondskarp: at least two nodes and one directed link are required")
	}
	if spec.RequiredSLAGbps <= 0 {
		return nil, errors.New("edmondskarp: required SLA throughput must be positive")
	}

	nodeIdx := make(map[string]int, len(spec.Nodes))
	for i, nd := range spec.Nodes {
		clean := strings.TrimSpace(nd)
		if clean == "" {
			return nil, errors.New("edmondskarp: empty node name")
		}
		nodeIdx[clean] = i
	}
	src, okSrc := nodeIdx[strings.TrimSpace(spec.SourceNode)]
	snk, okSnk := nodeIdx[strings.TrimSpace(spec.SinkNode)]
	if !okSrc || !okSnk || src == snk {
		return nil, errors.New("edmondskarp: distinct valid source and sink nodes are required")
	}

	m := len(spec.Links)
	pairs := make([][2]int, m)
	caps := make([]float64, m)
	for i, lk := range spec.Links {
		u, okU := nodeIdx[strings.TrimSpace(lk.FromNode)]
		v, okV := nodeIdx[strings.TrimSpace(lk.ToNode)]
		if !okU || !okV {
			return nil, fmt.Errorf("edmondskarp: unknown endpoint in link %s->%s", lk.FromNode, lk.ToNode)
		}
		if lk.CapacityGbps < 0 || math.IsNaN(lk.CapacityGbps) {
			return nil, fmt.Errorf("edmondskarp: negative capacity on link %s->%s", lk.FromNode, lk.ToNode)
		}
		pairs[i] = [2]int{u, v}
		caps[i] = lk.CapacityGbps
	}

	n := len(spec.Nodes)
	maxFlow, augPaths, flows, inS := solveEdmondsKarpGraph(n, src, snk, pairs, caps, -1)
	dinicFlow := solveDinicCrossCheck(n, src, snk, pairs, caps)

	// Verify flow conservation at every interior node and compute exact (S, T) cut capacity.
	netBalance := make([]float64, n)
	minCutCap := 0.0
	var minCutEdges []string
	for i, lk := range spec.Links {
		u, v := pairs[i][0], pairs[i][1]
		netBalance[u] += flows[i]
		netBalance[v] -= flows[i]
		if inS[u] && !inS[v] {
			minCutCap += caps[i]
			minCutEdges = append(minCutEdges, fmt.Sprintf("%s->%s", lk.FromNode, lk.ToNode))
		}
	}

	flowConsOK := math.Abs(netBalance[src]-maxFlow) <= 1e-8 && math.Abs(netBalance[snk]+maxFlow) <= 1e-8
	for u := 0; u < n; u++ {
		if u != src && u != snk && math.Abs(netBalance[u]) > 1e-8 {
			flowConsOK = false
		}
	}

	dualityGap := math.Abs(maxFlow - minCutCap)
	zeroGapOK := dualityGap <= 1e-8
	dinicOK := math.Abs(maxFlow-dinicFlow) <= 1e-8

	var srcSide, snkSide []string
	for i, nd := range spec.Nodes {
		if inS[i] {
			srcSide = append(srcSide, nd)
		} else {
			snkSide = append(snkSide, nd)
		}
	}

	// Single-link N-1 failure sensitivity across all links.
	worstN1 := maxFlow
	critEdge := spec.Links[0].FromNode + "->" + spec.Links[0].ToNode
	linkItems := make([]LinkFlowItem, m)
	for i, lk := range spec.Links {
		n1Flow, _, _, _ := solveEdmondsKarpGraph(n, src, snk, pairs, caps, i)
		label := lk.FromNode + "->" + lk.ToNode
		if n1Flow < worstN1 {
			worstN1 = n1Flow
			critEdge = label
		}
		util := 0.0
		if lk.CapacityGbps > 0 {
			util = (flows[i] / lk.CapacityGbps) * 100.0
		}
		u, v := pairs[i][0], pairs[i][1]
		linkItems[i] = LinkFlowItem{
			EdgeLabel:         label,
			FromNode:          lk.FromNode,
			ToNode:            lk.ToNode,
			FlowGbps:          round4(flows[i]),
			CapacityGbps:      round4(lk.CapacityGbps),
			UtilizationPct:    round4(util),
			InMinCutForward:   inS[u] && !inS[v],
			NMinus1MaxFlow:    round4(n1Flow),
			ClampedUtilBarPct: clampInt(int(math.Round(util)), 0, 100),
		}
	}

	slaUtilPct := (spec.RequiredSLAGbps / math.Max(1e-6, maxFlow)) * 100.0
	ringPct := clampInt(int(math.Round(slaUtilPct)), 0, 100)

	verdict := "CERTIFIED_MAXFLOW_MINCUT_DUAL_OPTIMAL"
	gatePassable := true
	score := 99
	diag := fmt.Sprintf("Ford-Fulkerson strong duality certified: MaxFlow=%.1f Gbps == MinCut(S,T)=%.1f Gbps (%d cut edges), N-1 floor=%.1f Gbps >= %.1f Gbps SLA.",
		maxFlow, minCutCap, len(minCutEdges), worstN1, spec.RequiredSLAGbps)

	if maxFlow+1e-9 < spec.RequiredSLAGbps || !zeroGapOK || !flowConsOK {
		verdict = "VIOLATED_MINCUT_CAPACITY_DEFICIT"
		gatePassable = false
		score = 20
		diag = fmt.Sprintf("Min-cut bottleneck deficit: saturated s-t cut {%s} caps throughput at %.1f Gbps < %.1f Gbps SLA.",
			strings.Join(minCutEdges, ", "), minCutCap, spec.RequiredSLAGbps)
	} else if slaUtilPct >= 85.0 || worstN1+1e-9 < spec.RequiredSLAGbps {
		verdict = "WARN_MINCUT_BOTTLENECK_NEAR_DEMAND"
		gatePassable = true
		score = 82
		diag = fmt.Sprintf("MaxFlow=%.1f Gbps meets %.1f Gbps SLA (%.1f%% util), but N-1 loss of %s drops capacity to %.1f Gbps.",
			maxFlow, spec.RequiredSLAGbps, slaUtilPct, critEdge, worstN1)
	}

	fname := strings.TrimSpace(spec.FabricName)
	if fname == "" {
		fname = "edmondskarp-interaz-mincut-v42"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("edmondskarp|%s|%s|%.6f|%.6f|%.6f|%s|%s",
		fname, preset, maxFlow, minCutCap, worstN1, strings.Join(minCutEdges, ","), verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &EdmondsKarpReport{
		ProofID:                      "ekf_" + digestHex[:12],
		FabricName:                   fname,
		Preset:                       preset,
		NodesCount:                   n,
		LinksCount:                   m,
		AugmentingPathsCount:         augPaths,
		MaxFlowGbps:                  round4(maxFlow),
		DinicCrossCheckGbps:          round4(dinicFlow),
		MinCutCapacityGbps:           round4(minCutCap),
		StrongDualityGapGbps:         dualityGap,
		RequiredSLAGbps:              round4(spec.RequiredSLAGbps),
		WorstNMinus1FlowGbps:         round4(worstN1),
		CriticalBottleneckEdge:       critEdge,
		SLAUtilizationPct:            round4(slaUtilPct),
		ClampedDemandRingPct:         ringPct,
		SourceSideNodes:              srcSide,
		SinkSideNodes:                snkSide,
		MinCutEdges:                  minCutEdges,
		FlowConservationVerified:     flowConsOK,
		MaxFlowMinCutZeroGapVerified: zeroGapOK,
		DinicAgreementVerified:       dinicOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		LinkFlows:                    linkItems,
		Verdict:                      verdict,
		GatePassable:                 gatePassable,
		ProofDigestSHA256:            digestHex,
	}, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}
