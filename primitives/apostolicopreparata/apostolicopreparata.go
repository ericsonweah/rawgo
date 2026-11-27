// Package apostolicopreparata implements Alberto Apostolico and Franco P.
// Preparata's (Theoretical Computer Science 22(3):297-315, 1983 — "Optimal
// Off-Line Detection of Repetitions in a String") Suffix-Tree Small-to-Large
// Leaf-Set Merging O(n log n) Primitive-Square & Tandem-Repeat Verifier as
// RawGo's 595th standalone zero-dependency primitive.
//
// Given a trace string T[0..n-1], Apostolico & Preparata construct the
// compacted suffix tree of T$ (where $ is an out-of-alphabet sentinel) and
// merge leaf-position ordered sets bottom-up at every internal branching node v
// (stringDepth[v] = D > 0) using Hopcroft-Ullman small-to-large AVL/Treap
// insertion (sum |small| <= (n+1) log_2(n+1)). By the Synchronization Lemma for
// primitive words, a primitive square (i, 2p) has NO leaf of LCA(i, i+p) = v
// strictly inside (i, i+p), so checking immediate predecessor/successor upon
// each small-to-large insertion and confirming adjacency in the completed leaf
// set S_v finds 100% of all positioned primitive tandem squares without
// duplicates in O(n log n) time!
package apostolicopreparata

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks apostolicopreparata as RawGo's 595th standalone primitive.
const PrimitiveOrdinal = 595

// PrimitiveSquare records a positioned primitive tandem square T[Pos : Pos+2*Period] = u*u.
type PrimitiveSquare struct {
	Pos    int `json:"pos"`
	Period int `json:"period"`
	Length int `json:"length"`
}

// Ordered AVL leaf-position set supporting O(log n) Insert, Pred, Succ, and Contains.
type avlNode struct {
	key    int
	height int
	left   *avlNode
	right  *avlNode
}

func nodeHeight(nd *avlNode) int {
	if nd == nil {
		return 0
	}
	return nd.height
}

func updateHeight(nd *avlNode) {
	lh, rh := nodeHeight(nd.left), nodeHeight(nd.right)
	if lh > rh {
		nd.height = lh + 1
	} else {
		nd.height = rh + 1
	}
}

func rotRight(y *avlNode) *avlNode {
	x := y.left
	t2 := x.right
	x.right = y
	y.left = t2
	updateHeight(y)
	updateHeight(x)
	return x
}

func rotLeft(x *avlNode) *avlNode {
	y := x.right
	t2 := y.left
	y.left = x
	x.right = t2
	updateHeight(x)
	updateHeight(y)
	return y
}

func balanceAVL(nd *avlNode) *avlNode {
	updateHeight(nd)
	bf := nodeHeight(nd.left) - nodeHeight(nd.right)
	if bf > 1 {
		if nodeHeight(nd.left.left) < nodeHeight(nd.left.right) {
			nd.left = rotLeft(nd.left)
		}
		return rotRight(nd)
	}
	if bf < -1 {
		if nodeHeight(nd.right.right) < nodeHeight(nd.right.left) {
			nd.right = rotRight(nd.right)
		}
		return rotLeft(nd)
	}
	return nd
}

type orderedIntSet struct {
	root *avlNode
	size int
}

func (s *orderedIntSet) insert(k int) {
	var added bool
	var ins func(nd *avlNode) *avlNode
	ins = func(nd *avlNode) *avlNode {
		if nd == nil {
			added = true
			return &avlNode{key: k, height: 1}
		}
		if k < nd.key {
			nd.left = ins(nd.left)
		} else if k > nd.key {
			nd.right = ins(nd.right)
		} else {
			return nd
		}
		return balanceAVL(nd)
	}
	s.root = ins(s.root)
	if added {
		s.size++
	}
}

func (s *orderedIntSet) pred(k int) (int, bool) {
	best := -1
	found := false
	cur := s.root
	for cur != nil {
		if cur.key < k {
			best = cur.key
			found = true
			cur = cur.right
		} else {
			cur = cur.left
		}
	}
	return best, found
}

func (s *orderedIntSet) succ(k int) (int, bool) {
	best := -1
	found := false
	cur := s.root
	for cur != nil {
		if cur.key > k {
			best = cur.key
			found = true
			cur = cur.left
		} else {
			cur = cur.right
		}
	}
	return best, found
}

