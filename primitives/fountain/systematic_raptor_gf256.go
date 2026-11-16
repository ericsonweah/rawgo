package fountain

import (
	"errors"
	"sync"
)

// Version is the semantic version of the fountain primitive module.
const Version = "v0.2.0"

const (
	// gf256Poly is the irreducible polynomial x^8 + x^4 + x^3 + x + 1 (0x11B) over GF(2).
	gf256Poly = 0x11B
	// defaultRaptorSeed is the canonical deterministic PRNG seed for Raptor matrix & repair generation.
	defaultRaptorSeed uint64 = 0x524157474F525132
)

var (
	// ErrInsufficientRaptorPackets indicates fewer than K valid distinct packets were supplied.
	ErrInsufficientRaptorPackets = errors.New("fountain: insufficient packets for systematic Raptor GF(256) decoding")
	// ErrMismatchedRaptorPacket indicates packet metadata (K, SymbolSize, OrigLen) is inconsistent.
	ErrMismatchedRaptorPacket = errors.New("fountain: inconsistent RaptorPacket metadata")
)

var (
	gf256Once sync.Once
	gf256Exp  [512]uint8
	gf256Log  [256]uint8
)

// initGF256Tables initializes log/antilog lookup tables for GF(256) = GF(2)[x]/(x^8 + x^4 + x^3 + x + 1)
// using primitive generator g = 0x03 (x + 1), which has full multiplicative order 255.
func initGF256Tables() {
	gf256Once.Do(func() {
		val := 1
		for i := 0; i < 255; i++ {
			gf256Exp[i] = uint8(val)
			gf256Exp[i+255] = uint8(val)
			gf256Log[val] = uint8(i)
			// Multiply by generator 0x03 = (x + 1) in GF(2)[x]/(0x11B): val * (x + 1) = (val << 1) ^ val
			x2 := val << 1
			if (x2 & 0x100) != 0 {
				x2 ^= gf256Poly
			}
			val = x2 ^ val
		}
		gf256Exp[510] = gf256Exp[0]
		gf256Exp[511] = gf256Exp[1]
	})
}

func gf256Mul(a, b uint8) uint8 {
	if a == 0 || b == 0 {
		return 0
	}
	return gf256Exp[int(gf256Log[a])+int(gf256Log[b])]
}

func gf256Inv(a uint8) uint8 {
	if a == 0 {
		panic("fountain: division by zero in GF(256)")
	}
	if a == 1 {
		return 1
	}
	return gf256Exp[255-int(gf256Log[a])]
}

func gf256ScaleBytes(buf []byte, factor uint8) {
	if factor == 1 {
		return
	}
	if factor == 0 {
		clear(buf)
		return
	}
	logF := int(gf256Log[factor])
	for i, b := range buf {
		if b != 0 {
			buf[i] = gf256Exp[int(gf256Log[b])+logF]
		}
	}
}

func gf256AddMulBytes(dst, src []byte, factor uint8) {
	if factor == 0 {
		return
	}
	if factor == 1 {
		for i := range dst {
			dst[i] ^= src[i]
		}
		return
	}
	logF := int(gf256Log[factor])
	for i, b := range src {
		if b != 0 {
			dst[i] ^= gf256Exp[int(gf256Log[b])+logF]
		}
	}
}

// RaptorConfig configures a SystematicRaptorCodec over GF(256).
type RaptorConfig struct {
	SymbolSize  int    `json:"symbol_size"`
	LDPCSymbols int    `json:"ldpc_symbols"`
	HDPCSymbols int    `json:"hdpc_symbols"`
	Seed        uint64 `json:"seed"`
}

func normalizeRaptorConfig(k int, cfg RaptorConfig) (symbolSize, sLDPC, hHDPC int, seed uint64) {
	symbolSize = cfg.SymbolSize
	if symbolSize <= 0 {
		symbolSize = 64
	}
	sLDPC = cfg.LDPCSymbols
	if sLDPC <= 0 {
		sLDPC = max(8, (k+2)/3)
	}
	hHDPC = cfg.HDPCSymbols
	if hHDPC <= 0 {
		hHDPC = max(8, (k+2)/3)
		if hHDPC > 24 {
			hHDPC = 24
		}
	}
	seed = cfg.Seed
	if seed == 0 {
		seed = defaultRaptorSeed
	}
	return symbolSize, sLDPC, hHDPC, seed
}

