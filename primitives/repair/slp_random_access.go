package repair

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"sort"
)

// Version identifies the standalone release version of primitives/repair.
const Version = "v0.2.0"

const (
	slpBinaryMagic   = "RSLP"
	slpBinaryVersion = byte(2)
	slpDeadSym       = math.MaxUint32
	slpMaxSafeBytes  = 1 << 30 // 1 GiB safety cap against decompression bombs on untrusted binary inputs
)

var (
	// ErrCyclicGrammar indicates that an SLP grammar contains a directed cycle among non-terminals.
	ErrCyclicGrammar = errors.New("repair: straight-line program grammar contains a cycle")
	// ErrInvalidSLPSymbol indicates an out-of-range terminal/non-terminal symbol ID in an SLP production or start sequence.
	ErrInvalidSLPSymbol = errors.New("repair: SLP production references out-of-range symbol")
	// ErrCorruptSLPBinary indicates a truncated, malformed, or CRC32-invalid binary SLP stream.
	ErrCorruptSLPBinary = errors.New("repair: corrupt or CRC32-mismatched SLP binary stream")
	// ErrExpansionOverflow indicates that a grammar's derived expansion exceeds safe integer bounds.
	ErrExpansionOverflow = errors.New("repair: SLP expansion length exceeds safe integer bound")
)

// SLPRule represents a binary Chomsky-style Straight-Line Program production X -> Left Right,
// where symbol IDs in [0, 255] are literal byte terminals and symbol IDs >= 256 index Rules[sym-256].
type SLPRule struct {
	Left  uint32 `json:"left"`
	Right uint32 `json:"right"`
}

// SLPCompressionStats summarizes the structural and space-efficiency metrics of an SLPIndex.
type SLPCompressionStats struct {
	OriginalBytes    int     `json:"original_bytes"`
	SerializedBytes  int     `json:"serialized_bytes"`
	RuleCount        int     `json:"rule_count"`
	GrammarHeight    int     `json:"grammar_height"`
	CompressionRatio float64 `json:"compression_ratio"`
}

// SLPIndex is a Straight-Line Program (SLP) compressed grammar index built via
// Larsson-Sadakane / Larsson-Moffat linear-time bucket-queue Re-Pair, supporting
// O(h + length) random-access substring extraction and O(h) byte lookup without full decompression.
type SLPIndex struct {
	originalBytes   int
	rules           []SLPRule
	startSeq        []uint32
	expLen          []int // length 256 + len(rules): subtree byte expansion length Len[X]
	height          []int // length 256 + len(rules): DAG height (0 for terminals)
	startPrefix     []int // length len(startSeq) + 1: prefix byte offsets across startSeq
	grammarHeight   int
	serializedBytes int
}

type repairDigramEntry struct {
	left     uint32
	right    uint32
	occHead  int32
	occTail  int32
	rawCount int32
	bucket   int32
	bPrev    int32
	bNext    int32
	hashNext int32
	exactHom bool
}

// BuildSLPIndex constructs an SLPIndex over data in O(|data|) expected/amortized time using
// a doubly-linked active symbol list, deterministic hash-indexed digram occurrence threads,
// and a Larsson-Sadakane / Larsson-Moffat bucketed priority queue.
func BuildSLPIndex(data []byte) (*SLPIndex, error) {
	return BuildSLPIndexWithMaxRules(data, 0)
}

