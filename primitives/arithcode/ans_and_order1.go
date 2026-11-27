package arithcode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
)

// Version identifies the standalone release version of primitives/arithcode.
const Version = "v0.2.0"

const (
	ransMagicSingle      = "RNS1"
	ransMagicInterleaved = "RNS4"
	tansMagic            = "TANS"
	order1Magic          = "AC01"

	rans32StateL = uint32(1) << 16 // 32-bit rANS lower bound [2^16, 2^24) with 8-bit renormalization
	rans64StateL = uint64(1) << 31 // 64-bit rANS lower bound [2^31, 2^47) with 16-bit renormalization

	order1Alphabet = 256
	order1IncStep  = 16
	order1MaxTotal = 8192
)

var (
	// ErrInvalidANSScaleBits indicates scaleBits outside [8, 16] or 2^scaleBits smaller than active symbol count.
	ErrInvalidANSScaleBits = errors.New("arithcode: ANS scaleBits must be in [8, 16] and 2^scaleBits >= active symbols")
	// ErrEmptyANSDistribution indicates an all-zero frequency slice passed to BuildNormalizedANSTable.
	ErrEmptyANSDistribution = errors.New("arithcode: cannot normalize empty or all-zero symbol count distribution")
	// ErrCorruptTANSStream indicates a malformed or truncated Tabled ANS (FSE) stream.
	ErrCorruptTANSStream = errors.New("arithcode: corrupt or truncated tANS / FSE stream")
	// ErrCorruptOrder1Stream indicates a malformed or truncated adaptive order-1 arithmetic stream.
	ErrCorruptOrder1Stream = errors.New("arithcode: corrupt or truncated adaptive order-1 arithmetic stream")
)

// NormalizedANSTable holds an exact power-of-two normalized frequency distribution (sum_s Freqs[s] == 2^ScaleBits)
// where every active symbol (counts[s] > 0) receives Freqs[s] >= 1 and KL divergence D_KL(P || F/2^B) is minimized.
type NormalizedANSTable struct {
	ScaleBits              uint
	TableSize              uint32
	AlphabetSize           int
	ActiveSymbols          int
	Freqs                  []uint32
	Cum                    []uint32
	SlotToSym              []byte
	KLDivergenceBitsPerSym float64
}

// CountByteFrequencies counts raw 256-symbol byte occurrences in data.
func CountByteFrequencies(data []byte) []uint32 {
	counts := make([]uint32, 256)
	for _, b := range data {
		counts[b]++
	}
	return counts
}

// BuildNormalizedANSTable normalizes raw symbol counts into an exact sum(F_s) == 2^scaleBits table
// guaranteeing F_s >= 1 for every symbol with counts[s] > 0 and F_s == 0 otherwise, using exact
// separable concave log-likelihood marginal allocation to minimize Shannon entropy quantization loss.
func BuildNormalizedANSTable(counts []uint32, scaleBits uint) (*NormalizedANSTable, error) {
	if len(counts) == 0 || len(counts) > 256 {
		return nil, fmt.Errorf("%w: alphabet size %d must be in [1, 256]", ErrEmptyANSDistribution, len(counts))
	}
	if scaleBits < 8 || scaleBits > 16 {
		return nil, ErrInvalidANSScaleBits
	}
	tableSize := uint32(1) << scaleBits

	var totalRaw uint64
	active := 0
	for _, c := range counts {
		if c > 0 {
			active++
			totalRaw += uint64(c)
		}
	}
	if active == 0 || totalRaw == 0 {
		return nil, ErrEmptyANSDistribution
	}
	if uint32(active) > tableSize {
		return nil, ErrInvalidANSScaleBits
	}

	alpha := len(counts)
	freqs := make([]uint32, alpha)
	activeSyms := make([]int, 0, active)

	if active == 1 {
		for s, c := range counts {
			if c > 0 {
				freqs[s] = tableSize
				break
			}
		}
	} else {
		var assigned uint64
		invTotal := float64(tableSize) / float64(totalRaw)
		for s, c := range counts {
			if c > 0 {
				activeSyms = append(activeSyms, s)
				q := uint32(math.Floor(float64(c) * invTotal))
				if q < 1 {
					q = 1
				}
				freqs[s] = q
				assigned += uint64(q)
			}
		}

		// Globally optimal discrete concave adjustment maximizing sum_s counts[s] * ln(freqs[s]).
		for assigned < uint64(tableSize) {
			bestSym := -1
			bestGain := -1.0
			for _, s := range activeSyms {
				f := float64(freqs[s])
				gain := float64(counts[s]) * math.Log1p(1.0/f)
				if gain > bestGain || (gain == bestGain && (bestSym < 0 || counts[s] > counts[bestSym])) {
					bestGain = gain
					bestSym = s
				}
			}
			freqs[bestSym]++
			assigned++
		}
		for assigned > uint64(tableSize) {
			bestSym := -1
			bestLoss := math.Inf(1)
			for _, s := range activeSyms {
				if freqs[s] <= 1 {
					continue
				}
				f := float64(freqs[s])
				loss := float64(counts[s]) * math.Log(f/(f-1.0))
				if loss < bestLoss || (loss == bestLoss && (bestSym < 0 || counts[s] < counts[bestSym])) {
					bestLoss = loss
					bestSym = s
				}
			}
			freqs[bestSym]--
			assigned--
		}
	}

	cum := make([]uint32, alpha+1)
	slotToSym := make([]byte, tableSize)
	var acc uint32
	var kl float64
	fTotalRaw := float64(totalRaw)
	fTable := float64(tableSize)
	for s := 0; s < alpha; s++ {
		cum[s] = acc
		fs := freqs[s]
		if fs > 0 {
			for k := uint32(0); k < fs; k++ {
				slotToSym[acc+k] = byte(s)
			}
			p := float64(counts[s]) / fTotalRaw
			q := float64(fs) / fTable
			kl += p * math.Log2(p/q)
		}
		acc += fs
	}
	cum[alpha] = acc

	return &NormalizedANSTable{
		ScaleBits:              scaleBits,
		TableSize:              tableSize,
		AlphabetSize:           alpha,
		ActiveSymbols:          active,
		Freqs:                  freqs,
		Cum:                    cum,
		SlotToSym:              slotToSym,
		KLDivergenceBitsPerSym: kl,
	}, nil
}