// RaptorPacket represents a single systematic (0 <= ESI < K) or repair (ESI >= K) symbol.
type RaptorPacket struct {
	ESI          uint32 `json:"esi"`
	IsSystematic bool   `json:"is_systematic"`
	K            int    `json:"k"`
	SymbolSize   int    `json:"symbol_size"`
	OrigLen      int    `json:"orig_len"`
	Payload      []byte `json:"payload"`
}

// RaptorDecodeStats captures operational peeling and permanent-inactivation GF(256) metrics.
type RaptorDecodeStats struct {
	SourceSymbolsK        int `json:"source_symbols_k"`
	IntermediateSymbolsL  int `json:"intermediate_symbols_l"`
	LDPCSymbolsS          int `json:"ldpc_symbols_s"`
	HDPCSymbolsH          int `json:"hdpc_symbols_h"`
	PacketsReceived       int `json:"packets_received"`
	SystematicDirectCount int `json:"systematic_direct_count"`
	PeeledSymbols         int `json:"peeled_symbols"`
	PermanentInactivated  int `json:"permanent_inactivated"`
	DynamicInactivated    int `json:"dynamic_inactivated"`
	GF256GaussElimOps     int `json:"gf256_gauss_elim_ops"`
}

// SystematicRaptorCodec implements a RaptorQ-style systematic pre-coded inactivation fountain code
// over GF(256) (x^8 + x^4 + x^3 + x + 1). Intermediate symbols C[0..L-1] satisfy A * C = [0; D]
// where A combines LDPC + HDPC pre-code parity rows with systematic LT+PI rows.
type SystematicRaptorCodec struct {
	K             int
	S             int
	H             int
	W             int
	L             int
	SymbolSize    int
	OrigLen       int
	Seed          uint64
	MatrixNonce   uint64
	Config        RaptorConfig
	SourceSymbols [][]byte
	Intermediate  [][]byte
}

// NewSystematicRaptorCodec partitions data into K source symbols, constructs the deterministic
// LDPC + HDPC + LT pre-code constraint matrix A over GF(256), and solves A * C = [0; D] via
// peeling + permanent-inactivation Gaussian elimination to produce intermediate symbols C[0..L-1].
func NewSystematicRaptorCodec(data []byte, cfg RaptorConfig) (*SystematicRaptorCodec, error) {
	initGF256Tables()
	if len(data) == 0 {
		return nil, ErrInvalidPayload
	}
	symbolSize := cfg.SymbolSize
	if symbolSize <= 0 {
		symbolSize = 64
	}
	k := (len(data) + symbolSize - 1) / symbolSize
	symbolSize, sLDPC, hHDPC, seed := normalizeRaptorConfig(k, cfg)
	wLT := k + sLDPC
	totalL := wLT + hHDPC

	source := make([][]byte, k)
	for i := 0; i < k; i++ {
		sym := make([]byte, symbolSize)
		start := i * symbolSize
		end := min(start+symbolSize, len(data))
		copy(sym, data[start:end])
		source[i] = sym
	}

	nonce, inter, err := computeIntermediateSymbols(k, sLDPC, hHDPC, symbolSize, seed, source)
	if err != nil {
		return nil, err
	}

	normCfg := RaptorConfig{
		SymbolSize:  symbolSize,
		LDPCSymbols: sLDPC,
		HDPCSymbols: hHDPC,
		Seed:        seed,
	}

	return &SystematicRaptorCodec{
		K:             k,
		S:             sLDPC,
		H:             hHDPC,
		W:             wLT,
		L:             totalL,
		SymbolSize:    symbolSize,
		OrigLen:       len(data),
		Seed:          seed,
		MatrixNonce:   nonce,
		Config:        normCfg,
		SourceSymbols: source,
		Intermediate:  inter,
	}, nil
}

