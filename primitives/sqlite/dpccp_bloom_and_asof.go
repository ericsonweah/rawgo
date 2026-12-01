package sqlite

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strings"
)

// ============================================================================
// v0.14.0:
//   1. Cost-Based Bitmask Dynamic Programming Multi-Join Optimizer
//      (Selinger / Moerkotte-Neumann DPccp over k in [2, 10])
//   2. Cache-Line Split-Block RuntimeBloomFilter & ExecuteVectorizedBloomHashJoin
//   3. SQL ASOF JOIN / LEFT ASOF JOIN & ExecuteVectorizedAsofJoin
// ============================================================================

// JoinOrderFixed reports whether cost-based multi-join reordering is globally
// pinned to lexical SQL FROM order on this Engine.
func (e *Engine) JoinOrderFixed() bool {
	if e == nil || e.shared == nil {
		return false
	}
	return e.rootCoordinator().shared.joinOrderFixed.Load()
}

// SetJoinOrderFixed toggles whether multi-table joins preserve lexical FROM order
// instead of running cost-based DP join reordering.
func (e *Engine) SetJoinOrderFixed(fixed bool) {
	if e == nil || e.shared == nil {
		return
	}
	root := e.rootCoordinator()
	root.shared.joinOrderFixed.Store(fixed)
	root.shared.attachMu.RLock()
	if root.shared.tempEngine != nil {
		root.shared.tempEngine.shared.joinOrderFixed.Store(fixed)
	}
	for _, att := range root.shared.attached {
		att.engine.shared.joinOrderFixed.Store(fixed)
	}
	root.shared.attachMu.RUnlock()
}

func (e *Engine) execPragmaJoinOrderFixed(ec *evalContext, stmt *PragmaStmt) *QueryResult {
	if stmt.HasValue || stmt.Arg != "" {
		var enabled bool
		if stmt.HasValue {
			v, err := evalExpr(ec, stmt.Value)
			if err == nil {
				if v.Kind() == KindText {
					s := strings.ToUpper(strings.TrimSpace(v.Text()))
					enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
				} else {
					enabled = toNumericValue(v).Int64() != 0
				}
			}
		} else {
			s := strings.ToUpper(strings.TrimSpace(stmt.Arg))
			enabled = (s == "1" || s == "ON" || s == "TRUE" || s == "YES")
		}
		e.SetJoinOrderFixed(enabled)
		return &QueryResult{}
	}
	flag := int64(0)
	if e.JoinOrderFixed() {
		flag = 1
	}
	return &QueryResult{
		Columns: []string{"join_order_fixed"},
		Rows:    [][]Value{{IntValue(flag)}},
	}
}

func (e *Engine) recordLastBloomJoinStats(st BloomJoinStats) {
	if e == nil || e.shared == nil {
		return
	}
	root := e.rootCoordinator()
	root.shared.lastBloomJoinMu.Lock()
	root.shared.lastBloomJoinStats = st
	root.shared.lastBloomJoinMu.Unlock()
}

// LastBloomJoinStats returns the BloomJoinStats recorded by the most recent
// SQL query accelerated via ExecuteVectorizedBloomHashJoin on this Engine.
func (e *Engine) LastBloomJoinStats() BloomJoinStats {
	if e == nil || e.shared == nil {
		return BloomJoinStats{}
	}
	root := e.rootCoordinator()
	root.shared.lastBloomJoinMu.Lock()
	st := root.shared.lastBloomJoinStats
	root.shared.lastBloomJoinMu.Unlock()
	return st
}

