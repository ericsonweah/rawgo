// Package entropy provides a zero-dependency information-theoretic compression engine
// implementing Jarek Duda's Range Asymmetric Numeral Systems (rANS), Canonical Huffman
// prefix coding, and hash-chain LZ77 sliding-window dictionary compression using only
// the Go standard library.
package entropy

import (
	"container/heap"
	"encoding/binary"
	"errors"
	"math"
	"sort"
)

var (
	ErrCorruptRANSStream    = errors.New("entropy: corrupt or truncated rANS stream")
	ErrCorruptHuffmanStream = errors.New("entropy: corrupt or truncated Canonical Huffman stream")
	ErrCorruptLZ77Stream    = errors.New("entropy: corrupt or truncated LZ77 stream")
)

const (
	ransScaleBits = 12
	ransScaleM    = 1 << ransScaleBits // 4096
	ransStateL    = uint64(1) << 23
)

// ComputeShannonEntropy returns the empirical Shannon entropy in bits per byte [0, 8].
func ComputeShannonEntropy(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}
	var counts [256]int
	for _, b := range data {
		counts[b]++
	}
	n := float64(len(data))
	var h float64
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / n
			h -= p * math.Log2(p)
		}
	}
	return h
}

// buildNormalizedFreqs scales raw byte frequencies to sum to ransScaleM (4096) with F[s] >= 1 for present symbols.
func buildNormalizedFreqs(data []byte) ([256]uint16, [256]uint16) {
	var raw [256]int
	for _, b := range data {
		raw[b]++
	}
	var freqs [256]uint16
	n := len(data)
	if n == 0 {
		return freqs, [256]uint16{}
	}

	total := 0
	maxSym := 0
	maxCount := -1
	for s := 0; s < 256; s++ {
		if raw[s] > 0 {
			scaled := (raw[s] * ransScaleM) / n
			if scaled < 1 {
				scaled = 1
			}
			freqs[s] = uint16(scaled)
			total += scaled
			if raw[s] > maxCount {
				maxCount = raw[s]
				maxSym = s
			}
		}
	}

	diff := ransScaleM - total
	if diff > 0 {
		freqs[maxSym] += uint16(diff)
	} else if diff < 0 {
		need := -diff
		for need > 0 {
			reduced := false
			for s := 0; s < 256 && need > 0; s++ {
				if freqs[s] > 1 {
					freqs[s]--
					need--
					reduced = true
				}
			}
			if !reduced {
				break
			}
		}
	}

	var cum [256]uint16
	var acc uint16
	for s := 0; s < 256; s++ {
		cum[s] = acc
		acc += freqs[s]
	}
	return freqs, cum
}

// RANSEncode compresses data using 64-bit byte-renormalized Range Asymmetric Numeral Systems (rANS).
func RANSEncode(data []byte) []byte {
	if len(data) == 0 {
		return []byte{0, 0, 0, 0, 0, 0}
	}
	freqs, cum := buildNormalizedFreqs(data)

	// Encode reverse symbol stream into byte stack
	state := ransStateL
	var byteStack []byte
	for i := len(data) - 1; i >= 0; i-- {
		s := data[i]
		f := uint64(freqs[s])
		c := uint64(cum[s])
		// Renormalize: ensure stateAfter < (ransStateL << 8)
		xMax := ((ransStateL >> ransScaleBits) << 8) * f
		for state >= xMax {
			byteStack = append(byteStack, byte(state&0xFF))
			state >>= 8
		}
		state = ((state / f) << ransScaleBits) + (state % f) + c
	}

	// Count active symbols for header
	activeCount := 0
	for s := 0; s < 256; s++ {
		if freqs[s] > 0 {
			activeCount++
		}
	}

	// Header format:
	// [0..3]: uint32 original length
	// [4..5]: uint16 active symbol count
	// Active symbol entries: 1 byte symbol + uint16 freq
	// [next 8 bytes]: uint64 final rANS state
	// [remaining]: reversed byteStack
	headerSize := 6 + activeCount*3 + 8
	out := make([]byte, headerSize+len(byteStack))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(data)))
	binary.BigEndian.PutUint16(out[4:6], uint16(activeCount))
	pos := 6
	for s := 0; s < 256; s++ {
		if freqs[s] > 0 {
			out[pos] = byte(s)
			binary.BigEndian.PutUint16(out[pos+1:pos+3], freqs[s])
			pos += 3
		}
	}
	binary.BigEndian.PutUint64(out[pos:pos+8], state)
	pos += 8
	// Emit byteStack in reverse so decoder reads forward
	for i := len(byteStack) - 1; i >= 0; i-- {
		out[pos] = byteStack[i]
		pos++
	}
	return out
}

