package ldpc

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
)

var (
	// ErrInvalidProtograph indicates malformed base shift dimensions or lifting factor.
	ErrInvalidProtograph = errors.New("ldpc: invalid QC-LDPC base protograph matrix or lifting factor")
	// ErrUnsupportedQCRate indicates an unknown preset rate string.
	ErrUnsupportedQCRate = errors.New("ldpc: unsupported QC-LDPC preset rate (expected \"1/2\", \"2/3\", or \"3/4\")")
)

// QCLDPCDecodeResult captures the output of Quasi-Cyclic LDPC soft-decision belief propagation.
type QCLDPCDecodeResult struct {
	Codeword       []uint8   `json:"codeword"`
	MessageBits    []uint8   `json:"message_bits"`
	PosteriorLLRs  []float64 `json:"posterior_llrs"`
	Iterations     int       `json:"iterations"`
	Converged      bool      `json:"converged"`
	SyndromeWeight int       `json:"syndrome_weight"`
}

// QCLDPCCodec implements Quasi-Cyclic Protograph LDPC systematic encoding and
// Turbo-Decoding Message Passing (TDMP / horizontal row-layered) Normalized Min-Sum
// and Sum-Product LLR Belief Propagation.
type QCLDPCCodec struct {
	mb          int
	nb          int
	z           int
	m           int
	n           int
	k           int
	rank        int
	baseShifts  [][]int
	infoCols    []int
	pivotCols   []int
	parityGen   [][]uint64 // len = rank; each row is a bit-packed k-bit dot-product mask for pivotCols[i]
	rowOffsets  []int      // CSR row offsets of length m+1
	colIndices  []int      // CSR column indices of length totalEdges
	maxRowDeg   int
	systematicK bool // true when infoCols == [0, 1, ..., k-1]
}