// sqlRangeHasJoinOrderFixedHint scans SQL block comments (/*+ ... */ or /* ... */)
// inside [fromPos, toPos) while skipping string and identifier literals to detect
// optimizer hints `JOIN ORDER FIXED` or `JOIN_ORDER_FIXED`.
func sqlRangeHasJoinOrderFixedHint(sql string, fromPos, toPos int) bool {
	if fromPos < 0 {
		fromPos = 0
	}
	if toPos > len(sql) || toPos <= 0 {
		toPos = len(sql)
	}
	if fromPos >= toPos {
		return false
	}
	s := sql[fromPos:toPos]
	n := len(s)
	for i := 0; i < n; {
		ch := s[i]
		if ch == '\'' || ch == '"' || ch == '`' {
			q := ch
			i++
			for i < n {
				if s[i] == q {
					if i+1 < n && s[i+1] == q {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		if ch == '-' && i+1 < n && s[i+1] == '-' {
			i += 2
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			start := i + 2
			i += 2
			for i+1 < n && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			body := strings.ToUpper(s[start:i])
			if strings.Contains(body, "JOIN ORDER FIXED") || strings.Contains(body, "JOIN_ORDER_FIXED") {
				return true
			}
			i += 2
			continue
		}
		i++
	}
	return false
}

// ============================================================================
// 1. Cost-Based Bitmask Dynamic Programming Multi-Join Optimizer
//    (Selinger / Moerkotte-Neumann DPccp over k in [2, 10])
// ============================================================================

// MaxDPJoinRelations is the maximum number of joined relations optimized via
// exact bitmask dynamic programming.
const MaxDPJoinRelations = 10

// JoinRelationStats provides cardinality and local filter selectivity metadata
// for a single relation participating in cost-based DP join planning.
type JoinRelationStats struct {
	Name              string
	Alias             string
	RowCount          int64   // Base table cardinality (e.g. sqlite_stat1 RowCount)
	FilterSelectivity float64 // Optional single-table WHERE selectivity in (0, 1]; <=0 or >1 defaults to 1.0
	HasPrimaryKey     bool
}

// JoinEdgeSpec describes an equi-join or predicate edge between LeftRel and RightRel.
type JoinEdgeSpec struct {
	LeftRel          int     // 0-based index into relations
	RightRel         int     // 0-based index into relations
	Selectivity      float64 // Join predicate selectivity in (0, 1]; <=0 defaults to 1/max(|L|, |R|)
	LeftIndexed      bool    // True if LeftRel has a usable seek index on the join key
	RightIndexed     bool    // True if RightRel has a usable seek index on the join key
	LeftAvgEqRows    float64 // Optional sqlite_stat1/stat4 average equal rows on LeftRel (<=0 auto-derived)
	RightAvgEqRows   float64 // Optional sqlite_stat1/stat4 average equal rows on RightRel (<=0 auto-derived)
	PredicateSummary string
}

// JoinOperatorKind identifies the physical join or scan operator selected for a JoinPlanNode.
type JoinOperatorKind string

const (
	JoinOpScan            JoinOperatorKind = "SCAN"
	JoinOpIndexNestedLoop JoinOperatorKind = "INDEX_NESTED_LOOP"
	JoinOpHashJoin        JoinOperatorKind = "HASH_JOIN"
	JoinOpNestedLoopCross JoinOperatorKind = "CROSS_NESTED_LOOP"
)

// JoinPlanNode represents an optimal physical join tree (bushy or left-deep) computed
// by PlanJoinOrderDP / OptimizeJoinOrderDP.
type JoinPlanNode struct {
	Mask                        uint16
	IsLeaf                      bool
	RelationIdx                 int
	RelationName                string
	Operator                    JoinOperatorKind
	Left                        *JoinPlanNode
	Right                       *JoinPlanNode
	EstimatedRows               float64
	TotalCost                   float64
	LeafOrder                   []int
	ConnectedSubgraphsEvaluated int
	ComplementPairsEvaluated    int
}

// OptimizeJoinOrderDP computes the minimum-cost physical join tree over relations
// using Moerkotte-Neumann DPccp connected-subgraph bitmask dynamic programming.
func OptimizeJoinOrderDP(relations []JoinRelationStats, edges []JoinEdgeSpec) (*JoinPlanNode, error) {
	return PlanJoinOrderDP(relations, edges)
}

// PlanJoinOrderDP runs Moerkotte-Neumann DPccp (Dynamic Programming over Connected
// Complement Pairs, with Selinger disconnected-component completion if the join graph
// is disconnected) over k in [1, 10] relations to pick the minimum-cost join tree.
func PlanJoinOrderDP(relations []JoinRelationStats, edges []JoinEdgeSpec) (*JoinPlanNode, error) {
	k := len(relations)
	if k == 0 {
		return nil, fmt.Errorf("sqlite: PlanJoinOrderDP requires at least 1 relation")
	}
	if k > MaxDPJoinRelations {
		return nil, fmt.Errorf("sqlite: PlanJoinOrderDP supports at most %d relations, got %d", MaxDPJoinRelations, k)
	}

	leafLabel := func(idx int) string {
		r := relations[idx]
		if r.Alias != "" && !strings.EqualFold(r.Alias, r.Name) {
			if r.Name != "" {
				return r.Name + " AS " + r.Alias
			}
			return r.Alias
		}
		if r.Name != "" {
			return r.Name
		}
		return fmt.Sprintf("rel_%d", idx)
	}

	baseCard := make([]float64, k)
	effCard := make([]float64, k)
	for i, r := range relations {
		rc := float64(r.RowCount)
		if rc < 1.0 {
			rc = 1.0
		}
		baseCard[i] = rc
		sel := r.FilterSelectivity
		if sel <= 0.0 || sel > 1.0 {
			sel = 1.0
		}
		eff := rc * sel
		if eff < 1.0 {
			eff = 1.0
		}
		effCard[i] = eff
	}

	// Validate edges and build bitmask adjacency graph.
	type normalizedEdge struct {
		u, v         int
		sel          float64
		uIndexed     bool
		vIndexed     bool
		uAvgEq       float64
		vAvgEq       float64
		predSummary  string
	}
	normEdges := make([]normalizedEdge, 0, len(edges))
	var adj [MaxDPJoinRelations]uint16

	for _, e := range edges {
		if e.LeftRel < 0 || e.LeftRel >= k || e.RightRel < 0 || e.RightRel >= k {
			return nil, fmt.Errorf("sqlite: join edge (%d, %d) out of range [0, %d)", e.LeftRel, e.RightRel, k)
		}
		if e.LeftRel == e.RightRel {
			continue
		}
		sel := e.Selectivity
		if sel <= 0.0 || sel > 1.0 {
			denom := math.Max(baseCard[e.LeftRel], baseCard[e.RightRel])
			if denom < 1.0 {
				denom = 1.0
			}
			sel = 1.0 / denom
		}
		uAvg := e.LeftAvgEqRows
		if uAvg <= 0 {
			uAvg = math.Max(1.0, baseCard[e.LeftRel]*sel)
		}
		vAvg := e.RightAvgEqRows
		if vAvg <= 0 {
			vAvg = math.Max(1.0, baseCard[e.RightRel]*sel)
		}
		normEdges = append(normEdges, normalizedEdge{
			u:           e.LeftRel,
			v:           e.RightRel,
			sel:         sel,
			uIndexed:    e.LeftIndexed || (relations[e.LeftRel].HasPrimaryKey && uAvg <= 1.5),
			vIndexed:    e.RightIndexed || (relations[e.RightRel].HasPrimaryKey && vAvg <= 1.5),
			uAvgEq:      uAvg,
			vAvgEq:      vAvg,
			predSummary: e.PredicateSummary,
		})
		adj[e.LeftRel] |= uint16(1) << uint(e.RightRel)
		adj[e.RightRel] |= uint16(1) << uint(e.LeftRel)
	}

	if k == 1 {
		return &JoinPlanNode{
			Mask:                        1,
			IsLeaf:                      true,
			RelationIdx:                 0,
			RelationName:                leafLabel(0),
			Operator:                    JoinOpScan,
			EstimatedRows:               effCard[0],
			TotalCost:                   4.0 + effCard[0]*1.0,
			LeafOrder:                   []int{0},
			ConnectedSubgraphsEvaluated: 1,
		}, nil
	}

	numStates := 1 << k
	dp := make([]*JoinPlanNode, numStates)

	// Seed single-relation scan plans.
	for i := 0; i < k; i++ {
		m := uint16(1) << uint(i)
		// Scanning a table with a highly selective local predicate still pays scan cost unless indexed,
		// while emitting effCard[i] rows into upstream joins!
		scanCost := 4.0 + effCard[i]*1.2
		if effCard[i] < baseCard[i] {
			// Blend selective index/filter access cost with base table size.
			scanCost = 3.0 + effCard[i]*2.0 + baseCard[i]*0.05
		}
		dp[m] = &JoinPlanNode{
			Mask:          m,
			IsLeaf:        true,
			RelationIdx:   i,
			RelationName:  leafLabel(i),
			Operator:      JoinOpScan,
			EstimatedRows: effCard[i],
			TotalCost:     scanCost,
			LeafOrder:     []int{i},
		}
	}

	neighbors := func(mask uint16) uint16 {
		var nb uint16
		rem := mask
		for rem != 0 {
			bit := bits.TrailingZeros16(rem)
			nb |= adj[bit]
			rem &^= uint16(1) << uint(bit)
		}
		return nb &^ mask
	}

	// Enumerate non-empty subsets of mask ordered by popcount ascending, then integer ascending.
	nonEmptySubsetsBySize := func(mask uint16) []uint16 {
		if mask == 0 {
			return nil
		}
		cnt := (1 << bits.OnesCount16(mask)) - 1
		subs := make([]uint16, 0, cnt)
		for sub := (mask - 1) & mask; sub != 0; sub = (sub - 1) & mask {
			subs = append(subs, sub)
		}
		subs = append(subs, mask)
		sort.Slice(subs, func(i, j int) bool {
			pi := bits.OnesCount16(subs[i])
			pj := bits.OnesCount16(subs[j])
			if pi != pj {
				return pi < pj
			}
			return subs[i] < subs[j]
		})
		return subs
	}

	const tieEps = 1e-9
	betterPlan := func(cand, existing *JoinPlanNode) bool {
		if existing == nil {
			return true
		}
		if cand.TotalCost+tieEps < existing.TotalCost {
			return true
		}
		if math.Abs(cand.TotalCost-existing.TotalCost) <= tieEps {
			return lexicalOrderBetter(cand.LeafOrder, existing.LeafOrder)
		}
		return false
	}

	// evaluatePair evaluates joining outer plan L with inner plan R (connected or cross).
	evaluateOrientation := func(L, R *JoinPlanNode) *JoinPlanNode {
		combinedMask := L.Mask | R.Mask
		prodSel := 1.0
		connected := false
		bestIndexProbeAvg := math.Inf(1)
		hasRightLeafIndex := false
		rightLeafIdx := -1
		if R.IsLeaf {
			rightLeafIdx = R.RelationIdx
		}

		for _, e := range normEdges {
			uBit := uint16(1) << uint(e.u)
			vBit := uint16(1) << uint(e.v)
			if ((L.Mask&uBit) != 0 && (R.Mask&vBit) != 0) || ((L.Mask&vBit) != 0 && (R.Mask&uBit) != 0) {
				connected = true
				prodSel *= e.sel
				if rightLeafIdx == e.v && e.vIndexed {
					hasRightLeafIndex = true
					// Account for any local filter selectivity on R as well.
					localSel := effCard[rightLeafIdx] / baseCard[rightLeafIdx]
					avg := math.Max(0.2, e.vAvgEq*localSel)
					if avg < bestIndexProbeAvg {
						bestIndexProbeAvg = avg
					}
				} else if rightLeafIdx == e.u && e.uIndexed {
					hasRightLeafIndex = true
					localSel := effCard[rightLeafIdx] / baseCard[rightLeafIdx]
					avg := math.Max(0.2, e.uAvgEq*localSel)
					if avg < bestIndexProbeAvg {
						bestIndexProbeAvg = avg
					}
				}
			}
		}

		estRows := math.Max(1.0, L.EstimatedRows*R.EstimatedRows*prodSel)
		leafOrder := make([]int, 0, len(L.LeafOrder)+len(R.LeafOrder))
		leafOrder = append(leafOrder, L.LeafOrder...)
		leafOrder = append(leafOrder, R.LeafOrder...)

		if !connected {
			crossCost := L.TotalCost + R.TotalCost + L.EstimatedRows*R.EstimatedRows*3.0
			return &JoinPlanNode{
				Mask:          combinedMask,
				Operator:      JoinOpNestedLoopCross,
				Left:          L,
				Right:         R,
				EstimatedRows: estRows,
				TotalCost:     crossCost,
				LeafOrder:     leafOrder,
			}
		}

		// Candidate 1: Hash Join (build hash table on R, probe from L; or if L is smaller, still account build on R for tree orientation).
		hashCost := L.TotalCost + R.TotalCost + R.EstimatedRows*1.6 + L.EstimatedRows*0.55 + estRows*0.2
		bestOp := JoinOpHashJoin
		bestCost := hashCost

		// Candidate 2: Index Nested-Loop Join into single indexed inner relation R (avoids scanning R!).
		if R.IsLeaf && hasRightLeafIndex {
			inlCost := L.TotalCost + L.EstimatedRows*(2.0+bestIndexProbeAvg*1.2)
			if inlCost < bestCost {
				bestCost = inlCost
				bestOp = JoinOpIndexNestedLoop
			}
		}

		return &JoinPlanNode{
			Mask:          combinedMask,
			Operator:      bestOp,
			Left:          L,
			Right:         R,
			EstimatedRows: estRows,
			TotalCost:     bestCost,
			LeafOrder:     leafOrder,
		}
	}

	csgCount := 0
	cmpCount := 0

	emitCsgCmp := func(s1, s2 uint16) {
		cmpCount++
		p1 := dp[s1]
		p2 := dp[s2]
		if p1 == nil || p2 == nil {
			return
		}
		unionMask := s1 | s2
		cand12 := evaluateOrientation(p1, p2)
		if betterPlan(cand12, dp[unionMask]) {
			dp[unionMask] = cand12
		}
		cand21 := evaluateOrientation(p2, p1)
		if betterPlan(cand21, dp[unionMask]) {
			dp[unionMask] = cand21
		}
	}

	var enumerateCmpRec func(s1, s2, excl uint16)
	enumerateCmpRec = func(s1, s2, excl uint16) {
		nb := neighbors(s2) &^ excl
		if nb == 0 {
			return
		}
		subs := nonEmptySubsetsBySize(nb)
		for _, sub := range subs {
			emitCsgCmp(s1, s2|sub)
		}
		nextExcl := excl | nb
		for _, sub := range subs {
			enumerateCmpRec(s1, s2|sub, nextExcl)
		}
	}

	emitCsg := func(s1 uint16) {
		csgCount++
		minV := bits.TrailingZeros16(s1)
		bMin := (uint16(1) << uint(minV+1)) - 1
		excl := s1 | bMin
		nb := neighbors(s1) &^ excl
		for v := k - 1; v >= 0; v-- {
			vBit := uint16(1) << uint(v)
			if (nb & vBit) == 0 {
				continue
			}
			emitCsgCmp(s1, vBit)
			bv := (uint16(1) << uint(v+1)) - 1
			enumerateCmpRec(s1, vBit, excl|bv)
		}
	}

	var enumerateCsgRec func(s1, excl uint16)
	enumerateCsgRec = func(s1, excl uint16) {
		nb := neighbors(s1) &^ excl
		if nb == 0 {
			return
		}
		subs := nonEmptySubsetsBySize(nb)
		for _, sub := range subs {
			emitCsg(s1 | sub)
		}
		nextExcl := excl | nb
		for _, sub := range subs {
			enumerateCsgRec(s1|sub, nextExcl)
		}
	}

	// Moerkotte-Neumann DPccp top-level vertex loop (descending vertex index).
	for i := k - 1; i >= 0; i-- {
		s1 := uint16(1) << uint(i)
		emitCsg(s1)
		bi := (uint16(1) << uint(i+1)) - 1
		enumerateCsgRec(s1, bi)
	}

	fullMask := uint16(numStates - 1)

	// Selinger subset fallback ONLY if the join graph has multiple disconnected components.
	if dp[fullMask] == nil {
		for sz := 2; sz <= k; sz++ {
			for mask := uint16(1); mask <= fullMask; mask++ {
				if bits.OnesCount16(mask) != sz || dp[mask] != nil {
					continue
				}
				for sub := (mask - 1) & mask; sub != 0; sub = (sub - 1) & mask {
					comp := mask &^ sub
					if sub > comp || dp[sub] == nil || dp[comp] == nil {
						continue
					}
					c1 := evaluateOrientation(dp[sub], dp[comp])
					if betterPlan(c1, dp[mask]) {
						dp[mask] = c1
					}
					c2 := evaluateOrientation(dp[comp], dp[sub])
					if betterPlan(c2, dp[mask]) {
						dp[mask] = c2
					}
				}
			}
		}
	}

	root := dp[fullMask]
	if root == nil {
		return nil, fmt.Errorf("sqlite: failed to construct DP join plan")
	}
	out := *root
	out.ConnectedSubgraphsEvaluated = csgCount
	out.ComplementPairsEvaluated = cmpCount
	return &out, nil
}

// ============================================================================
// 2. Cache-Line Split-Block RuntimeBloomFilter & ExecuteVectorizedBloomHashJoin
// ============================================================================

var runtimeBloomWordSalts = [8]uint64{
	0x9e3779b97f4a7c15,
	0xbf58476d1ce4e5b9,
	0x94d049bb133111eb,
	0xd6e8feb86659fd93,
	0xa0761d6478bd642f,
	0xe7037ed1a0b428db,
	0x8ebc6af09c88c6e3,
	0x589965cc75374cc3,
}

// RuntimeBloomFilter is a cache-line-friendly 64-byte ([8]uint64 = 512-bit) Split-Block
// Bloom filter used for vectorized hash-join build-to-probe pushdown.
// Every Insert / MayContain touches a single 64-byte L1 cache line and tests 8 independent
// bit positions in parallel across the 8 uint64 words.
type RuntimeBloomFilter struct {
	blocks    [][8]uint64
	blockMask uint64
	inserted  int64
}

// NewRuntimeBloomFilter allocates a power-of-two Split-Block Bloom filter sized for expectedItems
// (~16 bits per item, yielding ~0.06% false-positive rate with single-cache-line probes).
func NewRuntimeBloomFilter(expectedItems int) *RuntimeBloomFilter {
	if expectedItems < 32 {
		expectedItems = 32
	}
	targetBits := uint64(expectedItems) * 16
	minBlocks := int((targetBits + 511) / 512)
	if minBlocks < 1 {
		minBlocks = 1
	}
	numBlocks := 1
	for numBlocks < minBlocks {
		numBlocks <<= 1
	}
	return &RuntimeBloomFilter{
		blocks:    make([][8]uint64, numBlocks),
		blockMask: uint64(numBlocks - 1),
	}
}

func (bf *RuntimeBloomFilter) insertHash(h uint64) {
	bIdx := (h >> 32) & bf.blockMask
	blk := &bf.blocks[bIdx]
	lo := h | 1
	blk[0] |= uint64(1) << ((lo * runtimeBloomWordSalts[0]) >> 58)
	blk[1] |= uint64(1) << ((lo * runtimeBloomWordSalts[1]) >> 58)
	blk[2] |= uint64(1) << ((lo * runtimeBloomWordSalts[2]) >> 58)
	blk[3] |= uint64(1) << ((lo * runtimeBloomWordSalts[3]) >> 58)
	blk[4] |= uint64(1) << ((lo * runtimeBloomWordSalts[4]) >> 58)
	blk[5] |= uint64(1) << ((lo * runtimeBloomWordSalts[5]) >> 58)
	blk[6] |= uint64(1) << ((lo * runtimeBloomWordSalts[6]) >> 58)
	blk[7] |= uint64(1) << ((lo * runtimeBloomWordSalts[7]) >> 58)
	bf.inserted++
}

func (bf *RuntimeBloomFilter) mayContainHash(h uint64) bool {
	if bf == nil || len(bf.blocks) == 0 || bf.inserted == 0 {
		return false
	}
	blk := &bf.blocks[(h>>32)&bf.blockMask]
	lo := h | 1
	m0 := uint64(1) << ((lo * runtimeBloomWordSalts[0]) >> 58)
	m1 := uint64(1) << ((lo * runtimeBloomWordSalts[1]) >> 58)
	m2 := uint64(1) << ((lo * runtimeBloomWordSalts[2]) >> 58)
	m3 := uint64(1) << ((lo * runtimeBloomWordSalts[3]) >> 58)
	m4 := uint64(1) << ((lo * runtimeBloomWordSalts[4]) >> 58)
	m5 := uint64(1) << ((lo * runtimeBloomWordSalts[5]) >> 58)
	m6 := uint64(1) << ((lo * runtimeBloomWordSalts[6]) >> 58)
	m7 := uint64(1) << ((lo * runtimeBloomWordSalts[7]) >> 58)
	return (blk[0]&m0) != 0 &&
		(blk[1]&m1) != 0 &&
		(blk[2]&m2) != 0 &&
		(blk[3]&m3) != 0 &&
		(blk[4]&m4) != 0 &&
		(blk[5]&m5) != 0 &&
		(blk[6]&m6) != 0 &&
		(blk[7]&m7) != 0
}

// InsertInt64 inserts a 64-bit integer key into the Split-Block Bloom filter.
func (bf *RuntimeBloomFilter) InsertInt64(v int64) {
	bf.insertHash(mixHashU64(uint64(v) ^ 0x517cc1b727220a95))
}

// MayContainInt64 tests whether v may be present in the Split-Block Bloom filter (0% false negatives).
func (bf *RuntimeBloomFilter) MayContainInt64(v int64) bool {
	return bf.mayContainHash(mixHashU64(uint64(v) ^ 0x517cc1b727220a95))
}

// InsertString inserts a string key into the Split-Block Bloom filter with zero heap allocation.
func (bf *RuntimeBloomFilter) InsertString(s string) {
	bf.insertHash(hashStringFNV64(0x517cc1b727220a95, s))
}

// MayContainString tests whether s may be present in the Split-Block Bloom filter (0% false negatives).
func (bf *RuntimeBloomFilter) MayContainString(s string) bool {
	return bf.mayContainHash(hashStringFNV64(0x517cc1b727220a95, s))
}

// InsertFloat64 inserts an IEEE-754 float64 key (+0.0/-0.0 canonicalized) into the Bloom filter.
func (bf *RuntimeBloomFilter) InsertFloat64(f float64) {
	if math.IsNaN(f) {
		return
	}
	bf.insertHash(mixHashU64(canonicalFloatBits(f) ^ 0x517cc1b727220a95))
}

// MayContainFloat64 tests whether f may be present in the Split-Block Bloom filter.
func (bf *RuntimeBloomFilter) MayContainFloat64(f float64) bool {
	if math.IsNaN(f) {
		return false
	}
	return bf.mayContainHash(mixHashU64(canonicalFloatBits(f) ^ 0x517cc1b727220a95))
}

// FalsePositiveRateEstimate returns the empirical false-positive probability estimated
// directly from per-block 64-bit word bit occupancy across all 512-bit split blocks.
func (bf *RuntimeBloomFilter) FalsePositiveRateEstimate() float64 {
	if bf == nil || len(bf.blocks) == 0 || bf.inserted == 0 {
		return 0.0
	}
	sumBlockFPR := 0.0
	for i := range bf.blocks {
		blk := &bf.blocks[i]
		p := 1.0
		for w := 0; w < 8; w++ {
			setBits := bits.OnesCount64(blk[w])
			if setBits == 0 {
				p = 0.0
				break
			}
			p *= float64(setBits) / 64.0
		}
		sumBlockFPR += p
	}
	return sumBlockFPR / float64(len(bf.blocks))
}

// BloomJoinStats reports runtime Bloom filter effectiveness and probe execution counters
// for ExecuteVectorizedBloomHashJoin.
type BloomJoinStats struct {
	ProbeInputRows     int
	BloomFilteredRows  int
	HashProbesExecuted int
	MatchedRows        int
}

// ExecuteVectorizedBloomHashJoin performs a vectorized columnar equi-join between buildBatches
// and probeBatches while building a cache-line Split-Block RuntimeBloomFilter over build keys
// and pushing it down to pre-filter probe rows prior to probing the linear-probing hash table.
func ExecuteVectorizedBloomHashJoin(
	buildBatches []*VectorizedBatch,
	buildKeyCol int,
	probeBatches []*VectorizedBatch,
	probeKeyCol int,
	projectBuildCols []int,
	projectProbeCols []int,
	batchSize int,
) ([]*VectorizedBatch, BloomJoinStats, error) {
	var stats BloomJoinStats
	if batchSize <= 0 {
		batchSize = DefaultVectorBatchSize
	}

	var buildSample, probeSample *VectorizedBatch
	totalBuildRows := 0
	for _, b := range buildBatches {
		if b != nil {
			if buildSample == nil && len(b.Columns) > 0 {
				buildSample = b
			}
			totalBuildRows += b.RowCount
		}
	}
	for _, b := range probeBatches {
		if b != nil && len(b.Columns) > 0 {
			probeSample = b
			break
		}
	}
	if buildSample == nil || probeSample == nil {
		return nil, stats, nil
	}
	if buildKeyCol < 0 || buildKeyCol >= len(buildSample.Columns) {
		return nil, stats, fmt.Errorf("sqlite: invalid build key column %d", buildKeyCol)
	}
	if probeKeyCol < 0 || probeKeyCol >= len(probeSample.Columns) {
		return nil, stats, fmt.Errorf("sqlite: invalid probe key column %d", probeKeyCol)
	}

	buildKeyKind := buildSample.Columns[buildKeyCol].Kind
	probeKeyKind := probeSample.Columns[probeKeyCol].Kind
	useFloatNumericCompare := (buildKeyKind == VectorColFloat64 && probeKeyKind == VectorColInt64) ||
		(buildKeyKind == VectorColInt64 && probeKeyKind == VectorColFloat64)
	if !useFloatNumericCompare && buildKeyKind != probeKeyKind {
		return nil, stats, fmt.Errorf("sqlite: incompatible vectorized bloom hash-join key kinds %v and %v", buildKeyKind, probeKeyKind)
	}

	nBuildProj := len(projectBuildCols)
	nProbeProj := len(projectProbeCols)
	totalOutCols := nBuildProj + nProbeProj
	outNames := make([]string, totalOutCols)
	outKinds := make([]VectorColumnKind, totalOutCols)

	for i, bc := range projectBuildCols {
		if bc < 0 || bc >= len(buildSample.Columns) {
			return nil, stats, fmt.Errorf("sqlite: invalid projected build column %d", bc)
		}
		outNames[i] = buildSample.Columns[bc].Name
		outKinds[i] = buildSample.Columns[bc].Kind
	}
	for i, pc := range projectProbeCols {
		if pc < 0 || pc >= len(probeSample.Columns) {
			return nil, stats, fmt.Errorf("sqlite: invalid projected probe column %d", pc)
		}
		outNames[nBuildProj+i] = probeSample.Columns[pc].Name
		outKinds[nBuildProj+i] = probeSample.Columns[pc].Kind
	}

	if totalBuildRows == 0 {
		// Empty build side: empty RuntimeBloomFilter filters 100% of non-NULL probe keys without hash probes.
		for _, pb := range probeBatches {
			if pb == nil || pb.RowCount == 0 {
				continue
			}
			pn := pb.RowCount
			stats.ProbeInputRows += pn
			pCol := &pb.Columns[probeKeyCol]
			stats.BloomFilteredRows += pCol.ValidCount(pn)
		}
		return nil, stats, nil
	}

	bf := NewRuntimeBloomFilter(totalBuildRows)
	buildFlat := NewVectorizedBatch(totalBuildRows, outNames[:nBuildProj], outKinds[:nBuildProj])
	nextChain := make([]int32, totalBuildRows)
	for i := range nextChain {
		nextChain[i] = -1
	}

	tableCap := 128
	for tableCap < totalBuildRows*2 {
		tableCap <<= 1
	}
	slots := make([]vecJoinHashSlot, tableCap)
	mask := uint64(tableCap - 1)

	flatIdx := int32(0)
	for _, bb := range buildBatches {
		if bb == nil || bb.RowCount == 0 {
			continue
		}
		bn := bb.RowCount
		kCol := &bb.Columns[buildKeyCol]
		kBM := kCol.ValidBitmap

		base := int(flatIdx)
		for pIdx, bc := range projectBuildCols {
			src := &bb.Columns[bc]
			dst := &buildFlat.Columns[pIdx]
			switch src.Kind {
			case VectorColInt64:
				copy(dst.Int64s[base:base+bn], src.Int64s[:bn])
			case VectorColFloat64:
				copy(dst.Float64s[base:base+bn], src.Float64s[:bn])
			case VectorColString:
				copy(dst.Strings[base:base+bn], src.Strings[:bn])
			}
			for r := 0; r < bn; r++ {
				if src.IsValid(r) {
					dst.SetValid(base + r)
				}
			}
		}

		// Fused build pass: populate RuntimeBloomFilter AND linear-probing hash table simultaneously.
		if useFloatNumericCompare || buildKeyKind == VectorColFloat64 {
			for r := 0; r < bn; r++ {
				rowID := flatIdx + int32(r)
				if (kBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				var kf float64
				if buildKeyKind == VectorColInt64 {
					kf = float64(kCol.Int64s[r])
				} else {
					kf = kCol.Float64s[r]
				}
				if math.IsNaN(kf) {
					continue
				}
				kbits := canonicalFloatBits(kf)
				h := mixHashU64(kbits ^ 0x517cc1b727220a95)
				bf.insertHash(h)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						sl.hash = h
						sl.headRow = rowID
						sl.keyF64 = kf
						break
					}
					if sl.hash == h && canonicalFloatBits(sl.keyF64) == kbits {
						nextChain[rowID] = sl.headRow
						sl.headRow = rowID
						break
					}
					idx = (idx + 1) & mask
				}
			}
		} else if buildKeyKind == VectorColInt64 {
			vals := kCol.Int64s[:bn]
			for r := 0; r < bn; r++ {
				rowID := flatIdx + int32(r)
				if (kBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				kv := vals[r]
				h := mixHashU64(uint64(kv) ^ 0x517cc1b727220a95)
				bf.insertHash(h)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						sl.hash = h
						sl.headRow = rowID
						sl.keyI64 = kv
						break
					}
					if sl.hash == h && sl.keyI64 == kv {
						nextChain[rowID] = sl.headRow
						sl.headRow = rowID
						break
					}
					idx = (idx + 1) & mask
				}
			}
		} else {
			vals := kCol.Strings[:bn]
			for r := 0; r < bn; r++ {
				rowID := flatIdx + int32(r)
				if (kBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				kv := vals[r]
				h := hashStringFNV64(0x517cc1b727220a95, kv)
				bf.insertHash(h)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						sl.hash = h
						sl.headRow = rowID
						sl.keyStr = kv
						break
					}
					if sl.hash == h && sl.keyStr == kv {
						nextChain[rowID] = sl.headRow
						sl.headRow = rowID
						break
					}
					idx = (idx + 1) & mask
				}
			}
		}
		flatIdx += int32(bn)
	}
	buildFlat.RowCount = int(flatIdx)

	var outBatches []*VectorizedBatch
	curOut := NewVectorizedBatch(batchSize, outNames, outKinds)
	selBuild := make([]int32, 0, batchSize)
	selProbe := make([]int32, 0, batchSize)

	flushMatches := func(pb *VectorizedBatch) {
		m := len(selBuild)
		if m == 0 {
			return
		}
		pos := 0
		for pos < m {
			space := batchSize - curOut.RowCount
			take := m - pos
			if take > space {
				take = space
			}
			dstBase := curOut.RowCount
			sb := selBuild[pos : pos+take]
			sp := selProbe[pos : pos+take]

			for cIdx := 0; cIdx < nBuildProj; cIdx++ {
				src := &buildFlat.Columns[cIdx]
				dst := &curOut.Columns[cIdx]
				srcBM := src.ValidBitmap
				switch src.Kind {
				case VectorColInt64:
					for k := 0; k < take; k++ {
						br := int(sb[k])
						if (srcBM[br>>6] & (uint64(1) << (uint(br) & 63))) != 0 {
							dst.Int64s[dstBase+k] = src.Int64s[br]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColFloat64:
					for k := 0; k < take; k++ {
						br := int(sb[k])
						if (srcBM[br>>6] & (uint64(1) << (uint(br) & 63))) != 0 {
							dst.Float64s[dstBase+k] = src.Float64s[br]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColString:
					for k := 0; k < take; k++ {
						br := int(sb[k])
						if (srcBM[br>>6] & (uint64(1) << (uint(br) & 63))) != 0 {
							dst.Strings[dstBase+k] = src.Strings[br]
							dst.SetValid(dstBase + k)
						}
					}
				}
			}

			for cIdx, pc := range projectProbeCols {
				src := &pb.Columns[pc]
				dst := &curOut.Columns[nBuildProj+cIdx]
				srcBM := src.ValidBitmap
				switch src.Kind {
				case VectorColInt64:
					for k := 0; k < take; k++ {
						pr := int(sp[k])
						if (srcBM[pr>>6] & (uint64(1) << (uint(pr) & 63))) != 0 {
							dst.Int64s[dstBase+k] = src.Int64s[pr]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColFloat64:
					for k := 0; k < take; k++ {
						pr := int(sp[k])
						if (srcBM[pr>>6] & (uint64(1) << (uint(pr) & 63))) != 0 {
							dst.Float64s[dstBase+k] = src.Float64s[pr]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColString:
					for k := 0; k < take; k++ {
						pr := int(sp[k])
						if (srcBM[pr>>6] & (uint64(1) << (uint(pr) & 63))) != 0 {
							dst.Strings[dstBase+k] = src.Strings[pr]
							dst.SetValid(dstBase + k)
						}
					}
				}
			}

			curOut.RowCount += take
			if curOut.RowCount >= batchSize {
				outBatches = append(outBatches, curOut)
				curOut = NewVectorizedBatch(batchSize, outNames, outKinds)
			}
			pos += take
		}
		selBuild = selBuild[:0]
		selProbe = selProbe[:0]
	}

	// Probe phase with Split-Block RuntimeBloomFilter pushdown prior to hash-table probing!
	for _, pb := range probeBatches {
		if pb == nil || pb.RowCount == 0 {
			continue
		}
		pn := pb.RowCount
		stats.ProbeInputRows += pn
		pCol := &pb.Columns[probeKeyCol]
		pBM := pCol.ValidBitmap

		if useFloatNumericCompare || probeKeyKind == VectorColFloat64 {
			for r := 0; r < pn; r++ {
				if (pBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				var pf float64
				if probeKeyKind == VectorColInt64 {
					pf = float64(pCol.Int64s[r])
				} else {
					pf = pCol.Float64s[r]
				}
				if math.IsNaN(pf) {
					continue
				}
				pbits := canonicalFloatBits(pf)
				h := mixHashU64(pbits ^ 0x517cc1b727220a95)
				if !bf.mayContainHash(h) {
					stats.BloomFilteredRows++
					continue
				}
				stats.HashProbesExecuted++
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						break
					}
					if sl.hash == h && canonicalFloatBits(sl.keyF64) == pbits {
						for br := sl.headRow; br >= 0; br = nextChain[br] {
							selBuild = append(selBuild, br)
							selProbe = append(selProbe, int32(r))
							stats.MatchedRows++
						}
						break
					}
					idx = (idx + 1) & mask
				}
				if len(selBuild) >= batchSize {
					flushMatches(pb)
				}
			}
		} else if probeKeyKind == VectorColInt64 {
			vals := pCol.Int64s[:pn]
			for r := 0; r < pn; r++ {
				if (pBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				pv := vals[r]
				h := mixHashU64(uint64(pv) ^ 0x517cc1b727220a95)
				if !bf.mayContainHash(h) {
					stats.BloomFilteredRows++
					continue
				}
				stats.HashProbesExecuted++
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						break
					}
					if sl.hash == h && sl.keyI64 == pv {
						for br := sl.headRow; br >= 0; br = nextChain[br] {
							selBuild = append(selBuild, br)
							selProbe = append(selProbe, int32(r))
							stats.MatchedRows++
						}
						break
					}
					idx = (idx + 1) & mask
				}
				if len(selBuild) >= batchSize {
					flushMatches(pb)
				}
			}
		} else {
			vals := pCol.Strings[:pn]
			for r := 0; r < pn; r++ {
				if (pBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				pv := vals[r]
				h := hashStringFNV64(0x517cc1b727220a95, pv)
				if !bf.mayContainHash(h) {
					stats.BloomFilteredRows++
					continue
				}
				stats.HashProbesExecuted++
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						break
					}
					if sl.hash == h && sl.keyStr == pv {
						for br := sl.headRow; br >= 0; br = nextChain[br] {
							selBuild = append(selBuild, br)
							selProbe = append(selProbe, int32(r))
							stats.MatchedRows++
						}
						break
					}
					idx = (idx + 1) & mask
				}
				if len(selBuild) >= batchSize {
					flushMatches(pb)
				}
			}
		}
		flushMatches(pb)
	}

	if curOut.RowCount > 0 {
		outBatches = append(outBatches, cloneVectorizedBatch(curOut))
	}
	return outBatches, stats, nil
}

// ============================================================================
// 3. SQL ASOF JOIN / LEFT ASOF JOIN & ExecuteVectorizedAsofJoin
// ============================================================================

type asofEqPair struct {
	leftExpr  Expr
	rightExpr Expr
	rightLabel string
}

type asofJoinSpec struct {
	eqPairs         []asofEqPair
	leftTsExpr      Expr
	rightTsExpr     Expr
	rightTsLabel    string
	normOp          BinaryOp // Normalized to `leftTsExpr <normOp> rightTsExpr`: OpGte, OpGt, OpLte, OpLt
	rightLocalConjs []Expr   // Conjuncts in ON referencing only rightSlot
	residualConjs   []Expr   // Multi-table conjuncts in ON beyond eqPairs + temporal inequality
}

func extractRightExplainColLabel(ex Expr) string {
	if id, ok := ex.(*IdentExpr); ok {
		return id.Name
	}
	return formatExprSQL(ex)
}

func (e *Engine) parseAsofJoinSpec(
	ctx context.Context,
	m *joinTableMeta,
	rightSlot int,
	bindings []tableBinding,
	boundMask []bool,
) (*asofJoinSpec, error) {
	if m.onExpr == nil {
		return nil, fmt.Errorf("%w: ASOF JOIN requires an ON clause with a temporal inequality predicate", ErrSyntax)
	}
	allAllowed := make([]bool, len(bindings))
	copy(allAllowed, boundMask)
	allAllowed[rightSlot] = true

	spec := &asofJoinSpec{}
	hasTemporal := false

	for _, conj := range splitConjuncts(m.onExpr) {
		info := analyzeExprTableRefs(ctx, bindings, conj)
		if !refsSubsetOf(info.tables, allAllowed) {
			return nil, fmt.Errorf("%w: ASOF JOIN ON clause references out-of-scope table", ErrSyntax)
		}
		if !info.volatile && len(info.tables) == 1 && info.tables[rightSlot] {
			spec.rightLocalConjs = append(spec.rightLocalConjs, conj)
			continue
		}

		bin, isBin := conj.(*BinaryExpr)
		if isBin && !info.volatile {
			lInfo := analyzeExprTableRefs(ctx, bindings, bin.Left)
			rInfo := analyzeExprTableRefs(ctx, bindings, bin.Right)
			lIsBound := !lInfo.volatile && len(lInfo.tables) > 0 && refsSubsetOf(lInfo.tables, boundMask)
			rIsRight := !rInfo.volatile && len(rInfo.tables) == 1 && rInfo.tables[rightSlot]
			lIsRight := !lInfo.volatile && len(lInfo.tables) == 1 && lInfo.tables[rightSlot]
			rIsBound := !rInfo.volatile && len(rInfo.tables) > 0 && refsSubsetOf(rInfo.tables, boundMask)

			if bin.Op == OpEq {
				if lIsBound && rIsRight {
					spec.eqPairs = append(spec.eqPairs, asofEqPair{
						leftExpr:   bin.Left,
						rightExpr:  bin.Right,
						rightLabel: extractRightExplainColLabel(bin.Right),
					})
					continue
				}
				if lIsRight && rIsBound {
					spec.eqPairs = append(spec.eqPairs, asofEqPair{
						leftExpr:   bin.Right,
						rightExpr:  bin.Left,
						rightLabel: extractRightExplainColLabel(bin.Left),
					})
					continue
				}
			}

			if !hasTemporal && (bin.Op == OpGte || bin.Op == OpGt || bin.Op == OpLte || bin.Op == OpLt) {
				if lIsBound && rIsRight {
					spec.leftTsExpr = bin.Left
					spec.rightTsExpr = bin.Right
					spec.rightTsLabel = extractRightExplainColLabel(bin.Right)
					spec.normOp = bin.Op
					hasTemporal = true
					continue
				}
				if lIsRight && rIsBound {
					spec.leftTsExpr = bin.Right
					spec.rightTsExpr = bin.Left
					spec.rightTsLabel = extractRightExplainColLabel(bin.Left)
					spec.normOp = flipComparisonOp(bin.Op)
					hasTemporal = true
					continue
				}
			}
		}

		spec.residualConjs = append(spec.residualConjs, conj)
	}

	if !hasTemporal {
		return nil, fmt.Errorf("%w: ASOF JOIN requires a temporal inequality (>=, >, <=, <) between joined tables in ON clause", ErrSyntax)
	}
	return spec, nil
}

// canonicalAsofKey encodes SQLite Values into a collision-free string key so
// mixed-numeric equality (e.g. int64(42) and float64(42.0)) hashes identically.
func encodeCanonicalAsofPartitionKey(vals []Value) (string, bool) {
	if len(vals) == 0 {
		return "", true
	}
	var sb strings.Builder
	var numBuf [8]byte
	for _, v := range vals {
		if v.IsNull() {
			return "", false
		}
		switch v.Kind() {
		case KindInt64:
			f := float64(v.Int64())
			// Represent exact integers within float64 precision canonically alongside float64s,
			// while preserving full 64-bit precision for large int64 keys > 2^53.
			i := v.Int64()
			if int64(f) == i && i >= -(1<<53) && i <= (1<<53) {
				sb.WriteByte('N')
				binary.LittleEndian.PutUint64(numBuf[:], canonicalFloatBits(f))
				sb.Write(numBuf[:])
			} else {
				sb.WriteByte('I')
				binary.LittleEndian.PutUint64(numBuf[:], uint64(i))
				sb.Write(numBuf[:])
			}
		case KindFloat64:
			f := v.Float64()
			if math.IsNaN(f) {
				return "", false
			}
			sb.WriteByte('N')
			binary.LittleEndian.PutUint64(numBuf[:], canonicalFloatBits(f))
			sb.Write(numBuf[:])
		case KindText:
			s := v.Text()
			sb.WriteByte('T')
			binary.LittleEndian.PutUint64(numBuf[:], uint64(len(s)))
			sb.Write(numBuf[:])
			sb.WriteString(s)
		case KindBlob:
			b := v.Bytes()
			sb.WriteByte('B')
			binary.LittleEndian.PutUint64(numBuf[:], uint64(len(b)))
			sb.Write(numBuf[:])
			sb.Write(b)
		default:
			return "", false
		}
	}
	return sb.String(), true
}

type indexedAsofRightRow struct {
	ts      Value
	origPos int
	slice   rowSlice
}

func (e *Engine) execAsofJoinPinnedStep(
	ctx context.Context,
	m *joinTableMeta,
	rightSlot int,
	total int,
	bindings []tableBinding,
	boundMask []bool,
	workingRows []*evalRow,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]*evalRow, error) {
	spec, err := e.parseAsofJoinSpec(ctx, m, rightSlot, bindings, boundMask)
	if err != nil {
		return nil, err
	}
	if len(workingRows) == 0 {
		return nil, nil
	}

	// Scan candidate rows from right relation applying only right-local ON conjuncts.
	rightLocalWhere := combineConjunctSlice(spec.rightLocalConjs)
	var rightSlices []rowSlice
	if m.kind == jtTableFunc {
		tfEC := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: bindings,
			row:      workingRows[0],
			cteScope: cteScope,
		}
		_, rightSlices, err = e.evalSupportedTableFunc(tfEC, m.ref)
	} else {
		emptyBound := make([]bool, total)
		rightSlices, err = e.scanJoinMetaStep(ctx, m, bindings, emptyBound, workingRows[0], rightLocalWhere, params, cteScope)
	}
	if err != nil {
		return nil, err
	}

	evalEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	// Partition right rows by equality key(s) and sort each partition ascending by (ts, origPos).
	partitions := make(map[string][]indexedAsofRightRow)
	rightTmpRow := &evalRow{slices: make([]rowSlice, total)}
	keyBuf := make([]Value, len(spec.eqPairs))

	for idx, rs := range rightSlices {
		rightTmpRow.slices[rightSlot] = rs
		evalEC.row = rightTmpRow

		if rightLocalWhere != nil && m.kind != jtRegularTable {
			okV, lerr := evalExpr(evalEC, rightLocalWhere)
			if lerr != nil {
				return nil, lerr
			}
			if !isTruthyWhere(okV) {
				continue
			}
		}

		validKeys := true
		for kIdx, ep := range spec.eqPairs {
			kv, kerr := evalExpr(evalEC, ep.rightExpr)
			if kerr != nil {
				return nil, kerr
			}
			if kv.IsNull() {
				validKeys = false
				break
			}
			keyBuf[kIdx] = kv
		}
		if !validKeys {
			continue
		}
		partKey, okKey := encodeCanonicalAsofPartitionKey(keyBuf)
		if !okKey {
			continue
		}

		rTs, terr := evalExpr(evalEC, spec.rightTsExpr)
		if terr != nil {
			return nil, terr
		}
		if rTs.IsNull() {
			continue
		}

		partitions[partKey] = append(partitions[partKey], indexedAsofRightRow{
			ts:      rTs,
			origPos: idx,
			slice:   rs,
		})
	}

	for pk := range partitions {
		part := partitions[pk]
		sort.Slice(part, func(i, j int) bool {
			cmp := CompareValues(part[i].ts, part[j].ts)
			if cmp != 0 {
				return cmp < 0
			}
			return part[i].origPos < part[j].origPos
		})
		partitions[pk] = part
	}

	residualWhere := combineConjunctSlice(spec.residualConjs)
	nullRight := rowSlice{
		isNullRow: true,
		values:    make([]Value, len(m.binding.colNames)),
	}
	isLeftJoin := m.joinType == JoinLeftAsof
	joined := make([]*evalRow, 0, len(workingRows))

	for _, lRow := range workingRows {
		evalEC.row = lRow
		validLeft := true
		for kIdx, ep := range spec.eqPairs {
			kv, kerr := evalExpr(evalEC, ep.leftExpr)
			if kerr != nil {
				return nil, kerr
			}
			if kv.IsNull() {
				validLeft = false
				break
			}
			keyBuf[kIdx] = kv
		}
		var lTs Value
		if validLeft {
			lTs, err = evalExpr(evalEC, spec.leftTsExpr)
			if err != nil {
				return nil, err
			}
			if lTs.IsNull() {
				validLeft = false
			}
		}

		var matchedRow *evalRow
		if validLeft {
			if partKey, okKey := encodeCanonicalAsofPartitionKey(keyBuf); okKey {
				if part := partitions[partKey]; len(part) > 0 {
					P := len(part)
					switch spec.normOp {
					case OpGte:
						// l.ts >= r.ts  <=>  largest r.ts <= l.ts (ties broken by latest origPos).
						ub := sort.Search(P, func(i int) bool {
							return CompareValues(part[i].ts, lTs) > 0
						})
						for candIdx := ub - 1; candIdx >= 0; candIdx-- {
							candSlices := make([]rowSlice, total)
							copy(candSlices, lRow.slices)
							candSlices[rightSlot] = part[candIdx].slice
							cand := &evalRow{slices: candSlices}
							if residualWhere != nil {
								evalEC.row = cand
								rv, rerr := evalExpr(evalEC, residualWhere)
								if rerr != nil {
									return nil, rerr
								}
								if !isTruthyWhere(rv) {
									continue
								}
							}
							matchedRow = cand
							break
						}

					case OpGt:
						// l.ts > r.ts  <=>  largest r.ts < l.ts (ties broken by latest origPos).
						lb := sort.Search(P, func(i int) bool {
							return CompareValues(part[i].ts, lTs) >= 0
						})
						for candIdx := lb - 1; candIdx >= 0; candIdx-- {
							candSlices := make([]rowSlice, total)
							copy(candSlices, lRow.slices)
							candSlices[rightSlot] = part[candIdx].slice
							cand := &evalRow{slices: candSlices}
							if residualWhere != nil {
								evalEC.row = cand
								rv, rerr := evalExpr(evalEC, residualWhere)
								if rerr != nil {
									return nil, rerr
								}
								if !isTruthyWhere(rv) {
									continue
								}
							}
							matchedRow = cand
							break
						}

					case OpLte:
						// l.ts <= r.ts  <=>  smallest r.ts >= l.ts (ties broken by earliest origPos).
						lb := sort.Search(P, func(i int) bool {
							return CompareValues(part[i].ts, lTs) >= 0
						})
						for candIdx := lb; candIdx < P; candIdx++ {
							candSlices := make([]rowSlice, total)
							copy(candSlices, lRow.slices)
							candSlices[rightSlot] = part[candIdx].slice
							cand := &evalRow{slices: candSlices}
							if residualWhere != nil {
								evalEC.row = cand
								rv, rerr := evalExpr(evalEC, residualWhere)
								if rerr != nil {
									return nil, rerr
								}
								if !isTruthyWhere(rv) {
									continue
								}
							}
							matchedRow = cand
							break
						}

					case OpLt:
						// l.ts < r.ts  <=>  smallest r.ts > l.ts (ties broken by earliest origPos).
						ub := sort.Search(P, func(i int) bool {
							return CompareValues(part[i].ts, lTs) > 0
						})
						for candIdx := ub; candIdx < P; candIdx++ {
							candSlices := make([]rowSlice, total)
							copy(candSlices, lRow.slices)
							candSlices[rightSlot] = part[candIdx].slice
							cand := &evalRow{slices: candSlices}
							if residualWhere != nil {
								evalEC.row = cand
								rv, rerr := evalExpr(evalEC, residualWhere)
								if rerr != nil {
									return nil, rerr
								}
								if !isTruthyWhere(rv) {
									continue
								}
							}
							matchedRow = cand
							break
						}
					}
				}
			}
		}

		if matchedRow != nil {
			joined = append(joined, matchedRow)
		} else if isLeftJoin {
			candSlices := make([]rowSlice, total)
			copy(candSlices, lRow.slices)
			candSlices[rightSlot] = nullRight
			joined = append(joined, &evalRow{slices: candSlices})
		}
	}

	return joined, nil
}

func (e *Engine) explainAsofJoinPinnedStep(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	m *joinTableMeta,
	rightSlot int,
	bindings []tableBinding,
	boundMask []bool,
	params []NamedParam,
	cteScope map[string]bool,
) error {
	spec, err := e.parseAsofJoinSpec(ctx, m, rightSlot, bindings, boundMask)
	if err != nil {
		return err
	}

	if m.kind == jtSubquery && m.ref.Subquery != nil {
		subLabel := m.ref.Alias
		if subLabel == "" {
			subLabel = "subquery"
		}
		matID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", subLabel))
		if err := e.explainSelectInto(ctx, b, matID, m.ref.Subquery, params, cteScope); err != nil {
			return err
		}
	} else if m.kind == jtView && m.vs != nil {
		matID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", m.vs.Name))
		if err := m.relEng.explainSelectInto(ctx, b, matID, m.vs.Select, params, nil); err != nil {
			return err
		}
	}

	var conds []string
	for _, ep := range spec.eqPairs {
		conds = append(conds, ep.rightLabel+"=?")
	}
	rightOpSym := "<="
	switch spec.normOp {
	case OpGte:
		rightOpSym = "<="
	case OpGt:
		rightOpSym = "<"
	case OpLte:
		rightOpSym = ">="
	case OpLt:
		rightOpSym = ">"
	}
	conds = append(conds, spec.rightTsLabel+rightOpSym+"?")

	joinKindLabel := "ASOF JOIN"
	if m.joinType == JoinLeftAsof {
		joinKindLabel = "LEFT ASOF JOIN"
	}
	rightName := m.ref.Name
	if rightName == "" {
		rightName = m.ref.Alias
		if rightName == "" {
			rightName = "subquery"
		}
	}
	b.add(parentID, fmt.Sprintf(
		"SEARCH %s USING %s (%s)",
		formatExplainTableLabel(rightName, m.ref.Alias),
		joinKindLabel,
		strings.Join(conds, " AND "),
	))

	if m.onExpr != nil {
		if err := e.explainExprSubqueries(ctx, b, parentID, m.onExpr, params, cteScope); err != nil {
			return err
		}
	}
	return nil
}

// ExecuteVectorizedAsofJoin performs a high-throughput columnar point-in-time ASOF join
// (aligning each left row on equality key `leftKeyCol == rightKeyCol` with the latest right
// row satisfying `leftTs >= rightTs`, without future lookahead).
// When `leftJoin` is true, unmatched left rows are preserved with NULLs across all right columns.
func ExecuteVectorizedAsofJoin(
	leftBatches, rightBatches []*VectorizedBatch,
	leftKeyCol, leftTsCol, rightKeyCol, rightTsCol int,
	leftJoin bool,
) (*VectorizedBatch, error) {
	var leftSample, rightSample *VectorizedBatch
	totalLeftRows := 0
	totalRightRows := 0
	for _, lb := range leftBatches {
		if lb != nil {
			if leftSample == nil && len(lb.Columns) > 0 {
				leftSample = lb
			}
			totalLeftRows += lb.RowCount
		}
	}
	for _, rb := range rightBatches {
		if rb != nil {
			if rightSample == nil && len(rb.Columns) > 0 {
				rightSample = rb
			}
			totalRightRows += rb.RowCount
		}
	}
	if leftSample == nil {
		return &VectorizedBatch{}, nil
	}
	if leftKeyCol < 0 || leftKeyCol >= len(leftSample.Columns) {
		return nil, fmt.Errorf("sqlite: invalid left ASOF key column %d", leftKeyCol)
	}
	if leftTsCol < 0 || leftTsCol >= len(leftSample.Columns) {
		return nil, fmt.Errorf("sqlite: invalid left ASOF timestamp column %d", leftTsCol)
	}
	if rightSample == nil {
		if !leftJoin {
			return NewVectorizedBatch(1, nil, nil), nil
		}
		// Clone left batches into a single batch when rightSample is nil.
		names := make([]string, len(leftSample.Columns))
		kinds := make([]VectorColumnKind, len(leftSample.Columns))
		for i := range leftSample.Columns {
			names[i] = leftSample.Columns[i].Name
			kinds[i] = leftSample.Columns[i].Kind
		}
		out := NewVectorizedBatch(max(1, totalLeftRows), names, kinds)
		pos := 0
		for _, lb := range leftBatches {
			if lb == nil || lb.RowCount == 0 {
				continue
			}
			copyVectorBatchSliceRange(out, pos, lb, 0, lb.RowCount, 0)
			pos += lb.RowCount
		}
		out.RowCount = pos
		return out, nil
	}
	if rightKeyCol < 0 || rightKeyCol >= len(rightSample.Columns) {
		return nil, fmt.Errorf("sqlite: invalid right ASOF key column %d", rightKeyCol)
	}
	if rightTsCol < 0 || rightTsCol >= len(rightSample.Columns) {
		return nil, fmt.Errorf("sqlite: invalid right ASOF timestamp column %d", rightTsCol)
	}

	lKeyKind := leftSample.Columns[leftKeyCol].Kind
	rKeyKind := rightSample.Columns[rightKeyCol].Kind
	keyNumeric := (lKeyKind == VectorColInt64 || lKeyKind == VectorColFloat64) &&
		(rKeyKind == VectorColInt64 || rKeyKind == VectorColFloat64)
	if !keyNumeric && lKeyKind != rKeyKind {
		return nil, fmt.Errorf("sqlite: incompatible vectorized ASOF key column kinds %v and %v", lKeyKind, rKeyKind)
	}

	lTsKind := leftSample.Columns[leftTsCol].Kind
	rTsKind := rightSample.Columns[rightTsCol].Kind
	tsNumeric := (lTsKind == VectorColInt64 || lTsKind == VectorColFloat64) &&
		(rTsKind == VectorColInt64 || rTsKind == VectorColFloat64)
	if !tsNumeric && lTsKind != rTsKind {
		return nil, fmt.Errorf("sqlite: incompatible vectorized ASOF timestamp column kinds %v and %v", lTsKind, rTsKind)
	}

	nLeftCols := len(leftSample.Columns)
	nRightCols := len(rightSample.Columns)
	outNames := make([]string, nLeftCols+nRightCols)
	outKinds := make([]VectorColumnKind, nLeftCols+nRightCols)
	for i := 0; i < nLeftCols; i++ {
		outNames[i] = leftSample.Columns[i].Name
		outKinds[i] = leftSample.Columns[i].Kind
	}
	for i := 0; i < nRightCols; i++ {
		outNames[nLeftCols+i] = rightSample.Columns[i].Name
		outKinds[nLeftCols+i] = rightSample.Columns[i].Kind
	}

	if totalLeftRows == 0 || (totalRightRows == 0 && !leftJoin) {
		return NewVectorizedBatch(1, outNames, outKinds), nil
	}

	// Materialize compact rightFlat batch for O(1) indexed gather of matched right rows.
	rightFlat := NewVectorizedBatch(max(1, totalRightRows), outNames[nLeftCols:], outKinds[nLeftCols:])
	rPos := 0
	for _, rb := range rightBatches {
		if rb == nil || rb.RowCount == 0 {
			continue
		}
		copyVectorBatchSliceRange(rightFlat, rPos, rb, 0, rb.RowCount, 0)
		rPos += rb.RowCount
	}
	rightFlat.RowCount = rPos

	type vecAsofEntryI64 struct {
		tsI64   int64
		tsF64   float64
		tsStr   string
		flatRow int32
	}
	usePureInt64Ts := lTsKind == VectorColInt64 && rTsKind == VectorColInt64
	usePureInt64Key := lKeyKind == VectorColInt64 && rKeyKind == VectorColInt64
	usePureStrKey := lKeyKind == VectorColString && rKeyKind == VectorColString

	sortEntries := func(entries []vecAsofEntryI64) {
		if usePureInt64Ts {
			sort.Slice(entries, func(i, j int) bool {
				if entries[i].tsI64 != entries[j].tsI64 {
					return entries[i].tsI64 < entries[j].tsI64
				}
				return entries[i].flatRow < entries[j].flatRow
			})
		} else if tsNumeric {
			sort.Slice(entries, func(i, j int) bool {
				if entries[i].tsF64 != entries[j].tsF64 {
					return entries[i].tsF64 < entries[j].tsF64
				}
				return entries[i].flatRow < entries[j].flatRow
			})
		} else {
			sort.Slice(entries, func(i, j int) bool {
				if entries[i].tsStr != entries[j].tsStr {
					return entries[i].tsStr < entries[j].tsStr
				}
				return entries[i].flatRow < entries[j].flatRow
			})
		}
	}

	searchFloor := func(entries []vecAsofEntryI64, lTsI64 int64, lTsF64 float64, lTsStr string) int32 {
		P := len(entries)
		if P == 0 {
			return -1
		}
		var ub int
		if usePureInt64Ts {
			ub = sort.Search(P, func(i int) bool { return entries[i].tsI64 > lTsI64 })
		} else if tsNumeric {
			ub = sort.Search(P, func(i int) bool { return entries[i].tsF64 > lTsF64 })
		} else {
			ub = sort.Search(P, func(i int) bool { return entries[i].tsStr > lTsStr })
		}
		if ub <= 0 {
			return -1
		}
		return entries[ub-1].flatRow
	}

	readRightTs := func(col *VectorColumn, r int) (int64, float64, string, bool) {
		if !col.IsValid(r) {
			return 0, 0, "", false
		}
		if usePureInt64Ts {
			return col.Int64s[r], 0, "", true
		}
		if tsNumeric {
			var f float64
			if col.Kind == VectorColInt64 {
				f = float64(col.Int64s[r])
			} else {
				f = col.Float64s[r]
			}
			if math.IsNaN(f) {
				return 0, 0, "", false
			}
			return 0, f, "", true
		}
		return 0, 0, col.Strings[r], true
	}

	var partI64 map[int64][]vecAsofEntryI64
	var partStr map[string][]vecAsofEntryI64
	var partF64 map[uint64][]vecAsofEntryI64

	if rightFlat.RowCount > 0 {
		rkCol := &rightFlat.Columns[rightKeyCol]
		rtCol := &rightFlat.Columns[rightTsCol]
		if usePureInt64Key {
			partI64 = make(map[int64][]vecAsofEntryI64, 64)
			for r := 0; r < rightFlat.RowCount; r++ {
				if !rkCol.IsValid(r) {
					continue
				}
				ti, tf, ts, okTs := readRightTs(rtCol, r)
				if !okTs {
					continue
				}
				k := rkCol.Int64s[r]
				partI64[k] = append(partI64[k], vecAsofEntryI64{tsI64: ti, tsF64: tf, tsStr: ts, flatRow: int32(r)})
			}
			for k := range partI64 {
				sortEntries(partI64[k])
			}
		} else if usePureStrKey {
			partStr = make(map[string][]vecAsofEntryI64, 64)
			for r := 0; r < rightFlat.RowCount; r++ {
				if !rkCol.IsValid(r) {
					continue
				}
				ti, tf, ts, okTs := readRightTs(rtCol, r)
				if !okTs {
					continue
				}
				k := rkCol.Strings[r]
				partStr[k] = append(partStr[k], vecAsofEntryI64{tsI64: ti, tsF64: tf, tsStr: ts, flatRow: int32(r)})
			}
			for k := range partStr {
				sortEntries(partStr[k])
			}
		} else {
			partF64 = make(map[uint64][]vecAsofEntryI64, 64)
			for r := 0; r < rightFlat.RowCount; r++ {
				if !rkCol.IsValid(r) {
					continue
				}
				var kf float64
				if rkCol.Kind == VectorColInt64 {
					kf = float64(rkCol.Int64s[r])
				} else {
					kf = rkCol.Float64s[r]
				}
				if math.IsNaN(kf) {
					continue
				}
				ti, tf, ts, okTs := readRightTs(rtCol, r)
				if !okTs {
					continue
				}
				kb := canonicalFloatBits(kf)
				partF64[kb] = append(partF64[kb], vecAsofEntryI64{tsI64: ti, tsF64: tf, tsStr: ts, flatRow: int32(r)})
			}
			for k := range partF64 {
				sortEntries(partF64[k])
			}
		}
	}

	type asofMatchRef struct {
		leftBatch int32
		leftRow   int32
		rightFlat int32 // -1 when unmatched in LEFT ASOF JOIN
	}
	matches := make([]asofMatchRef, 0, totalLeftRows)

	for bIdx, lb := range leftBatches {
		if lb == nil || lb.RowCount == 0 {
			continue
		}
		lkCol := &lb.Columns[leftKeyCol]
		ltCol := &lb.Columns[leftTsCol]
		for r := 0; r < lb.RowCount; r++ {
			var matchedRight int32 = -1
			if lkCol.IsValid(r) {
				if ti, tf, ts, okTs := readRightTs(ltCol, r); okTs {
					if usePureInt64Key {
						if entries := partI64[lkCol.Int64s[r]]; len(entries) > 0 {
							matchedRight = searchFloor(entries, ti, tf, ts)
						}
					} else if usePureStrKey {
						if entries := partStr[lkCol.Strings[r]]; len(entries) > 0 {
							matchedRight = searchFloor(entries, ti, tf, ts)
						}
					} else {
						var kf float64
						if lkCol.Kind == VectorColInt64 {
							kf = float64(lkCol.Int64s[r])
						} else {
							kf = lkCol.Float64s[r]
						}
						if !math.IsNaN(kf) {
							if entries := partF64[canonicalFloatBits(kf)]; len(entries) > 0 {
								matchedRight = searchFloor(entries, ti, tf, ts)
							}
						}
					}
				}
			}
			if matchedRight >= 0 || leftJoin {
				matches = append(matches, asofMatchRef{
					leftBatch: int32(bIdx),
					leftRow:   int32(r),
					rightFlat: matchedRight,
				})
			}
		}
	}

	out := NewVectorizedBatch(max(1, len(matches)), outNames, outKinds)
	out.RowCount = len(matches)
	if len(matches) == 0 {
		return out, nil
	}

	// Gather left columns.
	for cIdx := 0; cIdx < nLeftCols; cIdx++ {
		dst := &out.Columns[cIdx]
		switch dst.Kind {
		case VectorColInt64:
			for outRow, m := range matches {
				src := &leftBatches[m.leftBatch].Columns[cIdx]
				lr := int(m.leftRow)
				if src.IsValid(lr) {
					dst.Int64s[outRow] = src.Int64s[lr]
					dst.SetValid(outRow)
				}
			}
		case VectorColFloat64:
			for outRow, m := range matches {
				src := &leftBatches[m.leftBatch].Columns[cIdx]
				lr := int(m.leftRow)
				if src.IsValid(lr) {
					dst.Float64s[outRow] = src.Float64s[lr]
					dst.SetValid(outRow)
				}
			}
		case VectorColString:
			for outRow, m := range matches {
				src := &leftBatches[m.leftBatch].Columns[cIdx]
				lr := int(m.leftRow)
				if src.IsValid(lr) {
					dst.Strings[outRow] = src.Strings[lr]
					dst.SetValid(outRow)
				}
			}
		}
	}

	// Gather right columns (unmatched LEFT ASOF rows keep ValidBitmap bit = 0 / NULL).
	for cIdx := 0; cIdx < nRightCols; cIdx++ {
		src := &rightFlat.Columns[cIdx]
		dst := &out.Columns[nLeftCols+cIdx]
		switch dst.Kind {
		case VectorColInt64:
			for outRow, m := range matches {
				rr := int(m.rightFlat)
				if rr >= 0 && src.IsValid(rr) {
					dst.Int64s[outRow] = src.Int64s[rr]
					dst.SetValid(outRow)
				}
			}
		case VectorColFloat64:
			for outRow, m := range matches {
				rr := int(m.rightFlat)
				if rr >= 0 && src.IsValid(rr) {
					dst.Float64s[outRow] = src.Float64s[rr]
					dst.SetValid(outRow)
				}
			}
		case VectorColString:
			for outRow, m := range matches {
				rr := int(m.rightFlat)
				if rr >= 0 && src.IsValid(rr) {
					dst.Strings[outRow] = src.Strings[rr]
					dst.SetValid(outRow)
				}
			}
		}
	}

	return out, nil
}

func copyVectorBatchSliceRange(dst *VectorizedBatch, dstOffset int, src *VectorizedBatch, srcOffset int, count int, colOffset int) {
	for c := 0; c < len(src.Columns); c++ {
		sc := &src.Columns[c]
		dc := &dst.Columns[colOffset+c]
		switch sc.Kind {
		case VectorColInt64:
			copy(dc.Int64s[dstOffset:dstOffset+count], sc.Int64s[srcOffset:srcOffset+count])
		case VectorColFloat64:
			copy(dc.Float64s[dstOffset:dstOffset+count], sc.Float64s[srcOffset:srcOffset+count])
		case VectorColString:
			copy(dc.Strings[dstOffset:dstOffset+count], sc.Strings[srcOffset:srcOffset+count])
		}
		for r := 0; r < count; r++ {
			if sc.IsValid(srcOffset + r) {
				dc.SetValid(dstOffset + r)
			}
		}
	}
}
