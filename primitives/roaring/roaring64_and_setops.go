package roaring

import (
	"encoding/binary"
	"math"
	"math/bits"
	"sort"
)

// Version is the semantic version of github.com/ericsonweah/rawgo/primitives/roaring.
const Version = "v0.2.0"

const (
	roaring32Magic = "RGRB32\x02\x00"
	roaring64Magic = "RGRB64\x02\x00"
)

// ============================================================================
// 1. 32-bit Container-Direct Helpers (Remove, Min/Max, Rank/Select, Xor, Iter)
// ============================================================================

func (c *chunkContainer) clone() *chunkContainer {
	if c == nil {
		return newChunkContainer()
	}
	switch c.kind {
	case ContainerArray:
		cp := make([]uint16, len(c.array))
		copy(cp, c.array)
		return &chunkContainer{kind: ContainerArray, array: cp}
	case ContainerBitset:
		bs := new([1024]uint64)
		*bs = *c.bitset
		return &chunkContainer{kind: ContainerBitset, bitset: bs}
	case ContainerRun:
		cp := make([]runInterval16, len(c.runs))
		copy(cp, c.runs)
		return &chunkContainer{kind: ContainerRun, runs: cp}
	default:
		return newChunkContainer()
	}
}

func (c *chunkContainer) addFast(low uint16) {
	switch c.kind {
	case ContainerArray:
		idx := sort.Search(len(c.array), func(i int) bool { return c.array[i] >= low })
		if idx < len(c.array) && c.array[idx] == low {
			return
		}
		if len(c.array) < arrayMaxSize {
			c.array = append(c.array, 0)
			copy(c.array[idx+1:], c.array[idx:])
			c.array[idx] = low
			return
		}
		bs := new([1024]uint64)
		for _, v := range c.array {
			bs[v>>6] |= 1 << (v & 63)
		}
		bs[low>>6] |= 1 << (low & 63)
		c.kind = ContainerBitset
		c.array = nil
		c.bitset = bs
	case ContainerBitset:
		c.bitset[low>>6] |= 1 << (low & 63)
	case ContainerRun:
		c.add(low)
	}
}

func (c *chunkContainer) remove(low uint16) (empty bool) {
	switch c.kind {
	case ContainerArray:
		idx := sort.Search(len(c.array), func(i int) bool { return c.array[i] >= low })
		if idx >= len(c.array) || c.array[idx] != low {
			return len(c.array) == 0
		}
		copy(c.array[idx:], c.array[idx+1:])
		c.array = c.array[:len(c.array)-1]
		return len(c.array) == 0

	case ContainerBitset:
		mask := uint64(1) << (low & 63)
		if (c.bitset[low>>6] & mask) == 0 {
			return false
		}
		c.bitset[low>>6] &^= mask
		card := c.cardinality()
		if card == 0 {
			c.kind = ContainerArray
			c.bitset = nil
			return true
		}
		if card <= arrayMaxSize {
			arr := c.toSortedUint16()
			c.kind = ContainerArray
			c.array = arr
			c.bitset = nil
		}
		return false

	case ContainerRun:
		for i, r := range c.runs {
			start := uint32(r.start)
			end := start + uint32(r.length)
			u := uint32(low)
			if u < start {
				return false
			}
			if u > end {
				continue
			}
			if start == end {
				copy(c.runs[i:], c.runs[i+1:])
				c.runs = c.runs[:len(c.runs)-1]
			} else if u == start {
				c.runs[i].start++
				c.runs[i].length--
			} else if u == end {
				c.runs[i].length--
			} else {
				left := runInterval16{start: r.start, length: low - 1 - r.start}
				right := runInterval16{start: low + 1, length: uint16(end - uint32(low+1))}
				c.runs = append(c.runs, runInterval16{})
				copy(c.runs[i+2:], c.runs[i+1:])
				c.runs[i] = left
				c.runs[i+1] = right
			}
			if len(c.runs) == 0 {
				c.kind = ContainerArray
				return true
			}
			return false
		}
		return len(c.runs) == 0
	}
	return true
}

func (c *chunkContainer) minimum() (uint16, bool) {
	switch c.kind {
	case ContainerArray:
		if len(c.array) == 0 {
			return 0, false
		}
		return c.array[0], true
	case ContainerBitset:
		for wIdx, w := range c.bitset {
			if w != 0 {
				return uint16(wIdx*64 + bits.TrailingZeros64(w)), true
			}
		}
		return 0, false
	case ContainerRun:
		if len(c.runs) == 0 {
			return 0, false
		}
		return c.runs[0].start, true
	}
	return 0, false
}

func (c *chunkContainer) maximum() (uint16, bool) {
	switch c.kind {
	case ContainerArray:
		if len(c.array) == 0 {
			return 0, false
		}
		return c.array[len(c.array)-1], true
	case ContainerBitset:
		for wIdx := 1023; wIdx >= 0; wIdx-- {
			w := c.bitset[wIdx]
			if w != 0 {
				return uint16(wIdx*64 + 63 - bits.LeadingZeros64(w)), true
			}
		}
		return 0, false
	case ContainerRun:
		if len(c.runs) == 0 {
			return 0, false
		}
		last := c.runs[len(c.runs)-1]
		return last.start + last.length, true
	}
	return 0, false
}

// rank returns the count of integers in c that are <= low.
func (c *chunkContainer) rank(low uint16) int {
	switch c.kind {
	case ContainerArray:
		return sort.Search(len(c.array), func(i int) bool { return c.array[i] > low })
	case ContainerBitset:
		wordIdx := int(low >> 6)
		sum := 0
		for i := 0; i < wordIdx; i++ {
			sum += bits.OnesCount64(c.bitset[i])
		}
		bitPos := low & 63
		var mask uint64
		if bitPos == 63 {
			mask = ^uint64(0)
		} else {
			mask = (uint64(1) << (bitPos + 1)) - 1
		}
		sum += bits.OnesCount64(c.bitset[wordIdx] & mask)
		return sum
	case ContainerRun:
		sum := 0
		u := uint32(low)
		for _, r := range c.runs {
			start := uint32(r.start)
			if u < start {
				break
			}
			end := start + uint32(r.length)
			if u >= end {
				sum += int(r.length) + 1
			} else {
				sum += int(u-start) + 1
				break
			}
		}
		return sum
	}
	return 0
}

