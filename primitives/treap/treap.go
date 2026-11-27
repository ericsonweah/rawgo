// Package treap implements Seidel & Aragon's (1996, Algorithmica 16(4-5):464-497)
// Randomized Search Tree (Treap) using functional split/merge primitives and
// unique Cartesian heap-BST canonicality verification for inter-POP flow tables.
package treap

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// TreapFlowEntry defines one flow key and optional explicit 64-bit heap priority.
type TreapFlowEntry struct {
	FlowKey   int    `json:"flow_key"`
	FlowLabel string `json:"flow_label"`
	Priority  uint64 `json:"priority"`
}

// TreapSpec configures a Seidel-Aragon Treap split/merge certification run.
type TreapSpec struct {
	TableName        string           `json:"table_name"`
	Preset           string           `json:"preset"`
	RandomSeed       uint64           `json:"random_seed"`
	MaxTreeHeightCap int              `json:"max_tree_height_cap"`
	Flows            []TreapFlowEntry `json:"flows"`
	ProbeKeys        []int            `json:"probe_keys"`
}

// TreapNodeSnapshot summarizes a shallow high-priority Cartesian root/near-root flow.
type TreapNodeSnapshot struct {
	FlowKey            int    `json:"flow_key"`
	FlowLabel          string `json:"flow_label"`
	PriorityHex        string `json:"priority_hex"`
	NodeDepth          int    `json:"node_depth"`
	SubtreeSize        int    `json:"subtree_size"`
	ClampedBalancePct  int    `json:"clamped_balance_pct"`
}

// TreapReport summarizes a Seidel-Aragon Treap heap-BST & canonicality proof.
type TreapReport struct {
	ProofID                   string              `json:"proof_id"`
	TableName                 string              `json:"table_name"`
	Preset                    string              `json:"preset"`
	NodesCount                int                 `json:"nodes_count"`
	SplitCallsCount           int                 `json:"split_calls_count"`
	MergeCallsCount           int                 `json:"merge_calls_count"`
	FinalTreeHeight           int                 `json:"final_tree_height"`
	MaxTreeHeightCap          int                 `json:"max_tree_height_cap"`
	IdealLog2Height           float64             `json:"ideal_log2_height"`
	AvgProbeComparisons       float64             `json:"avg_probe_comparisons"`
	HeightUtilizationPct      float64             `json:"height_utilization_pct"`
	ClampedHeightRingPct      int                 `json:"clamped_height_ring_pct"`
	BSTAndHeapInvariantOK     bool                `json:"bst_and_heap_invariant_ok"`
	OrderCanonicalVerified    bool                `json:"order_canonical_verified"`
	SplitMergeRoundTripOK     bool                `json:"split_merge_round_trip_ok"`
	AssuranceScorePct         int                 `json:"assurance_score_pct"`
	Diagnostic                string              `json:"diagnostic"`
	TopNodes                  []TreapNodeSnapshot `json:"top_nodes"`
	Verdict                   string              `json:"verdict"`
	GateTreapSafe             bool                `json:"gate_treap_safe"`
	ProofDigestSHA256         string              `json:"proof_digest_sha256"`
}

