// Package nagamochiibaraki implements the Nagamochi-Ibaraki (1992) sparse k-connectivity
// forest certificate and Maximum-Adjacency (MA) Ordering global minimum cut primitive
// ("Computing edge-connectivity in multigraphs and capacitated graphs", Algorithmica
// 7(1-6):583-596, 1992), certifying global edge-connectivity without s-t max-flow calls.
//
// Zero external or sibling RawGo dependencies.
package nagamochiibaraki

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is Nagamochi-Ibaraki's canonical ordinal in the RawGo ecosystem.
const PrimitiveOrdinal = 514

// EdgeSpec defines an undirected capacitated link between two backbone nodes.
type EdgeSpec struct {
	NodeU        string `json:"node_u"`
	NodeV        string `json:"node_v"`
	CapacityGbps int    `json:"capacity_gbps"`
}

// NagamochiIbarakiSpec configures a Nagamochi-Ibaraki (1992) global min-cut certification.
type NagamochiIbarakiSpec struct {
	TopologyName      string     `json:"topology_name"`
	Preset            string     `json:"preset"`
	Edges             []EdgeSpec `json:"edges"`
	MinResilienceGbps int        `json:"min_resilience_gbps"`
}

// MAPhaseAudit records one Maximum-Adjacency Ordering contraction phase.
type MAPhaseAudit struct {
	PhaseIndex          int    `json:"phase_index"`
	ActiveSupernodes    int    `json:"active_supernodes"`
	PenultimateNodeS    string `json:"penultimate_node_s"`
	LastOrderedNodeT    string `json:"last_ordered_node_t"`
	PhaseCutDegreeGbps  int    `json:"phase_cut_degree_gbps"`
	EKPairMinCutGbps    int    `json:"ek_pair_min_cut_gbps"`
	MALemmaExactMatchOK bool   `json:"ma_lemma_exact_match_ok"`
}

// CutCrossEdge identifies an original undirected link crossing the certified global min-cut.
type CutCrossEdge struct {
	NodeU        string `json:"node_u"`
	NodeV        string `json:"node_v"`
	CapacityGbps int    `json:"capacity_gbps"`
}