func appendNormalizedTableHeader(dst []byte, tbl *NormalizedANSTable) []byte {
	dst = append(dst, byte(tbl.ScaleBits))
	dst = binary.AppendUvarint(dst, uint64(tbl.ActiveSymbols))
	for s := 0; s < tbl.AlphabetSize; s++ {
		if tbl.Freqs[s] > 0 {
			dst = append(dst, byte(s))
			dst = binary.AppendUvarint(dst, uint64(tbl.Freqs[s]))
		}
	}
	return dst
}

func readNormalizedTableHeader(src []byte, errSentinel error) (*NormalizedANSTable, int, error) {
	if len(src) < 2 {
		return nil, 0, errSentinel
	}
	scaleBits := uint(src[0])
	if scaleBits < 8 || scaleBits > 16 {
		return nil, 0, errSentinel
	}
	tableSize := uint32(1) << scaleBits
	pos := 1
	activeU, n := binary.Uvarint(src[pos:])
	if n <= 0 || activeU == 0 || activeU > 256 || uint32(activeU) > tableSize {
		return nil, 0, errSentinel
	}
	pos += n
	active := int(activeU)

	freqs := make([]uint32, 256)
	var sum uint64
	lastSym := -1
	for i := 0; i < active; i++ {
		if pos >= len(src) {
			return nil, 0, errSentinel
		}
		sym := int(src[pos])
		pos++
		if sym <= lastSym {
			return nil, 0, errSentinel
		}
		lastSym = sym
		fv, fn := binary.Uvarint(src[pos:])
		if fn <= 0 || fv == 0 || fv > uint64(tableSize) {
			return nil, 0, errSentinel
		}
		pos += fn
		freqs[sym] = uint32(fv)
		sum += fv
	}
	if sum != uint64(tableSize) {
		return nil, 0, errSentinel
	}

	cum := make([]uint32, 257)
	slotToSym := make([]byte, tableSize)
	var acc uint32
	for s := 0; s < 256; s++ {
		cum[s] = acc
		fs := freqs[s]
		for k := uint32(0); k < fs; k++ {
			slotToSym[acc+k] = byte(s)
		}
		acc += fs
	}
	cum[256] = acc

	return &NormalizedANSTable{
		ScaleBits:     scaleBits,
		TableSize:     tableSize,
		AlphabetSize:  256,
		ActiveSymbols: active,
		Freqs:         freqs,
		Cum:           cum,
		SlotToSym:     slotToSym,
	}, pos, nil
}

// RANSCodec implements Jarek Duda's Range Asymmetric Numeral Systems in both 32-bit
// (byte-renormalized) and 64-bit (16-bit word-renormalized) state configurations.
type RANSCodec struct {
	ScaleBits uint
	WordBits  int // 32 or 64
}

