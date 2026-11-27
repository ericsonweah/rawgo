package aho

import (
	"errors"
	"io"
)

// Version identifies the release version of primitives/aho.
const Version = "v0.2.0"

const (
	matchFlagBit      uint32 = 1 << 31
	stateIndexMask    uint32 = (1 << 31) - 1
	maxDenseDFAStates        = 32768
)

// CompiledDoubleArrayAC is a cache-contiguous, flat-slice compiled Aho-Corasick
// multi-pattern automaton backed by Aoe (1989) Double-Array BASE/CHECK/FAIL/DICT
// flat state tables and a branch-minimal compiled DFA transition table.
type CompiledDoubleArrayAC struct {
	patternStrings  []string
	patternLens     []int32
	numStates       int
	base            []int32  // Double-Array BASE table
	check           []int32  // Double-Array CHECK table (-1 = free, -2 = root 0, >=0 = parent DA state)
	fail            []int32  // BFS failure link in DA state space
	dictLink        []int32  // dictionary suffix link to nearest output-bearing fail ancestor (-1 if none)
	outStart        []int32  // start offset in outPatIdx for patterns ending at this DA state
	outLen          []int32  // number of patterns ending directly at this DA state
	outPatIdx       []int32  // flat contiguous pattern index list
	stateMatchTotal []int32  // precomputed total overlapping match count at each DA state (including dictLink chain)
	dfaTrans        []uint32 // flat [daSize * 256] compiled next-state + matchFlagBit table (when daSize <= maxDenseDFAStates)
}

type rawTrieEdge struct {
	b     byte
	child int
}

type rawTrieNode struct {
	edges   []rawTrieEdge // kept sorted by byte b
	outputs []int32
	daSlot  int32
}

// CompileDoubleArrayACStrings compiles string patterns into a flat Double-Array Aho-Corasick DFA.
func CompileDoubleArrayACStrings(patterns []string) (*CompiledDoubleArrayAC, error) {
	if len(patterns) == 0 {
		return nil, errors.New("aho: patterns must be non-empty")
	}
	raw := make([][]byte, len(patterns))
	for i, s := range patterns {
		if len(s) == 0 {
			return nil, errors.New("aho: empty pattern is not allowed")
		}
		raw[i] = []byte(s)
	}
	return CompileDoubleArrayAC(raw)
}

