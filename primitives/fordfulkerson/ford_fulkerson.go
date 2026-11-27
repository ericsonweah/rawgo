package fordfulkerson

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// CapacityPipe defines one directed WAN backbone link with capacity CapacityGbps >= 0.
type CapacityPipe struct {
	PipeLabel    string  `json:"pipe_label"`
	FromNode     string  `json:"from_node"`
	ToNode       string  `json:"to_node"`
	CapacityGbps float64 `json:"capacity_gbps"`
}

// FordFulkersonSpec configures Gabow Delta-Capacity-Scaling Ford-Fulkerson max-flow & min-cut certification.
type FordFulkersonSpec struct {
	NetworkName        string         `json:"network_name"`
	Preset             string         `json:"preset"`
	Nodes              []string       `json:"nodes"`
	SourceNode         string         `json:"source_node"`
	SinkNode           string         `json:"sink_node"`
	Pipes              []CapacityPipe `json:"pipes"`
	RequiredDemandGbps float64        `json:"required_demand_gbps"`
}

// PipeFlowItem reports shipped flow, residual slack, and min-cut saturation for one directed pipe.
type PipeFlowItem struct {
	PipeLabel          string  `json:"pipe_label"`
	FromNode           string  `json:"from_node"`
	ToNode             string  `json:"to_node"`
	ShippedFlowGbps    float64 `json:"shipped_flow_gbps"`
	CapacityGbps       float64 `json:"capacity_gbps"`
	ResidualGbps       float64 `json:"residual_gbps"`
	CrossesMinCut      bool    `json:"crosses_min_cut"`
	ClampedFlowBarPct  int     `json:"clamped_flow_bar_pct"`
}

// FordFulkersonReport captures Gabow Delta-scaling max-flow and minimum s-t cut certificates.
type FordFulkersonReport struct {
	ProofID                       string         `json:"proof_id"`
	NetworkName                   string         `json:"network_name"`
	Preset                        string         `json:"preset"`
	SourceNode                    string         `json:"source_node"`
	SinkNode                      string         `json:"sink_node"`
	NodesCount                    int            `json:"nodes_count"`
	PipesCount                    int            `json:"pipes_count"`
	ScalingPhasesRun              int            `json:"scaling_phases_run"`
	AugmentingPathsFound          int            `json:"augmenting_paths_found"`
	InitialDeltaGbps              float64        `json:"initial_delta_gbps"`
	MaxFlowGbps                   float64        `json:"max_flow_gbps"`
	MinCutCapacityGbps            float64        `json:"min_cut_capacity_gbps"`
	RequiredDemandGbps            float64        `json:"required_demand_gbps"`
	MaxFlowMinCutGapGbps          float64        `json:"max_flow_min_cut_gap_gbps"`
	MaxConservationErrGbps        float64        `json:"max_conservation_err_gbps"`
	SourceSidePartition           []string       `json:"source_side_partition"`
	SinkSidePartition             []string       `json:"sink_side_partition"`
	SaturatedCutPipesCount        int            `json:"saturated_cut_pipes_count"`
	DemandCoveragePct             float64        `json:"demand_coverage_pct"`
	ClampedDemandRingPct          int            `json:"clamped_demand_ring_pct"`
	FlowConservationVerified      bool           `json:"flow_conservation_verified"`
	StrongMaxFlowMinCutVerified   bool           `json:"strong_max_flow_min_cut_verified"`
	CutSaturationVerified         bool           `json:"cut_saturation_verified"`
	AssuranceScorePct             int            `json:"assurance_score_pct"`
	Diagnostic                    string         `json:"diagnostic"`
	PipeFlows                     []PipeFlowItem `json:"pipe_flows"`
	Verdict                       string         `json:"verdict"`
	GateMaxFlowSafe               bool           `json:"gate_max_flow_safe"`
	ProofDigestSHA256             string         `json:"proof_digest_sha256"`
}