// resolveMatrixNonce deterministically finds the lowest nonce >= 0 for which the structural
// (L x L) pre-code + systematic matrix A(K, S, H, Seed, nonce) is invertible over GF(256).
// Because this depends ONLY on (K, S, H, Seed) and NOT on payload bytes, both encoder and
// standalone decoder resolve the exact same nonce without out-of-band communication.
func resolveMatrixNonce(k, sLDPC, hHDPC int, seed uint64) uint64 {
	wLT := k + sLDPC
	totalL := wLT + hHDPC
	dummyZero := make([]byte, 1)

	for nonce := uint64(0); nonce < 64; nonce++ {
		effSeed := seed ^ (nonce * 0x9E3779B97F4A7C15)
		rows := make([]raptorEq, 0, totalL)
		rows = appendPreCodeRows(rows, k, sLDPC, hHDPC, 1, effSeed)
		for esi := uint32(0); int(esi) < k; esi++ {
			coeffs := buildEncodingRowCoeffs(esi, k, wLT, totalL, effSeed)
			rows = append(rows, raptorEq{coeffs: coeffs, rhs: append([]byte(nil), dummyZero...)})
		}
		if _, _, _, _, err := solvePeelingAndInactivationGF256(rows, totalL, wLT, 1); err == nil {
			return nonce
		}
	}
	return 0
}

func computeIntermediateSymbols(k, sLDPC, hHDPC, symbolSize int, seed uint64, source [][]byte) (uint64, [][]byte, error) {
	wLT := k + sLDPC
	totalL := wLT + hHDPC
	nonce := resolveMatrixNonce(k, sLDPC, hHDPC, seed)
	effSeed := seed ^ (nonce * 0x9E3779B97F4A7C15)

	rows := make([]raptorEq, 0, totalL)
	rows = appendPreCodeRows(rows, k, sLDPC, hHDPC, symbolSize, effSeed)
	for esi := uint32(0); int(esi) < k; esi++ {
		coeffs := buildEncodingRowCoeffs(esi, k, wLT, totalL, effSeed)
		rhs := make([]byte, symbolSize)
		copy(rhs, source[esi])
		rows = append(rows, raptorEq{coeffs: coeffs, rhs: rhs})
	}

	inter, _, _, _, err := solvePeelingAndInactivationGF256(rows, totalL, wLT, symbolSize)
	if err != nil {
		return 0, nil, err
	}
	return nonce, inter, nil
}

// appendPreCodeRows constructs the S sparse Gallager/circulant LDPC rows and H dense GF(256)
// Vandermonde/Cauchy HDPC rows with zero right-hand sides (A_precode * C = 0).
func appendPreCodeRows(rows []raptorEq, k, sLDPC, hHDPC, symbolSize int, effSeed uint64) []raptorEq {
	wLT := k + sLDPC
	totalL := wLT + hHDPC

	// 1. S LDPC Parity-Check Rows:
	//    Each column j in [0, K) connects to 3 distinct rows in [0, S) with GF(256) weights,
	//    and columns [K, K+S) form an invertible bidiagonal staircase.
	for r := 0; r < sLDPC; r++ {
		coeffs := make([]uint8, totalL)
		coeffs[k+r] = 1
		if r > 0 {
			coeffs[k+r-1] = gf256Exp[(r*7+1)%255]
		}
		rows = append(rows, raptorEq{
			coeffs: coeffs,
			rhs:    make([]byte, symbolSize),
		})
	}
	baseIdx := len(rows) - sLDPC
	for j := 0; j < k; j++ {
		rng := newSplitMix64(effSeed ^ uint64(j+1)*0xBF58476D1CE4E5B9)
		r0 := j % sLDPC
		step1 := 1 + int(rng.nextUint64()%uint64(max(1, sLDPC-1)))
		r1 := (r0 + step1) % sLDPC
		step2 := 1 + int(rng.nextUint64()%uint64(max(1, sLDPC-2)))
		r2 := (r1 + step2) % sLDPC
		if r2 == r0 {
			r2 = (r2 + 1) % sLDPC
		}
		rows[baseIdx+r0].coeffs[j] ^= 1
		rows[baseIdx+r1].coeffs[j] ^= gf256Exp[(j*5+3)%254+1]
		rows[baseIdx+r2].coeffs[j] ^= gf256Exp[(j*11+9)%254+1]
	}

	// 2. H HDPC Parity-Check Rows over GF(256):
	//    Dense Vandermonde block V_{h,j} = g^((h+1)*(j+1) mod 255) over j in [0, W)
	//    plus identity I_H on permanently inactivated columns [W, L).
	for h := 0; h < hHDPC; h++ {
		coeffs := make([]uint8, totalL)
		for j := 0; j < wLT; j++ {
			exp := ((h + 1) * (j + 1)) % 255
			coeffs[j] = gf256Exp[exp]
		}
		coeffs[wLT+h] = 1
		rows = append(rows, raptorEq{
			coeffs: coeffs,
			rhs:    make([]byte, symbolSize),
		})
	}

	return rows
}

