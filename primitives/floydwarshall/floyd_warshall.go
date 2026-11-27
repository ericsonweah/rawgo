// Package floydwarshall implements Floyd-Warshall-Kleene O(V^3) all-pairs
// transitive latency closure over the min-plus tropical semiring, canonical
// next-hop routing table reconstruction, triangle-inequality metric auditing,
// and negative diagonal cycle-trace witness extraction using only the Go stdlib.
package floydwarshall

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// DirectedLatencyEdge models a directed inter-region link (u -> v) with signed latency/drift weight (ms).
type DirectedLatencyEdge struct {
	FromNode string  `json:"from_node"`
	ToNode   string  `json:"to_node"`
	WeightMS float64 `json:"weight_ms"`
}

// FloydWarshallSpec configures an all-pairs tropical transitive closure run.
type FloydWarshallSpec struct {
	ClosureName       string                `json:"closure_name"`
	Preset            string                `json:"preset"`
	Nodes             []string              `json:"nodes"`
	Edges             []DirectedLatencyEdge `json:"edges"`
	DiameterBudgetMS  float64               `json:"diameter_budget_ms"`
	WarnDiameterRatio float64               `json:"warn_diameter_ratio"`
}

// FloydRegionEccentricity summarizes one region's out/in eccentricity and tropical diagonal trace.
type FloydRegionEccentricity struct {
	RegionName        string  `json:"region_name"`
	OutEccentricityMS float64 `json:"out_eccentricity_ms"`
	InEccentricityMS  float64 `json:"in_eccentricity_ms"`
	DiagonalTraceMS   float64 `json:"diagonal_trace_ms"`
	FarthestPeer      string  `json:"farthest_peer"`
	NextHopTowardPeer string  `json:"next_hop_toward_peer"`
	ClampedEccBarPct  int     `json:"clamped_ecc_bar_pct"`
}

// FloydWarshallReport holds the certified tropical closure, diameter path, and negative-trace witness.
type FloydWarshallReport struct {
	ProofID                     string                    `json:"proof_id"`
	ClosureName                 string                    `json:"closure_name"`
	Preset                      string                    `json:"preset"`
	NodesCount                  int                       `json:"nodes_count"`
	EdgesCount                  int                       `json:"edges_count"`
	OrderedPairsTotal           int                       `json:"ordered_pairs_total"`
	ReachablePairsCount         int                       `json:"reachable_pairs_count"`
	RelaxationsCount            int                       `json:"relaxations_count"`
	NetworkDiameterMS           float64                   `json:"network_diameter_ms"`
	DiameterBudgetMS            float64                   `json:"diameter_budget_ms"`
	MaxRoundTripAsymmetryMS     float64                   `json:"max_round_trip_asymmetry_ms"`
	MinDiagonalTraceMS          float64                   `json:"min_diagonal_trace_ms"`
	MaxTriangleSlackViolationMS float64                   `json:"max_triangle_slack_violation_ms"`
	DiameterUtilizationPct      float64                   `json:"diameter_utilization_pct"`
	ClampedDiameterRingPct      int                       `json:"clamped_diameter_ring_pct"`
	DiameterPairLabel           string                    `json:"diameter_pair_label"`
	DiameterCanonicalPath       []string                  `json:"diameter_canonical_path"`
	NegativeTraceWitness        []string                  `json:"negative_trace_witness,omitempty"`
	DiagonalNonNegativeVerified bool                      `json:"diagonal_non_negative_verified"`
	TriangleInequalityVerified  bool                      `json:"triangle_inequality_verified"`
	AllPairsStronglyConnected   bool                      `json:"all_pairs_strongly_connected"`
	AssuranceScorePct           int                       `json:"assurance_score_pct"`
	Diagnostic                  string                    `json:"diagnostic"`
	RegionEccentricities        []FloydRegionEccentricity `json:"region_eccentricities"`
	Verdict                     string                    `json:"verdict"`
	GateMetric                  bool                      `json:"gate_metric"`
	ProofDigestSHA256           string                    `json:"proof_digest_sha256"`
}

