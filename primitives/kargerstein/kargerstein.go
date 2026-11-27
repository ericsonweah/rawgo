// Package kargerstein implements David R. Karger & Clifford Stein's (1996)
// O(n^2 log^3 n) recursive randomized contraction algorithm ("A New Approach to
// the Minimum Cut Problem", Journal of the ACM 43(4):601-640), splitting at
// t = ceil(1 + n/sqrt(2)) with exact base-case enumeration and deterministic
// Edmonds-Karp max-flow cross-certification.
package kargerstein

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks kargerstein as RawGo's 502nd standalone primitive.
const PrimitiveOrdinal = 502

// ErrInvalidKargerSteinSpec indicates an invalid topology specification.
var ErrInvalidKargerSteinSpec = errors.New("kargerstein: invalid topology specification")

// KargerSteinEdge defines an undirected weighted peering link between two nodes.
type KargerSteinEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Capacity int    `json:"capacity"`
	HopMS    int    `json:"hop_ms"`
}

// KargerSteinSpec configures a Karger-Stein FastCut global minimum-cut certification run.
type KargerSteinSpec struct {
	TopologyName    string            `json:"topology_name"`
	Preset          string            `json:"preset"`
	TargetLambda    int               `json:"target_lambda"`
	BoostedTrials   int               `json:"boosted_trials"`
	Seed            uint64            `json:"seed"`
	Nodes           []string          `json:"nodes"`
	Edges           []KargerSteinEdge `json:"edges"`
}

// KargerSteinTrialAudit records per-trial FastCut tree recursion telemetry.
type KargerSteinTrialAudit struct {
	TrialIndex          int      `json:"trial_index"`
	RootSplitTargetT    int      `json:"root_split_target_t"`
	RecursiveCallsCount int      `json:"recursive_calls_count"`
	BaseLeavesEvaluated int      `json:"base_leaves_evaluated"`
	DiscoveredCutValue  int      `json:"discovered_cut_value"`
	SmallerSideNodes    []string `json:"smaller_side_nodes"`
	HitGlobalOptimum    bool     `json:"hit_global_optimum"`
}

// KargerSteinReport summarizes Karger-Stein (1996) recursive FastCut global min-cut certification.
type KargerSteinReport struct {
	ProofID                     string                  `json:"proof_id"`
	PrimitiveOrdinal            int                     `json:"primitive_ordinal"`
	TopologyName                string                  `json:"topology_name"`
	Preset                      string                  `json:"preset"`
	VerticesCount               int                     `json:"vertices_count"`
	UndirectedEdgesCount        int                     `json:"undirected_edges_count"`
	TotalGraphCapacity          int                     `json:"total_graph_capacity"`
	RootSplitThresholdT         int                     `json:"root_split_threshold_t"`
	BoostedTrialsRun            int                     `json:"boosted_trials_run"`
	TotalRecursiveCalls         int                     `json:"total_recursive_calls"`
	TotalBaseLeavesEvaluated    int                     `json:"total_base_leaves_evaluated"`
	OptimumHitTrialsCount       int                     `json:"optimum_hit_trials_count"`
	DistinctMinCutsEnumerated   int                     `json:"distinct_min_cuts_enumerated"`
	TargetLambda                int                     `json:"target_lambda"`
	GlobalMinCutLambda          int                     `json:"global_min_cut_lambda"`
	DeterministicOracleLambda   int                     `json:"deterministic_oracle_lambda"`
	MinVertexDegree             int                     `json:"min_vertex_degree"`
	WitnessSideA                []string                `json:"witness_side_a"`
	WitnessSideB                []string                `json:"witness_side_b"`
	RiskUtilizationPct          float64                 `json:"risk_utilization_pct"`
	ClampedRiskRingPct          int                     `json:"clamped_risk_ring_pct"`
	SqrtTwoSplitThresholdOK     bool                    `json:"sqrt_two_split_threshold_ok"`
	WitnessCutCapacityExactOK   bool                    `json:"witness_cut_capacity_exact_ok"`
	EdmondsKarpOracleExactOK    bool                    `json:"edmonds_karp_oracle_exact_ok"`
	AssuranceScorePct           int                     `json:"assurance_score_pct"`
	Diagnostic                  string                  `json:"diagnostic"`
	TrialAudits                 []KargerSteinTrialAudit `json:"trial_audits"`
	Verdict                     string                  `json:"verdict"`
	GateKargerSteinSafe         bool                    `json:"gate_kargerstein_safe"`
	ProofDigestSHA256           string                  `json:"proof_digest_sha256"`
}