// sampleRaptorLTDegree samples from Shokrollahi's RaptorQ-style LT degree distribution
// tuned for sparse peeling over [0, W) when paired with permanent inactivation on [W, L).
func sampleRaptorLTDegree(u uint32, wLT int) int {
	// Cumulative probability table scaled to 1,000,000 (RFC 6330 Table 2 inspired):
	type degEntry struct {
		cdf uint32
		deg int
	}
	table := [...]degEntry{
		{52000, 1},
		{545000, 2},
		{710000, 3},
		{795000, 4},
		{850000, 5},
		{890000, 6},
		{920000, 7},
		{945000, 8},
		{968000, 10},
		{985000, 14},
		{1000000, 20},
	}
	val := u % 1000000
	deg := 2
	for _, e := range table {
		if val < e.cdf {
			deg = e.deg
			break
		}
	}
	if deg > wLT {
		deg = wLT
	}
	if deg < 1 {
		deg = 1
	}
	return deg
}

// buildEncodingRowCoeffs constructs the GF(256) row vector v(esi) in GF(256)^L for any ESI >= 0.
// Columns [0, W) receive sparse LT edges (with coefficient 1 on the primary edge for fast XOR peeling),
// while permanently inactivated columns [W, L) receive a GF(256) Cauchy-like tail ensuring full rank
// from any subset of K + 2 packets.
func buildEncodingRowCoeffs(esi uint32, k, wLT, totalL int, effSeed uint64) []uint8 {
	coeffs := make([]uint8, totalL)
	rng := newSplitMix64(effSeed ^ (uint64(esi)+1)*0x94D049BB133111EB)

	deg := sampleRaptorLTDegree(uint32(rng.nextUint64()), wLT)

	chosen := 0
	if int(esi) < k {
		// Anchor systematic row `esi` on column `esi` first so systematic subsets peel rapidly.
		coeffs[int(esi)] = 1
		chosen = 1
	}

	for chosen < deg {
		idx := int(rng.nextUint64() % uint64(wLT))
		if coeffs[idx] == 0 {
			if chosen == 0 {
				coeffs[idx] = 1
			} else {
				// Mix 1s (fast XOR) with occasional non-unit GF(256) scalars to prevent binary 4-cycle rank drops.
				if chosen <= 2 {
					coeffs[idx] = 1
				} else {
					coeffs[idx] = gf256Exp[int(rng.nextUint64()%254)+1]
				}
			}
			chosen++
		}
	}

	// Permanent-Inactivation (PI) tail across columns [W, L):
	// Since columns [W, L) are permanently inactivated from step 0 of decoding, populating them
	// adds zero active degree during Stage 1 sparse LT peeling while providing algebraic Cauchy/Vandermonde
	// independence over GF(256) in the compact Stage 2 core!
	hCount := totalL - wLT
	tagX := uint8((uint64(esi)*73 + (rng.nextUint64() & 0xFF)) & 0xFF)
	for h := 0; h < hCount; h++ {
		tagY := uint8((h*37 + 19) & 0xFF)
		denom := tagX ^ tagY
		if denom == 0 {
			coeffs[wLT+h] = gf256Exp[(int(esi)+h+1)%255]
		} else {
			coeffs[wLT+h] = gf256Inv(denom)
		}
	}

	return coeffs
}