// PresetFloydWarshallSpec returns one of three canonical inter-region tropical closure presets.
func PresetFloydWarshallSpec(preset, closureName string) FloydWarshallSpec {
	name := strings.TrimSpace(closureName)
	if name == "" {
		name = "floydwarshall-tropical-mesh-v44"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_floyd_warshall_all_pairs_metric"
	}

	nodes := []string{
		"iad_us_east",
		"ord_us_central",
		"sfo_us_west",
		"lhr_eu_west",
		"fra_eu_central",
		"nrt_ap_east",
	}

	switch p {
	case "elevated_transitive_diameter_graze_warn":
		return FloydWarshallSpec{
			ClosureName:       name,
			Preset:            p,
			Nodes:             nodes,
			DiameterBudgetMS:  90.0,
			WarnDiameterRatio: 0.85,
			Edges: []DirectedLatencyEdge{
				{FromNode: "iad_us_east", ToNode: "ord_us_central", WeightMS: 11.5},
				{FromNode: "ord_us_central", ToNode: "iad_us_east", WeightMS: 11.5},
				{FromNode: "ord_us_central", ToNode: "sfo_us_west", WeightMS: 22.0},
				{FromNode: "sfo_us_west", ToNode: "ord_us_central", WeightMS: 22.0},
				{FromNode: "iad_us_east", ToNode: "lhr_eu_west", WeightMS: 33.0},
				{FromNode: "lhr_eu_west", ToNode: "iad_us_east", WeightMS: 33.0},
				{FromNode: "lhr_eu_west", ToNode: "fra_eu_central", WeightMS: 9.5},
				{FromNode: "fra_eu_central", ToNode: "lhr_eu_west", WeightMS: 9.5},
				// Trans-Pacific & Eurasian routes degraded -> lhr/iad -> nrt reaches 82.5ms (within [76.5ms, 90.0ms] warn band)
				{FromNode: "sfo_us_west", ToNode: "nrt_ap_east", WeightMS: 49.0},
				{FromNode: "nrt_ap_east", ToNode: "sfo_us_west", WeightMS: 49.0},
				{FromNode: "fra_eu_central", ToNode: "nrt_ap_east", WeightMS: 73.0},
				{FromNode: "nrt_ap_east", ToNode: "fra_eu_central", WeightMS: 73.0},
				{FromNode: "iad_us_east", ToNode: "sfo_us_west", WeightMS: 33.5},
				{FromNode: "sfo_us_west", ToNode: "iad_us_east", WeightMS: 33.5},
				{FromNode: "fra_eu_central", ToNode: "iad_us_east", WeightMS: 42.5},
				{FromNode: "iad_us_east", ToNode: "fra_eu_central", WeightMS: 42.5},
			},
		}

	case "tropical_diagonal_negative_trace_breach":
		return FloydWarshallSpec{
			ClosureName:       name,
			Preset:            p,
			Nodes:             nodes,
			DiameterBudgetMS:  90.0,
			WarnDiameterRatio: 0.85,
			Edges: []DirectedLatencyEdge{
				{FromNode: "iad_us_east", ToNode: "ord_us_central", WeightMS: 11.0},
				{FromNode: "ord_us_central", ToNode: "iad_us_east", WeightMS: 11.0},
				{FromNode: "ord_us_central", ToNode: "sfo_us_west", WeightMS: 19.0},
				{FromNode: "sfo_us_west", ToNode: "ord_us_central", WeightMS: 19.0},
				// Closed negative clock-skew / BGP arbitrage loop: iad -> lhr (+5.5) -> fra (+4.0) -> iad (-13.5) => sum = -4.0ms
				{FromNode: "iad_us_east", ToNode: "lhr_eu_west", WeightMS: 5.5},
				{FromNode: "lhr_eu_west", ToNode: "fra_eu_central", WeightMS: 4.0},
				{FromNode: "fra_eu_central", ToNode: "iad_us_east", WeightMS: -13.5},
				{FromNode: "sfo_us_west", ToNode: "nrt_ap_east", WeightMS: 31.0},
				{FromNode: "nrt_ap_east", ToNode: "sfo_us_west", WeightMS: 31.0},
			},
		}

	default:
		return FloydWarshallSpec{
			ClosureName:       name,
			Preset:            "certified_floyd_warshall_all_pairs_metric",
			Nodes:             nodes,
			DiameterBudgetMS:  90.0,
			WarnDiameterRatio: 0.85,
			Edges: []DirectedLatencyEdge{
				{FromNode: "iad_us_east", ToNode: "ord_us_central", WeightMS: 10.5},
				{FromNode: "ord_us_central", ToNode: "iad_us_east", WeightMS: 10.5},
				{FromNode: "ord_us_central", ToNode: "sfo_us_west", WeightMS: 18.5},
				{FromNode: "sfo_us_west", ToNode: "ord_us_central", WeightMS: 18.5},
				{FromNode: "iad_us_east", ToNode: "sfo_us_west", WeightMS: 27.0},
				{FromNode: "sfo_us_west", ToNode: "iad_us_east", WeightMS: 27.0},
				{FromNode: "iad_us_east", ToNode: "lhr_eu_west", WeightMS: 29.0},
				{FromNode: "lhr_eu_west", ToNode: "iad_us_east", WeightMS: 29.0},
				{FromNode: "lhr_eu_west", ToNode: "fra_eu_central", WeightMS: 8.0},
				{FromNode: "fra_eu_central", ToNode: "lhr_eu_west", WeightMS: 8.0},
				{FromNode: "sfo_us_west", ToNode: "nrt_ap_east", WeightMS: 32.0},
				{FromNode: "nrt_ap_east", ToNode: "sfo_us_west", WeightMS: 32.0},
				{FromNode: "fra_eu_central", ToNode: "nrt_ap_east", WeightMS: 54.0},
				{FromNode: "nrt_ap_east", ToNode: "fra_eu_central", WeightMS: 54.0},
			},
		}
	}
}