type splitMix64 struct {
	state uint64
}

func (r *splitMix64) nextU64() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *splitMix64) int64n(limit int64) int64 {
	if limit <= 1 {
		return 0
	}
	return int64(r.nextU64() % uint64(limit))
}

// contractedGraph represents a weighted undirected multigraph on k supernodes.
type contractedGraph struct {
	k       int
	members [][]int // original vertex indices per supernode
	capMat  []int   // k*k symmetric capacity matrix (zero diagonal)
}

func cloneContractedGraph(g contractedGraph) contractedGraph {
	mem := make([][]int, g.k)
	for i := 0; i < g.k; i++ {
		mem[i] = slices.Clone(g.members[i])
	}
	return contractedGraph{
		k:       g.k,
		members: mem,
		capMat:  slices.Clone(g.capMat),
	}
}

// SqrtTwoSplitTarget computes Karger-Stein's exact split threshold ceil(1 + k/sqrt(2)).
func SqrtTwoSplitTarget(k int) int {
	return int(math.Ceil(1.0 + float64(k)/math.Sqrt2))
}

// contractDownTo contracts random edges with probability proportional to capacity until <= targetVertices remain.
func contractDownTo(g contractedGraph, targetVertices int, rng *splitMix64) contractedGraph {
	cur := cloneContractedGraph(g)
	for cur.k > targetVertices {
		var totalW int64
		for u := 0; u < cur.k; u++ {
			row := u * cur.k
			for v := u + 1; v < cur.k; v++ {
				totalW += int64(cur.capMat[row+v])
			}
		}
		if totalW <= 0 {
			// Disconnected multigraph: zero cut exists; merge last two supernodes cleanly.
			u, v := cur.k-2, cur.k-1
			cur = mergeSupernodes(cur, u, v)
			continue
		}

		pick := rng.int64n(totalW)
		chosenU, chosenV := 0, 1
		var acc int64
		found := false
		for u := 0; u < cur.k && !found; u++ {
			row := u * cur.k
			for v := u + 1; v < cur.k; v++ {
				w := int64(cur.capMat[row+v])
				if w <= 0 {
					continue
				}
				acc += w
				if pick < acc {
					chosenU, chosenV = u, v
					found = true
					break
				}
			}
		}
		cur = mergeSupernodes(cur, chosenU, chosenV)
	}
	return cur
}

func mergeSupernodes(g contractedGraph, u, v int) contractedGraph {
	if u > v {
		u, v = v, u
	}
	newK := g.k - 1
	newMem := make([][]int, 0, newK)
	mapIdx := make([]int, g.k)
	nextIdx := 0
	for i := 0; i < g.k; i++ {
		if i == v {
			continue
		}
		mapIdx[i] = nextIdx
		cp := slices.Clone(g.members[i])
		if i == u {
			cp = append(cp, g.members[v]...)
			sort.Ints(cp)
		}
		newMem = append(newMem, cp)
		nextIdx++
	}
	mapIdx[v] = mapIdx[u]

	newMat := make([]int, newK*newK)
	for a := 0; a < g.k; a++ {
		ma := mapIdx[a]
		for b := a + 1; b < g.k; b++ {
			mb := mapIdx[b]
			if ma == mb {
				continue
			}
			w := g.capMat[a*g.k+b]
			newMat[ma*newK+mb] += w
			newMat[mb*newK+ma] += w
		}
	}
	return contractedGraph{
		k:       newK,
		members: newMem,
		capMat:  newMat,
	}
}

type fastCutResult struct {
	cutVal    int
	sideOrig  []int
	allMinSet map[string][]int
	recCalls  int
	baseLeafs int
	splitOK   bool
}

func canonicalSmallerSide(side []int, totalN int) ([]int, string) {
	inSide := make([]bool, totalN)
	for _, v := range side {
		inSide[v] = true
	}
	comp := make([]int, 0, totalN-len(side))
	for i := 0; i < totalN; i++ {
		if !inSide[i] {
			comp = append(comp, i)
		}
	}
	sA := slices.Clone(side)
	sort.Ints(sA)
	chooseA := true
	if len(comp) < len(sA) {
		chooseA = false
	} else if len(comp) == len(sA) && len(sA) > 0 && comp[0] < sA[0] {
		chooseA = false
	}
	chosen := sA
	if !chooseA {
		chosen = comp
	}
	var sb strings.Builder
	for i, idx := range chosen {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, "%d", idx)
	}
	return chosen, sb.String()
}

