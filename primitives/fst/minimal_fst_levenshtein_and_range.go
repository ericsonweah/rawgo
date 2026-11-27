package fst

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
)

// Version is the semantic version of RawGo's standalone FST primitive.
const Version = "v0.2.0"

// ============================================================================
// v0.2.0 Part 1: Mihov–Maurel Incremental Minimal Acyclic FST
//                (MinimalFSTBuilder & Flat-Image 0-Alloc CompiledFST)
// ============================================================================

const (
	compiledFSTMagic   uint32 = 0x54534652 // "RFST" little-endian
	compiledFSTVersion uint16 = 2
	compiledHeaderSize        = 32

	stateFlagFinal          byte = 1 << 0
	stateFlagHasFinalOutput byte = 1 << 1
	stateFlagHasEdgeOutputs byte = 1 << 2

	defaultBuilderRegistryCap = 65536
	registryAssociativity     = 4
)

// FSTPrefixMatch represents a key in a CompiledFST that matches a prefix of an input byte slice.
type FSTPrefixMatch struct {
	Prefix []byte `json:"prefix"`
	Value  uint64 `json:"value"`
}

type builderEdge struct {
	label  byte
	output uint64
	target uint32 // byte offset in flat image
}

type builderTempState struct {
	final       bool
	finalOutput uint64
	edges       []builderEdge
}

func (s *builderTempState) reset() {
	s.final = false
	s.finalOutput = 0
	s.edges = s.edges[:0]
}

type registrySet struct {
	offsets [registryAssociativity]uint32
	hashes  [registryAssociativity]uint64
	clock   uint8
}

// MinimalFSTBuilder incrementally constructs a Mihov–Maurel minimal acyclic subsequential
// transducer mapping sorted []byte keys to uint64 values, serializing states bottom-up
// directly into a flat byte image using a bounded 4-way set-associative state registry.
type MinimalFSTBuilder struct {
	buf            []byte
	frontier       []builderTempState
	prevKey        []byte
	hasPrev        bool
	finished       bool
	numEntries     uint64
	numStates      uint32
	numTransitions uint32
	registryHits   int
	sets           []registrySet
	setMask        uint64
}

// NewMinimalFSTBuilder returns a streaming MinimalFSTBuilder with the default bounded
// state-registry capacity (65,536 states).
func NewMinimalFSTBuilder() *MinimalFSTBuilder {
	return NewMinimalFSTBuilderWithCapacity(defaultBuilderRegistryCap)
}

// NewMinimalFSTBuilderWithCapacity returns a streaming MinimalFSTBuilder whose deduplication
// hash registry is bounded to at most registryCap state slots rounded up to a power-of-two set count.
func NewMinimalFSTBuilderWithCapacity(registryCap int) *MinimalFSTBuilder {
	if registryCap < registryAssociativity {
		registryCap = registryAssociativity
	}
	numSets := 1
	for numSets*registryAssociativity < registryCap {
		numSets <<= 1
	}
	buf := make([]byte, compiledHeaderSize, 4096)
	frontier := make([]builderTempState, 64)
	return &MinimalFSTBuilder{
		buf:      buf,
		frontier: frontier,
		sets:     make([]registrySet, numSets),
		setMask:  uint64(numSets - 1),
	}
}

// Len returns the number of keys inserted so far.
func (b *MinimalFSTBuilder) Len() int {
	return int(b.numEntries)
}

// RegistryHits returns the number of right-language state deduplication cache hits achieved during construction.
func (b *MinimalFSTBuilder) RegistryHits() int {
	return b.registryHits
}

func (b *MinimalFSTBuilder) ensureFrontier(needLen int) {
	if needLen < len(b.frontier) {
		return
	}
	newCap := len(b.frontier) * 2
	if newCap <= needLen {
		newCap = needLen + 16
	}
	grown := make([]builderTempState, newCap)
	copy(grown, b.frontier)
	b.frontier = grown
}

// InsertString inserts a UTF-8 key and uint64 value in strictly ascending byte-lexicographical order.
func (b *MinimalFSTBuilder) InsertString(key string, val uint64) error {
	return b.Insert([]byte(key), val)
}