// NewRANSCodec constructs a validated 32-bit or 64-bit rANS codec with 2^scaleBits precision.
func NewRANSCodec(scaleBits uint, wordBits int) (*RANSCodec, error) {
	if scaleBits == 0 {
		scaleBits = 12
	}
	if scaleBits < 8 || scaleBits > 16 {
		return nil, ErrInvalidANSScaleBits
	}
	if wordBits == 0 {
		wordBits = 64
	}
	if wordBits != 32 && wordBits != 64 {
		return nil, fmt.Errorf("arithcode: RANSCodec WordBits must be 32 or 64, got %d", wordBits)
	}
	return &RANSCodec{ScaleBits: scaleBits, WordBits: wordBits}, nil
}

// Encode compresses arbitrary binary data into a self-contained rANS stream.
func (c *RANSCodec) Encode(data []byte) ([]byte, error) {
	scaleBits := c.ScaleBits
	if scaleBits == 0 {
		scaleBits = 12
	}
	wordBits := c.WordBits
	if wordBits == 0 {
		wordBits = 64
	}
	if scaleBits < 8 || scaleBits > 16 || (wordBits != 32 && wordBits != 64) {
		return nil, ErrInvalidANSScaleBits
	}

	out := make([]byte, 0, 32+len(data)/2)
	out = append(out, ransMagicSingle...)
	out = append(out, byte(wordBits))
	out = binary.AppendUvarint(out, uint64(len(data)))
	if len(data) == 0 {
		return out, nil
	}

	tbl, err := BuildNormalizedANSTable(CountByteFrequencies(data), scaleBits)
	if err != nil {
		return nil, err
	}
	out = appendNormalizedTableHeader(out, tbl)
	payload, err := c.EncodePayloadWithTable(data, tbl)
	if err != nil {
		return nil, err
	}
	out = append(out, payload...)
	return out, nil
}

// EncodePayloadWithTable encodes data using a precomputed NormalizedANSTable without emitting the frequency header.
func (c *RANSCodec) EncodePayloadWithTable(data []byte, tbl *NormalizedANSTable) ([]byte, error) {
	if tbl == nil || len(tbl.Freqs) < 256 {
		return nil, ErrEmptyANSDistribution
	}
	wordBits := c.WordBits
	if wordBits == 0 {
		wordBits = 64
	}
	sb := tbl.ScaleBits

	if wordBits == 32 {
		state := rans32StateL
		stack := make([]byte, 0, len(data))
		baseShift := rans32StateL >> sb
		for i := len(data) - 1; i >= 0; i-- {
			s := data[i]
			f := tbl.Freqs[s]
			if f == 0 {
				return nil, ErrCorruptRANSStream
			}
			maxState := (baseShift << 8) * f
			for state >= maxState {
				stack = append(stack, byte(state))
				state >>= 8
			}
			state = ((state / f) << sb) + (state % f) + tbl.Cum[s]
		}
		res := make([]byte, 4+len(stack))
		binary.BigEndian.PutUint32(res[:4], state)
		for i := 0; i < len(stack); i++ {
			res[4+i] = stack[len(stack)-1-i]
		}
		return res, nil
	}

	// 64-bit state with 16-bit word renormalization (at most 1 uint16 emitted per symbol since sb <= 16).
	state := rans64StateL
	words := make([]uint16, 0, len(data)/2+4)
	baseShift := (rans64StateL >> sb) << 16
	for i := len(data) - 1; i >= 0; i-- {
		s := data[i]
		f := uint64(tbl.Freqs[s])
		if f == 0 {
			return nil, ErrCorruptRANSStream
		}
		if state >= baseShift*f {
			words = append(words, uint16(state))
			state >>= 16
		}
		state = ((state / f) << sb) + (state % f) + uint64(tbl.Cum[s])
	}
	res := make([]byte, 8+2*len(words))
	binary.BigEndian.PutUint64(res[:8], state)
	wp := 8
	for i := len(words) - 1; i >= 0; i-- {
		binary.LittleEndian.PutUint16(res[wp:wp+2], words[i])
		wp += 2
	}
	return res, nil
}

// Decode decompresses a self-contained stream produced by RANSCodec.Encode.
func (c *RANSCodec) Decode(stream []byte) ([]byte, error) {
	if len(stream) < 6 || string(stream[:4]) != ransMagicSingle {
		return nil, ErrCorruptRANSStream
	}
	wordBits := int(stream[4])
	if wordBits != 32 && wordBits != 64 {
		return nil, ErrCorruptRANSStream
	}
	origLenU, n := binary.Uvarint(stream[5:])
	if n <= 0 || origLenU > 256*1024*1024 {
		return nil, ErrCorruptRANSStream
	}
	if origLenU == 0 {
		if 5+n != len(stream) {
			return nil, ErrCorruptRANSStream
		}
		return []byte{}, nil
	}
	pos := 5 + n
	tbl, hdrRead, err := readNormalizedTableHeader(stream[pos:], ErrCorruptRANSStream)
	if err != nil {
		return nil, err
	}
	pos += hdrRead
	decCodec := RANSCodec{ScaleBits: tbl.ScaleBits, WordBits: wordBits}
	return decCodec.DecodePayloadWithTable(stream[pos:], int(origLenU), tbl)
}

