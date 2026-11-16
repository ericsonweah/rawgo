package ukkonen

import (
	"bytes"
	"math/bits"
	"sort"
)

// Version identifies the release version of primitives/ukkonen.
const Version = "v0.2.0"

// ============================================================================
// 1. OnlineSuffixTree: Streaming Phase-by-Phase O(N) Ukkonen Suffix Tree
// ============================================================================

type onlineEdge struct {
	ch   byte
	next int32
}

type onlineSTNode struct {
	start          int
	end            int // -1 denotes an open leaf edge whose effective end is len(buf)-1
	suffixLink     int32
	firstLeafStart int // 0-based suffix start of the earliest explicit leaf in this subtree
	depth          int // exact string depth from root (immutable for internal nodes)
	edges          []onlineEdge
}

// OnlineSuffixTree is a genuine online Ukkonen O(n) streaming suffix tree supporting
// incremental byte-by-byte and chunked extension alongside O(|P| + occ) pattern search,
// O(|V|) distinct substring counting, and longest repeated substring queries at any phase.
type OnlineSuffixTree struct {
	buf              []byte
	nodes            []onlineSTNode
	activeNode       int
	activeEdge       int
	activeLen        int
	remainder        int
	maxInternalDepth int
	maxInternalNode  int
}

// NewOnlineSuffixTree constructs an empty online streaming Ukkonen suffix tree.
func NewOnlineSuffixTree() *OnlineSuffixTree {
	t := &OnlineSuffixTree{
		nodes: make([]onlineSTNode, 1, 64),
	}
	t.nodes[0] = onlineSTNode{
		start:          -1,
		end:            -1,
		suffixLink:     -1,
		firstLeafStart: -1,
		depth:          0,
	}
	return t
}

// Len returns the number of bytes streamed into the online suffix tree so far.
func (t *OnlineSuffixTree) Len() int {
	if t == nil {
		return 0
	}
	return len(t.buf)
}

// Bytes returns a copy of all bytes streamed into the tree so far.
func (t *OnlineSuffixTree) Bytes() []byte {
	if t == nil || len(t.buf) == 0 {
		return nil
	}
	out := make([]byte, len(t.buf))
	copy(out, t.buf)
	return out
}

func (t *OnlineSuffixTree) findChild(nodeID int, ch byte) int {
	edges := t.nodes[nodeID].edges
	for i := 0; i < len(edges); i++ {
		if edges[i].ch == ch {
			return int(edges[i].next)
		}
	}
	return -1
}

func (t *OnlineSuffixTree) setChild(nodeID int, ch byte, childID int) {
	edges := t.nodes[nodeID].edges
	for i := 0; i < len(edges); i++ {
		if edges[i].ch == ch {
			edges[i].next = int32(childID)
			return
		}
	}
	t.nodes[nodeID].edges = append(edges, onlineEdge{ch: ch, next: int32(childID)})
}

func (t *OnlineSuffixTree) edgeLen(nodeID int, currentEnd int) int {
	nd := &t.nodes[nodeID]
	endIdx := nd.end
	if endIdx < 0 {
		endIdx = currentEnd
	}
	return endIdx - nd.start + 1
}

func (t *OnlineSuffixTree) allocNode(start, end, firstLeafStart, depth int) int {
	id := len(t.nodes)
	t.nodes = append(t.nodes, onlineSTNode{
		start:          start,
		end:            end,
		suffixLink:     0,
		firstLeafStart: firstLeafStart,
		depth:          depth,
	})
	return id
}

