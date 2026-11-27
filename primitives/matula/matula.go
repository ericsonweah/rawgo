// Package matula implements D. W. Matula's (SODA, 1993) linear-time (2 + epsilon)
// edge-connectivity & sparse forest contraction certifier (518th standalone RawGo primitive).
//
// Zero external dependencies; zero sibling RawGo primitive imports.
package matula

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks matula as the 518th standalone RawGo primitive.
const PrimitiveOrdinal = 518

// Verdict constants for Matula (1993) (2+epsilon) edge-connectivity certification.
const (
	VerdictCertifiedMatulaResilient = "CERTIFIED_MATULA_EDGE_CONNECTIVITY"
	VerdictWarnMatulaMargin         = "WARN_MATULA_CONNECTIVITY_MARGIN"
	VerdictCriticalMatulaPartition  = "CRITICAL_MATULA_PARTITION_RISK"
)

// MatulaEdge defines an undirected capacitated link in Gbps.
type MatulaEdge struct {
	NodeU        string `json:"node_u"`
	NodeV        string `json:"node_v"`
	CapacityGbps int    `json:"capacity_gbps"`
}

// MatulaSpec configures a Matula (1993) (2+epsilon) edge-connectivity certification run.
type MatulaSpec struct {
	TopologyName            string       `json:"topology_name"`
	Preset                  string       `json:"preset"`
	Epsilon                 float64      `json:"epsilon"`
	MinResilienceTargetGbps int          `json:"min_resilience_target_gbps"`
	Edges                   []MatulaEdge `json:"edges"`
}

// MatulaPhaseAudit captures one sparse-forest bulk contraction phase.
type MatulaPhaseAudit struct {
	PhaseIndex              int     `json:"phase_index"`
	ActiveSupernodesBefore  int     `json:"active_supernodes_before"`
	ActiveSupernodesAfter   int     `json:"active_supernodes_after"`
	MinDegreeInPhaseGbps    int     `json:"min_degree_in_phase_gbps"`
	ThresholdTauGbps        float64 `json:"threshold_tau_gbps"`
	ForestsExtractedCount   int     `json:"forests_extracted_count"`
	BulkPairsContracted     int     `json:"bulk_pairs_contracted"`
	CandidateUpperCutGbps   int     `json:"candidate_upper_cut_gbps"`
}

// MatulaReport summarizes a certified Matula (1993) (2+epsilon) edge-connectivity run.
type MatulaReport struct {
	ProofID                        string             `json:"proof_id"`
	PrimitiveOrdinal               int                `json:"primitive_ordinal"`
	TopologyName                   string             `json:"topology_name"`
	Preset                         string             `json:"preset"`
	VerticesCount                  int                `json:"vertices_count"`
	UndirectedEdgesCount           int                `json:"undirected_edges_count"`
	Epsilon                        float64            `json:"epsilon"`
	TheoreticalFactorBound         float64            `json:"theoretical_factor_bound"`
	ContractionPhasesCount         int                `json:"contraction_phases_count"`
	TotalForestsPacked             int                `json:"total_forests_packed"`
	MinVertexDegreeGbps            int                `json:"min_vertex_degree_gbps"`
	MatulaLowerBoundGbps           int                `json:"matula_lower_bound_gbps"`
	MatulaUpperCutGbps             int                `json:"matula_upper_cut_gbps"`
	EdmondsKarpExactMinCutGbps     int                `json:"edmonds_karp_exact_min_cut_gbps"`
	ObservedApproxRatio            float64            `json:"observed_approx_ratio"`
	MinResilienceTargetGbps        int                `json:"min_resilience_target_gbps"`
	PartitionSideA                 []string           `json:"partition_side_a"`
	PartitionSideB                 []string           `json:"partition_side_b"`
	CrossingCutEdges               []MatulaEdge       `json:"crossing_cut_edges"`
	PhaseAudits                    []MatulaPhaseAudit `json:"phase_audits"`
	RiskUtilizationPct             float64            `json:"risk_utilization_pct"`
	ClampedRiskRingPct             int                `json:"clamped_risk_ring_pct"`
	TwoPlusEpsilonBoundVerifiedOK  bool               `json:"two_plus_epsilon_bound_verified_ok"`
	LowerUpperSandwichVerifiedOK   bool               `json:"lower_upper_sandwich_verified_ok"`
	CutPartitionCapacityVerifiedOK bool               `json:"cut_partition_capacity_verified_ok"`
	AssuranceScorePct              int                `json:"assurance_score_pct"`
	Diagnostic                     string             `json:"diagnostic"`
	Verdict                        string             `json:"verdict"`
	GateMatulaSafe                 bool               `json:"gate_matula_safe"`
	ProofDigestSHA256              string             `json:"proof_digest_sha256"`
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
	if ra > rb {
		ra, rb = rb, ra
	}
	d.p[rb] = ra
	return true
}