// DecodePayloadWithTable decodes a raw rANS payload of length origLen using a known NormalizedANSTable
// with zero divisions in the hot decode loop.
func (c *RANSCodec) DecodePayloadWithTable(payload []byte, origLen int, tbl *NormalizedANSTable) ([]byte, error) {
	if origLen < 0 || tbl == nil {
		return nil, ErrCorruptRANSStream
	}
	if origLen == 0 {
		return []byte{}, nil
	}
	wordBits := c.WordBits
	if wordBits == 0 {
		wordBits = 64
	}
	sb := tbl.ScaleBits

	if wordBits == 32 {
		if len(payload) < 4 {
			return nil, ErrCorruptRANSStream
		}
		state := binary.BigEndian.Uint32(payload[:4])
		pos := 4
		mask := tbl.TableSize - 1
		out := make([]byte, origLen)
		for i := 0; i < origLen; i++ {
			slot := state & mask
			sym := tbl.SlotToSym[slot]
			out[i] = sym
			state = tbl.Freqs[sym]*(state>>sb) + slot - tbl.Cum[sym]
			for state < rans32StateL {
				if pos >= len(payload) {
					return nil, ErrCorruptRANSStream
				}
				state = (state << 8) | uint32(payload[pos])
				pos++
			}
		}
		if state != rans32StateL || pos != len(payload) {
			return nil, ErrCorruptRANSStream
		}
		return out, nil
	}

	if len(payload) < 8 || ((len(payload)-8)&1) != 0 {
		return nil, ErrCorruptRANSStream
	}
	state := binary.BigEndian.Uint64(payload[:8])
	pos := 8
	mask := uint64(tbl.TableSize - 1)
	out := make([]byte, origLen)
	for i := 0; i < origLen; i++ {
		slot := state & mask
		sym := tbl.SlotToSym[slot]
		out[i] = sym
		state = uint64(tbl.Freqs[sym])*(state>>sb) + slot - uint64(tbl.Cum[sym])
		if state < rans64StateL {
			if pos+2 > len(payload) {
				return nil, ErrCorruptRANSStream
			}
			state = (state << 16) | uint64(binary.LittleEndian.Uint16(payload[pos:pos+2]))
			pos += 2
		}
	}
	if state != rans64StateL || pos != len(payload) {
		return nil, ErrCorruptRANSStream
	}
	return out, nil
}

// InterleavedRANSEncode compresses data using 4-way interleaved 64-bit rANS states (Giesen/Duda)
// normalized to 2^scaleBits, exposing 4x instruction-level parallelism in decoding.
func InterleavedRANSEncode(data []byte, scaleBits uint) ([]byte, error) {
	if scaleBits == 0 {
		scaleBits = 12
	}
	if scaleBits < 8 || scaleBits > 16 {
		return nil, ErrInvalidANSScaleBits
	}

	out := make([]byte, 0, 64+len(data)/2)
	out = append(out, ransMagicInterleaved...)
	out = binary.AppendUvarint(out, uint64(len(data)))
	if len(data) == 0 {
		return out, nil
	}

	tbl, err := BuildNormalizedANSTable(CountByteFrequencies(data), scaleBits)
	if err != nil {
		return nil, err
	}
	out = appendNormalizedTableHeader(out, tbl)

	states := [4]uint64{rans64StateL, rans64StateL, rans64StateL, rans64StateL}
	words := make([]uint16, 0, len(data)/2+8)
	baseShift := (rans64StateL >> scaleBits) << 16

	for i := len(data) - 1; i >= 0; i-- {
		lane := i & 3
		sym := data[i]
		f := uint64(tbl.Freqs[sym])
		st := states[lane]
		if st >= baseShift*f {
			words = append(words, uint16(st))
			st >>= 16
		}
		states[lane] = ((st / f) << scaleBits) + (st % f) + uint64(tbl.Cum[sym])
	}

	var stBuf [32]byte
	for lane := 0; lane < 4; lane++ {
		binary.BigEndian.PutUint64(stBuf[lane*8:(lane+1)*8], states[lane])
	}
	out = append(out, stBuf[:]...)

	wordStart := len(out)
	out = append(out, make([]byte, 2*len(words))...)
	wp := wordStart
	for i := len(words) - 1; i >= 0; i-- {
		binary.LittleEndian.PutUint16(out[wp:wp+2], words[i])
		wp += 2
	}
	return out, nil
}

