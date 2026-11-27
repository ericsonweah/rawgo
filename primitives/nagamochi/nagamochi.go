// Package nagamochi implements Nagamochi & Ibaraki (Algorithmica, 1992) linear-time Maximum
// Adjacency (MA) sparse k-edge-connectivity forest certificates (G_k = F_1 U ... U F_k with
// <= k(|V|-1) edges) and Stoer-Wagner/Nagamochi-Ibaraki flowless global minimum-cut verification.
package nagamochi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// EdgeLink defines an undirected capacity-bearing link in a network mesh.
type EdgeLink struct {
	U          int    `json:"u"`
	V          int    `json:"v"`
	Capacity   int    `json:"capacity"` // integer link capacity >= 1
	LatencyMS  int    `json:"latency_ms"`
	LinkLabel  string `json:"link_label,omitempty"`
}

// NagamochiSpec configures a Nagamochi-Ibaraki k-edge-connectivity & sparse forest audit.
type NagamochiSpec struct {
	TopologyName      string     `json:"topology_name"`
	Preset            string     `json:"preset"`
	NodeLabels        []string   `json:"node_labels"`
	Edges             []EdgeLink `json:"edges"`
	TargetK           int        `json:"target_k"`
	MinCutHeadroomCap int        `json:"min_cut_headroom_cap"`
	MaxDiameterMSCap  int        `json:"max_diameter_ms_cap"`
}

// ForestSummary summarizes one Nagamochi-Ibaraki spanning forest F_i in the sparse certificate.
type ForestSummary struct {
	ForestIndex    int    `json:"forest_index"`
	EdgesCount     int    `json:"edges_count"`
	ComponentsCnt  int    `json:"components_cnt"`
	AcyclicForest  bool   `json:"acyclic_forest"`
	SampleEdgePath string `json:"sample_edge_path"`
}

// PairCutAudit records verified s-t min-cut preservation between G and its k-forest sparsifier G_k.
type PairCutAudit struct {
	PairLabel          string `json:"pair_label"`
	FullGraphCut       int    `json:"full_graph_cut"`
	SparsifierCut      int    `json:"sparsifier_cut"`
	PreservedUpToK     bool   `json:"preserved_up_to_k"`
}

// NagamochiReport captures the certified Nagamochi-Ibaraki sparse k-connectivity & min-cut proof.
type NagamochiReport struct {
	ProofID                     string          `json:"proof_id"`
	TopologyName                string          `json:"topology_name"`
	Preset                      string          `json:"preset"`
	VerticesCount               int             `json:"vertices_count"`
	UnitMultiEdgesTotal         int             `json:"unit_multi_edges_total"`
	SparsifierEdgesKept         int             `json:"sparsifier_edges_kept"`
	SparsifierBoundCap          int             `json:"sparsifier_bound_cap"`
	PrunedRedundantEdges        int             `json:"pruned_redundant_edges"`
	TargetK                     int             `json:"target_k"`
	GlobalMinCutLambda          int             `json:"global_min_cut_lambda"`
	MinCutPartitionLabels       []string        `json:"min_cut_partition_labels"`
	SparsifierDiameterMS        int             `json:"sparsifier_diameter_ms"`
	MaxDiameterMSCap            int             `json:"max_diameter_ms_cap"`
	RiskUtilizationPct          float64         `json:"risk_utilization_pct"`
	ClampedRiskRingPct          int             `json:"clamped_risk_ring_pct"`
	ForestsAcyclicBoundOK       bool            `json:"forests_acyclic_bound_ok"`
	SparsifierPreservesKCutsOK  bool            `json:"sparsifier_preserves_k_cuts_ok"`
	MaxFlowOracleExactMinCutOK  bool            `json:"max_flow_oracle_exact_min_cut_ok"`
	AssuranceScorePct           int             `json:"assurance_score_pct"`
	Diagnostic                  string          `json:"diagnostic"`
	Forests                     []ForestSummary `json:"forests"`
	PairAudits                  []PairCutAudit  `json:"pair_audits"`
	Verdict                     string          `json:"verdict"`
	GateNagamochiSafe           bool            `json:"gate_nagamochi_safe"`
	ProofDigestSHA256           string          `json:"proof_digest_sha256"`
}

