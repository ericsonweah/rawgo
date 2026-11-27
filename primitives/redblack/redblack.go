// Package redblack implements a Guibas-Sedgewick / CLRS Red-Black Balanced Binary
// Search Tree with strict 5-axiom invariant verification (root-black, red-parent
// exclusion, uniform black-height across all root-to-NIL paths, and h <= 2*floor(log2(n+1))).
// Zero third-party dependencies; zero sibling RawGo imports.
package redblack

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Color represents a Red-Black node 2-coloring.
type Color bool

const (
	Black Color = false
	Red   Color = true
)

// RouteEntry defines an edge routing entry inserted into the Red-Black tree.
type RouteEntry struct {
	RouteKey   int    `json:"route_key"`
	RouteLabel string `json:"route_label"`
}

// RedBlackSpec configures a Red-Black balanced routing table certification run.
type RedBlackSpec struct {
	TableName        string       `json:"table_name"`
	Preset           string       `json:"preset"`
	Entries          []RouteEntry `json:"entries"`
	MaxFixupOpsCap   int          `json:"max_fixup_ops_cap"`
}

// RBNodeSummary captures near-root Red-Black node structural telemetry.
type RBNodeSummary struct {
	RouteKey        int    `json:"route_key"`
	RouteLabel      string `json:"route_label"`
	ColorName       string `json:"color_name"`
	NodeDepth       int    `json:"node_depth"`
	BlackHeight     int    `json:"black_height"`
	SubtreeSize     int    `json:"subtree_size"`
	ClampedTightPct int    `json:"clamped_tight_pct"`
}

// RedBlackReport summarizes a certified Red-Black tree invariant & performance proof.
type RedBlackReport struct {
	ProofID                   string          `json:"proof_id"`
	TableName                 string          `json:"table_name"`
	Preset                    string          `json:"preset"`
	NodesCount                int             `json:"nodes_count"`
	FinalTreeHeight           int             `json:"final_tree_height"`
	UniformBlackHeight        int             `json:"uniform_black_height"`
	MaxHeightCeiling2LogN     int             `json:"max_height_ceiling_2logn"`
	LeftRotationsCount        int             `json:"left_rotations_count"`
	RightRotationsCount       int             `json:"right_rotations_count"`
	RecolorFlipsCount         int             `json:"recolor_flips_count"`
	TotalFixupOps             int             `json:"total_fixup_ops"`
	MaxFixupOpsCap            int             `json:"max_fixup_ops_cap"`
	AvgLookupComparisons      float64         `json:"avg_lookup_comparisons"`
	FixupUtilizationPct       float64         `json:"fixup_utilization_pct"`
	ClampedFixupRingPct       int             `json:"clamped_fixup_ring_pct"`
	RootBlackAndNoRedRedOK    bool            `json:"root_black_and_no_red_red_ok"`
	UniformBlackHeightOK      bool            `json:"uniform_black_height_ok"`
	LogarithmicHeightBoundOK  bool            `json:"logarithmic_height_bound_ok"`
	SortedInorderExactOK      bool            `json:"sorted_inorder_exact_ok"`
	AssuranceScorePct         int             `json:"assurance_score_pct"`
	Diagnostic                string          `json:"diagnostic"`
	TopNodes                  []RBNodeSummary `json:"top_nodes"`
	Verdict                   string          `json:"verdict"`
	GateRedBlackSafe          bool            `json:"gate_red_black_safe"`
	ProofDigestSHA256         string          `json:"proof_digest_sha256"`
}

type rbNode struct {
	key    int
	label  string
	color  Color
	left   *rbNode
	right  *rbNode
	parent *rbNode
	size   int
}

// Tree is a CLRS sentinel-NIL Red-Black Binary Search Tree.
type Tree struct {
	nilNode       *rbNode
	root          *rbNode
	size          int
	leftRots      int
	rightRots     int
	recolorFlips  int
}

// NewTree initializes an empty Red-Black tree with a canonical black NIL sentinel.
func NewTree() *Tree {
	sentinel := &rbNode{color: Black, size: 0}
	sentinel.left = sentinel
	sentinel.right = sentinel
	sentinel.parent = sentinel
	return &Tree{
		nilNode: sentinel,
		root:    sentinel,
	}
}

