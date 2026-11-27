// Package arithcode implements zero-dependency Rissanen-Langdon & Witten-Neal-Cleary
// exact 32-bit integer arithmetic coding with O(log |Sigma|) Fenwick-tree adaptive
// frequency tables, static empirical arithmetic coding, Jarek Duda 64-bit byte-aligned
// Range Asymmetric Numeral Systems (rANS), and Shannon source-coding rate verification.
package arithcode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

const (
	acTopValue  = (uint64(1) << 32) - 1 // 0xFFFFFFFF
	acFirstQtr  = (acTopValue / 4) + 1  // 0x40000000
	acHalf      = 2 * acFirstQtr        // 0x80000000
	acThirdQtr  = 3 * acFirstQtr        // 0xC0000000
	acEOFSymbol = 256
	acNumSyms   = 257
	acMaxTotal  = 1 << 14 // 16384 << acFirstQtr, preventing subinterval collapse
)

var (
	ErrCorruptArithmeticStream = errors.New("arithcode: corrupt or truncated arithmetic bitstream")
	ErrCorruptRANSStream       = errors.New("arithcode: corrupt or truncated rANS stream")
)

// CompressRequest configures arithmetic / rANS entropy compression and Shannon rate verification.
type CompressRequest struct {
	Payload       []byte `json:"payload,omitempty"`
	Text          string `json:"text,omitempty"` // convenience UTF-8 input if Payload is empty
	Mode          string `json:"mode,omitempty"` // "adaptive" (default), "static", or "rans"
}

// CompressResult reports compressed sizes, empirical Shannon entropy H0, bits-per-symbol rates,
// and formal lossless & information-theoretic verification flags.
type CompressResult struct {
	InputBytes                     int     `json:"input_bytes"`
	Mode                           string  `json:"mode"`
	ShannonEntropyBitsPerByte      float64 `json:"shannon_entropy_bits_per_byte"`
	TheoreticalMinBits             float64 `json:"theoretical_min_bits"`
	AdaptiveCompressedBytes        int     `json:"adaptive_compressed_bytes"`
	AdaptiveBitsPerByte            float64 `json:"adaptive_bits_per_byte"`
	StaticPayloadBits              int     `json:"static_payload_bits"`
	StaticPayloadBitsPerByte       float64 `json:"static_payload_bits_per_byte"`
	StaticTotalBytes               int     `json:"static_total_bytes"`
	RANSCompressedBytes            int     `json:"rans_compressed_bytes"`
	RANSBitsPerByte                float64 `json:"rans_bits_per_byte"`
	FenwickPrefixInvariantVerified bool    `json:"fenwick_prefix_invariant_verified"`
	LosslessRoundtripVerified      bool    `json:"lossless_roundtrip_verified"`
	ShannonBoundVerified           bool    `json:"shannon_bound_verified"`
	SubBitPerSymbolVerified        bool    `json:"sub_bit_per_symbol_verified"`
}

// fenwickModel maintains strictly positive symbol frequencies f[0..acNumSyms-1] in a 1-indexed Fenwick tree.
type fenwickModel struct {
	freq  [acNumSyms]int
	tree  [acNumSyms + 1]int
	total int
}

func newUniformFenwickModel() *fenwickModel {
	m := &fenwickModel{}
	for s := 0; s < acNumSyms; s++ {
		m.freq[s] = 1
	}
	m.rebuild()
	return m
}

func (m *fenwickModel) rebuild() {
	for i := range m.tree {
		m.tree[i] = 0
	}
	m.total = 0
	for s := 0; s < acNumSyms; s++ {
		f := m.freq[s]
		m.total += f
		idx := s + 1
		m.tree[idx] += f
		parent := idx + (idx & -idx)
		if parent <= acNumSyms {
			m.tree[parent] += m.tree[idx]
		}
	}
}

func (m *fenwickModel) prefixSum(count int) int {
	sum := 0
	for idx := count; idx > 0; idx -= idx & -idx {
		sum += m.tree[idx]
	}
	return sum
}

func (m *fenwickModel) symbolRange(sym int) (cumLow, cumHigh, total int) {
	cumLow = m.prefixSum(sym)
	cumHigh = cumLow + m.freq[sym]
	return cumLow, cumHigh, m.total
}

