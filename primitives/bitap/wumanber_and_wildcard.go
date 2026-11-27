package bitap

import (
	"errors"
	"fmt"
)

// Version identifies the release version of primitives/bitap.
const Version = "v0.2.0"

var (
	// ErrInvalidCharacterClass indicates malformed '[...]' wildcard character class syntax.
	ErrInvalidCharacterClass = errors.New("bitap: invalid wildcard character class")
)

// ApproxMatch represents a single approximate or exact match produced by WuManberBitap.
// StartIndex is inclusive and EndIndex is exclusive (so text[StartIndex:EndIndex] == MatchedText).
type ApproxMatch struct {
	StartIndex   int    `json:"start_index"`
	EndIndex     int    `json:"end_index"`
	EditDistance int    `json:"edit_distance"`
	MatchedText  string `json:"matched_text"`
}

// WuManberOptions configures optional extensions on WuManberBitap compilation.
type WuManberOptions struct {
	Transposition   bool `json:"transposition,omitempty"`    // Enable Damerau-Levenshtein adjacent transposition (ab <-> ba cost 1)
	Wildcards       bool `json:"wildcards,omitempty"`        // Parse '?' single-byte wildcard and '[a-z]' / '[^0-9]' character classes
	CaseInsensitive bool `json:"case_insensitive,omitempty"` // Fold ASCII letters ('A'-'Z' <-> 'a'-'z')
}

const (
	maxStackEdits = 16
	maxStackWords = 4 // up to 256 pattern atoms with 0 heap allocations
)

