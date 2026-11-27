package csa

import (
	"reflect"
	"testing"
)

func TestCSAPsiNavigationKasaiLCPAndMaximalExactMatches(t *testing.T) {
	text := []byte("banana_bandana_bananas")
	idx := BuildCSA(text, 4)

	// 1. Verify LookupSA reconstructs every unsampled SA entry via Psi-walking
	for rank := 0; rank < idx.N; rank++ {
		got := idx.LookupSA(rank)
		want := idx.fullSA[rank]
		if got != want {
			t.Fatalf("LookupSA(%d) = %d, want %d", rank, got, want)
		}
	}

	// 2. Pattern search via Psi navigation
	hits := idx.SearchPattern([]byte("ana"))
	wantHits := []int{1, 3, 11, 16, 18}
	if !reflect.DeepEqual(hits, wantHits) {
		t.Fatalf("SearchPattern(\"ana\") = %v, want %v", hits, wantHits)
	}

	// 3. Kasai LCP & LongestCommonExtension
	lce := idx.LongestCommonExtension(0, 15) // "banana_..." vs "bananas" -> "banana" (len 6)
	if lce != 6 {
		t.Fatalf("expected LCE(0, 15) == 6 (\"banana\"), got %d", lce)
	}
	lrs, lrsLen := idx.LongestRepeatedSubstring()
	if lrs != "ana_ban" || lrsLen != 7 {
		t.Fatalf("expected LongestRepeatedSubstring = (\"ana_ban\", 7), got (%q, %d)", lrs, lrsLen)
	}

	// 4. Maximal Exact Matches (MEMs)
	query := []byte("xyz_bandana_123_bananas!")
	mems := idx.FindMaximalExactMatches(query, 6)
	if len(mems) < 2 {
		t.Fatalf("expected at least 2 MEMs of length >= 6, got %+v", mems)
	}
	if mems[0].Substring != "_bandana_" || mems[1].Substring != "_bananas" {
		t.Fatalf("unexpected MEM substrings: %+v", mems)
	}
}
