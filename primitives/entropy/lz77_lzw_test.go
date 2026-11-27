package entropy

import (
	"strings"
	"testing"
)

func TestCompressLempelZivOptimalAndLZW(t *testing.T) {
	payload := []byte(strings.Repeat(`{"service":"orders","status":200}_abababababab_aaaaaaaaaaaa_`, 8))
	rep, err := CompressLempelZivOptimalAndLZW(payload)
	if err != nil {
		t.Fatalf("CompressLempelZivOptimalAndLZW failed: %v", err)
	}
	if !rep.OptimalBeatsGreedyVerified || !rep.LZSSLosslessVerified || !rep.LZWLosslessVerified {
		t.Fatalf("unexpected Lempel-Ziv report: %+v", rep)
	}
	if rep.LZSSCompressionRatio >= 0.40 {
		t.Fatalf("expected < 0.40 LZSS ratio, got %g", rep.LZSSCompressionRatio)
	}
}