type unitEdge struct {
	u, v   int
	latMS  int
	forest int
}

// DecomposeKForests runs a single O(|V| + |E|) Maximum Adjacency sweep over unit multi-edges,
// assigning each edge e=(x,y) to forest F_{r(y)} and returning G_k = U_{i=1..k} F_i.
func DecomposeKForests(n int, edges []EdgeLink, k int) ([]ForestSummary, []EdgeLink, int, bool) {
	var unit []unitEdge
	for _, e := range edges {
		if e.U < 0 || e.V < 0 || e.U >= n || e.V >= n || e.U == e.V || e.Capacity <= 0 {
			continue
		}
		for c := 0; c < e.Capacity; c++ {
			unit = append(unit, unitEdge{u: e.U, v: e.V, latMS: max(1, e.LatencyMS)})
		}
	}
	adj := make([][]int, n)
	for idx, ue := range unit {
		adj[ue.u] = append(adj[ue.u], idx)
		adj[ue.v] = append(adj[ue.v], idx)
	}

	r := make([]int, n)
	visited := make([]bool, n)
	scanned := make([]bool, len(unit))

	for step := 0; step < n; step++ {
		best := -1
		for v := 0; v < n; v++ {
			if !visited[v] && (best == -1 || r[v] > r[best]) {
				best = v
			}
		}
		if best == -1 {
			break
		}
		visited[best] = true
		for _, ei := range adj[best] {
			if scanned[ei] {
				continue
			}
			other := unit[ei].u
			if other == best {
				other = unit[ei].v
			}
			if visited[other] {
				continue
			}
			scanned[ei] = true
			r[other]++
			unit[ei].forest = r[other]
		}
	}

	allAcyclic := true
	summaries := make([]ForestSummary, 0, k)
	var sparse []EdgeLink

	for fi := 1; fi <= k; fi++ {
		parent := make([]int, n)
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			for parent[x] != x {
				parent[x] = parent[parent[x]]
				x = parent[x]
			}
			return x
		}
		acyclic := true
		cnt := 0
		sample := ""
		comps := n
		for _, ue := range unit {
			if ue.forest != fi {
				continue
			}
			cnt++
			sparse = append(sparse, EdgeLink{U: ue.u, V: ue.v, Capacity: 1, LatencyMS: ue.latMS})
			if sample == "" {
				sample = fmt.Sprintf("v%d<->v%d", ue.u, ue.v)
			}
			ru, rv := find(ue.u), find(ue.v)
			if ru == rv {
				acyclic = false
			} else {
				parent[ru] = rv
				comps--
			}
		}
		if !acyclic || cnt > max(0, n-1) {
			allAcyclic = false
		}
		summaries = append(summaries, ForestSummary{
			ForestIndex:    fi,
			EdgesCount:     cnt,
			ComponentsCnt:  comps,
			AcyclicForest:  acyclic,
			SampleEdgePath: sample,
		})
	}
	return summaries, sparse, len(unit), allAcyclic
}