// VerifyPreCodeConstraints checks algebraically that A * C == [0_S; 0_H; D_0..D_{K-1}] over GF(256).
func (c *SystematicRaptorCodec) VerifyPreCodeConstraints() bool {
	effSeed := c.Seed ^ (c.MatrixNonce * 0x9E3779B97F4A7C15)
	rows := make([]raptorEq, 0, c.L)
	rows = appendPreCodeRows(rows, c.K, c.S, c.H, c.SymbolSize, effSeed)
	for i := 0; i < c.S+c.H; i++ {
		got := evalLinearCombinationGF256(rows[i].coeffs, c.Intermediate, c.SymbolSize)
		for _, b := range got {
			if b != 0 {
				return false
			}
		}
	}
	for esi := uint32(0); int(esi) < c.K; esi++ {
		coeffs := buildEncodingRowCoeffs(esi, c.K, c.W, c.L, effSeed)
		got := evalLinearCombinationGF256(coeffs, c.Intermediate, c.SymbolSize)
		for b := 0; b < c.SymbolSize; b++ {
			if got[b] != c.SourceSymbols[esi][b] {
				return false
			}
		}
	}
	return true
}

func evalLinearCombinationGF256(coeffs []uint8, symbols [][]byte, symbolSize int) []byte {
	out := make([]byte, symbolSize)
	for col, coeff := range coeffs {
		if coeff != 0 {
			gf256AddMulBytes(out, symbols[col], coeff)
		}
	}
	return out
}

// EncodeSymbol emits the systematic source packet when esi < K or generates an arbitrary rateless
// repair packet when esi >= K via v(esi) * C over GF(256).
func (c *SystematicRaptorCodec) EncodeSymbol(esi uint32) RaptorPacket {
	if int(esi) < c.K {
		payload := make([]byte, c.SymbolSize)
		copy(payload, c.SourceSymbols[esi])
		return RaptorPacket{
			ESI:          esi,
			IsSystematic: true,
			K:            c.K,
			SymbolSize:   c.SymbolSize,
			OrigLen:      c.OrigLen,
			Payload:      payload,
		}
	}

	effSeed := c.Seed ^ (c.MatrixNonce * 0x9E3779B97F4A7C15)
	coeffs := buildEncodingRowCoeffs(esi, c.K, c.W, c.L, effSeed)
	payload := evalLinearCombinationGF256(coeffs, c.Intermediate, c.SymbolSize)
	return RaptorPacket{
		ESI:          esi,
		IsSystematic: false,
		K:            c.K,
		SymbolSize:   c.SymbolSize,
		OrigLen:      c.OrigLen,
		Payload:      payload,
	}
}

// EncodeSourceAndRepair emits all K systematic source packets (ESI 0..K-1) followed by
// repairCount rateless repair packets (ESI K..K+repairCount-1).
func (c *SystematicRaptorCodec) EncodeSourceAndRepair(repairCount int) []RaptorPacket {
	if repairCount < 0 {
		repairCount = 0
	}
	total := c.K + repairCount
	packets := make([]RaptorPacket, total)
	for i := 0; i < total; i++ {
		packets[i] = c.EncodeSymbol(uint32(i))
	}
	return packets
}

// DecodeFromPackets reconstructs the original payload from any sufficient subset of received
// RaptorPackets using ONLY packet metadata and c.Config (never accessing encoder-side source symbols).
func (c *SystematicRaptorCodec) DecodeFromPackets(packets []RaptorPacket) ([]byte, error) {
	out, _, err := DecodeFromPacketsWithStats(packets, c.Config)
	return out, err
}

// DecodeWithStats reconstructs the original payload and returns peeling/inactivation metrics.
func (c *SystematicRaptorCodec) DecodeWithStats(packets []RaptorPacket) ([]byte, RaptorDecodeStats, error) {
	return DecodeFromPacketsWithStats(packets, c.Config)
}

