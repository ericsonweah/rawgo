// Package aatree implements Arne Andersson's (WADS 1993) level-balanced AA Tree
// using skew (right rotation on left horizontal link) and split (left rotation +
// level promotion on consecutive right horizontal links) with zero external dependencies.
package aatree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// AARouteItem defines one route key inserted into the Arne Andersson AA Tree.
type AARouteItem struct {
	RouteKey   int    `json:"route_key"`
	RouteLabel string `json:"route_label"`
	Weight     int    `json:"weight"`
}

// AATreeSpec configures an AA Tree level-balance and skew/split certification run.
type AATreeSpec struct {
	TableName        string        `json:"table_name"`
	Preset           string        `json:"preset"`
	Routes           []AARouteItem `json:"routes"`
	MaxSkewSplitCap  int           `json:"max_skew_split_cap"`
}

// AANodeSummary captures near-root AA node level, horizontal-link state, and subtree metrics.
type AANodeSummary struct {
	RouteKey        int    `json:"route_key"`
	RouteLabel      string `json:"route_label"`
	NodeLevel       int    `json:"node_level"`
	NodeDepth       int    `json:"node_depth"`
	RightHorizontal bool   `json:"right_horizontal"`
	SubtreeSize     int    `json:"subtree_size"`
	ClampedLevelPct int    `json:"clamped_level_pct"`
}

// AATreeReport certifies all Arne Andersson level-balance invariants and rebalance budget.
type AATreeReport struct {
	ProofID                   string          `json:"proof_id"`
	TableName                 string          `json:"table_name"`
	Preset                    string          `json:"preset"`
	NodesCount                int             `json:"nodes_count"`
	RootLevel                 int             `json:"root_level"`
	FinalTreeHeight           int             `json:"final_tree_height"`
	MaxHeightCeiling2LogN     int             `json:"max_height_ceiling_2logn"`
	SkewOpsCount              int             `json:"skew_ops_count"`
	SplitOpsCount             int             `json:"split_ops_count"`
	TotalRebalanceOps         int             `json:"total_rebalance_ops"`
	MaxSkewSplitCap           int             `json:"max_skew_split_cap"`
	AvgLookupComparisons      float64         `json:"avg_lookup_comparisons"`
	RebalanceUtilizationPct   float64         `json:"rebalance_utilization_pct"`
	ClampedRebalanceRingPct   int             `json:"clamped_rebalance_ring_pct"`
	NoLeftHorizontalLinksOK   bool            `json:"no_left_horizontal_links_ok"`
	NoDoubleRightHorizontalOK bool            `json:"no_double_right_horizontal_ok"`
	LevelStepInvariantsOK     bool            `json:"level_step_invariants_ok"`
	SortedInorderExactOK      bool            `json:"sorted_inorder_exact_ok"`
	AssuranceScorePct         int             `json:"assurance_score_pct"`
	Diagnostic                string          `json:"diagnostic"`
	TopNodes                  []AANodeSummary `json:"top_nodes"`
	Verdict                   string          `json:"verdict"`
	GateAATreeSafe            bool            `json:"gate_aa_tree_safe"`
	ProofDigestSHA256         string          `json:"proof_digest_sha256"`
}

type aaNode struct {
	key    int
	label  string
	weight int
	level  int
	size   int
	left   *aaNode
	right  *aaNode
}

// Tree implements Arne Andersson's AA Tree with sentinel nilNode at level 0.
type Tree struct {
	nilNode   *aaNode
	root      *aaNode
	size      int
	skewOps   int
	splitOps  int
}

// NewTree returns an empty AA Tree with sentinel level-0 nilNode.
func NewTree() *Tree {
	sentinel := &aaNode{level: 0, size: 0}
	sentinel.left = sentinel
	sentinel.right = sentinel
	return &Tree{
		nilNode: sentinel,
		root:    sentinel,
	}
}

func (t *Tree) recalcSize(n *aaNode) {
	if n != t.nilNode {
		n.size = 1 + n.left.size + n.right.size
	}
}

func (t *Tree) skew(n *aaNode) *aaNode {
	if n == t.nilNode {
		return n
	}
	if n.left != t.nilNode && n.left.level == n.level {
		l := n.left
		n.left = l.right
		l.right = n
		t.recalcSize(n)
		t.recalcSize(l)
		t.skewOps++
		return l
	}
	return n
}

func (t *Tree) split(n *aaNode) *aaNode {
	if n == t.nilNode {
		return n
	}
	if n.right != t.nilNode && n.right.right != t.nilNode && n.right.right.level == n.level {
		r := n.right
		n.right = r.left
		r.left = n
		r.level++
		t.recalcSize(n)
		t.recalcSize(r)
		t.splitOps++
		return r
	}
	return n
}

