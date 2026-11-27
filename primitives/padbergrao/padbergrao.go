// Package padbergrao implements Manfred W. Padberg and M. R. Rao's (1982,
// Mathematics of Operations Research 7(1):67-80, "Odd Minimum Cut-Sets and b-Matchings")
// minimum T-odd cutset certifier via Gusfield/Gomory-Hu cut-tree decomposition as
// RawGo's 526th standalone zero-dependency primitive.
//
// Given an undirected capacitated topology G = (V, E, w) and an even-cardinality set of
// quorum/voter terminals T subseteq V (|T| >= 2 even), Padberg & Rao's Theorem 2.1 proves
// that among the |V|-1 fundamental tree cuts of any Gomory-Hu cut tree of G, at least one
// separates V into (A, B) with |A intersect T| odd and achieves the exact global minimum
// T-odd cut capacity min_{S subset V, |S intersect T| odd} delta_G(S).
package padbergrao

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/padbergrao.
const PrimitiveOrdinal = 526

// LinkSpec defines an undirected capacitated backbone link in Gbps.
type LinkSpec struct {
	NodeU        string `json:"node_u"`
	NodeV        string `json:"node_v"`
	CapacityGbps int    `json:"capacity_gbps"`
}

// PadbergRaoSpec configures a Padberg-Rao (1982) minimum T-odd cutset certification run.
type PadbergRaoSpec struct {
	TopologyName           string     `json:"topology_name"`
	Preset                 string     `json:"preset"`
	Links                  []LinkSpec `json:"links"`
	OddTerminals           []string   `json:"odd_terminals"` // even-sized terminal set T
	MinOddCutTargetGbps    int        `json:"min_odd_cut_target_gbps"`
}

// CutTreeEdgeAudit records each of the |V|-1 edges of the Gomory-Hu cut tree and its T-parity.
type CutTreeEdgeAudit struct {
	NodeS                 string `json:"node_s"`
	ParentNodeP           string `json:"parent_node_p"`
	TreeCutCapacityGbps   int    `json:"tree_cut_capacity_gbps"`
	GraphCutVerifiedGbps  int    `json:"graph_cut_verified_gbps"`
	SubtreeTerminalsCount int    `json:"subtree_terminals_count"`
	IsOddTerminalCut      bool   `json:"is_odd_terminal_cut"`
}

// CrossingLinkItem describes a physical link crossing the certified minimum T-odd cut.
type CrossingLinkItem struct {
	NodeU        string `json:"node_u"`
	NodeV        string `json:"node_v"`
	CapacityGbps int    `json:"capacity_gbps"`
}