// DecodeFromPackets reconstructs the original payload on an independent receiver given received
// RaptorPackets and optional RaptorConfig.
func DecodeFromPackets(packets []RaptorPacket, cfg ...RaptorConfig) ([]byte, error) {
	var rc RaptorConfig
	if len(cfg) > 0 {
		rc = cfg[0]
	}
	out, _, err := DecodeFromPacketsWithStats(packets, rc)
	return out, err
}

// DecodeFromPacketsWithStats performs standalone systematic bypass + peeling + permanent-inactivation
// GF(256) Gaussian elimination to recover the exact original payload bytes.
func DecodeFromPacketsWithStats(packets []RaptorPacket, cfg RaptorConfig) ([]byte, RaptorDecodeStats, error) {
	initGF256Tables()
	if len(packets) == 0 {
		return nil, RaptorDecodeStats{}, ErrInsufficientRaptorPackets
	}

	k := packets[0].K
	symSize := packets[0].SymbolSize
	origLen := packets[0].OrigLen
	if k <= 0 || symSize <= 0 || origLen <= 0 {
		return nil, RaptorDecodeStats{}, ErrInvalidPayload
	}

	cfg.SymbolSize = symSize
	_, sLDPC, hHDPC, seed := normalizeRaptorConfig(k, cfg)
	wLT := k + sLDPC
	totalL := wLT + hHDPC

	// Deduplicate packets by ESI and check if all K systematic packets arrived intact (zero-solve fast path!).
	seenESI := make(map[uint32]bool, len(packets))
	unique := make([]RaptorPacket, 0, len(packets))
	sysReceived := make([][]byte, k)
	sysCount := 0

	for _, pkt := range packets {
		if pkt.K != k || pkt.SymbolSize != symSize || pkt.OrigLen != origLen || len(pkt.Payload) != symSize {
			return nil, RaptorDecodeStats{}, ErrMismatchedRaptorPacket
		}
		if seenESI[pkt.ESI] {
			continue
		}
		seenESI[pkt.ESI] = true
		unique = append(unique, pkt)
		if int(pkt.ESI) < k {
			sysReceived[pkt.ESI] = pkt.Payload
			sysCount++
		}
	}

	stats := RaptorDecodeStats{
		SourceSymbolsK:        k,
		IntermediateSymbolsL:  totalL,
		LDPCSymbolsS:          sLDPC,
		HDPCSymbolsH:          hHDPC,
		PacketsReceived:       len(unique),
		SystematicDirectCount: sysCount,
		PermanentInactivated:  hHDPC,
	}

	if len(unique) < k {
		return nil, stats, ErrInsufficientRaptorPackets
	}

	// Fast path: if all K systematic source symbols arrived without loss, reassemble in O(K)!
	if sysCount == k {
		out := make([]byte, 0, k*symSize)
		for i := 0; i < k; i++ {
			out = append(out, sysReceived[i]...)
		}
		if len(out) > origLen {
			out = out[:origLen]
		}
		return out, stats, nil
	}

	nonce := resolveMatrixNonce(k, sLDPC, hHDPC, seed)
	effSeed := seed ^ (nonce * 0x9E3779B97F4A7C15)

	rows := make([]raptorEq, 0, sLDPC+hHDPC+len(unique))
	rows = appendPreCodeRows(rows, k, sLDPC, hHDPC, symSize, effSeed)
	for _, pkt := range unique {
		coeffs := buildEncodingRowCoeffs(pkt.ESI, k, wLT, totalL, effSeed)
		rhs := make([]byte, symSize)
		copy(rhs, pkt.Payload)
		rows = append(rows, raptorEq{coeffs: coeffs, rhs: rhs})
	}

	inter, peeled, dynInact, gaussOps, err := solvePeelingAndInactivationGF256(rows, totalL, wLT, symSize)
	if err != nil {
		return nil, stats, err
	}
	stats.PeeledSymbols = peeled
	stats.DynamicInactivated = dynInact
	stats.GF256GaussElimOps = gaussOps

	// Reconstruct any missing systematic source symbol D[i] = v(i) * C (received systematic symbols copy directly).
	out := make([]byte, 0, k*symSize)
	for i := 0; i < k; i++ {
		if sysReceived[i] != nil {
			out = append(out, sysReceived[i]...)
			continue
		}
		coeffs := buildEncodingRowCoeffs(uint32(i), k, wLT, totalL, effSeed)
		recSym := evalLinearCombinationGF256(coeffs, inter, symSize)
		out = append(out, recSym...)
	}
	if len(out) > origLen {
		out = out[:origLen]
	}
	return out, stats, nil
}

