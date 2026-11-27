// Package scapegoattree implements Galperin & Rivest's (SODA 1993) alpha-weight-balanced
// Scapegoat Tree using zero per-node balance metadata (no color, height, or level fields)
// and O(log N) amortized partial subtree flattening/rebuilding via 100% Go stdlib.
package scapegoattree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ScapegoatRouteItem defines one route entry inserted into the Scapegoat Tree.
type ScapegoatRouteItem struct {
	RouteKey   int    `json:"route_key"`
	RouteLabel string `json:"route_label"`
	Weight     int    `json:"weight"`
}

// ScapegoatSpec configures an alpha-weight-balanced Scapegoat Tree certification run.
type ScapegoatSpec struct {
	TableName          string               `json:"table_name"`
	Preset             string               `json:"preset"`
	AlphaWeight        float64              `json:"alpha_weight"`
	Routes             []ScapegoatRouteItem `json:"routes"`
	MaxRebuiltNodesCap int                  `json:"max_rebuilt_nodes_cap"`
}

// ScapegoatNodeSummary captures near-root subtree balance ratios without storing metadata in nodes.
type ScapegoatNodeSummary struct {
	RouteKey          int     `json:"route_key"`
	RouteLabel        string  `json:"route_label"`
	NodeDepth         int     `json:"node_depth"`
	SubtreeSize       int     `json:"subtree_size"`
	MaxChildShareRatio float64 `json:"max_child_share_ratio"`
	ClampedBalancePct int     `json:"clamped_balance_pct"`
}

// ScapegoatReport certifies Galperin-Rivest alpha-height bounds, zero per-node metadata, and rebuild budget.
type ScapegoatReport struct {
	ProofID                   string                 `json:"proof_id"`
	TableName                 string                 `json:"table_name"`
	Preset                    string                 `json:"preset"`
	AlphaWeight               float64                `json:"alpha_weight"`
	NodesCount                int                    `json:"nodes_count"`
	FinalTreeHeight           int                    `json:"final_tree_height"`
	MaxAlphaHeightCeiling     int                    `json:"max_alpha_height_ceiling"`
	ScapegoatRebuildsCount    int                    `json:"scapegoat_rebuilds_count"`
	TotalNodesRebuilt         int                    `json:"total_nodes_rebuilt"`
	MaxRebuiltNodesCap        int                    `json:"max_rebuilt_nodes_cap"`
	AvgLookupComparisons      float64                `json:"avg_lookup_comparisons"`
	RebuildUtilizationPct     float64                `json:"rebuild_utilization_pct"`
	ClampedRebuildRingPct     int                    `json:"clamped_rebuild_ring_pct"`
	ZeroPerNodeMetadataOK     bool                   `json:"zero_per_node_metadata_ok"`
	AlphaHeightBoundOK        bool                   `json:"alpha_height_bound_ok"`
	SortedInorderExactOK      bool                   `json:"sorted_inorder_exact_ok"`
	AssuranceScorePct         int                    `json:"assurance_score_pct"`
	Diagnostic                string                 `json:"diagnostic"`
	TopNodes                  []ScapegoatNodeSummary `json:"top_nodes"`
	Verdict                   string                 `json:"verdict"`
	GateScapegoatSafe         bool                   `json:"gate_scapegoat_safe"`
	ProofDigestSHA256         string                 `json:"proof_digest_sha256"`
}

// sgNode intentionally stores ZERO color, height, level, or subtree-size fields.
type sgNode struct {
	key    int
	label  string
	weight int
	left   *sgNode
	right  *sgNode
}

// Tree implements Galperin & Rivest's alpha-weight-balanced Scapegoat Tree.
type Tree struct {
	root              *sgNode
	size              int
	maxSize           int
	alpha             float64
	rebuildsCount     int
	totalNodesRebuilt int
}

// NewTree constructs an empty Scapegoat Tree with alpha clamped to [0.55, 0.85].
func NewTree(alpha float64) *Tree {
	if alpha < 0.55 || alpha > 0.85 || math.IsNaN(alpha) {
		alpha = 0.68
	}
	return &Tree{alpha: alpha}
}

func (t *Tree) hAlpha(n int) int {
	if n <= 1 {
		return 1
	}
	return int(math.Floor(math.Log(float64(n))/math.Log(1.0/t.alpha))) + 1
}

func subtreeSize(n *sgNode) int {
	if n == nil {
		return 0
	}
	return 1 + subtreeSize(n.left) + subtreeSize(n.right)
}

func flattenInorder(n *sgNode, dst []*sgNode) []*sgNode {
	if n == nil {
		return dst
	}
	dst = flattenInorder(n.left, dst)
	dst = append(dst, n)
	dst = flattenInorder(n.right, dst)
	return dst
}

func buildPerfectlyBalanced(nodes []*sgNode, lo, hi int) *sgNode {
	if lo > hi {
		return nil
	}
	mid := lo + (hi-lo)/2
	root := nodes[mid]
	root.left = buildPerfectlyBalanced(nodes, lo, mid-1)
	root.right = buildPerfectlyBalanced(nodes, mid+1, hi)
	return root
}