// findByTarget locates the unique symbol sym in [0, acNumSyms) with cumLow(sym) <= target < cumHigh(sym)
// in O(log acNumSyms) via binary lifting on the Fenwick tree.
func (m *fenwickModel) findByTarget(target int) (sym, cumLow, cumHigh int) {
	idx := 0
	acc := 0
	for bit := 256; bit > 0; bit >>= 1 {
		next := idx + bit
		if next <= acNumSyms && acc+m.tree[next] <= target {
			idx = next
			acc += m.tree[next]
		}
	}
	sym = idx
	if sym >= acNumSyms {
		sym = acNumSyms - 1
	}
	return sym, acc, acc + m.freq[sym]
}

func (m *fenwickModel) increment(sym int) {
	if m.total >= acMaxTotal {
		for s := 0; s < acNumSyms; s++ {
			m.freq[s] = (m.freq[s] + 1) >> 1
			if m.freq[s] < 1 {
				m.freq[s] = 1
			}
		}
		m.rebuild()
	}
	m.freq[sym]++
	m.total++
	for idx := sym + 1; idx <= acNumSyms; idx += idx & -idx {
		m.tree[idx]++
	}
}

func (m *fenwickModel) verifyInvariants() bool {
	acc := 0
	for s := 0; s < acNumSyms; s++ {
		if m.freq[s] < 1 {
			return false
		}
		cl, ch, tot := m.symbolRange(s)
		if cl != acc || ch != acc+m.freq[s] || tot != m.total {
			return false
		}
		foundSym, fL, fH := m.findByTarget(cl)
		if foundSym != s || fL != cl || fH != ch {
			return false
		}
		acc += m.freq[s]
	}
	return acc == m.total
}

type bitWriter struct {
	buf     []byte
	curByte byte
	used    uint8
	bitCnt  int
}

func (bw *bitWriter) writeBit(bit uint8) {
	bw.curByte = (bw.curByte << 1) | (bit & 1)
	bw.used++
	bw.bitCnt++
	if bw.used == 8 {
		bw.buf = append(bw.buf, bw.curByte)
		bw.curByte = 0
		bw.used = 0
	}
}

func (bw *bitWriter) writeBitPlusPending(bit uint8, pending *int) {
	bw.writeBit(bit)
	opp := uint8(1) - (bit & 1)
	for *pending > 0 {
		bw.writeBit(opp)
		(*pending)--
	}
}

func (bw *bitWriter) flush() []byte {
	if bw.used > 0 {
		bw.buf = append(bw.buf, bw.curByte<<(8-bw.used))
		bw.curByte = 0
		bw.used = 0
	}
	return bw.buf
}

type bitReader struct {
	data    []byte
	bytePos int
	bitMask byte
}

func newBitReader(data []byte) *bitReader {
	return &bitReader{data: data, bitMask: 0x80}
}

func (br *bitReader) readBit() uint64 {
	if br.bytePos >= len(br.data) {
		return 0
	}
	var b uint64
	if (br.data[br.bytePos] & br.bitMask) != 0 {
		b = 1
	}
	br.bitMask >>= 1
	if br.bitMask == 0 {
		br.bitMask = 0x80
		br.bytePos++
	}
	return b
}

// ComputeShannonEntropy computes empirical order-0 Shannon entropy H0(X) in bits per byte [0, 8].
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

// EncodeAdaptiveArithmetic compresses data in a single pass using Witten-Neal-Cleary 32-bit
// integer arithmetic coding backed by an adaptive Fenwick tree.
func EncodeAdaptiveArithmetic(data []byte) []byte {
	model := newUniformFenwickModel()
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	bw := &bitWriter{buf: append([]byte(nil), header[:]...)}

	low := uint64(0)
	high := acTopValue
	pending := 0

	encodeSym := func(sym int) {
		cLow, cHigh, total := model.symbolRange(sym)
		rng := high - low + 1
		high = low + (rng*uint64(cHigh))/uint64(total) - 1
		low = low + (rng*uint64(cLow))/uint64(total)

		for {
			if high < acHalf {
				bw.writeBitPlusPending(0, &pending)
			} else if low >= acHalf {
				bw.writeBitPlusPending(1, &pending)
				low -= acHalf
				high -= acHalf
			} else if low >= acFirstQtr && high < acThirdQtr {
				pending++
				low -= acFirstQtr
				high -= acFirstQtr
			} else {
				break
			}
			low = (low << 1) & acTopValue
			high = ((high << 1) | 1) & acTopValue
		}
	}

	for _, b := range data {
		sym := int(b)
		encodeSym(sym)
		model.increment(sym)
	}
	encodeSym(acEOFSymbol)

	pending++
	if low < acFirstQtr {
		bw.writeBitPlusPending(0, &pending)
	} else {
		bw.writeBitPlusPending(1, &pending)
	}
	return bw.flush()
}