// ComputeFloydWarshallClosure computes the O(V^3) tropical min-plus transitive closure and certifies metric properties.
func ComputeFloydWarshallClosure(spec FloydWarshallSpec) (*FloydWarshallReport, error) {
	v := len(spec.Nodes)
	if v < 2 {
		return nil, errors.New("floydwarshall: at least 2 nodes required")
	}
	if len(spec.Edges) == 0 {
		return nil, errors.New("floydwarshall: at least 1 directed edge required")
	}
	budget := spec.DiameterBudgetMS
	if budget <= 0 {
		budget = 90.0
	}
	warnRatio := spec.WarnDiameterRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.85
	}

	idxOf := make(map[string]int, v)
	for i, raw := range spec.Nodes {
		nm := strings.TrimSpace(raw)
		if nm == "" {
			return nil, fmt.Errorf("floydwarshall: empty node name at index %d", i)
		}
		if _, dup := idxOf[nm]; dup {
			return nil, fmt.Errorf("floydwarshall: duplicate node %q", nm)
		}
		idxOf[nm] = i
	}

	inf := 1e15
	dist := make([][]float64, v)
	next := make([][]int, v)
	for i := 0; i < v; i++ {
		dist[i] = make([]float64, v)
		next[i] = make([]int, v)
		for j := 0; j < v; j++ {
			if i == j {
				dist[i][j] = 0
				next[i][j] = i
			} else {
				dist[i][j] = inf
				next[i][j] = -1
			}
		}
	}

	for _, e := range spec.Edges {
		u, okU := idxOf[strings.TrimSpace(e.FromNode)]
		wIdx, okV := idxOf[strings.TrimSpace(e.ToNode)]
		if !okU || !okV {
			return nil, fmt.Errorf("floydwarshall: unknown endpoint in (%q -> %q)", e.FromNode, e.ToNode)
		}
		if math.IsNaN(e.WeightMS) || math.IsInf(e.WeightMS, 0) {
			return nil, errors.New("floydwarshall: non-finite edge weight")
		}
		if e.WeightMS < dist[u][wIdx] {
			dist[u][wIdx] = e.WeightMS
			next[u][wIdx] = wIdx
		}
	}

	// Floyd-Warshall-Kleene O(V^3) min-plus relaxation
	relaxations := 0
	for k := 0; k < v; k++ {
		for i := 0; i < v; i++ {
			if dist[i][k] >= inf*0.5 {
				continue
			}
			for j := 0; j < v; j++ {
				if dist[k][j] >= inf*0.5 {
					continue
				}
				cand := dist[i][k] + dist[k][j]
				if cand < dist[i][j]-1e-11 {
					dist[i][j] = cand
					next[i][j] = next[i][k]
					relaxations++
				}
			}
		}
	}

	minDiag := 0.0
	negDiagNode := -1
	for i := 0; i < v; i++ {
		if dist[i][i] < minDiag {
			minDiag = dist[i][i]
			negDiagNode = i
		}
	}
	diagNonNeg := minDiag >= -1e-9

	var negWitness []string
	if !diagNonNeg && negDiagNode >= 0 {
		// Reconstruct closed negative cycle witness starting from negDiagNode via next-hop pointers
		visited := make(map[int]int)
		seq := []int{negDiagNode}
		cur := next[negDiagNode][negDiagNode]
		for steps := 0; steps <= v+2 && cur >= 0; steps++ {
			if pos, seen := visited[cur]; seen {
				cyc := append([]int{}, seq[pos:]...)
				cyc = append(cyc, cur)
				for _, nodeIdx := range cyc {
					negWitness = append(negWitness, spec.Nodes[nodeIdx])
				}
				break
			}
			visited[cur] = len(seq)
			seq = append(seq, cur)
			if cur == negDiagNode {
				for _, nodeIdx := range seq {
					negWitness = append(negWitness, spec.Nodes[nodeIdx])
				}
				break
			}
			cur = next[cur][negDiagNode]
		}
		if len(negWitness) == 0 {
			negWitness = []string{spec.Nodes[negDiagNode], spec.Nodes[negDiagNode]}
		}
	}

	// Verify triangle inequality D_ij <= D_ik + D_kj across reachable triples when diagonal is non-negative
	maxTriSlack := 0.0
	if diagNonNeg {
		for i := 0; i < v; i++ {
			for k := 0; k < v; k++ {
				if dist[i][k] >= inf*0.5 {
					continue
				}
				for j := 0; j < v; j++ {
					if dist[k][j] >= inf*0.5 || dist[i][j] >= inf*0.5 {
						continue
					}
					viol := dist[i][j] - (dist[i][k] + dist[k][j])
					if viol > maxTriSlack {
						maxTriSlack = viol
					}
				}
			}
		}
	}
	triVerified := diagNonNeg && maxTriSlack <= 1e-8

	orderedPairs := v * (v - 1)
	reachablePairs := 0
	diameterMS := 0.0
	diamU, diamV := 0, 1
	maxAsym := 0.0

	eccs := make([]FloydRegionEccentricity, v)
	for i := 0; i < v; i++ {
		outEcc := 0.0
		inEcc := 0.0
		farPeer := spec.Nodes[(i+1)%v]
		nextHop := "unreachable"
		for j := 0; j < v; j++ {
			if i == j {
				continue
			}
			if dist[i][j] < inf*0.5 {
				reachablePairs++
				if dist[i][j] > outEcc {
					outEcc = dist[i][j]
					farPeer = spec.Nodes[j]
					if next[i][j] >= 0 {
						nextHop = spec.Nodes[next[i][j]]
					}
				}
				if dist[i][j] > diameterMS {
					diameterMS = dist[i][j]
					diamU = i
					diamV = j
				}
			}
			if dist[j][i] < inf*0.5 && dist[j][i] > inEcc {
				inEcc = dist[j][i]
			}
			if i < j && dist[i][j] < inf*0.5 && dist[j][i] < inf*0.5 {
				asym := math.Abs(dist[i][j] - dist[j][i])
				if asym > maxAsym {
					maxAsym = asym
				}
			}
		}
		barPct := clampInt(int(math.Round(100.0*math.Max(0, outEcc)/budget)), 0, 100)
		if !diagNonNeg && dist[i][i] < -1e-9 {
			barPct = 100
		}
		eccs[i] = FloydRegionEccentricity{
			RegionName:        spec.Nodes[i],
			OutEccentricityMS: roundTo(outEcc, 3),
			InEccentricityMS:  roundTo(inEcc, 3),
			DiagonalTraceMS:   roundTo(dist[i][i], 4),
			FarthestPeer:      farPeer,
			NextHopTowardPeer: nextHop,
			ClampedEccBarPct:  barPct,
		}
	}

	stronglyConnected := reachablePairs == orderedPairs
	var diamPath []string
	if diagNonNeg && dist[diamU][diamV] < inf*0.5 {
		cur := diamU
		diamPath = append(diamPath, spec.Nodes[cur])
		for steps := 0; steps < v && cur != diamV; steps++ {
			nxt := next[cur][diamV]
			if nxt < 0 {
				break
			}
			cur = nxt
			diamPath = append(diamPath, spec.Nodes[cur])
		}
	}
	diamLabel := fmt.Sprintf("%s -> %s", spec.Nodes[diamU], spec.Nodes[diamV])

	utilPct := 100.0 * diameterMS / budget
	if !diagNonNeg || !stronglyConnected {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !diagNonNeg:
		verdict = "VIOLATED_TROPICAL_DIAGONAL_NEGATIVE_TRACE"
		gateOK = false
		score = 12
		diag = fmt.Sprintf("Tropical diagonal trace D_ii=%.2fms < 0 detected on closed negative cycle (%s); Kleene closure diverges.",
			minDiag, strings.Join(negWitness, " -> "))
	case !stronglyConnected || diameterMS > budget:
		verdict = "VIOLATED_TROPICAL_DIAGONAL_NEGATIVE_TRACE"
		gateOK = false
		score = 22
		diag = fmt.Sprintf("All-pairs transitive closure breached SLA: reachable=%d/%d pairs, diameter=%.1fms (budget=%.1fms).",
			reachablePairs, orderedPairs, diameterMS, budget)
	case diameterMS >= warnRatio*budget:
		verdict = "WARN_ALL_PAIRS_DIAMETER_NEAR_BUDGET"
		gateOK = true
		score = 78
		diag = fmt.Sprintf("All-pairs tropical closure valid (D_ii=0), but transitive diameter %.1fms (%s) grazes %.1fms SLA budget.",
			diameterMS, diamLabel, budget)
	default:
		verdict = "CERTIFIED_FLOYD_WARSHALL_ALL_PAIRS_METRIC"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Floyd-Warshall all-pairs metric across %d/%d pairs: diameter=%.1fms <= %.1fms (%s), D_ii=0, triangle slack=%.1e.",
			reachablePairs, orderedPairs, diameterMS, budget, diamLabel, maxTriSlack)
	}

	rep := &FloydWarshallReport{
		ClosureName:                 strings.TrimSpace(spec.ClosureName),
		Preset:                      strings.TrimSpace(spec.Preset),
		NodesCount:                  v,
		EdgesCount:                  len(spec.Edges),
		OrderedPairsTotal:           orderedPairs,
		ReachablePairsCount:         reachablePairs,
		RelaxationsCount:            relaxations,
		NetworkDiameterMS:           roundTo(diameterMS, 3),
		DiameterBudgetMS:            roundTo(budget, 3),
		MaxRoundTripAsymmetryMS:     roundTo(maxAsym, 3),
		MinDiagonalTraceMS:          roundTo(minDiag, 4),
		MaxTriangleSlackViolationMS: maxTriSlack,
		DiameterUtilizationPct:      roundTo(utilPct, 2),
		ClampedDiameterRingPct:      ringPct,
		DiameterPairLabel:           diamLabel,
		DiameterCanonicalPath:       diamPath,
		NegativeTraceWitness:        negWitness,
		DiagonalNonNegativeVerified: diagNonNeg,
		TriangleInequalityVerified:  triVerified,
		AllPairsStronglyConnected:   stronglyConnected,
		AssuranceScorePct:           score,
		Diagnostic:                  diag,
		RegionEccentricities:        eccs,
		Verdict:                     verdict,
		GateMetric:                  gateOK,
	}
	if rep.ClosureName == "" {
		rep.ClosureName = "floydwarshall-tropical-mesh-v44"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "fwk_" + rep.ProofDigestSHA256[:12]
	return rep, nil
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

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