func splitMix64(x uint64) uint64 {
	z := x + 0x9E3779B97F4A7C15
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

// PresetTreapSpec returns one of three deterministic Seidel-Aragon Treap flow tables.
func PresetTreapSpec(preset, tableName string) TreapSpec {
	name := strings.TrimSpace(tableName)
	if name == "" {
		name = "seidel-aragon-treap-v60"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_treap_splitmix_logarithmic_optimal"
	}

	switch p {
	case "skewed_burst_priority_depth_near_cap_warn":
		// 16 flows whose first 12 priorities form an ascending chain followed by balanced leaves:
		// exact Cartesian height = 12 vs cap 13 (92.3% warn band), while forward == reverse topology!
		flows := make([]TreapFlowEntry, 16)
		customPrio := []uint64{
			100, 200, 300, 400, 500, 600, 700, 800,
			900, 1000, 1100, 1200, 1150, 1250, 1125, 1225,
		}
		probes := make([]int, 16)
		for i := 0; i < 16; i++ {
			k := (i + 1) * 10
			flows[i] = TreapFlowEntry{
				FlowKey:   k,
				FlowLabel: fmt.Sprintf("treap-flow-%03d", k),
				Priority:  customPrio[i],
			}
			probes[i] = k
		}
		return TreapSpec{
			TableName:        name,
			Preset:           p,
			RandomSeed:       0x7EA90056,
			MaxTreeHeightCap: 15,
			Flows:            flows,
			ProbeKeys:        probes,
		}

	case "degenerate_monotone_priority_spine_breach":
		// Unhashed monotone priorities correlated with sorted arrival keys produce height = 16 > 11 cap!
		flows := make([]TreapFlowEntry, 16)
		probes := make([]int, 16)
		for i := 0; i < 16; i++ {
			k := (i + 1) * 10
			flows[i] = TreapFlowEntry{
				FlowKey:   k,
				FlowLabel: fmt.Sprintf("treap-flow-%03d", k),
				Priority:  uint64(i+1) * 1000,
			}
			probes[i] = k
		}
		return TreapSpec{
			TableName:        name,
			Preset:           p,
			RandomSeed:       0x7EA9DEAD,
			MaxTreeHeightCap: 11,
			Flows:            flows,
			ProbeKeys:        probes,
		}

	default:
		// 31 flows with SplitMix64 priorities: logarithmic height (~8..10) well under 15 cap!
		seed := uint64(0x5E1DE1A4A6091996)
		flows := make([]TreapFlowEntry, 31)
		probes := make([]int, 31)
		for i := 0; i < 31; i++ {
			k := (i + 1) * 10
			flows[i] = TreapFlowEntry{
				FlowKey:   k,
				FlowLabel: fmt.Sprintf("treap-flow-%03d", k),
				Priority:  splitMix64(seed ^ uint64(k)*0x9E3779B97F4A7C15),
			}
			probes[i] = k
		}
		return TreapSpec{
			TableName:        name,
			Preset:           "certified_treap_splitmix_logarithmic_optimal",
			RandomSeed:       seed,
			MaxTreeHeightCap: 15,
			Flows:            flows,
			ProbeKeys:        probes,
		}
	}
}

type treapNode struct {
	key      int
	label    string
	priority uint64
	size     int
	height   int
	left     *treapNode
	right    *treapNode
}

func nodeSize(n *treapNode) int {
	if n == nil {
		return 0
	}
	return n.size
}

func nodeHeight(n *treapNode) int {
	if n == nil {
		return 0
	}
	return n.height
}

func pull(n *treapNode) {
	if n != nil {
		n.size = 1 + nodeSize(n.left) + nodeSize(n.right)
		n.height = 1 + max(nodeHeight(n.left), nodeHeight(n.right))
	}
}

// prioLess enforces a strict total order on (priority, key) so the Cartesian tree is unique.
func prioLess(a, b *treapNode) bool {
	if a.priority != b.priority {
		return a.priority < b.priority
	}
	return a.key < b.key
}

// treapSplit partitions root into L (keys <= pivotKey) and R (keys > pivotKey).
func treapSplit(root *treapNode, pivotKey int, splitCalls *int) (*treapNode, *treapNode) {
	*splitCalls++
	if root == nil {
		return nil, nil
	}
	if root.key <= pivotKey {
		rl, rr := treapSplit(root.right, pivotKey, splitCalls)
		root.right = rl
		pull(root)
		return root, rr
	}
	ll, lr := treapSplit(root.left, pivotKey, splitCalls)
	root.left = lr
	pull(root)
	return ll, root
}

// treapMerge joins L and R assuming maxKey(L) < minKey(R).
func treapMerge(left, right *treapNode, mergeCalls *int) *treapNode {
	*mergeCalls++
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	if prioLess(left, right) {
		left.right = treapMerge(left.right, right, mergeCalls)
		pull(left)
		return left
	}
	right.left = treapMerge(left, right.left, mergeCalls)
	pull(right)
	return right
}

func verifyTreapInvariants(n *treapNode, minK, maxK int) bool {
	if n == nil {
		return true
	}
	if n.key <= minK || n.key >= maxK {
		return false
	}
	if n.left != nil && !prioLess(n, n.left) {
		return false
	}
	if n.right != nil && !prioLess(n, n.right) {
		return false
	}
	if n.size != 1+nodeSize(n.left)+nodeSize(n.right) {
		return false
	}
	return verifyTreapInvariants(n.left, minK, n.key) && verifyTreapInvariants(n.right, n.key, maxK)
}

func sameCartesianTree(a, b *treapNode) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.key != b.key || a.priority != b.priority || a.size != b.size || a.height != b.height {
		return false
	}
	return sameCartesianTree(a.left, b.left) && sameCartesianTree(a.right, b.right)
}