// selectAt returns the 0-based k-th element inside c.
func (c *chunkContainer) selectAt(k int) (uint16, bool) {
	if k < 0 {
		return 0, false
	}
	switch c.kind {
	case ContainerArray:
		if k >= len(c.array) {
			return 0, false
		}
		return c.array[k], true
	case ContainerBitset:
		rem := k
		for wIdx, w := range c.bitset {
			if w == 0 {
				continue
			}
			cnt := bits.OnesCount64(w)
			if rem < cnt {
				for rem > 0 {
					w &= w - 1
					rem--
				}
				return uint16(wIdx*64 + bits.TrailingZeros64(w)), true
			}
			rem -= cnt
		}
		return 0, false
	case ContainerRun:
		rem := k
		for _, r := range c.runs {
			span := int(r.length) + 1
			if rem < span {
				return r.start + uint16(rem), true
			}
			rem -= span
		}
		return 0, false
	}
	return 0, false
}

func (b *Bitmap) sortedChunkKeys() []uint16 {
	if b == nil || len(b.chunks) == 0 {
		return nil
	}
	his := make([]uint16, 0, len(b.chunks))
	for hi, ch := range b.chunks {
		if ch != nil && ch.cardinality() > 0 {
			his = append(his, hi)
		}
	}
	sort.Slice(his, func(i, j int) bool { return his[i] < his[j] })
	return his
}

func (b *Bitmap) clone() *Bitmap {
	out := New()
	if b == nil {
		return out
	}
	for hi, ch := range b.chunks {
		if ch != nil && ch.cardinality() > 0 {
			out.chunks[hi] = ch.clone()
		}
	}
	return out
}

func (b *Bitmap) addChunkRange(hi uint16, loStart, loEnd uint16) {
	ch, exists := b.chunks[hi]
	if !exists || ch.cardinality() == 0 {
		span := int(loEnd) - int(loStart) + 1
		if span >= 4 {
			b.chunks[hi] = &chunkContainer{
				kind: ContainerRun,
				runs: []runInterval16{{start: loStart, length: loEnd - loStart}},
			}
			return
		}
		arr := make([]uint16, span)
		for i := 0; i < span; i++ {
			arr[i] = loStart + uint16(i)
		}
		b.chunks[hi] = &chunkContainer{kind: ContainerArray, array: arr}
		return
	}
	if loStart == 0 && loEnd == 0xFFFF {
		b.chunks[hi] = &chunkContainer{
			kind: ContainerRun,
			runs: []runInterval16{{start: 0, length: 0xFFFF}},
		}
		return
	}
	existing := ch.toSortedUint16()
	span := int(loEnd) - int(loStart) + 1
	merged := make([]uint16, 0, len(existing)+span)
	idx := 0
	for idx < len(existing) && existing[idx] < loStart {
		merged = append(merged, existing[idx])
		idx++
	}
	for v := uint32(loStart); v <= uint32(loEnd); v++ {
		merged = append(merged, uint16(v))
	}
	for idx < len(existing) && existing[idx] <= loEnd {
		idx++
	}
	merged = append(merged, existing[idx:]...)
	b.chunks[hi] = buildOptimalContainer(merged)
}

// Remove deletes x from the 32-bit Roaring Bitmap.
func (b *Bitmap) Remove(x uint32) {
	if b == nil {
		return
	}
	hi := uint16(x >> 16)
	ch, ok := b.chunks[hi]
	if !ok {
		return
	}
	if ch.remove(uint16(x & 0xFFFF)) {
		delete(b.chunks, hi)
	}
}

// Minimum returns the smallest uint32 in the bitmap, or (0, false) if empty.
func (b *Bitmap) Minimum() (uint32, bool) {
	his := b.sortedChunkKeys()
	if len(his) == 0 {
		return 0, false
	}
	lo, ok := b.chunks[his[0]].minimum()
	if !ok {
		return 0, false
	}
	return (uint32(his[0]) << 16) | uint32(lo), true
}

// Maximum returns the largest uint32 in the bitmap, or (0, false) if empty.
func (b *Bitmap) Maximum() (uint32, bool) {
	his := b.sortedChunkKeys()
	if len(his) == 0 {
		return 0, false
	}
	hi := his[len(his)-1]
	lo, ok := b.chunks[hi].maximum()
	if !ok {
		return 0, false
	}
	return (uint32(hi) << 16) | uint32(lo), true
}

// Rank returns the number of elements in the bitmap that are <= x.
func (b *Bitmap) Rank(x uint32) int {
	if b == nil || len(b.chunks) == 0 {
		return 0
	}
	targetHi := uint16(x >> 16)
	targetLo := uint16(x & 0xFFFF)
	total := 0
	for hi, ch := range b.chunks {
		if hi < targetHi {
			total += ch.cardinality()
		} else if hi == targetHi {
			total += ch.rank(targetLo)
		}
	}
	return total
}

// Select returns the 0-indexed rank-th smallest element in the bitmap.
func (b *Bitmap) Select(rank int) (uint32, bool) {
	if rank < 0 || b == nil {
		return 0, false
	}
	his := b.sortedChunkKeys()
	rem := rank
	for _, hi := range his {
		ch := b.chunks[hi]
		card := ch.cardinality()
		if rem < card {
			lo, ok := ch.selectAt(rem)
			if !ok {
				return 0, false
			}
			return (uint32(hi) << 16) | uint32(lo), true
		}
		rem -= card
	}
	return 0, false
}

// Xor computes the symmetric difference (a Δ b) of two 32-bit Roaring Bitmaps.
func Xor(a, b *Bitmap) *Bitmap {
	out := New()
	if a == nil && b == nil {
		return out
	}
	if a == nil {
		return b.clone()
	}
	if b == nil {
		return a.clone()
	}
	his := make(map[uint16]struct{}, len(a.chunks)+len(b.chunks))
	for hi := range a.chunks {
		his[hi] = struct{}{}
	}
	for hi := range b.chunks {
		his[hi] = struct{}{}
	}
	for hi := range his {
		chA, okA := a.chunks[hi]
		chB, okB := b.chunks[hi]
		if okA && !okB {
			if chA.cardinality() > 0 {
				out.chunks[hi] = chA.clone()
			}
			continue
		}
		if !okA && okB {
			if chB.cardinality() > 0 {
				out.chunks[hi] = chB.clone()
			}
			continue
		}
		sA := chA.toSortedUint16()
		sB := chB.toSortedUint16()
		var sym []uint16
		i, j := 0, 0
		for i < len(sA) && j < len(sB) {
			if sA[i] == sB[j] {
				i++
				j++
			} else if sA[i] < sB[j] {
				sym = append(sym, sA[i])
				i++
			} else {
				sym = append(sym, sB[j])
				j++
			}
		}
		sym = append(sym, sA[i:]...)
		sym = append(sym, sB[j:]...)
		if len(sym) > 0 {
			out.chunks[hi] = buildOptimalContainer(sym)
		}
	}
	return out
}