// NewQCLDPCCodec constructs a Quasi-Cyclic LDPC codec by lifting an Mb x Nb base protograph
// shift matrix with Z x Z circulant permutation matrices (shift < 0 => Z x Z zero block;
// shift >= 0 => identity matrix circularly right-shifted by shift mod Z).
func NewQCLDPCCodec(baseShifts [][]int, liftingFactor int) (*QCLDPCCodec, error) {
	if liftingFactor < 1 || len(baseShifts) == 0 {
		return nil, ErrInvalidProtograph
	}
	mb := len(baseShifts)
	nb := len(baseShifts[0])
	if nb <= mb {
		return nil, ErrInvalidProtograph
	}

	copiedShifts := make([][]int, mb)
	for r := 0; r < mb; r++ {
		if len(baseShifts[r]) != nb {
			return nil, ErrInvalidProtograph
		}
		copiedShifts[r] = make([]int, nb)
		copy(copiedShifts[r], baseShifts[r])
	}

	z := liftingFactor
	m := mb * z
	n := nb * z

	// Build CSR sparse representation and bit-packed GF(2) rows for fast RREF synthesis.
	wordsN := (n + 63) / 64
	hBits := make([][]uint64, m)
	rowOffsets := make([]int, m+1)
	var colIndices []int
	maxDeg := 0

	for br := 0; br < mb; br++ {
		for zr := 0; zr < z; zr++ {
			row := br*z + zr
			hBits[row] = make([]uint64, wordsN)
			rowOffsets[row] = len(colIndices)
			deg := 0
			for bc := 0; bc < nb; bc++ {
				sh := copiedShifts[br][bc]
				if sh < 0 {
					continue
				}
				zc := (zr + (sh % z)) % z
				col := bc*z + zc
				hBits[row][col>>6] |= uint64(1) << uint(col&63)
				colIndices = append(colIndices, col)
				deg++
			}
			if deg > maxDeg {
				maxDeg = deg
			}
		}
	}
	rowOffsets[m] = len(colIndices)

	// Right-to-left GF(2) Gauss-Jordan elimination so dual-diagonal / right-hand parity blocks
	// naturally become pivot columns, keeping columns 0..K-1 as systematic message columns.
	isPivot := make([]bool, n)
	var revPivots []int
	r := 0
	for col := n - 1; col >= 0 && r < m; col-- {
		wIdx := col >> 6
		mask := uint64(1) << uint(col&63)
		sel := -1
		for row := r; row < m; row++ {
			if (hBits[row][wIdx] & mask) != 0 {
				sel = row
				break
			}
		}
		if sel == -1 {
			continue
		}
		hBits[r], hBits[sel] = hBits[sel], hBits[r]
		rRow := hBits[r]
		for row := 0; row < m; row++ {
			if row != r && (hBits[row][wIdx]&mask) != 0 {
				target := hBits[row]
				for w := 0; w < wordsN; w++ {
					target[w] ^= rRow[w]
				}
			}
		}
		isPivot[col] = true
		revPivots = append(revPivots, col)
		r++
	}

	rank := r
	var infoCols []int
	for col := 0; col < n; col++ {
		if !isPivot[col] {
			infoCols = append(infoCols, col)
		}
	}
	k := len(infoCols)
	if k == 0 {
		return nil, ErrInvalidProtograph
	}

	// Build parity generator bitmasks: for each pivot row i (corresponding to revPivots[i]),
	// parity bit c[revPivots[i]] = XOR_{a=0..k-1 : hBits[i][infoCols[a]] == 1} msg[a].
	wordsK := (k + 63) / 64
	parityGen := make([][]uint64, rank)
	pivotCols := make([]int, rank)
	for i := 0; i < rank; i++ {
		pivotCols[i] = revPivots[i]
		maskRow := make([]uint64, wordsK)
		rRow := hBits[i]
		for a, fCol := range infoCols {
			if (rRow[fCol>>6] & (uint64(1) << uint(fCol&63))) != 0 {
				maskRow[a>>6] |= uint64(1) << uint(a&63)
			}
		}
		parityGen[i] = maskRow
	}

	sysK := true
	for i, c := range infoCols {
		if c != i {
			sysK = false
			break
		}
	}

	return &QCLDPCCodec{
		mb:          mb,
		nb:          nb,
		z:           z,
		m:           m,
		n:           n,
		k:           k,
		rank:        rank,
		baseShifts:  copiedShifts,
		infoCols:    infoCols,
		pivotCols:   pivotCols,
		parityGen:   parityGen,
		rowOffsets:  rowOffsets,
		colIndices:  colIndices,
		maxRowDeg:   maxDeg,
		systematicK: sysK,
	}, nil
}

// NewStandardQCLDPCCodec constructs an IEEE 802.11n / 5G-style dual-diagonal QC-LDPC codec
// for rate in {"1/2", "2/3", "3/4"} and liftingFactor Z (defaults to Z=27, N=648 if liftingFactor <= 0).
func NewStandardQCLDPCCodec(rate string, liftingFactor int) (*QCLDPCCodec, error) {
	if liftingFactor <= 0 {
		liftingFactor = 27
	}
	var base [][]int
	switch rate {
	case "1/2":
		base = PresetProtographRate1_2()
	case "2/3":
		base = PresetProtographRate2_3()
	case "3/4":
		base = PresetProtographRate3_4()
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedQCRate, rate)
	}
	return NewQCLDPCCodec(base, liftingFactor)
}

