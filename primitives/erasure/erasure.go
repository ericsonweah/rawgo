// Package erasure provides a zero-dependency Reed-Solomon (k, m) erasure coding
// engine over GF(2^8) with systematic Cauchy matrices, Gauss-Jordan matrix
// inversion, per-shard CRC32/SHA-256 bitrot scrubbing, and self-healing reconstruction.
package erasure

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
)

var (
	// ErrInvalidShardConfig is returned when k or m are out of valid GF(2^8) bounds.
	ErrInvalidShardConfig = errors.New("erasure: invalid (k, m) shard configuration; require k >= 1, m >= 1, k+m <= 255")
	// ErrDivisionByZero is returned when dividing or inverting zero in GF(2^8).
	ErrDivisionByZero = errors.New("erasure: division by zero in GF(2^8)")
	// ErrSingularMatrix is returned when a matrix is not invertible over GF(2^8).
	ErrSingularMatrix = errors.New("erasure: singular matrix in GF(2^8)")
	// ErrTooManyMissingShards is returned when fewer than k healthy shards remain.
	ErrTooManyMissingShards = errors.New("erasure: fewer than k healthy shards available for reconstruction")
)

// GF(2^8) tables constructed with primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11D).
var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfExp[i+255] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	gfExp[510] = gfExp[0]
	gfExp[511] = gfExp[1]
}

// GF256Add adds two elements in GF(2^8) (bitwise XOR).
func GF256Add(a, b byte) byte {
	return a ^ b
}

// GF256Sub subtracts two elements in GF(2^8) (bitwise XOR).
func GF256Sub(a, b byte) byte {
	return a ^ b
}

// GF256Mul multiplies two elements in GF(2^8).
func GF256Mul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// GF256Inv computes the multiplicative inverse of a in GF(2^8).
func GF256Inv(a byte) (byte, error) {
	if a == 0 {
		return 0, ErrDivisionByZero
	}
	return gfExp[255-int(gfLog[a])], nil
}

// GF256Div divides a by b in GF(2^8).
func GF256Div(a, b byte) (byte, error) {
	if b == 0 {
		return 0, ErrDivisionByZero
	}
	if a == 0 {
		return 0, nil
	}
	return gfExp[int(gfLog[a])+255-int(gfLog[b])], nil
}

// GF256Pow raises a to the power exp in GF(2^8).
func GF256Pow(a byte, exp int) byte {
	if exp == 0 {
		return 1
	}
	if a == 0 {
		return 0
	}
	prod := (int(gfLog[a]) * exp) % 255
	if prod < 0 {
		prod += 255
	}
	return gfExp[prod]
}

// Matrix represents a Rows x Cols matrix over GF(2^8).
type Matrix struct {
	Rows int      `json:"rows"`
	Cols int      `json:"cols"`
	Data [][]byte `json:"data"`
}

// NewMatrix allocates a zero-initialized rows x cols matrix over GF(2^8).
func NewMatrix(rows, cols int) *Matrix {
	data := make([][]byte, rows)
	for r := 0; r < rows; r++ {
		data[r] = make([]byte, cols)
	}
	return &Matrix{Rows: rows, Cols: cols, Data: data}
}

// NewIdentityMatrix creates an n x n identity matrix over GF(2^8).
func NewIdentityMatrix(n int) *Matrix {
	m := NewMatrix(n, n)
	for i := 0; i < n; i++ {
		m.Data[i][i] = 1
	}
	return m
}

// NewEncodingMatrix builds a systematic (k+m) x k Cauchy encoding matrix over GF(2^8).
// The top k rows form the k x k identity matrix, and the bottom m rows form a Cauchy
// matrix where C[i, j] = 1 / (x_i ^ y_j) with disjoint x_i = k+i and y_j = j.
// Every square submatrix of a Cauchy matrix over GF(2^8) is guaranteed to be invertible.
func NewEncodingMatrix(k, m int) (*Matrix, error) {
	if k < 1 || m < 1 || k+m > 255 {
		return nil, ErrInvalidShardConfig
	}
	mat := NewMatrix(k+m, k)
	for r := 0; r < k; r++ {
		mat.Data[r][r] = 1
	}
	for r := 0; r < m; r++ {
		xi := byte(k + r)
		for c := 0; c < k; c++ {
			yj := byte(c)
			inv, err := GF256Inv(xi ^ yj)
			if err != nil {
				return nil, err
			}
			mat.Data[k+r][c] = inv
		}
	}
	return mat, nil
}

// Clone returns a deep copy of the matrix.
func (m *Matrix) Clone() *Matrix {
	cp := NewMatrix(m.Rows, m.Cols)
	for r := 0; r < m.Rows; r++ {
		copy(cp.Data[r], m.Data[r])
	}
	return cp
}

