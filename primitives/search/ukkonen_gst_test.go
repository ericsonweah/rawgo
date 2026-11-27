package search

import "testing"

func TestExtractMultiDocCommonSubstringAndPalindromesInSearch(t *testing.T) {
	rep := ExtractMultiDocCommonSubstringAndPalindromes([]string{
		"racecar_distributed_index",
		"cluster_distributed_index_v2",
	})
	if rep.SharedLongestCommonSubstring != "r_distributed_index" || rep.FirstDocLongestPalindrome != "racecar" {
		t.Fatalf("unexpected multi-doc GST + Eertree report: %+v", rep)
	}
}
