package ukkonen

import (
	"reflect"
	"testing"
)

func TestUkkonenSuffixTreeGeneralizedLCSAndEertree(t *testing.T) {
	st, err := BuildUkkonenSuffixTree("bananas")
	if err != nil {
		t.Fatalf("BuildUkkonenSuffixTree failed: %v", err)
	}
	occs := st.SearchPattern("ana")
	if !reflect.DeepEqual(occs, []int{1, 3}) {
		t.Fatalf("expected 'ana' at [1, 3], got %v", occs)
	}
	if lrs := st.LongestRepeatedSubstring(); lrs != "ana" {
		t.Fatalf("expected LongestRepeatedSubstring 'ana', got %q", lrs)
	}
	// "banana" has 15 distinct substrings; "bananas" adds 7 new suffixes minus none = 22
	if cnt := st.CountDistinctSubstrings(); cnt != 22 {
		t.Fatalf("expected 22 distinct substrings in 'bananas', got %d", cnt)
	}

	lcs, err := GeneralizedLongestCommonSubstring([]string{
		"alpha_distributed_consensus_raft",
		"beta_consensus_raft_engine",
		"gamma_consensus_raft_log",
	})
	if err != nil {
		t.Fatalf("GeneralizedLongestCommonSubstring failed: %v", err)
	}
	if lcs != "_consensus_raft" {
		t.Fatalf("expected LCS '_consensus_raft', got %q", lcs)
	}

	eer, err := BuildEertree("ertre")
	if err != nil {
		t.Fatalf("BuildEertree failed: %v", err)
	}
	// Distinct palindromes in "ertre": "e", "r", "t", "rtr", "ertre" => 5
	if eer.DistinctPalindromes != 5 || eer.LongestPalindrome != "ertre" {
		t.Fatalf("unexpected Eertree result: %+v", eer)
	}
}