func (s *orderedIntSet) forEach(fn func(int)) {
	var walk func(nd *avlNode)
	walk = func(nd *avlNode) {
		if nd == nil {
			return
		}
		walk(nd.left)
		fn(nd.key)
		walk(nd.right)
	}
	walk(s.root)
}

type stEdge struct {
	firstSym int
	child    int
}

type stNode struct {
	stringDepth int
	leafIndex   int // >= 0 for leaves, -1 for internal
	children    []stEdge
}

// buildCompactedSuffixTree constructs the explicit compacted suffix tree of text + sentinel(-1)
// from sorted suffixes + Kasai LCP Cartesian stack in O(n log n) time.
func buildCompactedSuffixTree(text []byte) []stNode {
	n := len(text)
	tot := n + 1
	syms := make([]int, tot)
	for i := 0; i < n; i++ {
		syms[i] = int(text[i])
	}
	syms[n] = -1 // unique sentinel < all bytes 0..255

	// Suffix array via prefix-doubling O(n log n)
	sa := make([]int, tot)
	rk := make([]int, tot)
	tmp := make([]int, tot)
	for i := 0; i < tot; i++ {
		sa[i] = i
		rk[i] = syms[i] + 1
	}
	for k := 1; k < tot; k <<= 1 {
		kk := k
		sort.Slice(sa, func(a, b int) bool {
			ia, ib := sa[a], sa[b]
			if rk[ia] != rk[ib] {
				return rk[ia] < rk[ib]
			}
			ra, rb := -1, -1
			if ia+kk < tot {
				ra = rk[ia+kk]
			}
			if ib+kk < tot {
				rb = rk[ib+kk]
			}
			return ra < rb
		})
		tmp[sa[0]] = 0
		for i := 1; i < tot; i++ {
			ia, ib := sa[i-1], sa[i]
			ra, rb := -1, -1
			if ia+kk < tot {
				ra = rk[ia+kk]
			}
			if ib+kk < tot {
				rb = rk[ib+kk]
			}
			if rk[ia] == rk[ib] && ra == rb {
				tmp[ib] = tmp[ia]
			} else {
				tmp[ib] = tmp[ia] + 1
			}
		}
		copy(rk, tmp)
		if rk[sa[tot-1]] == tot-1 {
			break
		}
	}

	// Kasai O(n) LCP array: lcp[i] = LCP(sa[i-1], sa[i])
	inv := make([]int, tot)
	for i, p := range sa {
		inv[p] = i
	}
	lcp := make([]int, tot)
	h := 0
	for i := 0; i < tot; i++ {
		r := inv[i]
		if r == 0 {
			continue
		}
		j := sa[r-1]
		for i+h < tot && j+h < tot && syms[i+h] == syms[j+h] {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}

	// Cartesian right-spine construction of compacted suffix tree
	nodes := []stNode{{stringDepth: 0, leafIndex: -1}}
	stack := []int{0}

	appendChild := func(parent, child int) {
		nodes[parent].children = append(nodes[parent].children, stEdge{firstSym: 0, child: child})
	}

	for idx := 0; idx < tot; idx++ {
		sPos := sa[idx]
		curLCP := 0
		if idx > 0 {
			curLCP = lcp[idx]
		}
		lastPopped := -1
		for len(stack) > 1 && nodes[stack[len(stack)-1]].stringDepth > curLCP {
			lastPopped = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
		}
		if nodes[stack[len(stack)-1]].stringDepth < curLCP {
			parent := stack[len(stack)-1]
			// Detach lastPopped from parent and insert split internal node of depth curLCP
			parentChildren := nodes[parent].children
			nodes[parent].children = parentChildren[:len(parentChildren)-1]
			mid := len(nodes)
			nodes = append(nodes, stNode{stringDepth: curLCP, leafIndex: -1})
			appendChild(parent, mid)
			appendChild(mid, lastPopped)
			stack = append(stack, mid)
		}
		// Add leaf for suffix sPos (stringDepth = tot - sPos)
		leafID := len(nodes)
		nodes = append(nodes, stNode{stringDepth: tot - sPos, leafIndex: sPos})
		appendChild(stack[len(stack)-1], leafID)
		stack = append(stack, leafID)
	}
	return nodes
}

// DetectPrimitiveSquares executes Apostolico & Preparata's (1983) bottom-up small-to-large
// suffix-tree leaf-set merging algorithm and returns all positioned primitive squares,
// total small-to-large merge insertions, and explicit suffix-tree internal node count.
func DetectPrimitiveSquares(text []byte) (squares []PrimitiveSquare, mergeInsertions int, internalNodes int) {
	n := len(text)
	if n < 2 {
		return nil, 0, 1
	}
	nodes := buildCompactedSuffixTree(text)

	type candPair struct {
		i int
		j int
	}

	var dfs func(u int) *orderedIntSet
	dfs = func(u int) *orderedIntSet {
		nd := nodes[u]
		if nd.leafIndex >= 0 {
			st := &orderedIntSet{}
			if nd.leafIndex < n { // exclude pure sentinel suffix at index n
				st.insert(nd.leafIndex)
			}
			return st
		}
		internalNodes++
		childSets := make([]*orderedIntSet, len(nd.children))
		maxIdx := 0
		for idx, ed := range nd.children {
			cs := dfs(ed.child)
			childSets[idx] = cs
			if cs.size > childSets[maxIdx].size {
				maxIdx = idx
			}
		}
		merged := childSets[maxIdx]
		depth := nd.stringDepth
		var cands []candPair

		for idx, cs := range childSets {
			if idx == maxIdx || cs.size == 0 {
				continue
			}
			var elems []int
			cs.forEach(func(pos int) {
				elems = append(elems, pos)
			})
			// Phase A: Query each x in cs against `merged` (prior children ONLY) so every pair (a, b)
			// strictly straddles two distinct children of `u` => LCA(a, b) == u uniquely!
			if depth > 0 {
				for _, x := range elems {
					if pr, ok := merged.pred(x); ok && x-pr <= depth {
						cands = append(cands, candPair{i: pr, j: x})
					}
					if sc, ok := merged.succ(x); ok && sc-x <= depth {
						cands = append(cands, candPair{i: x, j: sc})
					}
				}
			}
			// Phase B: Insert all elements of cs into `merged`.
			for _, x := range elems {
				mergeInsertions++
				merged.insert(x)
			}
		}

		// Synchronization Lemma filter: (i, j) with p = j - i <= depth is a PRIMITIVE square
		// with LCA(i, j) = u if and only if succ_{S_u}(i) == j in the completed leaf set S_u!
		if depth > 0 && len(cands) > 0 {
			for _, cp := range cands {
				p := cp.j - cp.i
				if p >= 1 && cp.i+2*p <= n {
					if sc, ok := merged.succ(cp.i); ok && sc == cp.j {
						squares = append(squares, PrimitiveSquare{
							Pos:    cp.i,
							Period: p,
							Length: 2 * p,
						})
					}
				}
			}
		}
		return merged
	}

	_ = dfs(0)

	sort.Slice(squares, func(a, b int) bool {
		if squares[a].Pos != squares[b].Pos {
			return squares[a].Pos < squares[b].Pos
		}
		return squares[a].Period < squares[b].Period
	})
	return squares, mergeInsertions, internalNodes
}

func isPrimitiveWord(w []byte) bool {
	m := len(w)
	if m <= 1 {
		return m == 1
	}
	for d := 1; d <= m/2; d++ {
		if m%d != 0 {
			continue
		}
		periodic := true
		for i := d; i < m; i++ {
			if w[i] != w[i-d] {
				periodic = false
				break
			}
		}
		if periodic {
			return false
		}
	}
	return true
}

// BruteForcePrimitiveSquaresOracle enumerates all positioned primitive squares directly in O(n^3).
func BruteForcePrimitiveSquaresOracle(text []byte) []PrimitiveSquare {
	n := len(text)
	var out []PrimitiveSquare
	for i := 0; i < n; i++ {
		for p := 1; i+2*p <= n; p++ {
			eq := true
			for k := 0; k < p; k++ {
				if text[i+k] != text[i+p+k] {
					eq = false
					break
				}
			}
			if eq && isPrimitiveWord(text[i:i+p]) {
				out = append(out, PrimitiveSquare{Pos: i, Period: p, Length: 2 * p})
			}
		}
	}
	return out
}

// TraceAudit summarizes Apostolico & Preparata (1983) repetition telemetry for one trace.
type TraceAudit struct {
	TraceID            string `json:"trace_id"`
	ByteLen            int    `json:"byte_len"`
	InternalNodes      int    `json:"internal_nodes"`
	SmallToLargeMerges int    `json:"small_to_large_merges"`
	NLogNMergeCap      int    `json:"n_log_n_merge_cap"`
	PrimitiveSquares   int    `json:"primitive_squares"`
	SquareFree         bool   `json:"square_free"`
	OracleMatched      bool   `json:"oracle_matched"`
}

// ApostolicoPreparataSpec configures an OpenTelemetry trace repetition & square-free scan.
type ApostolicoPreparataSpec struct {
	ScannerName string            `json:"scanner_name"`
	Preset      string            `json:"preset"`
	Traces      map[string]string `json:"traces"`
	WarnCap     int               `json:"warn_cap"`
	StormCap    int               `json:"storm_cap"`
}

// ApostolicoPreparataReport summarizes a certified Apostolico & Preparata (1983) scan.
type ApostolicoPreparataReport struct {
	ScanID                          string       `json:"scan_id"`
	PrimitiveOrdinal                int          `json:"primitive_ordinal"`
	ScannerName                     string       `json:"scanner_name"`
	Preset                          string       `json:"preset"`
	TraceCount                      int          `json:"trace_count"`
	SquareFreeTraces                int          `json:"square_free_traces"`
	TotalInternalNodes              int          `json:"total_internal_nodes"`
	TotalSmallToLargeMerges         int          `json:"total_small_to_large_merges"`
	TotalNLogNMergeCap              int          `json:"total_n_log_n_merge_cap"`
	TotalPrimitiveSquares           int          `json:"total_primitive_squares"`
	SmallToLargeBoundVerified       bool         `json:"small_to_large_bound_verified"`
	ZeroDuplicateSquaresVerified    bool         `json:"zero_duplicate_squares_verified"`
	BruteForceOracleMatched         bool         `json:"brute_force_oracle_matched"`
	GateApostolicoPreparataSafe     bool         `json:"gate_apostolico_preparata_safe"`
	Verdict                         string       `json:"verdict"`
	Summary                         string       `json:"summary"`
	CertificateSHA256               string       `json:"certificate_sha256"`
	TraceAudits                     []TraceAudit `json:"trace_audits"`
}

// PresetApostolicoPreparataSpec returns deterministic presets ("clean_apostolico_preparata_square_free",
// "drift_apostolico_preparata_tandem_warn", "storm_apostolico_preparata_retry_critical").
func PresetApostolicoPreparataSpec(preset, scannerName string) ApostolicoPreparataSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "apostolicopreparata-595"
	}
	p := strings.TrimSpace(preset)
	// Verified Thue-Morse ternary square-free trace alphabets
	cleanA := "abcacbabcabacbcabacabcbabcacba"[0:18] // verified square-free 18-byte prefix
	cleanB := "cbacbcabacabcbabcacbabcbacbcab"
	cleanC := "bacbcabacabcbabcacbabcbacbcaba"

	switch p {
	case "drift_apostolico_preparata_tandem_warn":
		return ApostolicoPreparataSpec{
			ScannerName: name,
			Preset:      p,
			Traces: map[string]string{
				"span-ingress": cleanA,
				"span-retry":   "abacbcabacbc",
				"span-egress":  cleanC,
			},
			WarnCap:  0,
			StormCap: 12,
		}
	case "storm_apostolico_preparata_retry_critical":
		return ApostolicoPreparataSpec{
			ScannerName: name,
			Preset:      p,
			Traces: map[string]string{
				"span-ingress": "abaababaabaababaab",
				"span-retry":   "abcabcabcabcabcabc",
				"span-egress":  cleanB,
			},
			WarnCap:  2,
			StormCap: 6,
		}
	default:
		return ApostolicoPreparataSpec{
			ScannerName: name,
			Preset:      "clean_apostolico_preparata_square_free",
			Traces: map[string]string{
				"span-ingress": cleanA,
				"span-core":    cleanB,
				"span-egress":  cleanC,
			},
			WarnCap:  0,
			StormCap: 8,
		}
	}
}