// InterleavedRANSDecode decompresses a 4-way interleaved 64-bit rANS stream produced by InterleavedRANSEncode
// with 4 independent parallel state transitions per loop iteration and zero divisions.
func InterleavedRANSDecode(stream []byte) ([]byte, error) {
	if len(stream) < 5 || string(stream[:4]) != ransMagicInterleaved {
		return nil, ErrCorruptRANSStream
	}
	origLenU, n := binary.Uvarint(stream[4:])
	if n <= 0 || origLenU > 256*1024*1024 {
		return nil, ErrCorruptRANSStream
	}
	if origLenU == 0 {
		if 4+n != len(stream) {
			return nil, ErrCorruptRANSStream
		}
		return []byte{}, nil
	}
	pos := 4 + n
	tbl, hdrRead, err := readNormalizedTableHeader(stream[pos:], ErrCorruptRANSStream)
	if err != nil {
		return nil, err
	}
	pos += hdrRead
	if len(stream) < pos+32 || ((len(stream)-(pos+32))&1) != 0 {
		return nil, ErrCorruptRANSStream
	}

	s0 := binary.BigEndian.Uint64(stream[pos : pos+8])
	s1 := binary.BigEndian.Uint64(stream[pos+8 : pos+16])
	s2 := binary.BigEndian.Uint64(stream[pos+16 : pos+24])
	s3 := binary.BigEndian.Uint64(stream[pos+24 : pos+32])
	pos += 32

	origLen := int(origLenU)
	out := make([]byte, origLen)
	sb := tbl.ScaleBits
	mask := uint64(tbl.TableSize - 1)
	slotToSym := tbl.SlotToSym
	freqs := tbl.Freqs
	cum := tbl.Cum

	i := 0
	limit4 := origLen &^ 3
	for ; i < limit4; i += 4 {
		sl0 := s0 & mask
		sl1 := s1 & mask
		sl2 := s2 & mask
		sl3 := s3 & mask

		sym0 := slotToSym[sl0]
		sym1 := slotToSym[sl1]
		sym2 := slotToSym[sl2]
		sym3 := slotToSym[sl3]

		out[i] = sym0
		out[i+1] = sym1
		out[i+2] = sym2
		out[i+3] = sym3

		s0 = uint64(freqs[sym0])*(s0>>sb) + sl0 - uint64(cum[sym0])
		s1 = uint64(freqs[sym1])*(s1>>sb) + sl1 - uint64(cum[sym1])
		s2 = uint64(freqs[sym2])*(s2>>sb) + sl2 - uint64(cum[sym2])
		s3 = uint64(freqs[sym3])*(s3>>sb) + sl3 - uint64(cum[sym3])

		if s0 < rans64StateL {
			if pos+2 > len(stream) {
				return nil, ErrCorruptRANSStream
			}
			s0 = (s0 << 16) | uint64(binary.LittleEndian.Uint16(stream[pos:pos+2]))
			pos += 2
		}
		if s1 < rans64StateL {
			if pos+2 > len(stream) {
				return nil, ErrCorruptRANSStream
			}
			s1 = (s1 << 16) | uint64(binary.LittleEndian.Uint16(stream[pos:pos+2]))
			pos += 2
		}
		if s2 < rans64StateL {
			if pos+2 > len(stream) {
				return nil, ErrCorruptRANSStream
			}
			s2 = (s2 << 16) | uint64(binary.LittleEndian.Uint16(stream[pos:pos+2]))
			pos += 2
		}
		if s3 < rans64StateL {
			if pos+2 > len(stream) {
				return nil, ErrCorruptRANSStream
			}
			s3 = (s3 << 16) | uint64(binary.LittleEndian.Uint16(stream[pos:pos+2]))
			pos += 2
		}
	}

	tailStates := [4]uint64{s0, s1, s2, s3}
	for ; i < origLen; i++ {
		lane := i & 3
		st := tailStates[lane]
		sl := st & mask
		sym := slotToSym[sl]
		out[i] = sym
		st = uint64(freqs[sym])*(st>>sb) + sl - uint64(cum[sym])
		if st < rans64StateL {
			if pos+2 > len(stream) {
				return nil, ErrCorruptRANSStream
			}
			st = (st << 16) | uint64(binary.LittleEndian.Uint16(stream[pos:pos+2]))
			pos += 2
		}
		tailStates[lane] = st
	}

	if pos != len(stream) ||
		tailStates[0] != rans64StateL || tailStates[1] != rans64StateL ||
		tailStates[2] != rans64StateL || tailStates[3] != rans64StateL {
		return nil, ErrCorruptRANSStream
	}
	return out, nil
}

// ============================================================================
// Tabled ANS (tANS / Finite State Entropy) — Zero-Division State Automaton
// ============================================================================

