// Package kruskal implements Kruskal's O(E log E) graphic-matroid greedy
// minimum-weight spanning basis synthesis via path-compressed Union-Find,
// verifying the strong matroid basis exchange axiom across every fundamental
// circuit and computing Betti-1 cycle-space rank beta_1 = E - V + C using only stdlib.
package kruskal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// ReplicationLink models an undirected bare-metal storage/quorum replication link.
type ReplicationLink struct {
	NodeU      string  `json:"node_u"`
	NodeV      string  `json:"node_v"`
	WeightMS   float64 `json:"weight_ms"`
	IOPSQuotaK float64 `json:"iops_quota_k"`
}

// KruskalSpec configures a Kruskal graphic-matroid basis & cycle-space audit.
type KruskalSpec struct {
	MatroidName       string            `json:"matroid_name"`
	Preset            string            `json:"preset"`
	Nodes             []string          `json:"nodes"`
	CandidateLinks    []ReplicationLink `json:"candidate_links"`
	BasisWeightCapMS  float64           `json:"basis_weight_cap_ms"`
	WarnWeightRatio   float64           `json:"warn_weight_ratio"`
	MinCycleRankBeta1 int               `json:"min_cycle_rank_beta1"`
}

// KruskalBasisEdgeItem summarizes one edge in the greedy graphic-matroid basis B.
type KruskalBasisEdgeItem struct {
	EdgeLabel          string  `json:"edge_label"`
	SortedRankOrder    int     `json:"sorted_rank_order"`
	WeightMS           float64 `json:"weight_ms"`
	IOPSQuotaK         float64 `json:"iops_quota_k"`
	CircuitsContaining int     `json:"circuits_containing"`
	ClampedWeightPct   int     `json:"clamped_weight_pct"`
}

// KruskalReport holds the certified graphic-matroid basis, exchange-axiom proof, and Betti-1 rank.
type KruskalReport struct {
	ProofID                   string                 `json:"proof_id"`
	MatroidName               string                 `json:"matroid_name"`
	Preset                    string                 `json:"preset"`
	NodesCount                int                    `json:"nodes_count"`
	GroundSetEdgesE           int                    `json:"ground_set_edges_e"`
	MatroidRankR              int                    `json:"matroid_rank_r"`
	ConnectedComponentsC      int                    `json:"connected_components_c"`
	FundamentalCyclesBetti1   int                    `json:"fundamental_cycles_betti1"`
	MinCycleRankBeta1         int                    `json:"min_cycle_rank_beta1"`
	TotalBasisWeightMS        float64                `json:"total_basis_weight_ms"`
	BasisWeightCapMS          float64                `json:"basis_weight_cap_ms"`
	MinChordExchangeMarginMS  float64                `json:"min_chord_exchange_margin_ms"`
	WeightUtilizationPct      float64                `json:"weight_utilization_pct"`
	ClampedWeightRingPct      int                    `json:"clamped_weight_ring_pct"`
	FullSpanningRankVerified  bool                   `json:"full_spanning_rank_verified"`
	MatroidExchangeVerified   bool                   `json:"matroid_exchange_verified"`
	SubmodularRankVerified    bool                   `json:"submodular_rank_verified"`
	AssuranceScorePct         int                    `json:"assurance_score_pct"`
	Diagnostic                string                 `json:"diagnostic"`
	BasisEdges                []KruskalBasisEdgeItem `json:"basis_edges"`
	Verdict                   string                 `json:"verdict"`
	GateMatroidSafe           bool                   `json:"gate_matroid_safe"`
	ProofDigestSHA256         string                 `json:"proof_digest_sha256"`
}

