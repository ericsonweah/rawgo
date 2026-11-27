// Package tarjanvishkin implements Tarjan-Vishkin (SIAM J. Comput., 1985) biconnected
// ear-decomposition, articulation cut-vertex / bridge detection, Menger 2-vertex-disjoint
// path witnesses, and vertex-removal BFS oracle parity verification (489th RawGo Primitive).
package tarjanvishkin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// BackboneEdge defines an undirected weighted transit link in the multiregion topology.
type BackboneEdge struct {
	U         int    `json:"u"`
	V         int    `json:"v"`
	LatencyMS int    `json:"latency_ms"`
	Label     string `json:"label,omitempty"`
}

// DisjointPairQuery asks for two internally vertex-disjoint simple paths between Source and Target.
type DisjointPairQuery struct {
	QueryLabel string `json:"query_label"`
	Source     int    `json:"source"`
	Target     int    `json:"target"`
}

// TarjanVishkinSpec configures a Tarjan-Vishkin open ear decomposition & Menger certification run.
type TarjanVishkinSpec struct {
	TopologyName         string              `json:"topology_name"`
	Preset               string              `json:"preset"`
	VertexLabels         []string            `json:"vertex_labels"`
	Edges                []BackboneEdge      `json:"edges"`
	PairQueries          []DisjointPairQuery `json:"pair_queries"`
	MaxCombinedPathMSCap int                 `json:"max_combined_path_ms_cap"`
}

// EarChainItem summarizes one ear P_k in the open ear decomposition.
type EarChainItem struct {
	EarIndex       int      `json:"ear_index"`
	IsInitialCycle bool     `json:"is_initial_cycle"`
	NodesPath      []string `json:"nodes_path"`
	InternalCount  int      `json:"internal_count"`
	EarLatencyMS   int      `json:"ear_latency_ms"`
}

// DisjointPairAudit summarizes Menger 2-vertex-disjoint routing verification for one site pair.
type DisjointPairAudit struct {
	QueryLabel          string `json:"query_label"`
	PrimaryPath         string `json:"primary_path"`
	BackupDisjointPath  string `json:"backup_disjoint_path"`
	CombinedLatencyMS   int    `json:"combined_latency_ms"`
	TwoDisjointVerified bool   `json:"two_disjoint_verified"`
}

// TarjanVishkinReport summarizes a verified Tarjan-Vishkin ear decomposition & biconnectivity run.
type TarjanVishkinReport struct {
	ProofID                     string              `json:"proof_id"`
	TopologyName                string              `json:"topology_name"`
	Preset                      string              `json:"preset"`
	VerticesCount               int                 `json:"vertices_count"`
	EdgesCount                  int                 `json:"edges_count"`
	OpenEarsCount               int                 `json:"open_ears_count"`
	ExpectedCyclomaticEars      int                 `json:"expected_cyclomatic_ears"`
	ArticulationCutVertices     int                 `json:"articulation_cut_vertices"`
	CutVertexLabels             []string            `json:"cut_vertex_labels"`
	BridgeEdgesCount            int                 `json:"bridge_edges_count"`
	PairsVerifiedCount          int                 `json:"pairs_verified_count"`
	PeakCombinedDisjointMS      int                 `json:"peak_combined_disjoint_ms"`
	MaxCombinedPathMSCap        int                 `json:"max_combined_path_ms_cap"`
	LatencyUtilizationPct       float64             `json:"latency_utilization_pct"`
	ClampedLatencyRingPct       int                 `json:"clamped_latency_ring_pct"`
	WhitneyOpenEarValidOK       bool                `json:"whitney_open_ear_valid_ok"`
	MengerTwoVertexDisjointOK   bool                `json:"menger_two_vertex_disjoint_ok"`
	VertexDeletionOracleExactOK bool                `json:"vertex_deletion_oracle_exact_ok"`
	AssuranceScorePct           int                 `json:"assurance_score_pct"`
	Diagnostic                  string              `json:"diagnostic"`
	Ears                        []EarChainItem      `json:"ears"`
	PairAudits                  []DisjointPairAudit `json:"pair_audits"`
	Verdict                     string              `json:"verdict"`
	GateTarjanVishkinSafe       bool                `json:"gate_tarjan_vishkin_safe"`
	ProofDigestSHA256           string              `json:"proof_digest_sha256"`
}