// CertifyTreap builds the Seidel-Aragon Treap via split/merge and certifies heap-BST & order-canonical invariants.
func CertifyTreap(spec TreapSpec) (*TreapReport, error) {
	name := strings.TrimSpace(spec.TableName)
	if name == "" {
		return nil, errors.New("treap: table_name is required")
	}
	if len(spec.Flows) < 2 {
		return nil, errors.New("treap: at least 2 flows are required")
	}
	if spec.MaxTreeHeightCap < 2 {
		return nil, errors.New("treap: max_tree_height_cap must be >= 2")
	}

	seed := spec.RandomSeed
	if seed == 0 {
		seed = 0x5E1DE1A4A6091996
	}

	seen := make(map[int]bool, len(spec.Flows))
	resolved := make([]TreapFlowEntry, len(spec.Flows))
	for i, fl := range spec.Flows {
		if seen[fl.FlowKey] {
			return nil, fmt.Errorf("treap: duplicate flow_key %d", fl.FlowKey)
		}
		seen[fl.FlowKey] = true
		prio := fl.Priority
		if prio == 0 {
			prio = splitMix64(seed ^ uint64(fl.FlowKey)*0x9E3779B97F4A7C15)
		}
		lbl := strings.TrimSpace(fl.FlowLabel)
		if lbl == "" {
			lbl = fmt.Sprintf("flow-%d", fl.FlowKey)
		}
		resolved[i] = TreapFlowEntry{
			FlowKey:   fl.FlowKey,
			FlowLabel: lbl,
			Priority:  prio,
		}
	}

	var rootFwd *treapNode
	splitCalls := 0
	mergeCalls := 0
	for _, fl := range resolved {
		nd := &treapNode{key: fl.FlowKey, label: fl.FlowLabel, priority: fl.Priority, size: 1, height: 1}
		l, r := treapSplit(rootFwd, fl.FlowKey-1, &splitCalls)
		rootFwd = treapMerge(treapMerge(l, nd, &mergeCalls), r, &mergeCalls)
	}

	// Build second treap in REVERSE arrival order to prove unique Cartesian canonicality!
	var rootRev *treapNode
	dummyS, dummyM := 0, 0
	for i := len(resolved) - 1; i >= 0; i-- {
		fl := resolved[i]
		nd := &treapNode{key: fl.FlowKey, label: fl.FlowLabel, priority: fl.Priority, size: 1, height: 1}
		l, r := treapSplit(rootRev, fl.FlowKey-1, &dummyS)
		rootRev = treapMerge(treapMerge(l, nd, &dummyM), r, &dummyM)
	}

	canonicalOK := sameCartesianTree(rootFwd, rootRev)

	// Verify live split + merge round-trip at median pivot restores the exact same Cartesian tree!
	midPivot := resolved[len(resolved)/2].FlowKey
	lHalf, rHalf := treapSplit(rootFwd, midPivot, &splitCalls)
	rootFwd = treapMerge(lHalf, rHalf, &mergeCalls)
	roundTripOK := sameCartesianTree(rootFwd, rootRev)

	invariantsOK := verifyTreapInvariants(rootFwd, math.MinInt, math.MaxInt) && nodeSize(rootFwd) == len(resolved)
	finalH := nodeHeight(rootFwd)
	idealLog := math.Log2(float64(len(resolved) + 1))

	probeComps := 0
	probes := spec.ProbeKeys
	if len(probes) == 0 {
		for _, fl := range resolved {
			probes = append(probes, fl.FlowKey)
		}
	}
	for _, k := range probes {
		cur := rootFwd
		for cur != nil {
			probeComps++
			if k == cur.key {
				break
			} else if k < cur.key {
				cur = cur.left
			} else {
				cur = cur.right
			}
		}
	}
	avgComps := float64(probeComps) / float64(len(probes))

	// BFS top 4 shallowest Cartesian nodes
	type qNode struct {
		nd    *treapNode
		depth int
	}
	var topNodes []TreapNodeSnapshot
	q := []qNode{{nd: rootFwd, depth: 0}}
	for len(q) > 0 && len(topNodes) < 4 {
		cur := q[0]
		q = q[1:]
		if cur.nd == nil {
			continue
		}
		balPct := max(12, min(100, int(math.Round(float64(cur.nd.size)*100.0/float64(len(resolved))))))
		topNodes = append(topNodes, TreapNodeSnapshot{
			FlowKey:           cur.nd.key,
			FlowLabel:         cur.nd.label,
			PriorityHex:       fmt.Sprintf("0x%08x", uint32(cur.nd.priority>>32)^uint32(cur.nd.priority)),
			NodeDepth:         cur.depth,
			SubtreeSize:       cur.nd.size,
			ClampedBalancePct: balPct,
		})
		q = append(q, qNode{nd: cur.nd.left, depth: cur.depth + 1}, qNode{nd: cur.nd.right, depth: cur.depth + 1})
	}

	utilPct := float64(finalH) * 100.0 / float64(spec.MaxTreeHeightCap)
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_SEIDEL_ARAGON_TREAP_CANONICAL"
	gateSafe := true
	score := 100
	var diag string

	if !invariantsOK || !canonicalOK || !roundTripOK || finalH > spec.MaxTreeHeightCap {
		verdict = "VIOLATED_TREAP_DEPTH_BUDGET_BREACH"
		gateSafe = false
		score = 25
		diag = fmt.Sprintf("Treap depth budget breach on %s: height=%d > %d cap (canonical=%t, heap_bst=%t).",
			name, finalH, spec.MaxTreeHeightCap, canonicalOK, invariantsOK)
	} else if utilPct >= 84.0 {
		verdict = "WARN_TREAP_PRIORITY_DEPTH_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Treap priority depth near cap on %s: height=%d/%d (%.1f%%), splits=%d, merges=%d, canonical=%t.",
			name, finalH, spec.MaxTreeHeightCap, utilPct, splitCalls, mergeCalls, canonicalOK)
	} else {
		diag = fmt.Sprintf("Certified Seidel-Aragon Treap on %s: height=%d/%d (ideal=%.1f), avg_probe=%.2f, canonical=%t.",
			name, finalH, spec.MaxTreeHeightCap, idealLog, avgComps, canonicalOK)
	}

	canon := fmt.Sprintf("treap|v1|%s|%s|%d|%d|%d|%d|%.4f|%t|%t|%t|%s",
		name, spec.Preset, len(resolved), splitCalls, mergeCalls, finalH,
		avgComps, invariantsOK, canonicalOK, roundTripOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &TreapReport{
		ProofID:                "trp_" + digest[:12],
		TableName:              name,
		Preset:                 spec.Preset,
		NodesCount:             len(resolved),
		SplitCallsCount:        splitCalls,
		MergeCallsCount:        mergeCalls,
		FinalTreeHeight:        finalH,
		MaxTreeHeightCap:       spec.MaxTreeHeightCap,
		IdealLog2Height:        math.Round(idealLog*100) / 100,
		AvgProbeComparisons:    math.Round(avgComps*100) / 100,
		HeightUtilizationPct:   math.Round(utilPct*10) / 10,
		ClampedHeightRingPct:   clampedRingPct,
		BSTAndHeapInvariantOK:  invariantsOK,
		OrderCanonicalVerified: canonicalOK,
		SplitMergeRoundTripOK:  roundTripOK,
		AssuranceScorePct:      score,
		Diagnostic:             diag,
		TopNodes:               topNodes,
		Verdict:                verdict,
		GateTreapSafe:          gateSafe,
		ProofDigestSHA256:      digest,
	}, nil
}