// DecodeAdaptiveArithmetic decompresses a stream produced by EncodeAdaptiveArithmetic.
func DecodeAdaptiveArithmetic(stream []byte) ([]byte, error) {
	if len(stream) < 5 {
		return nil, ErrCorruptArithmeticStream
	}
	expectedLen := int(binary.BigEndian.Uint32(stream[:4]))
	if expectedLen < 0 || expectedLen > 64*1024*1024 {
		return nil, ErrCorruptArithmeticStream
	}
	model := newUniformFenwickModel()
	br := newBitReader(stream[4:])

	var value uint64
	for i := 0; i < 32; i++ {
		value = (value << 1) | br.readBit()
	}

	low := uint64(0)
	high := acTopValue
	out := make([]byte, 0, expectedLen)

	for step := 0; step <= expectedLen; step++ {
		rng := high - low + 1
		target := int(((value-low+1)*uint64(model.total) - 1) / rng)
		if target < 0 || target >= model.total {
			return nil, ErrCorruptArithmeticStream
		}
		sym, cLow, cHigh := model.findByTarget(target)
		if sym == acEOFSymbol {
			if len(out) != expectedLen {
				return nil, ErrCorruptArithmeticStream
			}
			return out, nil
		}
		if len(out) >= expectedLen {
			return nil, ErrCorruptArithmeticStream
		}
		out = append(out, byte(sym))

		high = low + (rng*uint64(cHigh))/uint64(model.total) - 1
		low = low + (rng*uint64(cLow))/uint64(model.total)

		for {
			if high < acHalf {
				// pass
			} else if low >= acHalf {
				value -= acHalf
				low -= acHalf
				high -= acHalf
			} else if low >= acFirstQtr && high < acThirdQtr {
				value -= acFirstQtr
				low -= acFirstQtr
				high -= acFirstQtr
			} else {
				break
			}
			low = (low << 1) & acTopValue
			high = ((high << 1) | 1) & acTopValue
			value = ((value << 1) | br.readBit()) & acTopValue
		}
		model.increment(sym)
	}
	return nil, ErrCorruptArithmeticStream
}

func buildStaticTable(data []byte) ([256]uint16, [257]int) {
	var raw [256]int
	for _, b := range data {
		raw[b]++
	}
	var scaled [256]uint16
	n := len(data)
	if n == 0 {
		var cum [257]int
		return scaled, cum
	}
	const budget = acMaxTotal - 1 // reserve 1 for EOF
	total := 0
	maxSym, maxCnt := 0, -1
	for s := 0; s < 256; s++ {
		if raw[s] > 0 {
			v := (raw[s] * budget) / n
			if v < 1 {
				v = 1
			}
			scaled[s] = uint16(v)
			total += v
			if raw[s] > maxCnt {
				maxCnt = raw[s]
				maxSym = s
			}
		}
	}
	diff := budget - total
	if diff > 0 {
		scaled[maxSym] += uint16(diff)
	} else if diff < 0 {
		need := -diff
		for need > 0 {
			for s := 0; s < 256 && need > 0; s++ {
				if scaled[s] > 1 {
					scaled[s]--
					need--
				}
			}
		}
	}
	var cum [257]int
	acc := 0
	for s := 0; s < 256; s++ {
		cum[s] = acc
		acc += int(scaled[s])
	}
	cum[256] = acc
	return scaled, cum
}