// PresetProtographRate1_2 returns a 12 x 24 IEEE 802.11n Annex F Table F-1 rate-1/2
// QC-LDPC base shift matrix (designed for Z=27, N=648, K=324, girth >= 6, dual-diagonal parity).
func PresetProtographRate1_2() [][]int {
	return [][]int{
		{0, -1, -1, -1, 0, 0, -1, -1, 0, -1, -1, 0, 1, 0, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1},
		{22, 0, -1, -1, 17, -1, 0, 0, 12, -1, -1, -1, -1, 0, 0, -1, -1, -1, -1, -1, -1, -1, -1, -1},
		{6, -1, 0, -1, 10, -1, -1, -1, 24, -1, 0, -1, -1, -1, 0, 0, -1, -1, -1, -1, -1, -1, -1, -1},
		{2, -1, -1, 0, 20, -1, -1, -1, 25, 0, -1, -1, -1, -1, -1, 0, 0, -1, -1, -1, -1, -1, -1, -1},
		{23, -1, -1, -1, 3, -1, -1, -1, 0, -1, 9, 11, -1, -1, -1, -1, 0, 0, -1, -1, -1, -1, -1, -1},
		{24, -1, 23, 1, 17, -1, 3, -1, 10, -1, -1, -1, -1, -1, -1, -1, -1, 0, 0, -1, -1, -1, -1, -1},
		{25, -1, -1, -1, 8, -1, -1, -1, 7, 18, -1, -1, 0, -1, -1, -1, -1, -1, 0, 0, -1, -1, -1, -1},
		{13, 24, -1, -1, 0, -1, 8, -1, 6, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 0, -1, -1, -1},
		{7, 20, -1, 16, 22, 10, -1, -1, 23, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 0, -1, -1},
		{11, -1, -1, -1, 19, -1, -1, -1, 13, -1, 3, 17, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 0, -1},
		{25, -1, 8, -1, 23, 18, -1, 14, 9, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 0},
		{3, -1, -1, -1, 16, -1, -1, 2, 25, 5, -1, -1, 1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0},
	}
}

// PresetProtographRate2_3 returns an 8 x 24 IEEE 802.11n / 5G-style rate-2/3
// QC-LDPC base shift matrix (designed for Z=27, N=648, K=432, girth >= 6, dual-diagonal parity).
func PresetProtographRate2_3() [][]int {
	return [][]int{
		{23, 22, 11, -1, 20, -1, 26, -1, 20, -1, -1, 17, -1, 23, -1, 26, 1, 0, -1, -1, -1, -1, -1, -1},
		{24, -1, 1, 24, -1, 11, -1, 4, -1, 8, 18, -1, 20, -1, 9, -1, -1, 0, 0, -1, -1, -1, -1, -1},
		{22, -1, 0, -1, 21, 8, 17, -1, -1, 15, 1, 15, -1, 15, -1, 20, -1, -1, 0, 0, -1, -1, -1, -1},
		{14, 26, -1, 24, 12, -1, -1, 3, 7, -1, 12, 22, -1, 18, -1, -1, 0, -1, -1, 0, 0, -1, -1, -1},
		{3, 9, 17, 9, 15, -1, -1, 14, 11, 2, -1, 18, -1, 6, -1, 24, -1, -1, -1, -1, 0, 0, -1, -1},
		{8, -1, 6, 26, 3, 2, 12, 0, -1, 0, -1, 5, -1, 17, -1, 0, -1, -1, -1, -1, -1, 0, 0, -1},
		{11, 4, 23, 12, 22, -1, -1, 1, 3, 6, 20, -1, 1, -1, 26, -1, -1, -1, -1, -1, -1, -1, 0, 0},
		{19, 9, -1, 0, 9, 26, 1, -1, 13, -1, 2, 24, 12, -1, 11, -1, 1, -1, -1, -1, -1, -1, -1, 0},
	}
}

// PresetProtographRate3_4 returns a 6 x 24 IEEE 802.11n / 5G-style rate-3/4
// QC-LDPC base shift matrix (designed for Z=27, N=648, K=486, girth >= 6, dual-diagonal parity).
func PresetProtographRate3_4() [][]int {
	return [][]int{
		{23, -1, 25, 11, 7, -1, 0, 3, 8, 1, 11, -1, 1, -1, 3, -1, 16, -1, 1, 0, -1, -1, -1, -1},
		{24, 11, 9, 1, -1, 24, -1, 6, -1, 16, -1, 15, -1, 17, 16, 26, -1, 25, -1, 0, 0, -1, -1, -1},
		{22, 19, 4, -1, 15, 9, 20, -1, 2, -1, 3, 2, 12, 5, -1, 12, 17, -1, -1, -1, 0, 0, -1, -1},
		{14, 22, -1, 0, 22, 26, 21, 10, -1, 2, -1, 0, -1, 4, 26, -1, 1, 5, 0, -1, -1, 0, 0, -1},
		{3, 21, 25, 25, 5, -1, -1, 11, 26, 10, 13, -1, 0, 17, -1, 12, -1, 7, -1, -1, -1, -1, 0, 0},
		{8, -1, 8, -1, 25, 12, 16, -1, 14, -1, 8, 19, 3, -1, 23, 21, 17, 14, 1, -1, -1, -1, -1, 0},
	}
}

