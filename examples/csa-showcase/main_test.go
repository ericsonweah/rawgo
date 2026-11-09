package main

import (
	"testing"

	"rawgo.local/primitives/csa"
)

func TestCSAShowcase(t *testing.T) {
	idx := csa.BuildCSA([]byte("ACGTACGT_GATTACA_ACGTACGT"), 4)
	lrs, lrsLen := idx.LongestRepeatedSubstring()
	if lrs != "ACGTACGT" || lrsLen != 8 {
		t.Fatalf("expected LRS ACGTACGT (8), got %q (%d)", lrs, lrsLen)
	}
}