// RANSDecode decompresses a byte slice produced by RANSEncode.
func RANSDecode(encoded []byte) ([]byte, error) {
	if len(encoded) < 6 {
		return nil, ErrCorruptRANSStream
	}
	origLen := int(binary.BigEndian.Uint32(encoded[0:4]))
	activeCount := int(binary.BigEndian.Uint16(encoded[4:6]))
	if origLen == 0 {
		return []byte{}, nil
	}
	if activeCount <= 0 || activeCount > 256 || len(encoded) < 6+activeCount*3+8 {
		return nil, ErrCorruptRANSStream
	}

	var freqs [256]uint16
	var cum [256]uint16
	var slotToSym [ransScaleM]byte
	pos := 6
	var acc uint16
	for i := 0; i < activeCount; i++ {
		sym := encoded[pos]
		f := binary.BigEndian.Uint16(encoded[pos+1 : pos+3])
		pos += 3
		if f == 0 || int(acc)+int(f) > ransScaleM {
			return nil, ErrCorruptRANSStream
		}
		freqs[sym] = f
		cum[sym] = acc
		for k := uint16(0); k < f; k++ {
			slotToSym[acc+k] = sym
		}
		acc += f
	}
	if acc != ransScaleM {
		return nil, ErrCorruptRANSStream
	}

	state := binary.BigEndian.Uint64(encoded[pos : pos+8])
	pos += 8

	out := make([]byte, origLen)
	for i := 0; i < origLen; i++ {
		slot := uint16(state & (ransScaleM - 1))
		sym := slotToSym[slot]
		f := uint64(freqs[sym])
		c := uint64(cum[sym])

		state = f*(state>>ransScaleBits) + uint64(slot) - c
		for state < ransStateL && pos < len(encoded) {
			state = (state << 8) | uint64(encoded[pos])
			pos++
		}
		out[i] = sym
	}
	return out, nil
}

// --- Canonical Huffman Codec ---

type huffNode struct {
	sym   int
	freq  int
	left  *huffNode
	right *huffNode
}

type huffHeap []*huffNode

func (h huffHeap) Len() int { return len(h) }
func (h huffHeap) Less(i, j int) bool {
	if h[i].freq != h[j].freq {
		return h[i].freq < h[j].freq
	}
	return h[i].sym < h[j].sym
}
func (h huffHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *huffHeap) Push(x interface{}) { *h = append(*h, x.(*huffNode)) }
func (h *huffHeap) Pop() interface{} {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

type symLen struct {
	sym    byte
	length int
}

func buildCanonicalCodes(lengths [256]byte) ([256]uint32, []symLen) {
	var list []symLen
	for s := 0; s < 256; s++ {
		if lengths[s] > 0 {
			list = append(list, symLen{sym: byte(s), length: int(lengths[s])})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].length != list[j].length {
			return list[i].length < list[j].length
		}
		return list[i].sym < list[j].sym
	})
	var codes [256]uint32
	var code uint32
	prevLen := 0
	for _, item := range list {
		if prevLen > 0 {
			code = (code + 1) << (item.length - prevLen)
		}
		codes[item.sym] = code
		prevLen = item.length
	}
	return codes, list
}