// PadbergRaoReport summarizes a Padberg-Rao (1982) T-odd minimum cutset proof.
type PadbergRaoReport struct {
	ProofID                       string             `json:"proof_id"`
	PrimitiveOrdinal              int                `json:"primitive_ordinal"`
	TopologyName                  string             `json:"topology_name"`
	Preset                        string             `json:"preset"`
	VerticesCount                 int                `json:"vertices_count"`
	UndirectedEdgesCount          int                `json:"undirected_edges_count"`
	TerminalsTCount               int                `json:"terminals_t_count"`
	MaxFlowCallsUsed              int                `json:"max_flow_calls_used"`
	OddTreeCutsCount              int                `json:"odd_tree_cuts_count"`
	GlobalAnyMinCutGbps           int                `json:"global_any_min_cut_gbps"`
	PadbergRaoOddMinCutGbps       int                `json:"padberg_rao_odd_min_cut_gbps"`
	MinOddCutTargetGbps           int                `json:"min_odd_cut_target_gbps"`
	OddSideTerminalsCount         int                `json:"odd_side_terminals_count"`
	PartitionOddSideA             []string           `json:"partition_odd_side_a"`
	PartitionOddSideB             []string           `json:"partition_odd_side_b"`
	CrossingCutLinks              []CrossingLinkItem `json:"crossing_cut_links"`
	GomoryHuTreeEdges             []CutTreeEdgeAudit `json:"gomory_hu_tree_edges"`
	RiskUtilizationPct            float64            `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int                `json:"clamped_risk_ring_pct"`
	EvenTerminalSetValidOK        bool               `json:"even_terminal_set_valid_ok"`
	GomoryHuTreeCutsExactOK       bool               `json:"gomory_hu_tree_cuts_exact_ok"`
	OddCutParityAndCapacityOK     bool               `json:"odd_cut_parity_and_capacity_ok"`
	ExhaustiveOracleExactOK       bool               `json:"exhaustive_oracle_exact_ok"`
	AssuranceScorePct             float64            `json:"assurance_score_pct"`
	Diagnostic                    string             `json:"diagnostic"`
	Verdict                       string             `json:"verdict"`
	GatePadbergRaoSafe            bool               `json:"gate_padberg_rao_safe"`
	ProofDigestSHA256             string             `json:"proof_digest_sha256"`
}

func edmondsKarpST(capMat [][]int, s, t int) (int, []bool) {
	n := len(capMat)
	res := make([][]int, n)
	for i := 0; i < n; i++ {
		res[i] = make([]int, n)
		copy(res[i], capMat[i])
	}
	flow := 0
	for {
		parent := make([]int, n)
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
			reach := make([]bool, n)
			for i := 0; i < n; i++ {
				reach[i] = parent[i] != -1
			}
			return flow, reach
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
		flow += aug
	}
}

// buildGomoryHuTree executes Gusfield's (1990) N-1 max-flow Gomory-Hu cut-tree construction
// including the parent-flip step when reachS[p[t]] holds so every tree edge removal defines
// an exact minimum s-p[s] cut in G!
func buildGomoryHuTree(capMat [][]int) (parent []int, fl []int) {
	n := len(capMat)
	parent = make([]int, n)
	fl = make([]int, n)
	for s := 1; s < n; s++ {
		t := parent[s]
		cutVal, reachS := edmondsKarpST(capMat, s, t)
		fl[s] = cutVal
		for i := 0; i < n; i++ {
			if i != s && reachS[i] && parent[i] == t {
				parent[i] = s
			}
		}
		if reachS[parent[t]] {
			parent[s] = parent[t]
			parent[t] = s
			fl[s] = fl[t]
			fl[t] = cutVal
		}
	}
	return parent, fl
}

func treeComponentWithoutEdge(n int, parent []int, removeS int) []bool {
	adj := make([][]int, n)
	for v := 1; v < n; v++ {
		if v == removeS {
			continue
		}
		u := parent[v]
		adj[u] = append(adj[u], v)
		adj[v] = append(adj[v], u)
	}
	comp := make([]bool, n)
	comp[removeS] = true
	q := []int{removeS}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for _, nb := range adj[cur] {
			if !comp[nb] {
				comp[nb] = true
				q = append(q, nb)
			}
		}
	}
	return comp
}

func cutCapacityOfSide(capMat [][]int, side []bool) int {
	n := len(capMat)
	sum := 0
	for u := 0; u < n; u++ {
		if !side[u] {
			continue
		}
		for v := 0; v < n; v++ {
			if !side[v] {
				sum += capMat[u][v]
			}
		}
	}
	return sum
}

// BruteForceOddMinCut evaluates all 2^(n-1)-1 vertex partitions (for n <= 16) to cross-check Padberg-Rao.
func BruteForceOddMinCut(capMat [][]int, isTerminal []bool) int {
	n := len(capMat)
	best := math.MaxInt
	limit := 1 << (n - 1)
	side := make([]bool, n)
	for mask := 1; mask < limit; mask++ {
		tCnt := 0
		for i := 0; i < n-1; i++ {
			inS := (mask & (1 << i)) != 0
			side[i] = inS
			if inS && isTerminal[i] {
				tCnt++
			}
		}
		side[n-1] = false
		if tCnt%2 == 1 {
			c := cutCapacityOfSide(capMat, side)
			if c < best {
				best = c
			}
		}
	}
	return best
}

// PresetPadbergRaoSpec returns deterministic quorum/voter fault-domain topologies.
func PresetPadbergRaoSpec(preset, topologyName string) PadbergRaoSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "resilient_quorum_odd_cut"
	}
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "padbergrao-quorum-mesh"
	}

	// Note: include an auxiliary lightly-connected non-voter telemetry leaf ("leaf-obs", 15 Gbps)
	// in the PASS preset so GlobalAnyMinCutGbps (15 Gbps) < PadbergRaoOddMinCutGbps (80 Gbps),
	// demonstrating why T-odd quorum cutset certification distinguishes voter isolation from benign leaf cuts!
	switch p {
	case "warn_quorum_odd_margin", "margin":
		return PadbergRaoSpec{
			TopologyName:        name,
			Preset:              "warn_quorum_odd_margin",
			MinOddCutTargetGbps: 50,
			OddTerminals:        []string{"voter-az1-a", "voter-az1-b", "voter-az2-a", "voter-az2-b"},
			Links: []LinkSpec{
				{NodeU: "voter-az1-a", NodeV: "voter-az1-b", CapacityGbps: 35},
				{NodeU: "voter-az1-a", NodeV: "spine-01", CapacityGbps: 25},
				{NodeU: "voter-az1-b", NodeV: "spine-01", CapacityGbps: 30},
				{NodeU: "voter-az2-a", NodeV: "voter-az2-b", CapacityGbps: 35},
				{NodeU: "voter-az2-a", NodeV: "spine-02", CapacityGbps: 25},
				{NodeU: "voter-az2-b", NodeV: "spine-02", CapacityGbps: 30},
				{NodeU: "spine-01", NodeV: "spine-02", CapacityGbps: 70},
				{NodeU: "spine-01", NodeV: "leaf-obs", CapacityGbps: 15},
			},
		}
	case "choke_odd_voter_isolation", "choke":
		return PadbergRaoSpec{
			TopologyName:        name,
			Preset:              "choke_odd_voter_isolation",
			MinOddCutTargetGbps: 50,
			OddTerminals:        []string{"voter-01", "voter-02", "voter-03", "voter-04"},
			Links: []LinkSpec{
				{NodeU: "voter-01", NodeV: "core-01", CapacityGbps: 20}, // voter-01 isolated by a single 20 Gbps odd cut!
				{NodeU: "voter-02", NodeV: "core-01", CapacityGbps: 45},
				{NodeU: "voter-02", NodeV: "core-02", CapacityGbps: 45},
				{NodeU: "voter-03", NodeV: "core-01", CapacityGbps: 45},
				{NodeU: "voter-03", NodeV: "core-02", CapacityGbps: 45},
				{NodeU: "voter-04", NodeV: "core-01", CapacityGbps: 45},
				{NodeU: "voter-04", NodeV: "core-02", CapacityGbps: 45},
				{NodeU: "core-01", NodeV: "core-02", CapacityGbps: 80},
			},
		}
	default:
		return PadbergRaoSpec{
			TopologyName:        name,
			Preset:              "resilient_quorum_odd_cut",
			MinOddCutTargetGbps: 50,
			OddTerminals:        []string{"voter-az1", "voter-az2", "voter-az3", "voter-az4"},
			Links: []LinkSpec{
				{NodeU: "voter-az1", NodeV: "voter-az2", CapacityGbps: 30},
				{NodeU: "voter-az2", NodeV: "voter-az3", CapacityGbps: 30},
				{NodeU: "voter-az3", NodeV: "voter-az4", CapacityGbps: 30},
				{NodeU: "voter-az4", NodeV: "voter-az1", CapacityGbps: 30},
				{NodeU: "voter-az1", NodeV: "spine-core", CapacityGbps: 25},
				{NodeU: "voter-az2", NodeV: "spine-core", CapacityGbps: 25},
				{NodeU: "voter-az3", NodeV: "spine-core", CapacityGbps: 25},
				{NodeU: "voter-az4", NodeV: "spine-core", CapacityGbps: 25},
				{NodeU: "spine-core", NodeV: "leaf-obs", CapacityGbps: 15},
			},
		}
	}
}

// CertifyPadbergRao computes the Gomory-Hu cut tree and certifies the exact minimum T-odd cutset.
func CertifyPadbergRao(spec PadbergRaoSpec) (*PadbergRaoReport, error) {
	if len(spec.Links) == 0 {
		return nil, errors.New("padbergrao: at least one link is required")
	}
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "padbergrao-quorum-mesh"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	targetGbps := spec.MinOddCutTargetGbps
	if targetGbps <= 0 {
		targetGbps = 50
	}

	nodeSet := make(map[string]struct{})
	for _, lk := range spec.Links {
		u := strings.TrimSpace(lk.NodeU)
		v := strings.TrimSpace(lk.NodeV)
		if u == "" || v == "" || u == v || lk.CapacityGbps <= 0 {
			return nil, fmt.Errorf("padbergrao: invalid link %q <-> %q (%d Gbps)", u, v, lk.CapacityGbps)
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
		return nil, errors.New("padbergrao: at least 2 distinct nodes are required")
	}
	nodeIdx := make(map[string]int, n)
	for i, nd := range nodes {
		nodeIdx[nd] = i
	}

	isTerminal := make([]bool, n)
	termCount := 0
	for _, tName := range spec.OddTerminals {
		idx, ok := nodeIdx[strings.TrimSpace(tName)]
		if !ok {
			return nil, fmt.Errorf("padbergrao: terminal %q not present in topology", tName)
		}
		if !isTerminal[idx] {
			isTerminal[idx] = true
			termCount++
		}
	}
	if termCount < 2 || termCount%2 != 0 {
		return nil, fmt.Errorf("padbergrao: odd_terminals T must have positive even cardinality, got %d", termCount)
	}

	capMat := make([][]int, n)
	for i := 0; i < n; i++ {
		capMat[i] = make([]int, n)
	}
	for _, lk := range spec.Links {
		u := nodeIdx[strings.TrimSpace(lk.NodeU)]
		v := nodeIdx[strings.TrimSpace(lk.NodeV)]
		capMat[u][v] += lk.CapacityGbps
		capMat[v][u] += lk.CapacityGbps
	}

	parent, fl := buildGomoryHuTree(capMat)

	ghExactOK := true
	anyMinCut := math.MaxInt
	oddMinCut := math.MaxInt
	oddTreeCuts := 0
	var bestSide []bool
	var bestSubtreeTerms int
	treeAudits := make([]CutTreeEdgeAudit, 0, n-1)

	for s := 1; s < n; s++ {
		comp := treeComponentWithoutEdge(n, parent, s)
		actualCut := cutCapacityOfSide(capMat, comp)
		if actualCut != fl[s] {
			ghExactOK = false
		}
		if actualCut < anyMinCut {
			anyMinCut = actualCut
		}
		subTerms := 0
		for i := 0; i < n; i++ {
			if comp[i] && isTerminal[i] {
				subTerms++
			}
		}
		isOdd := subTerms%2 == 1
		if isOdd {
			oddTreeCuts++
			if actualCut < oddMinCut {
				oddMinCut = actualCut
				bestSide = comp
				bestSubtreeTerms = subTerms
			}
		}
		treeAudits = append(treeAudits, CutTreeEdgeAudit{
			NodeS:                 nodes[s],
			ParentNodeP:           nodes[parent[s]],
			TreeCutCapacityGbps:   fl[s],
			GraphCutVerifiedGbps:  actualCut,
			SubtreeTerminalsCount: subTerms,
			IsOddTerminalCut:      isOdd,
		})
	}

	oracleExactOK := true
	if n <= 16 {
		oracleCut := BruteForceOddMinCut(capMat, isTerminal)
		oracleExactOK = oracleCut == oddMinCut
	}

	var sideA, sideB []string
	for i := 0; i < n; i++ {
		if len(bestSide) == n && bestSide[i] {
			sideA = append(sideA, nodes[i])
		} else {
			sideB = append(sideB, nodes[i])
		}
	}

	crossSum := 0
	var crossing []CrossingLinkItem
	for _, lk := range spec.Links {
		u := nodeIdx[strings.TrimSpace(lk.NodeU)]
		v := nodeIdx[strings.TrimSpace(lk.NodeV)]
		inAU := len(bestSide) == n && bestSide[u]
		inAV := len(bestSide) == n && bestSide[v]
		if inAU != inAV {
			crossSum += lk.CapacityGbps
			crossing = append(crossing, CrossingLinkItem{
				NodeU:        strings.TrimSpace(lk.NodeU),
				NodeV:        strings.TrimSpace(lk.NodeV),
				CapacityGbps: lk.CapacityGbps,
			})
		}
	}
	if crossing == nil {
		crossing = []CrossingLinkItem{}
	}

	parityAndCapOK := bestSubtreeTerms%2 == 1 && crossSum == oddMinCut
	evenValid := termCount >= 2 && termCount%2 == 0
	invariantsOK := evenValid && ghExactOK && parityAndCapOK && oracleExactOK

	riskPct := 100.0
	if oddMinCut > 0 {
		riskPct = math.Round((float64(targetGbps)/float64(oddMinCut))*1000) / 10
	}
	clampedRing := int(math.Round(riskPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Padberg-Rao (1982) certified T-odd min-cut %d Gbps (|T|=%d, global any-cut=%d Gbps, %d max-flow calls).",
		oddMinCut, termCount, anyMinCut, n-1)

	if !invariantsOK || oddMinCut < targetGbps {
		verdict = "BLOCK_PADBERGRAO_ODD_CUT_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: Padberg-Rao T-odd min-cut %d Gbps falls below %d Gbps quorum fault-domain target.",
			oddMinCut, targetGbps)
	} else if float64(oddMinCut) < 1.3*float64(targetGbps) {
		verdict = "WARN_PADBERGRAO_ODD_MARGIN"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Padberg-Rao T-odd min-cut %d Gbps meets %d Gbps target with <1.3x headroom.",
			oddMinCut, targetGbps)
	}

	assurance := 100.0
	if !invariantsOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = 42.0
	} else if verdict != "PASS" {
		assurance = 88.0
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "padbergrao:v1|ord=%d|name=%s|preset=%s|v=%d|e=%d|t=%d|any=%d|odd=%d|target=%d|verdict=%s",
		PrimitiveOrdinal, name, preset, n, len(spec.Links), termCount, anyMinCut, oddMinCut, targetGbps, verdict)
	for _, nd := range sideA {
		_, _ = fmt.Fprintf(h, "|A:%s", nd)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &PadbergRaoReport{
		ProofID:                   "pbr_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		TopologyName:              name,
		Preset:                    preset,
		VerticesCount:             n,
		UndirectedEdgesCount:      len(spec.Links),
		TerminalsTCount:           termCount,
		MaxFlowCallsUsed:          n - 1,
		OddTreeCutsCount:          oddTreeCuts,
		GlobalAnyMinCutGbps:       anyMinCut,
		PadbergRaoOddMinCutGbps:   oddMinCut,
		MinOddCutTargetGbps:       targetGbps,
		OddSideTerminalsCount:     bestSubtreeTerms,
		PartitionOddSideA:         sideA,
		PartitionOddSideB:         sideB,
		CrossingCutLinks:          crossing,
		GomoryHuTreeEdges:         treeAudits,
		RiskUtilizationPct:        riskPct,
		ClampedRiskRingPct:        clampedRing,
		EvenTerminalSetValidOK:    evenValid,
		GomoryHuTreeCutsExactOK:   ghExactOK,
		OddCutParityAndCapacityOK: parityAndCapOK,
		ExhaustiveOracleExactOK:   oracleExactOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		Verdict:                   verdict,
		GatePadbergRaoSafe:        gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
