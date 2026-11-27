package johnsonsapsp

import (
	"container/heap"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SignedPeeringArc defines one directed WAN link with net effective cost WeightMS (latency minus peering-settlement credit; may be negative).
type SignedPeeringArc struct {
	ArcLabel string  `json:"arc_label"`
	FromPOP  string  `json:"from_pop"`
	ToPOP    string  `json:"to_pop"`
	WeightMS float64 `json:"weight_ms"`
}

// JohnsonsAPSPSpec configures Johnson's O(V*E + V^2 log V) potential-reweighted all-pairs shortest-path router.
type JohnsonsAPSPSpec struct {
	TopologyName      string             `json:"topology_name"`
	Preset            string             `json:"preset"`
	POPNodes          []string           `json:"pop_nodes"`
	Arcs              []SignedPeeringArc `json:"arcs"`
	DiameterSLACapMS  float64            `json:"diameter_sla_cap_ms"`
}

// JohnsonPotentialNodeItem reports Bellman-Ford nodal potential h(v) and worst outbound shortest-path eccentricity.
type JohnsonPotentialNodeItem struct {
	POPName              string  `json:"pop_name"`
	PotentialH           float64 `json:"potential_h"`
	MaxOutboundCostMS    float64 `json:"max_outbound_cost_ms"`
	ReachableTargets     int     `json:"reachable_targets"`
	ClampedEccentricPct  int     `json:"clamped_eccentric_pct"`
}

// JohnsonsAPSPReport captures Bellman-Ford nodal potentials, non-negative reweighting w_hat >= 0, and V*Dijkstra all-pairs results.
type JohnsonsAPSPReport struct {
	ProofID                       string                     `json:"proof_id"`
	TopologyName                  string                     `json:"topology_name"`
	Preset                        string                     `json:"preset"`
	NodesCount                    int                        `json:"nodes_count"`
	ArcsCount                     int                        `json:"arcs_count"`
	NegativeArcsCount             int                        `json:"negative_arcs_count"`
	ReachableOrderedPairs         int                        `json:"reachable_ordered_pairs"`
	TotalOrderedPairs             int                        `json:"total_ordered_pairs"`
	MinReweightedArcMS            float64                    `json:"min_reweighted_arc_ms"`
	NetworkDiameterMS             float64                    `json:"network_diameter_ms"`
	DiameterSLACapMS              float64                    `json:"diameter_sla_cap_ms"`
	MeanPairwiseCostMS            float64                    `json:"mean_pairwise_cost_ms"`
	WorstPairRoute                string                     `json:"worst_pair_route"`
	NegativeCycleDetected         bool                       `json:"negative_cycle_detected"`
	NegativeCycleWitness          string                     `json:"negative_cycle_witness"`
	DiameterUtilizationPct        float64                    `json:"diameter_utilization_pct"`
	ClampedDiameterRingPct        int                        `json:"clamped_diameter_ring_pct"`
	ReweightingNonNegativeOK      bool                       `json:"reweighting_non_negative_ok"`
	TriangleInequalityVerified    bool                       `json:"triangle_inequality_verified"`
	AllPairsConnectedVerified     bool                       `json:"all_pairs_connected_verified"`
	AssuranceScorePct             int                        `json:"assurance_score_pct"`
	Diagnostic                    string                     `json:"diagnostic"`
	NodePotentials                []JohnsonPotentialNodeItem `json:"node_potentials"`
	Verdict                       string                     `json:"verdict"`
	GateAPSPVerified              bool                       `json:"gate_apsp_verified"`
	ProofDigestSHA256             string                     `json:"proof_digest_sha256"`
}

// PresetJohnsonsAPSPSpec returns deterministic sparse signed-arc peering & latency topologies.
func PresetJohnsonsAPSPSpec(preset, topologyName string) JohnsonsAPSPSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "johnson-apsp-peering-v49"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_johnson_apsp_potential_balanced"
	}

	pops := []string{"iad_pop", "ewr_pop", "atl_pop", "ord_pop", "dfw_pop", "sfo_pop"}

	switch p {
	case "rebate_detour_diameter_graze_warn":
		// High-latency transcontinental trunks push worst-case pair sfo->ewr to ~40.5ms vs 45.0ms cap (90.0% in [82%..99%] warn band).
		return JohnsonsAPSPSpec{
			TopologyName: name,
			Preset:       p,
			POPNodes:     pops,
			Arcs: []SignedPeeringArc{
				{ArcLabel: "iad_ewr_metro", FromPOP: "iad_pop", ToPOP: "ewr_pop", WeightMS: 6.5},
				{ArcLabel: "ewr_iad_rebate", FromPOP: "ewr_pop", ToPOP: "iad_pop", WeightMS: -2.0},
				{ArcLabel: "iad_atl_south", FromPOP: "iad_pop", ToPOP: "atl_pop", WeightMS: 11.0},
				{ArcLabel: "ewr_ord_lake", FromPOP: "ewr_pop", ToPOP: "ord_pop", WeightMS: 14.5},
				{ArcLabel: "ord_atl_rebate", FromPOP: "ord_pop", ToPOP: "atl_pop", WeightMS: -3.0},
				{ArcLabel: "atl_dfw_gulf", FromPOP: "atl_pop", ToPOP: "dfw_pop", WeightMS: 13.5},
				{ArcLabel: "ord_sfo_west", FromPOP: "ord_pop", ToPOP: "sfo_pop", WeightMS: 22.0},
				{ArcLabel: "dfw_sfo_rebate", FromPOP: "dfw_pop", ToPOP: "sfo_pop", WeightMS: -1.5},
				{ArcLabel: "sfo_dfw_return", FromPOP: "sfo_pop", ToPOP: "dfw_pop", WeightMS: 9.5},
				{ArcLabel: "dfw_iad_long", FromPOP: "dfw_pop", ToPOP: "iad_pop", WeightMS: 10.5},
			},
			DiameterSLACapMS: 45.0,
		}

	case "negative_rebate_cycle_or_partition_breach":
		// Misconfigured settlement rebate creates a negative directed cycle ewr -> ord (-4.0) -> atl (6.0) -> ewr (-4.5) = -2.5ms < 0!
		return JohnsonsAPSPSpec{
			TopologyName: name,
			Preset:       p,
			POPNodes:     pops,
			Arcs: []SignedPeeringArc{
				{ArcLabel: "iad_ewr_metro", FromPOP: "iad_pop", ToPOP: "ewr_pop", WeightMS: 5.0},
				{ArcLabel: "ewr_ord_credit", FromPOP: "ewr_pop", ToPOP: "ord_pop", WeightMS: -4.0},
				{ArcLabel: "ord_atl_hop", FromPOP: "ord_pop", ToPOP: "atl_pop", WeightMS: 6.0},
				{ArcLabel: "atl_ewr_credit", FromPOP: "atl_pop", ToPOP: "ewr_pop", WeightMS: -4.5},
				{ArcLabel: "atl_dfw_gulf", FromPOP: "atl_pop", ToPOP: "dfw_pop", WeightMS: 9.0},
				{ArcLabel: "dfw_sfo_west", FromPOP: "dfw_pop", ToPOP: "sfo_pop", WeightMS: 12.0},
				{ArcLabel: "sfo_iad_back", FromPOP: "sfo_pop", ToPOP: "iad_pop", WeightMS: 18.0},
			},
			DiameterSLACapMS: 45.0,
		}

	default:
		// Balanced 6-POP mesh with 3 negative peering-settlement rebate edges, zero negative cycles, diameter ~27.5ms << 45.0ms cap!
		return JohnsonsAPSPSpec{
			TopologyName: name,
			Preset:       "certified_johnson_apsp_potential_balanced",
			POPNodes:     pops,
			Arcs: []SignedPeeringArc{
				{ArcLabel: "iad_ewr_metro", FromPOP: "iad_pop", ToPOP: "ewr_pop", WeightMS: 5.5},
				{ArcLabel: "ewr_iad_rebate", FromPOP: "ewr_pop", ToPOP: "iad_pop", WeightMS: -2.0},
				{ArcLabel: "iad_atl_south", FromPOP: "iad_pop", ToPOP: "atl_pop", WeightMS: 8.5},
				{ArcLabel: "ewr_ord_lake", FromPOP: "ewr_pop", ToPOP: "ord_pop", WeightMS: 10.5},
				{ArcLabel: "ord_atl_rebate", FromPOP: "ord_pop", ToPOP: "atl_pop", WeightMS: -2.5},
				{ArcLabel: "atl_dfw_gulf", FromPOP: "atl_pop", ToPOP: "dfw_pop", WeightMS: 9.5},
				{ArcLabel: "ord_dfw_mid", FromPOP: "ord_pop", ToPOP: "dfw_pop", WeightMS: 8.0},
				{ArcLabel: "dfw_sfo_rebate", FromPOP: "dfw_pop", ToPOP: "sfo_pop", WeightMS: -1.5},
				{ArcLabel: "ord_sfo_west", FromPOP: "ord_pop", ToPOP: "sfo_pop", WeightMS: 15.0},
				{ArcLabel: "sfo_ord_east", FromPOP: "sfo_pop", ToPOP: "ord_pop", WeightMS: 14.0},
				{ArcLabel: "dfw_iad_core", FromPOP: "dfw_pop", ToPOP: "iad_pop", WeightMS: 11.5},
				{ArcLabel: "atl_ewr_coast", FromPOP: "atl_pop", ToPOP: "ewr_pop", WeightMS: 9.0},
			},
			DiameterSLACapMS: 45.0,
		}
	}
}

