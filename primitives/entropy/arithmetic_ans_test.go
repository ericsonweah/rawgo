package entropy

import "testing"

func TestCompressArithmeticAndCompareEntropyCodecsSkewed(t *testing.T) {
	buf := make([]byte, 2048)
	for i := range buf {
		if i%25 == 0 {
			buf[i] = 'B'
		} else {
			buf[i] = 'A'
		}
	}
	rep, err := CompressArithmeticAndCompareEntropyCodecs(buf)
	if err != nil {
		t.Fatalf("CompressArithmeticAndCompareEntropyCodecs failed: %v", err)
	}
	if !rep.LosslessRoundtripVerified || !rep.BeatsHuffmanFloorVerified {
		t.Fatalf("expected lossless roundtrip & sub-Huffman compression on skewed source, got %+v", rep)
	}
}
