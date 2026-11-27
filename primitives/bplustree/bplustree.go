// Package bplustree implements a Bayer-McCreight / Comer balanced B+ Tree
// with internal routing separators and forward-linked leaf buckets for O(log_B N + K)
// ordered time-window range queries using 100% Go standard library.
package bplustree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// BPlusEvent represents one timestamp-indexed telemetry record stored in a B+ leaf.
type BPlusEvent struct {
	TimestampKey  int64  `json:"timestamp_key"`
	ServiceLabel  string `json:"service_label"`
	Severity      string `json:"severity"`
	AnomalyWeight int    `json:"anomaly_weight"`
}

// BPlusWindowQuery defines a closed [LoKey, HiKey] range scan across linked leaves.
type BPlusWindowQuery struct {
	WindowID string `json:"window_id"`
	LoKey    int64  `json:"lo_key"`
	HiKey    int64  `json:"hi_key"`
}

// BPlusSpec configures an Order-M linked-leaf B+ Tree range-index scan.
type BPlusSpec struct {
	IndexName       string             `json:"index_name"`
	Preset          string             `json:"preset"`
	MaxKeysPerNode  int                `json:"max_keys_per_node"`
	Events          []BPlusEvent       `json:"events"`
	Queries         []BPlusWindowQuery `json:"queries"`
	AnomalyScoreCap int                `json:"anomaly_score_cap"`
}

// BPlusQueryStat summarizes one linked-leaf range scan [LoKey, HiKey].
type BPlusQueryStat struct {
	WindowID           string  `json:"window_id"`
	LoKey              int64   `json:"lo_key"`
	HiKey              int64   `json:"hi_key"`
	RecordsMatched     int     `json:"records_matched"`
	WarnMatched        int     `json:"warn_matched"`
	CriticalMatched    int     `json:"critical_matched"`
	LeavesVisited      int     `json:"leaves_visited"`
	TotalLeaves        int     `json:"total_leaves"`
	LeafSelectivityPct float64 `json:"leaf_selectivity_pct"`
}

// BPlusReport certifies uniform leaf depth, occupancy invariants, and linked-leaf range exactness.
type BPlusReport struct {
	ScanID                 string           `json:"scan_id"`
	IndexName              string           `json:"index_name"`
	Preset                 string           `json:"preset"`
	RecordsInserted        int              `json:"records_inserted"`
	OrderMaxKeys           int              `json:"order_max_keys"`
	TreeHeight             int              `json:"tree_height"`
	InternalNodesCount     int              `json:"internal_nodes_count"`
	LeafNodesCount         int              `json:"leaf_nodes_count"`
	LeafSplitsCount        int              `json:"leaf_splits_count"`
	InternalSplitsCount    int              `json:"internal_splits_count"`
	QueriesExecuted        int              `json:"queries_executed"`
	TotalRangeMatches      int              `json:"total_range_matches"`
	WarnRangeHits          int              `json:"warn_range_hits"`
	CriticalRangeHits      int              `json:"critical_range_hits"`
	WeightedAnomalyScore   int              `json:"weighted_anomaly_score"`
	AnomalyScoreCap        int              `json:"anomaly_score_cap"`
	ScoreUtilizationPct    float64          `json:"score_utilization_pct"`
	ClampedScoreRingPct    int              `json:"clamped_score_ring_pct"`
	UniformLeafDepthOK     bool             `json:"uniform_leaf_depth_ok"`
	NodeOccupancyBoundsOK  bool             `json:"node_occupancy_bounds_ok"`
	LinkedLeafRangeExactOK bool             `json:"linked_leaf_range_exact_ok"`
	HealthScorePct         int              `json:"health_score_pct"`
	Diagnostic             string           `json:"diagnostic"`
	QueryStats             []BPlusQueryStat `json:"query_stats"`
	Verdict                string           `json:"verdict"`
	GateBPlusSafe          bool             `json:"gate_bplus_safe"`
	ProofDigestSHA256      string           `json:"proof_digest_sha256"`
}