// EncodeStaticArithmetic encodes data with an explicit normalized empirical probability model,
// returning both the self-contained stream and the exact arithmetic payload bit count.
func EncodeStaticArithmetic(data []byte) ([]byte, int) {
	if len(data) == 0 {
		return []byte{0, 0, 0, 0}, 0
	}
	freqs, cum := buildStaticTable(data)
	totalFreq := cum[256] + 1 // +1 for EOF symbol 256

	// Compact header: 4-byte length + count of active symbols (uint16) + (byte, uint16 freq) pairs
	var hdr bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	hdr.Write(lenBuf[:])
	active := uint16(0)
	for s := 0; s < 256; s++ {
		if freqs[s] > 0 {
			active++
		}
	}
	_ = binary.Write(&hdr, binary.BigEndian, active)
	for s := 0; s < 256; s++ {
		if freqs[s] > 0 {
			hdr.WriteByte(byte(s))
			_ = binary.Write(&hdr, binary.BigEndian, freqs[s])
		}
	}

	bw := &bitWriter{}
	low := uint64(0)
	high := acTopValue
	pending := 0

	encRange := func(cLow, cHigh int) {
		rng := high - low + 1
		high = low + (rng*uint64(cHigh))/uint64(totalFreq) - 1
		low = low + (rng*uint64(cLow))/uint64(totalFreq)
		for {
			if high < acHalf {
				bw.writeBitPlusPending(0, &pending)
			} else if low >= acHalf {
				bw.writeBitPlusPending(1, &pending)
				low -= acHalf
				high -= acHalf
			} else if low >= acFirstQtr && high < acThirdQtr {
				pending++
				low -= acFirstQtr
				high -= acFirstQtr
			} else {
				break
			}
			low = (low << 1) & acTopValue
			high = ((high << 1) | 1) & acTopValue
		}
	}

	for _, b := range data {
		s := int(b)
		encRange(cum[s], cum[s+1])
	}
	encRange(cum[256], totalFreq)

	pending++
	if low < acFirstQtr {
		bw.writeBitPlusPending(0, &pending)
	} else {
		bw.writeBitPlusPending(1, &pending)
	}
	payloadBits := bw.bitCnt
	hdr.Write(bw.flush())
	return hdr.Bytes(), payloadBits
}

// DecodeStaticArithmetic decompresses a stream produced by EncodeStaticArithmetic.
func DecodeStaticArithmetic(stream []byte) ([]byte, error) {
	if len(stream) < 4 {
		return nil, ErrCorruptArithmeticStream
	}
	n := int(binary.BigEndian.Uint32(stream[:4]))
	if n == 0 {
		return []byte{}, nil
	}
	if len(stream) < 6 {
		return nil, ErrCorruptArithmeticStream
	}
	active := int(binary.BigEndian.Uint16(stream[4:6]))
	pos := 6
	if len(stream) < pos+3*active+1 {
		return nil, ErrCorruptArithmeticStream
	}
	var freqs [256]uint16
	for i := 0; i < active; i++ {
		sym := stream[pos]
		f := binary.BigEndian.Uint16(stream[pos+1 : pos+3])
		if f == 0 {
			return nil, ErrCorruptArithmeticStream
		}
		freqs[sym] = f
		pos += 3
	}
	var cum [258]int
	acc := 0
	for s := 0; s < 256; s++ {
		cum[s] = acc
		acc += int(freqs[s])
	}
	cum[256] = acc
	cum[257] = acc + 1 // EOF
	totalFreq := cum[257]

	br := newBitReader(stream[pos:])
	var value uint64
	for i := 0; i < 32; i++ {
		value = (value << 1) | br.readBit()
	}
	low := uint64(0)
	high := acTopValue
	out := make([]byte, 0, n)

	for step := 0; step <= n; step++ {
		rng := high - low + 1
		target := int(((value-low+1)*uint64(totalFreq) - 1) / rng)
		if target < 0 || target >= totalFreq {
			return nil, ErrCorruptArithmeticStream
		}
		// Binary search in cum[0..257]
		loS, hiS := 0, 256
		for loS < hiS {
			mid := (loS + hiS + 1) >> 1
			if cum[mid] <= target {
				loS = mid
			} else {
				hiS = mid - 1
			}
		}
		sym := loS
		if sym == 256 {
			if len(out) != n {
				return nil, ErrCorruptArithmeticStream
			}
			return out, nil
		}
		if len(out) >= n {
			return nil, ErrCorruptArithmeticStream
		}
		out = append(out, byte(sym))

		high = low + (rng*uint64(cum[sym+1]))/uint64(totalFreq) - 1
		low = low + (rng*uint64(cum[sym]))/uint64(totalFreq)

		for {
			if high < acHalf {
				// pass
			} else if low >= acHalf {
				value -= acHalf
				low -= acHalf
				high -= acHalf
			} else if low >= acFirstQtr && high < acThirdQtr {
				value -= acFirstQtr
				low -= acFirstQtr
				high -= acFirstQtr
			} else {
				break
			}
			low = (low << 1) & acTopValue
			high = ((high << 1) | 1) & acTopValue
			value = ((value << 1) | br.readBit()) & acTopValue
		}
	}
	return nil, ErrCorruptArithmeticStream
}