// ExtendByte appends a single byte b to the online suffix tree in O(1) amortized time
// using Ukkonen's open-leaf rule, active-point skip/count trick, and suffix links.
func (t *OnlineSuffixTree) ExtendByte(b byte) {
	pos := len(t.buf)
	t.buf = append(t.buf, b)
	t.remainder++
	lastNewNode := -1

	for t.remainder > 0 {
		if t.activeLen == 0 {
			t.activeEdge = pos
		}
		ch := t.buf[t.activeEdge]
		nextID := t.findChild(t.activeNode, ch)
		if nextID < 0 {
			suffStart := pos - t.remainder + 1
			leafID := t.allocNode(pos, -1, suffStart, 0)
			t.setChild(t.activeNode, ch, leafID)
			if lastNewNode != -1 {
				t.nodes[lastNewNode].suffixLink = int32(t.activeNode)
				lastNewNode = -1
			}
		} else {
			el := t.edgeLen(nextID, pos)
			if t.activeLen >= el {
				t.activeEdge += el
				t.activeLen -= el
				t.activeNode = nextID
				continue
			}
			if t.buf[t.nodes[nextID].start+t.activeLen] == b {
				if lastNewNode != -1 && t.activeNode != 0 {
					t.nodes[lastNewNode].suffixLink = int32(t.activeNode)
					lastNewNode = -1
				}
				t.activeLen++
				break
			}

			// Rule 2 split: split edge nextID at activeLen and attach a new open leaf.
			origStart := t.nodes[nextID].start
			origFirstLeaf := t.nodes[nextID].firstLeafStart
			splitDepth := t.nodes[t.activeNode].depth + t.activeLen
			splitID := t.allocNode(origStart, origStart+t.activeLen-1, origFirstLeaf, splitDepth)
			t.setChild(t.activeNode, ch, splitID)

			suffStart := pos - t.remainder + 1
			leafID := t.allocNode(pos, -1, suffStart, 0)
			t.nodes[nextID].start += t.activeLen
			nextChar := t.buf[t.nodes[nextID].start]

			t.setChild(splitID, nextChar, nextID)
			t.setChild(splitID, b, leafID)

			if splitDepth > t.maxInternalDepth {
				t.maxInternalDepth = splitDepth
				t.maxInternalNode = splitID
			}

			if lastNewNode != -1 {
				t.nodes[lastNewNode].suffixLink = int32(splitID)
			}
			lastNewNode = splitID
		}

		t.remainder--
		if t.activeNode == 0 && t.activeLen > 0 {
			t.activeLen--
			t.activeEdge = pos - t.remainder + 1
		} else if t.activeNode != 0 {
			t.activeNode = int(t.nodes[t.activeNode].suffixLink)
		}
	}
}

// ExtendBytes streams all bytes of p into the online suffix tree in O(|p|) amortized time.
func (t *OnlineSuffixTree) ExtendBytes(p []byte) {
	for i := 0; i < len(p); i++ {
		t.ExtendByte(p[i])
	}
}

func (t *OnlineSuffixTree) matchLocus(pattern []byte) (nodeID int, ok bool) {
	if t == nil || len(pattern) > len(t.buf) {
		return -1, false
	}
	if len(pattern) == 0 {
		return 0, true
	}
	n := len(t.buf)
	curr := 0
	i := 0
	for i < len(pattern) {
		nextID := t.findChild(curr, pattern[i])
		if nextID < 0 {
			return -1, false
		}
		nd := &t.nodes[nextID]
		endIdx := nd.end
		if endIdx < 0 {
			endIdx = n - 1
		}
		el := endIdx - nd.start + 1
		for j := 0; j < el && i < len(pattern); j++ {
			if t.buf[nd.start+j] != pattern[i] {
				return -1, false
			}
			i++
		}
		curr = nextID
	}
	return curr, true
}

func (t *OnlineSuffixTree) activeWitnessLeafStart() int {
	n := len(t.buf)
	u := t.activeNode
	edge := t.activeEdge
	aLen := t.activeLen
	for aLen > 0 {
		childID := t.findChild(u, t.buf[edge])
		el := t.edgeLen(childID, n-1)
		if aLen >= el {
			edge += el
			aLen -= el
			u = childID
		} else {
			return t.nodes[childID].firstLeafStart
		}
	}
	return t.nodes[u].firstLeafStart
}

// Contains reports whether pattern occurs in the streamed byte sequence in O(|pattern|) time.
func (t *OnlineSuffixTree) Contains(pattern []byte) bool {
	if t == nil {
		return false
	}
	if len(pattern) == 0 {
		return true
	}
	_, ok := t.matchLocus(pattern)
	return ok
}