type adjEdge struct {
	to      int
	edgeIdx int
	latMS   int
}

func computeCutVerticesAndBridges(vCount int, edges []BackboneEdge) ([]int, int, bool) {
	adj := make([][]adjEdge, vCount)
	for idx, e := range edges {
		adj[e.U] = append(adj[e.U], adjEdge{to: e.V, edgeIdx: idx, latMS: e.LatencyMS})
		adj[e.V] = append(adj[e.V], adjEdge{to: e.U, edgeIdx: idx, latMS: e.LatencyMS})
	}
	tin := make([]int, vCount)
	low := make([]int, vCount)
	for i := range tin {
		tin[i] = -1
	}
	isCut := make([]bool, vCount)
	bridges := 0
	timer := 0

	var dfs func(u, parentEdge int)
	dfs = func(u, parentEdge int) {
		tin[u] = timer
		low[u] = timer
		timer++
		children := 0
		for _, ae := range adj[u] {
			if ae.edgeIdx == parentEdge {
				continue
			}
			if tin[ae.to] != -1 {
				if tin[ae.to] < low[u] {
					low[u] = tin[ae.to]
				}
			} else {
				children++
				dfs(ae.to, ae.edgeIdx)
				if low[ae.to] < low[u] {
					low[u] = low[ae.to]
				}
				if parentEdge != -1 && low[ae.to] >= tin[u] {
					isCut[u] = true
				}
				if low[ae.to] > tin[u] {
					bridges++
				}
			}
		}
		if parentEdge == -1 && children > 1 {
			isCut[u] = true
		}
	}

	dfs(0, -1)
	connected := timer == vCount
	var cuts []int
	for u := 0; u < vCount; u++ {
		if isCut[u] {
			cuts = append(cuts, u)
		}
	}
	return cuts, bridges, connected
}

func oracleCutVertices(vCount int, edges []BackboneEdge) []int {
	adj := make([][]int, vCount)
	for _, e := range edges {
		adj[e.U] = append(adj[e.U], e.V)
		adj[e.V] = append(adj[e.V], e.U)
	}
	var cuts []int
	for removed := 0; removed < vCount; removed++ {
		start := 0
		if removed == 0 {
			start = 1
		}
		if start >= vCount {
			continue
		}
		vis := make([]bool, vCount)
		vis[removed] = true
		vis[start] = true
		q := []int{start}
		seen := 1
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, w := range adj[u] {
				if !vis[w] {
					vis[w] = true
					seen++
					q = append(q, w)
				}
			}
		}
		if seen < vCount-1 {
			cuts = append(cuts, removed)
		}
	}
	return cuts
}

