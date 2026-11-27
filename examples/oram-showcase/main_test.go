package main

import "testing"

func TestORAMShowcase(t *testing.T) {
	oramVal, pirVal, sseHits, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if oramVal != "oblivious-val-03" || pirVal != "rec-1111" || sseHits != 2 {
		t.Fatalf("unexpected oramVal=%q pirVal=%q sseHits=%d", oramVal, pirVal, sseHits)
	}
}