func (t *Tree) updateSize(x *rbNode) {
	if x == t.nilNode {
		return
	}
	x.size = 1 + x.left.size + x.right.size
}

func (t *Tree) leftRotate(x *rbNode) {
	y := x.right
	x.right = y.left
	if y.left != t.nilNode {
		y.left.parent = x
	}
	y.parent = x.parent
	if x.parent == t.nilNode {
		t.root = y
	} else if x == x.parent.left {
		x.parent.left = y
	} else {
		x.parent.right = y
	}
	y.left = x
	x.parent = y
	t.updateSize(x)
	t.updateSize(y)
	t.leftRots++
}

func (t *Tree) rightRotate(y *rbNode) {
	x := y.left
	y.left = x.right
	if x.right != t.nilNode {
		x.right.parent = y
	}
	x.parent = y.parent
	if y.parent == t.nilNode {
		t.root = x
	} else if y == y.parent.right {
		y.parent.right = x
	} else {
		y.parent.left = x
	}
	x.right = y
	y.parent = x
	t.updateSize(y)
	t.updateSize(x)
	t.rightRots++
}

// Insert inserts or updates key->label while maintaining all 5 CLRS Red-Black axioms.
func (t *Tree) Insert(key int, label string) {
	y := t.nilNode
	x := t.root
	for x != t.nilNode {
		y = x
		if key == x.key {
			x.label = label
			return
		}
		if key < x.key {
			x = x.left
		} else {
			x = x.right
		}
	}

	z := &rbNode{
		key:    key,
		label:  label,
		color:  Red,
		left:   t.nilNode,
		right:  t.nilNode,
		parent: y,
		size:   1,
	}
	if y == t.nilNode {
		t.root = z
	} else if z.key < y.key {
		y.left = z
	} else {
		y.right = z
	}
	t.size++
	for cur := z.parent; cur != t.nilNode; cur = cur.parent {
		t.updateSize(cur)
	}
	t.insertFixup(z)
}

func (t *Tree) insertFixup(z *rbNode) {
	for z.parent.color == Red {
		if z.parent == z.parent.parent.left {
			y := z.parent.parent.right
			if y.color == Red {
				z.parent.color = Black
				y.color = Black
				z.parent.parent.color = Red
				t.recolorFlips += 3
				z = z.parent.parent
			} else {
				if z == z.parent.right {
					z = z.parent
					t.leftRotate(z)
				}
				z.parent.color = Black
				z.parent.parent.color = Red
				t.recolorFlips += 2
				t.rightRotate(z.parent.parent)
			}
		} else {
			y := z.parent.parent.left
			if y.color == Red {
				z.parent.color = Black
				y.color = Black
				z.parent.parent.color = Red
				t.recolorFlips += 3
				z = z.parent.parent
			} else {
				if z == z.parent.left {
					z = z.parent
					t.rightRotate(z)
				}
				z.parent.color = Black
				z.parent.parent.color = Red
				t.recolorFlips += 2
				t.leftRotate(z.parent.parent)
			}
		}
	}
	if t.root.color == Red {
		t.root.color = Black
		t.recolorFlips++
	}
}

// Search looks up key and returns (label, found, comparisons).
func (t *Tree) Search(key int) (string, bool, int) {
	comps := 0
	x := t.root
	for x != t.nilNode {
		comps++
		if key == x.key {
			return x.label, true, comps
		}
		if key < x.key {
			x = x.left
		} else {
			x = x.right
		}
	}
	return "", false, comps
}

func (t *Tree) verifyNode(x *rbNode) (height int, blackHeight int, noRedRed bool, uniformBH bool) {
	if x == t.nilNode {
		return 0, 1, true, true
	}
	noRR := true
	if x.color == Red && (x.left.color == Red || x.right.color == Red) {
		noRR = false
	}
	lh, lbh, lrr, lubh := t.verifyNode(x.left)
	rh, rbh, rrr, rubh := t.verifyNode(x.right)
	ubh := lubh && rubh && (lbh == rbh)
	bh := lbh
	if x.color == Black {
		bh++
	}
	return 1 + max(lh, rh), bh, noRR && lrr && rrr, ubh
}

