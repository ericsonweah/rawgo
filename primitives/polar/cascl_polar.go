package polar

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// PolarConstruction selects the synthetic bit-channel reliability ranking algorithm.
type PolarConstruction string

const (
	// ConstructionGA ranks synthetic bit channels via Chung-Richardson-Urbanke / Trifonov
	// Density-Evolution Gaussian Approximation (mean LLR recursion on BI-AWGN).
	ConstructionGA PolarConstruction = "ga"
	// ConstructionBhattacharyya ranks synthetic bit channels via Arikan's BEC Bhattacharyya recursion.
	ConstructionBhattacharyya PolarConstruction = "bhattacharyya"
)

// Standard outer CRC polynomial bit-lengths supported by CASCLPolarCodec.
const (
	CRCNone = 0
	CRC8    = 8  // x^8 + x^7 + x^6 + x^4 + x^2 + 1 (0xD5)
	CRC16   = 16 // 3GPP / CCITT CRC-16: x^16 + x^12 + x^5 + 1 (0x1021)
	CRC24   = 24 // 3GPP TS 38.212 CRC-24C: x^24 + x^23 + x^21 + x^20 + x^17 + x^15 + x^13 + x^12 + x^8 + x^4 + x^2 + x + 1 (0xB2B117)
)

var (
	// ErrInvalidListSize indicates listSize < 1 in DecodeCASCL.
	ErrInvalidListSize = errors.New("polar: listSize L must be >= 1")
	// ErrInvalidCRCLength indicates an unsupported outer CRC bit length.
	ErrInvalidCRCLength = errors.New("polar: CRCBits must be 0, 4, 8, 16, or 24")
)

// CASCLPolarConfig configures a CASCLPolarCodec instance.
type CASCLPolarConfig struct {
	N               int               // Blocklength N = 2^n (e.g. 64, 128, 256, 512, 1024)
	K               int               // Information payload bit length (1 <= K)
	CRCBits         int               // Outer CRC check length: 0, 8, 16, or 24 (with K + CRCBits <= N)
	CRCPolynomial   uint32            // Optional custom generator polynomial (0 selects standard polynomial for CRCBits)
	Construction    PolarConstruction // ConstructionGA (default) or ConstructionBhattacharyya
	DesignSNRdB     float64           // Design Es/N0 in dB for ConstructionGA (default 2.5 dB; 0.0 dB supported if explicitly desired via ConstructionGA)
	DesignSNRdBSet  bool              // Set true if DesignSNRdB == 0.0 is intentional rather than unset
	DesignErasureZ0 float64           // BEC erasure parameter in (0,1) for ConstructionBhattacharyya (default 0.32)
	Systematic      bool              // Enables Arikan O(N log N) systematic Polar encoding
}

// CASCLDecodeResult holds the decoded output and telemetry of DecodeCASCL.
type CASCLDecodeResult struct {
	MessageBits     []uint8 `json:"message_bits"`
	Codeword        []uint8 `json:"codeword"`
	PathMetric      float64 `json:"path_metric"`
	CRCPassed       bool    `json:"crc_passed"`
	SelectedRank    int     `json:"selected_rank"`
	LazyClonesSaved int     `json:"lazy_clones_saved"`
}

// CASCLPolarCodec implements Arikan-Tal-Vardy CRC-Aided Successive-Cancellation List (CA-SCL)
// Polar encoding (non-systematic and systematic) and lazy-cloning LLR list decoding.
type CASCLPolarCodec struct {
	n             int
	m             int
	k             int
	crcBits       int
	crcPoly       uint32
	systematic    bool
	construction  PolarConstruction
	frozen        []bool
	activeIndices []int
	reliabilities []float64
}