func fastCutRecursive(g contractedGraph, totalN int, rng *splitMix64) fastCutResult {
	res := fastCutResult{
		cutVal:    math.MaxInt,
		allMinSet: make(map[string][]int),
		recCalls:  1,
		splitOK:   true,
	}

	if g.k <= 6 {
		res.baseLeafs = 1
		limit := (1 << (g.k - 1)) - 1
		for mask := 1; mask <= limit; mask++ {
			cut := 0
			var side []int
			for u := 0; u < g.k; u++ {
				uIn := (mask & (1 << u)) != 0
				if uIn {
					side = append(side, g.members[u]...)
				}
				for v := u + 1; v < g.k; v++ {
					vIn := (mask & (1 << v)) != 0
					if uIn != vIn {
						cut += g.capMat[u*g.k+v]
					}
				}
			}
			canon, key := canonicalSmallerSide(side, totalN)
			if cut < res.cutVal {
				res.cutVal = cut
				res.sideOrig = canon
				clear(res.allMinSet)
				res.allMinSet[key] = canon
			} else if cut == res.cutVal {
				res.allMinSet[key] = canon
			}
		}
		return res
	}

	t := SqrtTwoSplitTarget(g.k)
	if t < 2 || t >= g.k {
		res.splitOK = false
		t = max(2, min(g.k-1, t))
	}

	g1 := contractDownTo(g, t, rng)
	r1 := fastCutRecursive(g1, totalN, rng)

	g2 := contractDownTo(g, t, rng)
	r2 := fastCutRecursive(g2, totalN, rng)

	res.recCalls += r1.recCalls + r2.recCalls
	res.baseLeafs += r1.baseLeafs + r2.baseLeafs
	res.splitOK = res.splitOK && r1.splitOK && r2.splitOK

	if r1.cutVal < r2.cutVal {
		res.cutVal = r1.cutVal
		res.sideOrig = r1.sideOrig
		res.allMinSet = r1.allMinSet
	} else if r2.cutVal < r1.cutVal {
		res.cutVal = r2.cutVal
		res.sideOrig = r2.sideOrig
		res.allMinSet = r2.allMinSet
	} else {
		res.cutVal = r1.cutVal
		res.sideOrig = r1.sideOrig
		res.allMinSet = r1.allMinSet
		for k, v := range r2.allMinSet {
			res.allMinSet[k] = v
		}
	}
	return res
}

// deterministicEdmondsKarpGlobalMinCut computes the exact global min-cut via n-1 rooted s-t max-flows.
func deterministicEdmondsKarpGlobalMinCut(n int, capMat []int) int {
	if n <= 1 {
		return 0
	}
	best := math.MaxInt
	for sink := 1; sink < n; sink++ {
		resCap := slices.Clone(capMat)
		flow := 0
		parent := make([]int, n)
		for {
			for i := range parent {
				parent[i] = -1
			}
			parent[0] = 0
			queue := []int{0}
			for len(queue) > 0 && parent[sink] == -1 {
				u := queue[0]
				queue = queue[1:]
				for v := 0; v < n; v++ {
					if parent[v] == -1 && resCap[u*n+v] > 0 {
						parent[v] = u
						queue = append(queue, v)
					}
				}
			}
			if parent[sink] == -1 {
				break
			}
			aug := math.MaxInt
			for v := sink; v != 0; v = parent[v] {
				u := parent[v]
				aug = min(aug, resCap[u*n+v])
			}
			for v := sink; v != 0; v = parent[v] {
				u := parent[v]
				resCap[u*n+v] -= aug
				resCap[v*n+u] += aug
			}
			flow += aug
		}
		best = min(best, flow)
	}
	return best
}