// Insert inserts or updates (key, label, weight) maintaining AA level invariants.
func (t *Tree) Insert(key int, label string, weight int) {
	var ins func(*aaNode) *aaNode
	ins = func(n *aaNode) *aaNode {
		if n == t.nilNode {
			t.size++
			return &aaNode{
				key:    key,
				label:  label,
				weight: weight,
				level:  1,
				size:   1,
				left:   t.nilNode,
				right:  t.nilNode,
			}
		}
		if key < n.key {
			n.left = ins(n.left)
		} else if key > n.key {
			n.right = ins(n.right)
		} else {
			n.label = label
			n.weight = weight
			return n
		}
		t.recalcSize(n)
		n = t.skew(n)
		n = t.split(n)
		return n
	}
	t.root = ins(t.root)
}

// Search looks up key and returns (label, found, comparisons).
func (t *Tree) Search(key int) (string, bool, int) {
	cur := t.root
	comps := 0
	for cur != t.nilNode {
		comps++
		if key == cur.key {
			return cur.label, true, comps
		}
		if key < cur.key {
			cur = cur.left
		} else {
			cur = cur.right
		}
	}
	return "", false, comps
}

func (t *Tree) verifyNode(n *aaNode) (height int, noLeftHoriz bool, noDoubleRight bool, levelStepOK bool) {
	if n == t.nilNode {
		return 0, true, true, true
	}
	lh, lNoLeft, lNoDbl, lStep := t.verifyNode(n.left)
	rh, rNoLeft, rNoDbl, rStep := t.verifyNode(n.right)

	curNoLeft := n.left.level < n.level
	curNoDbl := n.right == t.nilNode || n.right.right.level < n.level

	// AA level step invariants:
	// 1) n.left.level == n.level - 1
	// 2) n.right.level == n.level || n.right.level == n.level - 1
	// 3) if n.level > 1 then both children are non-sentinel
	curStep := (n.left.level == n.level-1) &&
		(n.right.level == n.level || n.right.level == n.level-1) &&
		(n.level == 1 || (n.left != t.nilNode && n.right != t.nilNode))

	return 1 + max(lh, rh),
		curNoLeft && lNoLeft && rNoLeft,
		curNoDbl && lNoDbl && rNoDbl,
		curStep && lStep && rStep
}

// PresetAATreeSpec returns deterministic Arne Andersson AA Tree routing scenarios.
func PresetAATreeSpec(preset, tableName string) AATreeSpec {
	name := strings.TrimSpace(tableName)
	if name == "" {
		name = "aatree-andersson-v65"
	}
	switch strings.TrimSpace(preset) {
	case "ascending_route_burst_split_near_cap_warn", "split_warn":
		var routes []AARouteItem
		// Descending keys trigger skew + split on nearly every insertion
		for i := 36; i >= 1; i-- {
			routes = append(routes, AARouteItem{
				RouteKey:   i * 10,
				RouteLabel: fmt.Sprintf("pop-desc-%02d.edge.local", i),
				Weight:     10 + (i % 5),
			})
		}
		return AATreeSpec{
			TableName:       name,
			Preset:          "ascending_route_burst_split_near_cap_warn",
			Routes:          routes,
			MaxSkewSplitCap: 100,
		}
	case "excessive_skew_split_churn_cap_breach", "churn_breach":
		var routes []AARouteItem
		for i := 52; i >= 1; i-- {
			routes = append(routes, AARouteItem{
				RouteKey:   i * 5,
				RouteLabel: fmt.Sprintf("pop-churn-%02d.edge.local", i),
				Weight:     20,
			})
		}
		return AATreeSpec{
			TableName:       name,
			Preset:          "excessive_skew_split_churn_cap_breach",
			Routes:          routes,
			MaxSkewSplitCap: 50,
		}
	default:
		keys := []int{50, 25, 75, 12, 37, 62, 87, 6, 18, 31, 43, 56, 68, 81, 93, 3, 9, 15, 21, 28, 34, 40, 46, 53, 59, 65, 71, 78, 84, 90, 96}
		routes := make([]AARouteItem, 0, len(keys))
		for _, k := range keys {
			routes = append(routes, AARouteItem{
				RouteKey:   k,
				RouteLabel: fmt.Sprintf("anycast-aa-%02d.fpl.local", k),
				Weight:     10,
			})
		}
		return AATreeSpec{
			TableName:       name,
			Preset:          "certified_aatree_skew_split_optimal",
			Routes:          routes,
			MaxSkewSplitCap: 80,
		}
	}
}