// NewCASCLPolarCodec constructs a CASCLPolarCodec from cfg.
func NewCASCLPolarCodec(cfg CASCLPolarConfig) (*CASCLPolarCodec, error) {
	if !isPowerOfTwo(cfg.N) {
		return nil, ErrInvalidCodeParams
	}
	poly, err := resolveCRCPolynomial(cfg.CRCBits, cfg.CRCPolynomial)
	if err != nil {
		return nil, err
	}
	kActive := cfg.K + cfg.CRCBits
	if cfg.K <= 0 || kActive > cfg.N {
		return nil, ErrInvalidCodeParams
	}

	m := 0
	for (1 << m) < cfg.N {
		m++
	}

	cons := cfg.Construction
	if cons == "" {
		cons = ConstructionGA
	}

	var (
		frozen []bool
		active []int
		rel    []float64
	)
	switch cons {
	case ConstructionGA:
		snr := cfg.DesignSNRdB
		if snr == 0 && !cfg.DesignSNRdBSet {
			snr = 2.5
		}
		frozen, active, rel, err = DesignFrozenBitsGA(cfg.N, kActive, snr)
	case ConstructionBhattacharyya:
		z0 := cfg.DesignErasureZ0
		if z0 <= 0 || z0 >= 1 {
			z0 = 0.32
		}
		frozen, active, rel, err = DesignFrozenBitsBhattacharyya(cfg.N, kActive, z0)
	default:
		return nil, fmt.Errorf("%w: unknown construction %q", ErrInvalidCodeParams, cons)
	}
	if err != nil {
		return nil, err
	}

	return &CASCLPolarCodec{
		n:             cfg.N,
		m:             m,
		k:             cfg.K,
		crcBits:       cfg.CRCBits,
		crcPoly:       poly,
		systematic:    cfg.Systematic,
		construction:  cons,
		frozen:        frozen,
		activeIndices: active,
		reliabilities: rel,
	}, nil
}

func resolveCRCPolynomial(crcBits int, custom uint32) (uint32, error) {
	if custom != 0 {
		if crcBits != 4 && crcBits != 8 && crcBits != 16 && crcBits != 24 {
			return 0, ErrInvalidCRCLength
		}
		return custom, nil
	}
	switch crcBits {
	case 0:
		return 0, nil
	case 4:
		return 0x03, nil
	case 8:
		return 0xD5, nil
	case 16:
		return 0x1021, nil
	case 24:
		return 0xB2B117, nil
	default:
		return 0, ErrInvalidCRCLength
	}
}

// computeOuterCRC computes r-bit systematic CRC remainder bits for r in {4, 8, 16, 24}.
func computeOuterCRC(bits []uint8, r int, poly uint32) []uint8 {
	if r <= 0 {
		return nil
	}
	mask := (uint32(1) << uint(r)) - 1
	msb := uint32(1) << uint(r-1)
	var reg uint32
	for _, b := range bits {
		top := ((reg & msb) != 0) != ((b & 1) != 0)
		reg = (reg << 1) & mask
		if top {
			reg ^= (poly & mask)
		}
	}
	rem := make([]uint8, r)
	for i := 0; i < r; i++ {
		if (reg & (uint32(1) << uint(r-1-i))) != 0 {
			rem[i] = 1
		}
	}
	return rem
}

func appendOuterCRC(payload []uint8, r int, poly uint32) []uint8 {
	out := make([]uint8, len(payload)+r)
	for i, b := range payload {
		out[i] = b & 1
	}
	if r > 0 {
		rem := computeOuterCRC(out[:len(payload)], r, poly)
		copy(out[len(payload):], rem)
	}
	return out
}

func verifyOuterCRC(msgWithCRC []uint8, k, r int, poly uint32) bool {
	if len(msgWithCRC) != k+r {
		return false
	}
	if r == 0 {
		return true
	}
	want := computeOuterCRC(msgWithCRC[:k], r, poly)
	for i := 0; i < r; i++ {
		if (msgWithCRC[k+i] & 1) != want[i] {
			return false
		}
	}
	return true
}

// DesignFrozenBitsBhattacharyya ranks N = 2^n Polar bit-channels using Arikan's BEC
// Bhattacharyya recursion and selects the kActive channels with smallest Z_N^{(i)}.
func DesignFrozenBitsBhattacharyya(n, kActive int, z0 float64) (frozen []bool, activeIndices []int, zParams []float64, err error) {
	if !isPowerOfTwo(n) || kActive <= 0 || kActive > n {
		return nil, nil, nil, ErrInvalidCodeParams
	}
	z, err := ComputeBhattacharyyaZ(n, z0)
	if err != nil {
		return nil, nil, nil, err
	}
	active, frozenMask := SelectReliableIndices(z, kActive)
	return frozenMask, active, z, nil
}