// PresetKruskalSpec returns one of three canonical storage-quorum graphic-matroid presets.
func PresetKruskalSpec(preset, matroidName string) KruskalSpec {
	name := strings.TrimSpace(matroidName)
	if name == "" {
		name = "kruskal-quorum-matroid-v45"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_kruskal_matroid_basis_optimal"
	}

	nodes := []string{
		"nvme_q01",
		"nvme_q02",
		"nvme_q03",
		"nvme_q04",
		"nvme_q05",
		"nvme_q06",
		"nvme_q07",
	}

	switch p {
	case "sparse_cycle_space_redundancy_warn":
		// V=7, E=8, C=1 -> Rank=6, Betti-1 = 8 - 7 + 1 = 2 < 4 min cycle rank, basis weight = 57.0ms <= 65.0ms
		return KruskalSpec{
			MatroidName:       name,
			Preset:            p,
			Nodes:             nodes,
			BasisWeightCapMS:  65.0,
			WarnWeightRatio:   0.84,
			MinCycleRankBeta1: 4,
			CandidateLinks: []ReplicationLink{
				{NodeU: "nvme_q01", NodeV: "nvme_q02", WeightMS: 8.5, IOPSQuotaK: 180},
				{NodeU: "nvme_q02", NodeV: "nvme_q03", WeightMS: 9.0, IOPSQuotaK: 180},
				{NodeU: "nvme_q03", NodeV: "nvme_q04", WeightMS: 9.5, IOPSQuotaK: 180},
				{NodeU: "nvme_q04", NodeV: "nvme_q05", WeightMS: 10.0, IOPSQuotaK: 180},
				{NodeU: "nvme_q05", NodeV: "nvme_q06", WeightMS: 10.0, IOPSQuotaK: 180},
				{NodeU: "nvme_q06", NodeV: "nvme_q07", WeightMS: 10.0, IOPSQuotaK: 180},
				{NodeU: "nvme_q01", NodeV: "nvme_q04", WeightMS: 13.5, IOPSQuotaK: 140},
				{NodeU: "nvme_q04", NodeV: "nvme_q07", WeightMS: 14.0, IOPSQuotaK: 140},
			},
		}

	case "rank_deficient_quorum_split_breach":
		// Disconnected quorum islands {q01..q04} and {q05..q07}: C=2 -> Rank=5 < V-1=6
		return KruskalSpec{
			MatroidName:       name,
			Preset:            p,
			Nodes:             nodes,
			BasisWeightCapMS:  65.0,
			WarnWeightRatio:   0.84,
			MinCycleRankBeta1: 4,
			CandidateLinks: []ReplicationLink{
				{NodeU: "nvme_q01", NodeV: "nvme_q02", WeightMS: 6.0, IOPSQuotaK: 220},
				{NodeU: "nvme_q02", NodeV: "nvme_q03", WeightMS: 6.5, IOPSQuotaK: 220},
				{NodeU: "nvme_q03", NodeV: "nvme_q04", WeightMS: 7.0, IOPSQuotaK: 220},
				{NodeU: "nvme_q01", NodeV: "nvme_q04", WeightMS: 9.0, IOPSQuotaK: 180},
				{NodeU: "nvme_q05", NodeV: "nvme_q06", WeightMS: 6.5, IOPSQuotaK: 220},
				{NodeU: "nvme_q06", NodeV: "nvme_q07", WeightMS: 7.0, IOPSQuotaK: 220},
				{NodeU: "nvme_q05", NodeV: "nvme_q07", WeightMS: 9.5, IOPSQuotaK: 180},
			},
		}

	default:
		// V=7, E=12, C=1 -> Rank=6, Betti-1 = 12 - 7 + 1 = 6 >= 4, basis weight = 40.5ms <= 54.6ms
		return KruskalSpec{
			MatroidName:       name,
			Preset:            "certified_kruskal_matroid_basis_optimal",
			Nodes:             nodes,
			BasisWeightCapMS:  65.0,
			WarnWeightRatio:   0.84,
			MinCycleRankBeta1: 4,
			CandidateLinks: []ReplicationLink{
				{NodeU: "nvme_q01", NodeV: "nvme_q02", WeightMS: 5.5, IOPSQuotaK: 320},
				{NodeU: "nvme_q02", NodeV: "nvme_q03", WeightMS: 6.0, IOPSQuotaK: 320},
				{NodeU: "nvme_q03", NodeV: "nvme_q04", WeightMS: 6.5, IOPSQuotaK: 300},
				{NodeU: "nvme_q04", NodeV: "nvme_q05", WeightMS: 7.0, IOPSQuotaK: 300},
				{NodeU: "nvme_q05", NodeV: "nvme_q06", WeightMS: 7.5, IOPSQuotaK: 280},
				{NodeU: "nvme_q06", NodeV: "nvme_q07", WeightMS: 8.0, IOPSQuotaK: 280},
				{NodeU: "nvme_q01", NodeV: "nvme_q07", WeightMS: 10.5, IOPSQuotaK: 240},
				{NodeU: "nvme_q01", NodeV: "nvme_q04", WeightMS: 11.0, IOPSQuotaK: 240},
				{NodeU: "nvme_q02", NodeV: "nvme_q05", WeightMS: 11.5, IOPSQuotaK: 220},
				{NodeU: "nvme_q03", NodeV: "nvme_q06", WeightMS: 12.0, IOPSQuotaK: 220},
				{NodeU: "nvme_q04", NodeV: "nvme_q07", WeightMS: 12.5, IOPSQuotaK: 220},
				{NodeU: "nvme_q02", NodeV: "nvme_q07", WeightMS: 13.0, IOPSQuotaK: 200},
			},
		}
	}
}