// Insert inserts or updates (key, label, weight) and triggers a Scapegoat partial rebuild
// whenever insertion depth exceeds floor(log_{1/alpha}(size)) + 1.
func (t *Tree) Insert(key int, label string, weight int) {
	if t.root == nil {
		t.root = &sgNode{key: key, label: label, weight: weight}
		t.size = 1
		t.maxSize = 1
		return
	}

	var path []*sgNode
	cur := t.root
	for {
		path = append(path, cur)
		if key == cur.key {
			cur.label = label
			cur.weight = weight
			return
		}
		if key < cur.key {
			if cur.left == nil {
				cur.left = &sgNode{key: key, label: label, weight: weight}
				path = append(path, cur.left)
				break
			}
			cur = cur.left
		} else {
			if cur.right == nil {
				cur.right = &sgNode{key: key, label: label, weight: weight}
				path = append(path, cur.right)
				break
			}
			cur = cur.right
		}
	}

	t.size++
	if t.size > t.maxSize {
		t.maxSize = t.size
	}

	depthEdges := len(path) - 1
	if depthEdges <= t.hAlpha(t.size) {
		return
	}

	// Walk upward along path to find the first alpha-weight-unbalanced scapegoat ancestor.
	childSz := 1
	scapegoatIdx := 0
	for idx := len(path) - 2; idx >= 0; idx-- {
		u := path[idx]
		child := path[idx+1]
		var siblingSz int
		if u.left == child {
			siblingSz = subtreeSize(u.right)
		} else {
			siblingSz = subtreeSize(u.left)
		}
		uSz := 1 + childSz + siblingSz
		if float64(childSz) > t.alpha*float64(uSz) {
			scapegoatIdx = idx
			break
		}
		childSz = uSz
	}

	sg := path[scapegoatIdx]
	flat := flattenInorder(sg, nil)
	rebuilt := buildPerfectlyBalanced(flat, 0, len(flat)-1)
	t.rebuildsCount++
	t.totalNodesRebuilt += len(flat)

	if scapegoatIdx == 0 {
		t.root = rebuilt
	} else {
		parent := path[scapegoatIdx-1]
		if parent.left == sg {
			parent.left = rebuilt
		} else {
			parent.right = rebuilt
		}
	}
}