// EncodeRANS compresses data via Jarek Duda's 64-bit byte-renormalized Range Asymmetric Numeral Systems (M = 4096).
func EncodeRANS(data []byte) []byte {
	if len(data) == 0 {
		return []byte{0, 0, 0, 0}
	}
	const scaleBits = 12
	const scaleM = 1 << scaleBits
	const stateL = uint64(1) << 23

	var raw [256]int
	for _, b := range data {
		raw[b]++
	}
	var freqs [256]uint16
	tot := 0
	maxS, maxC := 0, -1
	for s := 0; s < 256; s++ {
		if raw[s] > 0 {
			v := (raw[s] * scaleM) / len(data)
			if v < 1 {
				v = 1
			}
			freqs[s] = uint16(v)
			tot += v
			if raw[s] > maxC {
				maxC = raw[s]
				maxS = s
			}
		}
	}
	diff := scaleM - tot
	if diff > 0 {
		freqs[maxS] += uint16(diff)
	} else if diff < 0 {
		need := -diff
		for need > 0 {
			for s := 0; s < 256 && need > 0; s++ {
				if freqs[s] > 1 {
					freqs[s]--
					need--
				}
			}
		}
	}
	var cum [256]uint16
	var acc uint16
	active := uint16(0)
	for s := 0; s < 256; s++ {
		cum[s] = acc
		acc += freqs[s]
		if freqs[s] > 0 {
			active++
		}
	}

	state := stateL
	var stack []byte
	for i := len(data) - 1; i >= 0; i-- {
		s := data[i]
		f := uint64(freqs[s])
		c := uint64(cum[s])
		maxState := ((stateL >> scaleBits) << 8) * f
		for state >= maxState {
			stack = append(stack, byte(state&0xFF))
			state >>= 8
		}
		state = ((state / f) << scaleBits) + (state % f) + c
	}

	var out bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	out.Write(lenBuf[:])
	_ = binary.Write(&out, binary.BigEndian, active)
	for s := 0; s < 256; s++ {
		if freqs[s] > 0 {
			out.WriteByte(byte(s))
			_ = binary.Write(&out, binary.BigEndian, freqs[s])
		}
	}
	_ = binary.Write(&out, binary.BigEndian, state)
	for i := len(stack) - 1; i >= 0; i-- {
		out.WriteByte(stack[i])
	}
	return out.Bytes()
}

// DecodeRANS decompresses a stream produced by EncodeRANS.
func DecodeRANS(stream []byte) ([]byte, error) {
	if len(stream) < 4 {
		return nil, ErrCorruptRANSStream
	}
	n := int(binary.BigEndian.Uint32(stream[:4]))
	if n == 0 {
		return []byte{}, nil
	}
	if len(stream) < 6 {
		return nil, ErrCorruptRANSStream
	}
	const scaleBits = 12
	const scaleM = 1 << scaleBits
	const stateL = uint64(1) << 23

	active := int(binary.BigEndian.Uint16(stream[4:6]))
	pos := 6
	if len(stream) < pos+3*active+8 {
		return nil, ErrCorruptRANSStream
	}
	var freqs [256]uint16
	sum := 0
	for i := 0; i < active; i++ {
		sym := stream[pos]
		f := binary.BigEndian.Uint16(stream[pos+1 : pos+3])
		freqs[sym] = f
		sum += int(f)
		pos += 3
	}
	if sum != scaleM {
		return nil, ErrCorruptRANSStream
	}
	var cum [256]uint16
	var slotToSym [scaleM]byte
	var acc uint16
	for s := 0; s < 256; s++ {
		cum[s] = acc
		for k := uint16(0); k < freqs[s]; k++ {
			slotToSym[acc+k] = byte(s)
		}
		acc += freqs[s]
	}

	state := binary.BigEndian.Uint64(stream[pos : pos+8])
	pos += 8
	out := make([]byte, n)
	mask := uint64(scaleM - 1)
	for i := 0; i < n; i++ {
		slot := state & mask
		sym := slotToSym[slot]
		out[i] = sym
		f := uint64(freqs[sym])
		c := uint64(cum[sym])
		state = f*(state>>scaleBits) + slot - c
		for state < stateL && pos < len(stream) {
			state = (state << 8) | uint64(stream[pos])
			pos++
		}
	}
	return out, nil
}