// PresetRedBlackSpec returns one of three deterministic Red-Black routing table scenarios.
func PresetRedBlackSpec(preset, tableName string) RedBlackSpec {
	name := strings.TrimSpace(tableName)
	if name == "" {
		name = "redblack-edge-rib-v63"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	switch p {
	case "monotonic_route_burst_recolor_near_cap_warn", "recolor_warn":
		entries := make([]RouteEntry, 36)
		for i := 0; i < 36; i++ {
			entries[i] = RouteEntry{
				RouteKey:   (i + 1) * 10,
				RouteLabel: fmt.Sprintf("pop-seq-%02d.edge.local", i+1),
			}
		}
		return RedBlackSpec{
			TableName:      name,
			Preset:         "monotonic_route_burst_recolor_near_cap_warn",
			Entries:        entries,
			MaxFixupOpsCap: 200,
		}
	case "excessive_fixup_rotation_cap_breach", "fixup_breach":
		entries := make([]RouteEntry, 48)
		for i := 0; i < 48; i++ {
			entries[i] = RouteEntry{
				RouteKey:   (i + 1) * 5,
				RouteLabel: fmt.Sprintf("churn-route-%02d.edge.local", i+1),
			}
		}
		return RedBlackSpec{
			TableName:      name,
			Preset:         "excessive_fixup_rotation_cap_breach",
			Entries:        entries,
			MaxFixupOpsCap: 90,
		}
	default:
		keys := []int{50, 25, 75, 12, 37, 62, 87, 6, 18, 31, 43, 56, 68, 81, 93, 3, 9, 15, 21, 28, 34, 40, 46, 53, 59, 65, 71, 78, 84, 90, 96}
		entries := make([]RouteEntry, len(keys))
		for i, k := range keys {
			entries[i] = RouteEntry{
				RouteKey:   k,
				RouteLabel: fmt.Sprintf("anycast-rib-%02d.fpl.local", k),
			}
		}
		return RedBlackSpec{
			TableName:      name,
			Preset:         "certified_redblack_interpop_balanced",
			Entries:        entries,
			MaxFixupOpsCap: 140,
		}
	}
}

// CertifyRedBlack builds a Red-Black tree from spec and verifies all 5 CLRS invariants.
func CertifyRedBlack(spec RedBlackSpec) (*RedBlackReport, error) {
	name := strings.TrimSpace(spec.TableName)
	if name == "" {
		return nil, errors.New("redblack: table_name is required")
	}
	if len(spec.Entries) < 3 {
		return nil, errors.New("redblack: at least 3 route entries are required")
	}
	fixupCap := spec.MaxFixupOpsCap
	if fixupCap <= 0 {
		fixupCap = 140
	}

	tree := NewTree()
	for _, e := range spec.Entries {
		tree.Insert(e.RouteKey, e.RouteLabel)
	}

	height, bhWithNil, noRedRed, uniformBH := tree.verifyNode(tree.root)
	blackHeight := max(1, bhWithNil-1)
	rootBlackOK := (tree.root == tree.nilNode || tree.root.color == Black) && noRedRed
	maxCeiling := max(2, int(2.0*math.Floor(math.Log2(float64(tree.size+1)))))
	heightBoundOK := height <= maxCeiling

	// Verify strictly increasing inorder traversal
	var inorderKeys []int
	var walkInorder func(*rbNode)
	walkInorder = func(n *rbNode) {
		if n == tree.nilNode {
			return
		}
		walkInorder(n.left)
		inorderKeys = append(inorderKeys, n.key)
		walkInorder(n.right)
	}
	walkInorder(tree.root)
	sortedOK := len(inorderKeys) == tree.size
	for i := 1; i < len(inorderKeys); i++ {
		if inorderKeys[i] <= inorderKeys[i-1] {
			sortedOK = false
			break
		}
	}

	totalLookupComps := 0
	for _, k := range inorderKeys {
		_, found, comps := tree.Search(k)
		if !found {
			sortedOK = false
		}
		totalLookupComps += comps
	}
	avgComps := math.Round((float64(totalLookupComps)/float64(max(1, tree.size)))*100.0) / 100.0

	totalFixup := tree.leftRots + tree.rightRots + tree.recolorFlips
	fixupUtil := math.Round((float64(totalFixup)/float64(fixupCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(fixupUtil))))

	// Collect up to 4 root / near-root nodes in BFS order
	var topNodes []RBNodeSummary
	type qItem struct {
		n     *rbNode
		depth int
	}
	queue := []qItem{{n: tree.root, depth: 0}}
	for len(queue) > 0 && len(topNodes) < 4 {
		cur := queue[0]
		queue = queue[1:]
		if cur.n == tree.nilNode {
			continue
		}
		_, subBH, _, _ := tree.verifyNode(cur.n)
		cName := "BLACK"
		if cur.n.color == Red {
			cName = "RED"
		}
		tightPct := min(100, max(15, int(math.Round((float64(max(1, subBH-1))/float64(max(1, blackHeight)))*100.0))))
		topNodes = append(topNodes, RBNodeSummary{
			RouteKey:        cur.n.key,
			RouteLabel:      cur.n.label,
			ColorName:       cName,
			NodeDepth:       cur.depth,
			BlackHeight:     max(1, subBH-1),
			SubtreeSize:     cur.n.size,
			ClampedTightPct: tightPct,
		})
		queue = append(queue, qItem{n: cur.n.left, depth: cur.depth + 1}, qItem{n: cur.n.right, depth: cur.depth + 1})
	}

	verdict := "CERTIFIED_REDBLACK_BLACKHEIGHT_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !rootBlackOK || !uniformBH || !heightBoundOK || !sortedOK || totalFixup > fixupCap {
		verdict = "BREACH_REDBLACK_FIXUP_CAP_EXCEEDED"
		gateSafe = false
		assurance = 26
	} else if fixupUtil >= 70.0 {
		verdict = "WARN_REDBLACK_FIXUP_CHURN_NEAR_CAP"
		gateSafe = true
		assurance = 85
	}

	canon := fmt.Sprintf("redblack:v1|name=%s|preset=%s|n=%d|h=%d|bh=%d|lrot=%d|rrot=%d|recol=%d|cap=%d|verdict=%s",
		name, spec.Preset, tree.size, height, blackHeight, tree.leftRots, tree.rightRots, tree.recolorFlips, fixupCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Red-Black Tree %s on %s: N=%d, H=%d<=%d, BH=%d, fixups=%d/%d (L=%d, R=%d, recolor=%d), avg lookup=%.2f comps.",
		verdict, name, tree.size, height, maxCeiling, blackHeight, totalFixup, fixupCap, tree.leftRots, tree.rightRots, tree.recolorFlips, avgComps)

	return &RedBlackReport{
		ProofID:                  "rb_" + digestHex[:12],
		TableName:                name,
		Preset:                   spec.Preset,
		NodesCount:               tree.size,
		FinalTreeHeight:          height,
		UniformBlackHeight:       blackHeight,
		MaxHeightCeiling2LogN:    maxCeiling,
		LeftRotationsCount:       tree.leftRots,
		RightRotationsCount:      tree.rightRots,
		RecolorFlipsCount:        tree.recolorFlips,
		TotalFixupOps:            totalFixup,
		MaxFixupOpsCap:           fixupCap,
		AvgLookupComparisons:     avgComps,
		FixupUtilizationPct:      fixupUtil,
		ClampedFixupRingPct:      clampedRing,
		RootBlackAndNoRedRedOK:   rootBlackOK,
		UniformBlackHeightOK:     uniformBH,
		LogarithmicHeightBoundOK: heightBoundOK,
		SortedInorderExactOK:     sortedOK,
		AssuranceScorePct:        assurance,
		Diagnostic:               diag,
		TopNodes:                 topNodes,
		Verdict:                  verdict,
		GateRedBlackSafe:         gateSafe,
		ProofDigestSHA256:        digestHex,
	}, nil
}