// PresetKargerSteinSpec returns deterministic mesh presets for Karger-Stein (1996) FastCut certification.
func PresetKargerSteinSpec(preset, topologyName string) KargerSteinSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "kargerstein-fastcut-v74"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_kargerstein_fastcut_resilient"
	}

	nodes := []string{
		"edge-iad-1", "edge-iad-2", "edge-ord-1", "edge-ord-2",
		"core-fra-1", "core-fra-2", "core-ams-1", "core-ams-2",
		"vault-sjc-1", "vault-sjc-2",
	}

	switch p {
	case "elevated_kargerstein_margin_warn":
		return KargerSteinSpec{
			TopologyName:  name,
			Preset:        p,
			TargetLambda:  10,
			BoostedTrials: 6,
			Nodes:         nodes,
			Edges: []KargerSteinEdge{
				{From: "edge-iad-1", To: "edge-iad-2", Capacity: 9, HopMS: 2},
				{From: "edge-iad-1", To: "edge-ord-1", Capacity: 6, HopMS: 9},
				{From: "edge-iad-2", To: "edge-ord-2", Capacity: 6, HopMS: 9},
				{From: "edge-iad-1", To: "edge-ord-2", Capacity: 3, HopMS: 10},
				{From: "edge-iad-2", To: "edge-ord-1", Capacity: 3, HopMS: 10},
				{From: "edge-ord-1", To: "edge-ord-2", Capacity: 9, HopMS: 2},
				// Exact non-trivial 4-vs-6 trans-oceanic cut = 5 + 5 = 10 == TargetLambda (WARN)
				{From: "edge-ord-1", To: "core-fra-1", Capacity: 5, HopMS: 42},
				{From: "edge-ord-2", To: "core-fra-2", Capacity: 5, HopMS: 44},
				{From: "core-fra-1", To: "core-fra-2", Capacity: 9, HopMS: 2},
				{From: "core-fra-1", To: "core-ams-1", Capacity: 7, HopMS: 6},
				{From: "core-fra-2", To: "core-ams-2", Capacity: 7, HopMS: 6},
				{From: "core-ams-1", To: "core-ams-2", Capacity: 9, HopMS: 2},
				{From: "core-ams-1", To: "vault-sjc-1", Capacity: 7, HopMS: 55},
				{From: "core-ams-2", To: "vault-sjc-2", Capacity: 7, HopMS: 55},
				{From: "vault-sjc-1", To: "vault-sjc-2", Capacity: 9, HopMS: 2},
				{From: "core-fra-1", To: "vault-sjc-1", Capacity: 4, HopMS: 60},
				{From: "core-fra-2", To: "vault-sjc-2", Capacity: 4, HopMS: 60},
			},
		}

	case "degraded_kargerstein_bridge_choke":
		return KargerSteinSpec{
			TopologyName:  name,
			Preset:        p,
			TargetLambda:  10,
			BoostedTrials: 6,
			Nodes:         nodes,
			Edges: []KargerSteinEdge{
				{From: "edge-iad-1", To: "edge-iad-2", Capacity: 9, HopMS: 2},
				{From: "edge-iad-1", To: "edge-ord-1", Capacity: 7, HopMS: 9},
				{From: "edge-iad-2", To: "edge-ord-2", Capacity: 7, HopMS: 9},
				{From: "edge-ord-1", To: "edge-ord-2", Capacity: 9, HopMS: 2},
				// Fragile 2-unit trans-oceanic bottleneck (< TargetLambda=10 -> CRITICAL)
				{From: "edge-ord-1", To: "core-fra-1", Capacity: 2, HopMS: 48},
				{From: "core-fra-1", To: "core-fra-2", Capacity: 9, HopMS: 2},
				{From: "core-fra-1", To: "core-ams-1", Capacity: 7, HopMS: 6},
				{From: "core-fra-2", To: "core-ams-2", Capacity: 7, HopMS: 6},
				{From: "core-ams-1", To: "core-ams-2", Capacity: 9, HopMS: 2},
				{From: "core-ams-1", To: "vault-sjc-1", Capacity: 7, HopMS: 52},
				{From: "core-ams-2", To: "vault-sjc-2", Capacity: 7, HopMS: 52},
				{From: "vault-sjc-1", To: "vault-sjc-2", Capacity: 9, HopMS: 2},
			},
		}

	default:
		return KargerSteinSpec{
			TopologyName:  name,
			Preset:        "certified_kargerstein_fastcut_resilient",
			TargetLambda:  10,
			BoostedTrials: 6,
			Nodes:         nodes,
			Edges: []KargerSteinEdge{
				{From: "edge-iad-1", To: "edge-iad-2", Capacity: 8, HopMS: 2},
				{From: "edge-iad-1", To: "edge-ord-1", Capacity: 6, HopMS: 8},
				{From: "edge-iad-2", To: "edge-ord-2", Capacity: 6, HopMS: 8},
				{From: "edge-ord-1", To: "edge-ord-2", Capacity: 8, HopMS: 2},
				{From: "edge-ord-1", To: "core-fra-1", Capacity: 6, HopMS: 39},
				{From: "edge-ord-2", To: "core-fra-2", Capacity: 6, HopMS: 40},
				{From: "edge-iad-2", To: "core-ams-1", Capacity: 4, HopMS: 41},
				{From: "core-fra-1", To: "core-fra-2", Capacity: 8, HopMS: 2},
				{From: "core-fra-1", To: "core-ams-1", Capacity: 6, HopMS: 6},
				{From: "core-fra-2", To: "core-ams-2", Capacity: 6, HopMS: 6},
				{From: "core-ams-1", To: "core-ams-2", Capacity: 8, HopMS: 2},
				{From: "core-ams-1", To: "vault-sjc-1", Capacity: 6, HopMS: 48},
				{From: "core-ams-2", To: "vault-sjc-2", Capacity: 6, HopMS: 48},
				{From: "vault-sjc-1", To: "vault-sjc-2", Capacity: 8, HopMS: 2},
				{From: "edge-iad-1", To: "vault-sjc-1", Capacity: 5, HopMS: 34},
				{From: "edge-ord-2", To: "vault-sjc-2", Capacity: 4, HopMS: 36},
			},
		}
	}
}

