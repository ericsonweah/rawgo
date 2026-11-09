package roaring

import (
	"encoding/binary"
	"errors"
	"math/bits"
	"sort"
	"strings"
	"sync"
)

var ErrInvalidRoaringBytes = errors.New("roaring: invalid binary bitmap payload")

// ContainerKind identifies the storage representation of a 16-bit chunk (65,536 values).
type ContainerKind uint8

const (
	ContainerArray  ContainerKind = 1 // sorted []uint16 for cardinality <= 4096
	ContainerBitset ContainerKind = 2 // [1024]uint64 bitset for cardinality > 4096
	ContainerRun    ContainerKind = 3 // RLE [start, length] runs for contiguous ranges
)

const arrayMaxSize = 4096

type runInterval16 struct {
	start  uint16
	length uint16 // number of additional elements after start (run covers [start, start+length])
}

type chunkContainer struct {
	kind   ContainerKind
	array  []uint16
	bitset *[1024]uint64
	runs   []runInterval16
}

func newChunkContainer() *chunkContainer {
	return &chunkContainer{kind: ContainerArray}
}

func (c *chunkContainer) toSortedUint16() []uint16 {
	switch c.kind {
	case ContainerArray:
		out := make([]uint16, len(c.array))
		copy(out, c.array)
		return out
	case ContainerBitset:
		var out []uint16
		for wordIdx, w := range c.bitset {
			for w != 0 {
				tz := bits.TrailingZeros64(w)
				out = append(out, uint16(wordIdx*64+tz))
				w &= w - 1
			}
		}
		return out
	case ContainerRun:
		var out []uint16
		for _, r := range c.runs {
			for v := uint32(r.start); v <= uint32(r.start)+uint32(r.length); v++ {
				out = append(out, uint16(v))
			}
		}
		return out
	}
	return nil
}

func buildOptimalContainer(sortedVals []uint16) *chunkContainer {
	if len(sortedVals) == 0 {
		return &chunkContainer{kind: ContainerArray}
	}
	// Count contiguous runs
	var runs []runInterval16
	curStart := sortedVals[0]
	curPrev := sortedVals[0]
	for i := 1; i < len(sortedVals); i++ {
		v := sortedVals[i]
		if v == curPrev {
			continue
		}
		if v == curPrev+1 {
			curPrev = v
			continue
		}
		runs = append(runs, runInterval16{start: curStart, length: curPrev - curStart})
		curStart = v
		curPrev = v
	}
	runs = append(runs, runInterval16{start: curStart, length: curPrev - curStart})

	// If runs are very compact (e.g. fewer than half the array elements and < 2048 runs), use ContainerRun
	if len(runs)*2 < len(sortedVals) && len(runs) <= 2048 {
		return &chunkContainer{
			kind: ContainerRun,
			runs: runs,
		}
	}
	if len(sortedVals) > arrayMaxSize {
		bs := new([1024]uint64)
		for _, v := range sortedVals {
			bs[v>>6] |= 1 << (v & 63)
		}
		return &chunkContainer{
			kind:   ContainerBitset,
			bitset: bs,
		}
	}
	cp := make([]uint16, len(sortedVals))
	copy(cp, sortedVals)
	return &chunkContainer{
		kind:  ContainerArray,
		array: cp,
	}
}

func (c *chunkContainer) add(low uint16) {
	vals := c.toSortedUint16()
	idx := sort.Search(len(vals), func(i int) bool { return vals[i] >= low })
	if idx < len(vals) && vals[idx] == low {
		return
	}
	vals = append(vals, 0)
	copy(vals[idx+1:], vals[idx:])
	vals[idx] = low
	*c = *buildOptimalContainer(vals)
}

func (c *chunkContainer) contains(low uint16) bool {
	switch c.kind {
	case ContainerArray:
		idx := sort.Search(len(c.array), func(i int) bool { return c.array[i] >= low })
		return idx < len(c.array) && c.array[idx] == low
	case ContainerBitset:
		return (c.bitset[low>>6] & (1 << (low & 63))) != 0
	case ContainerRun:
		for _, r := range c.runs {
			if low >= r.start && uint32(low) <= uint32(r.start)+uint32(r.length) {
				return true
			}
		}
		return false
	}
	return false
}

func (c *chunkContainer) cardinality() int {
	switch c.kind {
	case ContainerArray:
		return len(c.array)
	case ContainerBitset:
		sum := 0
		for _, w := range c.bitset {
			sum += bits.OnesCount64(w)
		}
		return sum
	case ContainerRun:
		sum := 0
		for _, r := range c.runs {
			sum += int(r.length) + 1
		}
		return sum
	}
	return 0
}

// ============================================================================
// 1. Roaring Bitmap Public API
// ============================================================================