// CountOccurrences returns the exact number of (potentially overlapping) occurrences
// of pattern in the streamed bytes so far. Empty patterns return 0.
func (t *OnlineSuffixTree) CountOccurrences(pattern []byte) int {
	if t == nil || len(pattern) == 0 || len(pattern) > len(t.buf) {
		return 0
	}
	locus, ok := t.matchLocus(pattern)
	if !ok {
		return 0
	}
	n := len(t.buf)
	m := len(pattern)

	hasImplicit := t.remainder >= m
	var p0, limit, shift int
	if hasImplicit {
		p0 = t.activeWitnessLeafStart()
		limit = p0 + t.remainder - m
		shift = (n - t.remainder) - p0
	}

	count := 0
	var dfs func(u int)
	dfs = func(u int) {
		edges := t.nodes[u].edges
		if len(edges) == 0 {
			x := t.nodes[u].firstLeafStart
			if x >= 0 && x <= n-m {
				count++
				if hasImplicit && x >= p0 && x <= limit {
					count += (n - m - x) / shift
				}
			}
			return
		}
		for i := 0; i < len(edges); i++ {
			dfs(int(edges[i].next))
		}
	}
	dfs(locus)
	return count
}

// FindAllOccurrences returns all sorted 0-based start offsets of pattern in the
// streamed bytes in O(|pattern| + occ * log(occ)) time. Empty patterns return nil.
func (t *OnlineSuffixTree) FindAllOccurrences(pattern []byte) []int {
	if t == nil || len(pattern) == 0 || len(pattern) > len(t.buf) {
		return nil
	}
	locus, ok := t.matchLocus(pattern)
	if !ok {
		return nil
	}
	n := len(t.buf)
	m := len(pattern)

	hasImplicit := t.remainder >= m
	var p0, limit, shift int
	if hasImplicit {
		p0 = t.activeWitnessLeafStart()
		limit = p0 + t.remainder - m
		shift = (n - t.remainder) - p0
	}

	var out []int
	var dfs func(u int)
	dfs = func(u int) {
		edges := t.nodes[u].edges
		if len(edges) == 0 {
			x := t.nodes[u].firstLeafStart
			if x >= 0 && x <= n-m {
				out = append(out, x)
				if hasImplicit && x >= p0 && x <= limit {
					for cur := x + shift; cur <= n-m; cur += shift {
						out = append(out, cur)
					}
				}
			}
			return
		}
		for i := 0; i < len(edges); i++ {
			dfs(int(edges[i].next))
		}
	}
	dfs(locus)
	sort.Ints(out)
	return out
}

// DistinctSubstringCount returns the exact count of distinct non-empty substrings
// in the streamed text so far, computed in O(|V|) time by summing edge lengths
// without enumerating substrings.
func (t *OnlineSuffixTree) DistinctSubstringCount() int64 {
	if t == nil || len(t.buf) == 0 {
		return 0
	}
	lastIdx := len(t.buf) - 1
	var total int64
	for id := 1; id < len(t.nodes); id++ {
		nd := &t.nodes[id]
		endIdx := nd.end
		if endIdx < 0 {
			endIdx = lastIdx
		}
		if endIdx >= nd.start {
			total += int64(endIdx - nd.start + 1)
		}
	}
	return total
}

// LongestRepeatedSubstring returns the longest substring that appears at least twice
// in the streamed bytes so far (breaking ties lexicographically). Returns nil if none.
func (t *OnlineSuffixTree) LongestRepeatedSubstring() []byte {
	if t == nil || len(t.buf) < 2 {
		return nil
	}
	bestLen := t.remainder
	var bestSlice []byte
	if bestLen > 0 {
		bestSlice = t.buf[len(t.buf)-bestLen:]
	}

	if t.maxInternalDepth >= bestLen && t.maxInternalDepth > 0 {
		targetDepth := t.maxInternalDepth
		if targetDepth > bestLen {
			bestLen = targetDepth
			bestSlice = nil
		}
		for id := 1; id < len(t.nodes); id++ {
			nd := &t.nodes[id]
			if nd.end >= 0 && nd.depth == bestLen {
				endExcl := nd.end + 1
				cand := t.buf[endExcl-bestLen : endExcl]
				if bestSlice == nil || bytes.Compare(cand, bestSlice) < 0 {
					bestSlice = cand
				}
			}
		}
	}

	if bestLen == 0 || len(bestSlice) == 0 {
		return nil
	}
	out := make([]byte, len(bestSlice))
	copy(out, bestSlice)
	return out
}