// Insert inserts key and val into the transducer stream. Keys must be supplied in strictly
// increasing lexicographical byte order.
func (b *MinimalFSTBuilder) Insert(key []byte, val uint64) error {
	if b.finished {
		return errors.New("fst: builder already finished")
	}
	if b.hasPrev && bytes.Compare(key, b.prevKey) <= 0 {
		return fmt.Errorf("fst: keys must be strictly ascending (%q after %q)", key, b.prevKey)
	}

	b.ensureFrontier(len(key) + 1)

	lcp := 0
	if b.hasPrev {
		limit := len(b.prevKey)
		if len(key) < limit {
			limit = len(key)
		}
		for lcp < limit && b.prevKey[lcp] == key[lcp] {
			lcp++
		}
		// 1. Freeze diverging suffix states of prevKey from len(prevKey) down to lcp + 1.
		for i := len(b.prevKey); i >= lcp+1; i-- {
			childOff := b.compileOrDeduplicate(&b.frontier[i])
			b.frontier[i].reset()
			parentEdges := b.frontier[i-1].edges
			parentEdges[len(parentEdges)-1].target = childOff
		}
	}

	// 2. Push common prefix outputs along shared path 0 .. lcp-1.
	remaining := val
	for i := 0; i < lcp; i++ {
		edges := b.frontier[i].edges
		lastIdx := len(edges) - 1
		existingOut := edges[lastIdx].output
		common := existingOut
		if remaining < common {
			common = remaining
		}
		suffixDiff := existingOut - common
		edges[lastIdx].output = common
		remaining -= common
		if suffixDiff > 0 {
			nextSt := &b.frontier[i+1]
			for j := range nextSt.edges {
				nextSt.edges[j].output += suffixDiff
			}
			if nextSt.final {
				nextSt.finalOutput += suffixDiff
			}
		}
	}

	// 3. Append new suffix transitions lcp .. len(key)-1.
	if len(key) == 0 {
		b.frontier[0].final = true
		b.frontier[0].finalOutput = remaining
	} else {
		for i := lcp; i < len(key); i++ {
			b.frontier[i+1].reset()
			edgeOut := uint64(0)
			if i == lcp {
				edgeOut = remaining
				remaining = 0
			}
			b.frontier[i].edges = append(b.frontier[i].edges, builderEdge{
				label:  key[i],
				output: edgeOut,
			})
		}
		b.frontier[len(key)].final = true
		b.frontier[len(key)].finalOutput = 0
	}

	b.prevKey = append(b.prevKey[:0], key...)
	b.hasPrev = true
	b.numEntries++
	return nil
}

func hashBuilderState(ts *builderTempState) uint64 {
	// SplitMix64 / FNV-inspired structural mixer with zero heap allocations.
	var h uint64 = 0x9e3779b97f4a7c15
	if ts.final {
		h ^= 0xbf58476d1ce4e5b9 ^ (ts.finalOutput * 0x94d049bb133111eb)
	}
	h = mix64(h ^ uint64(len(ts.edges)))
	for i := range ts.edges {
		e := ts.edges[i]
		v := uint64(e.label) | (uint64(e.target) << 8)
		h = mix64(h ^ v)
		h = mix64(h ^ e.output)
	}
	if h == 0 {
		return 1
	}
	return h
}

func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func serializedStateEquals(image []byte, off uint32, ts *builderTempState) bool {
	pos := int(off)
	if pos+3 > len(image) {
		return false
	}
	flags := image[pos]
	isFinal := (flags & stateFlagFinal) != 0
	if isFinal != ts.final {
		return false
	}
	deg := int(binary.LittleEndian.Uint16(image[pos+1 : pos+3]))
	if deg != len(ts.edges) {
		return false
	}
	cur := pos + 3
	var serFinalOut uint64
	if (flags & stateFlagHasFinalOutput) != 0 {
		serFinalOut = binary.LittleEndian.Uint64(image[cur : cur+8])
		cur += 8
	}
	if ts.final && serFinalOut != ts.finalOutput {
		return false
	}
	labels := image[cur : cur+deg]
	for i := 0; i < deg; i++ {
		if labels[i] != ts.edges[i].label {
			return false
		}
	}
	cur += deg
	for i := 0; i < deg; i++ {
		tgt := binary.LittleEndian.Uint32(image[cur+i*4 : cur+i*4+4])
		if tgt != ts.edges[i].target {
			return false
		}
	}
	cur += deg * 4
	hasEdgeOut := (flags & stateFlagHasEdgeOutputs) != 0
	if !hasEdgeOut {
		for i := 0; i < deg; i++ {
			if ts.edges[i].output != 0 {
				return false
			}
		}
		return true
	}
	for i := 0; i < deg; i++ {
		out := binary.LittleEndian.Uint64(image[cur+i*8 : cur+i*8+8])
		if out != ts.edges[i].output {
			return false
		}
	}
	return true
}