// gaPhi computes Chung-Richardson-Urbanke's continuous strictly decreasing function phi(x) on [0, +inf)
// used in Density-Evolution Gaussian Approximation for Polar codes.
func gaPhi(x float64) float64 {
	if x <= 0 {
		return 1.0
	}
	const knot1 = 0.867861
	const knot2 = 10.0
	if x <= knot1 {
		return math.Exp(0.0564*x*x - 0.48560*x)
	}
	if x <= knot2 {
		// Continuity scale at knot1 ensures strict monotonicity across knot1.
		p1Left := math.Exp(0.0564*knot1*knot1 - 0.48560*knot1)
		p1Right := math.Exp(-0.4527*math.Pow(knot1, 0.86) + 0.0218)
		return (p1Left / p1Right) * math.Exp(-0.4527*math.Pow(x, 0.86)+0.0218)
	}
	p2At10 := gaPhi(knot2)
	raw10 := math.Sqrt(math.Pi/knot2) * (1.0 - 10.0/(7.0*knot2)) * math.Exp(-knot2/4.0)
	rawX := math.Sqrt(math.Pi/x) * (1.0 - 10.0/(7.0*x)) * math.Exp(-x/4.0)
	return (p2At10 / raw10) * rawX
}

// gaPhiInv computes phi^{-1}(y) for y in (0, 1) via monotone bracketed bisection to IEEE-754 precision.
func gaPhiInv(y float64) float64 {
	if y >= 1.0 {
		return 0.0
	}
	if y <= 1e-300 {
		return 2800.0
	}
	lo := 0.0
	hi := 16.0
	for gaPhi(hi) > y && hi < 4096.0 {
		lo = hi
		hi *= 2.0
	}
	for iter := 0; iter < 54; iter++ {
		mid := 0.5 * (lo + hi)
		if gaPhi(mid) > y {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

// DesignFrozenBitsGA ranks N = 2^n Polar bit-channels using Trifonov / Chung-Richardson-Urbanke
// Gaussian Approximation (mean LLR evolution mu^- = phi^{-1}(1 - (1 - phi(mu))^2), mu^+ = 2*mu)
// at designSNRdB (Es/N0 in dB) and selects the kActive channels with largest mean LLR.
func DesignFrozenBitsGA(n, kActive int, designSNRdB float64) (frozen []bool, activeIndices []int, meanLLRs []float64, err error) {
	if !isPowerOfTwo(n) || kActive <= 0 || kActive > n {
		return nil, nil, nil, ErrInvalidCodeParams
	}
	esn0 := math.Pow(10.0, designSNRdB/10.0)
	mu0 := 4.0 * esn0 // BI-AWGN LLR mean 2/sigma^2 = 4 * Es/N0

	means := make([]float64, n)
	means[0] = mu0
	for width := 1; width < n; width <<= 1 {
		for j := width - 1; j >= 0; j-- {
			mu := means[j]
			p := gaPhi(mu)
			oneMinusP := 1.0 - p
			arg := 1.0 - oneMinusP*oneMinusP
			means[2*j] = gaPhiInv(arg)
			means[2*j+1] = math.Min(2.0*mu, 4096.0)
		}
	}

	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		diff := means[idx[a]] - means[idx[b]]
		if math.Abs(diff) > 1e-14 {
			return diff > 0 // larger mean LLR = more reliable
		}
		return idx[a] > idx[b]
	})

	active := append([]int(nil), idx[:kActive]...)
	sort.Ints(active)
	frozenMask := make([]bool, n)
	for i := range frozenMask {
		frozenMask[i] = true
	}
	for _, pos := range active {
		frozenMask[pos] = false
	}
	return frozenMask, active, means, nil
}

// N returns the Polar codeword blocklength N = 2^n.
func (c *CASCLPolarCodec) N() int { return c.n }

// K returns the payload information length K.
func (c *CASCLPolarCodec) K() int { return c.k }

// CRCBits returns the outer CRC bit length.
func (c *CASCLPolarCodec) CRCBits() int { return c.crcBits }

// Rate returns the information rate K / N.
func (c *CASCLPolarCodec) Rate() float64 { return float64(c.k) / float64(c.n) }

// IsSystematic reports whether Encode uses Arikan systematic Polar encoding by default.
func (c *CASCLPolarCodec) IsSystematic() bool { return c.systematic }

// FrozenBits returns a copy of the length-N frozen bit mask (true = frozen to 0).
func (c *CASCLPolarCodec) FrozenBits() []bool { return append([]bool(nil), c.frozen...) }

// InfoIndices returns a copy of the K + CRCBits active unfrozen synthetic channel indices.
func (c *CASCLPolarCodec) InfoIndices() []int { return append([]int(nil), c.activeIndices...) }

// ChannelReliabilities returns a copy of the length-N reliability vector (mean LLRs for GA, Z for Bhattacharyya).
func (c *CASCLPolarCodec) ChannelReliabilities() []float64 {
	return append([]float64(nil), c.reliabilities...)
}

// Encode encodes K payload bits into an N-bit Polar codeword (systematically if Systematic=true).
func (c *CASCLPolarCodec) Encode(infoBits []uint8) ([]uint8, error) {
	if c.systematic {
		return c.EncodeSystematic(infoBits)
	}
	return c.EncodeNonSystematic(infoBits)
}

// EncodeNonSystematic appends outer CRC bits and computes x = u * G_N in O(N log N) operations.
func (c *CASCLPolarCodec) EncodeNonSystematic(infoBits []uint8) ([]uint8, error) {
	if len(infoBits) != c.k {
		return nil, ErrInvalidCodeParams
	}
	for _, b := range infoBits {
		if b > 1 {
			return nil, ErrInvalidCodeParams
		}
	}
	mc := appendOuterCRC(infoBits, c.crcBits, c.crcPoly)
	u := make([]uint8, c.n)
	for idx, pos := range c.activeIndices {
		u[pos] = mc[idx]
	}
	return PolarTransform(u), nil
}

// EncodeSystematic encodes K payload bits + CRCBits systematically via Arikan / Sarkis O(N log N)
// two-pass Polar transform so x[activeIndices] == [infoBits || CRC] while (x * G_N)[frozen] == 0.
func (c *CASCLPolarCodec) EncodeSystematic(infoBits []uint8) ([]uint8, error) {
	if len(infoBits) != c.k {
		return nil, ErrInvalidCodeParams
	}
	for _, b := range infoBits {
		if b > 1 {
			return nil, ErrInvalidCodeParams
		}
	}
	mc := appendOuterCRC(infoBits, c.crcBits, c.crcPoly)
	w := make([]uint8, c.n)
	for idx, pos := range c.activeIndices {
		w[pos] = mc[idx]
	}
	// Pass 1: y = w * G_N; because G_{F,A} = 0 under Polar UPO dominance, G_{A,A}^2 = I over GF(2).
	y := PolarTransform(w)
	for i := 0; i < c.n; i++ {
		if c.frozen[i] {
			y[i] = 0
		}
	}
	// Pass 2: x = y * G_N satisfies (x * G_N)[F] = y[F] = 0 and x[A] = mc * G_{A,A}^2 = mc.
	return PolarTransform(y), nil
}

// lazySCLState implements Tal-Vardy O(L N log N) reference-counted stage pointer sharing.
type lazySCLState struct {
	m          int
	n          int
	maxL       int
	llrPool    [][][]float64  // llrPool[s][bufID] has len 2^s
	llrRef     [][]int        // llrRef[s][bufID]
	llrFree    [][]int        // stack of free bufIDs at stage s
	bitPool    [][][][2]uint8 // bitPool[s][bufID] has len 2^s
	bitRef     [][]int
	bitFree    [][]int
	u          [][]uint8 // u[pathSlot] has len n
	llrIdx     [][]int   // llrIdx[pathSlot][s] = bufID
	bitIdx     [][]int   // bitIdx[pathSlot][s] = bufID
	pm         []float64 // pm[pathSlot]
	active     []bool
	freePaths  []int
	clonesSave int
}

func newLazySCLState(m, listSize int, channelLLRs []float64) *lazySCLState {
	n := 1 << m
	st := &lazySCLState{
		m:         m,
		n:         n,
		maxL:      listSize,
		llrPool:   make([][][]float64, m+1),
		llrRef:    make([][]int, m+1),
		llrFree:   make([][]int, m+1),
		bitPool:   make([][][][2]uint8, m+1),
		bitRef:    make([][]int, m+1),
		bitFree:   make([][]int, m+1),
		u:         make([][]uint8, listSize),
		llrIdx:    make([][]int, listSize),
		bitIdx:    make([][]int, listSize),
		pm:        make([]float64, listSize),
		active:    make([]bool, listSize),
		freePaths: make([]int, 0, listSize),
	}

	for s := 0; s <= m; s++ {
		sz := 1 << s
		st.llrPool[s] = make([][]float64, listSize)
		st.llrRef[s] = make([]int, listSize)
		st.llrFree[s] = make([]int, 0, listSize)
		st.bitPool[s] = make([][][2]uint8, listSize)
		st.bitRef[s] = make([]int, listSize)
		st.bitFree[s] = make([]int, 0, listSize)
		for b := 0; b < listSize; b++ {
			st.llrPool[s][b] = make([]float64, sz)
			st.bitPool[s][b] = make([][2]uint8, sz)
		}
		for b := listSize - 1; b >= 1; b-- {
			st.llrFree[s] = append(st.llrFree[s], b)
			st.bitFree[s] = append(st.bitFree[s], b)
		}
		st.llrRef[s][0] = 1
		st.bitRef[s][0] = 1
	}
	copy(st.llrPool[m][0], channelLLRs)

	for p := 0; p < listSize; p++ {
		st.u[p] = make([]uint8, n)
		st.llrIdx[p] = make([]int, m+1)
		st.bitIdx[p] = make([]int, m+1)
	}
	for p := listSize - 1; p >= 1; p-- {
		st.freePaths = append(st.freePaths, p)
	}
	st.active[0] = true
	return st
}

func (st *lazySCLState) killPath(p int) {
	if !st.active[p] {
		return
	}
	st.active[p] = false
	for s := 0; s <= st.m; s++ {
		lb := st.llrIdx[p][s]
		st.llrRef[s][lb]--
		if st.llrRef[s][lb] == 0 {
			st.llrFree[s] = append(st.llrFree[s], lb)
		}
		bb := st.bitIdx[p][s]
		st.bitRef[s][bb]--
		if st.bitRef[s][bb] == 0 {
			st.bitFree[s] = append(st.bitFree[s], bb)
		}
	}
	st.freePaths = append(st.freePaths, p)
}

// clonePath lazily forks parent path p into a free slot q in O(log N) stage pointer updates!
func (st *lazySCLState) clonePath(p, uptoLeaf int) int {
	nFree := len(st.freePaths)
	q := st.freePaths[nFree-1]
	st.freePaths = st.freePaths[:nFree-1]
	st.active[q] = true
	st.pm[q] = st.pm[p]
	copy(st.u[q][:uptoLeaf], st.u[p][:uptoLeaf])
	for s := 0; s <= st.m; s++ {
		lb := st.llrIdx[p][s]
		st.llrIdx[q][s] = lb
		st.llrRef[s][lb]++

		bb := st.bitIdx[p][s]
		st.bitIdx[q][s] = bb
		st.bitRef[s][bb]++
	}
	st.clonesSave += st.m // avoided copying m+1 stage arrays up front
	return q
}

func (st *lazySCLState) writableLLR(p, s int) []float64 {
	cur := st.llrIdx[p][s]
	if st.llrRef[s][cur] == 1 {
		return st.llrPool[s][cur]
	}
	st.llrRef[s][cur]--
	nf := len(st.llrFree[s])
	nb := st.llrFree[s][nf-1]
	st.llrFree[s] = st.llrFree[s][:nf-1]
	st.llrRef[s][nb] = 1
	st.llrIdx[p][s] = nb
	// Note: writableLLR overwrites the entire stage s slice, so copying old values is not even needed!
	return st.llrPool[s][nb]
}

func (st *lazySCLState) writableBits(p, s int) [][2]uint8 {
	cur := st.bitIdx[p][s]
	if st.bitRef[s][cur] == 1 {
		return st.bitPool[s][cur]
	}
	st.bitRef[s][cur]--
	nf := len(st.bitFree[s])
	nb := st.bitFree[s][nf-1]
	st.bitFree[s] = st.bitFree[s][:nf-1]
	st.bitRef[s][nb] = 1
	st.bitIdx[p][s] = nb
	// Copy existing partial sums in stage s because propagateBits updates either branch 0 or branch 1!
	copy(st.bitPool[s][nb], st.bitPool[s][cur])
	return st.bitPool[s][nb]
}

func (st *lazySCLState) computeLeafLLR(p, leafIdx int) float64 {
	topStage := st.m
	if leafIdx > 0 {
		tz := 0
		tmp := leafIdx
		for (tmp & 1) == 0 {
			tz++
			tmp >>= 1
		}
		topStage = tz + 1
	}
	for s := topStage; s >= 1; s-- {
		half := 1 << (s - 1)
		branch := (leafIdx >> (s - 1)) & 1
		parentLLR := st.llrPool[s][st.llrIdx[p][s]]
		dstLLR := st.writableLLR(p, s-1)
		if branch == 0 {
			for j := 0; j < half; j++ {
				dstLLR[j] = exactBoxPlus(parentLLR[j], parentLLR[j+half])
			}
		} else {
			childBits := st.bitPool[s-1][st.bitIdx[p][s-1]]
			for j := 0; j < half; j++ {
				if childBits[j][0] == 0 {
					dstLLR[j] = parentLLR[j+half] + parentLLR[j]
				} else {
					dstLLR[j] = parentLLR[j+half] - parentLLR[j]
				}
			}
		}
	}
	return st.llrPool[0][st.llrIdx[p][0]][0]
}

func (st *lazySCLState) propagatePartialSums(p, leafIdx int, bit uint8) {
	st.u[p][leafIdx] = bit
	curBranch := leafIdx & 1
	b0 := st.writableBits(p, 0)
	b0[0][curBranch] = bit

	for s := 1; s <= st.m; s++ {
		if ((leafIdx >> (s - 1)) & 1) == 0 {
			break
		}
		half := 1 << (s - 1)
		nextBranch := 0
		if s < st.m {
			nextBranch = (leafIdx >> s) & 1
		}
		src := st.bitPool[s-1][st.bitIdx[p][s-1]]
		dst := st.writableBits(p, s)
		for j := 0; j < half; j++ {
			lBit := src[j][0]
			rBit := src[j][1]
			dst[j][nextBranch] = lBit ^ rBit
			dst[j+half][nextBranch] = rBit
		}
	}
}

// DecodeCASCL executes exact LLR-domain CRC-Aided Successive-Cancellation List decoding
// for listSize L >= 1 (e.g. L in {1, 2, 4, 8, 16, 32}) with Tal-Vardy lazy path cloning,
// numerically stable softplus path metrics PM_l^(i) = PM_l^(i-1) + ln(1 + exp(-(1-2*u_i)*L_l^(i))),
// and CRC-filtered minimum-metric codeword selection.
func (c *CASCLPolarCodec) DecodeCASCL(llr []float64, listSize int) (CASCLDecodeResult, error) {
	if len(llr) != c.n {
		return CASCLDecodeResult{}, ErrInvalidLLRVector
	}
	if listSize < 1 {
		return CASCLDecodeResult{}, ErrInvalidListSize
	}
	for _, v := range llr {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return CASCLDecodeResult{}, ErrInvalidLLRVector
		}
	}

	st := newLazySCLState(c.m, listSize, llr)

	type forkCandidate struct {
		pathSlot int
		bit      uint8
		pm       float64
	}
	cands := make([]forkCandidate, 0, 2*listSize)
	childCount := make([]int, listSize)
	usedOnce := make([]bool, listSize)

	for i := 0; i < c.n; i++ {
		if c.frozen[i] {
			for p := 0; p < listSize; p++ {
				if !st.active[p] {
					continue
				}
				alpha := st.computeLeafLLR(p, i)
				st.pm[p] += softplusPenalty(alpha, 0)
				st.propagatePartialSums(p, i, 0)
			}
			continue
		}

		cands = cands[:0]
		for p := 0; p < listSize; p++ {
			if !st.active[p] {
				continue
			}
			alpha := st.computeLeafLLR(p, i)
			cands = append(cands,
				forkCandidate{pathSlot: p, bit: 0, pm: st.pm[p] + softplusPenalty(alpha, 0)},
				forkCandidate{pathSlot: p, bit: 1, pm: st.pm[p] + softplusPenalty(alpha, 1)},
			)
		}

		sort.SliceStable(cands, func(a, b int) bool {
			return cands[a].pm < cands[b].pm
		})
		if len(cands) > listSize {
			cands = cands[:listSize]
		}

		for p := 0; p < listSize; p++ {
			childCount[p] = 0
			usedOnce[p] = false
		}
		for _, cand := range cands {
			childCount[cand.pathSlot]++
		}
		// Release dead paths BEFORE cloning surviving double-forked paths so pool slots never exceed L.
		for p := 0; p < listSize; p++ {
			if st.active[p] && childCount[p] == 0 {
				st.killPath(p)
			}
		}

		// Materialize lazy clones first before mutating parent partial sums in-place.
		assignedSlots := make([]int, len(cands))
		for idx, cand := range cands {
			if !usedOnce[cand.pathSlot] {
				usedOnce[cand.pathSlot] = true
				assignedSlots[idx] = cand.pathSlot
			} else {
				assignedSlots[idx] = st.clonePath(cand.pathSlot, i)
			}
		}
		for idx, cand := range cands {
			slot := assignedSlots[idx]
			st.pm[slot] = cand.pm
			st.propagatePartialSums(slot, i, cand.bit)
		}
	}

	var finalSlots []int
	for p := 0; p < listSize; p++ {
		if st.active[p] {
			finalSlots = append(finalSlots, p)
		}
	}
	sort.SliceStable(finalSlots, func(a, b int) bool {
		return st.pm[finalSlots[a]] < st.pm[finalSlots[b]]
	})

	extractCandidate := func(p int) (cw []uint8, msgWithCRC []uint8) {
		cw = PolarTransform(st.u[p])
		msgWithCRC = make([]uint8, len(c.activeIndices))
		if c.systematic {
			for idx, pos := range c.activeIndices {
				msgWithCRC[idx] = cw[pos]
			}
		} else {
			for idx, pos := range c.activeIndices {
				msgWithCRC[idx] = st.u[p][pos]
			}
		}
		return cw, msgWithCRC
	}

	bestRank := 0
	bestSlot := finalSlots[0]
	var bestCW, bestMC []uint8
	crcPassed := false

	for rank, slot := range finalSlots {
		cw, mc := extractCandidate(slot)
		if rank == 0 {
			bestCW = cw
			bestMC = mc
		}
		if verifyOuterCRC(mc, c.k, c.crcBits, c.crcPoly) {
			bestRank = rank
			bestSlot = slot
			bestCW = cw
			bestMC = mc
			crcPassed = true
			break
		}
	}

	payload := append([]uint8(nil), bestMC[:c.k]...)
	return CASCLDecodeResult{
		MessageBits:     payload,
		Codeword:        bestCW,
		PathMetric:      st.pm[bestSlot],
		CRCPassed:       crcPassed,
		SelectedRank:    bestRank,
		LazyClonesSaved: st.clonesSave,
	}, nil
}