// ============================================================================
// 2. GeneralizedSuffixTree: Multi-Document Suffix Tree (D >= 2)
// ============================================================================

// MaximalRepeat represents a left- and right-maximal repeated substring across the corpus.
type MaximalRepeat struct {
	Substring     []byte `json:"substring"`
	Length        int    `json:"length"`
	TotalCount    int    `json:"total_count"`
	DocumentCount int    `json:"document_count"`
	DocIDs        []int  `json:"doc_ids"`
}

type gstEdge struct {
	sym  int32 // 0..255 byte or >= 256 per-document terminal sentinel
	next int32
}

type gstNode struct {
	start       int
	end         *int
	suffixLink  int32
	edges       []gstEdge
	stringDepth int   // byte depth excluding terminal sentinel
	sampleDoc   int   // one document ID containing this node's path
	sampleStart int   // 0-based start offset in docs[sampleDoc]
	leafCount   int   // total suffix leaves in subtree (excluding root empty-doc sentinels)
	leftDiverse bool  // Gusfield left-maximality flag
	leftSym     int32 // shared preceding byte (0..255) or unique doc-start sentinel (-1 - docID)
}

// GeneralizedSuffixTree indexes D >= 2 byte/string documents in a single compressed
// suffix tree with unique terminal sentinels and bottom-up bitset propagation.
type GeneralizedSuffixTree struct {
	docs      [][]byte
	seq       []int32
	nodes     []gstNode
	maskWords int
	docMasks  []uint64 // flat [len(nodes) * maskWords] bitsets of document membership
}

// BuildGeneralizedSuffixTreeStrings constructs a GeneralizedSuffixTree from string documents.
func BuildGeneralizedSuffixTreeStrings(docs []string) (*GeneralizedSuffixTree, error) {
	if len(docs) == 0 {
		return nil, ErrEmptyInput
	}
	rawDocs := make([][]byte, len(docs))
	for i, s := range docs {
		rawDocs[i] = []byte(s)
	}
	return BuildGeneralizedSuffixTree(rawDocs)
}

