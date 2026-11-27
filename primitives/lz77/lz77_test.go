package lz77

import (
	"bytes"
	"strings"
	"testing"
)

func TestLZSSOptimalVsGreedyAndLZWKwKwKRoundtrip(t *testing.T) {
	corpus := BuildStructuredLogCorpusBenchmark()
	res, err := Compress(CompressRequest{
		Input:    corpus,
		Strategy: "optimal",
	})
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}
	if !res.WindowBoundsVerified || !res.OptimalBeatsGreedyVerified || !res.LZSSLosslessVerified || !res.LZWLosslessVerified {
		t.Fatalf("expected all LZSS/LZW certificates true, got %+v", res)
	}
	if res.LZSSCompressionRatio >= 0.45 || res.LZWCompressionRatio >= 0.55 {
		t.Fatalf("expected strong compression on structured log corpus, got lzss=%g lzw=%g", res.LZSSCompressionRatio, res.LZWCompressionRatio)
	}
	if res.OverlappingMatchCount < 1 {
		t.Fatalf("expected at least 1 overlapping self-referential match (offset < length), got %d", res.OverlappingMatchCount)
	}
}

func TestLZWMultiWidthGrowthAndDictionaryClearReset(t *testing.T) {
	// Generate a 16 KiB pseudo-varied binary payload that crosses 9->10->11->12 bits AND triggers CLEAR reset (> 4096 entries)
	var buf bytes.Buffer
	for i := 0; i < 600; i++ {
		buf.WriteString(strings.Repeat(string([]byte{byte(i % 251), byte((i * 7) % 253), byte((i * 13) % 255)}), 3))
		buf.WriteByte(byte(i & 0xFF))
	}
	payload := buf.Bytes()

	res, err := Compress(CompressRequest{Data: payload})
	if err != nil {
		t.Fatalf("Compress binary payload failed: %v", err)
	}
	if !res.LZSSLosslessVerified || !res.LZWLosslessVerified || !res.OptimalBeatsGreedyVerified {
		t.Fatalf("lossless roundtrip failed on 16 KiB binary payload: %+v", res)
	}
	if res.LZWMaxBitWidthReached != 12 {
		t.Fatalf("expected LZW to reach 12-bit dictionary width, got %d", res.LZWMaxBitWidthReached)
	}
}