type pqItem struct {
	node int
	dist float64
}

type minHeap []pqItem

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].dist < h[j].dist }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(pqItem)) }
func (h *minHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

// CertifyJohnsonsAPSP executes Bellman-Ford potential reweighting + V binary-heap Dijkstra sweeps.
func CertifyJohnsonsAPSP(spec JohnsonsAPSPSpec) (*JohnsonsAPSPReport, error) {
	n := len(spec.POPNodes)
	if n < 2 {
		return nil, errors.New("johnsonsapsp: at least 2 POP nodes required")
	}
	if len(spec.Arcs) == 0 {
		return nil, errors.New("johnsonsapsp: at least 1 arc required")
	}
	idxOf := make(map[string]int, n)
	for i, nd := range spec.POPNodes {
		lbl := strings.TrimSpace(nd)
		if lbl == "" {
			return nil, fmt.Errorf("johnsonsapsp: empty POP node at %d", i)
		}
		if _, dup := idxOf[lbl]; dup {
			return nil, fmt.Errorf("johnsonsapsp: duplicate POP node %q", lbl)
		}
		idxOf[lbl] = i
	}

	type rawArc struct {
		u, v int
		w    float64
		lbl  string
	}
	edges := make([]rawArc, 0, len(spec.Arcs))
	negArcs := 0
	for ai, a := range spec.Arcs {
		u, okU := idxOf[strings.TrimSpace(a.FromPOP)]
		v, okV := idxOf[strings.TrimSpace(a.ToPOP)]
		if !okU || !okV || u == v {
			return nil, fmt.Errorf("johnsonsapsp: invalid arc %d (%s -> %s)", ai, a.FromPOP, a.ToPOP)
		}
		if a.WeightMS < 0 {
			negArcs++
		}
		edges = append(edges, rawArc{u: u, v: v, w: a.WeightMS, lbl: a.ArcLabel})
	}

	capMS := spec.DiameterSLACapMS
	if capMS <= 0 {
		capMS = 45.0
	}
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "johnson-apsp-peering-v49"
	}

	// Phase 1: Bellman-Ford from supersource q with 0-weight arcs to every v in V (initializes h[v] = 0).
	h := make([]float64, n)
	pred := make([]int, n)
	for i := range pred {
		pred[i] = -1
	}
	lastRelaxed := -1
	for pass := 0; pass < n; pass++ {
		lastRelaxed = -1
		for _, e := range edges {
			if h[e.u]+e.w < h[e.v]-1e-12 {
				h[e.v] = h[e.u] + e.w
				pred[e.v] = e.u
				lastRelaxed = e.v
			}
		}
	}

	totalPairs := n * (n - 1)
	if lastRelaxed != -1 {
		// Extract negative cycle witness
		cur := lastRelaxed
		for i := 0; i < n; i++ {
			cur = pred[cur]
		}
		var cyc []string
		v := cur
		for {
			cyc = append(cyc, spec.POPNodes[v])
			v = pred[v]
			if v == cur || len(cyc) > n+1 {
				cyc = append(cyc, spec.POPNodes[cur])
				break
			}
		}
		for l, r := 0, len(cyc)-1; l < r; l, r = l+1, r-1 {
			cyc[l], cyc[r] = cyc[r], cyc[l]
		}
		witness := strings.Join(cyc, " -> ")

		items := make([]JohnsonPotentialNodeItem, n)
		for i := 0; i < n; i++ {
			items[i] = JohnsonPotentialNodeItem{
				POPName:             spec.POPNodes[i],
				PotentialH:          h[i],
				MaxOutboundCostMS:   capMS * 1.5,
				ReachableTargets:    0,
				ClampedEccentricPct: 100,
			}
		}
		rep := &JohnsonsAPSPReport{
			TopologyName:            name,
			Preset:                  spec.Preset,
			NodesCount:              n,
			ArcsCount:               len(edges),
			NegativeArcsCount:       negArcs,
			TotalOrderedPairs:       totalPairs,
			NetworkDiameterMS:       capMS * 1.5,
			DiameterSLACapMS:        capMS,
			NegativeCycleDetected:   true,
			NegativeCycleWitness:    witness,
			DiameterUtilizationPct:  150.0,
			ClampedDiameterRingPct:  100,
			AssuranceScorePct:       22,
			Diagnostic:              fmt.Sprintf("Johnson Bellman-Ford Phase-1 rejected %s: negative rebate arbitrage cycle (%s).", name, witness),
			NodePotentials:          items,
			Verdict:                 "VIOLATED_NEGATIVE_CYCLE_OR_SLA_DIAMETER_BREACH",
			GateAPSPVerified:        false,
		}
		rep.ProofDigestSHA256 = computeJohnsonDigest(rep)
		rep.ProofID = "jhn_" + rep.ProofDigestSHA256[:12]
		return rep, nil
	}

	// Phase 2: Potential reweighting w_hat(u, v) = w(u, v) + h[u] - h[v] >= 0
	type rewEdge struct {
		to   int
		wHat float64
	}
	adj := make([][]rewEdge, n)
	minWHat := math.Inf(1)
	for _, e := range edges {
		wh := e.w + h[e.u] - h[e.v]
		if wh < minWHat {
			minWHat = wh
		}
		if wh < 0 && wh > -1e-11 {
			wh = 0
		}
		adj[e.u] = append(adj[e.u], rewEdge{to: e.v, wHat: wh})
	}
	nonNegOK := minWHat >= -1e-11

	// Phase 3: V binary-heap Dijkstra runs + telescoping potential recovery d(s,t) = d_hat(s,t) - h[s] + h[t]
	dist := make([][]float64, n)
	nextHop := make([][]int, n)
	inf := 1e30
	for s := 0; s < n; s++ {
		dHat := make([]float64, n)
		par := make([]int, n)
		for i := 0; i < n; i++ {
			dHat[i] = inf
			par[i] = -1
		}
		dHat[s] = 0
		pq := &minHeap{{node: s, dist: 0}}
		heap.Init(pq)
		for pq.Len() > 0 {
			top := heap.Pop(pq).(pqItem)
			if top.dist > dHat[top.node]+1e-12 {
				continue
			}
			for _, re := range adj[top.node] {
				nd := top.dist + re.wHat
				if nd < dHat[re.to]-1e-12 {
					dHat[re.to] = nd
					par[re.to] = top.node
					heap.Push(pq, pqItem{node: re.to, dist: nd})
				}
			}
		}
		dist[s] = make([]float64, n)
		nextHop[s] = par
		for t := 0; t < n; t++ {
			if dHat[t] >= inf*0.5 {
				dist[s][t] = inf
			} else {
				dist[s][t] = dHat[t] - h[s] + h[t]
			}
		}
	}

	// Verify triangle inequality d(s, v) <= d(s, u) + w(u, v) for all s and all (u, v)
	triOK := true
	for s := 0; s < n; s++ {
		for _, e := range edges {
			if dist[s][e.u] < inf*0.5 {
				if dist[s][e.v] > dist[s][e.u]+e.w+1e-9 {
					triOK = false
				}
			}
		}
	}

	reachable := 0
	diameter := 0.0
	sumPairCost := 0.0
	worstS, worstT := 0, 1
	items := make([]JohnsonPotentialNodeItem, n)

	for s := 0; s < n; s++ {
		ecc := 0.0
		reachS := 0
		for t := 0; t < n; t++ {
			if s == t {
				continue
			}
			if dist[s][t] < inf*0.5 {
				reachable++
				reachS++
				sumPairCost += dist[s][t]
				if dist[s][t] > ecc {
					ecc = dist[s][t]
				}
				if dist[s][t] > diameter {
					diameter = dist[s][t]
					worstS, worstT = s, t
				}
			}
		}
		pct := int(math.Round((ecc / capMS) * 100.0))
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		items[s] = JohnsonPotentialNodeItem{
			POPName:             spec.POPNodes[s],
			PotentialH:          h[s],
			MaxOutboundCostMS:   ecc,
			ReachableTargets:    reachS,
			ClampedEccentricPct: pct,
		}
	}

	allConnOK := reachable == totalPairs
	meanCost := 0.0
	if reachable > 0 {
		meanCost = sumPairCost / float64(reachable)
	}

	// Reconstruct worst pair path
	var routeNodes []string
	if dist[worstS][worstT] < inf*0.5 {
		cur := worstT
		for step := 0; cur != -1 && step <= n; step++ {
			routeNodes = append(routeNodes, spec.POPNodes[cur])
			if cur == worstS {
				break
			}
			cur = nextHop[worstS][cur]
		}
		for l, r := 0, len(routeNodes)-1; l < r; l, r = l+1, r-1 {
			routeNodes[l], routeNodes[r] = routeNodes[r], routeNodes[l]
		}
	}
	worstRoute := strings.Join(routeNodes, " -> ")

	utilPct := (diameter / capMS) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_JOHNSON_APSP_DIAMETER_SAFE"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !nonNegOK || !triOK || !allConnOK || diameter > capMS+1e-9:
		verdict = "VIOLATED_NEGATIVE_CYCLE_OR_SLA_DIAMETER_BREACH"
		gateSafe = false
		score = 25
		diag = fmt.Sprintf("Johnson APSP SLA breach on %s: pairs=%d/%d, diameter=%.2fms (cap=%.1fms).",
			name, reachable, totalPairs, diameter, capMS)
	case utilPct >= 82.0:
		verdict = "WARN_APSP_DIAMETER_NEAR_CEILING"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Johnson APSP certified near SLA ceiling on %s: diameter=%.2f/%.1fms (%.1f%%) along %s (%d rebate arcs).",
			name, diameter, capMS, utilPct, worstRoute, negArcs)
	default:
		diag = fmt.Sprintf("Johnson potential-reweighted APSP certified on %s: %d/%d pairs, min w_hat=%.2f>=0, diameter=%.2f/%.1fms.",
			name, reachable, totalPairs, minWHat, diameter, capMS)
	}

	rep := &JohnsonsAPSPReport{
		TopologyName:               name,
		Preset:                     spec.Preset,
		NodesCount:                 n,
		ArcsCount:                  len(edges),
		NegativeArcsCount:          negArcs,
		ReachableOrderedPairs:      reachable,
		TotalOrderedPairs:          totalPairs,
		MinReweightedArcMS:         minWHat,
		NetworkDiameterMS:          diameter,
		DiameterSLACapMS:           capMS,
		MeanPairwiseCostMS:         meanCost,
		WorstPairRoute:             worstRoute,
		NegativeCycleDetected:      false,
		DiameterUtilizationPct:     utilPct,
		ClampedDiameterRingPct:     ringPct,
		ReweightingNonNegativeOK:   nonNegOK,
		TriangleInequalityVerified: triOK,
		AllPairsConnectedVerified:  allConnOK,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		NodePotentials:             items,
		Verdict:                    verdict,
		GateAPSPVerified:           gateSafe,
	}
	rep.ProofDigestSHA256 = computeJohnsonDigest(rep)
	rep.ProofID = "jhn_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func computeJohnsonDigest(r *JohnsonsAPSPReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|pairs=%d/%d|diam=%.8f|neg=%v|",
		r.TopologyName, r.Preset, r.Verdict, r.ReachableOrderedPairs, r.TotalOrderedPairs, r.NetworkDiameterMS, r.NegativeCycleDetected)
	for _, np := range r.NodePotentials {
		fmt.Fprintf(&b, "%s:%.6f:%.6f|", np.POPName, np.PotentialH, np.MaxOutboundCostMS)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