// BuildGeneralizedSuffixTree constructs a multi-document GeneralizedSuffixTree in O(sum |D_i|)
// using Ukkonen's online construction over unique integer sentinels + bottom-up bitmask propagation.
func BuildGeneralizedSuffixTree(docs [][]byte) (*GeneralizedSuffixTree, error) {
	if len(docs) == 0 {
		return nil, ErrEmptyInput
	}

	numDocs := len(docs)
	copiedDocs := make([][]byte, numDocs)
	totalSyms := 0
	for d, doc := range docs {
		cp := make([]byte, len(doc))
		copy(cp, doc)
		copiedDocs[d] = cp
		totalSyms += len(doc) + 1
	}

	seq := make([]int32, 0, totalSyms)
	posDocID := make([]int, totalSyms)
	posOffsetInDoc := make([]int, totalSyms)
	docSentinelIdx := make([]int, numDocs)

	idx := 0
	for d, doc := range copiedDocs {
		for off, b := range doc {
			seq = append(seq, int32(b))
			posDocID[idx] = d
			posOffsetInDoc[idx] = off
			idx++
		}
		sentinel := int32(256 + d)
		seq = append(seq, sentinel)
		posDocID[idx] = d
		posOffsetInDoc[idx] = len(doc)
		docSentinelIdx[d] = idx
		idx++
	}

	n := len(seq)
	rootEnd := -1
	nodes := make([]gstNode, 1, 2*n+1)
	nodes[0] = gstNode{
		start:      -1,
		end:        &rootEnd,
		suffixLink: -1,
		sampleDoc:  -1,
	}

	findEdge := func(u int, sym int32) int {
		edges := nodes[u].edges
		for i := 0; i < len(edges); i++ {
			if edges[i].sym == sym {
				return int(edges[i].next)
			}
		}
		return -1
	}

	setEdge := func(u int, sym int32, child int) {
		edges := nodes[u].edges
		for i := 0; i < len(edges); i++ {
			if edges[i].sym == sym {
				edges[i].next = int32(child)
				return
			}
		}
		nodes[u].edges = append(edges, gstEdge{sym: sym, next: int32(child)})
	}

	allocNode := func(start int, end *int) int {
		id := len(nodes)
		nodes = append(nodes, gstNode{
			start:      start,
			end:        end,
			suffixLink: 0,
			sampleDoc:  -1,
		})
		return id
	}

	edgeLen := func(id int) int {
		return *(nodes[id].end) - nodes[id].start + 1
	}

	leafEnd := -1
	activeNode := 0
	activeEdge := -1
	activeLen := 0
	remainder := 0

	for pos := 0; pos < n; pos++ {
		leafEnd = pos
		remainder++
		lastNewNode := -1

		for remainder > 0 {
			if activeLen == 0 {
				activeEdge = pos
			}
			sym := seq[activeEdge]
			nextID := findEdge(activeNode, sym)
			if nextID < 0 {
				leafID := allocNode(pos, &leafEnd)
				setEdge(activeNode, sym, leafID)
				if lastNewNode != -1 {
					nodes[lastNewNode].suffixLink = int32(activeNode)
					lastNewNode = -1
				}
			} else {
				el := edgeLen(nextID)
				if activeLen >= el {
					activeEdge += el
					activeLen -= el
					activeNode = nextID
					continue
				}
				if seq[nodes[nextID].start+activeLen] == seq[pos] {
					if lastNewNode != -1 && activeNode != 0 {
						nodes[lastNewNode].suffixLink = int32(activeNode)
						lastNewNode = -1
					}
					activeLen++
					break
				}

				splitEnd := nodes[nextID].start + activeLen - 1
				splitID := allocNode(nodes[nextID].start, &splitEnd)
				setEdge(activeNode, sym, splitID)

				leafID := allocNode(pos, &leafEnd)
				nodes[nextID].start += activeLen
				setEdge(splitID, seq[nodes[nextID].start], nextID)
				setEdge(splitID, seq[pos], leafID)

				if lastNewNode != -1 {
					nodes[lastNewNode].suffixLink = int32(splitID)
				}
				lastNewNode = splitID
			}

			remainder--
			if activeNode == 0 && activeLen > 0 {
				activeLen--
				activeEdge = pos - remainder + 1
			} else if activeNode != 0 {
				activeNode = int(nodes[activeNode].suffixLink)
			}
		}
	}

	// Sort outgoing edges per node for deterministic traversal and fast binary search on large fanout.
	for u := range nodes {
		if len(nodes[u].edges) > 1 {
			sort.Slice(nodes[u].edges, func(i, j int) bool {
				return nodes[u].edges[i].sym < nodes[u].edges[j].sym
			})
		}
	}

	maskWords := (numDocs + 63) / 64
	if maskWords < 1 {
		maskWords = 1
	}
	docMasks := make([]uint64, len(nodes)*maskWords)

	// Clamp each leaf's end pointer to its own document's sentinel so no leaf crosses
	// document boundaries, and propagate document bitmasks, occurrence counts, and
	// Gusfield left-diversity bottom-up in O(|V| * ceil(D/64)).
	docEndPtrs := make([]int, numDocs)
	for d := 0; d < numDocs; d++ {
		docEndPtrs[d] = docSentinelIdx[d]
	}

	var annotate func(u int, rawDepth int)
	annotate = func(u int, rawDepth int) {
		edges := nodes[u].edges
		if len(edges) == 0 {
			// Leaf: rawDepth using global leafEnd (n-1) gives suffixStart = n - rawDepth.
			suffStart := n - rawDepth
			docID := posDocID[suffStart]
			offInDoc := posOffsetInDoc[suffStart]
			nodes[u].end = &docEndPtrs[docID]

			// Exclude pure sentinel leaf directly under root (represents empty suffix at end of doc).
			strLen := len(copiedDocs[docID]) - offInDoc
			nodes[u].stringDepth = strLen
			nodes[u].sampleDoc = docID
			nodes[u].sampleStart = offInDoc
			if strLen > 0 {
				nodes[u].leafCount = 1
				docMasks[u*maskWords+(docID/64)] |= uint64(1) << (uint(docID) % 64)
				if offInDoc == 0 {
					nodes[u].leftSym = int32(-1 - docID)
				} else {
					nodes[u].leftSym = int32(copiedDocs[docID][offInDoc-1])
				}
			} else {
				// Pure sentinel leaf at root has 0 non-sentinel characters; mark docMask only on root if needed.
				nodes[u].leafCount = 0
				nodes[u].leftSym = int32(-1 - docID)
			}
			return
		}

		nodes[u].stringDepth = rawDepth
		hasFirstValidChild := false
		uBase := u * maskWords

		for i := 0; i < len(edges); i++ {
			v := int(edges[i].next)
			vRawLen := *(nodes[v].end) - nodes[v].start + 1
			annotate(v, rawDepth+vRawLen)

			if nodes[v].leafCount == 0 {
				continue
			}
			nodes[u].leafCount += nodes[v].leafCount
			vBase := v * maskWords
			for w := 0; w < maskWords; w++ {
				docMasks[uBase+w] |= docMasks[vBase+w]
			}
			if !hasFirstValidChild {
				hasFirstValidChild = true
				nodes[u].sampleDoc = nodes[v].sampleDoc
				nodes[u].sampleStart = nodes[v].sampleStart
				nodes[u].leftDiverse = nodes[v].leftDiverse
				nodes[u].leftSym = nodes[v].leftSym
			} else {
				if nodes[v].leftDiverse || nodes[v].leftSym != nodes[u].leftSym {
					nodes[u].leftDiverse = true
				}
			}
		}
	}
	annotate(0, 0)

	return &GeneralizedSuffixTree{
		docs:      copiedDocs,
		seq:       seq,
		nodes:     nodes,
		maskWords: maskWords,
		docMasks:  docMasks,
	}, nil
}