type bpNode struct {
	isLeaf   bool
	keys     []int64
	values   []BPlusEvent // leaf only
	children []*bpNode    // internal only (len == len(keys)+1)
	next     *bpNode      // forward leaf chain
}

// Tree implements an Order-M linked-leaf B+ tree.
type Tree struct {
	maxKeys        int
	minKeys        int
	root           *bpNode
	firstLeaf      *bpNode
	size           int
	leafSplits     int
	internalSplits int
}

// NewTree constructs an empty B+ Tree with maximum keys per node maxKeys >= 3.
func NewTree(maxKeys int) *Tree {
	if maxKeys < 3 {
		maxKeys = 4
	}
	leaf := &bpNode{isLeaf: true}
	return &Tree{
		maxKeys:   maxKeys,
		minKeys:   maxKeys / 2,
		root:      leaf,
		firstLeaf: leaf,
	}
}

func (t *Tree) Insert(ev BPlusEvent) {
	promotedKey, newRight := t.insertRec(t.root, ev)
	if newRight != nil {
		t.root = &bpNode{
			isLeaf:   false,
			keys:     []int64{promotedKey},
			children: []*bpNode{t.root, newRight},
		}
	}
}

func (t *Tree) insertRec(n *bpNode, ev BPlusEvent) (int64, *bpNode) {
	if n.isLeaf {
		idx := sort.Search(len(n.keys), func(i int) bool { return n.keys[i] >= ev.TimestampKey })
		if idx < len(n.keys) && n.keys[idx] == ev.TimestampKey {
			n.values[idx] = ev
			return 0, nil
		}
		n.keys = append(n.keys, 0)
		copy(n.keys[idx+1:], n.keys[idx:])
		n.keys[idx] = ev.TimestampKey

		n.values = append(n.values, BPlusEvent{})
		copy(n.values[idx+1:], n.values[idx:])
		n.values[idx] = ev
		t.size++

		if len(n.keys) <= t.maxKeys {
			return 0, nil
		}
		// Split leaf; copy right.keys[0] upward and splice forward leaf pointer
		mid := len(n.keys) / 2
		right := &bpNode{
			isLeaf: true,
			keys:   append([]int64(nil), n.keys[mid:]...),
			values: append([]BPlusEvent(nil), n.values[mid:]...),
			next:   n.next,
		}
		n.keys = n.keys[:mid]
		n.values = n.values[:mid]
		n.next = right
		t.leafSplits++
		return right.keys[0], right
	}

	// Internal node: descend into child i where keys[i-1] <= k < keys[i]
	childIdx := sort.Search(len(n.keys), func(i int) bool { return ev.TimestampKey < n.keys[i] })
	sep, rightChild := t.insertRec(n.children[childIdx], ev)
	if rightChild == nil {
		return 0, nil
	}

	n.keys = append(n.keys, 0)
	copy(n.keys[childIdx+1:], n.keys[childIdx:])
	n.keys[childIdx] = sep

	n.children = append(n.children, nil)
	copy(n.children[childIdx+2:], n.children[childIdx+1:])
	n.children[childIdx+1] = rightChild

	if len(n.keys) <= t.maxKeys {
		return 0, nil
	}
	// Split internal node: push n.keys[mid] upward
	mid := len(n.keys) / 2
	upKey := n.keys[mid]
	right := &bpNode{
		isLeaf:   false,
		keys:     append([]int64(nil), n.keys[mid+1:]...),
		children: append([]*bpNode(nil), n.children[mid+1:]...),
	}
	n.keys = n.keys[:mid]
	n.children = n.children[:mid+1]
	t.internalSplits++
	return upKey, right
}