// CodeLengthN returns the lifted codeword blocklength N = Nb * Z.
func (c *QCLDPCCodec) CodeLengthN() int { return c.n }

// DimensionK returns the systematic message dimension K = N - rank_2(H).
func (c *QCLDPCCodec) DimensionK() int { return c.k }

// NumChecksM returns the number of parity-check equations M = Mb * Z.
func (c *QCLDPCCodec) NumChecksM() int { return c.m }

// LiftingFactor returns the circulant size Z.
func (c *QCLDPCCodec) LiftingFactor() int { return c.z }

// NumLayers returns the number of horizontal circulant row layers Mb.
func (c *QCLDPCCodec) NumLayers() int { return c.mb }

// Rate returns the exact code rate K / N.
func (c *QCLDPCCodec) Rate() float64 { return float64(c.k) / float64(c.n) }

// IsSystematicLeading reports whether columns 0..K-1 are the exact systematic message bits.
func (c *QCLDPCCodec) IsSystematicLeading() bool { return c.systematicK }

// InformationColumns returns a copy of the K systematic information column indices.
func (c *QCLDPCCodec) InformationColumns() []int {
	return append([]int(nil), c.infoCols...)
}

// BaseShifts returns a deep copy of the Mb x Nb protograph shift matrix.
func (c *QCLDPCCodec) BaseShifts() [][]int {
	out := make([][]int, c.mb)
	for r := 0; r < c.mb; r++ {
		out[r] = append([]int(nil), c.baseShifts[r]...)
	}
	return out
}

// ParityCheckMatrix materializes the full M x N binary parity-check matrix H.
func (c *QCLDPCCodec) ParityCheckMatrix() [][]int {
	h := make([][]int, c.m)
	for r := 0; r < c.m; r++ {
		row := make([]int, c.n)
		for idx := c.rowOffsets[r]; idx < c.rowOffsets[r+1]; idx++ {
			row[c.colIndices[idx]] = 1
		}
		h[r] = row
	}
	return h
}

// Encode systematically encodes K binary message bits into an N-bit QC-LDPC codeword
// satisfying H * cw^T = 0 (mod 2).
func (c *QCLDPCCodec) Encode(messageBits []uint8) ([]uint8, error) {
	if len(messageBits) != c.k {
		return nil, fmt.Errorf("%w: expected %d message bits, got %d", ErrInvalidChannelInput, c.k, len(messageBits))
	}
	wordsK := (c.k + 63) / 64
	msgWords := make([]uint64, wordsK)
	cw := make([]uint8, c.n)

	for a, b := range messageBits {
		if b > 1 {
			return nil, ErrInvalidChannelInput
		}
		cw[c.infoCols[a]] = b
		if b == 1 {
			msgWords[a>>6] |= uint64(1) << uint(a&63)
		}
	}

	for i, pCol := range c.pivotCols {
		maskRow := c.parityGen[i]
		parity := 0
		for w := 0; w < wordsK; w++ {
			parity ^= bits.OnesCount64(maskRow[w]&msgWords[w]) & 1
		}
		cw[pCol] = uint8(parity)
	}
	return cw, nil
}

// EncodeInts systematically encodes K binary {0,1} int message bits into an N-element []int codeword.
func (c *QCLDPCCodec) EncodeInts(messageBits []int) ([]int, error) {
	u8 := make([]uint8, len(messageBits))
	for i, b := range messageBits {
		if b != 0 && b != 1 {
			return nil, ErrInvalidChannelInput
		}
		u8[i] = uint8(b)
	}
	cw8, err := c.Encode(u8)
	if err != nil {
		return nil, err
	}
	out := make([]int, len(cw8))
	for i, b := range cw8 {
		out[i] = int(b)
	}
	return out, nil
}