// BuildSLPIndexWithMaxRules constructs an SLPIndex over data, stopping early once maxRules
// productions have been emitted when maxRules > 0 (or running to exhaustion when maxRules <= 0).
func BuildSLPIndexWithMaxRules(data []byte, maxRules int) (*SLPIndex, error) {
	n := len(data)
	if n == 0 {
		idx, err := NewSLPIndexFromRules(nil, nil)
		if err != nil {
			return nil, err
		}
		return idx, nil
	}
	if n < 4 {
		start := make([]uint32, n)
		for i, b := range data {
			start[i] = uint32(b)
		}
		return NewSLPIndexFromRules(nil, start)
	}

	// Doubly-linked active symbol sequence over [0 .. n-1].
	sym := make([]uint32, n)
	prev := make([]int32, n)
	next := make([]int32, n)
	posDigram := make([]int32, n)
	occPrev := make([]int32, n)
	occNext := make([]int32, n)

	for i := 0; i < n; i++ {
		sym[i] = uint32(data[i])
		prev[i] = int32(i - 1)
		if i+1 < n {
			next[i] = int32(i + 1)
		} else {
			next[i] = -1
		}
		posDigram[i] = -1
		occPrev[i] = -1
		occNext[i] = -1
	}

	// Deterministic chained hash table for digrams (left, right).
	hashCap := 1024
	for hashCap < 2*n {
		hashCap <<= 1
	}
	hashMask := uint64(hashCap - 1)
	hashHead := make([]int32, hashCap)
	for i := range hashHead {
		hashHead[i] = -1
	}
	entries := make([]repairDigramEntry, 0, n/2+16)

	// Bucketed priority queue over frequencies [0 .. n-1].
	bucketHead := make([]int32, n)
	bucketTail := make([]int32, n)
	for i := 0; i < n; i++ {
		bucketHead[i] = -1
		bucketTail[i] = -1
	}
	topBucket := int32(0)

	unlinkFromBucket := func(d int32) {
		b := entries[d].bucket
		if b < 2 {
			entries[d].bucket = 0
			entries[d].bPrev = -1
			entries[d].bNext = -1
			return
		}
		p := entries[d].bPrev
		nx := entries[d].bNext
		if p != -1 {
			entries[p].bNext = nx
		} else {
			bucketHead[b] = nx
		}
		if nx != -1 {
			entries[nx].bPrev = p
		} else {
			bucketTail[b] = p
		}
		entries[d].bucket = 0
		entries[d].bPrev = -1
		entries[d].bNext = -1
	}

	linkToBucket := func(d int32, b int32) {
		if b < 2 {
			entries[d].bucket = 0
			entries[d].bPrev = -1
			entries[d].bNext = -1
			return
		}
		entries[d].bucket = b
		entries[d].bNext = -1
		tl := bucketTail[b]
		entries[d].bPrev = tl
		if tl != -1 {
			entries[tl].bNext = d
		} else {
			bucketHead[b] = d
		}
		bucketTail[b] = d
		if b > topBucket {
			topBucket = b
		}
	}

	getOrCreateDigram := func(l, r uint32) int32 {
		h := ((uint64(l) * 0x9E3779B97F4A7C15) ^ (uint64(r) * 0xBF58476D1CE4E5B9)) & hashMask
		for id := hashHead[h]; id != -1; id = entries[id].hashNext {
			if entries[id].left == l && entries[id].right == r {
				return id
			}
		}
		newID := int32(len(entries))
		entries = append(entries, repairDigramEntry{
			left:     l,
			right:    r,
			occHead:  -1,
			occTail:  -1,
			rawCount: 0,
			bucket:   0,
			bPrev:    -1,
			bNext:    -1,
			hashNext: hashHead[h],
		})
		hashHead[h] = newID
		return newID
	}

	addOcc := func(pos int32) {
		nxt := next[pos]
		if nxt == -1 {
			return
		}
		d := getOrCreateDigram(sym[pos], sym[nxt])
		posDigram[pos] = d
		occNext[pos] = -1
		tl := entries[d].occTail
		occPrev[pos] = tl
		if tl != -1 {
			occNext[tl] = pos
		} else {
			entries[d].occHead = pos
		}
		entries[d].occTail = pos
		entries[d].rawCount++
		entries[d].exactHom = false

		unlinkFromBucket(d)
		linkToBucket(d, entries[d].rawCount)
	}

	removeOcc := func(pos int32) {
		d := posDigram[pos]
		if d == -1 {
			return
		}
		p := occPrev[pos]
		nx := occNext[pos]
		if p != -1 {
			occNext[p] = nx
		} else {
			entries[d].occHead = nx
		}
		if nx != -1 {
			occPrev[nx] = p
		} else {
			entries[d].occTail = p
		}
		posDigram[pos] = -1
		occPrev[pos] = -1
		occNext[pos] = -1
		entries[d].rawCount--
		entries[d].exactHom = false

		unlinkFromBucket(d)
		linkToBucket(d, entries[d].rawCount)
	}

	// Populate initial adjacent digrams across [0 .. n-2].
	for i := int32(0); i < int32(n-1); i++ {
		addOcc(i)
	}

	var rules []SLPRule
	targets := make([]int32, 0, 256)

	for {
		if maxRules > 0 && len(rules) >= maxRules {
			break
		}
		for topBucket >= 2 && bucketHead[topBucket] == -1 {
			topBucket--
		}
		if topBucket < 2 {
			break
		}

		d := bucketHead[topBucket]
		a := entries[d].left
		b := entries[d].right

		// When a == b, adjacent occurrences can overlap (e.g., "AAA" has rawCount=2 but only 1 non-overlapping pair).
		// Lazily compute the exact left-to-right non-overlapping frequency in O(rawCount) time and demote if smaller.
		if a == b && !entries[d].exactHom {
			var trueCnt int32
			for p := entries[d].occHead; p != -1; p = occNext[p] {
				if prev[p] == -1 || sym[prev[p]] != a {
					var runLen int32 = 1
					for cur := next[p]; cur != -1 && sym[cur] == a; cur = next[cur] {
						runLen++
					}
					trueCnt += runLen / 2
				}
			}
			entries[d].exactHom = true
			if trueCnt < topBucket {
				unlinkFromBucket(d)
				linkToBucket(d, trueCnt)
				continue
			}
		}

		targets = targets[:0]
		if a != b {
			for p := entries[d].occHead; p != -1; p = occNext[p] {
				targets = append(targets, p)
			}
		} else {
			for p := entries[d].occHead; p != -1; p = occNext[p] {
				if prev[p] == -1 || sym[prev[p]] != a {
					for cur := p; cur != -1 && next[cur] != -1 && sym[cur] == a && sym[next[cur]] == a; {
						afterPair := next[next[cur]]
						targets = append(targets, cur)
						cur = afterPair
					}
				}
			}
		}

		if len(targets) < 2 {
			unlinkFromBucket(d)
			continue
		}

		newSym := uint32(256 + len(rules))
		rules = append(rules, SLPRule{Left: a, Right: b})

		for _, i := range targets {
			j := next[i]
			if j == -1 || sym[i] != a || sym[j] != b {
				continue
			}
			p := prev[i]
			q := next[j]

			if p != -1 {
				removeOcc(p)
			}
			removeOcc(i)
			if q != -1 {
				removeOcc(j)
			}

			sym[i] = newSym
			sym[j] = slpDeadSym
			prev[j] = -1
			next[j] = -1
			next[i] = q
			if q != -1 {
				prev[q] = i
			}

			if p != -1 {
				addOcc(p)
			}
			if q != -1 {
				addOcc(i)
			}
		}
	}

	startSeq := make([]uint32, 0, 64)
	for pos := int32(0); pos != -1; pos = next[pos] {
		if sym[pos] != slpDeadSym {
			startSeq = append(startSeq, sym[pos])
		}
	}

	return NewSLPIndexFromRules(rules, startSeq)
}