// NumDocuments returns the number of documents indexed in the generalized suffix tree.
func (gst *GeneralizedSuffixTree) NumDocuments() int {
	if gst == nil {
		return 0
	}
	return len(gst.docs)
}

func (gst *GeneralizedSuffixTree) findByteChild(u int, b byte) int {
	target := int32(b)
	edges := gst.nodes[u].edges
	lo, hi := 0, len(edges)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if edges[mid].sym < target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(edges) && edges[lo].sym == target {
		return int(edges[lo].next)
	}
	return -1
}

func (gst *GeneralizedSuffixTree) nodeDocCount(u int) int {
	base := u * gst.maskWords
	cnt := 0
	for w := 0; w < gst.maskWords; w++ {
		cnt += bits.OnesCount64(gst.docMasks[base+w])
	}
	return cnt
}

func (gst *GeneralizedSuffixTree) extractDocIDs(u int) []int {
	base := u * gst.maskWords
	var out []int
	for w := 0; w < gst.maskWords; w++ {
		word := gst.docMasks[base+w]
		for word != 0 {
			tz := bits.TrailingZeros64(word)
			docID := w*64 + tz
			if docID < len(gst.docs) {
				out = append(out, docID)
			}
			word &= word - 1
		}
	}
	return out
}

func (gst *GeneralizedSuffixTree) nodeSubstring(u int) []byte {
	nd := &gst.nodes[u]
	if nd.stringDepth <= 0 || nd.sampleDoc < 0 {
		return nil
	}
	doc := gst.docs[nd.sampleDoc]
	return doc[nd.sampleStart : nd.sampleStart+nd.stringDepth]
}