func buildOpenEarDecomposition(vCount int, labels []string, edges []BackboneEdge) ([]EarChainItem, bool) {
	if vCount < 3 || len(edges) < vCount {
		return nil, false
	}
	adj := make([][]adjEdge, vCount)
	for idx, e := range edges {
		adj[e.U] = append(adj[e.U], adjEdge{to: e.V, edgeIdx: idx, latMS: e.LatencyMS})
		adj[e.V] = append(adj[e.V], adjEdge{to: e.U, edgeIdx: idx, latMS: e.LatencyMS})
	}

	tin := make([]int, vCount)
	for i := range tin {
		tin[i] = -1
	}
	parent := make([]int, vCount)
	parentEdge := make([]int, vCount)
	parentLat := make([]int, vCount)
	parent[0] = -1
	parentEdge[0] = -1

	isTreeEdge := make([]bool, len(edges))
	timer := 0

	var dfs func(u int)
	dfs = func(u int) {
		tin[u] = timer
		timer++
		for _, ae := range adj[u] {
			if ae.edgeIdx == parentEdge[u] {
				continue
			}
			if tin[ae.to] == -1 {
				parent[ae.to] = u
				parentEdge[ae.to] = ae.edgeIdx
				parentLat[ae.to] = ae.latMS
				isTreeEdge[ae.edgeIdx] = true
				dfs(ae.to)
			}
		}
	}
	dfs(0)
	if timer != vCount {
		return nil, false
	}

	type backEdge struct {
		edgeIdx int
		anc     int
		desc    int
		latMS   int
	}
	var backs []backEdge
	for idx, e := range edges {
		if isTreeEdge[idx] {
			continue
		}
		a, d := e.U, e.V
		if tin[a] > tin[d] {
			a, d = d, a
		}
		backs = append(backs, backEdge{edgeIdx: idx, anc: a, desc: d, latMS: e.LatencyMS})
	}
	sort.Slice(backs, func(i, j int) bool {
		if tin[backs[i].anc] != tin[backs[j].anc] {
			return tin[backs[i].anc] < tin[backs[j].anc]
		}
		return tin[backs[i].desc] > tin[backs[j].desc]
	})

	visitedV := make([]bool, vCount)
	usedEdge := make([]bool, len(edges))
	ears := make([]EarChainItem, 0, len(backs))

	for bIdx, be := range backs {
		if usedEdge[be.edgeIdx] {
			continue
		}
		usedEdge[be.edgeIdx] = true
		pathNodes := []int{be.anc, be.desc}
		latSum := be.latMS

		cur := be.desc
		if bIdx == 0 {
			visitedV[be.anc] = true
			for cur != be.anc {
				visitedV[cur] = true
				usedEdge[parentEdge[cur]] = true
				latSum += parentLat[cur]
				cur = parent[cur]
				pathNodes = append(pathNodes, cur)
			}
			lbls := make([]string, len(pathNodes))
			for i, v := range pathNodes {
				lbls[i] = labels[v]
			}
			ears = append(ears, EarChainItem{
				EarIndex:       0,
				IsInitialCycle: true,
				NodesPath:      lbls,
				InternalCount:  len(pathNodes) - 2,
				EarLatencyMS:   latSum,
			})
			continue
		}

		for !visitedV[cur] {
			visitedV[cur] = true
			pEdge := parentEdge[cur]
			if pEdge < 0 || usedEdge[pEdge] {
				return ears, false
			}
			usedEdge[pEdge] = true
			latSum += parentLat[cur]
			cur = parent[cur]
			pathNodes = append(pathNodes, cur)
		}
		if cur == be.anc || !visitedV[be.anc] {
			return ears, false
		}
		lbls := make([]string, len(pathNodes))
		for i, v := range pathNodes {
			lbls[i] = labels[v]
		}
		ears = append(ears, EarChainItem{
			EarIndex:       len(ears),
			IsInitialCycle: false,
			NodesPath:      lbls,
			InternalCount:  len(pathNodes) - 2,
			EarLatencyMS:   latSum,
		})
	}

	for v := 0; v < vCount; v++ {
		if !visitedV[v] {
			return ears, false
		}
	}
	for e := 0; e < len(edges); e++ {
		if !usedEdge[e] {
			return ears, false
		}
	}
	if len(ears) != len(edges)-vCount+1 {
		return ears, false
	}
	return ears, true
}