// CheckSyndrome computes the Hamming weight of H * codeword^T (mod 2) in O(edges) time.
func (c *QCLDPCCodec) CheckSyndrome(codeword []uint8) int {
	if len(codeword) != c.n {
		return c.m
	}
	wt := 0
	for r := 0; r < c.m; r++ {
		var s uint8
		start, end := c.rowOffsets[r], c.rowOffsets[r+1]
		for idx := start; idx < end; idx++ {
			s ^= codeword[c.colIndices[idx]] & 1
		}
		wt += int(s)
	}
	return wt
}

func (c *QCLDPCCodec) validateLLRs(llr []float64) ([]float64, error) {
	if len(llr) != c.n {
		return nil, fmt.Errorf("%w: expected %d channel LLRs, got %d", ErrInvalidChannelInput, c.n, len(llr))
	}
	posterior := make([]float64, c.n)
	for i, v := range llr {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, ErrInvalidChannelInput
		}
		posterior[i] = clampLLR(v)
	}
	return posterior, nil
}

func (c *QCLDPCCodec) hardDecisionAndSyndrome(posterior []float64, cw []uint8) int {
	for i, l := range posterior {
		if l < 0 {
			cw[i] = 1
		} else {
			cw[i] = 0
		}
	}
	return c.CheckSyndrome(cw)
}

func (c *QCLDPCCodec) extractMessage(cw []uint8) []uint8 {
	msg := make([]uint8, c.k)
	if c.systematicK {
		copy(msg, cw[:c.k])
		return msg
	}
	for a, col := range c.infoCols {
		msg[a] = cw[col]
	}
	return msg
}

// DecodeLayeredMinSum runs Turbo-Decoding Message Passing (TDMP / Horizontal Layered Normalized
// Min-Sum) updating posterior LLRs in-place row-layer by row-layer with early zero-syndrome stopping.
func (c *QCLDPCCodec) DecodeLayeredMinSum(llr []float64, alpha float64, maxIters int) (QCLDPCDecodeResult, error) {
	posterior, err := c.validateLLRs(llr)
	if err != nil {
		return QCLDPCDecodeResult{}, err
	}
	if alpha <= 0 || alpha > 1.0 {
		alpha = 0.75
	}
	if maxIters <= 0 {
		maxIters = 25
	}

	cw := make([]uint8, c.n)
	synWt := c.hardDecisionAndSyndrome(posterior, cw)
	if synWt == 0 {
		return QCLDPCDecodeResult{
			Codeword:       cw,
			MessageBits:    c.extractMessage(cw),
			PosteriorLLRs:  posterior,
			Iterations:     0,
			Converged:      true,
			SyndromeWeight: 0,
		}, nil
	}

	c2v := make([]float64, len(c.colIndices))
	var stackQ [64]float64
	var heapQ []float64
	if c.maxRowDeg > len(stackQ) {
		heapQ = make([]float64, c.maxRowDeg)
	}

	iters := 0
	for iters < maxIters && synWt > 0 {
		iters++
		for layer := 0; layer < c.mb; layer++ {
			rStart := layer * c.z
			rEnd := rStart + c.z
			for r := rStart; r < rEnd; r++ {
				eStart, eEnd := c.rowOffsets[r], c.rowOffsets[r+1]
				deg := eEnd - eStart
				if deg == 0 {
					continue
				}
				var qSlice []float64
				if deg <= len(stackQ) {
					qSlice = stackQ[:deg]
				} else {
					qSlice = heapQ[:deg]
				}

				min1 := math.Inf(1)
				min2 := math.Inf(1)
				min1Idx := -1
				signParity := 0

				for d := 0; d < deg; d++ {
					edge := eStart + d
					v := c.colIndices[edge]
					q := posterior[v] - c2v[edge]
					qSlice[d] = q
					mag := q
					if q < 0 {
						signParity ^= 1
						mag = -q
					}
					if mag < min1 {
						min2 = min1
						min1 = mag
						min1Idx = d
					} else if mag < min2 {
						min2 = mag
					}
				}
				if math.IsInf(min2, 1) {
					min2 = 0
				}

				for d := 0; d < deg; d++ {
					edge := eStart + d
					v := c.colIndices[edge]
					q := qSlice[d]
					extSign := signParity
					if q < 0 {
						extSign ^= 1
					}
					mag := min1
					if d == min1Idx {
						mag = min2
					}
					rNew := alpha * mag
					if extSign != 0 {
						rNew = -rNew
					}
					rNew = clampLLR(rNew)
					c2v[edge] = rNew
					posterior[v] = clampLLR(q + rNew)
				}
			}
		}
		synWt = c.hardDecisionAndSyndrome(posterior, cw)
	}

	return QCLDPCDecodeResult{
		Codeword:       cw,
		MessageBits:    c.extractMessage(cw),
		PosteriorLLRs:  posterior,
		Iterations:     iters,
		Converged:      synWt == 0,
		SyndromeWeight: synWt,
	}, nil
}

