package fountain

import (
	"errors"
	"math"
)

var (
	// ErrInvalidPayload is returned when data or block size parameters are invalid.
	ErrInvalidPayload = errors.New("fountain: invalid payload or block size")
	// ErrIncompleteDecoding is returned when insufficient droplets have been received.
	ErrIncompleteDecoding = errors.New("fountain: insufficient droplets to recover all source blocks")
)

// Droplet is a single rateless Luby Transform (LT) encoded packet.
type Droplet struct {
	Seed         uint64 `json:"seed"`
	Degree       int    `json:"degree"`
	BlockIndices []int  `json:"block_indices"`
	Payload      []byte `json:"payload"`
}

// RobustSolitonCDF computes the cumulative distribution function (CDF) of the
// Luby Robust Soliton distribution over degrees d in 1..K.
func RobustSolitonCDF(K int, c, delta float64) []float64 {
	if K <= 0 {
		return nil
	}
	if K == 1 {
		return []float64{0, 1.0}
	}
	if c <= 0 {
		c = 0.1
	}
	if delta <= 0 || delta >= 1 {
		delta = 0.5
	}

	// Ideal Soliton rho(d)
	rho := make([]float64, K+1)
	rho[1] = 1.0 / float64(K)
	for d := 2; d <= K; d++ {
		rho[d] = 1.0 / float64(d*(d-1))
	}

	// Robust component tau(d)
	R := c * math.Log(float64(K)/delta) * math.Sqrt(float64(K))
	if R < 1.0 {
		R = 1.0
	}
	kOverR := int(math.Floor(float64(K) / R))
	if kOverR < 1 {
		kOverR = 1
	}
	if kOverR > K {
		kOverR = K
	}

	tau := make([]float64, K+1)
	for d := 1; d < kOverR; d++ {
		tau[d] = R / float64(d*K)
	}
	tau[kOverR] = R * math.Log(R/delta) / float64(K)

	// Normalize mu(d) = (rho(d) + tau(d)) / beta
	beta := 0.0
	for d := 1; d <= K; d++ {
		beta += rho[d] + tau[d]
	}
	cdf := make([]float64, K+1)
	running := 0.0
	for d := 1; d <= K; d++ {
		running += (rho[d] + tau[d]) / beta
		cdf[d] = running
	}
	cdf[K] = 1.0
	return cdf
}

// splitMix64 is a deterministic, zero-dependency PRNG for reproducible droplet neighbor selection.
type splitMix64 struct {
	state uint64
}

func newSplitMix64(seed uint64) *splitMix64 {
	if seed == 0 {
		seed = 0x9e3779b97f4a7c15
	}
	return &splitMix64{state: seed}
}