type tansDecodeEntry struct {
	nextBase uint16
	sym      byte
	nbBits   uint8
}

type tansSymEncodeInfo struct {
	freq   uint32
	base   uint32
	kMax   uint8
	thresh uint32
}

// TANSTables stores precomputed division-free state transition tables for Tabled ANS (Finite State Entropy).
type TANSTables struct {
	ScaleBits uint
	TableSize uint32
	decTable  []tansDecodeEntry
	encSym    [256]tansSymEncodeInfo
	encStates []uint16
}

// BuildTANSTables precomputes exact bijective tANS / FSE encode and decode state transition tables
// from a NormalizedANSTable.
func BuildTANSTables(norm *NormalizedANSTable) (*TANSTables, error) {
	if norm == nil || norm.ScaleBits < 8 || norm.ScaleBits > 15 {
		return nil, ErrInvalidANSScaleBits
	}
	sb := norm.ScaleBits
	L := norm.TableSize
	mask := L - 1

	// Bijective odd prime-like step across [0, L-1] (gcd(step, 2^sb) == 1 since step is odd).
	step := (L >> 1) + (L >> 3) + 3
	spread := make([]byte, L)
	pos := uint32(0)
	for s := 0; s < 256; s++ {
		fs := norm.Freqs[s]
		for k := uint32(0); k < fs; k++ {
			spread[pos] = byte(s)
			pos = (pos + step) & mask
		}
	}

	t := &TANSTables{
		ScaleBits: sb,
		TableSize: L,
		decTable:  make([]tansDecodeEntry, L),
		encStates: make([]uint16, L),
	}

	var nextSymState [256]uint32
	for s := 0; s < 256; s++ {
		fs := norm.Freqs[s]
		nextSymState[s] = fs
		if fs > 0 {
			kMax := uint8(sb - uint(bits.Len32(fs)-1))
			t.encSym[s] = tansSymEncodeInfo{
				freq:   fs,
				base:   norm.Cum[s],
				kMax:   kMax,
				thresh: fs << kMax,
			}
		}
	}

	for x := uint32(0); x < L; x++ {
		sym := spread[x]
		y := nextSymState[sym]
		nextSymState[sym] = y + 1

		k := uint8(sb - uint(bits.Len32(y)-1))
		nextBase := uint16((y << k) - L)
		t.decTable[x] = tansDecodeEntry{
			nextBase: nextBase,
			sym:      sym,
			nbBits:   k,
		}
		t.encStates[t.encSym[sym].base+(y-t.encSym[sym].freq)] = uint16(x)
	}

	return t, nil
}

// TANSCodec implements Jarek Duda's Tabled Asymmetric Numeral Systems (Finite State Entropy)
// with zero integer divisions in both encode and decode inner loops.
type TANSCodec struct {
	ScaleBits uint
}

// NewTANSCodec creates a Tabled ANS (FSE) codec with 2^scaleBits state table size (scaleBits in [8, 15]).
func NewTANSCodec(scaleBits uint) (*TANSCodec, error) {
	if scaleBits == 0 {
		scaleBits = 11
	}
	if scaleBits < 8 || scaleBits > 15 {
		return nil, ErrInvalidANSScaleBits
	}
	return &TANSCodec{ScaleBits: scaleBits}, nil
}

// Encode compresses data into a self-contained tANS / FSE stream.
func (c *TANSCodec) Encode(data []byte) ([]byte, error) {
	sb := c.ScaleBits
	if sb == 0 {
		sb = 11
	}
	if sb < 8 || sb > 15 {
		return nil, ErrInvalidANSScaleBits
	}

	out := make([]byte, 0, 32+len(data)/2)
	out = append(out, tansMagic...)
	out = binary.AppendUvarint(out, uint64(len(data)))
	if len(data) == 0 {
		return out, nil
	}

	norm, err := BuildNormalizedANSTable(CountByteFrequencies(data), sb)
	if err != nil {
		return nil, err
	}
	tables, err := BuildTANSTables(norm)
	if err != nil {
		return nil, err
	}
	out = appendNormalizedTableHeader(out, norm)

	L := tables.TableSize
	stateX := L // initial state X in [L, 2L-1]
	bitBuf := make([]byte, 0, len(data)/2+8)
	var acc uint64
	var accBits uint
	var totalBits uint64

	for i := len(data) - 1; i >= 0; i-- {
		info := tables.encSym[data[i]]
		k := info.kMax
		if stateX < info.thresh {
			k--
		}
		if k > 0 {
			lowMask := (uint32(1) << k) - 1
			acc |= uint64(stateX&lowMask) << accBits
			accBits += uint(k)
			totalBits += uint64(k)
			for accBits >= 8 {
				bitBuf = append(bitBuf, byte(acc))
				acc >>= 8
				accBits -= 8
			}
		}
		y := stateX >> k
		stateX = L + uint32(tables.encStates[info.base+(y-info.freq)])
	}
	if accBits > 0 {
		bitBuf = append(bitBuf, byte(acc))
	}

	out = binary.AppendUvarint(out, uint64(stateX-L))
	out = binary.AppendUvarint(out, totalBits)
	out = append(out, bitBuf...)
	return out, nil
}