// ============================================================================
// 2. Zero-Allocation Container-Direct Cardinality Estimators
// ============================================================================

func andCardinalityContainers(a, b *chunkContainer) int {
	if a == nil || b == nil {
		return 0
	}
	switch a.kind {
	case ContainerArray:
		switch b.kind {
		case ContainerArray:
			return intersectSortedArraysCount(a.array, b.array)
		case ContainerBitset:
			return intersectArrayBitsetCount(a.array, b.bitset)
		case ContainerRun:
			return intersectArrayRunCount(a.array, b.runs)
		}
	case ContainerBitset:
		switch b.kind {
		case ContainerArray:
			return intersectArrayBitsetCount(b.array, a.bitset)
		case ContainerBitset:
			return intersectBitsetsCount(a.bitset, b.bitset)
		case ContainerRun:
			return intersectRunBitsetCount(b.runs, a.bitset)
		}
	case ContainerRun:
		switch b.kind {
		case ContainerArray:
			return intersectArrayRunCount(b.array, a.runs)
		case ContainerBitset:
			return intersectRunBitsetCount(a.runs, b.bitset)
		case ContainerRun:
			return intersectRunsCount(a.runs, b.runs)
		}
	}
	return 0
}

func intersectSortedArraysCount(a, b []uint16) int {
	count := 0
	i, j := 0, 0
	nA, nB := len(a), len(b)
	for i < nA && j < nB {
		vA, vB := a[i], b[j]
		if vA == vB {
			count++
			i++
			j++
		} else if vA < vB {
			i++
		} else {
			j++
		}
	}
	return count
}

func intersectBitsetsCount(a, b *[1024]uint64) int {
	count := 0
	for i := 0; i < 1024; i++ {
		count += bits.OnesCount64(a[i] & b[i])
	}
	return count
}

func intersectArrayBitsetCount(arr []uint16, bs *[1024]uint64) int {
	count := 0
	for _, v := range arr {
		if (bs[v>>6] & (uint64(1) << (v & 63))) != 0 {
			count++
		}
	}
	return count
}

func intersectArrayRunCount(arr []uint16, runs []runInterval16) int {
	count := 0
	i, j := 0, 0
	nA, nR := len(arr), len(runs)
	for i < nA && j < nR {
		v := uint32(arr[i])
		rStart := uint32(runs[j].start)
		rEnd := rStart + uint32(runs[j].length)
		if v < rStart {
			i++
		} else if v > rEnd {
			j++
		} else {
			count++
			i++
		}
	}
	return count
}

func intersectRunsCount(a, b []runInterval16) int {
	count := 0
	i, j := 0, 0
	nA, nB := len(a), len(b)
	for i < nA && j < nB {
		sA := uint32(a[i].start)
		eA := sA + uint32(a[i].length)
		sB := uint32(b[j].start)
		eB := sB + uint32(b[j].length)
		lo := sA
		if sB > lo {
			lo = sB
		}
		hi := eA
		if eB < hi {
			hi = eB
		}
		if lo <= hi {
			count += int(hi-lo) + 1
		}
		if eA < eB {
			i++
		} else {
			j++
		}
	}
	return count
}

func intersectRunBitsetCount(runs []runInterval16, bs *[1024]uint64) int {
	count := 0
	for _, r := range runs {
		start := uint(r.start)
		end := uint(uint32(r.start) + uint32(r.length))
		startWord := start >> 6
		endWord := end >> 6
		startBit := start & 63
		endBit := end & 63
		if startWord == endWord {
			var hiMask uint64
			if endBit == 63 {
				hiMask = ^uint64(0)
			} else {
				hiMask = (uint64(1) << (endBit + 1)) - 1
			}
			loMask := ^((uint64(1) << startBit) - 1)
			count += bits.OnesCount64(bs[startWord] & hiMask & loMask)
			continue
		}
		firstMask := ^((uint64(1) << startBit) - 1)
		count += bits.OnesCount64(bs[startWord] & firstMask)
		for w := startWord + 1; w < endWord; w++ {
			count += bits.OnesCount64(bs[w])
		}
		var lastMask uint64
		if endBit == 63 {
			lastMask = ^uint64(0)
		} else {
			lastMask = (uint64(1) << (endBit + 1)) - 1
		}
		count += bits.OnesCount64(bs[endWord] & lastMask)
	}
	return count
}

// AndCardinality returns |a ∩ b| directly across Array, Bitset, and Run containers
// with zero heap allocations.
func AndCardinality(a, b *Bitmap) int {
	if a == nil || b == nil || len(a.chunks) == 0 || len(b.chunks) == 0 {
		return 0
	}
	if len(a.chunks) > len(b.chunks) {
		a, b = b, a
	}
	total := 0
	for hi, chA := range a.chunks {
		if chB, ok := b.chunks[hi]; ok {
			total += andCardinalityContainers(chA, chB)
		}
	}
	return total
}

// OrCardinality returns |a ∪ b| directly across Array, Bitset, and Run containers
// with zero heap allocations via inclusion-exclusion (|A| + |B| - |A ∩ B|).
func OrCardinality(a, b *Bitmap) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return b.Cardinality()
	}
	if b == nil {
		return a.Cardinality()
	}
	return a.Cardinality() + b.Cardinality() - AndCardinality(a, b)
}

// JaccardIndex returns the exact Jaccard similarity |a ∩ b| / |a ∪ b| in [0, 1]
// with zero heap allocations. Two empty bitmaps have Jaccard similarity 1.0.
func JaccardIndex(a, b *Bitmap) float64 {
	var cA, cB int
	if a != nil {
		cA = a.Cardinality()
	}
	if b != nil {
		cB = b.Cardinality()
	}
	if cA == 0 && cB == 0 {
		return 1.0
	}
	inter := AndCardinality(a, b)
	union := cA + cB - inter
	if union <= 0 {
		return 0.0
	}
	return float64(inter) / float64(union)
}