type raptorEq struct {
	coeffs []uint8
	rhs    []byte
}

type peelStep struct {
	col    int
	rowIdx int
}

// solvePeelingAndInactivationGF256 solves M >= L linear equations over GF(256) using:
//  1. Permanent inactivation of dense PI/HDPC columns [wLT .. L-1]
//  2. Greedy belief-propagation peeling on sparse LT columns [0 .. wLT-1] + dynamic inactivation on stalls
//  3. Dense GF(256) Gauss-Jordan elimination on the compact inactivated core
//  4. Reverse-order back-substitution to recover all L intermediate symbols.
func solvePeelingAndInactivationGF256(
	rows []raptorEq,
	totalL, wLT, symbolSize int,
) (symbols [][]byte, peeledCount, dynamicInact, gaussOps int, err error) {
	if len(rows) < totalL {
		return nil, 0, 0, 0, ErrIncompleteDecoding
	}

	peeled := make([]bool, totalL)
	inactivated := make([]bool, totalL)
	inactCount := 0
	for c := wLT; c < totalL; c++ {
		inactivated[c] = true
		inactCount++
	}

	rowUsed := make([]bool, len(rows))
	peelHistory := make([]peelStep, 0, wLT)

	// Stage 1: Iterative sparse peeling with dynamic column inactivation
	for peeledCount+inactCount < totalL {
		progressed := false
		for r := range rows {
			if rowUsed[r] {
				continue
			}
			activeDeg := 0
			pivCol := -1
			for c := 0; c < wLT; c++ {
				if !peeled[c] && !inactivated[c] && rows[r].coeffs[c] != 0 {
					activeDeg++
					pivCol = c
					if activeDeg > 1 {
						break
					}
				}
			}
			if activeDeg == 1 {
				pivVal := rows[r].coeffs[pivCol]
				if pivVal != 1 {
					inv := gf256Inv(pivVal)
					for c := 0; c < totalL; c++ {
						if rows[r].coeffs[c] != 0 {
							rows[r].coeffs[c] = gf256Mul(rows[r].coeffs[c], inv)
						}
					}
					gf256ScaleBytes(rows[r].rhs, inv)
				}

				rowUsed[r] = true
				peeled[pivCol] = true
				peeledCount++
				peelHistory = append(peelHistory, peelStep{col: pivCol, rowIdx: r})
				progressed = true

				// Eliminate pivCol from all remaining unused rows
				for other := range rows {
					if rowUsed[other] {
						continue
					}
					f := rows[other].coeffs[pivCol]
					if f == 0 {
						continue
					}
					if f == 1 {
						for c := 0; c < totalL; c++ {
							rows[other].coeffs[c] ^= rows[r].coeffs[c]
						}
					} else {
						logF := int(gf256Log[f])
						for c := 0; c < totalL; c++ {
							rc := rows[r].coeffs[c]
							if rc != 0 {
								rows[other].coeffs[c] ^= gf256Exp[int(gf256Log[rc])+logF]
							}
						}
					}
					gf256AddMulBytes(rows[other].rhs, rows[r].rhs, f)
				}
			}
		}

		if progressed {
			continue
		}

		// Ripple stalled before all active LT columns were peeled: dynamically inactivate
		// the active column participating in the highest number of remaining unused equations.
		bestCol := -1
		bestWeight := 0
		for c := 0; c < wLT; c++ {
			if peeled[c] || inactivated[c] {
				continue
			}
			w := 0
			for r := range rows {
				if !rowUsed[r] && rows[r].coeffs[c] != 0 {
					w++
				}
			}
			if w > bestWeight {
				bestWeight = w
				bestCol = c
			}
		}
		if bestCol == -1 || bestWeight == 0 {
			return nil, peeledCount, dynamicInact, 0, ErrIncompleteDecoding
		}
		inactivated[bestCol] = true
		inactCount++
		dynamicInact++
	}

	// Stage 2: Exact GF(256) Gaussian elimination on the compact inactivated column core
	inactCols := make([]int, 0, inactCount)
	for c := 0; c < totalL; c++ {
		if inactivated[c] {
			inactCols = append(inactCols, c)
		}
	}

	coreRows := make([]raptorEq, 0, len(rows)-len(peelHistory))
	for r := range rows {
		if rowUsed[r] {
			continue
		}
		nonZero := false
		compact := make([]uint8, inactCount)
		for ic, origCol := range inactCols {
			v := rows[r].coeffs[origCol]
			if v != 0 {
				compact[ic] = v
				nonZero = true
			}
		}
		if nonZero {
			coreRows = append(coreRows, raptorEq{
				coeffs: compact,
				rhs:    rows[r].rhs,
			})
		}
	}

	if len(coreRows) < inactCount {
		return nil, peeledCount, dynamicInact, 0, ErrIncompleteDecoding
	}

	pivRow := 0
	for col := 0; col < inactCount; col++ {
		sel := -1
		for r := pivRow; r < len(coreRows); r++ {
			if coreRows[r].coeffs[col] != 0 {
				sel = r
				break
			}
		}
		if sel == -1 {
			return nil, peeledCount, dynamicInact, gaussOps, ErrIncompleteDecoding
		}
		coreRows[pivRow], coreRows[sel] = coreRows[sel], coreRows[pivRow]

		pivVal := coreRows[pivRow].coeffs[col]
		if pivVal != 1 {
			inv := gf256Inv(pivVal)
			for c := col; c < inactCount; c++ {
				if coreRows[pivRow].coeffs[c] != 0 {
					coreRows[pivRow].coeffs[c] = gf256Mul(coreRows[pivRow].coeffs[c], inv)
				}
			}
			gf256ScaleBytes(coreRows[pivRow].rhs, inv)
		}

		for r := 0; r < len(coreRows); r++ {
			if r == pivRow {
				continue
			}
			f := coreRows[r].coeffs[col]
			if f == 0 {
				continue
			}
			if f == 1 {
				for c := col; c < inactCount; c++ {
					coreRows[r].coeffs[c] ^= coreRows[pivRow].coeffs[c]
				}
			} else {
				logF := int(gf256Log[f])
				for c := col; c < inactCount; c++ {
					pv := coreRows[pivRow].coeffs[c]
					if pv != 0 {
						coreRows[r].coeffs[c] ^= gf256Exp[int(gf256Log[pv])+logF]
					}
				}
			}
			gf256AddMulBytes(coreRows[r].rhs, coreRows[pivRow].rhs, f)
			gaussOps++
		}
		pivRow++
	}

	symbols = make([][]byte, totalL)
	for col, origCol := range inactCols {
		sym := make([]byte, symbolSize)
		copy(sym, coreRows[col].rhs)
		symbols[origCol] = sym
	}

	// Stage 3: Back-substitute peeled columns in reverse peeling order
	for i := len(peelHistory) - 1; i >= 0; i-- {
		step := peelHistory[i]
		eq := rows[step.rowIdx]
		sym := make([]byte, symbolSize)
		copy(sym, eq.rhs)
		for c := 0; c < totalL; c++ {
			if c == step.col {
				continue
			}
			f := eq.coeffs[c]
			if f != 0 {
				gf256AddMulBytes(sym, symbols[c], f)
			}
		}
		symbols[step.col] = sym
	}

	return symbols, peeledCount, dynamicInact, gaussOps, nil
}