func ldpcBoxPlus(a, b float64) float64 {
	sgn := 1.0
	if a < 0 {
		sgn = -sgn
		a = -a
	}
	if b < 0 {
		sgn = -sgn
		b = -b
	}
	minAB := a
	diff := b - a
	if b < a {
		minAB = b
		diff = a - b
	}
	val := minAB + math.Log1p(math.Exp(-(a+b))) - math.Log1p(math.Exp(-diff))
	return sgn * val
}

// DecodeSumProduct runs Turbo-Decoding Message Passing (TDMP / Horizontal Layered Sum-Product)
// updating posterior LLRs in-place row-layer by row-layer using exact Jacobian box-plus updates
// with early zero-syndrome stopping.
func (c *QCLDPCCodec) DecodeSumProduct(llr []float64, maxIters int) (QCLDPCDecodeResult, error) {
	posterior, err := c.validateLLRs(llr)
	if err != nil {
		return QCLDPCDecodeResult{}, err
	}
	if maxIters <= 0 {
		maxIters = 25
	}

	cw := make([]uint8, c.n)
	synWt := c.hardDecisionAndSyndrome(posterior, cw)
	if synWt == 0 {
		return QCLDPCDecodeResult{
			Codeword:       cw,
			MessageBits:    c.extractMessage(cw),
			PosteriorLLRs:  posterior,
			Iterations:     0,
			Converged:      true,
			SyndromeWeight: 0,
		}, nil
	}

	c2v := make([]float64, len(c.colIndices))
	qBuf := make([]float64, c.maxRowDeg)
	pref := make([]float64, c.maxRowDeg)
	suff := make([]float64, c.maxRowDeg)

	iters := 0
	for iters < maxIters && synWt > 0 {
		iters++
		for layer := 0; layer < c.mb; layer++ {
			rStart := layer * c.z
			rEnd := rStart + c.z
			for r := rStart; r < rEnd; r++ {
				eStart, eEnd := c.rowOffsets[r], c.rowOffsets[r+1]
				deg := eEnd - eStart
				if deg == 0 {
					continue
				}
				for d := 0; d < deg; d++ {
					edge := eStart + d
					v := c.colIndices[edge]
					qBuf[d] = clampLLR(posterior[v] - c2v[edge])
				}
				pref[0] = qBuf[0]
				for d := 1; d < deg; d++ {
					pref[d] = ldpcBoxPlus(pref[d-1], qBuf[d])
				}
				suff[deg-1] = qBuf[deg-1]
				for d := deg - 2; d >= 0; d-- {
					suff[d] = ldpcBoxPlus(suff[d+1], qBuf[d])
				}
				for d := 0; d < deg; d++ {
					edge := eStart + d
					v := c.colIndices[edge]
					var rNew float64
					switch {
					case deg == 1:
						rNew = 0
					case d == 0:
						rNew = suff[1]
					case d == deg-1:
						rNew = pref[deg-2]
					default:
						rNew = ldpcBoxPlus(pref[d-1], suff[d+1])
					}
					rNew = clampLLR(rNew)
					c2v[edge] = rNew
					posterior[v] = clampLLR(qBuf[d] + rNew)
				}
			}
		}
		synWt = c.hardDecisionAndSyndrome(posterior, cw)
	}

	return QCLDPCDecodeResult{
		Codeword:       cw,
		MessageBits:    c.extractMessage(cw),
		PosteriorLLRs:  posterior,
		Iterations:     iters,
		Converged:      synWt == 0,
		SyndromeWeight: synWt,
	}, nil
}