// ============================================================================
// 3. Deterministic Container-Directory Binary Codec (32-bit & 64-bit)
// ============================================================================

// MarshalBinary serializes a 32-bit Roaring Bitmap into a deterministic portable container-directory format.
// Header: "RGRB32\x02\x00" (8B) | chunkCount (4B LE) | Directory[chunkCount * 12B] | ContainerPayloads.
func (b *Bitmap) MarshalBinary() ([]byte, error) {
	his := b.sortedChunkKeys()
	chunkCount := len(his)
	dirStart := 12
	payloadStart := dirStart + chunkCount*12

	totalPayload := 0
	for _, hi := range his {
		ch := b.chunks[hi]
		switch ch.kind {
		case ContainerArray:
			totalPayload += len(ch.array) * 2
		case ContainerBitset:
			totalPayload += 1024 * 8
		case ContainerRun:
			totalPayload += 2 + len(ch.runs)*4
		default:
			return nil, ErrInvalidRoaringBytes
		}
	}

	out := make([]byte, payloadStart+totalPayload)
	copy(out[0:8], roaring32Magic)
	binary.LittleEndian.PutUint32(out[8:12], uint32(chunkCount))

	curOff := payloadStart
	for idx, hi := range his {
		ch := b.chunks[hi]
		entryOff := dirStart + idx*12
		binary.LittleEndian.PutUint16(out[entryOff:entryOff+2], hi)
		out[entryOff+2] = byte(ch.kind)
		out[entryOff+3] = 0
		binary.LittleEndian.PutUint32(out[entryOff+4:entryOff+8], uint32(curOff))

		startOff := curOff
		switch ch.kind {
		case ContainerArray:
			for _, v := range ch.array {
				binary.LittleEndian.PutUint16(out[curOff:curOff+2], v)
				curOff += 2
			}
		case ContainerBitset:
			for _, w := range ch.bitset {
				binary.LittleEndian.PutUint64(out[curOff:curOff+8], w)
				curOff += 8
			}
		case ContainerRun:
			binary.LittleEndian.PutUint16(out[curOff:curOff+2], uint16(len(ch.runs)))
			curOff += 2
			for _, r := range ch.runs {
				binary.LittleEndian.PutUint16(out[curOff:curOff+2], r.start)
				binary.LittleEndian.PutUint16(out[curOff+2:curOff+4], r.length)
				curOff += 4
			}
		}
		binary.LittleEndian.PutUint32(out[entryOff+8:entryOff+12], uint32(curOff-startOff))
	}
	return out, nil
}

// UnmarshalBinary decodes a 32-bit Roaring Bitmap from a container-directory payload (or legacy RGROAR payload),
// performing strict bounds, monotonicity, and container invariant checks.
func (b *Bitmap) UnmarshalBinary(data []byte) error {
	if b == nil {
		return ErrInvalidRoaringBytes
	}
	if len(data) >= 6 && string(data[0:6]) == "RGROAR" {
		dec, err := DecodeBinary(data)
		if err != nil {
			return err
		}
		b.chunks = dec.chunks
		return nil
	}
	if len(data) < 12 || string(data[0:8]) != roaring32Magic {
		return ErrInvalidRoaringBytes
	}
	chunkCount := uint64(binary.LittleEndian.Uint32(data[8:12]))
	if chunkCount > 65536 {
		return ErrInvalidRoaringBytes
	}
	dirEnd := uint64(12) + chunkCount*12
	if dirEnd > uint64(len(data)) {
		return ErrInvalidRoaringBytes
	}

	newChunks := make(map[uint16]*chunkContainer, int(chunkCount))
	expectedOff := dirEnd
	var prevHi uint16
	for i := uint64(0); i < chunkCount; i++ {
		entryOff := 12 + int(i*12)
		hi := binary.LittleEndian.Uint16(data[entryOff : entryOff+2])
		if i > 0 && hi <= prevHi {
			return ErrInvalidRoaringBytes
		}
		prevHi = hi
		kind := ContainerKind(data[entryOff+2])
		if data[entryOff+3] != 0 {
			return ErrInvalidRoaringBytes
		}
		pOff := uint64(binary.LittleEndian.Uint32(data[entryOff+4 : entryOff+8]))
		pLen := uint64(binary.LittleEndian.Uint32(data[entryOff+8 : entryOff+12]))
		if pOff != expectedOff || pLen == 0 || pOff+pLen > uint64(len(data)) {
			return ErrInvalidRoaringBytes
		}
		payload := data[pOff : pOff+pLen]
		expectedOff += pLen

		switch kind {
		case ContainerArray:
			if pLen%2 != 0 {
				return ErrInvalidRoaringBytes
			}
			n := int(pLen / 2)
			if n < 1 || n > arrayMaxSize {
				return ErrInvalidRoaringBytes
			}
			arr := make([]uint16, n)
			var prevVal uint16
			for j := 0; j < n; j++ {
				v := binary.LittleEndian.Uint16(payload[j*2 : j*2+2])
				if j > 0 && v <= prevVal {
					return ErrInvalidRoaringBytes
				}
				prevVal = v
				arr[j] = v
			}
			newChunks[hi] = &chunkContainer{kind: ContainerArray, array: arr}

		case ContainerBitset:
			if pLen != 1024*8 {
				return ErrInvalidRoaringBytes
			}
			bs := new([1024]uint64)
			nonZero := false
			for w := 0; w < 1024; w++ {
				word := binary.LittleEndian.Uint64(payload[w*8 : w*8+8])
				if word != 0 {
					nonZero = true
				}
				bs[w] = word
			}
			if !nonZero {
				return ErrInvalidRoaringBytes
			}
			newChunks[hi] = &chunkContainer{kind: ContainerBitset, bitset: bs}

		case ContainerRun:
			if pLen < 6 {
				return ErrInvalidRoaringBytes
			}
			numRuns := int(binary.LittleEndian.Uint16(payload[0:2]))
			if numRuns < 1 || numRuns > 2048 || int(pLen) != 2+numRuns*4 {
				return ErrInvalidRoaringBytes
			}
			runs := make([]runInterval16, numRuns)
			var prevEnd uint32
			for rIdx := 0; rIdx < numRuns; rIdx++ {
				base := 2 + rIdx*4
				st := binary.LittleEndian.Uint16(payload[base : base+2])
				ln := binary.LittleEndian.Uint16(payload[base+2 : base+4])
				end := uint32(st) + uint32(ln)
				if end > 0xFFFF {
					return ErrInvalidRoaringBytes
				}
				if rIdx > 0 && uint32(st) <= prevEnd {
					return ErrInvalidRoaringBytes
				}
				prevEnd = end
				runs[rIdx] = runInterval16{start: st, length: ln}
			}
			newChunks[hi] = &chunkContainer{kind: ContainerRun, runs: runs}

		default:
			return ErrInvalidRoaringBytes
		}
	}
	if expectedOff != uint64(len(data)) {
		return ErrInvalidRoaringBytes
	}
	b.chunks = newChunks
	return nil
}

