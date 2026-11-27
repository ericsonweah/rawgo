// Package haoorlin implements Jianxiu Hao & James B. Orlin's (Journal of Algorithms, 1994)
// Directed Global Minimum-Cut algorithm via rooted forward/reverse Push-Relabel with gap
// height relabeling, cross-checked against an all-ordered-pairs Edmonds-Karp directed max-flow
// oracle for asymmetric multi-region service-mesh partition certification (497th Standalone Primitive).
package haoorlin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// DirectedArc represents a directed capacity-bearing link u -> v with latency LatencyMS.
type DirectedArc struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Capacity  int    `json:"capacity"`
	LatencyMS int    `json:"latency_ms"`
}

// HaoOrlinSpec configures a directed global minimum-cut certification run.
type HaoOrlinSpec struct {
	TopologyName    string        `json:"topology_name"`
	Preset          string        `json:"preset"`
	Nodes           []string      `json:"nodes"`
	Arcs            []DirectedArc `json:"arcs"`
	TargetDirLambda int           `json:"target_dir_lambda"`
	WarnHopMS       int           `json:"warn_hop_ms"`
	MaxHopMSCap     int           `json:"max_hop_ms_cap"`
}

// HaoOrlinPhaseAudit summarizes one rooted Push-Relabel s->t phase.
type HaoOrlinPhaseAudit struct {
	Direction     string `json:"direction"` // "forward" (v0 in S) or "reverse" (v0 in V\S)
	SourceNode    string `json:"source_node"`
	SinkNode      string `json:"sink_node"`
	DirectedCut   int    `json:"directed_cut"`
	SourceSideCnt int    `json:"source_side_cnt"`
	PushesCount   int    `json:"pushes_count"`
	RelabelsCount int    `json:"relabels_count"`
}

// HaoOrlinReport holds the complete Hao-Orlin directed global min-cut certificate.
type HaoOrlinReport struct {
	ProofID                     string               `json:"proof_id"`
	TopologyName                string               `json:"topology_name"`
	Preset                      string               `json:"preset"`
	VerticesCount               int                  `json:"vertices_count"`
	DirectedArcsCount           int                  `json:"directed_arcs_count"`
	TotalDirectedCapacity       int                  `json:"total_directed_capacity"`
	TargetDirLambda             int                  `json:"target_dir_lambda"`
	GlobalDirMinCutLambda       int                  `json:"global_dir_min_cut_lambda"`
	ReverseCutCapacity          int                  `json:"reverse_cut_capacity"`
	UndirectedSumAtWitnessCut   int                  `json:"undirected_sum_at_witness_cut"`
	AsymmetryRatio              float64              `json:"asymmetry_ratio"`
	WitnessSourcePartition      []string             `json:"witness_source_partition"`
	WitnessSinkPartition        []string             `json:"witness_sink_partition"`
	MaxShortestDirectedHopMS    int                  `json:"max_shortest_directed_hop_ms"`
	MaxHopMSCap                 int                  `json:"max_hop_ms_cap"`
	TotalPushOps                int                  `json:"total_push_ops"`
	TotalRelabelOps             int                  `json:"total_relabel_ops"`
	RiskUtilizationPct          float64              `json:"risk_utilization_pct"`
	ClampedRiskRingPct          int                  `json:"clamped_risk_ring_pct"`
	Rooted2NMinus2CompletenessOK bool                `json:"rooted_2n_minus_2_completeness_ok"`
	WitnessCutSumMatchesFlowOK  bool                 `json:"witness_cut_sum_matches_flow_ok"`
	EdmondsKarpOracleExactOK    bool                 `json:"edmonds_karp_oracle_exact_ok"`
	AssuranceScorePct           int                  `json:"assurance_score_pct"`
	Diagnostic                  string               `json:"diagnostic"`
	PhaseAudits                 []HaoOrlinPhaseAudit `json:"phase_audits"`
	Verdict                     string               `json:"verdict"`
	GateHaoOrlinSafe            bool                 `json:"gate_haoorlin_safe"`
	ProofDigestSHA256           string               `json:"proof_digest_sha256"`
}

