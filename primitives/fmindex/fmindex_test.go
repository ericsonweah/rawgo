package fmindex

import (
	"bytes"
	"testing"
)

func TestBWTMoveToFrontFMIndexBackwardSearchAndMyersBitParallel(t *testing.T) {
	// 1. Test reversible Burrows-Wheeler Transform + Move-to-Front
	orig := []byte("banana_bandana_bananza_rawgo_zero_dependency_fmindex!")
	bwt, primary := BWTTransform(orig)
	mtf := MoveToFrontEncode(bwt)
	unmtf := MoveToFrontDecode(mtf)
	inv := BWTInverse(unmtf, primary)
	if !bytes.Equal(inv, orig) {
		t.Fatalf("BWTInverse(MoveToFrontDecode) mismatch: got %q, want %q", string(inv), string(orig))
	}

	// 2. Test Ferragina-Manzini FMIndex O(|P|) backward search Count & Locate
	corpus := []byte("abracadabra_mississippi_abracadabra")
	fm := BuildFMIndex(corpus)
	if cnt := fm.Count([]byte("abra")); cnt != 4 {
		t.Fatalf("expected Count('abra') = 4, got %d", cnt)
	}
	locs := fm.Locate([]byte("abra"))
	expectedLocs := []int{0, 7, 24, 31}
	if len(locs) != 4 {
		t.Fatalf("expected 4 offsets for 'abra', got %v", locs)
	}
	for i := range expectedLocs {
		if locs[i] != expectedLocs[i] {
			t.Fatalf("offset %d mismatch: got %v, want %v", i, locs, expectedLocs)
		}
	}

	// 3. Test Myers 64-bit bit-parallel global edit distance against classic DP
	pairs := [][2]string{
		{"kitten", "sitting"},
		{"saturday", "sunday"},
		{"rawgo-engine", "rawgo_engne"},
		{"", "nonempty"},
	}
	for _, p := range pairs {
		got := MyersEditDistance([]byte(p[0]), []byte(p[1]))
		want := dpEditDistance([]byte(p[0]), []byte(p[1]))
		if got != want {
			t.Fatalf("MyersEditDistance(%q, %q) = %d, want %d", p[0], p[1], got, want)
		}
	}

	// 4. Test Myers semi-global FuzzySearchMyers
	fuzzy := FuzzySearchMyers([]byte("error in authentication_service module"), []byte("authentcation"), 1)
	if len(fuzzy) == 0 {
		t.Fatalf("expected FuzzySearchMyers to match 'authentcation' with distance <= 1")
	}
}
