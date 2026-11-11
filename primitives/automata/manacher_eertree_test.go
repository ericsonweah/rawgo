package automata

import "testing"

func TestBuildPalindromicEertreeAndManacher(t *testing.T) {
	rep := BuildPalindromicEertreeAndManacher("abacabadabacabae")
	if !rep.IsRichWord || rep.NumDistinctPalindromes != 16 || !rep.EertreeMultiplicitySumVerified || !rep.MinPartitionExactVerified {
		t.Fatalf("unexpected Eertree report on rich word: %+v", rep)
	}
	if rep.MinPartitionCount != 2 { // "abacabadabacaba" + "e"
		t.Fatalf("expected MinPartitionCount=2, got %d (%v)", rep.MinPartitionCount, rep.MinPartitionPieces)
	}
}