// PresetFordFulkersonSpec returns deterministic Gabow capacity-scaling WAN max-flow presets (including large-capacity anti-pathology).
func PresetFordFulkersonSpec(preset, networkName string) FordFulkersonSpec {
	name := strings.TrimSpace(networkName)
	if name == "" {
		name = "gabow-scaling-wan-v48"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_scaling_maxflow_surplus"
	}

	nodes := []string{"iad_src", "ewr_core", "atl_core", "ord_hub", "dfw_hub", "sfo_sink"}

	switch p {
	case "tight_mincut_headroom_warn":
		// Max flow = 165 Gbps vs 155 Gbps demand (106.5% < 115% surplus threshold => WARN_MINCUT_HEADROOM_TIGHT).
		return FordFulkersonSpec{
			NetworkName: name,
			Preset:      p,
			Nodes:       nodes,
			SourceNode:  "iad_src",
			SinkNode:    "sfo_sink",
			Pipes: []CapacityPipe{
				{PipeLabel: "iad_to_ewr_100g", FromNode: "iad_src", ToNode: "ewr_core", CapacityGbps: 100},
				{PipeLabel: "iad_to_atl_80g", FromNode: "iad_src", ToNode: "atl_core", CapacityGbps: 80},
				{PipeLabel: "ewr_to_atl_xconn_1g", FromNode: "ewr_core", ToNode: "atl_core", CapacityGbps: 1}, // classical FF zig-zag bridge defeated by Delta-scaling!
				{PipeLabel: "ewr_to_ord_90g", FromNode: "ewr_core", ToNode: "ord_hub", CapacityGbps: 90},
				{PipeLabel: "atl_to_dfw_75g", FromNode: "atl_core", ToNode: "dfw_hub", CapacityGbps: 75},
				{PipeLabel: "ord_to_dfw_25g", FromNode: "ord_hub", ToNode: "dfw_hub", CapacityGbps: 25},
				{PipeLabel: "ord_to_sfo_85g", FromNode: "ord_hub", ToNode: "sfo_sink", CapacityGbps: 85},
				{PipeLabel: "dfw_to_sfo_80g", FromNode: "dfw_hub", ToNode: "sfo_sink", CapacityGbps: 80},
			},
			RequiredDemandGbps: 155.0,
		}

	case "severed_cutset_deficit_breach":
		// Severed transcontinental cut restricts max flow to 95 Gbps < 150 Gbps required demand.
		return FordFulkersonSpec{
			NetworkName: name,
			Preset:      p,
			Nodes:       nodes,
			SourceNode:  "iad_src",
			SinkNode:    "sfo_sink",
			Pipes: []CapacityPipe{
				{PipeLabel: "iad_to_ewr_100g", FromNode: "iad_src", ToNode: "ewr_core", CapacityGbps: 100},
				{PipeLabel: "iad_to_atl_80g", FromNode: "iad_src", ToNode: "atl_core", CapacityGbps: 80},
				{PipeLabel: "ewr_to_atl_xconn_1g", FromNode: "ewr_core", ToNode: "atl_core", CapacityGbps: 1},
				{PipeLabel: "ewr_to_ord_55g", FromNode: "ewr_core", ToNode: "ord_hub", CapacityGbps: 55},
				{PipeLabel: "atl_to_dfw_40g", FromNode: "atl_core", ToNode: "dfw_hub", CapacityGbps: 40},
				{PipeLabel: "ord_to_dfw_20g", FromNode: "ord_hub", ToNode: "dfw_hub", CapacityGbps: 20},
				{PipeLabel: "ord_to_sfo_85g", FromNode: "ord_hub", ToNode: "sfo_sink", CapacityGbps: 85},
				{PipeLabel: "dfw_to_sfo_80g", FromNode: "dfw_hub", ToNode: "sfo_sink", CapacityGbps: 80},
			},
			RequiredDemandGbps: 150.0,
		}

	default:
		// Max flow = 200 Gbps >= 1.15 * 150 = 172.5 Gbps (with 1 Gbps cross-link testing Delta-scaling efficiency!).
		return FordFulkersonSpec{
			NetworkName: name,
			Preset:      "certified_scaling_maxflow_surplus",
			Nodes:       nodes,
			SourceNode:  "iad_src",
			SinkNode:    "sfo_sink",
			Pipes: []CapacityPipe{
				{PipeLabel: "iad_to_ewr_120g", FromNode: "iad_src", ToNode: "ewr_core", CapacityGbps: 120},
				{PipeLabel: "iad_to_atl_100g", FromNode: "iad_src", ToNode: "atl_core", CapacityGbps: 100},
				{PipeLabel: "ewr_to_atl_xconn_1g", FromNode: "ewr_core", ToNode: "atl_core", CapacityGbps: 1},
				{PipeLabel: "ewr_to_ord_110g", FromNode: "ewr_core", ToNode: "ord_hub", CapacityGbps: 110},
				{PipeLabel: "atl_to_dfw_95g", FromNode: "atl_core", ToNode: "dfw_hub", CapacityGbps: 95},
				{PipeLabel: "ord_to_dfw_30g", FromNode: "ord_hub", ToNode: "dfw_hub", CapacityGbps: 30},
				{PipeLabel: "ord_to_sfo_105g", FromNode: "ord_hub", ToNode: "sfo_sink", CapacityGbps: 105},
				{PipeLabel: "dfw_to_sfo_95g", FromNode: "dfw_hub", ToNode: "sfo_sink", CapacityGbps: 95},
			},
			RequiredDemandGbps: 150.0,
		}
	}
}