// RangeScan descends O(log_B N) to lo and walks linked leaves horizontally through hi.
func (t *Tree) RangeScan(lo, hi int64) (out []BPlusEvent, leavesVisited int) {
	if hi < lo || t.root == nil {
		return nil, 0
	}
	cur := t.root
	for !cur.isLeaf {
		idx := sort.Search(len(cur.keys), func(i int) bool { return lo < cur.keys[i] })
		cur = cur.children[idx]
	}
	for cur != nil {
		leavesVisited++
		stop := false
		for i, k := range cur.keys {
			if k > hi {
				stop = true
				break
			}
			if k >= lo {
				out = append(out, cur.values[i])
			}
		}
		if stop {
			break
		}
		cur = cur.next
	}
	return out, leavesVisited
}

func (t *Tree) verifyStructure() (height int, internalCnt int, leafCnt int, uniformDepth bool, occupancyOK bool) {
	expectedLeafDepth := -1
	uniformDepth = true
	occupancyOK = true

	var walk func(n *bpNode, depth int, isRoot bool, loBound *int64, hiBound *int64)
	walk = func(n *bpNode, depth int, isRoot bool, loBound *int64, hiBound *int64) {
		if !isRoot && (len(n.keys) < t.minKeys || len(n.keys) > t.maxKeys) {
			occupancyOK = false
		}
		if isRoot && len(n.keys) > t.maxKeys {
			occupancyOK = false
		}
		for i := 1; i < len(n.keys); i++ {
			if n.keys[i] <= n.keys[i-1] {
				occupancyOK = false
			}
		}
		for _, k := range n.keys {
			if loBound != nil && k < *loBound {
				occupancyOK = false
			}
			if hiBound != nil && k >= *hiBound {
				occupancyOK = false
			}
		}
		if n.isLeaf {
			leafCnt++
			if expectedLeafDepth == -1 {
				expectedLeafDepth = depth
			} else if depth != expectedLeafDepth {
				uniformDepth = false
			}
			return
		}
		internalCnt++
		if len(n.children) != len(n.keys)+1 {
			occupancyOK = false
			return
		}
		for i, ch := range n.children {
			var cLo, cHi *int64
			if i == 0 {
				cLo = loBound
			} else {
				k := n.keys[i-1]
				cLo = &k
			}
			if i == len(n.keys) {
				cHi = hiBound
			} else {
				k := n.keys[i]
				cHi = &k
			}
			walk(ch, depth+1, false, cLo, cHi)
		}
	}
	walk(t.root, 1, true, nil, nil)

	// Verify linked leaf chain contains all t.size keys in strictly increasing order
	chainLeaves := 0
	chainKeys := 0
	var prev int64
	hasPrev := false
	for cur := t.firstLeaf; cur != nil; cur = cur.next {
		chainLeaves++
		for _, k := range cur.keys {
			if hasPrev && k <= prev {
				occupancyOK = false
			}
			prev = k
			hasPrev = true
			chainKeys++
		}
	}
	if chainLeaves != leafCnt || chainKeys != t.size {
		occupancyOK = false
	}
	return max(1, expectedLeafDepth), internalCnt, leafCnt, uniformDepth, occupancyOK
}