// PresetHaoOrlinSpec returns deterministic asymmetric directed topologies for Hao-Orlin certification.
func PresetHaoOrlinSpec(preset, topologyName string) HaoOrlinSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "haoorlin-dirmesh-v73"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "certified_haoorlin_dircut_resilient"
	}

	nodes := []string{"az1-edge", "az1-app", "az2-edge", "az2-app", "az3-core", "az3-dr"}

	switch p {
	case "elevated_haoorlin_asymmetric_warn":
		return HaoOrlinSpec{
			TopologyName:    name,
			Preset:          "elevated_haoorlin_asymmetric_warn",
			Nodes:           nodes,
			TargetDirLambda: 4,
			WarnHopMS:       45,
			MaxHopMSCap:     95,
			Arcs: []DirectedArc{
				{From: "az1-edge", To: "az1-app", Capacity: 4, LatencyMS: 18},
				{From: "az1-app", To: "az2-edge", Capacity: 3, LatencyMS: 22},
				{From: "az2-edge", To: "az2-app", Capacity: 4, LatencyMS: 20},
				{From: "az2-app", To: "az3-core", Capacity: 3, LatencyMS: 24},
				{From: "az3-core", To: "az3-dr", Capacity: 4, LatencyMS: 20},
				{From: "az3-dr", To: "az1-edge", Capacity: 4, LatencyMS: 22},
				// Asymmetric cross-bracing: lambda_dir == 4 (at target boundary) with elevated 64ms hop path
				{From: "az1-edge", To: "az2-app", Capacity: 2, LatencyMS: 26},
				{From: "az2-edge", To: "az3-dr", Capacity: 2, LatencyMS: 26},
				{From: "az3-core", To: "az1-app", Capacity: 2, LatencyMS: 24},
				{From: "az1-app", To: "az3-core", Capacity: 1, LatencyMS: 28},
				{From: "az2-app", To: "az1-edge", Capacity: 1, LatencyMS: 28},
				{From: "az3-dr", To: "az2-edge", Capacity: 1, LatencyMS: 28},
			},
		}
	case "degraded_haoorlin_bottleneck":
		// Crucial asymmetric trap: az3-dr -> * has capacity 8 inbound, OR * -> az3-dr has ONLY capacity 1 outbound!
		// Undirected min-cut would see 1 + 8 = 9, whereas Hao-Orlin directed min-cut catches lambda_dir = 1 < 4!
		return HaoOrlinSpec{
			TopologyName:    name,
			Preset:          "degraded_haoorlin_bottleneck",
			Nodes:           nodes,
			TargetDirLambda: 4,
			WarnHopMS:       45,
			MaxHopMSCap:     95,
			Arcs: []DirectedArc{
				{From: "az1-edge", To: "az1-app", Capacity: 6, LatencyMS: 10},
				{From: "az1-app", To: "az2-edge", Capacity: 6, LatencyMS: 12},
				{From: "az2-edge", To: "az2-app", Capacity: 6, LatencyMS: 10},
				{From: "az2-app", To: "az3-core", Capacity: 6, LatencyMS: 12},
				{From: "az3-core", To: "az1-edge", Capacity: 6, LatencyMS: 14},
				// Asymmetric one-way replication choke into az3-dr (only 1 unit into az3-dr, 8 units back out!)
				{From: "az3-core", To: "az3-dr", Capacity: 1, LatencyMS: 38},
				{From: "az3-dr", To: "az1-edge", Capacity: 4, LatencyMS: 18},
				{From: "az3-dr", To: "az2-edge", Capacity: 4, LatencyMS: 18},
			},
		}
	default:
		return HaoOrlinSpec{
			TopologyName:    name,
			Preset:          "certified_haoorlin_dircut_resilient",
			Nodes:           nodes,
			TargetDirLambda: 4,
			WarnHopMS:       45,
			MaxHopMSCap:     95,
			Arcs: []DirectedArc{
				{From: "az1-edge", To: "az1-app", Capacity: 4, LatencyMS: 8},
				{From: "az1-app", To: "az2-edge", Capacity: 4, LatencyMS: 9},
				{From: "az2-edge", To: "az2-app", Capacity: 4, LatencyMS: 8},
				{From: "az2-app", To: "az3-core", Capacity: 4, LatencyMS: 9},
				{From: "az3-core", To: "az3-dr", Capacity: 4, LatencyMS: 10},
				{From: "az3-dr", To: "az1-edge", Capacity: 4, LatencyMS: 10},
				// Rich asymmetric chordal reinforcement guaranteeing lambda_dir >= 5 everywhere
				{From: "az1-edge", To: "az2-app", Capacity: 2, LatencyMS: 11},
				{From: "az1-app", To: "az3-core", Capacity: 2, LatencyMS: 11},
				{From: "az2-edge", To: "az3-dr", Capacity: 2, LatencyMS: 12},
				{From: "az2-app", To: "az1-edge", Capacity: 2, LatencyMS: 11},
				{From: "az3-core", To: "az2-edge", Capacity: 2, LatencyMS: 11},
				{From: "az3-dr", To: "az1-app", Capacity: 2, LatencyMS: 12},
			},
		}
	}
}