// SubMatrixRows extracts the specified row indices into a new len(rowIndices) x Cols matrix.
func (m *Matrix) SubMatrixRows(rowIndices []int) *Matrix {
	sub := NewMatrix(len(rowIndices), m.Cols)
	for i, r := range rowIndices {
		copy(sub.Data[i], m.Data[r])
	}
	return sub
}

// Invert computes the multiplicative inverse of a square n x n matrix over GF(2^8)
// using Gauss-Jordan elimination with partial pivoting.
func (m *Matrix) Invert() (*Matrix, error) {
	if m.Rows != m.Cols || m.Rows == 0 {
		return nil, ErrSingularMatrix
	}
	n := m.Rows
	work := NewMatrix(n, 2*n)
	for r := 0; r < n; r++ {
		copy(work.Data[r][:n], m.Data[r])
		work.Data[r][n+r] = 1
	}

	for col := 0; col < n; col++ {
		pivotRow := -1
		for r := col; r < n; r++ {
			if work.Data[r][col] != 0 {
				pivotRow = r
				break
			}
		}
		if pivotRow == -1 {
			return nil, ErrSingularMatrix
		}
		if pivotRow != col {
			work.Data[col], work.Data[pivotRow] = work.Data[pivotRow], work.Data[col]
		}

		pivotVal := work.Data[col][col]
		if pivotVal != 1 {
			invPivot, err := GF256Inv(pivotVal)
			if err != nil {
				return nil, err
			}
			for c := 0; c < 2*n; c++ {
				work.Data[col][c] = GF256Mul(work.Data[col][c], invPivot)
			}
		}

		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			factor := work.Data[r][col]
			if factor != 0 {
				for c := 0; c < 2*n; c++ {
					work.Data[r][c] ^= GF256Mul(factor, work.Data[col][c])
				}
			}
		}
	}

	inv := NewMatrix(n, n)
	for r := 0; r < n; r++ {
		copy(inv.Data[r], work.Data[r][n:2*n])
	}
	return inv, nil
}

// Multiply multiplies an R x K matrix with a K x C matrix over GF(2^8).
func (m *Matrix) Multiply(other *Matrix) (*Matrix, error) {
	if m.Cols != other.Rows {
		return nil, fmt.Errorf("erasure: matrix dimension mismatch (%dx%d) * (%dx%d)", m.Rows, m.Cols, other.Rows, other.Cols)
	}
	out := NewMatrix(m.Rows, other.Cols)
	for r := 0; r < m.Rows; r++ {
		for k := 0; k < m.Cols; k++ {
			aik := m.Data[r][k]
			if aik == 0 {
				continue
			}
			for c := 0; c < other.Cols; c++ {
				out.Data[r][c] ^= GF256Mul(aik, other.Data[k][c])
			}
		}
	}
	return out, nil
}

// Shard represents a single data or parity shard in an erasure-coded stripe.
type Shard struct {
	Index     int    `json:"index"`
	IsParity  bool   `json:"is_parity"`
	Data      []byte `json:"data"`
	CRC32     uint32 `json:"crc32"`
	SHA256Hex string `json:"sha256_hex"`
	Corrupted bool   `json:"corrupted"`
}

// Verify checks whether the shard data is present, matches expectedSize, and passes CRC32 + SHA-256 verification.
func (s *Shard) Verify(expectedSize int) bool {
	if s == nil || s.Corrupted || len(s.Data) != expectedSize {
		return false
	}
	if crc32.ChecksumIEEE(s.Data) != s.CRC32 {
		return false
	}
	sum := sha256.Sum256(s.Data)
	return hex.EncodeToString(sum[:]) == s.SHA256Hex
}

func computeShardChecksums(s *Shard) {
	s.CRC32 = crc32.ChecksumIEEE(s.Data)
	sum := sha256.Sum256(s.Data)
	s.SHA256Hex = hex.EncodeToString(sum[:])
	s.Corrupted = false
}

// Stripe holds the k data shards and m parity shards produced for an encoded payload.
type Stripe struct {
	DataShards      int      `json:"data_shards"`
	ParityShards    int      `json:"parity_shards"`
	TotalShards     int      `json:"total_shards"`
	ShardSize       int      `json:"shard_size"`
	OriginalSize    int      `json:"original_size"`
	OriginalSHA256  string   `json:"original_sha256"`
	Shards          []*Shard `json:"shards"`
}