func (b *MinimalFSTBuilder) compileOrDeduplicate(ts *builderTempState) uint32 {
	h := hashBuilderState(ts)
	setIdx := h & b.setMask
	set := &b.sets[setIdx]
	for way := 0; way < registryAssociativity; way++ {
		if set.hashes[way] == h && set.offsets[way] != 0 {
			candOff := set.offsets[way]
			if serializedStateEquals(b.buf, candOff, ts) {
				b.registryHits++
				return candOff
			}
		}
	}

	// Serialize state directly into flat image b.buf:
	//   [0]            flags (bit0: final, bit1: hasFinalOutput, bit2: hasEdgeOutputs)
	//   [1:3]          degree uint16 LE
	//   [optional 8B]  finalOutput uint64 LE
	//   [deg B]        sorted edge labels
	//   [deg * 4B]     target offsets uint32 LE
	//   [opt deg * 8B] edge outputs uint64 LE (present iff any edge output != 0)
	off := uint32(len(b.buf))
	deg := len(ts.edges)
	var flags byte
	if ts.final {
		flags |= stateFlagFinal
		if ts.finalOutput != 0 {
			flags |= stateFlagHasFinalOutput
		}
	}
	hasEdgeOut := false
	for i := 0; i < deg; i++ {
		if ts.edges[i].output != 0 {
			hasEdgeOut = true
			break
		}
	}
	if hasEdgeOut {
		flags |= stateFlagHasEdgeOutputs
	}

	var hdr [11]byte
	hdr[0] = flags
	binary.LittleEndian.PutUint16(hdr[1:3], uint16(deg))
	if (flags & stateFlagHasFinalOutput) != 0 {
		binary.LittleEndian.PutUint64(hdr[3:11], ts.finalOutput)
		b.buf = append(b.buf, hdr[:11]...)
	} else {
		b.buf = append(b.buf, hdr[:3]...)
	}

	for i := 0; i < deg; i++ {
		b.buf = append(b.buf, ts.edges[i].label)
	}
	var u32 [4]byte
	for i := 0; i < deg; i++ {
		binary.LittleEndian.PutUint32(u32[:], ts.edges[i].target)
		b.buf = append(b.buf, u32[:]...)
	}
	if hasEdgeOut {
		var u64 [8]byte
		for i := 0; i < deg; i++ {
			binary.LittleEndian.PutUint64(u64[:], ts.edges[i].output)
			b.buf = append(b.buf, u64[:]...)
		}
	}

	b.numStates++
	b.numTransitions += uint32(deg)

	way := set.clock & (registryAssociativity - 1)
	set.hashes[way] = h
	set.offsets[way] = off
	set.clock++

	return off
}

// Finish freezes the remaining active frontier, writes the header and Castagnoli/IEEE checksum,
// and returns an immutable flat-image CompiledFST.
func (b *MinimalFSTBuilder) Finish() (*CompiledFST, error) {
	if b.finished {
		return nil, errors.New("fst: builder already finished")
	}
	b.finished = true

	var rootOff uint32
	if b.hasPrev {
		for i := len(b.prevKey); i >= 1; i-- {
			childOff := b.compileOrDeduplicate(&b.frontier[i])
			b.frontier[i].reset()
			parentEdges := b.frontier[i-1].edges
			parentEdges[len(parentEdges)-1].target = childOff
		}
		rootOff = b.compileOrDeduplicate(&b.frontier[0])
		b.frontier[0].reset()
	}

	image := make([]byte, len(b.buf))
	copy(image, b.buf)

	var flags uint16
	if b.hasPrev {
		flags |= 1
	}
	binary.LittleEndian.PutUint32(image[0:4], compiledFSTMagic)
	binary.LittleEndian.PutUint16(image[4:6], compiledFSTVersion)
	binary.LittleEndian.PutUint16(image[6:8], flags)
	binary.LittleEndian.PutUint64(image[8:16], b.numEntries)
	binary.LittleEndian.PutUint32(image[16:20], b.numStates)
	binary.LittleEndian.PutUint32(image[20:24], b.numTransitions)
	binary.LittleEndian.PutUint32(image[24:28], rootOff)
	sum := crc32.ChecksumIEEE(image[0:28]) ^ crc32.ChecksumIEEE(image[compiledHeaderSize:])
	binary.LittleEndian.PutUint32(image[28:32], sum)

	return &CompiledFST{
		data:           image,
		rootOffset:     rootOff,
		hasRoot:        b.hasPrev,
		numEntries:     b.numEntries,
		numStates:      b.numStates,
		numTransitions: b.numTransitions,
	}, nil
}

// BuildCompiledFST builds a flat-image CompiledFST from a sorted slice of LexiconEntry items.
func BuildCompiledFST(entries []LexiconEntry) (*CompiledFST, error) {
	builder := NewMinimalFSTBuilder()
	for i := range entries {
		if err := builder.InsertString(entries[i].Key, entries[i].Value); err != nil {
			return nil, err
		}
	}
	return builder.Finish()
}

// CompiledFST is an immutable Minimal Acyclic Deterministic Subsequential FST backed by a
// single flat []byte image supporting 0-allocation point lookups, prefix walks, range cursors,
// and Schulz–Mihov Levenshtein automaton intersection.
type CompiledFST struct {
	data           []byte
	rootOffset     uint32
	hasRoot        bool
	numEntries     uint64
	numStates      uint32
	numTransitions uint32
}