func findTwoVertexDisjointPaths(vCount int, labels []string, edges []BackboneEdge, s, t int) (string, string, int, bool) {
	if s < 0 || s >= vCount || t < 0 || t >= vCount || s == t {
		return "", "", 0, false
	}
	totalN := 2*vCount + 2*len(edges)
	type fEdge struct {
		to, rev, cap, cost int
	}
	g := make([][]fEdge, totalN)
	addDir := func(u, v, capVal, cost int) {
		g[u] = append(g[u], fEdge{to: v, rev: len(g[v]), cap: capVal, cost: cost})
		g[v] = append(g[v], fEdge{to: u, rev: len(g[u]) - 1, cap: 0, cost: -cost})
	}
	for v := 0; v < vCount; v++ {
		c := 1
		if v == s || v == t {
			c = 2
		}
		addDir(2*v, 2*v+1, c, 0)
	}
	edgeBase := 2 * vCount
	for idx, e := range edges {
		eNode := edgeBase + 2*idx
		addDir(2*e.U+1, eNode, 1, e.LatencyMS)
		addDir(2*e.V+1, eNode, 1, e.LatencyMS)
		addDir(eNode, eNode+1, 1, 0)
		addDir(eNode+1, 2*e.U, 1, 0)
		addDir(eNode+1, 2*e.V, 1, 0)
	}

	src := 2 * s
	snk := 2*t + 1
	const inf = 1 << 29
	totalCost := 0

	for step := 0; step < 2; step++ {
		dist := make([]int, totalN)
		prevU := make([]int, totalN)
		prevE := make([]int, totalN)
		inQ := make([]bool, totalN)
		for i := range dist {
			dist[i] = inf
			prevU[i] = -1
		}
		dist[src] = 0
		q := []int{src}
		inQ[src] = true
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			inQ[u] = false
			for ei, fe := range g[u] {
				if fe.cap > 0 && dist[u]+fe.cost < dist[fe.to] {
					dist[fe.to] = dist[u] + fe.cost
					prevU[fe.to] = u
					prevE[fe.to] = ei
					if !inQ[fe.to] {
						inQ[fe.to] = true
						q = append(q, fe.to)
					}
				}
			}
		}
		if dist[snk] == inf {
			return "", "", 0, false
		}
		totalCost += dist[snk]
		for cur := snk; cur != src; cur = prevU[cur] {
			pu := prevU[cur]
			ei := prevE[cur]
			rev := g[pu][ei].rev
			g[pu][ei].cap--
			g[cur][rev].cap++
		}
	}

	nextHop := make([][]int, vCount)
	for idx, e := range edges {
		eNode := edgeBase + 2*idx
		uToE, vToE, eToU, eToV := false, false, false, false
		for _, fe := range g[2*e.U+1] {
			if fe.to == eNode && fe.cap == 0 {
				uToE = true
			}
		}
		for _, fe := range g[2*e.V+1] {
			if fe.to == eNode && fe.cap == 0 {
				vToE = true
			}
		}
		for _, fe := range g[eNode+1] {
			if fe.to == 2*e.U && fe.cap == 0 {
				eToU = true
			}
			if fe.to == 2*e.V && fe.cap == 0 {
				eToV = true
			}
		}
		if uToE && eToV {
			nextHop[e.U] = append(nextHop[e.U], e.V)
		} else if vToE && eToU {
			nextHop[e.V] = append(nextHop[e.V], e.U)
		}
	}

	usedInternal := make([]bool, vCount)
	extractOne := func() (string, bool) {
		cur := s
		seq := []string{labels[s]}
		steps := 0
		for cur != t && steps <= vCount {
			if len(nextHop[cur]) == 0 {
				return "", false
			}
			nxt := nextHop[cur][0]
			nextHop[cur] = nextHop[cur][1:]
			if nxt != s && nxt != t {
				if usedInternal[nxt] {
					return "", false
				}
				usedInternal[nxt] = true
			}
			seq = append(seq, labels[nxt])
			cur = nxt
			steps++
		}
		return strings.Join(seq, " -> "), cur == t
	}
	p1, ok1 := extractOne()
	p2, ok2 := extractOne()
	if !ok1 || !ok2 {
		return "", "", 0, false
	}
	return p1, p2, totalCost, true
}