// Decode decompresses a tANS / FSE stream produced by TANSCodec.Encode with zero divisions in the hot loop.
func (c *TANSCodec) Decode(stream []byte) ([]byte, error) {
	if len(stream) < 5 || string(stream[:4]) != tansMagic {
		return nil, ErrCorruptTANSStream
	}
	origLenU, n := binary.Uvarint(stream[4:])
	if n <= 0 || origLenU > 256*1024*1024 {
		return nil, ErrCorruptTANSStream
	}
	if origLenU == 0 {
		if 4+n != len(stream) {
			return nil, ErrCorruptTANSStream
		}
		return []byte{}, nil
	}
	pos := 4 + n
	norm, hdrRead, err := readNormalizedTableHeader(stream[pos:], ErrCorruptTANSStream)
	if err != nil || norm.ScaleBits > 15 {
		return nil, ErrCorruptTANSStream
	}
	pos += hdrRead

	tables, err := BuildTANSTables(norm)
	if err != nil {
		return nil, ErrCorruptTANSStream
	}

	initOffU, n1 := binary.Uvarint(stream[pos:])
	if n1 <= 0 || initOffU >= uint64(tables.TableSize) {
		return nil, ErrCorruptTANSStream
	}
	pos += n1
	totalBits, n2 := binary.Uvarint(stream[pos:])
	if n2 <= 0 {
		return nil, ErrCorruptTANSStream
	}
	pos += n2

	expectedBytes := int((totalBits + 7) >> 3)
	if len(stream)-pos != expectedBytes {
		return nil, ErrCorruptTANSStream
	}

	// Pad bitstream with 8 trailing zero guard bytes for branch-free single-instruction 64-bit loads.
	padded := make([]byte, expectedBytes+8)
	copy(padded, stream[pos:])

	origLen := int(origLenU)
	out := make([]byte, origLen)
	x := uint32(initOffU)
	bitPos := totalBits
	decTable := tables.decTable

	for i := 0; i < origLen; i++ {
		entry := decTable[x]
		out[i] = entry.sym
		k := entry.nbBits
		if k > 0 {
			if bitPos < uint64(k) {
				return nil, ErrCorruptTANSStream
			}
			bitPos -= uint64(k)
			byteIdx := bitPos >> 3
			bitOff := uint(bitPos & 7)
			raw := binary.LittleEndian.Uint64(padded[byteIdx:])
			lowBits := uint32(raw>>bitOff) & ((uint32(1) << k) - 1)
			x = uint32(entry.nextBase) + lowBits
		} else {
			x = uint32(entry.nextBase)
		}
	}

	if bitPos != 0 || x != 0 {
		return nil, ErrCorruptTANSStream
	}
	return out, nil
}

// ============================================================================
// Adaptive Order-1 Context Arithmetic Coder (256 Conditional Fenwick Models)
// ============================================================================

type order1Fenwick struct {
	freq  [order1Alphabet]int
	tree  [order1Alphabet + 1]int
	total int
}

func newOrder1Fenwick() *order1Fenwick {
	m := &order1Fenwick{}
	for s := 0; s < order1Alphabet; s++ {
		m.freq[s] = 1
	}
	m.rebuild()
	return m
}

func (m *order1Fenwick) rebuild() {
	for i := range m.tree {
		m.tree[i] = 0
	}
	m.total = 0
	for s := 0; s < order1Alphabet; s++ {
		f := m.freq[s]
		m.total += f
		idx := s + 1
		m.tree[idx] += f
		parent := idx + (idx & -idx)
		if parent <= order1Alphabet {
			m.tree[parent] += m.tree[idx]
		}
	}
}

func (m *order1Fenwick) symbolRange(sym int) (cumLow, cumHigh, total int) {
	sum := 0
	for idx := sym; idx > 0; idx -= idx & -idx {
		sum += m.tree[idx]
	}
	return sum, sum + m.freq[sym], m.total
}

func (m *order1Fenwick) findByTarget(target int) (sym, cumLow, cumHigh int) {
	idx := 0
	acc := 0
	for bit := 128; bit > 0; bit >>= 1 {
		next := idx + bit
		if next <= order1Alphabet && acc+m.tree[next] <= target {
			idx = next
			acc += m.tree[next]
		}
	}
	sym = idx
	return sym, acc, acc + m.freq[sym]
}