type resEdge struct {
	to   int
	rev  int
	cap  float64
	flow float64
}

// CertifyFordFulkersonScaling solves max-flow via Gabow Delta-capacity-scaling and certifies the minimum s-t cut.
func CertifyFordFulkersonScaling(spec FordFulkersonSpec) (*FordFulkersonReport, error) {
	vCount := len(spec.Nodes)
	if vCount < 2 {
		return nil, errors.New("fordfulkerson: at least 2 nodes required")
	}
	if len(spec.Pipes) == 0 {
		return nil, errors.New("fordfulkerson: at least 1 pipe required")
	}

	idxByNode := make(map[string]int, vCount)
	for i, nd := range spec.Nodes {
		clean := strings.TrimSpace(nd)
		if clean == "" {
			return nil, errors.New("fordfulkerson: empty node name")
		}
		if _, dup := idxByNode[clean]; dup {
			return nil, fmt.Errorf("fordfulkerson: duplicate node %q", clean)
		}
		idxByNode[clean] = i
	}
	srcIdx, okS := idxByNode[strings.TrimSpace(spec.SourceNode)]
	snkIdx, okT := idxByNode[strings.TrimSpace(spec.SinkNode)]
	if !okS || !okT || srcIdx == snkIdx {
		return nil, errors.New("fordfulkerson: source_node and sink_node must be distinct valid nodes")
	}
	demand := spec.RequiredDemandGbps
	if demand <= 0 {
		demand = 100.0
	}
	name := strings.TrimSpace(spec.NetworkName)
	if name == "" {
		name = "gabow-scaling-wan-v48"
	}

	adj := make([][]resEdge, vCount)
	type pipeRef struct {
		u      int
		adjPos int
	}
	refs := make([]pipeRef, len(spec.Pipes))
	maxCap := 0.0

	for i, p := range spec.Pipes {
		u, okU := idxByNode[strings.TrimSpace(p.FromNode)]
		w, okW := idxByNode[strings.TrimSpace(p.ToNode)]
		if !okU || !okW {
			return nil, fmt.Errorf("fordfulkerson: unknown endpoint in pipe %s", p.PipeLabel)
		}
		if p.CapacityGbps < 0 {
			return nil, fmt.Errorf("fordfulkerson: negative capacity on %s", p.PipeLabel)
		}
		if p.CapacityGbps > maxCap {
			maxCap = p.CapacityGbps
		}
		uPos := len(adj[u])
		wPos := len(adj[w])
		if u == w {
			wPos++
		}
		adj[u] = append(adj[u], resEdge{to: w, rev: wPos, cap: p.CapacityGbps, flow: 0})
		adj[w] = append(adj[w], resEdge{to: u, rev: uPos, cap: 0, flow: 0})
		refs[i] = pipeRef{u: u, adjPos: uPos}
	}

	initDelta := 1.0
	if maxCap > 0 {
		exp := math.Floor(math.Log2(maxCap))
		initDelta = math.Pow(2.0, exp)
		if initDelta <= 0 {
			initDelta = maxCap
		}
	}

	phases := 0
	augPaths := 0
	totalFlow := 0.0

	parentV := make([]int, vCount)
	parentE := make([]int, vCount)
	visited := make([]bool, vCount)

	findDeltaPath := func(delta float64) float64 {
		for i := range visited {
			visited[i] = false
			parentV[i] = -1
			parentE[i] = -1
		}
		// Iterative DFS stack in deterministic edge order
		stack := []int{srcIdx}
		visited[srcIdx] = true
		for len(stack) > 0 {
			u := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if u == snkIdx {
				break
			}
			for ei := len(adj[u]) - 1; ei >= 0; ei-- {
				e := adj[u][ei]
				rem := e.cap - e.flow
				if rem >= delta && !visited[e.to] {
					visited[e.to] = true
					parentV[e.to] = u
					parentE[e.to] = ei
					stack = append(stack, e.to)
				}
			}
		}
		if !visited[snkIdx] {
			return 0
		}
		bottleneck := math.Inf(1)
		for cur := snkIdx; cur != srcIdx; cur = parentV[cur] {
			u := parentV[cur]
			ei := parentE[cur]
			rem := adj[u][ei].cap - adj[u][ei].flow
			if rem < bottleneck {
				bottleneck = rem
			}
		}
		for cur := snkIdx; cur != srcIdx; cur = parentV[cur] {
			u := parentV[cur]
			ei := parentE[cur]
			rev := adj[u][ei].rev
			adj[u][ei].flow += bottleneck
			adj[cur][rev].flow -= bottleneck
		}
		return bottleneck
	}

	for delta := initDelta; delta >= 0.25; delta *= 0.5 {
		phases++
		for {
			pushed := findDeltaPath(delta)
			if pushed <= 0 {
				break
			}
			totalFlow += pushed
			augPaths++
		}
	}
	// Final exact fractional residual cleanup pass
	for {
		pushed := findDeltaPath(1e-9)
		if pushed <= 0 {
			break
		}
		totalFlow += pushed
		augPaths++
	}

	// Extract canonical residual reachable set S* from source
	inS := make([]bool, vCount)
	q := []int{srcIdx}
	inS[srcIdx] = true
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, e := range adj[u] {
			if e.cap-e.flow > 1e-9 && !inS[e.to] {
				inS[e.to] = true
				q = append(q, e.to)
			}
		}
	}

	var sPart, tPart []string
	for i, nd := range spec.Nodes {
		if inS[i] {
			sPart = append(sPart, nd)
		} else {
			tPart = append(tPart, nd)
		}
	}

	// Verify Kirchhoff conservation, min-cut capacity, and forward/backward cut saturation
	netIn := make([]float64, vCount)
	minCutCap := 0.0
	cutSatOK := true
	satPipes := 0
	pipeFlows := make([]PipeFlowItem, len(spec.Pipes))

	for i, p := range spec.Pipes {
		ref := refs[i]
		e := adj[ref.u][ref.adjPos]
		shipped := e.flow
		rem := e.cap - shipped
		uIdx := ref.u
		wIdx := e.to
		netIn[wIdx] += shipped
		netIn[uIdx] -= shipped

		crosses := inS[uIdx] && !inS[wIdx]
		if crosses {
			minCutCap += p.CapacityGbps
			satPipes++
			if math.Abs(rem) > 1e-8 {
				cutSatOK = false
			}
		}
		if !inS[uIdx] && inS[wIdx] && shipped > 1e-8 {
			cutSatOK = false
		}
		barPct := 0
		if p.CapacityGbps > 0 {
			barPct = int(math.Round((shipped / p.CapacityGbps) * 100.0))
			if barPct < 0 {
				barPct = 0
			}
			if barPct > 100 {
				barPct = 100
			}
		}
		pipeFlows[i] = PipeFlowItem{
			PipeLabel:         p.PipeLabel,
			FromNode:          p.FromNode,
			ToNode:            p.ToNode,
			ShippedFlowGbps:   shipped,
			CapacityGbps:      p.CapacityGbps,
			ResidualGbps:      rem,
			CrossesMinCut:     crosses,
			ClampedFlowBarPct: barPct,
		}
	}

	maxConsErr := 0.0
	for i := 0; i < vCount; i++ {
		if i == srcIdx || i == snkIdx {
			continue
		}
		if math.Abs(netIn[i]) > maxConsErr {
			maxConsErr = math.Abs(netIn[i])
		}
	}
	consOK := maxConsErr <= 1e-8
	gap := math.Abs(totalFlow - minCutCap)
	strongOK := gap <= 1e-8 && !inS[snkIdx]

	covPct := (totalFlow / demand) * 100.0
	ringPct := int(math.Round(covPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_SCALING_MAXFLOW_SURPLUS"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !consOK || !strongOK || !cutSatOK || totalFlow < demand-1e-8:
		verdict = "VIOLATED_MINCUT_BOTTLENECK_DEFICIT"
		gateSafe = false
		score = 26
		diag = fmt.Sprintf("Minimum s-t cut %.1f Gbps < %.1f Gbps required demand on %s (%d saturated cut pipes).",
			minCutCap, demand, name, satPipes)
	case totalFlow < 1.15*demand:
		verdict = "WARN_MINCUT_HEADROOM_TIGHT"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Delta-scaling max-flow %.1f Gbps meets %.1f Gbps demand with tight %.1f%% headroom on %s (%d phases, %d paths).",
			totalFlow, demand, covPct-100.0, name, phases, augPaths)
	default:
		diag = fmt.Sprintf("Certified Gabow Delta-scaling max-flow %.1f Gbps = min-cut %.1f Gbps (>= %.1f Gbps) on %s in %d phases (%d paths).",
			totalFlow, minCutCap, demand, name, phases, augPaths)
	}

	rep := &FordFulkersonReport{
		NetworkName:                 name,
		Preset:                      spec.Preset,
		SourceNode:                  spec.SourceNode,
		SinkNode:                    spec.SinkNode,
		NodesCount:                  vCount,
		PipesCount:                  len(spec.Pipes),
		ScalingPhasesRun:            phases,
		AugmentingPathsFound:        augPaths,
		InitialDeltaGbps:            initDelta,
		MaxFlowGbps:                 totalFlow,
		MinCutCapacityGbps:          minCutCap,
		RequiredDemandGbps:          demand,
		MaxFlowMinCutGapGbps:        gap,
		MaxConservationErrGbps:      maxConsErr,
		SourceSidePartition:         sPart,
		SinkSidePartition:           tPart,
		SaturatedCutPipesCount:      satPipes,
		DemandCoveragePct:           covPct,
		ClampedDemandRingPct:        ringPct,
		FlowConservationVerified:    consOK,
		StrongMaxFlowMinCutVerified: strongOK,
		CutSaturationVerified:       cutSatOK,
		AssuranceScorePct:           score,
		Diagnostic:                  diag,
		PipeFlows:                   pipeFlows,
		Verdict:                     verdict,
		GateMaxFlowSafe:             gateSafe,
	}
	rep.ProofDigestSHA256 = computeFordFulkersonDigest(rep)
	rep.ProofID = "ffs_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func computeFordFulkersonDigest(r *FordFulkersonReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "net=%s|preset=%s|verdict=%s|phases=%d|paths=%d|flow=%.8f|cut=%.8f|gap=%.4e|",
		r.NetworkName, r.Preset, r.Verdict, r.ScalingPhasesRun, r.AugmentingPathsFound,
		r.MaxFlowGbps, r.MinCutCapacityGbps, r.MaxFlowMinCutGapGbps)
	for _, p := range r.PipeFlows {
		fmt.Fprintf(&b, "%s:%.8f:%v|", p.PipeLabel, p.ShippedFlowGbps, p.CrossesMinCut)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