// Bitmap is a 32-bit compressed Roaring Bitmap partitioned by high 16-bit chunk keys.
type Bitmap struct {
	chunks map[uint16]*chunkContainer
}

// New creates an empty Roaring Bitmap.
func New() *Bitmap {
	return &Bitmap{
		chunks: make(map[uint16]*chunkContainer),
	}
}

// Of creates a Roaring Bitmap populated with values.
func Of(values ...uint32) *Bitmap {
	b := New()
	for _, v := range values {
		b.Add(v)
	}
	return b
}

// Add inserts x into the bitmap.
func (b *Bitmap) Add(x uint32) {
	hi := uint16(x >> 16)
	lo := uint16(x & 0xFFFF)
	ch, ok := b.chunks[hi]
	if !ok {
		ch = newChunkContainer()
		b.chunks[hi] = ch
	}
	ch.add(lo)
}

// AddRange inserts all integers in [minVal, maxVal] inclusive and optimizes RLE runs.
func (b *Bitmap) AddRange(minVal, maxVal uint32) {
	if maxVal < minVal {
		return
	}
	byHi := make(map[uint16][]uint16)
	for hi, ch := range b.chunks {
		byHi[hi] = ch.toSortedUint16()
	}
	for v := minVal; v <= maxVal; v++ {
		hi := uint16(v >> 16)
		lo := uint16(v & 0xFFFF)
		byHi[hi] = append(byHi[hi], lo)
		if v == 0xFFFFFFFF {
			break
		}
	}
	for hi, vals := range byHi {
		sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
		dedup := vals[:0]
		for i, v := range vals {
			if i == 0 || v != vals[i-1] {
				dedup = append(dedup, v)
			}
		}
		b.chunks[hi] = buildOptimalContainer(dedup)
	}
}

// Contains returns true if x is present in the bitmap.
func (b *Bitmap) Contains(x uint32) bool {
	ch, ok := b.chunks[uint16(x>>16)]
	if !ok {
		return false
	}
	return ch.contains(uint16(x & 0xFFFF))
}

// Cardinality returns the total number of distinct integers stored in the bitmap.
func (b *Bitmap) Cardinality() int {
	total := 0
	for _, ch := range b.chunks {
		total += ch.cardinality()
	}
	return total
}

// ContainerStats returns the count of Array, Bitset, and Run containers in the bitmap.
func (b *Bitmap) ContainerStats() (arrays, bitsets, runs int) {
	for _, ch := range b.chunks {
		switch ch.kind {
		case ContainerArray:
			arrays++
		case ContainerBitset:
			bitsets++
		case ContainerRun:
			runs++
		}
	}
	return arrays, bitsets, runs
}

// ToSlice returns all elements in ascending sorted order.
func (b *Bitmap) ToSlice() []uint32 {
	his := make([]uint16, 0, len(b.chunks))
	for hi := range b.chunks {
		his = append(his, hi)
	}
	sort.Slice(his, func(i, j int) bool { return his[i] < his[j] })
	var out []uint32
	for _, hi := range his {
		prefix := uint32(hi) << 16
		for _, lo := range b.chunks[hi].toSortedUint16() {
			out = append(out, prefix|uint32(lo))
		}
	}
	return out
}

// And computes the intersection of a and b.
func And(a, b *Bitmap) *Bitmap {
	out := New()
	for hi, chA := range a.chunks {
		chB, ok := b.chunks[hi]
		if !ok {
			continue
		}
		sA := chA.toSortedUint16()
		sB := chB.toSortedUint16()
		var inter []uint16
		i, j := 0, 0
		for i < len(sA) && j < len(sB) {
			if sA[i] == sB[j] {
				inter = append(inter, sA[i])
				i++
				j++
			} else if sA[i] < sB[j] {
				i++
			} else {
				j++
			}
		}
		if len(inter) > 0 {
			out.chunks[hi] = buildOptimalContainer(inter)
		}
	}
	return out
}

// Or computes the union of a and b.
func Or(a, b *Bitmap) *Bitmap {
	out := New()
	his := make(map[uint16]bool)
	for hi := range a.chunks {
		his[hi] = true
	}
	for hi := range b.chunks {
		his[hi] = true
	}
	for hi := range his {
		var sA, sB []uint16
		if chA, ok := a.chunks[hi]; ok {
			sA = chA.toSortedUint16()
		}
		if chB, ok := b.chunks[hi]; ok {
			sB = chB.toSortedUint16()
		}
		merged := make([]uint16, 0, len(sA)+len(sB))
		i, j := 0, 0
		for i < len(sA) && j < len(sB) {
			if sA[i] == sB[j] {
				merged = append(merged, sA[i])
				i++
				j++
			} else if sA[i] < sB[j] {
				merged = append(merged, sA[i])
				i++
			} else {
				merged = append(merged, sB[j])
				j++
			}
		}
		merged = append(merged, sA[i:]...)
		merged = append(merged, sB[j:]...)
		if len(merged) > 0 {
			out.chunks[hi] = buildOptimalContainer(merged)
		}
	}
	return out
}