type kruskalEdge struct {
	origIdx int
	u, v    int
	lo, hi  int
	w       float64
	iops    float64
}

type basisAdj struct {
	to       int
	basisPos int
	w        float64
}

// CertifyKruskalMatroid synthesizes the minimum-weight graphic-matroid basis and audits exchange/Betti-1 invariants.
func CertifyKruskalMatroid(spec KruskalSpec) (*KruskalReport, error) {
	v := len(spec.Nodes)
	if v < 2 {
		return nil, errors.New("kruskal: at least 2 nodes required")
	}
	if len(spec.CandidateLinks) == 0 {
		return nil, errors.New("kruskal: at least 1 candidate link required")
	}
	capMS := spec.BasisWeightCapMS
	if capMS <= 0 {
		capMS = 65.0
	}
	warnRatio := spec.WarnWeightRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.84
	}
	minBeta1 := spec.MinCycleRankBeta1
	if minBeta1 <= 0 {
		minBeta1 = 4
	}

	idxOf := make(map[string]int, v)
	for i, raw := range spec.Nodes {
		nm := strings.TrimSpace(raw)
		if nm == "" {
			return nil, fmt.Errorf("kruskal: empty node at %d", i)
		}
		if _, dup := idxOf[nm]; dup {
			return nil, fmt.Errorf("kruskal: duplicate node %q", nm)
		}
		idxOf[nm] = i
	}

	edges := make([]kruskalEdge, 0, len(spec.CandidateLinks))
	for i, lk := range spec.CandidateLinks {
		u, okU := idxOf[strings.TrimSpace(lk.NodeU)]
		wIdx, okV := idxOf[strings.TrimSpace(lk.NodeV)]
		if !okU || !okV {
			return nil, fmt.Errorf("kruskal: unknown endpoint in (%q -- %q)", lk.NodeU, lk.NodeV)
		}
		if u == wIdx {
			continue
		}
		if lk.WeightMS <= 0 || math.IsNaN(lk.WeightMS) || math.IsInf(lk.WeightMS, 0) {
			return nil, errors.New("kruskal: link weight must be > 0 and finite")
		}
		iops := lk.IOPSQuotaK
		if iops <= 0 {
			iops = 200.0
		}
		lo, hi := u, wIdx
		if lo > hi {
			lo, hi = hi, lo
		}
		edges = append(edges, kruskalEdge{
			origIdx: i,
			u:       u,
			v:       wIdx,
			lo:      lo,
			hi:      hi,
			w:       lk.WeightMS,
			iops:    iops,
		})
	}
	if len(edges) == 0 {
		return nil, errors.New("kruskal: no non-loop links")
	}

	sort.Slice(edges, func(i, j int) bool {
		if math.Abs(edges[i].w-edges[j].w) > 1e-12 {
			return edges[i].w < edges[j].w
		}
		if edges[i].lo != edges[j].lo {
			return edges[i].lo < edges[j].lo
		}
		if edges[i].hi != edges[j].hi {
			return edges[i].hi < edges[j].hi
		}
		return edges[i].origIdx < edges[j].origIdx
	})

	parent := make([]int, v)
	ufRank := make([]int, v)
	for i := 0; i < v; i++ {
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
	union := func(a, b int) bool {
		ra, rb := find(a), find(b)
		if ra == rb {
			return false
		}
		if ufRank[ra] < ufRank[rb] {
			ra, rb = rb, ra
		}
		parent[rb] = ra
		if ufRank[ra] == ufRank[rb] {
			ufRank[ra]++
		}
		return true
	}

	inBasis := make([]bool, len(edges))
	var basisIndices []int
	adj := make([][]basisAdj, v)
	totalWeight := 0.0
	components := v

	for si, e := range edges {
		if union(e.u, e.v) {
			inBasis[si] = true
			bPos := len(basisIndices)
			basisIndices = append(basisIndices, si)
			totalWeight += e.w
			components--
			adj[e.u] = append(adj[e.u], basisAdj{to: e.v, basisPos: bPos, w: e.w})
			adj[e.v] = append(adj[e.v], basisAdj{to: e.u, basisPos: bPos, w: e.w})
		}
	}

	rankR := len(basisIndices)
	betti1 := len(edges) - v + components

	// Verify strong matroid basis exchange axiom on every fundamental circuit C(B, e)
	circuitHits := make([]int, rankR)
	exchangeOK := true
	minExchangeMargin := math.Inf(1)

	for si, chord := range edges {
		if inBasis[si] {
			continue
		}
		pathBasisPos, okPath := findFundamentalPath(v, adj, chord.u, chord.v)
		if !okPath || len(pathBasisPos) == 0 {
			exchangeOK = false
			continue
		}
		for _, bp := range pathBasisPos {
			circuitHits[bp]++
			fWeight := edges[basisIndices[bp]].w
			margin := chord.w - fWeight
			if margin < -1e-9 {
				exchangeOK = false
			}
			if margin < minExchangeMargin {
				minExchangeMargin = margin
			}
		}
	}
	if math.IsInf(minExchangeMargin, 1) {
		minExchangeMargin = 0.0
	}

	// Verify matroid rank submodularity r(A) + r(B) >= r(A union B) + r(A intersect B) on prefixes/halves
	half := len(edges) / 2
	setA := edges[:minInt(len(edges), half+2)]
	setB := edges[maxInt(0, half-1):]
	submodOK := computeGraphicRank(v, setA)+computeGraphicRank(v, setB) >=
		computeGraphicRank(v, edges)+computeGraphicRank(v, edges[maxInt(0, half-1):minInt(len(edges), half+2)])

	basisItems := make([]KruskalBasisEdgeItem, rankR)
	for bp, si := range basisIndices {
		e := edges[si]
		barPct := clampInt(int(math.Round(100.0*e.w/math.Max(1.0, capMS/float64(maxInt(1, v-1))*2.0))), 8, 100)
		basisItems[bp] = KruskalBasisEdgeItem{
			EdgeLabel:          fmt.Sprintf("%s -- %s", spec.Nodes[e.u], spec.Nodes[e.v]),
			SortedRankOrder:    si + 1,
			WeightMS:           roundTo(e.w, 3),
			IOPSQuotaK:         roundTo(e.iops, 1),
			CircuitsContaining: circuitHits[bp],
			ClampedWeightPct:   barPct,
		}
	}

	fullRankOK := components == 1 && rankR == v-1
	utilPct := 100.0 * totalWeight / capMS
	if !fullRankOK {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !fullRankOK || !exchangeOK || !submodularBool(submodOK) || totalWeight > capMS:
		verdict = "VIOLATED_MATROID_RANK_DEFICIENT"
		gateOK = false
		score = 17
		diag = fmt.Sprintf("Graphic matroid failed spanning rank or cap: rank=%d/%d (components=%d), weight=%.1fms/%.1fms.",
			rankR, v-1, components, totalWeight, capMS)
	case betti1 < minBeta1 || totalWeight >= warnRatio*capMS:
		verdict = "WARN_CYCLE_RANK_REDUNDANCY_LOW"
		gateOK = true
		score = 79
		diag = fmt.Sprintf("Kruskal matroid basis optimal (%.1fms/%.1fms), but Betti-1 cycle rank beta_1=%d < %d or weight margin tight.",
			totalWeight, capMS, betti1, minBeta1)
	default:
		verdict = "CERTIFIED_KRUSKAL_MATROID_BASIS_OPTIMAL"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Kruskal graphic-matroid basis: rank=%d, weight=%.1fms <= %.1fms, cycle rank beta_1=%d >= %d, exchange margin=+%.1fms.",
			rankR, totalWeight, capMS, betti1, minBeta1, minExchangeMargin)
	}

	rep := &KruskalReport{
		MatroidName:              strings.TrimSpace(spec.MatroidName),
		Preset:                   strings.TrimSpace(spec.Preset),
		NodesCount:               v,
		GroundSetEdgesE:          len(edges),
		MatroidRankR:             rankR,
		ConnectedComponentsC:     components,
		FundamentalCyclesBetti1:  betti1,
		MinCycleRankBeta1:        minBeta1,
		TotalBasisWeightMS:       roundTo(totalWeight, 3),
		BasisWeightCapMS:         roundTo(capMS, 3),
		MinChordExchangeMarginMS: roundTo(minExchangeMargin, 3),
		WeightUtilizationPct:     roundTo(utilPct, 2),
		ClampedWeightRingPct:     ringPct,
		FullSpanningRankVerified: fullRankOK,
		MatroidExchangeVerified:  exchangeOK,
		SubmodularRankVerified:   submodOK,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		BasisEdges:               basisItems,
		Verdict:                  verdict,
		GateMatroidSafe:          gateOK,
	}
	if rep.MatroidName == "" {
		rep.MatroidName = "kruskal-quorum-matroid-v45"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "krk_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func submodularBool(b bool) bool { return b }

func findFundamentalPath(v int, adj [][]basisAdj, src, dst int) ([]int, bool) {
	prevNode := make([]int, v)
	prevBP := make([]int, v)
	seen := make([]bool, v)
	for i := range prevNode {
		prevNode[i] = -1
		prevBP[i] = -1
	}
	q := []int{src}
	seen[src] = true
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur == dst {
			var bps []int
			for x := dst; x != src; x = prevNode[x] {
				bps = append(bps, prevBP[x])
			}
			return bps, true
		}
		for _, nb := range adj[cur] {
			if seen[nb.to] {
				continue
			}
			seen[nb.to] = true
			prevNode[nb.to] = cur
			prevBP[nb.to] = nb.basisPos
			q = append(q, nb.to)
		}
	}
	return nil, false
}

func computeGraphicRank(v int, sub []kruskalEdge) int {
	p := make([]int, v)
	for i := 0; i < v; i++ {
		p[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for p[x] != x {
			p[x] = p[p[x]]
			x = p[x]
		}
		return x
	}
	r := 0
	for _, e := range sub {
		ra, rb := find(e.u), find(e.v)
		if ra != rb {
			p[rb] = ra
			r++
		}
	}
	return r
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

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