// ============================================================================
// 4. 64-bit Roaring64Bitmap Engine
// ============================================================================

type roaring64Bucket struct {
	high uint32
	low  *Bitmap
}

// Roaring64Bitmap is a full 64-bit compressed Roaring Bitmap partitioning uint64 elements
// by their upper 32-bit key into a sorted directory of 32-bit Roaring Bitmaps.
type Roaring64Bitmap struct {
	buckets []roaring64Bucket
}

// NewRoaring64Bitmap creates an empty 64-bit Roaring Bitmap.
func NewRoaring64Bitmap() *Roaring64Bitmap {
	return &Roaring64Bitmap{}
}

// New64 is a shorthand constructor for NewRoaring64Bitmap.
func New64() *Roaring64Bitmap {
	return &Roaring64Bitmap{}
}

// Of64 creates a 64-bit Roaring Bitmap populated with values.
func Of64(values ...uint64) *Roaring64Bitmap {
	b := NewRoaring64Bitmap()
	for _, v := range values {
		b.Add(v)
	}
	return b
}

func (b *Roaring64Bitmap) findBucket(high uint32) (int, bool) {
	idx := sort.Search(len(b.buckets), func(i int) bool {
		return b.buckets[i].high >= high
	})
	if idx < len(b.buckets) && b.buckets[idx].high == high {
		return idx, true
	}
	return idx, false
}

func (b *Roaring64Bitmap) getOrCreateBucket(high uint32) *Bitmap {
	idx, ok := b.findBucket(high)
	if ok {
		return b.buckets[idx].low
	}
	bm := New()
	b.buckets = append(b.buckets, roaring64Bucket{})
	copy(b.buckets[idx+1:], b.buckets[idx:])
	b.buckets[idx] = roaring64Bucket{high: high, low: bm}
	return bm
}

// Add inserts x into the 64-bit Roaring Bitmap.
func (b *Roaring64Bitmap) Add(x uint64) {
	high := uint32(x >> 32)
	low32 := uint32(x)
	bm := b.getOrCreateBucket(high)
	hi16 := uint16(low32 >> 16)
	lo16 := uint16(low32 & 0xFFFF)
	ch, ok := bm.chunks[hi16]
	if !ok {
		ch = newChunkContainer()
		bm.chunks[hi16] = ch
	}
	ch.addFast(lo16)
}

// AddRange inserts all uint64 integers in [minVal, maxVal] inclusive, encoding contiguous
// 16-bit chunks directly as RLE RunContainers without element-by-element loops.
func (b *Roaring64Bitmap) AddRange(minVal, maxVal uint64) {
	if maxVal < minVal {
		return
	}
	cur := minVal
	for {
		high := uint32(cur >> 32)
		bucketEnd := (uint64(high) << 32) | 0xFFFFFFFF
		if maxVal < bucketEnd {
			bucketEnd = maxVal
		}
		bm := b.getOrCreateBucket(high)
		loCur := uint32(cur)
		loMax := uint32(bucketEnd)
		for {
			hi16 := uint16(loCur >> 16)
			chunkMax32 := (uint32(hi16) << 16) | 0xFFFF
			if loMax < chunkMax32 {
				chunkMax32 = loMax
			}
			bm.addChunkRange(hi16, uint16(loCur&0xFFFF), uint16(chunkMax32&0xFFFF))
			if chunkMax32 == loMax {
				break
			}
			loCur = chunkMax32 + 1
		}
		if bucketEnd == maxVal || bucketEnd == math.MaxUint64 {
			break
		}
		cur = bucketEnd + 1
	}
}

// Remove deletes x from the 64-bit Roaring Bitmap.
func (b *Roaring64Bitmap) Remove(x uint64) {
	if b == nil || len(b.buckets) == 0 {
		return
	}
	high := uint32(x >> 32)
	idx, ok := b.findBucket(high)
	if !ok {
		return
	}
	bm := b.buckets[idx].low
	bm.Remove(uint32(x))
	if len(bm.chunks) == 0 {
		copy(b.buckets[idx:], b.buckets[idx+1:])
		b.buckets[len(b.buckets)-1] = roaring64Bucket{}
		b.buckets = b.buckets[:len(b.buckets)-1]
	}
}

// Contains reports whether x is present in the 64-bit Roaring Bitmap.
func (b *Roaring64Bitmap) Contains(x uint64) bool {
	if b == nil {
		return false
	}
	idx, ok := b.findBucket(uint32(x >> 32))
	if !ok {
		return false
	}
	return b.buckets[idx].low.Contains(uint32(x))
}

// Cardinality returns the exact total count of distinct uint64 integers in the bitmap.
func (b *Roaring64Bitmap) Cardinality() uint64 {
	if b == nil {
		return 0
	}
	var total uint64
	for _, bk := range b.buckets {
		total += uint64(bk.low.Cardinality())
	}
	return total
}

// Minimum returns the smallest uint64 in the bitmap, or (0, false) if empty.
func (b *Roaring64Bitmap) Minimum() (uint64, bool) {
	if b == nil || len(b.buckets) == 0 {
		return 0, false
	}
	for _, bk := range b.buckets {
		if lo, ok := bk.low.Minimum(); ok {
			return (uint64(bk.high) << 32) | uint64(lo), true
		}
	}
	return 0, false
}