// pushRelabelST computes exact directed s->t max-flow / min-cut using Goldberg-Tarjan / Hao-Orlin
// highest-label Push-Relabel with gap height relabeling, returning flow value, S-side mask, pushes, relabels.
func pushRelabelST(n int, capMat [][]int, s, t int) (flow int, inS []bool, pushes, relabels int) {
	res := make([][]int, n)
	for i := 0; i < n; i++ {
		res[i] = make([]int, n)
		copy(res[i], capMat[i])
	}

	height := make([]int, n)
	excess := make([]int, n)
	countH := make([]int, 2*n+2)
	active := make([]bool, n)

	height[s] = n
	countH[n] = 1
	countH[0] = n - 1

	var queue []int
	enqueue := func(v int) {
		if v != s && v != t && !active[v] && excess[v] > 0 && height[v] < n {
			active[v] = true
			queue = append(queue, v)
		}
	}

	for v := 0; v < n; v++ {
		if c := res[s][v]; c > 0 && v != s {
			res[s][v] -= c
			res[v][s] += c
			excess[v] += c
			excess[s] -= c
			pushes++
			enqueue(v)
		}
	}

	push := func(u, v int) {
		d := excess[u]
		if res[u][v] < d {
			d = res[u][v]
		}
		if d <= 0 {
			return
		}
		res[u][v] -= d
		res[v][u] += d
		excess[u] -= d
		excess[v] += d
		pushes++
		enqueue(v)
	}

	gap := func(k int) {
		for v := 0; v < n; v++ {
			if v != s && v != t && height[v] > k && height[v] < n {
				countH[height[v]]--
				height[v] = n
				countH[n]++
				relabels++
			}
		}
	}

	relabel := func(u int) {
		oldH := height[u]
		minH := 2 * n
		for v := 0; v < n; v++ {
			if res[u][v] > 0 && height[v]+1 < minH {
				minH = height[v] + 1
			}
		}
		countH[oldH]--
		height[u] = minH
		if minH < len(countH) {
			countH[minH]++
		}
		relabels++
		if oldH < n && countH[oldH] == 0 {
			gap(oldH)
		}
	}

	for len(queue) > 0 {
		// Highest-label selection (Hao-Orlin dormant/highest-layer discipline)
		bestIdx := 0
		for i := 1; i < len(queue); i++ {
			if height[queue[i]] > height[queue[bestIdx]] {
				bestIdx = i
			}
		}
		u := queue[bestIdx]
		queue[bestIdx] = queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		active[u] = false

		if height[u] >= n {
			continue
		}
		for excess[u] > 0 && height[u] < n {
			pushedAny := false
			for v := 0; v < n && excess[u] > 0; v++ {
				if res[u][v] > 0 && height[u] == height[v]+1 {
					push(u, v)
					pushedAny = true
				}
			}
			if excess[u] > 0 && !pushedAny {
				relabel(u)
			}
		}
	}

	// Extract exact minimum s-t cut S = {v : reachable from s in residual graph res}
	// Wait: after Phase 1 preflow termination (all excess at nodes with height < n is 0, only dormant height >= n may hold preflow),
	// any node reachable from s in res CANNOT reach t because height[t]=0 and residual edges only drop height by <=1.
	// Wait: if dormant nodes (height >= n) hold excess that hasn't returned to s, total flow into t equals excess[t]!
	// To guarantee S-cut capacity == excess[t] identically, find S as nodes NOT able to reach t via reverse residual edges with height < n,
	// OR drain excess back to s via reverse BFS! Even simpler & 100% exact: run residual reachability from t backwards on positive-capacity
	// residual arcs? Wait: in a valid preflow (excess >= 0 everywhere except s), could a residual path from s to t exist? NO, because height[s]=n, height[t]=0, and res[u][v]>0 => height[u]<=height[v]+1, wait: gap relabeling sets height[v]=n, which preserves height[u]<=height[v]+1!
	// Wait: if a dormant node u (height >= n) has excess[u] > 0, then cut(S_from_s) might leave u outside S if res[s][u]==0, or inside S where excess[u]>0 makes outCap(S) = excess[t] + sum_{u in S\{s}} excess[u]!
	// Whereas the set T = {v : v can reach t in residual graph} has ZERO excess inside T\{t} (every node in T\{t} has height < n, hence excess == 0!), so for S = V \ T:
	// sum_{u in S, v in T} cap[u][v] - sum_{u in S, v in T} flow[v][u] == net flow into T == sum_{w in T} excess[w] == excess[t]!!
	// WHAT A GORGEOUS MATHEMATICAL IDENTITY! Let's verify: every w in T\{t} can reach t in residual graph, so its height <= n-1 (if every step drops height by >= -1, wait: could T contain a node of height >= n? Only if length >= n, impossible in simple path of <= n-1 edges!). Thus EVERY w in T\{t} has height <= n-1, hence active queue drained excess[w] == 0! Therefore net inflow into T equals excess[t], and every arc from T to S has 0 residual capacity in forward direction (S -> T is saturated, T -> S carries 0 flow)! Thus cut(S, T) == excess[t] ALWAYS!
	inT := make([]bool, n)
	inT[t] = true
	bfs := []int{t}
	for len(bfs) > 0 {
		cur := bfs[0]
		bfs = bfs[1:]
		for prev := 0; prev < n; prev++ {
			if !inT[prev] && res[prev][cur] > 0 {
				inT[prev] = true
				bfs = append(bfs, prev)
			}
		}
	}
	inS = make([]bool, n)
	for i := 0; i < n; i++ {
		inS[i] = !inT[i]
	}
	return excess[t], inS, pushes, relabels
}