func (m *order1Fenwick) update(sym int) {
	if m.total+order1IncStep > order1MaxTotal {
		for s := 0; s < order1Alphabet; s++ {
			m.freq[s] = (m.freq[s] + 1) >> 1
			if m.freq[s] < 1 {
				m.freq[s] = 1
			}
		}
		m.rebuild()
	}
	m.freq[sym] += order1IncStep
	m.total += order1IncStep
	for idx := sym + 1; idx <= order1Alphabet; idx += idx & -idx {
		m.tree[idx] += order1IncStep
	}
}

// ComputeOrder1ConditionalEntropy computes empirical conditional Shannon entropy H(X_t | X_{t-1}) in bits/byte.
func ComputeOrder1ConditionalEntropy(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}
	var ctxTotals [256]int
	var pairCounts [256][256]int
	prev := byte(0)
	for _, b := range data {
		ctxTotals[prev]++
		pairCounts[prev][b]++
		prev = b
	}
	n := float64(len(data))
	var h1 float64
	for c := 0; c < 256; c++ {
		ct := ctxTotals[c]
		if ct == 0 {
			continue
		}
		fct := float64(ct)
		var hc float64
		for s := 0; s < 256; s++ {
			cnt := pairCounts[c][s]
			if cnt > 0 {
				p := float64(cnt) / fct
				hc -= p * math.Log2(p)
			}
		}
		h1 += (fct / n) * hc
	}
	return h1
}

// EncodeAdaptiveOrder1 compresses data in a single pass using 256 conditional Fenwick-tree
// context models (conditioned on the immediately preceding byte) with periodic halving rescaling.
func EncodeAdaptiveOrder1(data []byte) []byte {
	hdr := make([]byte, 0, 12)
	hdr = append(hdr, order1Magic...)
	hdr = binary.AppendUvarint(hdr, uint64(len(data)))
	if len(data) == 0 {
		return hdr
	}

	var contexts [256]*order1Fenwick
	getCtx := func(c byte) *order1Fenwick {
		m := contexts[c]
		if m == nil {
			m = newOrder1Fenwick()
			contexts[c] = m
		}
		return m
	}

	bw := &bitWriter{buf: bytes.Clone(hdr)}
	low := uint64(0)
	high := acTopValue
	pending := 0
	prev := byte(0)

	for _, b := range data {
		ctx := getCtx(prev)
		sym := int(b)
		cLow, cHigh, total := ctx.symbolRange(sym)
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

		ctx.update(sym)
		prev = b
	}

	pending++
	if low < acFirstQtr {
		bw.writeBitPlusPending(0, &pending)
	} else {
		bw.writeBitPlusPending(1, &pending)
	}
	return bw.flush()
}

// DecodeAdaptiveOrder1 decompresses a stream produced by EncodeAdaptiveOrder1.
func DecodeAdaptiveOrder1(stream []byte) ([]byte, error) {
	if len(stream) < 5 || string(stream[:4]) != order1Magic {
		return nil, ErrCorruptOrder1Stream
	}
	origLenU, n := binary.Uvarint(stream[4:])
	if n <= 0 || origLenU > 64*1024*1024 {
		return nil, ErrCorruptOrder1Stream
	}
	if origLenU == 0 {
		if 4+n != len(stream) {
			return nil, ErrCorruptOrder1Stream
		}
		return []byte{}, nil
	}
	pos := 4 + n
	if pos >= len(stream) {
		return nil, ErrCorruptOrder1Stream
	}

	var contexts [256]*order1Fenwick
	getCtx := func(c byte) *order1Fenwick {
		m := contexts[c]
		if m == nil {
			m = newOrder1Fenwick()
			contexts[c] = m
		}
		return m
	}

	br := newBitReader(stream[pos:])
	var value uint64
	for i := 0; i < 32; i++ {
		value = (value << 1) | br.readBit()
	}

	origLen := int(origLenU)
	out := make([]byte, origLen)
	low := uint64(0)
	high := acTopValue
	prev := byte(0)

	for i := 0; i < origLen; i++ {
		ctx := getCtx(prev)
		rng := high - low + 1
		target := int(((value-low+1)*uint64(ctx.total) - 1) / rng)
		if target < 0 || target >= ctx.total {
			return nil, ErrCorruptOrder1Stream
		}
		sym, cLow, cHigh := ctx.findByTarget(target)
		b := byte(sym)
		out[i] = b

		high = low + (rng*uint64(cHigh))/uint64(ctx.total) - 1
		low = low + (rng*uint64(cLow))/uint64(ctx.total)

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

		ctx.update(sym)
		prev = b
	}

	return out, nil
}