// AndNot computes the difference a \ b.
func AndNot(a, b *Bitmap) *Bitmap {
	out := New()
	for hi, chA := range a.chunks {
		sA := chA.toSortedUint16()
		chB, ok := b.chunks[hi]
		if !ok {
			out.chunks[hi] = buildOptimalContainer(sA)
			continue
		}
		sB := chB.toSortedUint16()
		var diff []uint16
		i, j := 0, 0
		for i < len(sA) && j < len(sB) {
			if sA[i] == sB[j] {
				i++
				j++
			} else if sA[i] < sB[j] {
				diff = append(diff, sA[i])
				i++
			} else {
				j++
			}
		}
		diff = append(diff, sA[i:]...)
		if len(diff) > 0 {
			out.chunks[hi] = buildOptimalContainer(diff)
		}
	}
	return out
}

// EncodeBinary serializes the Roaring Bitmap into a compact `RGROAR` binary slice.
func (b *Bitmap) EncodeBinary() []byte {
	vals := b.ToSlice()
	buf := make([]byte, 10+len(vals)*4)
	copy(buf[0:6], "RGROAR")
	binary.BigEndian.PutUint32(buf[6:10], uint32(len(vals)))
	for i, v := range vals {
		binary.BigEndian.PutUint32(buf[10+i*4:14+i*4], v)
	}
	return buf
}

// DecodeBinary reconstructs a Roaring Bitmap from an `RGROAR` binary slice.
func DecodeBinary(data []byte) (*Bitmap, error) {
	if len(data) < 10 || string(data[0:6]) != "RGROAR" {
		return nil, ErrInvalidRoaringBytes
	}
	count := int(binary.BigEndian.Uint32(data[6:10]))
	if len(data) != 10+count*4 {
		return nil, ErrInvalidRoaringBytes
	}
	b := New()
	byHi := make(map[uint16][]uint16)
	for i := 0; i < count; i++ {
		v := binary.BigEndian.Uint32(data[10+i*4 : 14+i*4])
		hi := uint16(v >> 16)
		lo := uint16(v & 0xFFFF)
		byHi[hi] = append(byHi[hi], lo)
	}
	for hi, los := range byHi {
		b.chunks[hi] = buildOptimalContainer(los)
	}
	return b, nil
}

// ============================================================================
// 2. Multi-Attribute Roaring Facet Index for High-Speed Log & Search Filtering
// ============================================================================

// FacetIndex indexes `(field, value) -> Roaring Bitmap of docIDs`.
type FacetIndex struct {
	mu      sync.RWMutex
	bitmaps map[string]map[string]*Bitmap
}

// NewFacetIndex creates a new multi-attribute FacetIndex.
func NewFacetIndex() *FacetIndex {
	return &FacetIndex{
		bitmaps: make(map[string]map[string]*Bitmap),
	}
}

// IndexDocument associates docID with all field -> value pairs in attrs.
func (idx *FacetIndex) IndexDocument(docID uint32, attrs map[string]string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for field, val := range attrs {
		f := strings.TrimSpace(field)
		v := strings.TrimSpace(val)
		if idx.bitmaps[f] == nil {
			idx.bitmaps[f] = make(map[string]*Bitmap)
		}
		bm, ok := idx.bitmaps[f][v]
		if !ok {
			bm = New()
			idx.bitmaps[f][v] = bm
		}
		bm.Add(docID)
	}
}

// QueryAnd intersects the Roaring Bitmaps for all required `field: value` filters
// and subtracts any excluded `field: value` filters.
func (idx *FacetIndex) QueryAnd(mustMatch map[string]string, mustNotMatch map[string]string) []uint32 {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var result *Bitmap
	first := true
	for field, val := range mustMatch {
		f := strings.TrimSpace(field)
		v := strings.TrimSpace(val)
		var bm *Bitmap
		if idx.bitmaps[f] != nil {
			bm = idx.bitmaps[f][v]
		}
		if bm == nil {
			return nil
		}
		if first {
			result = Or(bm, New())
			first = false
		} else {
			result = And(result, bm)
		}
	}
	if result == nil {
		return nil
	}
	for field, val := range mustNotMatch {
		f := strings.TrimSpace(field)
		v := strings.TrimSpace(val)
		if idx.bitmaps[f] != nil {
			if excl := idx.bitmaps[f][v]; excl != nil {
				result = AndNot(result, excl)
			}
		}
	}
	return result.ToSlice()
}