// GlobalMinCutMA computes the exact global minimum cut weight and one side of the cut partition
// using deterministic Nagamochi-Ibaraki / Stoer-Wagner Maximum Adjacency (MA) contractions.
func GlobalMinCutMA(n int, edges []EdgeLink) (int, []int) {
	if n <= 1 {
		return 0, nil
	}
	w := make([][]int, n)
	members := make([][]int, n)
	active := make([]bool, n)
	for i := 0; i < n; i++ {
		w[i] = make([]int, n)
		members[i] = []int{i}
		active[i] = true
	}
	for _, e := range edges {
		if e.U >= 0 && e.V >= 0 && e.U < n && e.V < n && e.U != e.V && e.Capacity > 0 {
			w[e.U][e.V] += e.Capacity
			w[e.V][e.U] += e.Capacity
		}
	}

	bestCut := math.MaxInt
	var bestPart []int

	for phase := 0; phase < n-1; phase++ {
		inA := make([]bool, n)
		acc := make([]int, n)
		prev, last := -1, -1
		activeCnt := n - phase
		for step := 0; step < activeCnt; step++ {
			pick := -1
			for v := 0; v < n; v++ {
				if active[v] && !inA[v] && (pick == -1 || acc[v] > acc[pick]) {
					pick = v
				}
			}
			inA[pick] = true
			prev = last
			last = pick
			if step < activeCnt-1 {
				for v := 0; v < n; v++ {
					if active[v] && !inA[v] {
						acc[v] += w[pick][v]
					}
				}
			}
		}
		if acc[last] < bestCut {
			bestCut = acc[last]
			bestPart = append([]int(nil), members[last]...)
		}
		// Contract `last` into `prev`
		active[last] = false
		members[prev] = append(members[prev], members[last]...)
		for v := 0; v < n; v++ {
			if active[v] && v != prev {
				w[prev][v] += w[last][v]
				w[v][prev] = w[prev][v]
			}
		}
	}
	if bestCut == math.MaxInt {
		bestCut = 0
	}
	return bestCut, bestPart
}

func edmondsKarpPairMinCut(n int, edges []EdgeLink, s, t int) int {
	if s == t || n <= 1 {
		return 0
	}
	capMat := make([][]int, n)
	for i := 0; i < n; i++ {
		capMat[i] = make([]int, n)
	}
	for _, e := range edges {
		if e.U >= 0 && e.V >= 0 && e.U < n && e.V < n && e.U != e.V && e.Capacity > 0 {
			capMat[e.U][e.V] += e.Capacity
			capMat[e.V][e.U] += e.Capacity
		}
	}
	flow := 0
	parent := make([]int, n)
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
				if parent[v] == -1 && capMat[u][v] > 0 {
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
			u := parent[v]
			if capMat[u][v] < aug {
				aug = capMat[u][v]
			}
		}
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			capMat[u][v] -= aug
			capMat[v][u] += aug
		}
		flow += aug
	}
	return flow
}

func weightedDiameterMS(n int, edges []EdgeLink) int {
	const inf = 1 << 28
	dist := make([][]int, n)
	for i := 0; i < n; i++ {
		dist[i] = make([]int, n)
		for j := 0; j < n; j++ {
			if i != j {
				dist[i][j] = inf
			}
		}
	}
	for _, e := range edges {
		if e.U >= 0 && e.V >= 0 && e.U < n && e.V < n && e.U != e.V {
			w := max(1, e.LatencyMS)
			if w < dist[e.U][e.V] {
				dist[e.U][e.V] = w
				dist[e.V][e.U] = w
			}
		}
	}
	for mid := 0; mid < n; mid++ {
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				if dist[i][mid]+dist[mid][j] < dist[i][j] {
					dist[i][j] = dist[i][mid] + dist[mid][j]
				}
			}
		}
	}
	diam := 0
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if dist[i][j] >= inf {
				return inf
			}
			if dist[i][j] > diam {
				diam = dist[i][j]
			}
		}
	}
	return diam
}