// NewSLPIndexFromRules constructs and validates a Straight-Line Program index from explicit binary productions
// and a root symbol sequence, verifying cycle-free DAG topology and precomputing subtree lengths and heights.
func NewSLPIndexFromRules(rules []SLPRule, startSeq []uint32) (*SLPIndex, error) {
	rulesCopy := make([]SLPRule, len(rules))
	copy(rulesCopy, rules)
	startCopy := make([]uint32, len(startSeq))
	copy(startCopy, startSeq)

	idx := &SLPIndex{
		rules:    rulesCopy,
		startSeq: startCopy,
	}
	if err := idx.verifyAndPrecompute( -1 ); err != nil {
		return nil, err
	}
	return idx, nil
}

// VerifyDAG verifies that all SLP productions form an acyclic DAG with valid symbol references
// and bounded expansion lengths.
func (idx *SLPIndex) VerifyDAG() error {
	if idx == nil {
		return ErrCorruptSLPBinary
	}
	return idx.verifyAndPrecompute(idx.originalBytes)
}

func (idx *SLPIndex) verifyAndPrecompute(expectedOrigBytes int) error {
	totalSyms := 256 + len(idx.rules)
	expLen := make([]int, totalSyms)
	height := make([]int, totalSyms)
	for t := 0; t < 256; t++ {
		expLen[t] = 1
		height[t] = 0
	}

	// 3-color DFS (0 = unvisited, 1 = active on recursion stack, 2 = verified) detects arbitrary cycles
	// even if non-terminals are not sorted in topological ID order.
	color := make([]uint8, len(idx.rules))
	var visit func(rIdx int) error
	visit = func(rIdx int) error {
		switch color[rIdx] {
		case 1:
			return ErrCyclicGrammar
		case 2:
			return nil
		}
		color[rIdx] = 1
		rl := idx.rules[rIdx]
		if int(rl.Left) >= totalSyms || int(rl.Right) >= totalSyms {
			return fmt.Errorf("%w: rule %d -> (%d, %d), total symbols=%d", ErrInvalidSLPSymbol, 256+rIdx, rl.Left, rl.Right, totalSyms)
		}
		if rl.Left >= 256 {
			if err := visit(int(rl.Left - 256)); err != nil {
				return err
			}
		}
		if rl.Right >= 256 {
			if err := visit(int(rl.Right - 256)); err != nil {
				return err
			}
		}
		lLen := expLen[rl.Left]
		rLen := expLen[rl.Right]
		if lLen > slpMaxSafeBytes-rLen {
			return ErrExpansionOverflow
		}
		symID := 256 + rIdx
		expLen[symID] = lLen + rLen
		h := height[rl.Left]
		if height[rl.Right] > h {
			h = height[rl.Right]
		}
		height[symID] = h + 1
		color[rIdx] = 2
		return nil
	}

	maxHeight := 0
	for rIdx := range idx.rules {
		if color[rIdx] == 0 {
			if err := visit(rIdx); err != nil {
				return err
			}
		}
		if height[256+rIdx] > maxHeight {
			maxHeight = height[256+rIdx]
		}
	}

	startPrefix := make([]int, len(idx.startSeq)+1)
	totalBytes := 0
	maxActiveHeight := 0
	for i, s := range idx.startSeq {
		if int(s) >= totalSyms {
			return fmt.Errorf("%w: start symbol %d >= %d", ErrInvalidSLPSymbol, s, totalSyms)
		}
		sLen := expLen[s]
		if totalBytes > slpMaxSafeBytes-sLen {
			return ErrExpansionOverflow
		}
		totalBytes += sLen
		startPrefix[i+1] = totalBytes
		if height[s] > maxActiveHeight {
			maxActiveHeight = height[s]
		}
	}
	if maxHeight > maxActiveHeight {
		maxActiveHeight = maxHeight
	}
	if expectedOrigBytes >= 0 && totalBytes != expectedOrigBytes {
		return fmt.Errorf("%w: expanded length %d != header length %d", ErrCorruptSLPBinary, totalBytes, expectedOrigBytes)
	}

	idx.originalBytes = totalBytes
	idx.expLen = expLen
	idx.height = height
	idx.startPrefix = startPrefix
	idx.grammarHeight = maxActiveHeight
	idx.serializedBytes = idx.computeSerializedSize()
	return nil
}