// Compress executes Adaptive Fenwick-Tree Arithmetic Coding, Static Empirical Arithmetic Coding,
// and 64-bit rANS on req, verifying lossless roundtrips, Fenwick invariants, and Shannon rate bounds.
func Compress(req CompressRequest) (CompressResult, error) {
	data := req.Payload
	if len(data) == 0 && req.Text != "" {
		data = []byte(req.Text)
	}
	if len(data) == 0 {
		return CompressResult{}, fmt.Errorf("arithcode: non-empty payload or text is required")
	}
	mode := req.Mode
	if mode == "" {
		mode = "adaptive"
	}
	if mode != "adaptive" && mode != "static" && mode != "rans" {
		return CompressResult{}, fmt.Errorf("arithcode: unsupported mode %q", mode)
	}

	// Verify Fenwick tree prefix/search invariants after updating on input stream
	probe := newUniformFenwickModel()
	for i := 0; i < len(data) && i < 256; i++ {
		probe.increment(int(data[i]))
	}
	fenwickOK := probe.verifyInvariants()

	adapStream := EncodeAdaptiveArithmetic(data)
	adapDec, err1 := DecodeAdaptiveArithmetic(adapStream)

	statStream, statPayloadBits := EncodeStaticArithmetic(data)
	statDec, err2 := DecodeStaticArithmetic(statStream)

	ransStream := EncodeRANS(data)
	ransDec, err3 := DecodeRANS(ransStream)

	roundtripOK := err1 == nil && err2 == nil && err3 == nil &&
		bytes.Equal(adapDec, data) && bytes.Equal(statDec, data) && bytes.Equal(ransDec, data)

	h0 := ComputeShannonEntropy(data)
	n := float64(len(data))
	theoMin := n * h0
	statBitsPerByte := float64(statPayloadBits) / n

	// Shannon's source coding theorem: static payload bits stay within theoretical entropy + quantization slack
	shannonOK := float64(statPayloadBits)+1e-9 >= theoMin-2.0 &&
		float64(statPayloadBits) <= theoMin+0.03*n+36.0

	// Sub-1-bit-per-symbol check: if H0 < 0.6 bits/byte and N >= 128, arithmetic payload achieves < 1.0 bit/byte!
	subBitOK := true
	if h0 < 0.6 && len(data) >= 128 {
		subBitOK = statBitsPerByte < 1.0
	}

	return CompressResult{
		InputBytes:                     len(data),
		Mode:                           mode,
		ShannonEntropyBitsPerByte:      h0,
		TheoreticalMinBits:             theoMin,
		AdaptiveCompressedBytes:        len(adapStream),
		AdaptiveBitsPerByte:            float64(len(adapStream)*8) / n,
		StaticPayloadBits:              statPayloadBits,
		StaticPayloadBitsPerByte:       statBitsPerByte,
		StaticTotalBytes:               len(statStream),
		RANSCompressedBytes:            len(ransStream),
		RANSBitsPerByte:                float64(len(ransStream)*8) / n,
		FenwickPrefixInvariantVerified: fenwickOK,
		LosslessRoundtripVerified:      roundtripOK,
		ShannonBoundVerified:           shannonOK,
		SubBitPerSymbolVerified:        subBitOK,
	}, nil
}

// BuildSkewedSourceArithmeticBenchmark constructs a 2048-byte strongly skewed telemetry source
// (~94% 'A', ~4% 'B', ~1.5% 'C', ~0.5% 'D', H0 ~ 0.39 bits/byte) demonstrating sub-1-bit-per-byte
// compression unattainable by symbol-by-symbol prefix codes.
func BuildSkewedSourceArithmeticBenchmark() CompressRequest {
	buf := make([]byte, 2048)
	for i := range buf {
		r := (i*73 + 19) % 200
		switch {
		case r < 188:
			buf[i] = 'A'
		case r < 196:
			buf[i] = 'B'
		case r < 199:
			buf[i] = 'C'
		default:
			buf[i] = 'D'
		}
	}
	return CompressRequest{
		Payload: buf,
		Mode:    "adaptive",
	}
}