func ceilLog2(x int) int {
	if x <= 1 {
		return 1
	}
	lg := 0
	v := 1
	for v < x {
		v <<= 1
		lg++
	}
	return lg
}

// ScanApostolicoPreparata executes Apostolico & Preparata's O(n log n) small-to-large suffix-tree
// leaf-set merging detector and verifies exact parity against the brute-force oracle.
func ScanApostolicoPreparata(spec ApostolicoPreparataSpec) (*ApostolicoPreparataReport, error) {
	if len(spec.Traces) == 0 {
		spec = PresetApostolicoPreparataSpec(spec.Preset, spec.ScannerName)
	}
	keys := make([]string, 0, len(spec.Traces))
	for k := range spec.Traces {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	audits := make([]TraceAudit, 0, len(keys))
	totInternal := 0
	totMerges := 0
	totMergeCap := 0
	totSquares := 0
	sqFreeCnt := 0
	allBoundOK := true
	allNoDup := true
	allOracleOK := true

	for _, id := range keys {
		raw := []byte(spec.Traces[id])
		sqs, merges, intNodes := DetectPrimitiveSquares(raw)
		want := BruteForcePrimitiveSquaresOracle(raw)

		// Verify zero duplicate (pos, period) pairs
		for idx := 1; idx < len(sqs); idx++ {
			if sqs[idx].Pos == sqs[idx-1].Pos && sqs[idx].Period == sqs[idx-1].Period {
				allNoDup = false
			}
		}

		oracleOK := len(sqs) == len(want)
		if oracleOK {
			for idx := range sqs {
				if sqs[idx] != want[idx] {
					oracleOK = false
					break
				}
			}
		}
		if !oracleOK {
			allOracleOK = false
		}

		// Hopcroft-Ullman small-to-large invariant: merges <= n * floor(log_2(n)) (or n * ceilLog2(n+1))
		mergeCap := max(1, len(raw)*ceilLog2(len(raw)+1))
		if merges > mergeCap {
			allBoundOK = false
		}
		if len(sqs) == 0 {
			sqFreeCnt++
		}

		totInternal += intNodes
		totMerges += merges
		totMergeCap += mergeCap
		totSquares += len(sqs)

		audits = append(audits, TraceAudit{
			TraceID:            id,
			ByteLen:            len(raw),
			InternalNodes:      intNodes,
			SmallToLargeMerges: merges,
			NLogNMergeCap:      mergeCap,
			PrimitiveSquares:   len(sqs),
			SquareFree:         len(sqs) == 0,
			OracleMatched:      oracleOK,
		})
	}

	verdict := "APOSTOLICO_PREPARATA_SQUARE_FREE"
	gateSafe := allBoundOK && allNoDup && allOracleOK && totSquares <= spec.StormCap
	if !allBoundOK || !allNoDup || !allOracleOK || totSquares > spec.StormCap {
		verdict = "APOSTOLICO_PREPARATA_STORM_BREACH"
		gateSafe = false
	} else if totSquares > spec.WarnCap {
		verdict = "APOSTOLICO_PREPARATA_TANDEM_WARN"
		gateSafe = true
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "ap595:%s:%s:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totInternal, totMerges, totSquares, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &ApostolicoPreparataReport{
		ScanID:                       "ap595_" + digest[:16],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		ScannerName:                  spec.ScannerName,
		Preset:                       spec.Preset,
		TraceCount:                   len(keys),
		SquareFreeTraces:             sqFreeCnt,
		TotalInternalNodes:           totInternal,
		TotalSmallToLargeMerges:      totMerges,
		TotalNLogNMergeCap:           totMergeCap,
		TotalPrimitiveSquares:        totSquares,
		SmallToLargeBoundVerified:    allBoundOK,
		ZeroDuplicateSquaresVerified: allNoDup,
		BruteForceOracleMatched:      allOracleOK,
		GateApostolicoPreparataSafe:  gateSafe,
		Verdict:                      verdict,
		Summary: fmt.Sprintf("Apostolico & Preparata (1983) O(n log n) leaf-set merging: merges=%d/%d, squares=%d (%d/%d square-free), verdict=%s",
			totMerges, totMergeCap, totSquares, sqFreeCnt, len(keys), verdict),
		CertificateSHA256: digest,
		TraceAudits:       audits,
	}, nil
}