// Rules returns a defensive copy of the SLP binary productions.
func (idx *SLPIndex) Rules() []SLPRule {
	out := make([]SLPRule, len(idx.rules))
	copy(out, idx.rules)
	return out
}

// StartSequence returns a defensive copy of the root symbol sequence.
func (idx *SLPIndex) StartSequence() []uint32 {
	out := make([]uint32, len(idx.startSeq))
	copy(out, idx.startSeq)
	return out
}

// SubtreeLength returns the precomputed byte expansion length Len[sym] for terminal or non-terminal sym.
func (idx *SLPIndex) SubtreeLength(sym uint32) (int, error) {
	if int(sym) >= len(idx.expLen) {
		return 0, ErrInvalidSLPSymbol
	}
	return idx.expLen[sym], nil
}

// ByteAt returns the byte at 0-based offset in O(log|StartSequence| + h) time and zero heap allocations
// by descending the SLP binary DAG guided by precomputed subtree lengths.
func (idx *SLPIndex) ByteAt(offset int) (byte, error) {
	if offset < 0 || offset >= idx.originalBytes {
		return 0, ErrOutOfBounds
	}
	// Binary search startPrefix for the unique root symbol i with startPrefix[i] <= offset < startPrefix[i+1].
	lo, hi := 0, len(idx.startSeq)-1
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if idx.startPrefix[mid+1] <= offset {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	sym := idx.startSeq[lo]
	rem := offset - idx.startPrefix[lo]

	for sym >= 256 {
		rl := idx.rules[sym-256]
		leftLen := idx.expLen[rl.Left]
		if rem < leftLen {
			sym = rl.Left
		} else {
			rem -= leftLen
			sym = rl.Right
		}
	}
	return byte(sym), nil
}

// ExtractSubstring extracts data[offset : offset+length] in O(h + length) time directly from the
// compressed SLP grammar without decompressing the full text.
func (idx *SLPIndex) ExtractSubstring(offset, length int) ([]byte, error) {
	if offset < 0 || length < 0 || offset > idx.originalBytes || length > idx.originalBytes-offset {
		return nil, ErrOutOfBounds
	}
	if length == 0 {
		return []byte{}, nil
	}

	out := make([]byte, 0, length)

	var expandFull func(sym uint32)
	expandFull = func(sym uint32) {
		if sym < 256 {
			out = append(out, byte(sym))
			return
		}
		rl := idx.rules[sym-256]
		expandFull(rl.Left)
		expandFull(rl.Right)
	}

	var extractRange func(sym uint32, relLo, relHi int)
	extractRange = func(sym uint32, relLo, relHi int) {
		if relLo >= relHi {
			return
		}
		symLen := idx.expLen[sym]
		if relLo == 0 && relHi == symLen {
			expandFull(sym)
			return
		}
		if sym < 256 {
			out = append(out, byte(sym))
			return
		}
		rl := idx.rules[sym-256]
		leftLen := idx.expLen[rl.Left]
		if relLo < leftLen {
			hiL := relHi
			if hiL > leftLen {
				hiL = leftLen
			}
			extractRange(rl.Left, relLo, hiL)
		}
		if relHi > leftLen {
			loR := relLo - leftLen
			if loR < 0 {
				loR = 0
			}
			extractRange(rl.Right, loR, relHi-leftLen)
		}
	}

	startIdx := sort.Search(len(idx.startSeq), func(i int) bool {
		return idx.startPrefix[i+1] > offset
	})
	endOff := offset + length
	for i := startIdx; i < len(idx.startSeq) && idx.startPrefix[i] < endOff; i++ {
		symStart := idx.startPrefix[i]
		sym := idx.startSeq[i]
		lo := 0
		if offset > symStart {
			lo = offset - symStart
		}
		hi := idx.expLen[sym]
		if endOff-symStart < hi {
			hi = endOff - symStart
		}
		extractRange(sym, lo, hi)
	}
	return out, nil
}

// Decompress expands the entire SLPIndex back into the original byte slice.
func (idx *SLPIndex) Decompress() []byte {
	res, _ := idx.ExtractSubstring(0, idx.originalBytes)
	return res
}

func uvarintSize(x uint64) int {
	n := 1
	for x >= 0x80 {
		x >>= 7
		n++
	}
	return n
}

func (idx *SLPIndex) computeSerializedSize() int {
	sz := 4 + 1 // magic "RSLP" + version byte
	sz += uvarintSize(uint64(idx.originalBytes))
	sz += uvarintSize(uint64(len(idx.rules)))
	for _, rl := range idx.rules {
		sz += uvarintSize(uint64(rl.Left))
		sz += uvarintSize(uint64(rl.Right))
	}
	sz += uvarintSize(uint64(len(idx.startSeq)))
	for _, s := range idx.startSeq {
		sz += uvarintSize(uint64(s))
	}
	sz += 4 // IEEE CRC32 checksum
	return sz
}

// MarshalBinary encodes the SLPIndex into a compact self-contained binary stream:
// 4-byte magic ("RSLP") + 1-byte version + uvarint(OriginalBytes) + uvarint(RuleCount) +
// uvarint-encoded (Left, Right) rules + uvarint(StartLen) + uvarint StartSequence + 4-byte IEEE CRC32.
func (idx *SLPIndex) MarshalBinary() ([]byte, error) {
	if idx == nil {
		return nil, ErrCorruptSLPBinary
	}
	est := idx.computeSerializedSize()
	buf := make([]byte, 0, est)
	buf = append(buf, slpBinaryMagic...)
	buf = append(buf, slpBinaryVersion)
	buf = binary.AppendUvarint(buf, uint64(idx.originalBytes))
	buf = binary.AppendUvarint(buf, uint64(len(idx.rules)))
	for _, rl := range idx.rules {
		buf = binary.AppendUvarint(buf, uint64(rl.Left))
		buf = binary.AppendUvarint(buf, uint64(rl.Right))
	}
	buf = binary.AppendUvarint(buf, uint64(len(idx.startSeq)))
	for _, s := range idx.startSeq {
		buf = binary.AppendUvarint(buf, uint64(s))
	}
	sum := crc32.ChecksumIEEE(buf)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], sum)
	buf = append(buf, crcBuf[:]...)
	return buf, nil
}