func edmondsKarpPairMinCut(n int, capMat [][]int, src, sink int) int {
	res := make([][]int, n)
	for i := 0; i < n; i++ {
		res[i] = append([]int(nil), capMat[i]...)
	}
	flow := 0
	parent := make([]int, n)
	for {
		for i := range parent {
			parent[i] = -1
		}
		parent[src] = src
		q := []int{src}
		for len(q) > 0 && parent[sink] == -1 {
			u := q[0]
			q = q[1:]
			for v := 0; v < n; v++ {
				if parent[v] == -1 && res[u][v] > 0 {
					parent[v] = u
					q = append(q, v)
				}
			}
		}
		if parent[sink] == -1 {
			break
		}
		aug := math.MaxInt
		for v := sink; v != src; v = parent[v] {
			u := parent[v]
			if res[u][v] < aug {
				aug = res[u][v]
			}
		}
		for v := sink; v != src; v = parent[v] {
			u := parent[v]
			res[u][v] -= aug
			res[v][u] += aug
		}
		flow += aug
	}
	return flow
}

// CertifyMatula executes Matula's (1993) (2+epsilon) sparse-forest contraction algorithm
// and verifies the resulting cut sandwich against an exact global Edmonds-Karp oracle.
func CertifyMatula(spec MatulaSpec) (*MatulaReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "matula-overlay-mesh"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "certified_matula_resilient"
	}
	eps := spec.Epsilon
	if eps <= 0 || eps > 2.0 {
		eps = 0.25
	}
	targetGbps := spec.MinResilienceTargetGbps
	if targetGbps <= 0 {
		targetGbps = 40
	}
	if len(spec.Edges) == 0 {
		return nil, errors.New("matula: at least one undirected edge is required")
	}

	nodeSet := make(map[string]bool)
	for _, e := range spec.Edges {
		u := strings.TrimSpace(e.NodeU)
		v := strings.TrimSpace(e.NodeV)
		if u == "" || v == "" || u == v || e.CapacityGbps <= 0 {
			return nil, fmt.Errorf("matula: invalid edge (%q, %q, %d)", u, v, e.CapacityGbps)
		}
		nodeSet[u] = true
		nodeSet[v] = true
	}
	nodes := make([]string, 0, len(nodeSet))
	for k := range nodeSet {
		nodes = append(nodes, k)
	}
	sort.Strings(nodes)
	n := len(nodes)
	if n < 2 {
		return nil, errors.New("matula: topology requires at least 2 vertices")
	}
	idxOf := make(map[string]int, n)
	for i, nd := range nodes {
		idxOf[nd] = i
	}

	origCap := make([][]int, n)
	for i := 0; i < n; i++ {
		origCap[i] = make([]int, n)
	}
	for _, e := range spec.Edges {
		u := idxOf[strings.TrimSpace(e.NodeU)]
		v := idxOf[strings.TrimSpace(e.NodeV)]
		origCap[u][v] += e.CapacityGbps
		origCap[v][u] += e.CapacityGbps
	}

	// Verify graph connectivity first
	vis := make([]bool, n)
	bfs := []int{0}
	vis[0] = true
	seenCnt := 1
	for len(bfs) > 0 {
		u := bfs[0]
		bfs = bfs[1:]
		for v := 0; v < n; v++ {
			if !vis[v] && origCap[u][v] > 0 {
				vis[v] = true
				seenCnt++
				bfs = append(bfs, v)
			}
		}
	}
	if seenCnt != n {
		return nil, errors.New("matula: input graph must be connected")
	}

	minDegInit := math.MaxInt
	bestCut := math.MaxInt
	bestMask := make([]bool, n)
	for u := 0; u < n; u++ {
		deg := 0
		for v := 0; v < n; v++ {
			deg += origCap[u][v]
		}
		if deg < minDegInit {
			minDegInit = deg
		}
		if deg < bestCut {
			bestCut = deg
			for k := range bestMask {
				bestMask[k] = false
			}
			bestMask[u] = true
		}
	}

	// Supernode membership across Matula contraction phases
	members := make([][]int, n)
	for i := 0; i < n; i++ {
		members[i] = []int{i}
	}
	curCap := make([][]int, n)
	for i := 0; i < n; i++ {
		curCap[i] = append([]int(nil), origCap[i]...)
	}

	updateBestFromSupernode := func(memberships [][]int, sIdx, deg int) {
		if deg < bestCut && len(memberships[sIdx]) > 0 && len(memberships[sIdx]) < n {
			bestCut = deg
			for k := range bestMask {
				bestMask[k] = false
			}
			for _, origV := range memberships[sIdx] {
				bestMask[origV] = true
			}
		}
	}

	var phases []MatulaPhaseAudit
	totalForests := 0
	phaseIdx := 0

	for len(members) > 2 {
		phaseIdx++
		kActive := len(members)

		minDegPhase := math.MaxInt
		for i := 0; i < kActive; i++ {
			deg := 0
			for j := 0; j < kActive; j++ {
				deg += curCap[i][j]
			}
			if deg < minDegPhase {
				minDegPhase = deg
			}
			updateBestFromSupernode(members, i, deg)
		}

		tau := float64(bestCut) / (2.0 + eps)

		// Extract Maximum-Capacity Spanning Forests on remaining capacities until
		// accumulated pair connectivity exceeds tau or capacities are exhausted.
		rem := make([][]int, kActive)
		pairPacked := make([][]int, kActive)
		for i := 0; i < kActive; i++ {
			rem[i] = append([]int(nil), curCap[i]...)
			pairPacked[i] = make([]int, kActive)
		}

		forestsInPhase := 0
		type wEdge struct {
			u, v, w int
		}
		for {
			var cand []wEdge
			for i := 0; i < kActive; i++ {
				for j := i + 1; j < kActive; j++ {
					if rem[i][j] > 0 {
						cand = append(cand, wEdge{u: i, v: j, w: rem[i][j]})
					}
				}
			}
			if len(cand) == 0 {
				break
			}
			sort.Slice(cand, func(a, b int) bool {
				if cand[a].w != cand[b].w {
					return cand[a].w > cand[b].w
				}
				if cand[a].u != cand[b].u {
					return cand[a].u < cand[b].u
				}
				return cand[a].v < cand[b].v
			})

			uf := newDSU(kActive)
			var forest []wEdge
			delta := math.MaxInt
			for _, ce := range cand {
				if uf.union(ce.u, ce.v) {
					forest = append(forest, ce)
					if ce.w < delta {
						delta = ce.w
					}
				}
			}
			if len(forest) == 0 {
				break
			}
			forestsInPhase++
			totalForests++
			for _, fe := range forest {
				rem[fe.u][fe.v] -= delta
				rem[fe.v][fe.u] -= delta
			}
			for i := 0; i < kActive; i++ {
				ri := uf.find(i)
				for j := i + 1; j < kActive; j++ {
					if uf.find(j) == ri {
						pairPacked[i][j] += delta
						pairPacked[j][i] += delta
					}
				}
			}

			// Stop early once we already have bulk contractions above tau and enough forests
			hasContractible := false
			for i := 0; i < kActive && !hasContractible; i++ {
				for j := i + 1; j < kActive; j++ {
					if float64(pairPacked[i][j]) > tau {
						hasContractible = true
						break
					}
				}
			}
			if hasContractible && float64(forestsInPhase*delta) > tau {
				// Continue until remaining edges no longer yield fresh >tau merges in a bounded pass
			}
			if forestsInPhase >= kActive*kActive {
				break
			}
		}

		mergeDSU := newDSU(kActive)
		bulkMerged := 0
		for i := 0; i < kActive; i++ {
			for j := i + 1; j < kActive; j++ {
				if float64(pairPacked[i][j]) > tau {
					if mergeDSU.union(i, j) {
						bulkMerged++
					}
				}
			}
		}

		// Fallback when sparse bottleneck prevents any pair from exceeding tau:
		// perform one Nagamochi-Ibaraki MA ordering to tighten bestCut and contract (s, t).
		if bulkMerged == 0 {
			used := make([]bool, kActive)
			wAcc := make([]int, kActive)
			sNode, tNode := -1, -1
			for step := 0; step < kActive; step++ {
				pick := -1
				bestW := -1
				for v := 0; v < kActive; v++ {
					if !used[v] && wAcc[v] > bestW {
						bestW = wAcc[v]
						pick = v
					}
				}
				used[pick] = true
				sNode = tNode
				tNode = pick
				if step < kActive-1 {
					for v := 0; v < kActive; v++ {
						if !used[v] {
							wAcc[v] += curCap[pick][v]
						}
					}
				} else {
					updateBestFromSupernode(members, tNode, bestW)
				}
			}
			if sNode >= 0 && tNode >= 0 && mergeDSU.union(sNode, tNode) {
				bulkMerged = 1
			}
		}

		// Rebuild contracted graph
		repToNew := make(map[int]int)
		var newMembers [][]int
		oldToNew := make([]int, kActive)
		for i := 0; i < kActive; i++ {
			r := mergeDSU.find(i)
			nid, ok := repToNew[r]
			if !ok {
				nid = len(newMembers)
				repToNew[r] = nid
				newMembers = append(newMembers, nil)
			}
			oldToNew[i] = nid
			newMembers[nid] = append(newMembers[nid], members[i]...)
		}

		newK := len(newMembers)
		newCap := make([][]int, newK)
		for i := 0; i < newK; i++ {
			newCap[i] = make([]int, newK)
		}
		for i := 0; i < kActive; i++ {
			ni := oldToNew[i]
			for j := i + 1; j < kActive; j++ {
				nj := oldToNew[j]
				if ni != nj && curCap[i][j] > 0 {
					newCap[ni][nj] += curCap[i][j]
					newCap[nj][ni] += curCap[i][j]
				}
			}
		}

		for i := 0; i < newK; i++ {
			deg := 0
			for j := 0; j < newK; j++ {
				deg += newCap[i][j]
			}
			updateBestFromSupernode(newMembers, i, deg)
		}

		phases = append(phases, MatulaPhaseAudit{
			PhaseIndex:             phaseIdx,
			ActiveSupernodesBefore: kActive,
			ActiveSupernodesAfter:  newK,
			MinDegreeInPhaseGbps:   minDegPhase,
			ThresholdTauGbps:       tau,
			ForestsExtractedCount:  forestsInPhase,
			BulkPairsContracted:    bulkMerged,
			CandidateUpperCutGbps:  bestCut,
		})

		members = newMembers
		curCap = newCap
	}

	if len(members) == 2 {
		updateBestFromSupernode(members, 0, curCap[0][1])
	}

	// Verify cut partition capacity directly on original graph
	var sideA, sideB []string
	var crossing []MatulaEdge
	cutCapCheck := 0
	for i := 0; i < n; i++ {
		if bestMask[i] {
			sideA = append(sideA, nodes[i])
		} else {
			sideB = append(sideB, nodes[i])
		}
		for j := i + 1; j < n; j++ {
			if bestMask[i] != bestMask[j] && origCap[i][j] > 0 {
				cutCapCheck += origCap[i][j]
				crossing = append(crossing, MatulaEdge{
					NodeU:        nodes[i],
					NodeV:        nodes[j],
					CapacityGbps: origCap[i][j],
				})
			}
		}
	}
	cutPartitionOK := len(sideA) > 0 && len(sideB) > 0 && cutCapCheck == bestCut

	// Exact global Edmonds-Karp oracle from source 0 to all t = 1..n-1
	ekExact := math.MaxInt
	for t := 1; t < n; t++ {
		mc := edmondsKarpPairMinCut(n, origCap, 0, t)
		if mc < ekExact {
			ekExact = mc
		}
	}

	lowerBound := int(math.Ceil(float64(bestCut) / (2.0 + eps)))
	if lowerBound < 1 {
		lowerBound = 1
	}
	approxRatio := 1.0
	if ekExact > 0 {
		approxRatio = float64(bestCut) / float64(ekExact)
	}
	factorBound := 2.0 + eps
	boundOK := approxRatio <= factorBound+1e-9
	sandwichOK := lowerBound <= ekExact && ekExact <= bestCut

	var riskUtil float64
	if bestCut >= targetGbps*2 {
		riskUtil = 22.0
	} else if bestCut >= targetGbps {
		span := float64(targetGbps)
		riskUtil = 80.0 - 50.0*(float64(bestCut-targetGbps)/span)
	} else {
		riskUtil = 100.0
	}
	clampedRing := int(riskUtil + 0.5)
	if clampedRing < 0 {
		clampedRing = 0
	} else if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := VerdictCertifiedMatulaResilient
	gateSafe := true
	assurance := 100
	if !boundOK || !sandwichOK || !cutPartitionOK || bestCut < targetGbps {
		verdict = VerdictCriticalMatulaPartition
		gateSafe = false
		assurance = 35
	} else if bestCut < (targetGbps*13)/10 {
		verdict = VerdictWarnMatulaMargin
		gateSafe = true
		assurance = 79
	}

	diag := fmt.Sprintf(
		"Matula(1993, eps=%.2f) V=%d E=%d phases=%d forests=%d: sandwich=[%d, %d] Gbps, exact_ek=%d Gbps (ratio=%.3f <= %.2f, target=%d Gbps, %s).",
		eps, n, len(spec.Edges), len(phases), totalForests, lowerBound, bestCut, ekExact, approxRatio, factorBound, targetGbps, verdict,
	)

	digestPayload := fmt.Sprintf(
		"matula:v1|ord=%d|name=%s|preset=%s|v=%d|e=%d|eps=%.4f|lb=%d|ub=%d|ek=%d|phases=%d|verdict=%s",
		PrimitiveOrdinal, name, preset, n, len(spec.Edges), eps, lowerBound, bestCut, ekExact, len(phases), verdict,
	)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &MatulaReport{
		ProofID:                        "mat_" + digestHex[:12],
		PrimitiveOrdinal:               PrimitiveOrdinal,
		TopologyName:                   name,
		Preset:                         preset,
		VerticesCount:                  n,
		UndirectedEdgesCount:           len(spec.Edges),
		Epsilon:                        eps,
		TheoreticalFactorBound:         factorBound,
		ContractionPhasesCount:         len(phases),
		TotalForestsPacked:             totalForests,
		MinVertexDegreeGbps:            minDegInit,
		MatulaLowerBoundGbps:           lowerBound,
		MatulaUpperCutGbps:             bestCut,
		EdmondsKarpExactMinCutGbps:     ekExact,
		ObservedApproxRatio:            approxRatio,
		MinResilienceTargetGbps:        targetGbps,
		PartitionSideA:                 sideA,
		PartitionSideB:                 sideB,
		CrossingCutEdges:               crossing,
		PhaseAudits:                    phases,
		RiskUtilizationPct:             riskUtil,
		ClampedRiskRingPct:             clampedRing,
		TwoPlusEpsilonBoundVerifiedOK:  boundOK,
		LowerUpperSandwichVerifiedOK:   sandwichOK,
		CutPartitionCapacityVerifiedOK: cutPartitionOK,
		AssuranceScorePct:              assurance,
		Diagnostic:                     diag,
		Verdict:                        verdict,
		GateMatulaSafe:                 gateSafe,
		ProofDigestSHA256:              digestHex,
	}, nil
}