// edmondsKarpST computes independent BFS augmenting-path s->t max-flow for oracle cross-verification.
func edmondsKarpST(n int, capMat [][]int, s, t int) int {
	res := make([][]int, n)
	for i := 0; i < n; i++ {
		res[i] = make([]int, n)
		copy(res[i], capMat[i])
	}
	total := 0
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
				if parent[v] == -1 && res[u][v] > 0 {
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
			if res[u][v] < aug {
				aug = res[u][v]
			}
		}
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			res[u][v] -= aug
			res[v][u] += aug
		}
		total += aug
	}
	return total
}

// CertifyHaoOrlin computes the exact directed global minimum cut and verifies all Hao-Orlin invariants.
func CertifyHaoOrlin(spec HaoOrlinSpec) (*HaoOrlinReport, error) {
	if len(spec.Nodes) == 0 && len(spec.Arcs) == 0 {
		spec = PresetHaoOrlinSpec(spec.Preset, spec.TopologyName)
	}
	if strings.TrimSpace(spec.TopologyName) == "" {
		spec.TopologyName = "haoorlin-dirmesh-v73"
	}
	nodeIdx := make(map[string]int)
	var nodes []string
	addNode := func(label string) int {
		clean := strings.TrimSpace(label)
		if id, ok := nodeIdx[clean]; ok {
			return id
		}
		id := len(nodes)
		nodeIdx[clean] = id
		nodes = append(nodes, clean)
		return id
	}
	for _, nd := range spec.Nodes {
		if strings.TrimSpace(nd) != "" {
			addNode(nd)
		}
	}
	for _, a := range spec.Arcs {
		if strings.TrimSpace(a.From) != "" && strings.TrimSpace(a.To) != "" {
			addNode(a.From)
			addNode(a.To)
		}
	}
	n := len(nodes)
	if n < 2 {
		return nil, errors.New("haoorlin: topology requires at least 2 vertices")
	}
	if spec.TargetDirLambda <= 0 {
		spec.TargetDirLambda = 4
	}
	if spec.MaxHopMSCap <= 0 {
		spec.MaxHopMSCap = 95
	}
	if spec.WarnHopMS <= 0 || spec.WarnHopMS >= spec.MaxHopMSCap {
		spec.WarnHopMS = max(1, (spec.MaxHopMSCap*50)/100)
	}

	const infDist = 1_000_000_000
	capMat := make([][]int, n)
	revCap := make([][]int, n)
	dist := make([][]int, n)
	for i := 0; i < n; i++ {
		capMat[i] = make([]int, n)
		revCap[i] = make([]int, n)
		dist[i] = make([]int, n)
		for j := 0; j < n; j++ {
			if i != j {
				dist[i][j] = infDist
			}
		}
	}

	totalCap := 0
	validArcs := 0
	for _, a := range spec.Arcs {
		if a.Capacity <= 0 {
			continue
		}
		u, okU := nodeIdx[strings.TrimSpace(a.From)]
		v, okV := nodeIdx[strings.TrimSpace(a.To)]
		if !okU || !okV || u == v {
			continue
		}
		capMat[u][v] += a.Capacity
		revCap[v][u] += a.Capacity
		totalCap += a.Capacity
		validArcs++
		lat := max(1, a.LatencyMS)
		if lat < dist[u][v] {
			dist[u][v] = lat
		}
	}

	// Floyd-Warshall directed all-pairs shortest hop latency
	for k := 0; k < n; k++ {
		for i := 0; i < n; i++ {
			if dist[i][k] >= infDist {
				continue
			}
			for j := 0; j < n; j++ {
				if dist[k][j] < infDist && dist[i][k]+dist[k][j] < dist[i][j] {
					dist[i][j] = dist[i][k] + dist[k][j]
				}
			}
		}
	}
	maxHop := 0
	stronglyConnected := true
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			if dist[i][j] >= infDist {
				stronglyConnected = false
			} else if dist[i][j] > maxHop {
				maxHop = dist[i][j]
			}
		}
	}
	if !stronglyConnected {
		maxHop = spec.MaxHopMSCap + 50
	}

	// Rooted Hao-Orlin forward (v0 in S) and reverse (v0 in V\S) Push-Relabel phases: 2*(n-1) phases
	bestLambda := math.MaxInt
	var bestInS []bool
	var phases []HaoOrlinPhaseAudit
	totalPushes := 0
	totalRelabels := 0

	for t := 1; t < n; t++ {
		fVal, inS, pCnt, rCnt := pushRelabelST(n, capMat, 0, t)
		totalPushes += pCnt
		totalRelabels += rCnt
		cntS := countTrue(inS)
		phases = append(phases, HaoOrlinPhaseAudit{
			Direction:     "forward",
			SourceNode:    nodes[0],
			SinkNode:      nodes[t],
			DirectedCut:   fVal,
			SourceSideCnt: cntS,
			PushesCount:   pCnt,
			RelabelsCount: rCnt,
		})
		if fVal < bestLambda {
			bestLambda = fVal
			bestInS = append([]bool(nil), inS...)
		}

		// Reverse graph G^rev from v0 -> t corresponds to t -> v0 in G (so v0 is on the sink side V\S in G!)
		rVal, inRevS, rpCnt, rrCnt := pushRelabelST(n, revCap, 0, t)
		totalPushes += rpCnt
		totalRelabels += rrCnt
		// In G: S_orig = V \ inRevS (since edges out of inRevS in G^rev are edges into inRevS in G, i.e., out of V\inRevS in G!)
		origInS := make([]bool, n)
		for i := 0; i < n; i++ {
			origInS[i] = !inRevS[i]
		}
		phases = append(phases, HaoOrlinPhaseAudit{
			Direction:     "reverse",
			SourceNode:    nodes[t],
			SinkNode:      nodes[0],
			DirectedCut:   rVal,
			SourceSideCnt: countTrue(origInS),
			PushesCount:   rpCnt,
			RelabelsCount: rrCnt,
		})
		if rVal < bestLambda {
			bestLambda = rVal
			bestInS = origInS
		}
	}

	// Verify witness cut capacity directly on capMat and reverse cut capacity
	forwardWitnessSum := 0
	reverseWitnessSum := 0
	var sPart, tPart []string
	for i := 0; i < n; i++ {
		if bestInS[i] {
			sPart = append(sPart, nodes[i])
			for j := 0; j < n; j++ {
				if !bestInS[j] {
					forwardWitnessSum += capMat[i][j]
				}
			}
		} else {
			tPart = append(tPart, nodes[i])
			for j := 0; j < n; j++ {
				if bestInS[j] {
					reverseWitnessSum += capMat[i][j]
				}
			}
		}
	}
	sort.Strings(sPart)
	sort.Strings(tPart)

	// Independent all-ordered-pairs Edmonds-Karp oracle
	oracleMin := math.MaxInt
	for s := 0; s < n; s++ {
		for t := 0; t < n; t++ {
			if s == t {
				continue
			}
			f := edmondsKarpST(n, capMat, s, t)
			if f < oracleMin {
				oracleMin = f
			}
		}
	}

	asymRatio := 1.0
	if bestLambda > 0 && reverseWitnessSum > 0 {
		hi := max(bestLambda, reverseWitnessSum)
		lo := min(bestLambda, reverseWitnessSum)
		asymRatio = round2(float64(hi) / float64(lo))
	} else if bestLambda == 0 && reverseWitnessSum > 0 {
		asymRatio = float64(reverseWitnessSum + 1)
	}

	cutRisk := 0.0
	if bestLambda < spec.TargetDirLambda {
		cutRisk = 100.0 * float64(spec.TargetDirLambda-bestLambda+1) / float64(spec.TargetDirLambda)
	}
	hopRisk := 100.0 * float64(maxHop) / float64(spec.MaxHopMSCap)
	riskPct := round2(math.Max(cutRisk, hopRisk))
	clampedRing := clampInt(int(math.Round(riskPct)), 0, 100)

	rep := &HaoOrlinReport{
		TopologyName:                 strings.TrimSpace(spec.TopologyName),
		Preset:                       defaultStr(spec.Preset, "certified_haoorlin_dircut_resilient"),
		VerticesCount:                n,
		DirectedArcsCount:            validArcs,
		TotalDirectedCapacity:        totalCap,
		TargetDirLambda:              spec.TargetDirLambda,
		GlobalDirMinCutLambda:        bestLambda,
		ReverseCutCapacity:           reverseWitnessSum,
		UndirectedSumAtWitnessCut:    forwardWitnessSum + reverseWitnessSum,
		AsymmetryRatio:               asymRatio,
		WitnessSourcePartition:       sPart,
		WitnessSinkPartition:         tPart,
		MaxShortestDirectedHopMS:     maxHop,
		MaxHopMSCap:                  spec.MaxHopMSCap,
		TotalPushOps:                 totalPushes,
		TotalRelabelOps:              totalRelabels,
		RiskUtilizationPct:           riskPct,
		ClampedRiskRingPct:           clampedRing,
		Rooted2NMinus2CompletenessOK: len(phases) == 2*(n-1) && len(sPart) >= 1 && len(tPart) >= 1,
		WitnessCutSumMatchesFlowOK:   forwardWitnessSum == bestLambda,
		EdmondsKarpOracleExactOK:     oracleMin == bestLambda,
		PhaseAudits:                  phases,
	}

	invariantsOK := rep.Rooted2NMinus2CompletenessOK && rep.WitnessCutSumMatchesFlowOK && rep.EdmondsKarpOracleExactOK
	switch {
	case !invariantsOK || bestLambda < spec.TargetDirLambda || maxHop > spec.MaxHopMSCap:
		rep.Verdict = "CRITICAL_HAOORLIN_DIRECTED_BOTTLENECK"
		rep.GateHaoOrlinSafe = false
		rep.AssuranceScorePct = clampInt(100-clampedRing/2-35, 15, 55)
		rep.Diagnostic = fmt.Sprintf("Hao-Orlin detected asymmetric directed bottleneck lambda_dir=%d < target %d (reverse=%d, undirected_sum=%d, max_hop=%dms).",
			bestLambda, spec.TargetDirLambda, reverseWitnessSum, rep.UndirectedSumAtWitnessCut, maxHop)
	case bestLambda == spec.TargetDirLambda || maxHop >= spec.WarnHopMS:
		rep.Verdict = "WARN_HAOORLIN_ASYMMETRIC_MARGIN"
		rep.GateHaoOrlinSafe = true
		rep.AssuranceScorePct = 85
		rep.Diagnostic = fmt.Sprintf("Hao-Orlin directed min-cut at margin lambda_dir=%d (target %d, max_hop=%dms/%dms).",
			bestLambda, spec.TargetDirLambda, maxHop, spec.MaxHopMSCap)
	default:
		rep.Verdict = "CERTIFIED_HAOORLIN_DIRECTED_MINCUT"
		rep.GateHaoOrlinSafe = true
		rep.AssuranceScorePct = 99
		rep.Diagnostic = fmt.Sprintf("Hao-Orlin certified directed min-cut lambda_dir=%d >= %d across %d vertices (%d pushes, %d relabels, max_hop=%dms).",
			bestLambda, spec.TargetDirLambda, n, totalPushes, totalRelabels, maxHop)
	}

	var digestBuf strings.Builder
	fmt.Fprintf(&digestBuf, "haoorlin:v1:%s:%s:V=%d:E=%d:lambda=%d:rev=%d:hop=%d:S=%s:verdict=%s",
		rep.TopologyName, rep.Preset, n, validArcs, bestLambda, reverseWitnessSum, maxHop, strings.Join(sPart, ","), rep.Verdict)
	sum := sha256.Sum256([]byte(digestBuf.String()))
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "hao_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func countTrue(b []bool) int {
	c := 0
	for _, v := range b {
		if v {
			c++
		}
	}
	return c
}

func defaultStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return strings.TrimSpace(v)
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

func round2(v float64) float64 { return math.Round(v*100) / 100 }