// Maximum returns the largest uint64 in the bitmap, or (0, false) if empty.
func (b *Roaring64Bitmap) Maximum() (uint64, bool) {
	if b == nil || len(b.buckets) == 0 {
		return 0, false
	}
	for i := len(b.buckets) - 1; i >= 0; i-- {
		bk := b.buckets[i]
		if lo, ok := bk.low.Maximum(); ok {
			return (uint64(bk.high) << 32) | uint64(lo), true
		}
	}
	return 0, false
}

// Rank returns the count of integers in the bitmap that are <= x.
func (b *Roaring64Bitmap) Rank(x uint64) uint64 {
	if b == nil || len(b.buckets) == 0 {
		return 0
	}
	targetHigh := uint32(x >> 32)
	targetLow := uint32(x)
	var total uint64
	for _, bk := range b.buckets {
		if bk.high < targetHigh {
			total += uint64(bk.low.Cardinality())
		} else if bk.high == targetHigh {
			total += uint64(bk.low.Rank(targetLow))
			break
		} else {
			break
		}
	}
	return total
}

// Select returns the 0-indexed rank-th smallest uint64 in the bitmap.
func (b *Roaring64Bitmap) Select(rank uint64) (uint64, bool) {
	if b == nil {
		return 0, false
	}
	rem := rank
	for _, bk := range b.buckets {
		card := uint64(bk.low.Cardinality())
		if rem < card {
			lo, ok := bk.low.Select(int(rem))
			if !ok {
				return 0, false
			}
			return (uint64(bk.high) << 32) | uint64(lo), true
		}
		rem -= card
	}
	return 0, false
}

// Clone returns a deep copy of b.
func (b *Roaring64Bitmap) Clone() *Roaring64Bitmap {
	out := NewRoaring64Bitmap()
	if b == nil || len(b.buckets) == 0 {
		return out
	}
	out.buckets = make([]roaring64Bucket, len(b.buckets))
	for i, bk := range b.buckets {
		out.buckets[i] = roaring64Bucket{
			high: bk.high,
			low:  bk.low.clone(),
		}
	}
	return out
}

// And returns a new 64-bit Roaring Bitmap containing the intersection b ∩ other.
func (b *Roaring64Bitmap) And(other *Roaring64Bitmap) *Roaring64Bitmap {
	out := NewRoaring64Bitmap()
	if b == nil || other == nil {
		return out
	}
	i, j := 0, 0
	for i < len(b.buckets) && j < len(other.buckets) {
		hA, hB := b.buckets[i].high, other.buckets[j].high
		if hA == hB {
			inter := And(b.buckets[i].low, other.buckets[j].low)
			if len(inter.chunks) > 0 {
				out.buckets = append(out.buckets, roaring64Bucket{high: hA, low: inter})
			}
			i++
			j++
		} else if hA < hB {
			i++
		} else {
			j++
		}
	}
	return out
}

// Or returns a new 64-bit Roaring Bitmap containing the union b ∪ other.
func (b *Roaring64Bitmap) Or(other *Roaring64Bitmap) *Roaring64Bitmap {
	if b == nil && other == nil {
		return NewRoaring64Bitmap()
	}
	if b == nil {
		return other.Clone()
	}
	if other == nil {
		return b.Clone()
	}
	out := NewRoaring64Bitmap()
	out.buckets = make([]roaring64Bucket, 0, len(b.buckets)+len(other.buckets))
	i, j := 0, 0
	for i < len(b.buckets) && j < len(other.buckets) {
		hA, hB := b.buckets[i].high, other.buckets[j].high
		if hA == hB {
			u := Or(b.buckets[i].low, other.buckets[j].low)
			if len(u.chunks) > 0 {
				out.buckets = append(out.buckets, roaring64Bucket{high: hA, low: u})
			}
			i++
			j++
		} else if hA < hB {
			out.buckets = append(out.buckets, roaring64Bucket{high: hA, low: b.buckets[i].low.clone()})
			i++
		} else {
			out.buckets = append(out.buckets, roaring64Bucket{high: hB, low: other.buckets[j].low.clone()})
			j++
		}
	}
	for ; i < len(b.buckets); i++ {
		out.buckets = append(out.buckets, roaring64Bucket{high: b.buckets[i].high, low: b.buckets[i].low.clone()})
	}
	for ; j < len(other.buckets); j++ {
		out.buckets = append(out.buckets, roaring64Bucket{high: other.buckets[j].high, low: other.buckets[j].low.clone()})
	}
	return out
}

// Xor returns a new 64-bit Roaring Bitmap containing the symmetric difference b Δ other.
func (b *Roaring64Bitmap) Xor(other *Roaring64Bitmap) *Roaring64Bitmap {
	if b == nil && other == nil {
		return NewRoaring64Bitmap()
	}
	if b == nil {
		return other.Clone()
	}
	if other == nil {
		return b.Clone()
	}
	out := NewRoaring64Bitmap()
	i, j := 0, 0
	for i < len(b.buckets) && j < len(other.buckets) {
		hA, hB := b.buckets[i].high, other.buckets[j].high
		if hA == hB {
			sym := Xor(b.buckets[i].low, other.buckets[j].low)
			if len(sym.chunks) > 0 {
				out.buckets = append(out.buckets, roaring64Bucket{high: hA, low: sym})
			}
			i++
			j++
		} else if hA < hB {
			out.buckets = append(out.buckets, roaring64Bucket{high: hA, low: b.buckets[i].low.clone()})
			i++
		} else {
			out.buckets = append(out.buckets, roaring64Bucket{high: hB, low: other.buckets[j].low.clone()})
			j++
		}
	}
	for ; i < len(b.buckets); i++ {
		out.buckets = append(out.buckets, roaring64Bucket{high: b.buckets[i].high, low: b.buckets[i].low.clone()})
	}
	for ; j < len(other.buckets); j++ {
		out.buckets = append(out.buckets, roaring64Bucket{high: other.buckets[j].high, low: other.buckets[j].low.clone()})
	}
	return out
}

