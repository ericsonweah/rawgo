package vector

import "testing"

func FuzzQuantizeAndSimilarity(f *testing.F) {
	f.Add(float32(0.25), float32(-0.75), float32(1.5), float32(0.0))
	f.Add(float32(100.0), float32(100.0), float32(-100.0), float32(50.0))

	f.Fuzz(func(t *testing.T, a, b, c, d float32) {
		v := []float32{a, b, c, d}
		norm := NormalizeL2(v)
		if len(norm) != 4 {
			t.Fatalf("expected length 4, got %d", len(norm))
		}
		sq := QuantizeSQ8(norm)
		deq := sq.Dequantize()
		if len(deq) != 4 {
			t.Fatalf("expected dequantized length 4, got %d", len(deq))
		}
		_ = ComputeSimilarity(MetricCosine, norm, deq)
		_ = ComputeSimilarity(MetricDotProduct, norm, deq)
		_ = ComputeSimilarity(MetricEuclideanL2, norm, deq)
	})
}
