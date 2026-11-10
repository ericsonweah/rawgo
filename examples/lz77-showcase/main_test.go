package main

import "testing"

func TestLZ77Showcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.WindowBoundsVerified || !res.OptimalBeatsGreedyVerified || !res.LZSSLosslessVerified || !res.LZWLosslessVerified {
		t.Fatalf("expected all LZ77/LZSS/LZW certificates verified, got %+v", res)
	}
}