// PresetBPlusSpec returns deterministic linked-leaf B+ Tree telemetry range scenarios.
func PresetBPlusSpec(preset, indexName string) BPlusSpec {
	name := strings.TrimSpace(indexName)
	if name == "" {
		name = "bplustree-linked-v64"
	}
	queries := []BPlusWindowQuery{
		{WindowID: "W-01-INGRESS", LoKey: 1050, HiKey: 1120},
		{WindowID: "W-02-CUTOVER", LoKey: 1180, HiKey: 1250},
		{WindowID: "W-03-STORAGE", LoKey: 1300, HiKey: 1360},
	}

	switch strings.TrimSpace(preset) {
	case "burst_leaf_split_anomaly_near_cap_warn", "split_warn":
		var evs []BPlusEvent
		for i := 0; i < 40; i++ {
			ts := int64(1000 + i*10)
			sev := "info"
			w := 1
			if ts >= 1180 && ts <= 1250 {
				sev = "warn"
				w = 8
			}
			evs = append(evs, BPlusEvent{
				TimestampKey:  ts,
				ServiceLabel:  fmt.Sprintf("svc-edge-%02d", (i%6)+1),
				Severity:      sev,
				AnomalyWeight: w,
			})
		}
		return BPlusSpec{
			IndexName:       name,
			Preset:          "burst_leaf_split_anomaly_near_cap_warn",
			MaxKeysPerNode:  4,
			Events:          evs,
			Queries:         queries,
			AnomalyScoreCap: 100,
		}
	case "critical_window_anomaly_density_breach", "window_breach":
		var evs []BPlusEvent
		for i := 0; i < 40; i++ {
			ts := int64(1000 + i*10)
			sev := "info"
			w := 1
			if ts >= 1180 && ts <= 1240 {
				sev = "critical"
				w = 22
			}
			evs = append(evs, BPlusEvent{
				TimestampKey:  ts,
				ServiceLabel:  fmt.Sprintf("svc-core-%02d", (i%6)+1),
				Severity:      sev,
				AnomalyWeight: w,
			})
		}
		return BPlusSpec{
			IndexName:       name,
			Preset:          "critical_window_anomaly_density_breach",
			MaxKeysPerNode:  4,
			Events:          evs,
			Queries:         queries,
			AnomalyScoreCap: 100,
		}
	default:
		// Interleaved insertion order to exercise non-sequential leaf & internal splits
		order := []int{18, 4, 31, 11, 25, 2, 35, 14, 29, 7, 22, 0, 33, 9, 20, 16, 27, 5, 34, 12, 24, 1, 30, 8, 19, 15, 28, 6, 32, 13, 23, 3, 26, 10, 21, 17}
		evs := make([]BPlusEvent, 0, len(order))
		for _, idx := range order {
			evs = append(evs, BPlusEvent{
				TimestampKey:  int64(1010 + idx*10),
				ServiceLabel:  fmt.Sprintf("svc-telemetry-%02d", (idx%6)+1),
				Severity:      "info",
				AnomalyWeight: 1,
			})
		}
		return BPlusSpec{
			IndexName:       name,
			Preset:          "certified_bplustree_linked_leaf_clean",
			MaxKeysPerNode:  4,
			Events:          evs,
			Queries:         queries,
			AnomalyScoreCap: 100,
		}
	}
}