// CanonicalHuffmanEncode compresses data using canonical prefix-free Huffman coding.
func CanonicalHuffmanEncode(data []byte) []byte {
	if len(data) == 0 {
		return []byte{0, 0, 0, 0, 0, 0}
	}
	var counts [256]int
	for _, b := range data {
		counts[b]++
	}
	var pq huffHeap
	for s := 0; s < 256; s++ {
		if counts[s] > 0 {
			pq = append(pq, &huffNode{sym: s, freq: counts[s]})
		}
	}
	heap.Init(&pq)

	var lengths [256]byte
	if pq.Len() == 1 {
		only := heap.Pop(&pq).(*huffNode)
		lengths[only.sym] = 1
	} else {
		nextInternal := 256
		for pq.Len() > 1 {
			a := heap.Pop(&pq).(*huffNode)
			b := heap.Pop(&pq).(*huffNode)
			parent := &huffNode{
				sym:   nextInternal,
				freq:  a.freq + b.freq,
				left:  a,
				right: b,
			}
			nextInternal++
			heap.Push(&pq, parent)
		}
		root := heap.Pop(&pq).(*huffNode)
		var walk func(n *huffNode, depth byte)
		walk = func(n *huffNode, depth byte) {
			if n.left == nil && n.right == nil {
				lengths[n.sym] = depth
				return
			}
			if n.left != nil {
				walk(n.left, depth+1)
			}
			if n.right != nil {
				walk(n.right, depth+1)
			}
		}
		walk(root, 0)
	}

	codes, list := buildCanonicalCodes(lengths)

	var bitBuf []byte
	var curByte byte
	var bitCount int
	for _, b := range data {
		l := int(lengths[b])
		c := codes[b]
		for bit := l - 1; bit >= 0; bit-- {
			curByte = (curByte << 1) | byte((c>>bit)&1)
			bitCount++
			if bitCount == 8 {
				bitBuf = append(bitBuf, curByte)
				curByte = 0
				bitCount = 0
			}
		}
	}
	if bitCount > 0 {
		curByte <<= (8 - bitCount)
		bitBuf = append(bitBuf, curByte)
	}

	out := make([]byte, 6+len(list)*2+len(bitBuf))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(data)))
	binary.BigEndian.PutUint16(out[4:6], uint16(len(list)))
	pos := 6
	for _, item := range list {
		out[pos] = item.sym
		out[pos+1] = byte(item.length)
		pos += 2
	}
	copy(out[pos:], bitBuf)
	return out
}

// CanonicalHuffmanDecode decompresses a byte slice produced by CanonicalHuffmanEncode.
func CanonicalHuffmanDecode(encoded []byte) ([]byte, error) {
	if len(encoded) < 6 {
		return nil, ErrCorruptHuffmanStream
	}
	origLen := int(binary.BigEndian.Uint32(encoded[0:4]))
	numSyms := int(binary.BigEndian.Uint16(encoded[4:6]))
	if origLen == 0 {
		return []byte{}, nil
	}
	if numSyms <= 0 || numSyms > 256 || len(encoded) < 6+numSyms*2 {
		return nil, ErrCorruptHuffmanStream
	}

	var lengths [256]byte
	pos := 6
	for i := 0; i < numSyms; i++ {
		sym := encoded[pos]
		l := encoded[pos+1]
		if l == 0 || l > 32 {
			return nil, ErrCorruptHuffmanStream
		}
		lengths[sym] = l
		pos += 2
	}

	codes, list := buildCanonicalCodes(lengths)
	// Build decode trie
	root := &huffNode{sym: -1}
	for _, item := range list {
		c := codes[item.sym]
		curr := root
		for bit := item.length - 1; bit >= 0; bit-- {
			b := (c >> bit) & 1
			if b == 0 {
				if curr.left == nil {
					curr.left = &huffNode{sym: -1}
				}
				curr = curr.left
			} else {
				if curr.right == nil {
					curr.right = &huffNode{sym: -1}
				}
				curr = curr.right
			}
		}
		curr.sym = int(item.sym)
	}

	bitStream := encoded[pos:]
	out := make([]byte, 0, origLen)
	curr := root
	for _, b := range bitStream {
		for bit := 7; bit >= 0; bit-- {
			if (b>>bit)&1 == 0 {
				curr = curr.left
			} else {
				curr = curr.right
			}
			if curr == nil {
				return nil, ErrCorruptHuffmanStream
			}
			if curr.sym >= 0 {
				out = append(out, byte(curr.sym))
				if len(out) == origLen {
					return out, nil
				}
				curr = root
			}
		}
	}
	return nil, ErrCorruptHuffmanStream
}