// PresetNagamochiSpec returns deterministic clean, diameter-graze warn, or min-cut deficit Nagamochi presets.
func PresetNagamochiSpec(preset, topologyName string) NagamochiSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "nagamochi-ibaraki-v72"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_nagamochi_k_forest_optimal"
	}

	labels := []string{
		"iad-core-0", "ewr-core-1", "ord-core-2", "sfo-core-3",
		"lhr-edge-4", "fra-edge-5", "nrt-edge-6", "sin-edge-7",
	}
	// Dense 4-edge-connected mesh with redundant parallel links pruned by G_3
	baseEdges := []EdgeLink{
		{U: 0, V: 1, Capacity: 2, LatencyMS: 8},
		{U: 1, V: 2, Capacity: 2, LatencyMS: 14},
		{U: 2, V: 3, Capacity: 2, LatencyMS: 22},
		{U: 3, V: 4, Capacity: 2, LatencyMS: 26},
		{U: 4, V: 5, Capacity: 2, LatencyMS: 9},
		{U: 5, V: 6, Capacity: 2, LatencyMS: 28},
		{U: 6, V: 7, Capacity: 2, LatencyMS: 19},
		{U: 7, V: 0, Capacity: 2, LatencyMS: 25},
		{U: 0, V: 4, Capacity: 2, LatencyMS: 20},
		{U: 1, V: 5, Capacity: 2, LatencyMS: 21},
		{U: 2, V: 6, Capacity: 2, LatencyMS: 24},
		{U: 3, V: 7, Capacity: 2, LatencyMS: 23},
	}

	switch p {
	case "sparsifier_diameter_near_cap_warn":
		warnEdges := make([]EdgeLink, len(baseEdges))
		copy(warnEdges, baseEdges)
		for i := range warnEdges {
			warnEdges[i].LatencyMS += 16
		}
		return NagamochiSpec{
			TopologyName:     name,
			Preset:           p,
			NodeLabels:       labels,
			Edges:            warnEdges,
			TargetK:          3,
			MaxDiameterMSCap: 132,
		}
	case "bridge_cut_deficit_nagamochi_breach":
		// Single-bridge bottleneck between {0,1,2,3} and {4,5,6,7}: lambda = 1 < TargetK = 3
		breachEdges := []EdgeLink{
			{U: 0, V: 1, Capacity: 2, LatencyMS: 10},
			{U: 1, V: 2, Capacity: 2, LatencyMS: 12},
			{U: 2, V: 3, Capacity: 2, LatencyMS: 14},
			{U: 3, V: 0, Capacity: 2, LatencyMS: 11},
			{U: 4, V: 5, Capacity: 2, LatencyMS: 10},
			{U: 5, V: 6, Capacity: 2, LatencyMS: 12},
			{U: 6, V: 7, Capacity: 2, LatencyMS: 14},
			{U: 7, V: 4, Capacity: 2, LatencyMS: 11},
			{U: 3, V: 4, Capacity: 1, LatencyMS: 85},
		}
		return NagamochiSpec{
			TopologyName:     name,
			Preset:           p,
			NodeLabels:       labels,
			Edges:            breachEdges,
			TargetK:          3,
			MaxDiameterMSCap: 100,
		}
	default:
		return NagamochiSpec{
			TopologyName:     name,
			Preset:           "certified_nagamochi_k_forest_optimal",
			NodeLabels:       labels,
			Edges:            baseEdges,
			TargetK:          3,
			MaxDiameterMSCap: 95,
		}
	}
}