// AndNot returns a new 64-bit Roaring Bitmap containing the difference b \ other.
func (b *Roaring64Bitmap) AndNot(other *Roaring64Bitmap) *Roaring64Bitmap {
	if b == nil {
		return NewRoaring64Bitmap()
	}
	if other == nil || len(other.buckets) == 0 {
		return b.Clone()
	}
	out := NewRoaring64Bitmap()
	i, j := 0, 0
	for i < len(b.buckets) && j < len(other.buckets) {
		hA, hB := b.buckets[i].high, other.buckets[j].high
		if hA == hB {
			diff := AndNot(b.buckets[i].low, other.buckets[j].low)
			if len(diff.chunks) > 0 {
				out.buckets = append(out.buckets, roaring64Bucket{high: hA, low: diff})
			}
			i++
			j++
		} else if hA < hB {
			out.buckets = append(out.buckets, roaring64Bucket{high: hA, low: b.buckets[i].low.clone()})
			i++
		} else {
			j++
		}
	}
	for ; i < len(b.buckets); i++ {
		out.buckets = append(out.buckets, roaring64Bucket{high: b.buckets[i].high, low: b.buckets[i].low.clone()})
	}
	return out
}

// And64 computes a ∩ b on 64-bit Roaring Bitmaps.
func And64(a, b *Roaring64Bitmap) *Roaring64Bitmap {
	if a == nil {
		return NewRoaring64Bitmap()
	}
	return a.And(b)
}

// Or64 computes a ∪ b on 64-bit Roaring Bitmaps.
func Or64(a, b *Roaring64Bitmap) *Roaring64Bitmap {
	if a == nil {
		return b.Or(nil)
	}
	return a.Or(b)
}

// Xor64 computes a Δ b on 64-bit Roaring Bitmaps.
func Xor64(a, b *Roaring64Bitmap) *Roaring64Bitmap {
	if a == nil {
		return b.Xor(nil)
	}
	return a.Xor(b)
}

// AndNot64 computes a \ b on 64-bit Roaring Bitmaps.
func AndNot64(a, b *Roaring64Bitmap) *Roaring64Bitmap {
	if a == nil {
		return NewRoaring64Bitmap()
	}
	return a.AndNot(b)
}

// AndCardinality returns |b ∩ other| directly over sorted 64-bit buckets and 16-bit containers
// with zero heap allocations.
func (b *Roaring64Bitmap) AndCardinality(other *Roaring64Bitmap) uint64 {
	if b == nil || other == nil || len(b.buckets) == 0 || len(other.buckets) == 0 {
		return 0
	}
	var total uint64
	i, j := 0, 0
	for i < len(b.buckets) && j < len(other.buckets) {
		hA, hB := b.buckets[i].high, other.buckets[j].high
		if hA == hB {
			total += uint64(AndCardinality(b.buckets[i].low, other.buckets[j].low))
			i++
			j++
		} else if hA < hB {
			i++
		} else {
			j++
		}
	}
	return total
}

// OrCardinality returns |b ∪ other| with zero heap allocations.
func (b *Roaring64Bitmap) OrCardinality(other *Roaring64Bitmap) uint64 {
	if b == nil && other == nil {
		return 0
	}
	if b == nil {
		return other.Cardinality()
	}
	if other == nil {
		return b.Cardinality()
	}
	return b.Cardinality() + other.Cardinality() - b.AndCardinality(other)
}

// JaccardIndex returns the exact Jaccard similarity |b ∩ other| / |b ∪ other| in [0, 1]
// with zero heap allocations.
func (b *Roaring64Bitmap) JaccardIndex(other *Roaring64Bitmap) float64 {
	var cA, cB uint64
	if b != nil {
		cA = b.Cardinality()
	}
	if other != nil {
		cB = other.Cardinality()
	}
	if cA == 0 && cB == 0 {
		return 1.0
	}
	inter := b.AndCardinality(other)
	union := cA + cB - inter
	if union == 0 {
		return 0.0
	}
	return float64(inter) / float64(union)
}

// AndCardinality64 is a package-level helper for (*Roaring64Bitmap).AndCardinality.
func AndCardinality64(a, b *Roaring64Bitmap) uint64 {
	if a == nil {
		return 0
	}
	return a.AndCardinality(b)
}

// OrCardinality64 is a package-level helper for (*Roaring64Bitmap).OrCardinality.
func OrCardinality64(a, b *Roaring64Bitmap) uint64 {
	if a == nil {
		return b.OrCardinality(nil)
	}
	return a.OrCardinality(b)
}

// JaccardIndex64 is a package-level helper for (*Roaring64Bitmap).JaccardIndex.
func JaccardIndex64(a, b *Roaring64Bitmap) float64 {
	if a == nil {
		return (*Roaring64Bitmap)(nil).JaccardIndex(b)
	}
	return a.JaccardIndex(b)
}

// Roaring64Iterator streams elements of a Roaring64Bitmap in ascending uint64 order
// directly from Array, Bitset, and Run containers without materializing the full bitmap slice.
type Roaring64Iterator struct {
	bm        *Roaring64Bitmap
	bucketIdx int
	his       []uint16
	hiIdx     int
	curCh     *chunkContainer
	// Per-container cursor state
	arrIdx    int
	bsWordIdx int
	bsWord    uint64
	runIdx    int
	runOffset uint32
	hasCur    bool
	curVal    uint64
}

// Iterator returns a streaming ascending iterator over b.
func (b *Roaring64Bitmap) Iterator() *Roaring64Iterator {
	it := &Roaring64Iterator{bm: b, bucketIdx: -1}
	it.advance()
	return it
}

func (it *Roaring64Iterator) initContainer(ch *chunkContainer) bool {
	it.curCh = ch
	switch ch.kind {
	case ContainerArray:
		it.arrIdx = 0
		return len(ch.array) > 0
	case ContainerBitset:
		it.bsWordIdx = 0
		it.bsWord = 0
		for it.bsWordIdx < 1024 {
			if ch.bitset[it.bsWordIdx] != 0 {
				it.bsWord = ch.bitset[it.bsWordIdx]
				return true
			}
			it.bsWordIdx++
		}
		return false
	case ContainerRun:
		it.runIdx = 0
		it.runOffset = 0
		return len(ch.runs) > 0
	}
	return false
}