func (s *splitMix64) nextUint64() uint64 {
	s.state += 0x9e3779b97f4a7c15
	z := s.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (s *splitMix64) nextFloat64() float64 {
	return float64(s.nextUint64()>>11) / (1 << 53)
}

// LTEncoder generates an unbounded stream of rateless Luby Transform droplets from a payload.
type LTEncoder struct {
	K         int
	BlockSize int
	OrigLen   int
	Blocks    [][]byte
	CDF       []float64
	counter   uint64
}

// NewLTEncoder partitions data into K equal-sized blocks of BlockSize bytes and initializes
// the Robust Soliton degree distribution.
func NewLTEncoder(data []byte, blockSize int, c, delta float64) (*LTEncoder, error) {
	if len(data) == 0 || blockSize <= 0 {
		return nil, ErrInvalidPayload
	}
	k := (len(data) + blockSize - 1) / blockSize
	blocks := make([][]byte, k)
	for i := 0; i < k; i++ {
		blk := make([]byte, blockSize)
		start := i * blockSize
		end := start + blockSize
		if end > len(data) {
			end = len(data)
		}
		copy(blk, data[start:end])
		blocks[i] = blk
	}
	return &LTEncoder{
		K:         k,
		BlockSize: blockSize,
		OrigLen:   len(data),
		Blocks:    blocks,
		CDF:       RobustSolitonCDF(k, c, delta),
	}, nil
}

// NextDroplet generates the next rateless encoded droplet using a deterministic seed.
func (e *LTEncoder) NextDroplet(seed uint64) Droplet {
	e.counter++
	if seed == 0 {
		seed = e.counter * 0x517cc1b727220a95
	}
	rng := newSplitMix64(seed)

	// Ensure early systematic/degree-1 ripple coverage when seed is small or via Robust Soliton
	u := rng.nextFloat64()
	deg := 1
	for d := 1; d <= e.K; d++ {
		if u <= e.CDF[d] {
			deg = d
			break
		}
	}
	if deg > e.K {
		deg = e.K
	}

	// Sample deg distinct block indices in [0, K)
	chosen := make([]int, 0, deg)
	used := make(map[int]bool, deg)
	for len(chosen) < deg {
		idx := int(rng.nextUint64() % uint64(e.K))
		if !used[idx] {
			used[idx] = true
			chosen = append(chosen, idx)
		}
	}

	payload := make([]byte, e.BlockSize)
	for _, idx := range chosen {
		blk := e.Blocks[idx]
		for b := 0; b < e.BlockSize; b++ {
			payload[b] ^= blk[b]
		}
	}

	return Droplet{
		Seed:         seed,
		Degree:       deg,
		BlockIndices: chosen,
		Payload:      payload,
	}
}

// LTDecoder reconstructs K source blocks from any sufficient subset of received droplets
// using iterative Belief-Propagation peeling followed by GF(2) Gaussian elimination if the
// ripple stalls.
type LTDecoder struct {
	K          int
	BlockSize  int
	OrigLen    int
	Decoded    [][]byte
	Known      []bool
	KnownCount int
	droplets   []Droplet
	PeelSteps  int
	GaussSteps int
}

// NewLTDecoder creates a rateless LT decoder expecting K blocks of BlockSize bytes.
func NewLTDecoder(k, blockSize, origLen int) (*LTDecoder, error) {
	if k <= 0 || blockSize <= 0 || origLen <= 0 {
		return nil, ErrInvalidPayload
	}
	decoded := make([][]byte, k)
	for i := 0; i < k; i++ {
		decoded[i] = make([]byte, blockSize)
	}
	return &LTDecoder{
		K:         k,
		BlockSize: blockSize,
		OrigLen:   origLen,
		Decoded:   decoded,
		Known:     make([]bool, k),
	}, nil
}

// Absorb processes an incoming droplet, runs iterative peeling over the Tanner graph,
// and falls back to exact GF(2) Gaussian elimination once at least K droplets are buffered.
// Returns true when all K blocks have been recovered.
func (d *LTDecoder) Absorb(drop Droplet) bool {
	if d.KnownCount == d.K {
		return true
	}
	if len(drop.Payload) != d.BlockSize || len(drop.BlockIndices) == 0 {
		return false
	}

	// Copy droplet and reduce against already known blocks
	rem := make([]int, 0, len(drop.BlockIndices))
	payload := make([]byte, d.BlockSize)
	copy(payload, drop.Payload)

	for _, idx := range drop.BlockIndices {
		if idx < 0 || idx >= d.K {
			return false
		}
		if d.Known[idx] {
			xorBytes(payload, d.Decoded[idx])
		} else {
			rem = append(rem, idx)
		}
	}
	if len(rem) == 0 {
		return d.KnownCount == d.K
	}

	d.droplets = append(d.droplets, Droplet{
		Seed:         drop.Seed,
		Degree:       len(rem),
		BlockIndices: rem,
		Payload:      payload,
	})

	d.peelLoop()
	if d.KnownCount < d.K && len(d.droplets) >= d.K-d.KnownCount {
		d.gaussianEliminateGF2()
	}
	return d.KnownCount == d.K
}

func (d *LTDecoder) peelLoop() {
	progress := true
	for progress && d.KnownCount < d.K {
		progress = false
		for i := 0; i < len(d.droplets); i++ {
			dr := &d.droplets[i]
			if len(dr.BlockIndices) == 1 {
				srcIdx := dr.BlockIndices[0]
				if !d.Known[srcIdx] {
					copy(d.Decoded[srcIdx], dr.Payload)
					d.Known[srcIdx] = true
					d.KnownCount++
					d.PeelSteps++
					progress = true

					// Propagate newly resolved source block into all other droplets
					for j := 0; j < len(d.droplets); j++ {
						other := &d.droplets[j]
						newIndices := other.BlockIndices[:0]
						removed := false
						for _, idx := range other.BlockIndices {
							if idx == srcIdx {
								removed = true
							} else {
								newIndices = append(newIndices, idx)
							}
						}
						if removed {
							xorBytes(other.Payload, d.Decoded[srcIdx])
							other.BlockIndices = newIndices
							other.Degree = len(newIndices)
						}
					}
				} else {
					dr.BlockIndices = nil
					dr.Degree = 0
				}
			}
		}
	}
}

func (d *LTDecoder) gaussianEliminateGF2() {
	// Collect unknown variable columns
	unknownCols := make([]int, 0, d.K-d.KnownCount)
	colMap := make(map[int]int, d.K-d.KnownCount)
	for c := 0; c < d.K; c++ {
		if !d.Known[c] {
			colMap[c] = len(unknownCols)
			unknownCols = append(unknownCols, c)
		}
	}
	uCount := len(unknownCols)
	if uCount == 0 {
		return
	}

	// Build GF(2) rows from remaining non-empty droplets
	type gf2Row struct {
		bits []bool
		rhs  []byte
	}
	rows := make([]gf2Row, 0, len(d.droplets))
	for _, dr := range d.droplets {
		if len(dr.BlockIndices) == 0 {
			continue
		}
		bits := make([]bool, uCount)
		hasBit := false
		for _, idx := range dr.BlockIndices {
			if pos, ok := colMap[idx]; ok {
				bits[pos] = !bits[pos]
				hasBit = true
			}
		}
		if hasBit {
			rhs := make([]byte, d.BlockSize)
			copy(rhs, dr.Payload)
			rows = append(rows, gf2Row{bits: bits, rhs: rhs})
		}
	}
	if len(rows) < uCount {
		return
	}

	pivotRow := 0
	for col := 0; col < uCount && pivotRow < len(rows); col++ {
		sel := -1
		for r := pivotRow; r < len(rows); r++ {
			if rows[r].bits[col] {
				sel = r
				break
			}
		}
		if sel == -1 {
			return // Not full column rank yet
		}
		rows[pivotRow], rows[sel] = rows[sel], rows[pivotRow]
		for r := 0; r < len(rows); r++ {
			if r != pivotRow && rows[r].bits[col] {
				for c := col; c < uCount; c++ {
					rows[r].bits[c] = rows[r].bits[c] != rows[pivotRow].bits[c]
				}
				xorBytes(rows[r].rhs, rows[pivotRow].rhs)
				d.GaussSteps++
			}
		}
		pivotRow++
	}
	if pivotRow < uCount {
		return
	}

	// Full rank achieved! Extract all remaining unknown blocks
	for col := 0; col < uCount; col++ {
		srcIdx := unknownCols[col]
		copy(d.Decoded[srcIdx], rows[col].rhs)
		d.Known[srcIdx] = true
		d.KnownCount++
	}
	d.droplets = nil
}

// Reconstruct returns the decoded original byte slice once all K blocks are recovered.
func (d *LTDecoder) Reconstruct() ([]byte, error) {
	if d.KnownCount < d.K {
		return nil, ErrIncompleteDecoding
	}
	out := make([]byte, 0, d.K*d.BlockSize)
	for i := 0; i < d.K; i++ {
		out = append(out, d.Decoded[i]...)
	}
	if len(out) > d.OrigLen {
		out = out[:d.OrigLen]
	}
	return out, nil
}

func xorBytes(dst, src []byte) {
	for i := range dst {
		dst[i] ^= src[i]
	}
}

// Hamming74Encode encodes a 4-bit nibble (low 4 bits d0,d1,d2,d3) into a 7-bit systematic
// Hamming(7,4) codeword (bits 0..6: p1, p2, d0, p3, d1, d2, d3).
func Hamming74Encode(nibble uint8) uint8 {
	d0 := (nibble >> 0) & 1
	d1 := (nibble >> 1) & 1
	d2 := (nibble >> 2) & 1
	d3 := (nibble >> 3) & 1

	p1 := d0 ^ d1 ^ d3
	p2 := d0 ^ d2 ^ d3
	p3 := d1 ^ d2 ^ d3

	return (p1 << 0) | (p2 << 1) | (d0 << 2) | (p3 << 3) | (d1 << 4) | (d2 << 5) | (d3 << 6)
}

// Hamming74DecodeWithSyndrome computes the 3-bit parity-check syndrome (1..7 indicates 1-based bit error position),
// corrects any single-bit error, and extracts the 4-bit data nibble.
func Hamming74DecodeWithSyndrome(codeword uint8) (nibble uint8, syndrome uint8, corrected uint8) {
	b1 := (codeword >> 0) & 1
	b2 := (codeword >> 1) & 1
	b3 := (codeword >> 2) & 1
	b4 := (codeword >> 3) & 1
	b5 := (codeword >> 4) & 1
	b6 := (codeword >> 5) & 1
	b7 := (codeword >> 6) & 1

	s1 := b1 ^ b3 ^ b5 ^ b7
	s2 := b2 ^ b3 ^ b6 ^ b7
	s3 := b4 ^ b5 ^ b6 ^ b7

	syndrome = (s1 << 0) | (s2 << 1) | (s3 << 2)
	corrected = codeword & 0x7F
	if syndrome >= 1 && syndrome <= 7 {
		corrected ^= 1 << (syndrome - 1)
	}

	d0 := (corrected >> 2) & 1
	d1 := (corrected >> 4) & 1
	d2 := (corrected >> 5) & 1
	d3 := (corrected >> 6) & 1
	nibble = (d0 << 0) | (d1 << 1) | (d2 << 2) | (d3 << 3)
	return nibble, syndrome, corrected
}

// GF2PolyDivMod performs polynomial long division in GF(2)[x] where polynomials are represented
// as bitmasks (bit i is coefficient of x^i).
func GF2PolyDivMod(dividend, divisor uint64) (quotient, remainder uint64, err error) {
	if divisor == 0 {
		return 0, 0, errors.New("fountain: division by zero polynomial in GF(2)[x]")
	}
	degDivisor := polyDegree(divisor)
	rem := dividend
	var quot uint64
	for rem != 0 {
		degRem := polyDegree(rem)
		if degRem < degDivisor {
			break
		}
		shift := degRem - degDivisor
		quot ^= 1 << shift
		rem ^= divisor << shift
	}
	return quot, rem, nil
}

func polyDegree(p uint64) int {
	deg := -1
	for p != 0 {
		deg++
		p >>= 1
	}
	return deg
}