// WuManberBitap is a compiled Shift-And / Wu-Manber bit-parallel k-edit approximate matcher
// supporting both fast single-word uint64 execution (m <= 63) and multi-word []uint64 execution
// (m > 63), optional Damerau transpositions, and wildcard / character-class byte masks.
type WuManberBitap struct {
	rawPattern string
	m          int // number of compiled pattern atoms
	maxEdits   int
	effectiveK int
	opts       WuManberOptions

	// Single-word fast path (m <= 63)
	singleWord bool
	singleMask [256]uint64
	singleTop  uint64 // 1 << (m - 1)
	singleAll  uint64 // (1 << m) - 1

	// Multi-word arbitrary-length path (m > 63)
	words     int
	lastMask  uint64
	multiMask [256][]uint64

	// Per-atom [256]-bit membership table (4 uint64 words per atom) for O(1) Wagner-Fischer alignment
	atomClass [][4]uint64
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func asciiUpper(b byte) byte {
	if b >= 'a' && b <= 'z' {
		return b - ('a' - 'A')
	}
	return b
}

func parsePatternAtoms(pattern string, wildcards, caseInsensitive bool) ([][4]uint64, error) {
	if len(pattern) == 0 {
		return nil, ErrEmptyPattern
	}

	var atoms [][4]uint64
	setByte := func(bits *[4]uint64, b byte) {
		bits[b>>6] |= uint64(1) << (b & 63)
		if caseInsensitive && ((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')) {
			lo := asciiLower(b)
			up := asciiUpper(b)
			bits[lo>>6] |= uint64(1) << (lo & 63)
			bits[up>>6] |= uint64(1) << (up & 63)
		}
	}

	if !wildcards {
		atoms = make([][4]uint64, len(pattern))
		for i := 0; i < len(pattern); i++ {
			setByte(&atoms[i], pattern[i])
		}
		return atoms, nil
	}

	for i := 0; i < len(pattern); {
		ch := pattern[i]
		switch ch {
		case '\\':
			if i+1 >= len(pattern) {
				return nil, fmt.Errorf("%w: trailing backslash escape", ErrInvalidCharacterClass)
			}
			var bits [4]uint64
			setByte(&bits, pattern[i+1])
			atoms = append(atoms, bits)
			i += 2

		case '?':
			atoms = append(atoms, [4]uint64{^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0)})
			i++

		case '[':
			i++ // consume '['
			if i >= len(pattern) {
				return nil, fmt.Errorf("%w: unclosed '['", ErrInvalidCharacterClass)
			}
			negated := false
			if pattern[i] == '^' {
				negated = true
				i++
			}
			startContent := i
			var classBits [4]uint64
			closed := false
			hasAny := false

			readClassChar := func(idx int) (byte, int, error) {
				if pattern[idx] == '\\' {
					if idx+1 >= len(pattern) {
						return 0, idx, fmt.Errorf("%w: trailing escape in character class", ErrInvalidCharacterClass)
					}
					return pattern[idx+1], idx + 2, nil
				}
				return pattern[idx], idx + 1, nil
			}

			for i < len(pattern) {
				if pattern[i] == ']' && i > startContent {
					closed = true
					i++
					break
				}
				loByte, nextIdx, err := readClassChar(i)
				if err != nil {
					return nil, err
				}
				i = nextIdx
				hasAny = true

				if i+1 < len(pattern) && pattern[i] == '-' && pattern[i+1] != ']' {
					i++ // consume '-'
					hiByte, nextHi, err := readClassChar(i)
					if err != nil {
						return nil, err
					}
					i = nextHi
					if loByte > hiByte {
						return nil, fmt.Errorf("%w: reversed range %q-%q", ErrInvalidCharacterClass, loByte, hiByte)
					}
					for c := int(loByte); c <= int(hiByte); c++ {
						setByte(&classBits, byte(c))
					}
				} else {
					setByte(&classBits, loByte)
				}
			}

			if !closed || !hasAny {
				return nil, fmt.Errorf("%w: empty or unclosed character class", ErrInvalidCharacterClass)
			}
			if negated {
				for w := 0; w < 4; w++ {
					classBits[w] = ^classBits[w]
				}
			}
			atoms = append(atoms, classBits)

		default:
			var bits [4]uint64
			setByte(&bits, ch)
			atoms = append(atoms, bits)
			i++
		}
	}

	if len(atoms) == 0 {
		return nil, ErrEmptyPattern
	}
	return atoms, nil
}

// CompileWuManberBitap compiles pattern into a Shift-And / Wu-Manber approximate matcher
// allowing up to maxEdits Levenshtein edits (insertions, deletions, substitutions).
func CompileWuManberBitap(pattern string, maxEdits int) (*WuManberBitap, error) {
	return CompileWuManberBitapWithOptions(pattern, maxEdits, WuManberOptions{})
}

// CompileDamerauBitap compiles pattern with Damerau-Levenshtein adjacent transpositions enabled.
func CompileDamerauBitap(pattern string, maxEdits int) (*WuManberBitap, error) {
	return CompileWuManberBitapWithOptions(pattern, maxEdits, WuManberOptions{Transposition: true})
}

// CompileWildcardBitap compiles pattern with '?' single-byte wildcards, '[a-z]' / '[^0-9]'
// character classes, and optional case-insensitive ASCII matching.
func CompileWildcardBitap(pattern string, maxEdits int, caseInsensitive bool) (*WuManberBitap, error) {
	return CompileWuManberBitapWithOptions(pattern, maxEdits, WuManberOptions{
		Wildcards:       true,
		CaseInsensitive: caseInsensitive,
	})
}

// CompileWuManberBitapWithOptions compiles pattern with full control over Levenshtein/Damerau
// transpositions, wildcards/character classes, and ASCII case folding.
func CompileWuManberBitapWithOptions(pattern string, maxEdits int, opts WuManberOptions) (*WuManberBitap, error) {
	if maxEdits < 0 {
		return nil, ErrInvalidMaxDist
	}
	atoms, err := parsePatternAtoms(pattern, opts.Wildcards, opts.CaseInsensitive)
	if err != nil {
		return nil, err
	}

	m := len(atoms)
	effK := maxEdits
	if effK > m {
		effK = m
	}

	wm := &WuManberBitap{
		rawPattern: pattern,
		m:          m,
		maxEdits:   maxEdits,
		effectiveK: effK,
		opts:       opts,
		atomClass:  atoms,
	}

	if m <= 63 {
		wm.singleWord = true
		wm.singleTop = uint64(1) << uint(m-1)
		wm.singleAll = (uint64(1) << uint(m)) - 1
		for c := 0; c < 256; c++ {
			var mask uint64
			cw := c >> 6
			cb := uint(c & 63)
			for pos := 0; pos < m; pos++ {
				if (atoms[pos][cw]>>cb)&1 != 0 {
					mask |= uint64(1) << uint(pos)
				}
			}
			wm.singleMask[c] = mask
		}
		return wm, nil
	}

	words := (m + 63) / 64
	var lastMask uint64 = ^uint64(0)
	if rem := m % 64; rem != 0 {
		lastMask = (uint64(1) << uint(rem)) - 1
	}
	wm.words = words
	wm.lastMask = lastMask

	flatMasks := make([]uint64, 256*words)
	for c := 0; c < 256; c++ {
		slice := flatMasks[c*words : (c+1)*words]
		cw := c >> 6
		cb := uint(c & 63)
		for pos := 0; pos < m; pos++ {
			if (atoms[pos][cw]>>cb)&1 != 0 {
				slice[pos/64] |= uint64(1) << uint(pos%64)
			}
		}
		wm.multiMask[c] = slice
	}
	return wm, nil
}

// PatternLength returns the number of compiled pattern atoms m.
func (w *WuManberBitap) PatternLength() int {
	if w == nil {
		return 0
	}
	return w.m
}

// MaxEdits returns the configured edit distance threshold.
func (w *WuManberBitap) MaxEdits() int {
	if w == nil {
		return 0
	}
	return w.maxEdits
}

// IsSingleWord reports whether the matcher uses the fast single-word uint64 state (m <= 63).
func (w *WuManberBitap) IsSingleWord() bool {
	return w != nil && w.singleWord
}

func (w *WuManberBitap) atomMatchesByte(pos int, b byte) bool {
	return (w.atomClass[pos][b>>6]>>(b&63))&1 != 0
}

// ExactDPDistance computes the exact Wagner-Fischer (or Damerau-OSA when Transposition is set)
// edit distance between segment and the compiled pattern (honoring wildcards, character classes,
// and case-insensitive mode) with 0 heap allocations when m <= 256.
func (w *WuManberBitap) ExactDPDistance(segment string) int {
	if w == nil {
		return len(segment)
	}
	m := w.m
	n := len(segment)
	if n == 0 {
		return m
	}

	var stackBuf [3 * 257]int
	var prev2, prev, cur []int
	if m <= 256 {
		prev2 = stackBuf[0 : m+1]
		prev = stackBuf[257 : 257+m+1]
		cur = stackBuf[514 : 514+m+1]
	} else {
		prev2 = make([]int, m+1)
		prev = make([]int, m+1)
		cur = make([]int, m+1)
	}

	for i := 0; i <= m; i++ {
		prev[i] = i
	}

	trans := w.opts.Transposition
	for j := 1; j <= n; j++ {
		cur[0] = j
		bj := segment[j-1]
		var bjPrev byte
		if j >= 2 {
			bjPrev = segment[j-2]
		}
		for i := 1; i <= m; i++ {
			cost := 1
			if w.atomMatchesByte(i-1, bj) {
				cost = 0
			}
			v := prev[i-1] + cost
			if prev[i]+1 < v {
				v = prev[i] + 1
			}
			if cur[i-1]+1 < v {
				v = cur[i-1] + 1
			}
			if trans && i >= 2 && j >= 2 && w.atomMatchesByte(i-1, bjPrev) && w.atomMatchesByte(i-2, bj) {
				if prev2[i-2]+1 < v {
					v = prev2[i-2] + 1
				}
			}
			cur[i] = v
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[m]
}

func (w *WuManberBitap) exactDPDistanceBytes(segment []byte) int {
	m := w.m
	n := len(segment)
	if n == 0 {
		return m
	}

	var stackBuf [3 * 257]int
	var prev2, prev, cur []int
	if m <= 256 {
		prev2 = stackBuf[0 : m+1]
		prev = stackBuf[257 : 257+m+1]
		cur = stackBuf[514 : 514+m+1]
	} else {
		prev2 = make([]int, m+1)
		prev = make([]int, m+1)
		cur = make([]int, m+1)
	}

	for i := 0; i <= m; i++ {
		prev[i] = i
	}

	trans := w.opts.Transposition
	for j := 1; j <= n; j++ {
		cur[0] = j
		bj := segment[j-1]
		var bjPrev byte
		if j >= 2 {
			bjPrev = segment[j-2]
		}
		for i := 1; i <= m; i++ {
			cost := 1
			if w.atomMatchesByte(i-1, bj) {
				cost = 0
			}
			v := prev[i-1] + cost
			if prev[i]+1 < v {
				v = prev[i] + 1
			}
			if cur[i-1]+1 < v {
				v = cur[i-1] + 1
			}
			if trans && i >= 2 && j >= 2 && w.atomMatchesByte(i-1, bjPrev) && w.atomMatchesByte(i-2, bj) {
				if prev2[i-2]+1 < v {
					v = prev2[i-2] + 1
				}
			}
			cur[i] = v
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[m]
}

func (w *WuManberBitap) bestStartString(text string, endExcl int, targetDist int) int {
	if targetDist == 0 {
		return endExcl - w.m
	}
	minLen := w.m - targetDist
	if minLen < 0 {
		minLen = 0
	}
	maxLen := w.m + targetDist
	bestStart := endExcl
	for l := maxLen; l >= minLen; l-- {
		s := endExcl - l
		if s < 0 {
			continue
		}
		if w.ExactDPDistance(text[s:endExcl]) == targetDist {
			bestStart = s
			break
		}
	}
	return bestStart
}

func (w *WuManberBitap) bestStartBytes(text []byte, endExcl int, targetDist int) int {
	if targetDist == 0 {
		return endExcl - w.m
	}
	minLen := w.m - targetDist
	if minLen < 0 {
		minLen = 0
	}
	maxLen := w.m + targetDist
	bestStart := endExcl
	for l := maxLen; l >= minLen; l-- {
		s := endExcl - l
		if s < 0 {
			continue
		}
		if w.exactDPDistanceBytes(text[s:endExcl]) == targetDist {
			bestStart = s
			break
		}
	}
	return bestStart
}

// ============================================================================
// Single-Word (m <= 63) & Multi-Word (m > 63) Zero-Allocation Engines
// ============================================================================

// ContainsApprox reports whether text contains an approximate match of the compiled
// pattern within MaxEdits, executing with 0 heap allocations (for k <= 16, m <= 256).
func (w *WuManberBitap) ContainsApprox(text string) bool {
	if w == nil {
		return false
	}
	if w.effectiveK >= w.m {
		return true
	}
	if len(text) == 0 {
		return false
	}
	if w.singleWord {
		return w.containsSingleString(text)
	}
	return w.containsMultiString(text)
}

// ContainsApproxBytes reports whether text contains an approximate match of the compiled
// pattern within MaxEdits, executing with 0 heap allocations (for k <= 16, m <= 256).
func (w *WuManberBitap) ContainsApproxBytes(text []byte) bool {
	if w == nil {
		return false
	}
	if w.effectiveK >= w.m {
		return true
	}
	if len(text) == 0 {
		return false
	}
	if w.singleWord {
		return w.containsSingleBytes(text)
	}
	return w.containsMultiBytes(text)
}

func (w *WuManberBitap) containsSingleString(text string) bool {
	k := w.effectiveK
	top := w.singleTop
	allMask := w.singleAll

	if k == 0 {
		var r0 uint64
		for i := 0; i < len(text); i++ {
			r0 = ((r0 << 1) | 1) & w.singleMask[text[i]]
			if r0&top != 0 {
				return true
			}
		}
		return false
	}

	var stackCur, stackOld, stackTrans [maxStackEdits + 1]uint64
	var rCur, rOld, tState []uint64
	if k <= maxStackEdits {
		rCur = stackCur[:k+1]
		rOld = stackOld[:k+1]
		tState = stackTrans[:k+1]
	} else {
		rCur = make([]uint64, k+1)
		rOld = make([]uint64, k+1)
		tState = make([]uint64, k+1)
	}

	for d := 1; d <= k; d++ {
		rCur[d] = (uint64(1) << uint(d)) - 1
	}

	useTrans := w.opts.Transposition
	for i := 0; i < len(text); i++ {
		eq := w.singleMask[text[i]]
		for d := 0; d <= k; d++ {
			rOld[d] = rCur[d]
		}
		rCur[0] = ((rOld[0] << 1) | 1) & eq
		if rCur[0]&top != 0 {
			return true
		}

		if !useTrans {
			for d := 1; d <= k; d++ {
				prevOld := rOld[d-1]
				cur := (((rOld[d] << 1) | 1) & eq) | (((prevOld | rCur[d-1]) << 1) | 1) | prevOld
				cur &= allMask
				rCur[d] = cur
				if cur&top != 0 {
					return true
				}
			}
		} else {
			shrEq := eq >> 1
			for d := 1; d <= k; d++ {
				prevOld := rOld[d-1]
				transMatch := (tState[d] & eq) << 1
				cur := (((rOld[d] << 1) | 1) & eq) | (((prevOld | rCur[d-1]) << 1) | 1) | prevOld | transMatch
				cur &= allMask
				rCur[d] = cur
				tState[d] = ((prevOld << 1) | 1) & shrEq
				if cur&top != 0 {
					return true
				}
			}
		}
	}
	return false
}

func (w *WuManberBitap) containsSingleBytes(text []byte) bool {
	k := w.effectiveK
	top := w.singleTop
	allMask := w.singleAll

	if k == 0 {
		var r0 uint64
		for i := 0; i < len(text); i++ {
			r0 = ((r0 << 1) | 1) & w.singleMask[text[i]]
			if r0&top != 0 {
				return true
			}
		}
		return false
	}

	var stackCur, stackOld, stackTrans [maxStackEdits + 1]uint64
	var rCur, rOld, tState []uint64
	if k <= maxStackEdits {
		rCur = stackCur[:k+1]
		rOld = stackOld[:k+1]
		tState = stackTrans[:k+1]
	} else {
		rCur = make([]uint64, k+1)
		rOld = make([]uint64, k+1)
		tState = make([]uint64, k+1)
	}

	for d := 1; d <= k; d++ {
		rCur[d] = (uint64(1) << uint(d)) - 1
	}

	useTrans := w.opts.Transposition
	for i := 0; i < len(text); i++ {
		eq := w.singleMask[text[i]]
		for d := 0; d <= k; d++ {
			rOld[d] = rCur[d]
		}
		rCur[0] = ((rOld[0] << 1) | 1) & eq
		if rCur[0]&top != 0 {
			return true
		}

		if !useTrans {
			for d := 1; d <= k; d++ {
				prevOld := rOld[d-1]
				cur := (((rOld[d] << 1) | 1) & eq) | (((prevOld | rCur[d-1]) << 1) | 1) | prevOld
				cur &= allMask
				rCur[d] = cur
				if cur&top != 0 {
					return true
				}
			}
		} else {
			shrEq := eq >> 1
			for d := 1; d <= k; d++ {
				prevOld := rOld[d-1]
				transMatch := (tState[d] & eq) << 1
				cur := (((rOld[d] << 1) | 1) & eq) | (((prevOld | rCur[d-1]) << 1) | 1) | prevOld | transMatch
				cur &= allMask
				rCur[d] = cur
				tState[d] = ((prevOld << 1) | 1) & shrEq
				if cur&top != 0 {
					return true
				}
			}
		}
	}
	return false
}

func shr1MultiWord(dst, src []uint64) {
	last := len(src) - 1
	for idx := 0; idx < last; idx++ {
		dst[idx] = (src[idx] >> 1) | (src[idx+1] << 63)
	}
	dst[last] = src[last] >> 1
}

func (w *WuManberBitap) containsMultiString(text string) bool {
	found := false
	w.scanMultiCore(len(text), func(i int) byte { return text[i] }, func(_ int, _ int) bool {
		found = true
		return false
	})
	return found
}

func (w *WuManberBitap) containsMultiBytes(text []byte) bool {
	found := false
	w.scanMultiCore(len(text), func(i int) byte { return text[i] }, func(_ int, _ int) bool {
		found = true
		return false
	})
	return found
}

func (w *WuManberBitap) scanSingleCore(n int, byteAt func(int) byte, onHit func(endExcl int, dist int) bool) {
	k := w.effectiveK
	top := w.singleTop
	allMask := w.singleAll

	if k == 0 {
		var r0 uint64
		for i := 0; i < n; i++ {
			r0 = ((r0 << 1) | 1) & w.singleMask[byteAt(i)]
			if r0&top != 0 {
				if !onHit(i+1, 0) {
					return
				}
			}
		}
		return
	}

	var stackCur, stackOld, stackTrans [maxStackEdits + 1]uint64
	var rCur, rOld, tState []uint64
	if k <= maxStackEdits {
		rCur = stackCur[:k+1]
		rOld = stackOld[:k+1]
		tState = stackTrans[:k+1]
	} else {
		rCur = make([]uint64, k+1)
		rOld = make([]uint64, k+1)
		tState = make([]uint64, k+1)
	}

	for d := 1; d <= k; d++ {
		cnt := d
		if cnt > w.m {
			cnt = w.m
		}
		rCur[d] = (uint64(1) << uint(cnt)) - 1
	}

	useTrans := w.opts.Transposition
	for i := 0; i < n; i++ {
		eq := w.singleMask[byteAt(i)]
		for d := 0; d <= k; d++ {
			rOld[d] = rCur[d]
		}
		rCur[0] = ((rOld[0] << 1) | 1) & eq

		if !useTrans {
			for d := 1; d <= k; d++ {
				prevOld := rOld[d-1]
				cur := (((rOld[d] << 1) | 1) & eq) | (((prevOld | rCur[d-1]) << 1) | 1) | prevOld
				rCur[d] = cur & allMask
			}
		} else {
			shrEq := eq >> 1
			for d := 1; d <= k; d++ {
				prevOld := rOld[d-1]
				transMatch := (tState[d] & eq) << 1
				cur := (((rOld[d] << 1) | 1) & eq) | (((prevOld | rCur[d-1]) << 1) | 1) | prevOld | transMatch
				rCur[d] = cur & allMask
				tState[d] = ((prevOld << 1) | 1) & shrEq
			}
		}

		for d := 0; d <= k; d++ {
			if rCur[d]&top != 0 {
				if !onHit(i+1, d) {
					return
				}
				break
			}
		}
	}
}

func (w *WuManberBitap) scanMultiCore(n int, byteAt func(int) byte, onHit func(endExcl int, dist int) bool) {
	k := w.effectiveK
	words := w.words
	lastMask := w.lastMask
	topWord := (w.m - 1) / 64
	topBitMask := uint64(1) << uint((w.m-1)%64)

	var stackFlat [3 * (maxStackEdits + 1) * maxStackWords]uint64
	var stackTmp [5 * maxStackWords]uint64

	var flat []uint64
	var tmpShift, tmpOr, tmpDelShift, tmpShrEq, tmpTrans []uint64

	stride := words
	totalSlots := (k + 1) * stride
	if k <= maxStackEdits && words <= maxStackWords {
		flat = stackFlat[:3*totalSlots]
		tmpShift = stackTmp[0:words]
		tmpOr = stackTmp[words : 2*words]
		tmpDelShift = stackTmp[2*words : 3*words]
		tmpShrEq = stackTmp[3*words : 4*words]
		tmpTrans = stackTmp[4*words : 5*words]
	} else {
		flat = make([]uint64, 3*totalSlots)
		tmp := make([]uint64, 5*words)
		tmpShift = tmp[0:words]
		tmpOr = tmp[words : 2*words]
		tmpDelShift = tmp[2*words : 3*words]
		tmpShrEq = tmp[3*words : 4*words]
		tmpTrans = tmp[4*words : 5*words]
	}

	rCurBase := 0
	rOldBase := totalSlots
	tBase := 2 * totalSlots

	for d := 1; d <= k; d++ {
		cnt := d
		if cnt > w.m {
			cnt = w.m
		}
		setPrefixOnes(flat[rCurBase+d*stride:rCurBase+(d+1)*stride], cnt)
	}

	useTrans := w.opts.Transposition
	for i := 0; i < n; i++ {
		eq := w.multiMask[byteAt(i)]
		copy(flat[rOldBase:rOldBase+totalSlots], flat[rCurBase:rCurBase+totalSlots])

		// d = 0 exact transition
		rOld0 := flat[rOldBase : rOldBase+stride]
		rCur0 := flat[rCurBase : rCurBase+stride]
		shl1Bitset(tmpShift, rOld0, 1, lastMask)
		for wd := 0; wd < words; wd++ {
			rCur0[wd] = tmpShift[wd] & eq[wd]
		}

		if useTrans && k > 0 {
			shr1MultiWord(tmpShrEq, eq)
		}

		for d := 1; d <= k; d++ {
			rOldD := flat[rOldBase+d*stride : rOldBase+(d+1)*stride]
			rOldPrev := flat[rOldBase+(d-1)*stride : rOldBase+d*stride]
			rCurPrev := flat[rCurBase+(d-1)*stride : rCurBase+d*stride]
			rCurD := flat[rCurBase+d*stride : rCurBase+(d+1)*stride]

			shl1Bitset(tmpShift, rOldD, 1, lastMask)
			for wd := 0; wd < words; wd++ {
				tmpOr[wd] = rOldPrev[wd] | rCurPrev[wd]
			}
			shl1Bitset(tmpDelShift, tmpOr, 1, lastMask)

			if !useTrans {
				for wd := 0; wd < words; wd++ {
					rCurD[wd] = (tmpShift[wd] & eq[wd]) | tmpDelShift[wd] | rOldPrev[wd]
				}
				rCurD[words-1] &= lastMask
			} else {
				tSlot := flat[tBase+d*stride : tBase+(d+1)*stride]
				for wd := 0; wd < words; wd++ {
					tmpOr[wd] = tSlot[wd] & eq[wd]
				}
				shl1Bitset(tmpTrans, tmpOr, 0, lastMask)
				for wd := 0; wd < words; wd++ {
					rCurD[wd] = (tmpShift[wd] & eq[wd]) | tmpDelShift[wd] | rOldPrev[wd] | tmpTrans[wd]
				}
				rCurD[words-1] &= lastMask

				// Update tSlot[d] = ((rOld[d-1] << 1) | 1) & (eq >> 1)
				shl1Bitset(tmpShift, rOldPrev, 1, lastMask)
				for wd := 0; wd < words; wd++ {
					tSlot[wd] = tmpShift[wd] & tmpShrEq[wd]
				}
			}
		}

		for d := 0; d <= k; d++ {
			if flat[rCurBase+d*stride+topWord]&topBitMask != 0 {
				if !onHit(i+1, d) {
					return
				}
				break
			}
		}
	}
}

// ScanApproxCallback scans text and invokes fn for every end position achieving edit distance
// <= MaxEdits with 0 heap allocations (for m <= 256, k <= 16). Returning false from fn stops scanning.
func (w *WuManberBitap) ScanApproxCallback(text string, fn func(match ApproxMatch) bool) int {
	if w == nil || len(text) == 0 {
		return 0
	}
	count := 0
	emit := func(endExcl int, dist int) bool {
		start := w.bestStartString(text, endExcl, dist)
		count++
		if fn != nil {
			return fn(ApproxMatch{
				StartIndex:   start,
				EndIndex:     endExcl,
				EditDistance: dist,
				MatchedText:  text[start:endExcl],
			})
		}
		return true
	}
	if w.singleWord {
		w.scanSingleCore(len(text), func(i int) byte { return text[i] }, emit)
	} else {
		w.scanMultiCore(len(text), func(i int) byte { return text[i] }, emit)
	}
	return count
}

// ScanApproxBytesCallback scans a byte slice with 0 heap allocations (for m <= 256, k <= 16),
// reporting (startIndex, endIndex, editDistance) for each approximate match.
func (w *WuManberBitap) ScanApproxBytesCallback(text []byte, fn func(startIndex, endIndex, editDistance int) bool) int {
	if w == nil || len(text) == 0 {
		return 0
	}
	count := 0
	emit := func(endExcl int, dist int) bool {
		start := w.bestStartBytes(text, endExcl, dist)
		count++
		if fn != nil {
			return fn(start, endExcl, dist)
		}
		return true
	}
	if w.singleWord {
		w.scanSingleCore(len(text), func(i int) byte { return text[i] }, emit)
	} else {
		w.scanMultiCore(len(text), func(i int) byte { return text[i] }, emit)
	}
	return count
}

// FindAllApprox returns all approximate matches in text within MaxEdits.
func (w *WuManberBitap) FindAllApprox(text string) []ApproxMatch {
	var out []ApproxMatch
	w.ScanApproxCallback(text, func(m ApproxMatch) bool {
		out = append(out, m)
		return true
	})
	return out
}

// FindAllApproxBytes returns all approximate matches in text within MaxEdits.
func (w *WuManberBitap) FindAllApproxBytes(text []byte) []ApproxMatch {
	var out []ApproxMatch
	w.ScanApproxBytesCallback(text, func(start, end, dist int) bool {
		out = append(out, ApproxMatch{
			StartIndex:   start,
			EndIndex:     end,
			EditDistance: dist,
			MatchedText:  string(text[start:end]),
		})
		return true
	})
	return out
}
