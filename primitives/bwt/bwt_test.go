package bwt

import (
	"bytes"
	"testing"
)

func TestSAISBWTCompressionAndBinaryLosslessInversion(t *testing.T) {
	// 1. Repetitive text benchmark triggering recursive SA-IS LMS naming + RLE0 compression
	corpus, queries := BuildRepetitiveCorpusBenchmark()
	res, err := Transform(TransformRequest{
		Input:         corpus,
		QueryPatterns: queries,
	})
	if err != nil {
		t.Fatalf("Transform failed: %v", err)
	}
	if !res.SAISOrderVerified || !res.LFBijectionVerified || !res.MTFRoundtripVerified || !res.ExactLosslessInversionVerified {
		t.Fatalf("expected all BWT/SA-IS certificates true, got %+v", res)
	}
	if res.ReconstructedString != corpus {
		t.Fatalf("reconstructed string mismatch")
	}
	if res.SAISRecursionDepth < 2 {
		t.Fatalf("expected multi-level SA-IS recursion depth >= 2 on repetitive corpus, got %d", res.SAISRecursionDepth)
	}
	if res.CompressionRatio >= 0.55 {
		t.Fatalf("expected BWT+MTF+RLE0 compression ratio < 0.55 on repetitive corpus, got %v", res.CompressionRatio)
	}
	wantCounts := map[string]int{"mississippi": 6, "banana": 12, "abra": 12, "xyz": 0}
	for _, pc := range res.PatternCounts {
		if pc.Count != wantCounts[pc.Pattern] {
			t.Fatalf("pattern %q count=%d, want %d", pc.Pattern, pc.Count, wantCounts[pc.Pattern])
		}
	}

	// 2. Arbitrary binary payload containing interior 0x00 and 0xFF bytes
	bin := []byte{0x00, 0xFF, 0x00, 0x00, 0x42, 0xFF, 0x00, 0x42, 0x00, 0xFF, 0x00, 0x00, 0x42, 0xFF}
	binRes, err := Transform(TransformRequest{Data: bin})
	if err != nil {
		t.Fatalf("binary Transform failed: %v", err)
	}
	if !binRes.SAISOrderVerified || !binRes.LFBijectionVerified || !binRes.ExactLosslessInversionVerified {
		t.Fatalf("expected binary BWT certificates true, got %+v", binRes)
	}
	decoded, lfOK, err := InvertBWT(binRes.BWTBytes, binRes.SentinelIndex)
	if err != nil || !lfOK || !bytes.Equal(decoded, bin) {
		t.Fatalf("binary InvertBWT mismatch: got %x, want %x (lfOK=%v, err=%v)", decoded, bin, lfOK, err)
	}

	// 3. Negative check
	if _, err := Transform(TransformRequest{}); err == nil {
		t.Fatalf("expected error on empty TransformRequest")
	}
}