// Clone returns a deep copy of the Stripe so callers can simulate shard loss or bitrot safely.
func (st *Stripe) Clone() *Stripe {
	cp := &Stripe{
		DataShards:     st.DataShards,
		ParityShards:   st.ParityShards,
		TotalShards:    st.TotalShards,
		ShardSize:      st.ShardSize,
		OriginalSize:   st.OriginalSize,
		OriginalSHA256: st.OriginalSHA256,
		Shards:         make([]*Shard, len(st.Shards)),
	}
	for i, sh := range st.Shards {
		if sh == nil {
			continue
		}
		dataCopy := make([]byte, len(sh.Data))
		copy(dataCopy, sh.Data)
		cp.Shards[i] = &Shard{
			Index:     sh.Index,
			IsParity:  sh.IsParity,
			Data:      dataCopy,
			CRC32:     sh.CRC32,
			SHA256Hex: sh.SHA256Hex,
			Corrupted: sh.Corrupted,
		}
	}
	return cp
}

// ScrubReport summarizes the health and recoverability of an erasure-coded stripe.
type ScrubReport struct {
	TotalShards           int   `json:"total_shards"`
	HealthyShards         int   `json:"healthy_shards"`
	CorruptedShardIndices []int `json:"corrupted_shard_indices"`
	HealthyShardIndices   []int `json:"healthy_shard_indices"`
	MaxToleratedLosses    int   `json:"max_tolerated_losses"`
	Recoverable           bool  `json:"recoverable"`
	NeedsHeal             bool  `json:"needs_heal"`
}

// HealReport summarizes a self-healing reconstruction operation.
type HealReport struct {
	HealedShardIndices []int  `json:"healed_shard_indices"`
	UsedSurvivorShards []int  `json:"used_survivor_shards"`
	ReconstructedBytes int    `json:"reconstructed_bytes"`
	PayloadSHA256      string `json:"payload_sha256"`
	Verified           bool   `json:"verified"`
}

// Codec performs Reed-Solomon (k, m) encoding, bitrot scrubbing, and self-healing reconstruction.
type Codec struct {
	k      int
	m      int
	matrix *Matrix
}

// NewCodec creates a Reed-Solomon (k, m) erasure codec with k data shards and m parity shards.
func NewCodec(k, m int) (*Codec, error) {
	mat, err := NewEncodingMatrix(k, m)
	if err != nil {
		return nil, err
	}
	return &Codec{
		k:      k,
		m:      m,
		matrix: mat,
	}, nil
}

// DataShards returns k.
func (c *Codec) DataShards() int { return c.k }

// ParityShards returns m.
func (c *Codec) ParityShards() int { return c.m }

// TotalShards returns k + m.
func (c *Codec) TotalShards() int { return c.k + c.m }

// EncodingMatrix returns a clone of the (k+m) x k systematic Cauchy matrix.
func (c *Codec) EncodingMatrix() *Matrix { return c.matrix.Clone() }

// Encode splits payload into k equal-sized data shards, computes m Cauchy Reed-Solomon
// parity shards over GF(2^8), and attaches CRC32 and SHA-256 bitrot checksums.
func (c *Codec) Encode(payload []byte) (*Stripe, error) {
	origLen := len(payload)
	shardSize := (origLen + c.k - 1) / c.k
	if shardSize == 0 {
		shardSize = 1
	}
	padded := make([]byte, shardSize*c.k)
	copy(padded, payload)

	shards := make([]*Shard, c.k+c.m)
	for i := 0; i < c.k; i++ {
		chunk := make([]byte, shardSize)
		copy(chunk, padded[i*shardSize:(i+1)*shardSize])
		sh := &Shard{
			Index:    i,
			IsParity: false,
			Data:     chunk,
		}
		computeShardChecksums(sh)
		shards[i] = sh
	}

	for p := 0; p < c.m; p++ {
		parityRow := c.matrix.Data[c.k+p]
		parityData := make([]byte, shardSize)
		for d := 0; d < c.k; d++ {
			coeff := parityRow[d]
			if coeff == 0 {
				continue
			}
			src := shards[d].Data
			for b := 0; b < shardSize; b++ {
				parityData[b] ^= GF256Mul(coeff, src[b])
			}
		}
		sh := &Shard{
			Index:    c.k + p,
			IsParity: true,
			Data:     parityData,
		}
		computeShardChecksums(sh)
		shards[c.k+p] = sh
	}

	origSum := sha256.Sum256(payload)
	return &Stripe{
		DataShards:     c.k,
		ParityShards:   c.m,
		TotalShards:    c.k + c.m,
		ShardSize:      shardSize,
		OriginalSize:   origLen,
		OriginalSHA256: hex.EncodeToString(origSum[:]),
		Shards:         shards,
	}, nil
}