// LoadCompiledFST validates and wraps a serialized CompiledFST byte image.
func LoadCompiledFST(image []byte) (*CompiledFST, error) {
	if len(image) < compiledHeaderSize {
		return nil, errors.New("fst: truncated CompiledFST image")
	}
	if binary.LittleEndian.Uint32(image[0:4]) != compiledFSTMagic {
		return nil, errors.New("fst: invalid CompiledFST magic")
	}
	if binary.LittleEndian.Uint16(image[4:6]) != compiledFSTVersion {
		return nil, errors.New("fst: unsupported CompiledFST version")
	}
	wantCRC := binary.LittleEndian.Uint32(image[28:32])
	gotCRC := crc32.ChecksumIEEE(image[0:28]) ^ crc32.ChecksumIEEE(image[compiledHeaderSize:])
	if wantCRC != gotCRC {
		return nil, errors.New("fst: CompiledFST checksum mismatch")
	}
	flags := binary.LittleEndian.Uint16(image[6:8])
	hasRoot := (flags & 1) != 0
	rootOff := binary.LittleEndian.Uint32(image[24:28])
	if hasRoot && int(rootOff) >= len(image) {
		return nil, errors.New("fst: invalid CompiledFST root offset")
	}
	return &CompiledFST{
		data:           image,
		rootOffset:     rootOff,
		hasRoot:        hasRoot,
		numEntries:     binary.LittleEndian.Uint64(image[8:16]),
		numStates:      binary.LittleEndian.Uint32(image[16:20]),
		numTransitions: binary.LittleEndian.Uint32(image[20:24]),
	}, nil
}

// Bytes returns the underlying flat serialized FST image.
func (f *CompiledFST) Bytes() []byte {
	if f == nil {
		return nil
	}
	return f.data
}

// SizeBytes returns the total byte size of the flat serialized FST image.
func (f *CompiledFST) SizeBytes() int {
	if f == nil {
		return 0
	}
	return len(f.data)
}

// Len returns the number of keys stored in the FST.
func (f *CompiledFST) Len() int {
	if f == nil {
		return 0
	}
	return int(f.numEntries)
}

// NumStates returns the total number of deduplicated states in the FST.
func (f *CompiledFST) NumStates() int {
	if f == nil {
		return 0
	}
	return int(f.numStates)
}

// NumTransitions returns the total number of byte transitions in the FST.
func (f *CompiledFST) NumTransitions() int {
	if f == nil {
		return 0
	}
	return int(f.numTransitions)
}

// decodeStateHeader decodes state metadata at offset off in data with zero allocations.
func decodeStateHeader(data []byte, off uint32) (flags byte, deg int, finalOut uint64, labelsOff int, targetsOff int, outputsOff int) {
	pos := int(off)
	flags = data[pos]
	deg = int(binary.LittleEndian.Uint16(data[pos+1 : pos+3]))
	cur := pos + 3
	if (flags & stateFlagHasFinalOutput) != 0 {
		finalOut = binary.LittleEndian.Uint64(data[cur : cur+8])
		cur += 8
	}
	labelsOff = cur
	targetsOff = cur + deg
	outputsOff = targetsOff + deg*4
	return
}

