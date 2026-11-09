package wavelet

import (
	"errors"
	"math"
	"math/bits"
	"sort"
)

var (
	ErrInvalidLength = errors.New("wavelet: input length must be a power of two >= 4")
	ErrInvalidGrid   = errors.New("wavelet: 2D grid must be at least 8x8")
)

// ============================================================================
// 1. Multi-Level Orthonormal Haar Wavelet Transform & Soft-Threshold Denoising
// ============================================================================

// HaarDWT1D computes the multi-level orthonormal 1D Haar Discrete Wavelet Transform.
// If levels <= 0, it performs a full log2(N)-level pyramid decomposition.
func HaarDWT1D(signal []float64, levels int) ([]float64, error) {
	n := len(signal)
	if n < 2 || (n&(n-1)) != 0 {
		return nil, ErrInvalidLength
	}
	maxLevels := bits.TrailingZeros(uint(n))
	if levels <= 0 || levels > maxLevels {
		levels = maxLevels
	}
	out := make([]float64, n)
	copy(out, signal)
	temp := make([]float64, n)
	invSqrt2 := 1.0 / math.Sqrt2

	curLen := n
	for l := 0; l < levels && curLen >= 2; l++ {
		half := curLen / 2
		for i := 0; i < half; i++ {
			a := out[2*i]
			b := out[2*i+1]
			temp[i] = (a + b) * invSqrt2
			temp[half+i] = (a - b) * invSqrt2
		}
		copy(out[:curLen], temp[:curLen])
		curLen = half
	}
	return out, nil
}

// HaarIDWT1D computes the exact inverse multi-level orthonormal 1D Haar Wavelet Transform.
func HaarIDWT1D(coeffs []float64, levels int) ([]float64, error) {
	n := len(coeffs)
	if n < 2 || (n&(n-1)) != 0 {
		return nil, ErrInvalidLength
	}
	maxLevels := bits.TrailingZeros(uint(n))
	if levels <= 0 || levels > maxLevels {
		levels = maxLevels
	}
	out := make([]float64, n)
	copy(out, coeffs)
	temp := make([]float64, n)
	invSqrt2 := 1.0 / math.Sqrt2

	curLen := n >> uint(levels-1)
	for l := 0; l < levels; l++ {
		half := curLen / 2
		for i := 0; i < half; i++ {
			approx := out[i]
			detail := out[half+i]
			temp[2*i] = (approx + detail) * invSqrt2
			temp[2*i+1] = (approx - detail) * invSqrt2
		}
		copy(out[:curLen], temp[:curLen])
		curLen <<= 1
	}
	return out, nil
}

// DenoiseHaarSoftThreshold applies Donoho-Johnstone soft-thresholding shrinkage to all wavelet detail coefficients.
func DenoiseHaarSoftThreshold(signal []float64, levels int, threshold float64) ([]float64, error) {
	coeffs, err := HaarDWT1D(signal, levels)
	if err != nil {
		return nil, err
	}
	n := len(coeffs)
	maxLevels := bits.TrailingZeros(uint(n))
	if levels <= 0 || levels > maxLevels {
		levels = maxLevels
	}
	approxCount := n >> uint(levels)
	for i := approxCount; i < n; i++ {
		c := coeffs[i]
		if math.Abs(c) <= threshold {
			coeffs[i] = 0.0
		} else if c > 0 {
			coeffs[i] = c - threshold
		} else {
			coeffs[i] = c + threshold
		}
	}
	return HaarIDWT1D(coeffs, levels)
}

// ============================================================================
// 2. Orthonormal 4-Tap Daubechies D4 Discrete Wavelet Transform
// ============================================================================

var (
	sqrt3 = math.Sqrt(3.0)
	denom = 4.0 * math.Sqrt2
	d4H0  = (1.0 + sqrt3) / denom
	d4H1  = (3.0 + sqrt3) / denom
	d4H2  = (3.0 - sqrt3) / denom
	d4H3  = (1.0 - sqrt3) / denom
	d4G0  = d4H3
	d4G1  = -d4H2
	d4G2  = d4H1
	d4G3  = -d4H0
)

// DaubechiesD4DWT computes a single-stage orthonormal 4-tap Daubechies D4 forward wavelet transform with periodic boundary extension.
func DaubechiesD4DWT(signal []float64) ([]float64, error) {
	n := len(signal)
	if n < 4 || (n&(n-1)) != 0 {
		return nil, ErrInvalidLength
	}
	out := make([]float64, n)
	half := n / 2
	for i := 0; i < half; i++ {
		i0 := (2 * i) % n
		i1 := (2*i + 1) % n
		i2 := (2*i + 2) % n
		i3 := (2*i + 3) % n
		out[i] = d4H0*signal[i0] + d4H1*signal[i1] + d4H2*signal[i2] + d4H3*signal[i3]
		out[half+i] = d4G0*signal[i0] + d4G1*signal[i1] + d4G2*signal[i2] + d4G3*signal[i3]
	}
	return out, nil
}