// DecodeFloodingMinSum runs standard two-phase Gallager flooding Normalized Min-Sum on the
// exact same QC-LDPC Tanner graph (for direct convergence-iteration comparison against TDMP).
func (c *QCLDPCCodec) DecodeFloodingMinSum(llr []float64, alpha float64, maxIters int) (QCLDPCDecodeResult, error) {
	l0, err := c.validateLLRs(llr)
	if err != nil {
		return QCLDPCDecodeResult{}, err
	}
	if alpha <= 0 || alpha > 1.0 {
		alpha = 0.75
	}
	if maxIters <= 0 {
		maxIters = 50
	}

	posterior := append([]float64(nil), l0...)
	cw := make([]uint8, c.n)
	synWt := c.hardDecisionAndSyndrome(posterior, cw)
	if synWt == 0 {
		return QCLDPCDecodeResult{
			Codeword:       cw,
			MessageBits:    c.extractMessage(cw),
			PosteriorLLRs:  posterior,
			Iterations:     0,
			Converged:      true,
			SyndromeWeight: 0,
		}, nil
	}

	totalEdges := len(c.colIndices)
	v2c := make([]float64, totalEdges)
	c2v := make([]float64, totalEdges)
	for e, v := range c.colIndices {
		v2c[e] = l0[v]
	}

	iters := 0
	for iters < maxIters && synWt > 0 {
		iters++
		// Phase 1: All check nodes simultaneously compute c2v from previous iteration's v2c.
		for r := 0; r < c.m; r++ {
			eStart, eEnd := c.rowOffsets[r], c.rowOffsets[r+1]
			deg := eEnd - eStart
			if deg == 0 {
				continue
			}
			min1 := math.Inf(1)
			min2 := math.Inf(1)
			min1Idx := -1
			signParity := 0
			for d := 0; d < deg; d++ {
				val := v2c[eStart+d]
				mag := val
				if val < 0 {
					signParity ^= 1
					mag = -val
				}
				if mag < min1 {
					min2 = min1
					min1 = mag
					min1Idx = d
				} else if mag < min2 {
					min2 = mag
				}
			}
			if math.IsInf(min2, 1) {
				min2 = 0
			}
			for d := 0; d < deg; d++ {
				val := v2c[eStart+d]
				extSign := signParity
				if val < 0 {
					extSign ^= 1
				}
				mag := min1
				if d == min1Idx {
					mag = min2
				}
				rNew := alpha * mag
				if extSign != 0 {
					rNew = -rNew
				}
				c2v[eStart+d] = clampLLR(rNew)
			}
		}

		// Phase 2: All variable nodes simultaneously accumulate posterior LLRs and update v2c.
		copy(posterior, l0)
		for e, v := range c.colIndices {
			posterior[v] += c2v[e]
		}
		for v := 0; v < c.n; v++ {
			posterior[v] = clampLLR(posterior[v])
		}
		for e, v := range c.colIndices {
			v2c[e] = clampLLR(posterior[v] - c2v[e])
		}
		synWt = c.hardDecisionAndSyndrome(posterior, cw)
	}

	return QCLDPCDecodeResult{
		Codeword:       cw,
		MessageBits:    c.extractMessage(cw),
		PosteriorLLRs:  posterior,
		Iterations:     iters,
		Converged:      synWt == 0,
		SyndromeWeight: synWt,
	}, nil
}