// LongestCommonSubstringK returns the exact longest substring occurring in at least
// minDocs distinct documents (breaking ties lexicographically) along with the sorted
// 0-based document IDs containing that substring.
func (gst *GeneralizedSuffixTree) LongestCommonSubstringK(minDocs int) (substr []byte, docIDs []int) {
	if gst == nil || minDocs <= 0 || minDocs > len(gst.docs) {
		return nil, nil
	}

	bestLen := 0
	bestNode := -1
	var bestSlice []byte

	for u := 1; u < len(gst.nodes); u++ {
		nd := &gst.nodes[u]
		if nd.stringDepth == 0 || nd.leafCount == 0 {
			continue
		}
		if nd.stringDepth < bestLen {
			continue
		}
		dc := gst.nodeDocCount(u)
		if dc < minDocs {
			continue
		}
		cand := gst.nodeSubstring(u)
		if nd.stringDepth > bestLen || (nd.stringDepth == bestLen && bytes.Compare(cand, bestSlice) < 0) {
			bestLen = nd.stringDepth
			bestNode = u
			bestSlice = cand
		}
	}

	if bestNode < 0 || bestLen == 0 {
		// If minDocs <= number of documents and every document is empty (or no non-empty common substring exists):
		return nil, nil
	}

	cp := make([]byte, len(bestSlice))
	copy(cp, bestSlice)
	return cp, gst.extractDocIDs(bestNode)
}

// DocumentFrequency returns the exact number and sorted 0-based indices of documents
// containing pattern in O(|pattern| + D/64) time.
func (gst *GeneralizedSuffixTree) DocumentFrequency(pattern []byte) (docCount int, docIDs []int) {
	if gst == nil {
		return 0, nil
	}
	if len(pattern) == 0 {
		ids := make([]int, len(gst.docs))
		for i := range ids {
			ids[i] = i
		}
		return len(ids), ids
	}

	curr := 0
	i := 0
	for i < len(pattern) {
		nextID := gst.findByteChild(curr, pattern[i])
		if nextID < 0 {
			return 0, nil
		}
		nd := &gst.nodes[nextID]
		el := *(nd.end) - nd.start + 1
		for j := 0; j < el && i < len(pattern); j++ {
			sym := gst.seq[nd.start+j]
			if sym != int32(pattern[i]) {
				return 0, nil
			}
			i++
		}
		curr = nextID
	}

	ids := gst.extractDocIDs(curr)
	return len(ids), ids
}

// MaximalRepeats returns all left- and right-maximal repeated substrings of length >= minLen
// across the document collection in O(|V|) bottom-up propagation time, sorted by length DESC
// then lexicographically ASC.
func (gst *GeneralizedSuffixTree) MaximalRepeats(minLen int) []MaximalRepeat {
	if gst == nil {
		return nil
	}
	if minLen < 1 {
		minLen = 1
	}

	var out []MaximalRepeat
	for u := 1; u < len(gst.nodes); u++ {
		nd := &gst.nodes[u]
		// A substring is right-maximal iff u is an internal node (len(edges) > 0) with >= 2 valid suffix leaves,
		// and left-maximal iff nd.leftDiverse is true.
		if len(nd.edges) == 0 || nd.leafCount < 2 || nd.stringDepth < minLen || !nd.leftDiverse {
			continue
		}
		raw := gst.nodeSubstring(u)
		cp := make([]byte, len(raw))
		copy(cp, raw)
		ids := gst.extractDocIDs(u)
		out = append(out, MaximalRepeat{
			Substring:     cp,
			Length:        nd.stringDepth,
			TotalCount:    nd.leafCount,
			DocumentCount: len(ids),
			DocIDs:        ids,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Length != out[j].Length {
			return out[i].Length > out[j].Length
		}
		return bytes.Compare(out[i].Substring, out[j].Substring) < 0
	})
	return out
}