// UnmarshalSLPIndex decodes, CRC32-verifies, and DAG-validates a binary SLPIndex produced by MarshalBinary.
func UnmarshalSLPIndex(data []byte) (*SLPIndex, error) {
	if len(data) < 9 {
		return nil, ErrCorruptSLPBinary
	}
	if string(data[:4]) != slpBinaryMagic || data[4] != slpBinaryVersion {
		return nil, ErrCorruptSLPBinary
	}
	body := data[:len(data)-4]
	wantCRC := binary.BigEndian.Uint32(data[len(data)-4:])
	if crc32.ChecksumIEEE(body) != wantCRC {
		return nil, ErrCorruptSLPBinary
	}

	pos := 5
	readUvarint := func() (uint64, bool) {
		if pos >= len(body) {
			return 0, false
		}
		v, n := binary.Uvarint(body[pos:])
		if n <= 0 {
			return 0, false
		}
		pos += n
		return v, true
	}

	origLen, ok := readUvarint()
	if !ok || origLen > slpMaxSafeBytes {
		return nil, ErrCorruptSLPBinary
	}
	ruleCnt, ok := readUvarint()
	if !ok || ruleCnt > uint64(len(body)) {
		return nil, ErrCorruptSLPBinary
	}

	rules := make([]SLPRule, int(ruleCnt))
	for i := range rules {
		l, okL := readUvarint()
		r, okR := readUvarint()
		if !okL || !okR || l > math.MaxUint32 || r > math.MaxUint32 {
			return nil, ErrCorruptSLPBinary
		}
		rules[i] = SLPRule{Left: uint32(l), Right: uint32(r)}
	}

	startCnt, ok := readUvarint()
	if !ok || startCnt > uint64(len(body))+1 {
		return nil, ErrCorruptSLPBinary
	}
	startSeq := make([]uint32, int(startCnt))
	for i := range startSeq {
		s, okS := readUvarint()
		if !okS || s > math.MaxUint32 {
			return nil, ErrCorruptSLPBinary
		}
		startSeq[i] = uint32(s)
	}
	if pos != len(body) {
		return nil, ErrCorruptSLPBinary
	}

	idx := &SLPIndex{
		rules:    rules,
		startSeq: startSeq,
	}
	if err := idx.verifyAndPrecompute(int(origLen)); err != nil {
		return nil, err
	}
	idx.serializedBytes = len(data)
	return idx, nil
}

// CompressionStats returns OriginalBytes, SerializedBytes, RuleCount, GrammarHeight, and CompressionRatio.
func (idx *SLPIndex) CompressionStats() SLPCompressionStats {
	ser := idx.serializedBytes
	if ser <= 0 {
		ser = idx.computeSerializedSize()
	}
	ratio := 1.0
	if idx.originalBytes > 0 && ser > 0 {
		ratio = float64(idx.originalBytes) / float64(ser)
	}
	return SLPCompressionStats{
		OriginalBytes:    idx.originalBytes,
		SerializedBytes:  ser,
		RuleCount:        len(idx.rules),
		GrammarHeight:    idx.grammarHeight,
		CompressionRatio: ratio,
	}
}