// PresetTarjanVishkinSpec returns one of the three canonical Tarjan-Vishkin biconnected ear presets.
func PresetTarjanVishkinSpec(preset, topologyName string) TarjanVishkinSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "tarjan-vishkin-backbone-v71"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "certified_tarjan_vishkin_open_ear_optimal"
	}

	labels := []string{
		"iad-core-0", "ord-core-1", "sfo-core-2", "fra-core-3",
		"ams-edge-4", "lhr-edge-5", "nrt-edge-6", "sin-edge-7",
		"syd-edge-8", "gru-edge-9", "yyz-edge-10", "dfw-edge-11",
	}
	cleanEdges := []BackboneEdge{
		{0, 1, 9, "iad-ord"}, {1, 2, 18, "ord-sfo"}, {2, 3, 24, "sfo-fra"}, {3, 4, 6, "fra-ams"},
		{4, 5, 7, "ams-lhr"}, {5, 6, 26, "lhr-nrt"}, {6, 7, 15, "nrt-sin"}, {7, 8, 17, "sin-syd"},
		{8, 9, 25, "syd-gru"}, {9, 10, 19, "gru-yyz"}, {10, 11, 11, "yyz-dfw"}, {11, 0, 10, "dfw-iad"},
		{0, 3, 18, "iad-fra"}, {0, 5, 16, "iad-lhr"}, {1, 11, 8, "ord-dfw"}, {2, 6, 20, "sfo-nrt"},
		{2, 8, 22, "sfo-syd"}, {3, 7, 24, "fra-sin"}, {4, 10, 17, "ams-yyz"}, {5, 9, 23, "lhr-gru"},
	}
	queries := []DisjointPairQuery{
		{QueryLabel: "iad-core-0 <-> sin-edge-7", Source: 0, Target: 7},
		{QueryLabel: "ord-core-1 <-> syd-edge-8", Source: 1, Target: 8},
		{QueryLabel: "lhr-edge-5 <-> dfw-edge-11", Source: 5, Target: 11},
	}

	switch p {
	case "ear_stretch_latency_near_cap_warn":
		return TarjanVishkinSpec{
			TopologyName:         name,
			Preset:               p,
			VertexLabels:         labels,
			Edges:                cleanEdges,
			PairQueries:          queries,
			MaxCombinedPathMSCap: 108,
		}
	case "articulation_cut_vertex_breach":
		brokenEdges := []BackboneEdge{
			{0, 1, 9, "iad-ord"}, {1, 2, 18, "ord-sfo"}, {2, 3, 24, "sfo-fra"}, {3, 0, 18, "fra-iad"},
			{3, 4, 6, "fra-ams-bridge"}, {4, 5, 7, "ams-lhr"}, {5, 6, 26, "lhr-nrt"}, {6, 4, 21, "nrt-ams"},
			{6, 7, 15, "nrt-sin-bridge"}, {7, 8, 17, "sin-syd"}, {8, 9, 25, "syd-gru"}, {9, 7, 29, "gru-sin"},
			{9, 10, 19, "gru-yyz-bridge"}, {10, 11, 11, "yyz-dfw"}, {11, 9, 28, "dfw-gru"},
		}
		return TarjanVishkinSpec{
			TopologyName:         name,
			Preset:               p,
			VertexLabels:         labels,
			Edges:                brokenEdges,
			PairQueries:          queries,
			MaxCombinedPathMSCap: 120,
		}
	default:
		return TarjanVishkinSpec{
			TopologyName:         name,
			Preset:               "certified_tarjan_vishkin_open_ear_optimal",
			VertexLabels:         labels,
			Edges:                cleanEdges,
			PairQueries:          queries,
			MaxCombinedPathMSCap: 150,
		}
	}
}