// PresetMatulaSpec returns canonical resilient, margin-warn, and partition-risk fleet topologies.
func PresetMatulaSpec(preset, topologyName string) MatulaSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "matula-backbone-mesh"
	}
	p := strings.ToLower(strings.TrimSpace(preset))

	switch p {
	case "elevated_matula_margin_warn", "warn", "margin":
		return MatulaSpec{
			TopologyName:            name,
			Preset:                  "elevated_matula_margin_warn",
			Epsilon:                 0.25,
			MinResilienceTargetGbps: 58,
			Edges: []MatulaEdge{
				{NodeU: "iad-core-1", NodeV: "iad-core-2", CapacityGbps: 40},
				{NodeU: "iad-core-1", NodeV: "ewr-edge-1", CapacityGbps: 30},
				{NodeU: "iad-core-2", NodeV: "ewr-edge-2", CapacityGbps: 30},
				{NodeU: "ewr-edge-1", NodeV: "ewr-edge-2", CapacityGbps: 40},
				{NodeU: "ewr-edge-1", NodeV: "ord-hub-1", CapacityGbps: 28},
				{NodeU: "ewr-edge-2", NodeV: "ord-hub-2", CapacityGbps: 28},
				{NodeU: "ord-hub-1", NodeV: "ord-hub-2", CapacityGbps: 45},
				{NodeU: "iad-core-1", NodeV: "ord-hub-1", CapacityGbps: 4},
			},
		}
	case "degraded_matula_partition_risk", "choke", "critical":
		return MatulaSpec{
			TopologyName:            name,
			Preset:                  "degraded_matula_partition_risk",
			Epsilon:                 0.25,
			MinResilienceTargetGbps: 50,
			Edges: []MatulaEdge{
				{NodeU: "iad-core-1", NodeV: "iad-core-2", CapacityGbps: 60},
				{NodeU: "iad-core-1", NodeV: "ewr-edge-1", CapacityGbps: 50},
				{NodeU: "iad-core-2", NodeV: "ewr-edge-1", CapacityGbps: 50},
				// Narrow 18 Gbps cross-region bridge between east and west clusters
				{NodeU: "ewr-edge-1", NodeV: "sfo-core-1", CapacityGbps: 10},
				{NodeU: "iad-core-2", NodeV: "sfo-core-2", CapacityGbps: 8},
				{NodeU: "sfo-core-1", NodeV: "sfo-core-2", CapacityGbps: 60},
				{NodeU: "sfo-core-1", NodeV: "lax-edge-1", CapacityGbps: 50},
				{NodeU: "sfo-core-2", NodeV: "lax-edge-1", CapacityGbps: 50},
			},
		}
	default:
		return MatulaSpec{
			TopologyName:            name,
			Preset:                  "certified_matula_resilient",
			Epsilon:                 0.25,
			MinResilienceTargetGbps: 50,
			Edges: []MatulaEdge{
				{NodeU: "iad-core-1", NodeV: "iad-core-2", CapacityGbps: 50},
				{NodeU: "iad-core-1", NodeV: "ewr-edge-1", CapacityGbps: 40},
				{NodeU: "iad-core-2", NodeV: "ewr-edge-2", CapacityGbps: 40},
				{NodeU: "ewr-edge-1", NodeV: "ewr-edge-2", CapacityGbps: 50},
				{NodeU: "iad-core-1", NodeV: "fra-core-1", CapacityGbps: 35},
				{NodeU: "iad-core-2", NodeV: "fra-core-2", CapacityGbps: 35},
				{NodeU: "ewr-edge-1", NodeV: "fra-core-1", CapacityGbps: 25},
				{NodeU: "ewr-edge-2", NodeV: "fra-core-2", CapacityGbps: 25},
				{NodeU: "fra-core-1", NodeV: "fra-core-2", CapacityGbps: 55},
			},
		}
	}
}