func findLabelIndex(labels []byte, b byte) int {
	n := len(labels)
	if n <= 16 {
		for i := 0; i < n; i++ {
			c := labels[i]
			if c == b {
				return i
			}
			if c > b {
				return -1
			}
		}
		return -1
	}
	lo, hi := 0, n-1
	for lo <= hi {
		mid := int(uint(lo+hi) >> 1)
		c := labels[mid]
		if c == b {
			return mid
		}
		if c < b {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return -1
}

func lowerBoundLabelIndex(labels []byte, b byte) int {
	lo, hi := 0, len(labels)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if labels[mid] < b {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// Get performs an exact 0-allocation lookup of key directly over the flat byte image.
func (f *CompiledFST) Get(key []byte) (uint64, bool) {
	if f == nil || !f.hasRoot {
		return 0, false
	}
	data := f.data
	curOff := f.rootOffset
	var acc uint64
	for i := 0; i < len(key); i++ {
		b := key[i]
		flags, deg, _, labelsOff, targetsOff, outputsOff := decodeStateHeader(data, curOff)
		if deg == 0 {
			return 0, false
		}
		idx := findLabelIndex(data[labelsOff:labelsOff+deg], b)
		if idx < 0 {
			return 0, false
		}
		if (flags & stateFlagHasEdgeOutputs) != 0 {
			acc += binary.LittleEndian.Uint64(data[outputsOff+idx*8 : outputsOff+idx*8+8])
		}
		curOff = binary.LittleEndian.Uint32(data[targetsOff+idx*4 : targetsOff+idx*4+4])
	}
	flags, _, finalOut, _, _, _ := decodeStateHeader(data, curOff)
	if (flags & stateFlagFinal) == 0 {
		return 0, false
	}
	return acc + finalOut, true
}

// GetString performs an exact 0-allocation lookup of string key directly over the flat byte image.
func (f *CompiledFST) GetString(key string) (uint64, bool) {
	if f == nil || !f.hasRoot {
		return 0, false
	}
	data := f.data
	curOff := f.rootOffset
	var acc uint64
	for i := 0; i < len(key); i++ {
		b := key[i]
		flags, deg, _, labelsOff, targetsOff, outputsOff := decodeStateHeader(data, curOff)
		if deg == 0 {
			return 0, false
		}
		idx := findLabelIndex(data[labelsOff:labelsOff+deg], b)
		if idx < 0 {
			return 0, false
		}
		if (flags & stateFlagHasEdgeOutputs) != 0 {
			acc += binary.LittleEndian.Uint64(data[outputsOff+idx*8 : outputsOff+idx*8+8])
		}
		curOff = binary.LittleEndian.Uint32(data[targetsOff+idx*4 : targetsOff+idx*4+4])
	}
	flags, _, finalOut, _, _, _ := decodeStateHeader(data, curOff)
	if (flags & stateFlagFinal) == 0 {
		return 0, false
	}
	return acc + finalOut, true
}

// CommonPrefixIter walks input byte-by-byte from the root with 0 allocations, invoking visit
// for every dictionary key that is a prefix of input in ascending prefix-length order.
func (f *CompiledFST) CommonPrefixIter(input []byte, visit func(prefix []byte, val uint64) bool) {
	if f == nil || !f.hasRoot {
		return
	}
	data := f.data
	curOff := f.rootOffset
	var acc uint64
	for i := 0; ; i++ {
		flags, deg, finalOut, labelsOff, targetsOff, outputsOff := decodeStateHeader(data, curOff)
		if (flags & stateFlagFinal) != 0 {
			if !visit(input[:i:i], acc+finalOut) {
				return
			}
		}
		if i >= len(input) || deg == 0 {
			return
		}
		idx := findLabelIndex(data[labelsOff:labelsOff+deg], input[i])
		if idx < 0 {
			return
		}
		if (flags & stateFlagHasEdgeOutputs) != 0 {
			acc += binary.LittleEndian.Uint64(data[outputsOff+idx*8 : outputsOff+idx*8+8])
		}
		curOff = binary.LittleEndian.Uint32(data[targetsOff+idx*4 : targetsOff+idx*4+4])
	}
}

// CommonPrefixSearchInto appends all prefixes of input present in f to dst (0 allocations when dst has capacity).
func (f *CompiledFST) CommonPrefixSearchInto(input []byte, dst []FSTPrefixMatch) []FSTPrefixMatch {
	f.CommonPrefixIter(input, func(prefix []byte, val uint64) bool {
		dst = append(dst, FSTPrefixMatch{Prefix: prefix, Value: val})
		return true
	})
	return dst
}

// CommonPrefixSearch returns all dictionary entries in f that are prefixes of input, ordered shortest-first.
func (f *CompiledFST) CommonPrefixSearch(input []byte) []FSTPrefixMatch {
	return f.CommonPrefixSearchInto(input, nil)
}

type rangeFrame struct {
	stateOff    uint32
	edgeIdx     int
	deg         int
	flags       byte
	labelsOff   int
	targetsOff  int
	outputsOff  int
	accOut      uint64
	depth       int
	lowBounded  bool
	highBounded bool
	visitedSelf bool
}

// FSTRangeIterator streams (key, value) entries within [low, high] in lexicographical order
// directly over a CompiledFST flat image without scanning outside the boundary paths.
type FSTRangeIterator struct {
	fst     *CompiledFST
	low     []byte
	high    []byte
	hasLow  bool
	hasHigh bool
	stack   []rangeFrame
	keyBuf  []byte
	curVal  uint64
	valid   bool
	done    bool
}

// RangeIter returns a lexicographical cursor over all keys k in f satisfying low <= k <= high.
// Passing nil for low starts from the minimum key; passing nil for high iterates through the maximum key.
func (f *CompiledFST) RangeIter(low, high []byte) *FSTRangeIterator {
	it := &FSTRangeIterator{
		fst:     f,
		low:     low,
		high:    high,
		hasLow:  low != nil,
		hasHigh: high != nil,
	}
	if f == nil || !f.hasRoot {
		it.done = true
		return it
	}
	if it.hasLow && it.hasHigh && bytes.Compare(low, high) > 0 {
		it.done = true
		return it
	}
	it.stack = make([]rangeFrame, 0, 32)
	it.keyBuf = make([]byte, 0, 32)
	it.pushState(f.rootOffset, 0, 0, it.hasLow, it.hasHigh)
	return it
}

func (it *FSTRangeIterator) pushState(off uint32, acc uint64, depth int, lowB, highB bool) {
	flags, deg, _, labelsOff, targetsOff, outputsOff := decodeStateHeader(it.fst.data, off)
	startEdge := 0
	if lowB && depth < len(it.low) && deg > 0 {
		startEdge = lowerBoundLabelIndex(it.fst.data[labelsOff:labelsOff+deg], it.low[depth])
	}
	it.stack = append(it.stack, rangeFrame{
		stateOff:    off,
		edgeIdx:     startEdge,
		deg:         deg,
		flags:       flags,
		labelsOff:   labelsOff,
		targetsOff:  targetsOff,
		outputsOff:  outputsOff,
		accOut:      acc,
		depth:       depth,
		lowBounded:  lowB,
		highBounded: highB,
	})
}

// Next advances the range iterator to the next matching entry in [low, high], returning false when exhausted.
// Next performs 0 heap allocations per step once initialized.
func (it *FSTRangeIterator) Next() bool {
	if it.done {
		it.valid = false
		return false
	}
	data := it.fst.data
	for len(it.stack) > 0 {
		topIdx := len(it.stack) - 1
		fr := &it.stack[topIdx]
		it.keyBuf = it.keyBuf[:fr.depth]

		if !fr.visitedSelf {
			fr.visitedSelf = true
			if (fr.flags & stateFlagFinal) != 0 {
				// If lowBounded, key of length fr.depth is >= low iff fr.depth >= len(low).
				// If highBounded, key of length fr.depth is always <= high because every prefix byte matched high[:fr.depth].
				if !fr.lowBounded || fr.depth >= len(it.low) {
					var finalOut uint64
					if (fr.flags & stateFlagHasFinalOutput) != 0 {
						finalOut = binary.LittleEndian.Uint64(data[int(fr.stateOff)+3 : int(fr.stateOff)+11])
					}
					it.curVal = fr.accOut + finalOut
					it.valid = true
					return true
				}
			}
		}

		// If highBounded and len(high) == fr.depth, any outgoing edge extends key strictly past high!
		if fr.highBounded && fr.depth >= len(it.high) {
			it.stack = it.stack[:topIdx]
			continue
		}

		if fr.edgeIdx >= fr.deg {
			it.stack = it.stack[:topIdx]
			continue
		}

		idx := fr.edgeIdx
		fr.edgeIdx++
		lbl := data[fr.labelsOff+idx]

		if fr.highBounded && lbl > it.high[fr.depth] {
			// Since edge labels are sorted ascending, no remaining edge in this state or any later sibling can be <= high!
			it.stack = it.stack[:topIdx]
			continue
		}

		childLowB := fr.lowBounded && fr.depth < len(it.low) && lbl == it.low[fr.depth]
		childHighB := fr.highBounded && lbl == it.high[fr.depth]

		var edgeOut uint64
		if (fr.flags & stateFlagHasEdgeOutputs) != 0 {
			edgeOut = binary.LittleEndian.Uint64(data[fr.outputsOff+idx*8 : fr.outputsOff+idx*8+8])
		}
		childOff := binary.LittleEndian.Uint32(data[fr.targetsOff+idx*4 : fr.targetsOff+idx*4+4])

		it.keyBuf = append(it.keyBuf[:fr.depth], lbl)
		it.pushState(childOff, fr.accOut+edgeOut, fr.depth+1, childLowB, childHighB)
	}

	it.done = true
	it.valid = false
	return false
}

// Key returns the current entry's key slice (valid until the next call to Next).
func (it *FSTRangeIterator) Key() []byte {
	if !it.valid {
		return nil
	}
	return it.keyBuf
}

// KeyString returns a string copy of the current entry's key.
func (it *FSTRangeIterator) KeyString() string {
	if !it.valid {
		return ""
	}
	return string(it.keyBuf)
}

// Value returns the current entry's uint64 value.
func (it *FSTRangeIterator) Value() uint64 {
	if !it.valid {
		return 0
	}
	return it.curVal
}

// Entry returns the current (key, value) pair (key is valid until the next call to Next).
func (it *FSTRangeIterator) Entry() ([]byte, uint64) {
	return it.Key(), it.Value()
}

// Collect materializes all remaining entries of the iterator as []LexiconEntry.
func (it *FSTRangeIterator) Collect() []LexiconEntry {
	var out []LexiconEntry
	for it.Next() {
		out = append(out, LexiconEntry{
			Key:   string(it.keyBuf),
			Value: it.curVal,
		})
	}
	return out
}

// ============================================================================
// v0.2.0 Part 2: Schulz–Mihov Parametric / Sparse Levenshtein Automaton &
//                CompiledFST Fuzzy Intersection (Standard & Damerau–OSA)
// ============================================================================

// LevenshteinAutomaton is a compiled Schulz–Mihov / Sparse Deterministic Levenshtein Automaton
// over character-equivalence classes supporting exact edit distance k in {0, 1, 2} (and up to 4),
// with optional Damerau–OSA adjacent transpositions.
type LevenshteinAutomaton struct {
	query      []byte
	maxEdits   int
	damerauOSA bool
	numClasses int
	charClass  [256]uint8
	classRep   []byte
	trans      []int32 // [state * numClasses + class] -> nextState (-1 for dead sink)
	distAtEnd  []uint8 // edit distance at final query column m (maxEdits+1 if > maxEdits)
	numStates  int
}

// NewLevenshteinAutomaton compiles a deterministic sparse Levenshtein automaton for query and
// maxEdits (typically k in {1, 2}). Passing true for optional damerauOSA enables Optimal String
// Alignment adjacent-character transposition edits of cost 1.
func NewLevenshteinAutomaton(query []byte, maxEdits int, damerauOSA ...bool) (*LevenshteinAutomaton, error) {
	if maxEdits < 0 {
		return nil, errors.New("fst: maxEdits must be >= 0")
	}
	if maxEdits > 4 {
		return nil, fmt.Errorf("fst: maxEdits %d exceeds parametric DFA limit (4)", maxEdits)
	}
	useOSA := len(damerauOSA) > 0 && damerauOSA[0]
	qCopy := make([]byte, len(query))
	copy(qCopy, query)
	m := len(qCopy)

	// Partition alphabet [0..255] into Schulz–Mihov characteristic classes:
	// class 0 = wildcard byte absent from query; classes 1..C = distinct bytes appearing in query.
	var charClass [256]uint8
	var present [256]bool
	for _, b := range qCopy {
		present[b] = true
	}
	// Pick a representative byte not in query for class 0 (if all 256 bytes appear in query, class 0 is unused).
	wildcardByte := byte(0)
	hasWildcard := false
	for c := 0; c < 256; c++ {
		if !present[c] {
			wildcardByte = byte(c)
			hasWildcard = true
			break
		}
	}

	classRep := []byte{wildcardByte}
	for _, b := range qCopy {
		if charClass[b] == 0 {
			id := uint8(len(classRep))
			charClass[b] = id
			classRep = append(classRep, b)
		}
	}
	numClasses := len(classRep)

	clamp := uint8(maxEdits + 1)
	stride := m + 1
	if useOSA {
		stride = 2 * (m + 1)
	}

	// State signature is packed []byte of length stride:
	//   [0 .. m]:         clamped DP row D[0..m] in [0 .. maxEdits+1]
	//   [m+1 .. 2m+1]:    armed OSA transposition costs T[0..m] in [0 .. maxEdits+1] (only when useOSA)
	initSig := make([]byte, stride)
	for j := 0; j <= m; j++ {
		if j <= maxEdits {
			initSig[j] = uint8(j)
		} else {
			initSig[j] = clamp
		}
	}
	if useOSA {
		for j := 0; j <= m; j++ {
			initSig[m+1+j] = clamp
		}
	}

	stateMap := map[string]int{string(initSig): 0}
	var stateSigs [][]byte
	stateSigs = append(stateSigs, initSig)
	distAtEnd := []uint8{initSig[m]}
	var trans []int32

	nextBuf := make([]byte, stride)

	for head := 0; head < len(stateSigs); head++ {
		curSig := stateSigs[head]
		curD := curSig[:m+1]
		var curT []byte
		if useOSA {
			curT = curSig[m+1:]
		}
		transBase := len(trans)
		trans = append(trans, make([]int32, numClasses)...)

		for cls := 0; cls < numClasses; cls++ {
			if cls == 0 && !hasWildcard {
				trans[transBase+cls] = -1
				continue
			}
			ch := classRep[cls]

			// Compute nextD[0..m]
			d0 := curD[0] + 1
			if d0 > clamp {
				d0 = clamp
			}
			nextBuf[0] = d0
			rowMin := d0

			for j := 1; j <= m; j++ {
				cost := uint8(1)
				if cls != 0 && ch == qCopy[j-1] {
					cost = 0
				}
				sub := curD[j-1] + cost
				del := curD[j] + 1
				ins := nextBuf[j-1] + 1
				best := sub
				if del < best {
					best = del
				}
				if ins < best {
					best = ins
				}
				if useOSA && cls != 0 && j >= 2 && ch == qCopy[j-2] {
					if curT[j] < best {
						best = curT[j]
					}
				}
				if best > clamp {
					best = clamp
				}
				nextBuf[j] = best
				if best < rowMin {
					rowMin = best
				}
			}

			if rowMin > uint8(maxEdits) {
				trans[transBase+cls] = -1
				continue
			}

			if useOSA {
				nextT := nextBuf[m+1:]
				nextT[0] = clamp
				if m >= 1 {
					nextT[1] = clamp
				}
				for j := 2; j <= m; j++ {
					if cls != 0 && ch == qCopy[j-1] && curD[j-2] < uint8(maxEdits) {
						nextT[j] = curD[j-2] + 1
					} else {
						nextT[j] = clamp
					}
				}
			}

			key := string(nextBuf)
			id, exists := stateMap[key]
			if !exists {
				id = len(stateSigs)
				cp := make([]byte, stride)
				copy(cp, nextBuf)
				stateSigs = append(stateSigs, cp)
				stateMap[key] = id
				distAtEnd = append(distAtEnd, cp[m])
			}
			trans[transBase+cls] = int32(id)
		}
	}

	return &LevenshteinAutomaton{
		query:      qCopy,
		maxEdits:   maxEdits,
		damerauOSA: useOSA,
		numClasses: numClasses,
		charClass:  charClass,
		classRep:   classRep,
		trans:      trans,
		distAtEnd:  distAtEnd,
		numStates:  len(stateSigs),
	}, nil
}

// StartState returns the initial DFA state ID (0).
func (la *LevenshteinAutomaton) StartState() int { return 0 }

// NumStates returns the number of reachable non-sink deterministic Levenshtein states.
func (la *LevenshteinAutomaton) NumStates() int { return la.numStates }

// MaxEdits returns the configured maximum edit distance k.
func (la *LevenshteinAutomaton) MaxEdits() int { return la.maxEdits }

// DamerauOSA reports whether Optimal String Alignment adjacent transpositions are enabled.
func (la *LevenshteinAutomaton) DamerauOSA() bool { return la.damerauOSA }

// Step advances the DFA from state on byte b in O(1) time, returning -1 if the dead sink is reached.
func (la *LevenshteinAutomaton) Step(state int, b byte) int {
	if state < 0 || state >= la.numStates {
		return -1
	}
	cls := int(la.charClass[b])
	return int(la.trans[state*la.numClasses+cls])
}

// IsMatch reports whether state accepts with edit distance <= MaxEdits().
func (la *LevenshteinAutomaton) IsMatch(state int) bool {
	return state >= 0 && state < la.numStates && int(la.distAtEnd[state]) <= la.maxEdits
}

// Distance returns the exact edit distance at state when IsMatch(state) is true, or MaxEdits()+1 otherwise.
func (la *LevenshteinAutomaton) Distance(state int) int {
	if state < 0 || state >= la.numStates {
		return la.maxEdits + 1
	}
	return int(la.distAtEnd[state])
}

// Accepts evaluates candidate directly on the compiled DFA in O(|candidate|) time with 0 allocations.
func (la *LevenshteinAutomaton) Accepts(candidate []byte) (int, bool) {
	st := 0
	for i := 0; i < len(candidate); i++ {
		st = int(la.trans[st*la.numClasses+int(la.charClass[candidate[i]])])
		if st < 0 {
			return la.maxEdits + 1, false
		}
	}
	d := int(la.distAtEnd[st])
	return d, d <= la.maxEdits
}

// IntersectLevenshtein intersects the compiled Schulz–Mihov LevenshteinAutomaton with the
// CompiledFST flat byte image, pruning unreachable subtries immediately in O(1) per edge.
func (f *CompiledFST) IntersectLevenshtein(la *LevenshteinAutomaton) []FuzzyMatch {
	if f == nil || !f.hasRoot || la == nil {
		return nil
	}
	data := f.data
	numClasses := la.numClasses
	trans := la.trans
	charClass := &la.charClass
	distAtEnd := la.distAtEnd
	maxEdits := uint8(la.maxEdits)

	var hits []FuzzyMatch
	keyBuf := make([]byte, 0, len(la.query)+la.maxEdits+4)

	var dfs func(stateOff uint32, dfaState int, accOut uint64)
	dfs = func(stateOff uint32, dfaState int, accOut uint64) {
		flags, deg, finalOut, labelsOff, targetsOff, outputsOff := decodeStateHeader(data, stateOff)
		if (flags&stateFlagFinal) != 0 && distAtEnd[dfaState] <= maxEdits {
			hits = append(hits, FuzzyMatch{
				Key:      string(keyBuf),
				Value:    accOut + finalOut,
				Distance: int(distAtEnd[dfaState]),
			})
		}
		if deg == 0 {
			return
		}
		dfaBase := dfaState * numClasses
		prefixLen := len(keyBuf)
		hasOut := (flags & stateFlagHasEdgeOutputs) != 0
		for i := 0; i < deg; i++ {
			lbl := data[labelsOff+i]
			nextDFA := int(trans[dfaBase+int(charClass[lbl])])
			if nextDFA < 0 {
				continue
			}
			var edgeOut uint64
			if hasOut {
				edgeOut = binary.LittleEndian.Uint64(data[outputsOff+i*8 : outputsOff+i*8+8])
			}
			tgtOff := binary.LittleEndian.Uint32(data[targetsOff+i*4 : targetsOff+i*4+4])
			keyBuf = append(keyBuf[:prefixLen], lbl)
			dfs(tgtOff, nextDFA, accOut+edgeOut)
		}
		keyBuf = keyBuf[:prefixLen]
	}

	dfs(f.rootOffset, 0, 0)
	return hits
}

// SearchFuzzyFST compiles a Schulz–Mihov LevenshteinAutomaton for query and maxEdits (with optional
// Damerau–OSA transpositions) and returns all matching entries in f in lexicographical order.
func (f *CompiledFST) SearchFuzzyFST(query []byte, maxEdits int, damerauOSA ...bool) ([]FuzzyMatch, error) {
	la, err := NewLevenshteinAutomaton(query, maxEdits, damerauOSA...)
	if err != nil {
		return nil, err
	}
	return f.IntersectLevenshtein(la), nil
}

// SearchFuzzyFST is a package-level helper intersecting a Schulz–Mihov LevenshteinAutomaton over f.
func SearchFuzzyFST(f *CompiledFST, query []byte, maxEdits int, damerauOSA ...bool) ([]FuzzyMatch, error) {
	return f.SearchFuzzyFST(query, maxEdits, damerauOSA...)
}