// CertifyNagamochi builds the Nagamochi-Ibaraki k-forest sparsifier G_k, computes the exact MA
// global minimum cut, and cross-checks both against an Edmonds-Karp max-flow/min-cut oracle.
func CertifyNagamochi(spec NagamochiSpec) (*NagamochiReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		return nil, errors.New("nagamochi: topology_name is required")
	}
	n := len(spec.NodeLabels)
	if n < 2 {
		return nil, errors.New("nagamochi: at least 2 nodes are required")
	}
	k := spec.TargetK
	if k <= 0 {
		k = 3
	}
	diamCap := spec.MaxDiameterMSCap
	if diamCap <= 0 {
		diamCap = 95
	}

	forests, sparseEdges, totalUnit, forestsOK := DecomposeKForests(n, spec.Edges, k)
	boundCap := k * (n - 1)
	if len(sparseEdges) > boundCap {
		forestsOK = false
	}

	lambdaMA, partIdx := GlobalMinCutMA(n, spec.Edges)
	oracleGlobal := math.MaxInt
	for t := 1; t < n; t++ {
		c := edmondsKarpPairMinCut(n, spec.Edges, 0, t)
		if c < oracleGlobal {
			oracleGlobal = c
		}
	}
	if oracleGlobal == math.MaxInt {
		oracleGlobal = 0
	}
	oracleMinCutOK := lambdaMA == oracleGlobal

	// Verify Nagamochi-Ibaraki k-cut preservation across all pairs (u, v)
	preservesK := true
	var audits []PairCutAudit
	for u := 0; u < n; u++ {
		for v := u + 1; v < n; v++ {
			fullCut := edmondsKarpPairMinCut(n, spec.Edges, u, v)
			spCut := edmondsKarpPairMinCut(n, sparseEdges, u, v)
			wantMin := min(k, fullCut)
			ok := spCut >= wantMin
			if !ok {
				preservesK = false
			}
			if (u == 0 && v == n-1) || (u == 1 && v == n-2) {
				audits = append(audits, PairCutAudit{
					PairLabel:      fmt.Sprintf("%s <-> %s", spec.NodeLabels[u], spec.NodeLabels[v]),
					FullGraphCut:   fullCut,
					SparsifierCut:  spCut,
					PreservedUpToK: ok,
				})
			}
		}
	}

	partLabels := make([]string, 0, len(partIdx))
	for _, idx := range partIdx {
		if idx >= 0 && idx < len(spec.NodeLabels) {
			partLabels = append(partLabels, spec.NodeLabels[idx])
		}
	}

	diamMS := weightedDiameterMS(n, sparseEdges)
	utilPct := math.Round((float64(diamMS)/float64(diamCap))*1000) / 10
	if lambdaMA < k {
		utilPct = 100.0
	}
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_NAGAMOCHI_K_FOREST_OPTIMAL"
	safe := forestsOK && preservesK && oracleMinCutOK && lambdaMA >= k && diamMS <= diamCap
	assurance := 100
	switch {
	case !forestsOK || !preservesK || !oracleMinCutOK || lambdaMA < k || diamMS > diamCap:
		verdict = "BREACH_NAGAMOCHI_MINCUT_DEFICIT"
		safe = false
		assurance = 28
	case diamMS >= int(float64(diamCap)*0.82):
		verdict = "WARN_NAGAMOCHI_DIAMETER_NEAR_CAP"
		safe = true
		assurance = 84
	}

	pruned := max(0, totalUnit-len(sparseEdges))
	diag := fmt.Sprintf(
		"Nagamochi-Ibaraki %s on %s: V=%d, G_k=%d<=%d (pruned %d/%d), lambda=%d (target k=%d), diam=%d/%dms.",
		verdict, name, n, len(sparseEdges), boundCap, pruned, totalUnit, lambdaMA, k, diamMS, diamCap,
	)

	digestMaterial := fmt.Sprintf("%s|%s|%d|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, n, len(sparseEdges), lambdaMA, k, diamMS, forestsOK, preservesK, oracleMinCutOK, verdict)
	sum := sha256.Sum256([]byte(digestMaterial))
	digestHex := hex.EncodeToString(sum[:])

	return &NagamochiReport{
		ProofID:                     "nag_" + digestHex[:12],
		TopologyName:                name,
		Preset:                      spec.Preset,
		VerticesCount:               n,
		UnitMultiEdgesTotal:         totalUnit,
		SparsifierEdgesKept:         len(sparseEdges),
		SparsifierBoundCap:          boundCap,
		PrunedRedundantEdges:        pruned,
		TargetK:                     k,
		GlobalMinCutLambda:          lambdaMA,
		MinCutPartitionLabels:       partLabels,
		SparsifierDiameterMS:        diamMS,
		MaxDiameterMSCap:            diamCap,
		RiskUtilizationPct:          utilPct,
		ClampedRiskRingPct:          ringPct,
		ForestsAcyclicBoundOK:       forestsOK,
		SparsifierPreservesKCutsOK:  preservesK,
		MaxFlowOracleExactMinCutOK:  oracleMinCutOK,
		AssuranceScorePct:           assurance,
		Diagnostic:                  diag,
		Forests:                     forests,
		PairAudits:                  audits,
		Verdict:                     verdict,
		GateNagamochiSafe:           safe,
		ProofDigestSHA256:           digestHex,
	}, nil
}
