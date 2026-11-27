package tensor

import "testing"

func TestCompressTensor3DTuckerRank1InTensor(t *testing.T) {
	a := []float64{1, 2, 3}
	b := []float64{2, 4, 6}
	c := []float64{1, -1, 2}
	T := make([][][]float64, 3)
	for i := 0; i < 3; i++ {
		T[i] = make([][]float64, 3)
		for j := 0; j < 3; j++ {
			T[i][j] = make([]float64, 3)
			for k := 0; k < 3; k++ {
				T[i][j][k] = a[i] * b[j] * c[k]
			}
		}
	}
	rep := CompressTensor3DTuckerRank1(T)
	if rep.RelativeError > 1e-9 || rep.CompressionRatio <= 2.5 {
		t.Fatalf("unexpected Tucker HOSVD compression report: %+v", rep)
	}
}