// --- Hash-Chain LZ77 Sliding-Window Compressor ---

// LZ77Compress compresses data using a 32 KiB sliding-window hash-table matcher.
func LZ77Compress(data []byte) []byte {
	const (
		windowSize = 32767
		minMatch   = 4
		maxMatch   = 255
		hashSize   = 1 << 14
	)
	if len(data) == 0 {
		return []byte{}
	}
	head := make([]int, hashSize)
	for i := range head {
		head[i] = -1
	}

	hash4 := func(i int) int {
		v := uint32(data[i]) | (uint32(data[i+1]) << 8) | (uint32(data[i+2]) << 16) | (uint32(data[i+3]) << 24)
		return int((v * 0x1E35A7BD) >> (32 - 14))
	}

	var out []byte
	var literals []byte
	flushLiterals := func() {
		for len(literals) > 0 {
			chunk := len(literals)
			if chunk > 127 {
				chunk = 127
			}
			// Token bit 7 == 0: literal run of length chunk (1..127)
			out = append(out, byte(chunk))
			out = append(out, literals[:chunk]...)
			literals = literals[chunk:]
		}
	}

	i := 0
	n := len(data)
	for i < n {
		if i+minMatch <= n {
			h := hash4(i)
			prev := head[h]
			head[h] = i
			if prev >= 0 && i-prev <= windowSize {
				matchLen := 0
				for matchLen < maxMatch && i+matchLen < n && data[prev+matchLen] == data[i+matchLen] {
					matchLen++
				}
				if matchLen >= minMatch {
					flushLiterals()
					offset := uint16(i - prev)
					// Token bit 7 == 1: match token (0x80 | hi7(offset), lo8(offset), matchLen)
					out = append(out, byte(0x80|((offset>>8)&0x7F)), byte(offset&0xFF), byte(matchLen))
					for k := 1; k < matchLen && i+k+minMatch <= n; k++ {
						head[hash4(i+k)] = i + k
					}
					i += matchLen
					continue
				}
			}
		}
		literals = append(literals, data[i])
		i++
	}
	flushLiterals()
	return out
}

// LZ77Decompress reconstructs original bytes from an LZ77Compress stream.
func LZ77Decompress(stream []byte) ([]byte, error) {
	var out []byte
	pos := 0
	for pos < len(stream) {
		tok := stream[pos]
		pos++
		if (tok & 0x80) == 0 {
			litLen := int(tok)
			if litLen == 0 || pos+litLen > len(stream) {
				return nil, ErrCorruptLZ77Stream
			}
			out = append(out, stream[pos:pos+litLen]...)
			pos += litLen
		} else {
			if pos+2 > len(stream) {
				return nil, ErrCorruptLZ77Stream
			}
			offset := (int(tok&0x7F) << 8) | int(stream[pos])
			matchLen := int(stream[pos+1])
			pos += 2
			if offset <= 0 || offset > len(out) || matchLen == 0 {
				return nil, ErrCorruptLZ77Stream
			}
			start := len(out) - offset
			for k := 0; k < matchLen; k++ {
				out = append(out, out[start+k])
			}
		}
	}
	return out, nil
}