// CertifyAATree builds the AA Tree and verifies all Arne Andersson level-balance invariants.
func CertifyAATree(spec AATreeSpec) (*AATreeReport, error) {
	name := strings.TrimSpace(spec.TableName)
	if name == "" {
		name = "aatree-andersson-v65"
	}
	if len(spec.Routes) == 0 {
		return nil, errors.New("aatree: at least one route is required")
	}
	capOps := spec.MaxSkewSplitCap
	if capOps <= 0 {
		capOps = 80
	}

	tr := NewTree()
	for _, r := range spec.Routes {
		tr.Insert(r.RouteKey, r.RouteLabel, r.Weight)
	}

	height, noLeftOK, noDblRightOK, stepOK := tr.verifyNode(tr.root)
	maxCeiling := max(2, 2*int(math.Floor(math.Log2(float64(tr.size+1))))+1)
	if height > maxCeiling {
		stepOK = false
	}

	var inorder []int
	var walk func(*aaNode)
	walk = func(n *aaNode) {
		if n == tr.nilNode {
			return
		}
		walk(n.left)
		inorder = append(inorder, n.key)
		walk(n.right)
	}
	walk(tr.root)
	sortedOK := len(inorder) == tr.size
	for i := 1; i < len(inorder); i++ {
		if inorder[i] <= inorder[i-1] {
			sortedOK = false
			break
		}
	}

	totalComps := 0
	for _, k := range inorder {
		_, found, c := tr.Search(k)
		if !found {
			sortedOK = false
		}
		totalComps += c
	}
	avgComps := math.Round((float64(totalComps)/float64(max(1, tr.size)))*100.0) / 100.0

	totalOps := tr.skewOps + tr.splitOps
	util := math.Round((float64(totalOps)/float64(capOps))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	type qEntry struct {
		n     *aaNode
		depth int
	}
	queue := []qEntry{{n: tr.root, depth: 0}}
	var topNodes []AANodeSummary
	rootLvl := max(1, tr.root.level)
	for len(queue) > 0 && len(topNodes) < 4 {
		cur := queue[0]
		queue = queue[1:]
		if cur.n == tr.nilNode {
			continue
		}
		rHoriz := cur.n.right != tr.nilNode && cur.n.right.level == cur.n.level
		lvlPct := min(100, max(15, int(math.Round((float64(cur.n.level)/float64(rootLvl))*100.0))))
		topNodes = append(topNodes, AANodeSummary{
			RouteKey:        cur.n.key,
			RouteLabel:      cur.n.label,
			NodeLevel:       cur.n.level,
			NodeDepth:       cur.depth,
			RightHorizontal: rHoriz,
			SubtreeSize:     cur.n.size,
			ClampedLevelPct: lvlPct,
		})
		queue = append(queue, qEntry{n: cur.n.left, depth: cur.depth + 1}, qEntry{n: cur.n.right, depth: cur.depth + 1})
	}

	verdict := "CERTIFIED_AATREE_LEVEL_BALANCED_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !noLeftOK || !noDblRightOK || !stepOK || !sortedOK || totalOps > capOps {
		verdict = "BREACH_AATREE_REBALANCE_CAP_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if util >= 70.0 {
		verdict = "WARN_AATREE_SKEW_SPLIT_NEAR_CAP"
		gateSafe = true
		assurance = 85
	}

	canon := fmt.Sprintf("aatree:v1|name=%s|preset=%s|n=%d|rlvl=%d|h=%d|skew=%d|split=%d|cap=%d|verdict=%s",
		name, spec.Preset, tr.size, tr.root.level, height, tr.skewOps, tr.splitOps, capOps, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Arne Andersson AA Tree %s on %s: N=%d, rootLevel=%d, H=%d<=%d, ops=%d/%d (skew=%d, split=%d), avg lookup=%.2f comps.",
		verdict, name, tr.size, tr.root.level, height, maxCeiling, totalOps, capOps, tr.skewOps, tr.splitOps, avgComps)

	return &AATreeReport{
		ProofID:                   "aat_" + digestHex[:12],
		TableName:                 name,
		Preset:                    spec.Preset,
		NodesCount:                tr.size,
		RootLevel:                 tr.root.level,
		FinalTreeHeight:           height,
		MaxHeightCeiling2LogN:     maxCeiling,
		SkewOpsCount:              tr.skewOps,
		SplitOpsCount:             tr.splitOps,
		TotalRebalanceOps:         totalOps,
		MaxSkewSplitCap:           capOps,
		AvgLookupComparisons:      avgComps,
		RebalanceUtilizationPct:   util,
		ClampedRebalanceRingPct:   clampedRing,
		NoLeftHorizontalLinksOK:   noLeftOK,
		NoDoubleRightHorizontalOK: noDblRightOK,
		LevelStepInvariantsOK:     stepOK,
		SortedInorderExactOK:      sortedOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		TopNodes:                  topNodes,
		Verdict:                   verdict,
		GateAATreeSafe:            gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
