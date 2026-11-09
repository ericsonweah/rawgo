package image

import (
	"math"
	"math/bits"
	"sort"
)

// PerceptualSimilarityReport summarizes DCT-II 64-bit pHash deduplication inside primitives/image.
type PerceptualSimilarityReport struct {
	HashA           uint64  `json:"hash_a"`
	HashB           uint64  `json:"hash_b"`
	HammingDistance int     `json:"hamming_distance"`
	SimilarityRatio float64 `json:"similarity_ratio"`
	IsNearDuplicate bool    `json:"is_near_duplicate"`
}

func dct1D8(x [8]float64) [8]float64 {
	var out [8]float64
	s0 := math.Sqrt(1.0 / 8.0)
	sk := math.Sqrt(2.0 / 8.0)
	fac := math.Pi / 8.0
	for k := 0; k < 8; k++ {
		sum := 0.0
		for i := 0; i < 8; i++ {
			sum += x[i] * math.Cos(fac*(float64(i)+0.5)*float64(k))
		}
		if k == 0 {
			out[k] = sum * s0
		} else {
			out[k] = sum * sk
		}
	}
	return out
}

// ComputeLuminancePHash64 computes a 64-bit DCT perceptual hash from an 8x8 luminance patch.
func ComputeLuminancePHash64(patch [8][8]float64) uint64 {
	var rowDCT [8][8]float64
	for r := 0; r < 8; r++ {
		rowDCT[r] = dct1D8(patch[r])
	}
	var dct [8][8]float64
	for c := 0; c < 8; c++ {
		var col [8]float64
		for r := 0; r < 8; r++ {
			col[r] = rowDCT[r][c]
		}
		colTrans := dct1D8(col)
		for r := 0; r < 8; r++ {
			dct[r][c] = colTrans[r]
		}
	}
	ac := make([]float64, 0, 63)
	var flat [64]float64
	idx := 0
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			flat[idx] = dct[r][c]
			idx++
			if r != 0 || c != 0 {
				ac = append(ac, dct[r][c])
			}
		}
	}
	sort.Float64s(ac)
	med := ac[len(ac)/2]
	var h uint64
	for i := 0; i < 64; i++ {
		if flat[i] > med {
			h |= uint64(1) << uint(i)
		}
	}
	return h
}

// CompareLuminancePatchesPHash compares two 8x8 luminance patches using 64-bit DCT perceptual hashing.
func CompareLuminancePatchesPHash(a, b [8][8]float64, maxHammingThreshold int) PerceptualSimilarityReport {
	ha := ComputeLuminancePHash64(a)
	hb := ComputeLuminancePHash64(b)
	dist := bits.OnesCount64(ha ^ hb)
	return PerceptualSimilarityReport{
		HashA:           ha,
		HashB:           hb,
		HammingDistance: dist,
		SimilarityRatio: 1.0 - float64(dist)/64.0,
		IsNearDuplicate: dist <= maxHammingThreshold,
	}
}
