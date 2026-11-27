package erasure

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
)

// Version identifies the semantic version of github.com/ericsonweah/rawgo/primitives/erasure.
const Version = "v0.2.0"

var (
	// ErrInvalidShardLayout is returned when shard slices have mismatched lengths or invalid counts.
	ErrInvalidShardLayout = errors.New("erasure: invalid shard slice count or mismatched shard byte lengths")
	// ErrInvalidLRCConfig is returned when (k, l, g) LRC parameters are out of GF(2^8) bounds.
	ErrInvalidLRCConfig = errors.New("erasure: invalid LRC (k, l, g) configuration; require k >= 2, 1 <= l <= k, g >= 1, k+g <= 256")
	// ErrUncorrectableSilentCorruption is returned when silent bit-rot affects too many shards to locate/repair.
	ErrUncorrectableSilentCorruption = errors.New("erasure: uncorrectable multi-shard silent corruption")
)

// Precomputed 256x256 GF(2^8) multiplication table (64 KiB) and Castagnoli CRC32C table
// enabling 0 allocs/op inner row-XOR / Galois-multiply loops.
var (
	gfMulTable  [256][256]byte
	crc32cTable = crc32.MakeTable(crc32.Castagnoli)
)

func init() {
	// Ensure gfExp/gfLog are initialized even regardless of file init order within package erasure.
	x := 1
	var expLocal [512]byte
	var logLocal [256]byte
	for i := 0; i < 255; i++ {
		expLocal[i] = byte(x)
		expLocal[i+255] = byte(x)
		logLocal[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for a := 1; a < 256; a++ {
		la := int(logLocal[a])
		for b := 1; b < 256; b++ {
			gfMulTable[a][b] = expLocal[la+int(logLocal[b])]
		}
	}
}

// gfMulSliceSet computes dst[i] = GF256Mul(coeff, src[i]) across len(dst) bytes with 0 allocs/op.
func gfMulSliceSet(dst, src []byte, coeff byte) {
	n := len(dst)
	if n == 0 {
		return
	}
	if coeff == 0 {
		clear(dst)
		return
	}
	if coeff == 1 {
		copy(dst, src[:n])
		return
	}
	_ = src[n-1]
	tbl := &gfMulTable[coeff]
	i := 0
	for ; i+8 <= n; i += 8 {
		dst[i+0] = tbl[src[i+0]]
		dst[i+1] = tbl[src[i+1]]
		dst[i+2] = tbl[src[i+2]]
		dst[i+3] = tbl[src[i+3]]
		dst[i+4] = tbl[src[i+4]]
		dst[i+5] = tbl[src[i+5]]
		dst[i+6] = tbl[src[i+6]]
		dst[i+7] = tbl[src[i+7]]
	}
	for ; i < n; i++ {
		dst[i] = tbl[src[i]]
	}
}

// gfMulSliceXOR computes dst[i] ^= GF256Mul(coeff, src[i]) across len(dst) bytes with 0 allocs/op.
func gfMulSliceXOR(dst, src []byte, coeff byte) {
	n := len(dst)
	if coeff == 0 || n == 0 {
		return
	}
	_ = src[n-1]
	if coeff == 1 {
		xorSliceInto(dst, src)
		return
	}
	tbl := &gfMulTable[coeff]
	i := 0
	for ; i+8 <= n; i += 8 {
		dst[i+0] ^= tbl[src[i+0]]
		dst[i+1] ^= tbl[src[i+1]]
		dst[i+2] ^= tbl[src[i+2]]
		dst[i+3] ^= tbl[src[i+3]]
		dst[i+4] ^= tbl[src[i+4]]
		dst[i+5] ^= tbl[src[i+5]]
		dst[i+6] ^= tbl[src[i+6]]
		dst[i+7] ^= tbl[src[i+7]]
	}
	for ; i < n; i++ {
		dst[i] ^= tbl[src[i]]
	}
}

func xorSliceInto(dst, src []byte) {
	n := len(dst)
	if n == 0 {
		return
	}
	_ = src[n-1]
	i := 0
	for ; i+8 <= n; i += 8 {
		dst[i+0] ^= src[i+0]
		dst[i+1] ^= src[i+1]
		dst[i+2] ^= src[i+2]
		dst[i+3] ^= src[i+3]
		dst[i+4] ^= src[i+4]
		dst[i+5] ^= src[i+5]
		dst[i+6] ^= src[i+6]
		dst[i+7] ^= src[i+7]
	}
	for ; i < n; i++ {
		dst[i] ^= src[i]
	}
}

func applyLinearRow(dst []byte, coeffRow []byte, srcShards [][]byte) {
	first := true
	for cIdx, coeff := range coeffRow {
		if coeff == 0 {
			continue
		}
		if first {
			gfMulSliceSet(dst, srcShards[cIdx], coeff)
			first = false
		} else {
			gfMulSliceXOR(dst, srcShards[cIdx], coeff)
		}
	}
	if first {
		clear(dst)
	}
}

// CauchyRSCodec implements a high-throughput systematic [I_k | C_{m x k}] Cauchy Reed-Solomon
// (k, m) MDS erasure codec over GF(2^8) using precomputed 256-byte multiplication tables.
type CauchyRSCodec struct {
	k      int
	m      int
	genMat *Matrix // (k+m) x k systematic [I_k | C_{m x k}] matrix
}

// NewCauchyRSCodec constructs a systematic [I_k | C_{m x k}] Cauchy Reed-Solomon codec over GF(2^8)
// where C[i, j] = 1 / (x_i xor y_j) with disjoint y_j = j (0..k-1) and x_i = k+i (0..m-1).
// Every square submatrix of C (and of [I_k | C]) is guaranteed invertible (MDS).
func NewCauchyRSCodec(k, m int) (*CauchyRSCodec, error) {
	if k < 1 || m < 1 || k+m > 256 {
		return nil, ErrInvalidShardConfig
	}
	mat := NewMatrix(k+m, k)
	for d := 0; d < k; d++ {
		mat.Data[d][d] = 1
	}
	for p := 0; p < m; p++ {
		xi := byte(k + p)
		for d := 0; d < k; d++ {
			yj := byte(d)
			inv, err := GF256Inv(xi ^ yj)
			if err != nil {
				return nil, err
			}
			mat.Data[k+p][d] = inv
		}
	}
	return &CauchyRSCodec{
		k:      k,
		m:      m,
		genMat: mat,
	}, nil
}

// DataShards returns k.
func (c *CauchyRSCodec) DataShards() int { return c.k }

// ParityShards returns m.
func (c *CauchyRSCodec) ParityShards() int { return c.m }

// TotalShards returns k + m.
func (c *CauchyRSCodec) TotalShards() int { return c.k + c.m }

// GeneratorMatrix returns a clone of the systematic (k+m) x k [I_k | C_{m x k}] matrix.
func (c *CauchyRSCodec) GeneratorMatrix() *Matrix { return c.genMat.Clone() }

// EncodeShards computes the m Cauchy parity shards shards[k .. k+m-1] from systematic data shards
// shards[0 .. k-1]. When parity slices are pre-allocated to shardSize, EncodeShards runs with 0 allocs/op.
func (c *CauchyRSCodec) EncodeShards(shards [][]byte) error {
	total := c.k + c.m
	if len(shards) != total {
		return ErrInvalidShardLayout
	}
	shardSize := len(shards[0])
	if shardSize == 0 {
		return ErrInvalidShardLayout
	}
	for d := 1; d < c.k; d++ {
		if len(shards[d]) != shardSize {
			return ErrInvalidShardLayout
		}
	}
	for p := 0; p < c.m; p++ {
		idx := c.k + p
		if shards[idx] == nil {
			shards[idx] = make([]byte, shardSize)
		} else if len(shards[idx]) != shardSize {
			return ErrInvalidShardLayout
		}
		row := c.genMat.Data[idx]
		// In a Cauchy matrix, every entry row[d] = 1/(x_p ^ y_d) is strictly non-zero!
		gfMulSliceSet(shards[idx], shards[0], row[0])
		for d := 1; d < c.k; d++ {
			gfMulSliceXOR(shards[idx], shards[d], row[d])
		}
	}
	return nil
}

// invertSmallStack inverts a k x k submatrix of genMat selected by rowIdx[0..k-1] entirely on the
// stack for k <= 32 (avoiding all heap allocations on the reconstruction hot path!).
func invertStack32(genData [][]byte, rowIdx *[32]int, k int, invOut *[32][32]byte) bool {
	var work [32][64]byte
	twoK := 2 * k
	for r := 0; r < k; r++ {
		srcRow := genData[rowIdx[r]]
		for c := 0; c < k; c++ {
			work[r][c] = srcRow[c]
		}
		work[r][k+r] = 1
	}

	for col := 0; col < k; col++ {
		piv := -1
		for r := col; r < k; r++ {
			if work[r][col] != 0 {
				piv = r
				break
			}
		}
		if piv < 0 {
			return false
		}
		if piv != col {
			work[col], work[piv] = work[piv], work[col]
		}
		pivVal := work[col][col]
		if pivVal != 1 {
			invPiv, err := GF256Inv(pivVal)
			if err != nil {
				return false
			}
			mulTbl := &gfMulTable[invPiv]
			for c := 0; c < twoK; c++ {
				work[col][c] = mulTbl[work[col][c]]
			}
		}
		for r := 0; r < k; r++ {
			if r == col {
				continue
			}
			factor := work[r][col]
			if factor != 0 {
				mulTbl := &gfMulTable[factor]
				for c := 0; c < twoK; c++ {
					work[r][c] ^= mulTbl[work[col][c]]
				}
			}
		}
	}
	for r := 0; r < k; r++ {
		for c := 0; c < k; c++ {
			invOut[r][c] = work[r][k+c]
		}
	}
	return true
}

func validatePresentShards(shards [][]byte, present []bool, total int) (int, int, error) {
	if len(shards) != total || len(present) != total {
		return 0, 0, ErrInvalidShardLayout
	}
	shardSize := 0
	healthyCount := 0
	for i := 0; i < total; i++ {
		if present[i] {
			if len(shards[i]) == 0 {
				return 0, 0, ErrInvalidShardLayout
			}
			if shardSize == 0 {
				shardSize = len(shards[i])
			} else if len(shards[i]) != shardSize {
				return 0, 0, ErrInvalidShardLayout
			}
			healthyCount++
		}
	}
	return shardSize, healthyCount, nil
}

// ReconstructDataOnly reconstructs any missing data shards (indices 0 .. k-1 where !present[d])
// while completely skipping parity shard regeneration when only data shards are needed.
// Runs with 0 allocs/op when k <= 32 and missing shard buffers are pre-allocated.
func (c *CauchyRSCodec) ReconstructDataOnly(shards [][]byte, present []bool) error {
	total := c.k + c.m
	shardSize, healthyCount, err := validatePresentShards(shards, present, total)
	if err != nil {
		return err
	}
	if healthyCount < c.k {
		return fmt.Errorf("%w: have %d healthy shards, need %d", ErrTooManyMissingShards, healthyCount, c.k)
	}

	missingData := false
	for d := 0; d < c.k; d++ {
		if !present[d] {
			missingData = true
			if shards[d] == nil {
				shards[d] = make([]byte, shardSize)
			} else if len(shards[d]) != shardSize {
				return ErrInvalidShardLayout
			}
		}
	}
	if !missingData {
		return nil
	}

	if c.k <= 32 {
		var survIdx [32]int
		sCount := 0
		for i := 0; i < total && sCount < c.k; i++ {
			if present[i] {
				survIdx[sCount] = i
				sCount++
			}
		}
		var inv [32][32]byte
		if !invertStack32(c.genMat.Data, &survIdx, c.k, &inv) {
			return ErrSingularMatrix
		}
		for d := 0; d < c.k; d++ {
			if present[d] {
				continue
			}
			dst := shards[d]
			first := true
			for s := 0; s < c.k; s++ {
				coeff := inv[d][s]
				if coeff == 0 {
					continue
				}
				src := shards[survIdx[s]]
				if first {
					gfMulSliceSet(dst, src, coeff)
					first = false
				} else {
					gfMulSliceXOR(dst, src, coeff)
				}
			}
			if first {
				clear(dst)
			}
		}
		return nil
	}

	survIndices := make([]int, 0, c.k)
	survShards := make([][]byte, 0, c.k)
	for i := 0; i < total && len(survIndices) < c.k; i++ {
		if present[i] {
			survIndices = append(survIndices, i)
			survShards = append(survShards, shards[i])
		}
	}
	decodeMat, err := c.genMat.SubMatrixRows(survIndices).Invert()
	if err != nil {
		return err
	}
	for d := 0; d < c.k; d++ {
		if present[d] {
			continue
		}
		applyLinearRow(shards[d], decodeMat.Data[d], survShards)
	}
	return nil
}

// ReconstructMissingShards reconstructs all missing data AND parity shards (!present[i]).
// Runs with 0 allocs/op when k <= 32 and missing shard buffers are pre-allocated.
func (c *CauchyRSCodec) ReconstructMissingShards(shards [][]byte, present []bool) error {
	total := c.k + c.m
	shardSize, healthyCount, err := validatePresentShards(shards, present, total)
	if err != nil {
		return err
	}
	if healthyCount < c.k {
		return fmt.Errorf("%w: have %d healthy shards, need %d", ErrTooManyMissingShards, healthyCount, c.k)
	}
	if err := c.ReconstructDataOnly(shards, present); err != nil {
		return err
	}
	for p := 0; p < c.m; p++ {
		idx := c.k + p
		if present[idx] {
			continue
		}
		if shards[idx] == nil {
			shards[idx] = make([]byte, shardSize)
		} else if len(shards[idx]) != shardSize {
			return ErrInvalidShardLayout
		}
		row := c.genMat.Data[idx]
		gfMulSliceSet(shards[idx], shards[0], row[0])
		for d := 1; d < c.k; d++ {
			gfMulSliceXOR(shards[idx], shards[d], row[d])
		}
	}
	return nil
}

// LRCCodec implements Azure-style Local Reconstruction Codes LRC(k, l, g) over GF(2^8):
//   - Shards 0 .. k-1:         k systematic data shards partitioned into l local groups (size O(k/l))
//   - Shards k .. k+l-1:       l local XOR parity shards (single-failure repair reads only O(k/l) shards!)
//   - Shards k+l .. k+l+g-1:   g global Cauchy parity shards surviving ANY g + 1 arbitrary shard failures!
type LRCCodec struct {
	k          int
	l          int
	g          int
	groups     [][]int // l disjoint data shard index slices
	groupOf    []int   // data shard index -> group index (0 .. l-1)
	genMat     *Matrix // (k + l + g) x k generator matrix over GF(2^8)
}

// NewLRCCodec constructs an Azure-style LRC(k, l, g) codec over GF(2^8).
func NewLRCCodec(k, l, g int) (*LRCCodec, error) {
	if k < 2 || l < 1 || l > k || g < 1 || k+g > 256 {
		return nil, ErrInvalidLRCConfig
	}
	total := k + l + g
	mat := NewMatrix(total, k)
	for d := 0; d < k; d++ {
		mat.Data[d][d] = 1
	}

	groups := make([][]int, l)
	groupOf := make([]int, k)
	baseSize := k / l
	rem := k % l
	cursor := 0
	for grp := 0; grp < l; grp++ {
		sz := baseSize
		if grp < rem {
			sz++
		}
		members := make([]int, sz)
		for j := 0; j < sz; j++ {
			dIdx := cursor + j
			members[j] = dIdx
			groupOf[dIdx] = grp
			mat.Data[k+grp][dIdx] = 1 // local XOR parity row
		}
		groups[grp] = members
		cursor += sz
	}

	// Global Cauchy parity rows: C[p, d] = 1 / (x_p ^ y_d) with y_d = d, x_p = k + p.
	// Combined with local [1, 1, ..., 1] parity rows, extended Cauchy determinants guarantee
	// full column rank k across EVERY pattern of up to g + 1 arbitrary shard erasures!
	for p := 0; p < g; p++ {
		xp := byte(k + p)
		for d := 0; d < k; d++ {
			yd := byte(d)
			inv, err := GF256Inv(xp ^ yd)
			if err != nil {
				return nil, err
			}
			mat.Data[k+l+p][d] = inv
		}
	}

	return &LRCCodec{
		k:       k,
		l:       l,
		g:       g,
		groups:  groups,
		groupOf: groupOf,
		genMat:  mat,
	}, nil
}

// DataShards returns k.
func (c *LRCCodec) DataShards() int { return c.k }

// LocalGroups returns l (number of local parity groups).
func (c *LRCCodec) LocalGroups() int { return c.l }

// GlobalParityShards returns g (number of global Cauchy parity shards).
func (c *LRCCodec) GlobalParityShards() int { return c.g }

// TotalShards returns k + l + g.
func (c *LRCCodec) TotalShards() int { return c.k + c.l + c.g }

// MaxArbitraryFailuresGuaranteed returns g + 1 (minimum distance d = g + 2 -> tolerates any g + 1 erasures).
func (c *LRCCodec) MaxArbitraryFailuresGuaranteed() int { return c.g + 1 }

// GroupMembers returns a copy of the data shard indices belonging to local group grp (0 <= grp < l).
func (c *LRCCodec) GroupMembers(grp int) []int {
	if grp < 0 || grp >= c.l {
		return nil
	}
	out := make([]int, len(c.groups[grp]))
	copy(out, c.groups[grp])
	return out
}

// EncodeShards computes the l local XOR parity shards (indices k .. k+l-1) and g global Cauchy
// parity shards (indices k+l .. k+l+g-1) from shards[0 .. k-1].
func (c *LRCCodec) EncodeShards(shards [][]byte) error {
	total := c.TotalShards()
	if len(shards) != total {
		return ErrInvalidShardLayout
	}
	shardSize := len(shards[0])
	if shardSize == 0 {
		return ErrInvalidShardLayout
	}
	for d := 1; d < c.k; d++ {
		if len(shards[d]) != shardSize {
			return ErrInvalidShardLayout
		}
	}

	// 1. Local group XOR parities (O(k/l) XORs per group)
	for grp := 0; grp < c.l; grp++ {
		lIdx := c.k + grp
		if shards[lIdx] == nil {
			shards[lIdx] = make([]byte, shardSize)
		} else if len(shards[lIdx]) != shardSize {
			return ErrInvalidShardLayout
		}
		members := c.groups[grp]
		copy(shards[lIdx], shards[members[0]])
		for _, mIdx := range members[1:] {
			xorSliceInto(shards[lIdx], shards[mIdx])
		}
	}

	// 2. Global Cauchy parities
	for p := 0; p < c.g; p++ {
		gIdx := c.k + c.l + p
		if shards[gIdx] == nil {
			shards[gIdx] = make([]byte, shardSize)
		} else if len(shards[gIdx]) != shardSize {
			return ErrInvalidShardLayout
		}
		row := c.genMat.Data[gIdx]
		gfMulSliceSet(shards[gIdx], shards[0], row[0])
		for d := 1; d < c.k; d++ {
			gfMulSliceXOR(shards[gIdx], shards[d], row[d])
		}
	}
	return nil
}

// RepairSingleShardLocal repairs a single erased/failed shard failedIdx in-place and returns the
// exact sorted indices of surviving shards read during the repair.
// For any data shard (0..k-1) or local parity shard (k..k+l-1), ONLY O(k/l) local-group peers are read!
func (c *LRCCodec) RepairSingleShardLocal(shards [][]byte, failedIdx int) ([]int, error) {
	total := c.TotalShards()
	if len(shards) != total || failedIdx < 0 || failedIdx >= total {
		return nil, ErrInvalidShardLayout
	}

	shardSize := 0
	for i := 0; i < total; i++ {
		if i == failedIdx {
			continue
		}
		if len(shards[i]) > 0 {
			shardSize = len(shards[i])
			break
		}
	}
	if shardSize == 0 {
		return nil, ErrInvalidShardLayout
	}
	if shards[failedIdx] == nil {
		shards[failedIdx] = make([]byte, shardSize)
	} else if len(shards[failedIdx]) != shardSize {
		return nil, ErrInvalidShardLayout
	}

	// Case 1: Data shard in local group grp -> read (|G_grp|-1) peer data shards + local parity k+grp!
	if failedIdx < c.k {
		grp := c.groupOf[failedIdx]
		members := c.groups[grp]
		localParityIdx := c.k + grp
		reads := make([]int, 0, len(members))
		for _, mIdx := range members {
			if mIdx == failedIdx {
				continue
			}
			if len(shards[mIdx]) != shardSize {
				return nil, ErrTooManyMissingShards
			}
			reads = append(reads, mIdx)
		}
		if len(shards[localParityIdx]) != shardSize {
			return nil, ErrTooManyMissingShards
		}
		reads = append(reads, localParityIdx)

		copy(shards[failedIdx], shards[reads[0]])
		for _, rIdx := range reads[1:] {
			xorSliceInto(shards[failedIdx], shards[rIdx])
		}
		return reads, nil
	}

	// Case 2: Local parity shard k+grp -> read ONLY the |G_grp| = O(k/l) data shards in group grp!
	if failedIdx < c.k+c.l {
		grp := failedIdx - c.k
		members := c.groups[grp]
		reads := make([]int, len(members))
		copy(reads, members)
		for _, mIdx := range reads {
			if len(shards[mIdx]) != shardSize {
				return nil, ErrTooManyMissingShards
			}
		}
		copy(shards[failedIdx], shards[reads[0]])
		for _, mIdx := range reads[1:] {
			xorSliceInto(shards[failedIdx], shards[mIdx])
		}
		return reads, nil
	}

	// Case 3: Global Cauchy parity shard -> recompute from the k systematic data shards.
	reads := make([]int, c.k)
	for d := 0; d < c.k; d++ {
		if len(shards[d]) != shardSize {
			return nil, ErrTooManyMissingShards
		}
		reads[d] = d
	}
	row := c.genMat.Data[failedIdx]
	gfMulSliceSet(shards[failedIdx], shards[0], row[0])
	for d := 1; d < c.k; d++ {
		gfMulSliceXOR(shards[failedIdx], shards[d], row[d])
	}
	return reads, nil
}

// selectIndependentBasisRows selects k linearly independent surviving rows from genMat over GF(2^8)
// using Gaussian elimination so linearly dependent local parities never shadow global Cauchy parities.
func selectIndependentBasisRows(genMat *Matrix, survivorIndices []int, k int) ([]int, error) {
	if len(survivorIndices) < k {
		return nil, ErrTooManyMissingShards
	}
	sCount := len(survivorIndices)
	work := NewMatrix(sCount, k)
	origRowIdx := make([]int, sCount)
	for i, sIdx := range survivorIndices {
		copy(work.Data[i], genMat.Data[sIdx])
		origRowIdx[i] = sIdx
	}

	pivotRow := 0
	for col := 0; col < k && pivotRow < sCount; col++ {
		found := -1
		for r := pivotRow; r < sCount; r++ {
			if work.Data[r][col] != 0 {
				found = r
				break
			}
		}
		if found < 0 {
			return nil, ErrTooManyMissingShards
		}
		if found != pivotRow {
			work.Data[pivotRow], work.Data[found] = work.Data[found], work.Data[pivotRow]
			origRowIdx[pivotRow], origRowIdx[found] = origRowIdx[found], origRowIdx[pivotRow]
		}
		invPiv, err := GF256Inv(work.Data[pivotRow][col])
		if err != nil {
			return nil, err
		}
		for c := col; c < k; c++ {
			work.Data[pivotRow][c] = gfMulTable[invPiv][work.Data[pivotRow][c]]
		}
		for r := pivotRow + 1; r < sCount; r++ {
			f := work.Data[r][col]
			if f != 0 {
				for c := col; c < k; c++ {
					work.Data[r][c] ^= gfMulTable[f][work.Data[pivotRow][c]]
				}
			}
		}
		pivotRow++
	}
	if pivotRow < k {
		return nil, ErrTooManyMissingShards
	}
	return origRowIdx[:k], nil
}

// ReconstructShards reconstructs up to g + 1 arbitrary failed shards (and up to l + g recoverable
// multi-group failures) in-place, exploiting fast local XOR group recovery first and full-rank
// Gauss-Jordan decoding across surviving local + global Cauchy parities when needed.
func (c *LRCCodec) ReconstructShards(shards [][]byte, present []bool) error {
	total := c.TotalShards()
	shardSize, healthyCount, err := validatePresentShards(shards, present, total)
	if err != nil {
		return err
	}
	if healthyCount < c.k {
		return fmt.Errorf("%w: have %d healthy shards, need at least %d", ErrTooManyMissingShards, healthyCount, c.k)
	}

	avail := make([]bool, total)
	copy(avail, present)
	for i := 0; i < total; i++ {
		if !avail[i] {
			if shards[i] == nil {
				shards[i] = make([]byte, shardSize)
			} else if len(shards[i]) != shardSize {
				return ErrInvalidShardLayout
			}
		}
	}

	// Pass 1: Repair any local group that has only 1 missing shard via pure O(k/l) XOR!
	for grp := 0; grp < c.l; grp++ {
		missingCnt := 0
		missingShard := -1
		for _, mIdx := range c.groups[grp] {
			if !avail[mIdx] {
				missingCnt++
				missingShard = mIdx
			}
		}
		lIdx := c.k + grp
		if !avail[lIdx] {
			missingCnt++
			missingShard = lIdx
		}
		if missingCnt == 1 {
			if _, err := c.RepairSingleShardLocal(shards, missingShard); err != nil {
				return err
			}
			avail[missingShard] = true
		}
	}

	// Check if any data shards remain missing.
	needGlobal := false
	for d := 0; d < c.k; d++ {
		if !avail[d] {
			needGlobal = true
			break
		}
	}

	if needGlobal {
		var survivors []int
		for i := 0; i < total; i++ {
			if avail[i] {
				survivors = append(survivors, i)
			}
		}
		basisIndices, err := selectIndependentBasisRows(c.genMat, survivors, c.k)
		if err != nil {
			return fmt.Errorf("%w: surviving shards lack full column rank %d", ErrTooManyMissingShards, c.k)
		}
		decodeMat, err := c.genMat.SubMatrixRows(basisIndices).Invert()
		if err != nil {
			return err
		}
		basisShards := make([][]byte, c.k)
		for i, bIdx := range basisIndices {
			basisShards[i] = shards[bIdx]
		}
		for d := 0; d < c.k; d++ {
			if avail[d] {
				continue
			}
			applyLinearRow(shards[d], decodeMat.Data[d], basisShards)
			avail[d] = true
		}
	}

	// Regenerate any still-missing local or global parity shards from complete data shards.
	for grp := 0; grp < c.l; grp++ {
		lIdx := c.k + grp
		if !avail[lIdx] {
			members := c.groups[grp]
			copy(shards[lIdx], shards[members[0]])
			for _, mIdx := range members[1:] {
				xorSliceInto(shards[lIdx], shards[mIdx])
			}
			avail[lIdx] = true
		}
	}
	for p := 0; p < c.g; p++ {
		gIdx := c.k + c.l + p
		if !avail[gIdx] {
			row := c.genMat.Data[gIdx]
			gfMulSliceSet(shards[gIdx], shards[0], row[0])
			for d := 1; d < c.k; d++ {
				gfMulSliceXOR(shards[gIdx], shards[d], row[d])
			}
			avail[gIdx] = true
		}
	}
	return nil
}

// ShardIntegritySeal binds a shard to its Castagnoli CRC32C and SHA-256 integrity digests.
type ShardIntegritySeal struct {
	ShardIndex int      `json:"shard_index"`
	CRC32C     uint32   `json:"crc32c"`
	SHA256     [32]byte `json:"sha256"`
}

// ComputeShardSeal computes the Castagnoli CRC32C and SHA-256 integrity seal for data.
func ComputeShardSeal(index int, data []byte) ShardIntegritySeal {
	return ShardIntegritySeal{
		ShardIndex: index,
		CRC32C:     crc32.Checksum(data, crc32cTable),
		SHA256:     sha256.Sum256(data),
	}
}

// ComputeStripeSeals computes per-shard CRC32C + SHA-256 integrity seals across all shards.
func ComputeStripeSeals(shards [][]byte) []ShardIntegritySeal {
	seals := make([]ShardIntegritySeal, len(shards))
	for i, sh := range shards {
		seals[i] = ComputeShardSeal(i, sh)
	}
	return seals
}

// Verify checks whether data matches both the Castagnoli CRC32C and SHA-256 digests in s.
func (s ShardIntegritySeal) Verify(data []byte) bool {
	if crc32.Checksum(data, crc32cTable) != s.CRC32C {
		return false
	}
	return sha256.Sum256(data) == s.SHA256
}

// CorruptionAuditReport summarizes silent bit-rot detection (via CRC32C/SHA-256 seals and/or
// algebraic GF(2^8) Cauchy parity syndromes) and in-place shard repair.
type CorruptionAuditReport struct {
	Healthy               bool  `json:"healthy"`
	SilentCorruptionFound bool  `json:"silent_corruption_found"`
	CorruptedShardIndices []int `json:"corrupted_shard_indices"`
	LocatedViaSyndrome    bool  `json:"located_via_syndrome"`
	LocatedViaSeal        bool  `json:"located_via_seal"`
	Repaired              bool  `json:"repaired"`
	PostRepairVerified    bool  `json:"post_repair_verified"`
}

func isAllZeroSlice(buf []byte) bool {
	for _, b := range buf {
		if b != 0 {
			return false
		}
	}
	return true
}

func computeCauchySyndromes(genMat *Matrix, k, m int, shards [][]byte, shardSize int) ([][]byte, bool) {
	syndromes := make([][]byte, m)
	allZero := true
	for p := 0; p < m; p++ {
		syn := make([]byte, shardSize)
		copy(syn, shards[k+p])
		row := genMat.Data[k+p]
		for d := 0; d < k; d++ {
			gfMulSliceXOR(syn, shards[d], row[d])
		}
		if !isAllZeroSlice(syn) {
			allZero = false
		}
		syndromes[p] = syn
	}
	return syndromes, allZero
}

// ScrubAndLocateCorruptedShard audits a CauchyRSCodec stripe using parity syndromes and optional
// per-shard CRC32C/SHA-256 seals, locating and repairing unannounced silent bit-rot in-place!
//
// Even when seals is nil/omitted, for m >= 2 CauchyRSCodec has minimum distance d = m + 1 >= 3
// and algebraically pinpoints + repairs any single silently corrupted data or parity shard directly
// from the GF(2^8) Cauchy syndrome ratios S_p[b] = C[p, d*] * E[b]!
func (c *CauchyRSCodec) ScrubAndLocateCorruptedShard(
	shards [][]byte,
	seals []ShardIntegritySeal,
) (CorruptionAuditReport, error) {
	total := c.k + c.m
	if len(shards) != total {
		return CorruptionAuditReport{}, ErrInvalidShardLayout
	}
	shardSize := len(shards[0])
	if shardSize == 0 {
		return CorruptionAuditReport{}, ErrInvalidShardLayout
	}
	for i := 1; i < total; i++ {
		if len(shards[i]) != shardSize {
			return CorruptionAuditReport{}, ErrInvalidShardLayout
		}
	}

	syndromes, syndAllZero := computeCauchySyndromes(c.genMat, c.k, c.m, shards, shardSize)

	hasSeals := len(seals) == total
	var sealBad []int
	if hasSeals {
		for i := 0; i < total; i++ {
			if !seals[i].Verify(shards[i]) {
				sealBad = append(sealBad, i)
			}
		}
	}

	if syndAllZero && len(sealBad) == 0 {
		return CorruptionAuditReport{
			Healthy:            true,
			PostRepairVerified: true,
		}, nil
	}

	// Path 1: Seals identified 1..m corrupted shards -> reconstruct all flagged shards and verify!
	if len(sealBad) > 0 {
		if len(sealBad) > c.m {
			return CorruptionAuditReport{
				SilentCorruptionFound: true,
				CorruptedShardIndices: sealBad,
				LocatedViaSeal:        true,
				LocatedViaSyndrome:    !syndAllZero,
			}, ErrUncorrectableSilentCorruption
		}
		present := make([]bool, total)
		for i := range present {
			present[i] = true
		}
		for _, idx := range sealBad {
			present[idx] = false
		}
		if err := c.ReconstructMissingShards(shards, present); err != nil {
			return CorruptionAuditReport{}, err
		}
		for _, idx := range sealBad {
			seals[idx] = ComputeShardSeal(idx, shards[idx])
		}
		_, postZero := computeCauchySyndromes(c.genMat, c.k, c.m, shards, shardSize)
		sealsOK := true
		for i := 0; i < total; i++ {
			if !seals[i].Verify(shards[i]) {
				sealsOK = false
				break
			}
		}
		return CorruptionAuditReport{
			Healthy:               false,
			SilentCorruptionFound: true,
			CorruptedShardIndices: sealBad,
			LocatedViaSeal:        true,
			LocatedViaSyndrome:    !syndAllZero,
			Repaired:              postZero && sealsOK,
			PostRepairVerified:    postZero && sealsOK,
		}, nil
	}

	// Path 2: Pure algebraic syndrome localization (unannounced silent bit-rot with nil/bypassed seals).
	if c.m < 2 {
		return CorruptionAuditReport{
			SilentCorruptionFound: true,
			LocatedViaSyndrome:    true,
		}, ErrUncorrectableSilentCorruption
	}

	nonZeroSyndCount := 0
	lastNonZeroP := -1
	for p := 0; p < c.m; p++ {
		if !isAllZeroSlice(syndromes[p]) {
			nonZeroSyndCount++
			lastNonZeroP = p
		}
	}

	// Subcase 2a: Exactly one parity syndrome is non-zero -> parity shard k + lastNonZeroP rotted!
	if nonZeroSyndCount == 1 {
		badIdx := c.k + lastNonZeroP
		xorSliceInto(shards[badIdx], syndromes[lastNonZeroP])
		if hasSeals {
			seals[badIdx] = ComputeShardSeal(badIdx, shards[badIdx])
		}
		_, postZero := computeCauchySyndromes(c.genMat, c.k, c.m, shards, shardSize)
		return CorruptionAuditReport{
			SilentCorruptionFound: true,
			CorruptedShardIndices: []int{badIdx},
			LocatedViaSyndrome:    true,
			Repaired:              postZero,
			PostRepairVerified:    postZero,
		}, nil
	}

	// Subcase 2b: Single data shard d* rotted -> S_p[b] == C[p, d*] * E[b] for all p = 0..m-1!
	if nonZeroSyndCount == c.m {
		candErr := make([]byte, shardSize)
		for d := 0; d < c.k; d++ {
			invC0d, err := GF256Inv(c.genMat.Data[c.k][d])
			if err != nil {
				continue
			}
			gfMulSliceSet(candErr, syndromes[0], invC0d)

			matchesAll := true
			for p := 1; p < c.m && matchesAll; p++ {
				cpd := c.genMat.Data[c.k+p][d]
				tbl := &gfMulTable[cpd]
				synP := syndromes[p]
				for b := 0; b < shardSize; b++ {
					if tbl[candErr[b]] != synP[b] {
						matchesAll = false
						break
					}
				}
			}
			if matchesAll {
				xorSliceInto(shards[d], candErr)
				if hasSeals {
					seals[d] = ComputeShardSeal(d, shards[d])
				}
				_, postZero := computeCauchySyndromes(c.genMat, c.k, c.m, shards, shardSize)
				return CorruptionAuditReport{
					SilentCorruptionFound: true,
					CorruptedShardIndices: []int{d},
					LocatedViaSyndrome:    true,
					Repaired:              postZero,
					PostRepairVerified:    postZero,
				}, nil
			}
		}
	}

	return CorruptionAuditReport{
		SilentCorruptionFound: true,
		LocatedViaSyndrome:    true,
	}, ErrUncorrectableSilentCorruption
}

// ScrubAndLocateCorruptedShard audits an LRCCodec stripe using local XOR + global Cauchy syndromes
// and optional per-shard CRC32C/SHA-256 seals, locating and repairing silent bit-rot in-place!
func (c *LRCCodec) ScrubAndLocateCorruptedShard(
	shards [][]byte,
	seals []ShardIntegritySeal,
) (CorruptionAuditReport, error) {
	total := c.TotalShards()
	if len(shards) != total {
		return CorruptionAuditReport{}, ErrInvalidShardLayout
	}
	shardSize := len(shards[0])
	if shardSize == 0 {
		return CorruptionAuditReport{}, ErrInvalidShardLayout
	}
	for i := 1; i < total; i++ {
		if len(shards[i]) != shardSize {
			return CorruptionAuditReport{}, ErrInvalidShardLayout
		}
	}

	computeAllSyndromes := func() ([][]byte, [][]byte, bool) {
		localSyn := make([][]byte, c.l)
		globalSyn := make([][]byte, c.g)
		allZero := true
		for grp := 0; grp < c.l; grp++ {
			syn := make([]byte, shardSize)
			copy(syn, shards[c.k+grp])
			for _, d := range c.groups[grp] {
				xorSliceInto(syn, shards[d])
			}
			if !isAllZeroSlice(syn) {
				allZero = false
			}
			localSyn[grp] = syn
		}
		for p := 0; p < c.g; p++ {
			syn := make([]byte, shardSize)
			copy(syn, shards[c.k+c.l+p])
			row := c.genMat.Data[c.k+c.l+p]
			for d := 0; d < c.k; d++ {
				gfMulSliceXOR(syn, shards[d], row[d])
			}
			if !isAllZeroSlice(syn) {
				allZero = false
			}
			globalSyn[p] = syn
		}
		return localSyn, globalSyn, allZero
	}

	localSyn, globalSyn, syndAllZero := computeAllSyndromes()
	hasSeals := len(seals) == total
	var sealBad []int
	if hasSeals {
		for i := 0; i < total; i++ {
			if !seals[i].Verify(shards[i]) {
				sealBad = append(sealBad, i)
			}
		}
	}

	if syndAllZero && len(sealBad) == 0 {
		return CorruptionAuditReport{
			Healthy:            true,
			PostRepairVerified: true,
		}, nil
	}

	if len(sealBad) > 0 {
		present := make([]bool, total)
		for i := range present {
			present[i] = true
		}
		for _, idx := range sealBad {
			present[idx] = false
		}
		if err := c.ReconstructShards(shards, present); err != nil {
			return CorruptionAuditReport{
				SilentCorruptionFound: true,
				CorruptedShardIndices: sealBad,
				LocatedViaSeal:        true,
				LocatedViaSyndrome:    !syndAllZero,
			}, ErrUncorrectableSilentCorruption
		}
		for _, idx := range sealBad {
			seals[idx] = ComputeShardSeal(idx, shards[idx])
		}
		_, _, postZero := computeAllSyndromes()
		return CorruptionAuditReport{
			SilentCorruptionFound: true,
			CorruptedShardIndices: sealBad,
			LocatedViaSeal:        true,
			LocatedViaSyndrome:    !syndAllZero,
			Repaired:              postZero,
			PostRepairVerified:    postZero,
		}, nil
	}

	// Pure syndrome localization on LRC(k, l, g):
	nzLocal, lastGrp := 0, -1
	for grp := 0; grp < c.l; grp++ {
		if !isAllZeroSlice(localSyn[grp]) {
			nzLocal++
			lastGrp = grp
		}
	}
	nzGlobal, lastP := 0, -1
	for p := 0; p < c.g; p++ {
		if !isAllZeroSlice(globalSyn[p]) {
			nzGlobal++
			lastP = p
		}
	}

	// 1. Local parity shard rotted: only 1 local syndrome != 0 and 0 global syndromes != 0.
	if nzLocal == 1 && nzGlobal == 0 {
		badIdx := c.k + lastGrp
		xorSliceInto(shards[badIdx], localSyn[lastGrp])
		if hasSeals {
			seals[badIdx] = ComputeShardSeal(badIdx, shards[badIdx])
		}
		_, _, postZero := computeAllSyndromes()
		return CorruptionAuditReport{
			SilentCorruptionFound: true,
			CorruptedShardIndices: []int{badIdx},
			LocatedViaSyndrome:    true,
			Repaired:              postZero,
			PostRepairVerified:    postZero,
		}, nil
	}

	// 2. Global parity shard rotted: 0 local syndromes != 0 and 1 global syndrome != 0.
	if nzLocal == 0 && nzGlobal == 1 {
		badIdx := c.k + c.l + lastP
		xorSliceInto(shards[badIdx], globalSyn[lastP])
		if hasSeals {
			seals[badIdx] = ComputeShardSeal(badIdx, shards[badIdx])
		}
		_, _, postZero := computeAllSyndromes()
		return CorruptionAuditReport{
			SilentCorruptionFound: true,
			CorruptedShardIndices: []int{badIdx},
			LocatedViaSyndrome:    true,
			Repaired:              postZero,
			PostRepairVerified:    postZero,
		}, nil
	}

	// 3. Single data shard d* in group lastGrp rotted: localSyn[lastGrp] == E and globalSyn[p] == C[p, d*] * E!
	if nzLocal == 1 && nzGlobal == c.g {
		errVec := localSyn[lastGrp]
		for _, d := range c.groups[lastGrp] {
			matches := true
			for p := 0; p < c.g && matches; p++ {
				cpd := c.genMat.Data[c.k+c.l+p][d]
				tbl := &gfMulTable[cpd]
				synP := globalSyn[p]
				for b := 0; b < shardSize; b++ {
					if tbl[errVec[b]] != synP[b] {
						matches = false
						break
					}
				}
			}
			if matches {
				xorSliceInto(shards[d], errVec)
				if hasSeals {
					seals[d] = ComputeShardSeal(d, shards[d])
				}
				_, _, postZero := computeAllSyndromes()
				return CorruptionAuditReport{
					SilentCorruptionFound: true,
					CorruptedShardIndices: []int{d},
					LocatedViaSyndrome:    true,
					Repaired:              postZero,
					PostRepairVerified:    postZero,
				}, nil
			}
		}
	}

	return CorruptionAuditReport{
		SilentCorruptionFound: true,
		LocatedViaSyndrome:    true,
	}, ErrUncorrectableSilentCorruption
}

// ScrubAndLocateCorruptedShard is a package-level convenience wrapper around CauchyRSCodec.ScrubAndLocateCorruptedShard.
func ScrubAndLocateCorruptedShard(
	codec *CauchyRSCodec,
	shards [][]byte,
	seals []ShardIntegritySeal,
) (CorruptionAuditReport, error) {
	if codec == nil {
		return CorruptionAuditReport{}, ErrInvalidShardConfig
	}
	return codec.ScrubAndLocateCorruptedShard(shards, seals)
}