// CertifyKargerStein executes Karger-Stein (1996) recursive FastCut across boosted trials
// and verifies the global minimum cut against deterministic Edmonds-Karp s-t max-flow.
func CertifyKargerStein(spec KargerSteinSpec) (*KargerSteinReport, error) {
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "kargerstein-fastcut-v74"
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
		return nil, fmt.Errorf("%w: at least 2 distinct nodes are required", ErrInvalidKargerSteinSpec)
	}
	if len(spec.Edges) == 0 {
		return nil, fmt.Errorf("%w: at least 1 undirected edge is required", ErrInvalidKargerSteinSpec)
	}

	capMat := make([]int, n*n)
	totalCap := 0
	validEdges := 0
	for idx, e := range spec.Edges {
		u, okU := nodeIdx[strings.TrimSpace(e.From)]
		v, okV := nodeIdx[strings.TrimSpace(e.To)]
		if !okU || !okV || u == v || e.Capacity <= 0 {
			return nil, fmt.Errorf("%w: invalid edge %d (%q <-> %q cap=%d)", ErrInvalidKargerSteinSpec, idx, e.From, e.To, e.Capacity)
		}
		capMat[u*n+v] += e.Capacity
		capMat[v*n+u] += e.Capacity
		totalCap += e.Capacity
		validEdges++
	}

	minDeg := math.MaxInt
	for u := 0; u < n; u++ {
		deg := 0
		for v := 0; v < n; v++ {
			deg += capMat[u*n+v]
		}
		minDeg = min(minDeg, deg)
	}

	initMembers := make([][]int, n)
	for i := 0; i < n; i++ {
		initMembers[i] = []int{i}
	}
	rootGraph := contractedGraph{
		k:       n,
		members: initMembers,
		capMat:  capMat,
	}

	trials := spec.BoostedTrials
	if trials <= 0 {
		trials = max(4, int(math.Ceil(math.Log2(float64(n))*math.Log2(float64(n)))))
	}
	trials = min(trials, 24)

	seed := spec.Seed
	if seed == 0 {
		sh := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", name, spec.Preset, n, totalCap)))
		seed = binary.LittleEndian.Uint64(sh[:8])
	}
	rng := &splitMix64{state: seed}

	rootSplitT := SqrtTwoSplitTarget(n)
	if n <= 6 {
		rootSplitT = n
	}

	bestCut := math.MaxInt
	var bestSide []int
	globalMinSet := make(map[string][]int)
	rawTrials := make([]fastCutResult, trials)
	totRec := 0
	totLeaves := 0
	allSplitOK := true

	for t := 0; t < trials; t++ {
		tr := fastCutRecursive(rootGraph, n, rng)
		rawTrials[t] = tr
		totRec += tr.recCalls
		totLeaves += tr.baseLeafs
		allSplitOK = allSplitOK && tr.splitOK
		if tr.cutVal < bestCut {
			bestCut = tr.cutVal
			bestSide = tr.sideOrig
			clear(globalMinSet)
			for k, v := range tr.allMinSet {
				globalMinSet[k] = v
			}
		} else if tr.cutVal == bestCut {
			for k, v := range tr.allMinSet {
				globalMinSet[k] = v
			}
		}
	}

	// Deterministic lexicographic selection of canonical witness cut
	if len(globalMinSet) > 0 {
		keys := make([]string, 0, len(globalMinSet))
		for k := range globalMinSet {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		bestSide = globalMinSet[keys[0]]
	}

	audits := make([]KargerSteinTrialAudit, trials)
	optHits := 0
	for t, tr := range rawTrials {
		hit := tr.cutVal == bestCut
		if hit {
			optHits++
		}
		names := make([]string, len(tr.sideOrig))
		for i, idx := range tr.sideOrig {
			names[i] = nodes[idx]
		}
		audits[t] = KargerSteinTrialAudit{
			TrialIndex:          t + 1,
			RootSplitTargetT:    rootSplitT,
			RecursiveCallsCount: tr.recCalls,
			BaseLeavesEvaluated: tr.baseLeafs,
			DiscoveredCutValue:  tr.cutVal,
			SmallerSideNodes:    names,
			HitGlobalOptimum:    hit,
		}
	}

	inA := make([]bool, n)
	sideA := make([]string, 0, len(bestSide))
	for _, idx := range bestSide {
		inA[idx] = true
		sideA = append(sideA, nodes[idx])
	}
	sideB := make([]string, 0, n-len(bestSide))
	for i := 0; i < n; i++ {
		if !inA[i] {
			sideB = append(sideB, nodes[i])
		}
	}

	witnessCap := 0
	for u := 0; u < n; u++ {
		if !inA[u] {
			continue
		}
		for v := 0; v < n; v++ {
			if !inA[v] {
				witnessCap += capMat[u*n+v]
			}
		}
	}
	witnessExactOK := len(sideA) >= 1 && len(sideB) >= 1 && witnessCap == bestCut

	oracleLambda := deterministicEdmondsKarpGlobalMinCut(n, capMat)
	oracleExactOK := bestCut == oracleLambda

	targetLambda := spec.TargetLambda
	if targetLambda <= 0 {
		targetLambda = 8
	}

	// Risk utilization measures how close target_lambda is to saturating or exceeding GlobalMinCutLambda
	riskUtil := 100.0
	if bestCut > 0 {
		riskUtil = math.Round((float64(targetLambda)/float64(bestCut))*850.0) / 10.0
	}
	ringPct := int(math.Round(min(100.0, max(0.0, riskUtil))))

	verdict := "CERTIFIED_KARGERSTEIN_FASTCUT_MINCUT"
	gateSafe := true
	score := 99
	if !allSplitOK || !witnessExactOK || !oracleExactOK || bestCut < targetLambda {
		verdict = "CRITICAL_KARGERSTEIN_CUT_BOTTLENECK"
		gateSafe = false
		score = 34
	} else if bestCut == targetLambda {
		verdict = "WARN_KARGERSTEIN_CUT_MARGIN"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"Karger-Stein(1996) FastCut: V=%d E=%d split_t=%d trials=%d (opt_hits=%d/%d rec=%d leaves=%d) lambda=%d (EK_oracle=%d target=%d distinct_mincuts=%d) -> %s",
		n, validEdges, rootSplitT, trials, optHits, trials, totRec, totLeaves,
		bestCut, oracleLambda, targetLambda, len(globalMinSet), verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "kargerstein:v1:%d:%s:%s:%d:%d:%d:%d:%d:%d:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, n, validEdges, rootSplitT, bestCut, oracleLambda,
		len(globalMinSet), allSplitOK, witnessExactOK, oracleExactOK, verdict)
	for _, a := range sideA {
		_, _ = fmt.Fprintf(h, "|A:%s", a)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &KargerSteinReport{
		ProofID:                   "kstn_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              name,
		Preset:                    spec.Preset,
		VerticesCount:             n,
		UndirectedEdgesCount:      validEdges,
		TotalGraphCapacity:        totalCap,
		RootSplitThresholdT:       rootSplitT,
		BoostedTrialsRun:          trials,
		TotalRecursiveCalls:       totRec,
		TotalBaseLeavesEvaluated:  totLeaves,
		OptimumHitTrialsCount:     optHits,
		DistinctMinCutsEnumerated: len(globalMinSet),
		TargetLambda:              targetLambda,
		GlobalMinCutLambda:        bestCut,
		DeterministicOracleLambda: oracleLambda,
		MinVertexDegree:           minDeg,
		WitnessSideA:              sideA,
		WitnessSideB:              sideB,
		RiskUtilizationPct:        riskUtil,
		ClampedRiskRingPct:        ringPct,
		SqrtTwoSplitThresholdOK:   allSplitOK,
		WitnessCutCapacityExactOK: witnessExactOK,
		EdmondsKarpOracleExactOK:  oracleExactOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		TrialAudits:               audits,
		Verdict:                   verdict,
		GateKargerSteinSafe:       gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