// ScanBPlusTree builds the B+ Tree, verifies structural invariants, and executes linked-leaf range scans.
func ScanBPlusTree(spec BPlusSpec) (*BPlusReport, error) {
	name := strings.TrimSpace(spec.IndexName)
	if name == "" {
		name = "bplustree-linked-v64"
	}
	if len(spec.Events) == 0 {
		return nil, errors.New("bplustree: at least one event is required")
	}
	maxKeys := spec.MaxKeysPerNode
	if maxKeys < 3 {
		maxKeys = 4
	}
	scoreCap := spec.AnomalyScoreCap
	if scoreCap <= 0 {
		scoreCap = 100
	}

	tr := NewTree(maxKeys)
	byKey := make(map[int64]BPlusEvent, len(spec.Events))
	for _, ev := range spec.Events {
		tr.Insert(ev)
		byKey[ev.TimestampKey] = ev
	}
	sortedOracle := make([]BPlusEvent, 0, len(byKey))
	for _, ev := range byKey {
		sortedOracle = append(sortedOracle, ev)
	}
	sort.Slice(sortedOracle, func(i, j int) bool { return sortedOracle[i].TimestampKey < sortedOracle[j].TimestampKey })

	height, intCnt, leafCnt, uniformOK, occOK := tr.verifyStructure()

	queries := spec.Queries
	if len(queries) == 0 {
		queries = []BPlusWindowQuery{{WindowID: "W-DEFAULT", LoKey: sortedOracle[0].TimestampKey, HiKey: sortedOracle[len(sortedOracle)-1].TimestampKey}}
	}

	rangeOK := true
	totalMatches := 0
	warnHits := 0
	critHits := 0
	score := 0
	qStats := make([]BPlusQueryStat, 0, len(queries))

	for _, q := range queries {
		got, leavesVis := tr.RangeScan(q.LoKey, q.HiKey)
		var want []BPlusEvent
		for _, ev := range sortedOracle {
			if ev.TimestampKey >= q.LoKey && ev.TimestampKey <= q.HiKey {
				want = append(want, ev)
			}
		}
		if len(got) != len(want) || leavesVis > leafCnt {
			rangeOK = false
		} else {
			for i := range got {
				if got[i].TimestampKey != want[i].TimestampKey {
					rangeOK = false
					break
				}
			}
		}

		qWarn := 0
		qCrit := 0
		for _, ev := range got {
			w := max(1, ev.AnomalyWeight)
			switch strings.ToLower(strings.TrimSpace(ev.Severity)) {
			case "critical":
				qCrit++
				critHits++
				score += w
			case "warn":
				qWarn++
				warnHits++
				score += w
			default:
				score += w
			}
		}
		totalMatches += len(got)
		selPct := math.Round((float64(leavesVis)/float64(max(1, leafCnt)))*1000.0) / 10.0
		qStats = append(qStats, BPlusQueryStat{
			WindowID:           q.WindowID,
			LoKey:              q.LoKey,
			HiKey:              q.HiKey,
			RecordsMatched:     len(got),
			WarnMatched:        qWarn,
			CriticalMatched:    qCrit,
			LeavesVisited:      leavesVis,
			TotalLeaves:        leafCnt,
			LeafSelectivityPct: selPct,
		})
	}

	util := math.Round((float64(score)/float64(scoreCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	verdict := "CERTIFIED_BPLUSTREE_RANGE_INDEX_CLEAN"
	gateSafe := true
	health := 100
	if !uniformOK || !occOK || !rangeOK || critHits > 0 || score > scoreCap {
		verdict = "BREACH_BPLUSTREE_WINDOW_ANOMALY_CAP"
		gateSafe = false
		health = 24
	} else if warnHits > 0 || util >= 65.0 {
		verdict = "WARN_BPLUSTREE_SPLIT_CHURN_NEAR_CAP"
		gateSafe = true
		health = 84
	}

	canon := fmt.Sprintf("bplustree:v1|name=%s|preset=%s|n=%d|m=%d|h=%d|leaves=%d|lsplits=%d|hits=%d|crit=%d|score=%d/%d|verdict=%s",
		name, spec.Preset, tr.size, maxKeys, height, leafCnt, tr.leafSplits, totalMatches, critHits, score, scoreCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("B+ Tree (M=%d) %s on %s: N=%d, H=%d, internal=%d, leaves=%d (splits=%d), rangeHits=%d (warn=%d, critical=%d), score=%d/%d.",
		maxKeys, verdict, name, tr.size, height, intCnt, leafCnt, tr.leafSplits, totalMatches, warnHits, critHits, score, scoreCap)

	return &BPlusReport{
		ScanID:                 "bpt_" + digestHex[:12],
		IndexName:              name,
		Preset:                 spec.Preset,
		RecordsInserted:        tr.size,
		OrderMaxKeys:           maxKeys,
		TreeHeight:             height,
		InternalNodesCount:     intCnt,
		LeafNodesCount:         leafCnt,
		LeafSplitsCount:        tr.leafSplits,
		InternalSplitsCount:    tr.internalSplits,
		QueriesExecuted:        len(qStats),
		TotalRangeMatches:      totalMatches,
		WarnRangeHits:          warnHits,
		CriticalRangeHits:      critHits,
		WeightedAnomalyScore:   score,
		AnomalyScoreCap:        scoreCap,
		ScoreUtilizationPct:    util,
		ClampedScoreRingPct:    clampedRing,
		UniformLeafDepthOK:     uniformOK,
		NodeOccupancyBoundsOK:  occOK,
		LinkedLeafRangeExactOK: rangeOK,
		HealthScorePct:         health,
		Diagnostic:             diag,
		QueryStats:             qStats,
		Verdict:                verdict,
		GateBPlusSafe:          gateSafe,
		ProofDigestSHA256:      digestHex,
	}, nil
}