// DaubechiesD4IDWT computes the exact inverse orthonormal 4-tap Daubechies D4 wavelet transform.
func DaubechiesD4IDWT(coeffs []float64) ([]float64, error) {
	n := len(coeffs)
	if n < 4 || (n&(n-1)) != 0 {
		return nil, ErrInvalidLength
	}
	out := make([]float64, n)
	half := n / 2
	for i := 0; i < half; i++ {
		prev := (i - 1 + half) % half
		sCur := coeffs[i]
		dCur := coeffs[half+i]
		sPrev := coeffs[prev]
		dPrev := coeffs[half+prev]

		out[2*i] = d4H0*sCur + d4G0*dCur + d4H2*sPrev + d4G2*dPrev
		out[2*i+1] = d4H1*sCur + d4G1*dCur + d4H3*sPrev + d4G3*dPrev
	}
	return out, nil
}

// ============================================================================
// 3. Orthonormal 1D/2D Discrete Cosine Transform (DCT-II / IDCT-III) & pHash
// ============================================================================

// DCT1D computes the orthonormal 1D Type-II Discrete Cosine Transform.
func DCT1D(x []float64) []float64 {
	n := len(x)
	if n == 0 {
		return nil
	}
	out := make([]float64, n)
	scale0 := math.Sqrt(1.0 / float64(n))
	scaleK := math.Sqrt(2.0 / float64(n))
	factor := math.Pi / float64(n)

	for k := 0; k < n; k++ {
		sum := 0.0
		for i := 0; i < n; i++ {
			sum += x[i] * math.Cos(factor*(float64(i)+0.5)*float64(k))
		}
		if k == 0 {
			out[k] = sum * scale0
		} else {
			out[k] = sum * scaleK
		}
	}
	return out
}

// IDCT1D computes the orthonormal 1D Type-III Inverse Discrete Cosine Transform.
func IDCT1D(c []float64) []float64 {
	n := len(c)
	if n == 0 {
		return nil
	}
	out := make([]float64, n)
	scale0 := math.Sqrt(1.0 / float64(n))
	scaleK := math.Sqrt(2.0 / float64(n))
	factor := math.Pi / float64(n)

	for i := 0; i < n; i++ {
		sum := c[0] * scale0
		for k := 1; k < n; k++ {
			sum += c[k] * scaleK * math.Cos(factor*(float64(i)+0.5)*float64(k))
		}
		out[i] = sum
	}
	return out
}

// DCT2D computes the separable orthonormal 2D Type-II Discrete Cosine Transform.
func DCT2D(grid [][]float64) [][]float64 {
	rows := len(grid)
	if rows == 0 {
		return nil
	}
	cols := len(grid[0])
	rowDCT := make([][]float64, rows)
	for r := 0; r < rows; r++ {
		rowDCT[r] = DCT1D(grid[r])
	}
	out := make([][]float64, rows)
	for r := 0; r < rows; r++ {
		out[r] = make([]float64, cols)
	}
	colBuf := make([]float64, rows)
	for c := 0; c < cols; c++ {
		for r := 0; r < rows; r++ {
			colBuf[r] = rowDCT[r][c]
		}
		colTrans := DCT1D(colBuf)
		for r := 0; r < rows; r++ {
			out[r][c] = colTrans[r]
		}
	}
	return out
}

// IDCT2D computes the separable orthonormal 2D Type-III Inverse Discrete Cosine Transform.
func IDCT2D(coeffs [][]float64) [][]float64 {
	rows := len(coeffs)
	if rows == 0 {
		return nil
	}
	cols := len(coeffs[0])
	colIDCT := make([][]float64, rows)
	for r := 0; r < rows; r++ {
		colIDCT[r] = make([]float64, cols)
	}
	colBuf := make([]float64, rows)
	for c := 0; c < cols; c++ {
		for r := 0; r < rows; r++ {
			colBuf[r] = coeffs[r][c]
		}
		colInv := IDCT1D(colBuf)
		for r := 0; r < rows; r++ {
			colIDCT[r][c] = colInv[r]
		}
	}
	out := make([][]float64, rows)
	for r := 0; r < rows; r++ {
		out[r] = IDCT1D(colIDCT[r])
	}
	return out
}

// ComputePerceptualHash64 computes a 64-bit DCT perceptual hash (pHash) from an N x M (N, M >= 8) luminance grid.
// It extracts the top-left 8x8 low-frequency DCT block, computes the median of the 63 AC coefficients
// (excluding DC [0][0]), and sets bit i = 1 iff coeff[i] > median.
func ComputePerceptualHash64(grid [][]float64) (uint64, error) {
	if len(grid) < 8 || len(grid[0]) < 8 {
		return 0, ErrInvalidGrid
	}
	dct := DCT2D(grid)
	ac := make([]float64, 0, 63)
	raw := make([]float64, 64)
	idx := 0
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			val := dct[r][c]
			raw[idx] = val
			idx++
			if r != 0 || c != 0 {
				ac = append(ac, val)
			}
		}
	}
	sortedAC := make([]float64, len(ac))
	copy(sortedAC, ac)
	sort.Float64s(sortedAC)
	median := sortedAC[len(sortedAC)/2]

	var hash uint64
	for i := 0; i < 64; i++ {
		if raw[i] > median {
			hash |= uint64(1) << uint(i)
		}
	}
	return hash, nil
}

// PHashHammingDistance returns the number of differing bits (0..64) between two 64-bit perceptual hashes.
func PHashHammingDistance(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}
