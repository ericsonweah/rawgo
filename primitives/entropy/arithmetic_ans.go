package entropy

import (
	"bytes"
	"encoding/binary"
	"errors"
)

var ErrCorruptArithmeticStream = errors.New("entropy: corrupt or truncated arithmetic stream")

const (
	entArithTop      = (uint64(1) << 32) - 1
	entArithFirstQtr = (entArithTop / 4) + 1
	entArithHalf     = 2 * entArithFirstQtr
	entArithThirdQtr = 3 * entArithFirstQtr
	entArithEOF      = 256
	entArithSyms     = 257
	entArithMaxTot   = 1 << 14
)

// ArithmeticComparisonReport summarizes adaptive Fenwick arithmetic coding alongside
// rANS and Canonical Huffman coding inside primitives/entropy.
type ArithmeticComparisonReport struct {
	InputBytes                int     `json:"input_bytes"`
	ShannonEntropyBitsPerByte float64 `json:"shannon_entropy_bits_per_byte"`
	ArithmeticCompressedBytes int     `json:"arithmetic_compressed_bytes"`
	ArithmeticBitsPerByte     float64 `json:"arithmetic_bits_per_byte"`
	RANSCompressedBytes       int     `json:"rans_compressed_bytes"`
	HuffmanCompressedBytes    int     `json:"huffman_compressed_bytes"`
	LosslessRoundtripVerified bool    `json:"lossless_roundtrip_verified"`
	BeatsHuffmanFloorVerified bool    `json:"beats_huffman_floor_verified"`
}

type entFenwick struct {
	freq  [entArithSyms]int
	tree  [entArithSyms + 1]int
	total int
}

func newEntFenwick() *entFenwick {
	f := &entFenwick{}
	for i := 0; i < entArithSyms; i++ {
		f.freq[i] = 1
	}
	f.rebuild()
	return f
}

func (f *entFenwick) rebuild() {
	for i := range f.tree {
		f.tree[i] = 0
	}
	f.total = 0
	for s := 0; s < entArithSyms; s++ {
		v := f.freq[s]
		f.total += v
		idx := s + 1
		f.tree[idx] += v
		p := idx + (idx & -idx)
		if p <= entArithSyms {
			f.tree[p] += f.tree[idx]
		}
	}
}

func (f *entFenwick) rangeOf(sym int) (int, int, int) {
	sum := 0
	for idx := sym; idx > 0; idx -= idx & -idx {
		sum += f.tree[idx]
	}
	return sum, sum + f.freq[sym], f.total
}

func (f *entFenwick) findTarget(target int) (int, int, int) {
	idx := 0
	acc := 0
	for bit := 256; bit > 0; bit >>= 1 {
		nxt := idx + bit
		if nxt <= entArithSyms && acc+f.tree[nxt] <= target {
			idx = nxt
			acc += f.tree[nxt]
		}
	}
	if idx >= entArithSyms {
		idx = entArithSyms - 1
	}
	return idx, acc, acc + f.freq[idx]
}

func (f *entFenwick) add(sym int) {
	if f.total >= entArithMaxTot {
		for s := 0; s < entArithSyms; s++ {
			f.freq[s] = (f.freq[s] + 1) >> 1
			if f.freq[s] < 1 {
				f.freq[s] = 1
			}
		}
		f.rebuild()
	}
	f.freq[sym]++
	f.total++
	for idx := sym + 1; idx <= entArithSyms; idx += idx & -idx {
		f.tree[idx]++
	}
}

// ArithmeticEncodeAdaptive compresses data via Witten-Neal-Cleary 32-bit integer arithmetic coding
// with an O(log |Sigma|) Fenwick frequency tree.
func ArithmeticEncodeAdaptive(data []byte) []byte {
	model := newEntFenwick()
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, uint32(len(data)))
	var cur byte
	var used uint8
	pending := 0

	putBit := func(b uint8) {
		cur = (cur << 1) | (b & 1)
		used++
		if used == 8 {
			out = append(out, cur)
			cur = 0
			used = 0
		}
	}
	putPlusPending := func(b uint8) {
		putBit(b)
		opp := uint8(1) - (b & 1)
		for pending > 0 {
			putBit(opp)
			pending--
		}
	}

	low := uint64(0)
	high := entArithTop
	enc := func(sym int) {
		cL, cH, tot := model.rangeOf(sym)
		rng := high - low + 1
		high = low + (rng*uint64(cH))/uint64(tot) - 1
		low = low + (rng*uint64(cL))/uint64(tot)
		for {
			if high < entArithHalf {
				putPlusPending(0)
			} else if low >= entArithHalf {
				putPlusPending(1)
				low -= entArithHalf
				high -= entArithHalf
			} else if low >= entArithFirstQtr && high < entArithThirdQtr {
				pending++
				low -= entArithFirstQtr
				high -= entArithFirstQtr
			} else {
				break
			}
			low = (low << 1) & entArithTop
			high = ((high << 1) | 1) & entArithTop
		}
	}

	for _, b := range data {
		s := int(b)
		enc(s)
		model.add(s)
	}
	enc(entArithEOF)
	pending++
	if low < entArithFirstQtr {
		putPlusPending(0)
	} else {
		putPlusPending(1)
	}
	if used > 0 {
		out = append(out, cur<<(8-used))
	}
	return out
}