// NagamochiIbarakiReport holds the proof and diagnostics for Nagamochi-Ibaraki (1992).
type NagamochiIbarakiReport struct {
	ProofID                       string         `json:"proof_id"`
	PrimitiveOrdinal              int            `json:"primitive_ordinal"`
	TopologyName                  string         `json:"topology_name"`
	Preset                        string         `json:"preset"`
	VerticesCount                 int            `json:"vertices_count"`
	UndirectedEdgesCount          int            `json:"undirected_edges_count"`
	MAPhasesExecuted              int            `json:"ma_phases_executed"`
	SparseForestLayersCount       int            `json:"sparse_forest_layers_count"`
	MinVertexDegreeGbps           int            `json:"min_vertex_degree_gbps"`
	GlobalMinCutGbps              int            `json:"global_min_cut_gbps"`
	EdmondsKarpGlobalOracleGbps   int            `json:"edmonds_karp_global_oracle_gbps"`
	MinResilienceTargetGbps       int            `json:"min_resilience_target_gbps"`
	PartitionSideA                []string       `json:"partition_side_a"`
	PartitionSideB                []string       `json:"partition_side_b"`
	CrossingCutEdges              []CutCrossEdge `json:"crossing_cut_edges"`
	PhaseAudits                   []MAPhaseAudit `json:"phase_audits"`
	RiskUtilizationPct            float64        `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int            `json:"clamped_risk_ring_pct"`
	AllPhasesMALemmaVerifiedOK    bool           `json:"all_phases_ma_lemma_verified_ok"`
	SparseCertificatePreservesCut bool           `json:"sparse_certificate_preserves_cut_ok"`
	GlobalMinCutOracleExactOK     bool           `json:"global_min_cut_oracle_exact_ok"`
	AssuranceScorePct             int            `json:"assurance_score_pct"`
	Diagnostic                    string         `json:"diagnostic"`
	Verdict                       string         `json:"verdict"`
	GateNagamochiIbarakiSafe      bool           `json:"gate_nagamochi_ibaraki_safe"`
	ProofDigestSHA256             string         `json:"proof_digest_sha256"`
}

func edmondsKarpUndirected(capMat [][]int, active []int, src, dst int) int {
	n := len(capMat)
	res := make([][]int, n)
	for i := 0; i < n; i++ {
		res[i] = make([]int, n)
	}
	for _, u := range active {
		for _, v := range active {
			if u != v {
				res[u][v] = capMat[u][v]
			}
		}
	}

	flow := 0
	parent := make([]int, n)
	for {
		for i := range parent {
			parent[i] = -1
		}
		parent[src] = src
		q := []int{src}
		for len(q) > 0 && parent[dst] == -1 {
			u := q[0]
			q = q[1:]
			for _, v := range active {
				if parent[v] == -1 && res[u][v] > 0 {
					parent[v] = u
					q = append(q, v)
				}
			}
		}
		if parent[dst] == -1 {
			break
		}
		aug := math.MaxInt
		for v := dst; v != src; v = parent[v] {
			u := parent[v]
			if res[u][v] < aug {
				aug = res[u][v]
			}
		}
		for v := dst; v != src; v = parent[v] {
			u := parent[v]
			res[u][v] -= aug
			res[v][u] += aug
		}
		flow += aug
	}
	return flow
}

// buildSparseCertificate constructs Nagamochi-Ibaraki's sparse k-connectivity certificate H_k
// via Maximum-Adjacency forest indexing on the unweighted/capacitated support and returns
// both the number of forest layers and the sparse capacity matrix preserving min(k, lambda(G)).
func buildSparseCertificate(orig [][]int, kTarget int) (layers int, sparse [][]int) {
	n := len(orig)
	rem := make([][]int, n)
	sparse = make([][]int, n)
	for i := 0; i < n; i++ {
		rem[i] = make([]int, n)
		sparse[i] = make([]int, n)
		copy(rem[i], orig[i])
	}

	// Decompose unweighted support into disjoint spanning forests F_1, F_2, ...
	dsuParent := make([]int, n)
	var find func(int) int
	find = func(x int) int {
		for dsuParent[x] != x {
			dsuParent[x] = dsuParent[dsuParent[x]]
			x = dsuParent[x]
		}
		return x
	}

	support := make([][]bool, n)
	for i := 0; i < n; i++ {
		support[i] = make([]bool, n)
		for j := 0; j < n; j++ {
			if orig[i][j] > 0 {
				support[i][j] = true
			}
		}
	}

	for {
		for i := 0; i < n; i++ {
			dsuParent[i] = i
		}
		added := false
		for u := 0; u < n; u++ {
			for v := u + 1; v < n; v++ {
				if support[u][v] && find(u) != find(v) {
					dsuParent[find(u)] = find(v)
					support[u][v] = false
					support[v][u] = false
					added = true
				}
			}
		}
		if !added {
			break
		}
		layers++
	}

	// Capacitated Nagamochi-Ibaraki certificate: single MA scan capping prefix accumulation at kTarget.
	inS := make([]bool, n)
	r := make([]int, n)
	for step := 0; step < n; step++ {
		best := -1
		bestR := -1
		for v := 0; v < n; v++ {
			if !inS[v] && r[v] > bestR {
				bestR = r[v]
				best = v
			}
		}
		if best < 0 {
			break
		}
		inS[best] = true
		for y := 0; y < n; y++ {
			if !inS[y] && rem[best][y] > 0 {
				w := rem[best][y]
				if r[y] < kTarget {
					keep := min(w, kTarget-r[y])
					if keep > 0 {
						sparse[best][y] += keep
						sparse[y][best] += keep
					}
				}
				r[y] += w
			}
		}
	}
	return layers, sparse
}

// PresetNagamochiIbarakiSpec returns deterministic presets for resilient, margin-warn, and partition-risk topologies.
func PresetNagamochiIbarakiSpec(preset, topologyName string) NagamochiIbarakiSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "nagamochi-ibaraki-v77"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	switch p {
	case "elevated_nagamochi_margin_warn", "warn":
		return NagamochiIbarakiSpec{
			TopologyName:      name,
			Preset:            "elevated_nagamochi_margin_warn",
			MinResilienceGbps: 20,
			Edges: []EdgeSpec{
				{NodeU: "pop-sjc", NodeV: "pop-sea", CapacityGbps: 12},
				{NodeU: "pop-sjc", NodeV: "pop-ord", CapacityGbps: 9},
				{NodeU: "pop-sea", NodeV: "pop-ord", CapacityGbps: 11},
				{NodeU: "pop-sea", NodeV: "pop-iad", CapacityGbps: 8},
				{NodeU: "pop-ord", NodeV: "pop-fra", CapacityGbps: 9},
				{NodeU: "pop-iad", NodeV: "pop-fra", CapacityGbps: 14},
				{NodeU: "pop-iad", NodeV: "pop-lhr", CapacityGbps: 10},
				{NodeU: "pop-fra", NodeV: "pop-lhr", CapacityGbps: 12},
			},
		}
	case "degraded_nagamochi_partition_risk", "choke", "critical":
		return NagamochiIbarakiSpec{
			TopologyName:      name,
			Preset:            "degraded_nagamochi_partition_risk",
			MinResilienceGbps: 20,
			Edges: []EdgeSpec{
				{NodeU: "pop-sjc", NodeV: "pop-sea", CapacityGbps: 15},
				{NodeU: "pop-sjc", NodeV: "pop-ord", CapacityGbps: 14},
				{NodeU: "pop-sea", NodeV: "pop-ord", CapacityGbps: 12},
				{NodeU: "pop-sea", NodeV: "pop-iad", CapacityGbps: 4},
				{NodeU: "pop-ord", NodeV: "pop-fra", CapacityGbps: 5},
				{NodeU: "pop-iad", NodeV: "pop-fra", CapacityGbps: 15},
				{NodeU: "pop-iad", NodeV: "pop-lhr", CapacityGbps: 13},
				{NodeU: "pop-fra", NodeV: "pop-lhr", CapacityGbps: 14},
			},
		}
	default:
		return NagamochiIbarakiSpec{
			TopologyName:      name,
			Preset:            "certified_nagamochi_resilient",
			MinResilienceGbps: 20,
			Edges: []EdgeSpec{
				{NodeU: "pop-sjc", NodeV: "pop-sea", CapacityGbps: 16},
				{NodeU: "pop-sjc", NodeV: "pop-ord", CapacityGbps: 14},
				{NodeU: "pop-sea", NodeV: "pop-ord", CapacityGbps: 15},
				{NodeU: "pop-sea", NodeV: "pop-iad", CapacityGbps: 13},
				{NodeU: "pop-ord", NodeV: "pop-fra", CapacityGbps: 14},
				{NodeU: "pop-iad", NodeV: "pop-fra", CapacityGbps: 16},
				{NodeU: "pop-iad", NodeV: "pop-lhr", CapacityGbps: 15},
				{NodeU: "pop-fra", NodeV: "pop-lhr", CapacityGbps: 16},
			},
		}
	}
}

// CertifyNagamochiIbaraki executes Nagamochi-Ibaraki (1992) MA-ordering global min-cut
// and sparse k-connectivity certificate verification.
func CertifyNagamochiIbaraki(spec NagamochiIbarakiSpec) (*NagamochiIbarakiReport, error) {
	if len(spec.Edges) == 0 {
		return nil, errors.New("nagamochiibaraki: edges must be non-empty")
	}
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "nagamochi-ibaraki-v77"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "certified_nagamochi_resilient"
	}
	target := spec.MinResilienceGbps
	if target <= 0 {
		target = 20
	}

	nodeSet := make(map[string]struct{})
	for _, e := range spec.Edges {
		u := strings.TrimSpace(e.NodeU)
		v := strings.TrimSpace(e.NodeV)
		if u == "" || v == "" || u == v || e.CapacityGbps < 0 {
			return nil, errors.New("nagamochiibaraki: invalid edge endpoint or negative capacity")
		}
		nodeSet[u] = struct{}{}
		nodeSet[v] = struct{}{}
	}
	nodes := make([]string, 0, len(nodeSet))
	for nd := range nodeSet {
		nodes = append(nodes, nd)
	}
	sort.Strings(nodes)
	n := len(nodes)
	if n < 2 {
		return nil, errors.New("nagamochiibaraki: graph requires at least 2 vertices")
	}
	idxOf := make(map[string]int, n)
	for i, nd := range nodes {
		idxOf[nd] = i
	}

	orig := make([][]int, n)
	work := make([][]int, n)
	for i := 0; i < n; i++ {
		orig[i] = make([]int, n)
		work[i] = make([]int, n)
	}
	for _, e := range spec.Edges {
		u := idxOf[strings.TrimSpace(e.NodeU)]
		v := idxOf[strings.TrimSpace(e.NodeV)]
		orig[u][v] += e.CapacityGbps
		orig[v][u] += e.CapacityGbps
		work[u][v] += e.CapacityGbps
		work[v][u] += e.CapacityGbps
	}

	minDeg := math.MaxInt
	for i := 0; i < n; i++ {
		deg := 0
		for j := 0; j < n; j++ {
			deg += orig[i][j]
		}
		if deg < minDeg {
			minDeg = deg
		}
	}

	alive := make([]bool, n)
	members := make([][]int, n)
	for i := 0; i < n; i++ {
		alive[i] = true
		members[i] = []int{i}
	}

	bestCut := math.MaxInt
	var bestMembers []int
	allMALemmaOK := true
	phases := make([]MAPhaseAudit, 0, n-1)

	for phase := 1; phase <= n-1; phase++ {
		var active []int
		for i := 0; i < n; i++ {
			if alive[i] {
				active = append(active, i)
			}
		}
		k := len(active)
		inS := make([]bool, n)
		r := make([]int, n)
		order := make([]int, 0, k)

		for step := 0; step < k; step++ {
			pick := -1
			bestR := -1
			for _, v := range active {
				if !inS[v] && r[v] > bestR {
					bestR = r[v]
					pick = v
				}
			}
			inS[pick] = true
			order = append(order, pick)
			for _, y := range active {
				if !inS[y] {
					r[y] += work[pick][y]
				}
			}
		}

		s := order[k-2]
		t := order[k-1]
		cutOfPhase := r[t]
		ekPair := edmondsKarpUndirected(work, active, s, t)
		lemmaOK := cutOfPhase == ekPair
		if !lemmaOK {
			allMALemmaOK = false
		}

		phases = append(phases, MAPhaseAudit{
			PhaseIndex:          phase,
			ActiveSupernodes:    k,
			PenultimateNodeS:    nodes[s],
			LastOrderedNodeT:    nodes[t],
			PhaseCutDegreeGbps:  cutOfPhase,
			EKPairMinCutGbps:    ekPair,
			MALemmaExactMatchOK: lemmaOK,
		})

		if cutOfPhase < bestCut {
			bestCut = cutOfPhase
			bestMembers = append([]int(nil), members[t]...)
		}

		// Contract t into s
		for _, u := range active {
			if u != s && u != t {
				work[s][u] += work[t][u]
				work[u][s] = work[s][u]
			}
		}
		members[s] = append(members[s], members[t]...)
		alive[t] = false
	}

	// Independent global Edmonds-Karp oracle across (0, v) for all v = 1..n-1
	allVerts := make([]int, n)
	for i := 0; i < n; i++ {
		allVerts[i] = i
	}
	oracleGlobal := math.MaxInt
	for v := 1; v < n; v++ {
		f := edmondsKarpUndirected(orig, allVerts, 0, v)
		if f < oracleGlobal {
			oracleGlobal = f
		}
	}
	oracleExactOK := bestCut == oracleGlobal

	// Verify Nagamochi-Ibaraki sparse certificate H_k preserves min(k, lambda(G)) for k = bestCut + 1
	forestLayers, sparseMat := buildSparseCertificate(orig, bestCut+1)
	sparseCut := math.MaxInt
	for v := 1; v < n; v++ {
		f := edmondsKarpUndirected(sparseMat, allVerts, 0, v)
		if f < sparseCut {
			sparseCut = f
		}
	}
	sparseOK := sparseCut == bestCut

	inSideA := make([]bool, n)
	for _, idx := range bestMembers {
		inSideA[idx] = true
	}
	var sideA, sideB []string
	for i := 0; i < n; i++ {
		if inSideA[i] {
			sideA = append(sideA, nodes[i])
		} else {
			sideB = append(sideB, nodes[i])
		}
	}

	var crossEdges []CutCrossEdge
	crossSum := 0
	for u := 0; u < n; u++ {
		for v := u + 1; v < n; v++ {
			if orig[u][v] > 0 && inSideA[u] != inSideA[v] {
				crossEdges = append(crossEdges, CutCrossEdge{
					NodeU:        nodes[u],
					NodeV:        nodes[v],
					CapacityGbps: orig[u][v],
				})
				crossSum += orig[u][v]
			}
		}
	}
	if crossSum != bestCut {
		oracleExactOK = false
	}

	// Risk utilization: ratio of target / observed cut (capped for progress ring)
	var riskPct float64
	if bestCut <= 0 {
		riskPct = 100.0
	} else {
		riskPct = math.Round((float64(target)/float64(bestCut))*650) / 10
	}
	ringPct := int(math.Round(riskPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_NAGAMOCHIIBARAKI_GLOBAL_MINCUT"
	gateSafe := allMALemmaOK && oracleExactOK && sparseOK
	assurance := 99
	if !gateSafe || bestCut*2 <= target {
		verdict = "CRITICAL_NAGAMOCHIIBARAKI_PARTITION_RISK"
		gateSafe = false
		assurance = 44
	} else if bestCut < target {
		verdict = "WARN_NAGAMOCHIIBARAKI_CUT_MARGIN"
		gateSafe = false
		assurance = 78
	}

	diag := fmt.Sprintf("Nagamochi-Ibaraki(1992) MA-MinCut: V=%d E=%d phases=%d forests=%d global_cut=%dGbps target=%dGbps (%s)",
		n, len(spec.Edges), len(phases), forestLayers, bestCut, target, verdict)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "ni-v77|%d|%s|%s|%d|%d|%d|%d|%s",
		PrimitiveOrdinal, name, preset, n, len(spec.Edges), bestCut, forestLayers, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &NagamochiIbarakiReport{
		ProofID:                       "ngib_" + digest[:12],
		PrimitiveOrdinal:              PrimitiveOrdinal,
		TopologyName:                  name,
		Preset:                        preset,
		VerticesCount:                 n,
		UndirectedEdgesCount:          len(spec.Edges),
		MAPhasesExecuted:              len(phases),
		SparseForestLayersCount:       forestLayers,
		MinVertexDegreeGbps:           minDeg,
		GlobalMinCutGbps:              bestCut,
		EdmondsKarpGlobalOracleGbps:   oracleGlobal,
		MinResilienceTargetGbps:       target,
		PartitionSideA:                sideA,
		PartitionSideB:                sideB,
		CrossingCutEdges:              crossEdges,
		PhaseAudits:                   phases,
		RiskUtilizationPct:            riskPct,
		ClampedRiskRingPct:            ringPct,
		AllPhasesMALemmaVerifiedOK:    allMALemmaOK,
		SparseCertificatePreservesCut: sparseOK,
		GlobalMinCutOracleExactOK:     oracleExactOK,
		AssuranceScorePct:             assurance,
		Diagnostic:                    diag,
		Verdict:                       verdict,
		GateNagamochiIbarakiSafe:      gateSafe,
		ProofDigestSHA256:             digest,
	}, nil
}