// CertifyTarjanVishkin executes Tarjan-Vishkin cut-vertex/bridge analysis, open ear decomposition,
// Menger 2-vertex-disjoint path synthesis, and vertex-removal BFS oracle parity verification.
func CertifyTarjanVishkin(spec TarjanVishkinSpec) (*TarjanVishkinReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		return nil, errors.New("tarjanvishkin: topology_name is required")
	}
	vCount := len(spec.VertexLabels)
	if vCount < 3 {
		return nil, errors.New("tarjanvishkin: at least 3 vertices are required")
	}
	if len(spec.Edges) < vCount-1 {
		return nil, errors.New("tarjanvishkin: insufficient edges")
	}
	for _, e := range spec.Edges {
		if e.U < 0 || e.U >= vCount || e.V < 0 || e.V >= vCount || e.U == e.V {
			return nil, fmt.Errorf("tarjanvishkin: invalid edge (%d, %d)", e.U, e.V)
		}
	}
	capMS := spec.MaxCombinedPathMSCap
	if capMS <= 0 {
		capMS = 150
	}

	cuts, bridges, connected := computeCutVerticesAndBridges(vCount, spec.Edges)
	oracleCuts := oracleCutVertices(vCount, spec.Edges)
	oracleExact := len(cuts) == len(oracleCuts)
	if oracleExact {
		for i := range cuts {
			if cuts[i] != oracleCuts[i] {
				oracleExact = false
				break
			}
		}
	}

	cutLabels := make([]string, len(cuts))
	for i, c := range cuts {
		cutLabels[i] = spec.VertexLabels[c]
	}

	expectedEars := len(spec.Edges) - vCount + 1
	var ears []EarChainItem
	whitneyOK := false
	if connected && len(cuts) == 0 && bridges == 0 {
		ears, whitneyOK = buildOpenEarDecomposition(vCount, spec.VertexLabels, spec.Edges)
	}

	audits := make([]DisjointPairAudit, 0, len(spec.PairQueries))
	mengerOK := true
	peakMS := 0
	for _, q := range spec.PairQueries {
		p1, p2, combMS, ok := findTwoVertexDisjointPaths(vCount, spec.VertexLabels, spec.Edges, q.Source, q.Target)
		if !ok {
			mengerOK = false
			p1 = "SINGLE_CUT_BOTTLENECK"
			p2 = "NONE"
			combMS = capMS + 40
		}
		if combMS > peakMS {
			peakMS = combMS
		}
		audits = append(audits, DisjointPairAudit{
			QueryLabel:          q.QueryLabel,
			PrimaryPath:         p1,
			BackupDisjointPath:  p2,
			CombinedLatencyMS:   combMS,
			TwoDisjointVerified: ok,
		})
	}

	utilPct := math.Round((float64(peakMS)/float64(capMS))*10000) / 100
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_TARJAN_VISHKIN_EAR_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !connected || len(cuts) > 0 || bridges > 0 || !whitneyOK || !mengerOK || !oracleExact || peakMS > capMS {
		verdict = "BREACH_TARJAN_VISHKIN_ARTICULATION_CUT"
		gateSafe = false
		assurance = 22
	} else if utilPct >= 75.0 {
		verdict = "WARN_TARJAN_VISHKIN_EAR_STRETCH_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	diag := fmt.Sprintf(
		"Tarjan-Vishkin %s on %s: V=%d, E=%d, ears=%d/%d, cuts=%d, bridges=%d, peakDisjoint=%dms/%dms (%.1f%%), whitney=%v, menger=%v, oracle=%v",
		verdict, name, vCount, len(spec.Edges), len(ears), expectedEars, len(cuts), bridges, peakMS, capMS, utilPct, whitneyOK, mengerOK, oracleExact,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "tv489|%s|%s|%d|%d|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, vCount, len(spec.Edges), len(ears), len(cuts), bridges, peakMS, whitneyOK, mengerOK, oracleExact, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &TarjanVishkinReport{
		ProofID:                     "tv_" + digest[:12],
		TopologyName:                name,
		Preset:                      spec.Preset,
		VerticesCount:               vCount,
		EdgesCount:                  len(spec.Edges),
		OpenEarsCount:               len(ears),
		ExpectedCyclomaticEars:      expectedEars,
		ArticulationCutVertices:     len(cuts),
		CutVertexLabels:             cutLabels,
		BridgeEdgesCount:            bridges,
		PairsVerifiedCount:          len(audits),
		PeakCombinedDisjointMS:      peakMS,
		MaxCombinedPathMSCap:        capMS,
		LatencyUtilizationPct:       utilPct,
		ClampedLatencyRingPct:       ringPct,
		WhitneyOpenEarValidOK:       whitneyOK,
		MengerTwoVertexDisjointOK:   mengerOK,
		VertexDeletionOracleExactOK: oracleExact,
		AssuranceScorePct:           assurance,
		Diagnostic:                  diag,
		Ears:                        ears,
		PairAudits:                  audits,
		Verdict:                     verdict,
		GateTarjanVishkinSafe:       gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