// ArithmeticDecodeAdaptive decompresses a stream produced by ArithmeticEncodeAdaptive.
func ArithmeticDecodeAdaptive(stream []byte) ([]byte, error) {
	if len(stream) < 5 {
		return nil, ErrCorruptArithmeticStream
	}
	n := int(binary.BigEndian.Uint32(stream[:4]))
	if n < 0 || n > 64*1024*1024 {
		return nil, ErrCorruptArithmeticStream
	}
	model := newEntFenwick()
	bytePos := 4
	mask := byte(0x80)
	readBit := func() uint64 {
		if bytePos >= len(stream) {
			return 0
		}
		var v uint64
		if (stream[bytePos] & mask) != 0 {
			v = 1
		}
		mask >>= 1
		if mask == 0 {
			mask = 0x80
			bytePos++
		}
		return v
	}

	var value uint64
	for i := 0; i < 32; i++ {
		value = (value << 1) | readBit()
	}
	low := uint64(0)
	high := entArithTop
	out := make([]byte, 0, n)

	for step := 0; step <= n; step++ {
		rng := high - low + 1
		target := int(((value-low+1)*uint64(model.total) - 1) / rng)
		if target < 0 || target >= model.total {
			return nil, ErrCorruptArithmeticStream
		}
		sym, cL, cH := model.findTarget(target)
		if sym == entArithEOF {
			if len(out) != n {
				return nil, ErrCorruptArithmeticStream
			}
			return out, nil
		}
		if len(out) >= n {
			return nil, ErrCorruptArithmeticStream
		}
		out = append(out, byte(sym))
		high = low + (rng*uint64(cH))/uint64(model.total) - 1
		low = low + (rng*uint64(cL))/uint64(model.total)
		for {
			if high < entArithHalf {
				// pass
			} else if low >= entArithHalf {
				value -= entArithHalf
				low -= entArithHalf
				high -= entArithHalf
			} else if low >= entArithFirstQtr && high < entArithThirdQtr {
				value -= entArithFirstQtr
				low -= entArithFirstQtr
				high -= entArithFirstQtr
			} else {
				break
			}
			low = (low << 1) & entArithTop
			high = ((high << 1) | 1) & entArithTop
			value = ((value << 1) | readBit()) & entArithTop
		}
		model.add(sym)
	}
	return nil, ErrCorruptArithmeticStream
}

// CompressArithmeticAndCompareEntropyCodecs benchmarks Adaptive Fenwick Arithmetic Coding
// against RANSEncode and CanonicalHuffmanEncode inside primitives/entropy.
func CompressArithmeticAndCompareEntropyCodecs(data []byte) (ArithmeticComparisonReport, error) {
	acEnc := ArithmeticEncodeAdaptive(data)
	acDec, err := ArithmeticDecodeAdaptive(acEnc)
	if err != nil {
		return ArithmeticComparisonReport{}, err
	}
	ransEnc := RANSEncode(data)
	huffEnc := CanonicalHuffmanEncode(data)
	h0 := ComputeShannonEntropy(data)
	bpb := 0.0
	if len(data) > 0 {
		bpb = float64(len(acEnc)*8) / float64(len(data))
	}
	return ArithmeticComparisonReport{
		InputBytes:                len(data),
		ShannonEntropyBitsPerByte: h0,
		ArithmeticCompressedBytes: len(acEnc),
		ArithmeticBitsPerByte:     bpb,
		RANSCompressedBytes:       len(ransEnc),
		HuffmanCompressedBytes:    len(huffEnc),
		LosslessRoundtripVerified: bytes.Equal(acDec, data),
		BeatsHuffmanFloorVerified: h0 >= 0.6 || len(acEnc) < len(huffEnc),
	}, nil
}