// CompileDoubleArrayAC compiles byte-slice patterns into a flat Double-Array Aho-Corasick DFA.
func CompileDoubleArrayAC(patterns [][]byte) (*CompiledDoubleArrayAC, error) {
	if len(patterns) == 0 {
		return nil, errors.New("aho: patterns must be non-empty")
	}

	patStrings := make([]string, len(patterns))
	patLens := make([]int32, len(patterns))
	trie := make([]rawTrieNode, 1, len(patterns)*4+1)

	findOrAddTrieChild := func(u int, b byte) int {
		edges := trie[u].edges
		lo, hi := 0, len(edges)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if edges[mid].b < b {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo < len(edges) && edges[lo].b == b {
			return edges[lo].child
		}
		childID := len(trie)
		trie = append(trie, rawTrieNode{})
		edges = append(edges, rawTrieEdge{})
		copy(edges[lo+1:], edges[lo:])
		edges[lo] = rawTrieEdge{b: b, child: childID}
		trie[u].edges = edges
		return childID
	}

	for idx, p := range patterns {
		if len(p) == 0 {
			return nil, errors.New("aho: empty pattern is not allowed")
		}
		patStrings[idx] = string(p)
		patLens[idx] = int32(len(p))
		u := 0
		for i := 0; i < len(p); i++ {
			u = findOrAddTrieChild(u, p[i])
		}
		trie[u].outputs = append(trie[u].outputs, int32(idx))
	}

	numTrieNodes := len(trie)

	// Build conflict-free Aoe Double-Array BASE / CHECK tables via BFS over trie.
	initCap := numTrieNodes*2 + 512
	base := make([]int32, initCap)
	check := make([]int32, initCap)
	for i := range check {
		check[i] = -1
	}

	ensureCap := func(minLen int) {
		if minLen <= len(check) {
			return
		}
		newCap := len(check) * 2
		if newCap < minLen+256 {
			newCap = minLen + 256
		}
		newBase := make([]int32, newCap)
		copy(newBase, base)
		base = newBase

		newCheck := make([]int32, newCap)
		copy(newCheck, check)
		for i := len(check); i < newCap; i++ {
			newCheck[i] = -1
		}
		check = newCheck
	}

	// Root occupies DA slot 0 with sentinel check[0] = -2.
	check[0] = -2
	trie[0].daSlot = 0
	maxUsedSlot := 0
	firstFree := 1

	bfsOrder := make([]int, 0, numTrieNodes)
	bfsOrder = append(bfsOrder, 0)

	for head := 0; head < len(bfsOrder); head++ {
		u := bfsOrder[head]
		edges := trie[u].edges
		if len(edges) == 0 {
			continue
		}
		daParent := trie[u].daSlot
		firstByte := int(edges[0].b)

		for firstFree < len(check) && check[firstFree] != -1 {
			firstFree++
		}

		var chosenBase int
		for candSlot := firstFree; ; candSlot++ {
			ensureCap(candSlot + 257)
			if check[candSlot] != -1 {
				continue
			}
			bVal := candSlot - firstByte
			if bVal+firstByte < 1 {
				continue
			}
			ensureCap(bVal + 256)
			conflict := false
			for i := 1; i < len(edges); i++ {
				if check[bVal+int(edges[i].b)] != -1 {
					conflict = true
					break
				}
			}
			if !conflict {
				chosenBase = bVal
				break
			}
		}

		base[daParent] = int32(chosenBase)
		for _, e := range edges {
			slot := chosenBase + int(e.b)
			check[slot] = daParent
			trie[e.child].daSlot = int32(slot)
			if slot > maxUsedSlot {
				maxUsedSlot = slot
			}
			bfsOrder = append(bfsOrder, e.child)
		}
	}

	daSize := maxUsedSlot + 1
	base = base[:daSize]
	check = check[:daSize]
	fail := make([]int32, daSize)
	dictLink := make([]int32, daSize)
	for i := range dictLink {
		dictLink[i] = -1
	}
	outStart := make([]int32, daSize)
	outLen := make([]int32, daSize)
	stateMatchTotal := make([]int32, daSize)

	totalOuts := 0
	for _, u := range bfsOrder {
		totalOuts += len(trie[u].outputs)
	}
	outPatIdx := make([]int32, 0, totalOuts)

	for _, u := range bfsOrder {
		if len(trie[u].outputs) > 0 {
			slot := trie[u].daSlot
			outStart[slot] = int32(len(outPatIdx))
			outLen[slot] = int32(len(trie[u].outputs))
			outPatIdx = append(outPatIdx, trie[u].outputs...)
		}
	}

	daStepTrieOnly := func(s int32, b byte) int32 {
		t := int(base[s]) + int(b)
		if t >= 1 && t < daSize && check[t] == s {
			return int32(t)
		}
		return -1
	}

	daStepFail := func(s int32, b byte) int32 {
		cur := s
		for {
			if next := daStepTrieOnly(cur, b); next >= 0 {
				return next
			}
			if cur == 0 {
				return 0
			}
			cur = fail[cur]
		}
	}

	// Compute FAIL, DICT_LINK, and total overlapping match counts in BFS depth order.
	for _, u := range bfsOrder {
		daU := trie[u].daSlot
		for _, e := range trie[u].edges {
			daV := trie[e.child].daSlot
			if daU == 0 {
				fail[daV] = 0
				dictLink[daV] = -1
			} else {
				fl := daStepFail(fail[daU], e.b)
				fail[daV] = fl
				if outLen[fl] > 0 {
					dictLink[daV] = fl
				} else {
					dictLink[daV] = dictLink[fl]
				}
			}
			fl := fail[daV]
			stateMatchTotal[daV] = outLen[daV] + stateMatchTotal[fl]
		}
	}

	compiled := &CompiledDoubleArrayAC{
		patternStrings:  patStrings,
		patternLens:     patLens,
		numStates:       numTrieNodes,
		base:            base,
		check:           check,
		fail:            fail,
		dictLink:        dictLink,
		outStart:        outStart,
		outLen:          outLen,
		outPatIdx:       outPatIdx,
		stateMatchTotal: stateMatchTotal,
	}

	// Materialize flat cache-contiguous [daSize * 256] DFA table with high-bit match tagging
	// whenever daSize fits comfortably in cacheable memory.
	if daSize <= maxDenseDFAStates {
		trans := make([]uint32, daSize*256)
		// Root row (state 0)
		for c := 0; c < 256; c++ {
			next := daStepTrieOnly(0, byte(c))
			if next < 0 {
				next = 0
			}
			entry := uint32(next)
			if stateMatchTotal[next] > 0 {
				entry |= matchFlagBit
			}
			trans[c] = entry
		}
		// Remaining active trie states in BFS order (guaranteed fail[daU] already initialized!)
		for idx := 1; idx < len(bfsOrder); idx++ {
			daU := int(trie[bfsOrder[idx]].daSlot)
			fl := int(fail[daU])
			copy(trans[daU*256:(daU+1)*256], trans[fl*256:(fl+1)*256])
			for _, e := range trie[bfsOrder[idx]].edges {
				daV := uint32(trie[e.child].daSlot)
				if stateMatchTotal[daV] > 0 {
					daV |= matchFlagBit
				}
				trans[daU*256+int(e.b)] = daV
			}
		}
		compiled.dfaTrans = trans
	}

	return compiled, nil
}

// NumPatterns returns the number of compiled dictionary patterns.
func (c *CompiledDoubleArrayAC) NumPatterns() int {
	if c == nil {
		return 0
	}
	return len(c.patternStrings)
}

// NumStates returns the number of active Aho-Corasick trie states.
func (c *CompiledDoubleArrayAC) NumStates() int {
	if c == nil {
		return 0
	}
	return c.numStates
}

// DoubleArraySize returns the number of slots in the flat BASE/CHECK arrays.
func (c *CompiledDoubleArrayAC) DoubleArraySize() int {
	if c == nil {
		return 0
	}
	return len(c.base)
}

// StepDoubleArray advances one byte from state using the BASE/CHECK/FAIL Double-Array tables directly.
func (c *CompiledDoubleArrayAC) StepDoubleArray(state int32, b byte) int32 {
	daLen := len(c.check)
	cur := state
	for {
		t := int(c.base[cur]) + int(b)
		if t >= 1 && t < daLen && c.check[t] == cur {
			return int32(t)
		}
		if cur == 0 {
			return 0
		}
		cur = c.fail[cur]
	}
}

// ContainsAny reports whether any compiled pattern occurs in text with 0 heap allocations.
func (c *CompiledDoubleArrayAC) ContainsAny(text []byte) bool {
	if c == nil || len(text) == 0 {
		return false
	}
	if len(c.dfaTrans) > 0 {
		var state uint32
		trans := c.dfaTrans
		for i := 0; i < len(text); i++ {
			entry := trans[(state<<8)|uint32(text[i])]
			if entry >= matchFlagBit {
				return true
			}
			state = entry
		}
		return false
	}

	var state int32
	for i := 0; i < len(text); i++ {
		state = c.StepDoubleArray(state, text[i])
		if c.stateMatchTotal[state] > 0 {
			return true
		}
	}
	return false
}

// CountAll returns the total count of all overlapping pattern matches in text in O(|text|) time
// and 0 heap allocations.
func (c *CompiledDoubleArrayAC) CountAll(text []byte) int {
	if c == nil || len(text) == 0 {
		return 0
	}
	total := 0
	counts := c.stateMatchTotal
	if len(c.dfaTrans) > 0 {
		var state uint32
		trans := c.dfaTrans
		for i := 0; i < len(text); i++ {
			entry := trans[(state<<8)|uint32(text[i])]
			if entry >= matchFlagBit {
				state = entry & stateIndexMask
				total += int(counts[state])
			} else {
				state = entry
			}
		}
		return total
	}

	var state int32
	for i := 0; i < len(text); i++ {
		state = c.StepDoubleArray(state, text[i])
		total += int(counts[state])
	}
	return total
}

func (c *CompiledDoubleArrayAC) emitMatchesAt(state int32, endOffset int, fn func(match Match) bool) (emitted int, keepGoing bool) {
	for cur := state; cur > 0; cur = c.dictLink[cur] {
		cnt := int(c.outLen[cur])
		if cnt > 0 {
			startIdx := int(c.outStart[cur])
			for k := 0; k < cnt; k++ {
				patIdx := int(c.outPatIdx[startIdx+k])
				pLen := int(c.patternLens[patIdx])
				emitted++
				if fn != nil {
					if !fn(Match{
						PatternIndex: patIdx,
						Pattern:      c.patternStrings[patIdx],
						Start:        endOffset - pLen,
						End:          endOffset,
					}) {
						return emitted, false
					}
				}
			}
		}
	}
	return emitted, true
}

// ScanCallback scans text in O(N + Z) time with 0 heap allocations, invoking fn for every
// match in discovery order. Returning false from fn stops the scan immediately.
// Returns the number of matches delivered to fn.
func (c *CompiledDoubleArrayAC) ScanCallback(text []byte, fn func(match Match) bool) int {
	if c == nil || len(text) == 0 {
		return 0
	}
	total := 0
	if len(c.dfaTrans) > 0 {
		var state uint32
		trans := c.dfaTrans
		for i := 0; i < len(text); i++ {
			entry := trans[(state<<8)|uint32(text[i])]
			if entry >= matchFlagBit {
				state = entry & stateIndexMask
				n, ok := c.emitMatchesAt(int32(state), i+1, fn)
				total += n
				if !ok {
					return total
				}
			} else {
				state = entry
			}
		}
		return total
	}

	var state int32
	for i := 0; i < len(text); i++ {
		state = c.StepDoubleArray(state, text[i])
		if c.stateMatchTotal[state] > 0 {
			n, ok := c.emitMatchesAt(state, i+1, fn)
			total += n
			if !ok {
				return total
			}
		}
	}
	return total
}

// FindAll returns all overlapping matches of compiled patterns in text.
func (c *CompiledDoubleArrayAC) FindAll(text []byte) []Match {
	cnt := c.CountAll(text)
	if cnt == 0 {
		return nil
	}
	out := make([]Match, 0, cnt)
	c.ScanCallback(text, func(m Match) bool {
		out = append(out, m)
		return true
	})
	return out
}

// FindLeftmostLongestNonOverlapping tokenizes text using POSIX leftmost-longest non-overlapping
// semantics: earliest Start wins; ties at the same Start choose the longest match (breaking
// duplicate-pattern ties by lowest PatternIndex), and the next match starts at >= match.End.
func (c *CompiledDoubleArrayAC) FindLeftmostLongestNonOverlapping(text []byte) []Match {
	if c == nil || len(text) == 0 {
		return nil
	}
	n := len(text)
	var bestEnd []int
	var bestPat []int32

	record := func(state int32, endPos int) {
		if bestPat == nil {
			bestEnd = make([]int, n)
			bestPat = make([]int32, n)
			for j := range bestPat {
				bestPat[j] = -1
			}
		}
		for cur := state; cur > 0; cur = c.dictLink[cur] {
			cnt := int(c.outLen[cur])
			if cnt > 0 {
				// All patterns in outPatIdx[start..start+cnt] share identical length; index 0 has lowest PatternIndex.
				patIdx := c.outPatIdx[c.outStart[cur]]
				s := endPos - int(c.patternLens[patIdx])
				if bestPat[s] == -1 || endPos > bestEnd[s] || (endPos == bestEnd[s] && patIdx < bestPat[s]) {
					bestEnd[s] = endPos
					bestPat[s] = patIdx
				}
			}
		}
	}

	if len(c.dfaTrans) > 0 {
		var state uint32
		trans := c.dfaTrans
		for i := 0; i < n; i++ {
			entry := trans[(state<<8)|uint32(text[i])]
			if entry >= matchFlagBit {
				state = entry & stateIndexMask
				record(int32(state), i+1)
			} else {
				state = entry
			}
		}
	} else {
		var state int32
		for i := 0; i < n; i++ {
			state = c.StepDoubleArray(state, text[i])
			if c.stateMatchTotal[state] > 0 {
				record(state, i+1)
			}
		}
	}

	if bestPat == nil {
		return nil
	}

	var matches []Match
	pos := 0
	for pos < n {
		pIdx := bestPat[pos]
		if pIdx >= 0 {
			end := bestEnd[pos]
			matches = append(matches, Match{
				PatternIndex: int(pIdx),
				Pattern:      c.patternStrings[pIdx],
				Start:        pos,
				End:          end,
			})
			pos = end
		} else {
			pos++
		}
	}
	return matches
}

// FindLeftmostFirstNonOverlapping tokenizes text using leftmost-first (alternation priority)
// non-overlapping semantics: earliest Start wins; ties at the same Start choose the smallest
// PatternIndex, and the next match starts at >= match.End.
func (c *CompiledDoubleArrayAC) FindLeftmostFirstNonOverlapping(text []byte) []Match {
	if c == nil || len(text) == 0 {
		return nil
	}
	n := len(text)
	var bestEnd []int
	var bestPat []int32

	record := func(state int32, endPos int) {
		if bestPat == nil {
			bestEnd = make([]int, n)
			bestPat = make([]int32, n)
			for j := range bestPat {
				bestPat[j] = -1
			}
		}
		for cur := state; cur > 0; cur = c.dictLink[cur] {
			cnt := int(c.outLen[cur])
			if cnt > 0 {
				patIdx := c.outPatIdx[c.outStart[cur]]
				s := endPos - int(c.patternLens[patIdx])
				if bestPat[s] == -1 || patIdx < bestPat[s] {
					bestEnd[s] = endPos
					bestPat[s] = patIdx
				}
			}
		}
	}

	if len(c.dfaTrans) > 0 {
		var state uint32
		trans := c.dfaTrans
		for i := 0; i < n; i++ {
			entry := trans[(state<<8)|uint32(text[i])]
			if entry >= matchFlagBit {
				state = entry & stateIndexMask
				record(int32(state), i+1)
			} else {
				state = entry
			}
		}
	} else {
		var state int32
		for i := 0; i < n; i++ {
			state = c.StepDoubleArray(state, text[i])
			if c.stateMatchTotal[state] > 0 {
				record(state, i+1)
			}
		}
	}

	if bestPat == nil {
		return nil
	}

	var matches []Match
	pos := 0
	for pos < n {
		pIdx := bestPat[pos]
		if pIdx >= 0 {
			end := bestEnd[pos]
			matches = append(matches, Match{
				PatternIndex: int(pIdx),
				Pattern:      c.patternStrings[pIdx],
				Start:        pos,
				End:          end,
			})
			pos = end
		} else {
			pos++
		}
	}
	return matches
}

// ============================================================================
// StreamScanner: Stateful Chunked & io.Reader Streaming Scanner
// ============================================================================

// StreamScanner maintains O(1) Aho-Corasick state across arbitrary byte chunks and io.Readers,
// emitting exact global [Start, End) byte offsets identical to full-buffer FindAll.
type StreamScanner struct {
	dfa     *CompiledDoubleArrayAC
	state   int32
	offset  int
	stopped bool
}

// NewStreamScanner creates a new stateful chunked scanner bound to c.
func (c *CompiledDoubleArrayAC) NewStreamScanner() *StreamScanner {
	return &StreamScanner{dfa: c}
}

// NewStreamScanner creates a new stateful chunked scanner bound to dfa.
func NewStreamScanner(dfa *CompiledDoubleArrayAC) *StreamScanner {
	return &StreamScanner{dfa: dfa}
}

// Reset resets the scanner back to root state 0 and global byte offset 0.
func (s *StreamScanner) Reset() {
	if s == nil {
		return
	}
	s.state = 0
	s.offset = 0
	s.stopped = false
}

// Offset returns the cumulative number of bytes processed across Feed / ScanReader calls.
func (s *StreamScanner) Offset() int {
	if s == nil {
		return 0
	}
	return s.offset
}

// Feed advances the streaming automaton across chunk with 0 heap allocations, invoking fn
// with exact global Start and End byte offsets. If fn returns false, scanning stops early.
func (s *StreamScanner) Feed(chunk []byte, fn func(match Match) bool) int {
	if s == nil || s.dfa == nil || s.stopped || len(chunk) == 0 {
		return 0
	}
	c := s.dfa
	emitted := 0
	baseOff := s.offset

	if len(c.dfaTrans) > 0 {
		state := uint32(s.state)
		trans := c.dfaTrans
		for i := 0; i < len(chunk); i++ {
			entry := trans[(state<<8)|uint32(chunk[i])]
			if entry >= matchFlagBit {
				state = entry & stateIndexMask
				n, ok := c.emitMatchesAt(int32(state), baseOff+i+1, fn)
				emitted += n
				if !ok {
					s.state = int32(state)
					s.offset = baseOff + i + 1
					s.stopped = true
					return emitted
				}
			} else {
				state = entry
			}
		}
		s.state = int32(state)
		s.offset = baseOff + len(chunk)
		return emitted
	}

	state := s.state
	for i := 0; i < len(chunk); i++ {
		state = c.StepDoubleArray(state, chunk[i])
		if c.stateMatchTotal[state] > 0 {
			n, ok := c.emitMatchesAt(state, baseOff+i+1, fn)
			emitted += n
			if !ok {
				s.state = state
				s.offset = baseOff + i + 1
				s.stopped = true
				return emitted
			}
		}
	}
	s.state = state
	s.offset = baseOff + len(chunk)
	return emitted
}

// FeedMatches feeds chunk into the stateful stream scanner and returns all matches
// whose End byte landed inside chunk, with global [Start, End) byte offsets.
func (s *StreamScanner) FeedMatches(chunk []byte) []Match {
	var out []Match
	s.Feed(chunk, func(m Match) bool {
		out = append(out, m)
		return true
	})
	return out
}

// ScanReader streams bytes from r in fixed-size chunks and invokes fn for each match.
func (s *StreamScanner) ScanReader(r io.Reader, fn func(match Match) bool) (int, error) {
	if s == nil || s.dfa == nil {
		return 0, nil
	}
	var buf [4096]byte
	total := 0
	for !s.stopped {
		n, err := r.Read(buf[:])
		if n > 0 {
			total += s.Feed(buf[:n], fn)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return total, nil
			}
			return total, err
		}
	}
	return total, nil
}

// FindAllReader consumes r from the scanner's current state and returns all matches with global byte offsets.
func (s *StreamScanner) FindAllReader(r io.Reader) ([]Match, error) {
	var out []Match
	_, err := s.ScanReader(r, func(m Match) bool {
		out = append(out, m)
		return true
	})
	return out, err
}