// Scrub inspects every shard in the stripe against its CRC32 and SHA-256 bitrot tags.
func (c *Codec) Scrub(stripe *Stripe) *ScrubReport {
	report := &ScrubReport{
		TotalShards:           c.k + c.m,
		CorruptedShardIndices: make([]int, 0),
		HealthyShardIndices:   make([]int, 0, c.k+c.m),
		MaxToleratedLosses:    c.m,
	}
	for i := 0; i < c.k+c.m; i++ {
		var sh *Shard
		if i < len(stripe.Shards) {
			sh = stripe.Shards[i]
		}
		if sh != nil && sh.Verify(stripe.ShardSize) {
			report.HealthyShards++
			report.HealthyShardIndices = append(report.HealthyShardIndices, i)
		} else {
			if sh != nil {
				sh.Corrupted = true
			}
			report.CorruptedShardIndices = append(report.CorruptedShardIndices, i)
		}
	}
	report.Recoverable = report.HealthyShards >= c.k
	report.NeedsHeal = len(report.CorruptedShardIndices) > 0
	return report
}

// Reconstruct verifies shard integrity, reconstructs any missing or bitrot-corrupted data
// and parity shards in-place using Gauss-Jordan inversion over GF(2^8), and returns the
// original payload bytes along with a HealReport.
func (c *Codec) Reconstruct(stripe *Stripe) ([]byte, *HealReport, error) {
	scrub := c.Scrub(stripe)
	if !scrub.Recoverable {
		return nil, nil, fmt.Errorf("%w: have %d healthy shards, need %d", ErrTooManyMissingShards, scrub.HealthyShards, c.k)
	}

	survivorIndices := scrub.HealthyShardIndices[:c.k]
	healedIndices := make([]int, 0, len(scrub.CorruptedShardIndices))

	if scrub.NeedsHeal {
		subMat := c.matrix.SubMatrixRows(survivorIndices)
		decodeMat, err := subMat.Invert()
		if err != nil {
			return nil, nil, err
		}

		// Reconstruct any missing data shards (indices 0 .. k-1).
		for d := 0; d < c.k; d++ {
			sh := stripe.Shards[d]
			if sh != nil && !sh.Corrupted && len(sh.Data) == stripe.ShardSize {
				continue
			}
			rebuilt := make([]byte, stripe.ShardSize)
			row := decodeMat.Data[d]
			for sIdx, survShardIdx := range survivorIndices {
				coeff := row[sIdx]
				if coeff == 0 {
					continue
				}
				survData := stripe.Shards[survShardIdx].Data
				for b := 0; b < stripe.ShardSize; b++ {
					rebuilt[b] ^= GF256Mul(coeff, survData[b])
				}
			}
			newShard := &Shard{
				Index:    d,
				IsParity: false,
				Data:     rebuilt,
			}
			computeShardChecksums(newShard)
			stripe.Shards[d] = newShard
			healedIndices = append(healedIndices, d)
		}

		// Recompute any missing or corrupted parity shards (indices k .. k+m-1).
		for p := 0; p < c.m; p++ {
			idx := c.k + p
			sh := stripe.Shards[idx]
			if sh != nil && !sh.Corrupted && len(sh.Data) == stripe.ShardSize {
				continue
			}
			parityRow := c.matrix.Data[idx]
			parityData := make([]byte, stripe.ShardSize)
			for d := 0; d < c.k; d++ {
				coeff := parityRow[d]
				if coeff == 0 {
					continue
				}
				src := stripe.Shards[d].Data
				for b := 0; b < stripe.ShardSize; b++ {
					parityData[b] ^= GF256Mul(coeff, src[b])
				}
			}
			newShard := &Shard{
				Index:    idx,
				IsParity: true,
				Data:     parityData,
			}
			computeShardChecksums(newShard)
			stripe.Shards[idx] = newShard
			healedIndices = append(healedIndices, idx)
		}
	}

	var buf bytes.Buffer
	buf.Grow(stripe.ShardSize * c.k)
	for d := 0; d < c.k; d++ {
		buf.Write(stripe.Shards[d].Data)
	}
	full := buf.Bytes()
	if stripe.OriginalSize <= len(full) {
		full = full[:stripe.OriginalSize]
	}

	sum := sha256.Sum256(full)
	shaHex := hex.EncodeToString(sum[:])
	verified := stripe.OriginalSHA256 == "" || shaHex == stripe.OriginalSHA256

	return full, &HealReport{
		HealedShardIndices: healedIndices,
		UsedSurvivorShards: survivorIndices,
		ReconstructedBytes: len(full),
		PayloadSHA256:      shaHex,
		Verified:           verified,
	}, nil
}