// Search looks up key and returns (label, found, comparisons).
func (t *Tree) Search(key int) (string, bool, int) {
	cur := t.root
	comps := 0
	for cur != nil {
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

func treeEdgeHeight(n *sgNode) int {
	if n == nil {
		return -1
	}
	return 1 + max(treeEdgeHeight(n.left), treeEdgeHeight(n.right))
}

// PresetScapegoatSpec returns deterministic Galperin-Rivest Scapegoat Tree routing scenarios.
func PresetScapegoatSpec(preset, tableName string) ScapegoatSpec {
	name := strings.TrimSpace(tableName)
	if name == "" {
		name = "scapegoat-galperin-v66"
	}
	switch strings.TrimSpace(preset) {
	case "sequential_burst_scapegoat_rebuild_warn", "rebuild_warn":
		var routes []ScapegoatRouteItem
		for i := 1; i <= 36; i++ {
			routes = append(routes, ScapegoatRouteItem{
				RouteKey:   i * 10,
				RouteLabel: fmt.Sprintf("spoke-asc-%02d.edge.local", i),
				Weight:     10 + (i % 4),
			})
		}
		return ScapegoatSpec{
			TableName:          name,
			Preset:             "sequential_burst_scapegoat_rebuild_warn",
			AlphaWeight:        0.68,
			Routes:             routes,
			MaxRebuiltNodesCap: 155,
		}
	case "adversarial_skew_rebuild_cap_breach", "rebuild_breach":
		var routes []ScapegoatRouteItem
		for i := 1; i <= 54; i++ {
			routes = append(routes, ScapegoatRouteItem{
				RouteKey:   i * 5,
				RouteLabel: fmt.Sprintf("spoke-skew-%02d.edge.local", i),
				Weight:     20,
			})
		}
		return ScapegoatSpec{
			TableName:          name,
			Preset:             "adversarial_skew_rebuild_cap_breach",
			AlphaWeight:        0.68,
			Routes:             routes,
			MaxRebuiltNodesCap: 110,
		}
	default:
		keys := []int{50, 25, 75, 12, 37, 62, 87, 6, 18, 31, 43, 56, 68, 81, 93, 3, 9, 15, 21, 28, 34, 40, 46, 53, 59, 65, 71, 78, 84, 90, 96, 98, 99}
		routes := make([]ScapegoatRouteItem, 0, len(keys))
		for _, k := range keys {
			routes = append(routes, ScapegoatRouteItem{
				RouteKey:   k,
				RouteLabel: fmt.Sprintf("anycast-sg-%02d.fpl.local", k),
				Weight:     10,
			})
		}
		return ScapegoatSpec{
			TableName:          name,
			Preset:             "certified_scapegoat_alpha_balanced_optimal",
			AlphaWeight:        0.68,
			Routes:             routes,
			MaxRebuiltNodesCap: 150,
		}
	}
}

// CertifyScapegoatTree builds the Scapegoat Tree and verifies Galperin-Rivest height and balance invariants.
func CertifyScapegoatTree(spec ScapegoatSpec) (*ScapegoatReport, error) {
	name := strings.TrimSpace(spec.TableName)
	if name == "" {
		name = "scapegoat-galperin-v66"
	}
	if len(spec.Routes) == 0 {
		return nil, errors.New("scapegoattree: at least one route is required")
	}
	capRebuilt := spec.MaxRebuiltNodesCap
	if capRebuilt <= 0 {
		capRebuilt = 150
	}

	tr := NewTree(spec.AlphaWeight)
	for _, r := range spec.Routes {
		tr.Insert(r.RouteKey, r.RouteLabel, r.Weight)
	}

	edgeH := max(0, treeEdgeHeight(tr.root))
	maxCeiling := tr.hAlpha(tr.size)
	alphaHeightOK := edgeH <= maxCeiling

	flat := flattenInorder(tr.root, nil)
	sortedOK := len(flat) == tr.size
	for i := 1; i < len(flat); i++ {
		if flat[i].key <= flat[i-1].key {
			sortedOK = false
			break
		}
	}

	totalComps := 0
	for _, nd := range flat {
		_, found, c := tr.Search(nd.key)
		if !found {
			sortedOK = false
		}
		totalComps += c
	}
	avgComps := math.Round((float64(totalComps)/float64(max(1, tr.size)))*100.0) / 100.0

	util := math.Round((float64(tr.totalNodesRebuilt)/float64(capRebuilt))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	type qEntry struct {
		n     *sgNode
		depth int
	}
	queue := []qEntry{{n: tr.root, depth: 0}}
	var topNodes []ScapegoatNodeSummary
	for len(queue) > 0 && len(topNodes) < 4 {
		cur := queue[0]
		queue = queue[1:]
		if cur.n == nil {
			continue
		}
		lSz := subtreeSize(cur.n.left)
		rSz := subtreeSize(cur.n.right)
		totSz := 1 + lSz + rSz
		maxShare := math.Round((float64(max(lSz, rSz))/float64(max(1, totSz)))*1000.0) / 1000.0
		balPct := min(100, max(15, int(math.Round((1.0-math.Abs(maxShare-0.5))*100.0))))
		topNodes = append(topNodes, ScapegoatNodeSummary{
			RouteKey:           cur.n.key,
			RouteLabel:         cur.n.label,
			NodeDepth:          cur.depth,
			SubtreeSize:        totSz,
			MaxChildShareRatio: maxShare,
			ClampedBalancePct:  balPct,
		})
		queue = append(queue, qEntry{n: cur.n.left, depth: cur.depth + 1}, qEntry{n: cur.n.right, depth: cur.depth + 1})
	}

	zeroMetaOK := true
	verdict := "CERTIFIED_SCAPEGOAT_ALPHA_BALANCED_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !alphaHeightOK || !sortedOK || tr.totalNodesRebuilt > capRebuilt {
		verdict = "BREACH_SCAPEGOAT_REBUILD_CAP_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if util >= 65.0 {
		verdict = "WARN_SCAPEGOAT_REBUILD_NEAR_CAP"
		gateSafe = true
		assurance = 85
	}

	canon := fmt.Sprintf("scapegoattree:v1|name=%s|preset=%s|alpha=%.2f|n=%d|h=%d/%d|rebuilds=%d|rebuilt=%d/%d|verdict=%s",
		name, spec.Preset, tr.alpha, tr.size, edgeH, maxCeiling, tr.rebuildsCount, tr.totalNodesRebuilt, capRebuilt, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Galperin-Rivest Scapegoat Tree %s on %s (alpha=%.2f): N=%d, H=%d<=%d, rebuilds=%d (rebuiltNodes=%d/%d), avg lookup=%.2f comps.",
		verdict, name, tr.alpha, tr.size, edgeH, maxCeiling, tr.rebuildsCount, tr.totalNodesRebuilt, capRebuilt, avgComps)

	return &ScapegoatReport{
		ProofID:                "sgt_" + digestHex[:12],
		TableName:              name,
		Preset:                 spec.Preset,
		AlphaWeight:            tr.alpha,
		NodesCount:             tr.size,
		FinalTreeHeight:        edgeH,
		MaxAlphaHeightCeiling:  maxCeiling,
		ScapegoatRebuildsCount: tr.rebuildsCount,
		TotalNodesRebuilt:      tr.totalNodesRebuilt,
		MaxRebuiltNodesCap:     capRebuilt,
		AvgLookupComparisons:   avgComps,
		RebuildUtilizationPct:  util,
		ClampedRebuildRingPct:  clampedRing,
		ZeroPerNodeMetadataOK:  zeroMetaOK,
		AlphaHeightBoundOK:     alphaHeightOK,
		SortedInorderExactOK:   sortedOK,
		AssuranceScorePct:      assurance,
		Diagnostic:             diag,
		TopNodes:               topNodes,
		Verdict:                verdict,
		GateScapegoatSafe:      gateSafe,
		ProofDigestSHA256:      digestHex,
	}, nil
}
