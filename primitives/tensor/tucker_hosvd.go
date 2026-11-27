// Package tensor includes self-contained Tucker Higher-Order SVD (HOSVD) low-rank tensor compression
// incorporated from github.com/ericsonweah/rawgo/primitives/tucker per RawGo's zero-dependency policy.
package tensor

import "math"

// TuckerCompressionReport summarizes a rank-(1,1,1) Tucker/HOSVD compression of a 3D activation/weight tensor.
type TuckerCompressionReport struct {
	Shape            [3]int  `json:"shape"`
	CoreScalar       float64 `json:"core_scalar"`
	RelativeError    float64 `json:"relative_error"`
	CompressionRatio float64 `json:"compression_ratio"`
}

func tensorPowerIterTopVec(M [][]float64) []float64 {
	rows := len(M)
	cols := len(M[0])
	v := make([]float64, rows)
	for i := range v {
		v[i] = 1.0 / math.Sqrt(float64(rows))
	}
	for iter := 0; iter < 40; iter++ {
		mtv := make([]float64, cols)
		for j := 0; j < cols; j++ {
			for i := 0; i < rows; i++ {
				mtv[j] += M[i][j] * v[i]
			}
		}
		next := make([]float64, rows)
		var normSq float64
		for i := 0; i < rows; i++ {
			for j := 0; j < cols; j++ {
				next[i] += M[i][j] * mtv[j]
			}
			normSq += next[i] * next[i]
		}
		nm := math.Sqrt(normSq)
		if nm > 1e-15 {
			for i := range next {
				v[i] = next[i] / nm
			}
		}
	}
	return v
}

// CompressTensor3DTuckerRank1 performs a rank-(1,1,1) Higher-Order SVD compression on a 3D tensor
// and returns the core scalar, relative reconstruction error, and parameter compression ratio.
func CompressTensor3DTuckerRank1(T [][][]float64) *TuckerCompressionReport {
	d1, d2, d3 := len(T), len(T[0]), len(T[0][0])
	m1 := make([][]float64, d1)
	for i := 0; i < d1; i++ {
		m1[i] = make([]float64, d2*d3)
		for j := 0; j < d2; j++ {
			for k := 0; k < d3; k++ {
				m1[i][j*d3+k] = T[i][j][k]
			}
		}
	}
	m2 := make([][]float64, d2)
	for j := 0; j < d2; j++ {
		m2[j] = make([]float64, d1*d3)
		for i := 0; i < d1; i++ {
			for k := 0; k < d3; k++ {
				m2[j][i*d3+k] = T[i][j][k]
			}
		}
	}
	m3 := make([][]float64, d3)
	for k := 0; k < d3; k++ {
		m3[k] = make([]float64, d1*d2)
		for i := 0; i < d1; i++ {
			for j := 0; j < d2; j++ {
				m3[k][i*d2+j] = T[i][j][k]
			}
		}
	}

	u1 := tensorPowerIterTopVec(m1)
	u2 := tensorPowerIterTopVec(m2)
	u3 := tensorPowerIterTopVec(m3)

	var core float64
	var origSq float64
	for i := 0; i < d1; i++ {
		for j := 0; j < d2; j++ {
			for k := 0; k < d3; k++ {
				core += T[i][j][k] * u1[i] * u2[j] * u3[k]
				origSq += T[i][j][k] * T[i][j][k]
			}
		}
	}

	var diffSq float64
	for i := 0; i < d1; i++ {
		for j := 0; j < d2; j++ {
			for k := 0; k < d3; k++ {
				rec := core * u1[i] * u2[j] * u3[k]
				d := T[i][j][k] - rec
				diffSq += d * d
			}
		}
	}

	relErr := 0.0
	if origSq > 1e-15 {
		relErr = math.Sqrt(diffSq / origSq)
	}

	return &TuckerCompressionReport{
		Shape:            [3]int{d1, d2, d3},
		CoreScalar:       core,
		RelativeError:    relErr,
		CompressionRatio: float64(d1*d2*d3) / float64(1+d1+d2+d3),
	}
}