func (it *Roaring64Iterator) nextFromContainer() (uint16, bool) {
	ch := it.curCh
	if ch == nil {
		return 0, false
	}
	switch ch.kind {
	case ContainerArray:
		if it.arrIdx >= len(ch.array) {
			return 0, false
		}
		v := ch.array[it.arrIdx]
		it.arrIdx++
		return v, true

	case ContainerBitset:
		for it.bsWord == 0 {
			it.bsWordIdx++
			if it.bsWordIdx >= 1024 {
				return 0, false
			}
			it.bsWord = ch.bitset[it.bsWordIdx]
		}
		tz := bits.TrailingZeros64(it.bsWord)
		it.bsWord &= it.bsWord - 1
		return uint16(it.bsWordIdx*64 + tz), true

	case ContainerRun:
		if it.runIdx >= len(ch.runs) {
			return 0, false
		}
		r := ch.runs[it.runIdx]
		v := uint16(uint32(r.start) + it.runOffset)
		if it.runOffset < uint32(r.length) {
			it.runOffset++
		} else {
			it.runIdx++
			it.runOffset = 0
		}
		return v, true
	}
	return 0, false
}

func (it *Roaring64Iterator) advance() {
	if it.bm == nil {
		it.hasCur = false
		return
	}
	for {
		if it.curCh != nil {
			if lo16, ok := it.nextFromContainer(); ok {
				high32 := uint64(it.bm.buckets[it.bucketIdx].high)
				hi16 := uint64(it.his[it.hiIdx])
				it.curVal = (high32 << 32) | (hi16 << 16) | uint64(lo16)
				it.hasCur = true
				return
			}
			it.curCh = nil
			it.hiIdx++
		}
		if it.bucketIdx >= 0 && it.hiIdx < len(it.his) {
			ch := it.bm.buckets[it.bucketIdx].low.chunks[it.his[it.hiIdx]]
			it.initContainer(ch)
			continue
		}
		it.bucketIdx++
		if it.bucketIdx >= len(it.bm.buckets) {
			it.hasCur = false
			return
		}
		it.his = it.bm.buckets[it.bucketIdx].low.sortedChunkKeys()
		it.hiIdx = 0
		if len(it.his) > 0 {
			it.initContainer(it.bm.buckets[it.bucketIdx].low.chunks[it.his[0]])
		}
	}
}

// HasNext reports whether the iterator has at least one remaining uint64 element.
func (it *Roaring64Iterator) HasNext() bool {
	return it != nil && it.hasCur
}

// Next returns the current uint64 element and advances the iterator.
func (it *Roaring64Iterator) Next() uint64 {
	if it == nil || !it.hasCur {
		return 0
	}
	v := it.curVal
	it.advance()
	return v
}

// ToSlice returns all elements of b in ascending uint64 order.
func (b *Roaring64Bitmap) ToSlice() []uint64 {
	card := b.Cardinality()
	if card == 0 {
		return nil
	}
	out := make([]uint64, 0, int(card))
	for it := b.Iterator(); it.HasNext(); {
		out = append(out, it.Next())
	}
	return out
}

// MarshalBinary serializes a 64-bit Roaring64Bitmap into a deterministic portable binary slice.
// Header: "RGRB64\x02\x00" (8B) | bucketCount (4B LE) | Directory[bucketCount * 12B] | 32-bit BucketPayloads.
func (b *Roaring64Bitmap) MarshalBinary() ([]byte, error) {
	var validBuckets []roaring64Bucket
	if b != nil {
		for _, bk := range b.buckets {
			if bk.low != nil && bk.low.Cardinality() > 0 {
				validBuckets = append(validBuckets, bk)
			}
		}
	}
	n := len(validBuckets)
	encoded := make([][]byte, n)
	totalPayload := 0
	for i, bk := range validBuckets {
		raw, err := bk.low.MarshalBinary()
		if err != nil {
			return nil, err
		}
		encoded[i] = raw
		totalPayload += len(raw)
	}

	dirStart := 12
	payloadStart := dirStart + n*12
	out := make([]byte, payloadStart+totalPayload)
	copy(out[0:8], roaring64Magic)
	binary.LittleEndian.PutUint32(out[8:12], uint32(n))

	curOff := payloadStart
	for i, bk := range validBuckets {
		entryOff := dirStart + i*12
		raw := encoded[i]
		binary.LittleEndian.PutUint32(out[entryOff:entryOff+4], bk.high)
		binary.LittleEndian.PutUint32(out[entryOff+4:entryOff+8], uint32(curOff))
		binary.LittleEndian.PutUint32(out[entryOff+8:entryOff+12], uint32(len(raw)))
		copy(out[curOff:curOff+len(raw)], raw)
		curOff += len(raw)
	}
	return out, nil
}

// UnmarshalBinary decodes a 64-bit Roaring64Bitmap from a deterministic binary slice,
// enforcing header magic, directory monotonicity, non-empty buckets, and strict bounds checks.
func (b *Roaring64Bitmap) UnmarshalBinary(data []byte) error {
	if b == nil || len(data) < 12 || string(data[0:8]) != roaring64Magic {
		return ErrInvalidRoaringBytes
	}
	bucketCount := uint64(binary.LittleEndian.Uint32(data[8:12]))
	if bucketCount > uint64(len(data)-12)/12 {
		return ErrInvalidRoaringBytes
	}
	dirEnd := uint64(12) + bucketCount*12
	if dirEnd > uint64(len(data)) {
		return ErrInvalidRoaringBytes
	}

	newBuckets := make([]roaring64Bucket, bucketCount)
	expectedOff := dirEnd
	var prevHigh uint32
	for i := uint64(0); i < bucketCount; i++ {
		entryOff := 12 + int(i*12)
		high := binary.LittleEndian.Uint32(data[entryOff : entryOff+4])
		if i > 0 && high <= prevHigh {
			return ErrInvalidRoaringBytes
		}
		prevHigh = high
		pOff := uint64(binary.LittleEndian.Uint32(data[entryOff+4 : entryOff+8]))
		pLen := uint64(binary.LittleEndian.Uint32(data[entryOff+8 : entryOff+12]))
		if pOff != expectedOff || pLen == 0 || pOff+pLen > uint64(len(data)) {
			return ErrInvalidRoaringBytes
		}
		expectedOff += pLen

		lowBM := New()
		if err := lowBM.UnmarshalBinary(data[pOff : pOff+pLen]); err != nil {
			return err
		}
		if lowBM.Cardinality() == 0 {
			return ErrInvalidRoaringBytes
		}
		newBuckets[i] = roaring64Bucket{high: high, low: lowBM}
	}
	if expectedOff != uint64(len(data)) {
		return ErrInvalidRoaringBytes
	}
	b.buckets = newBuckets
	return nil
}
