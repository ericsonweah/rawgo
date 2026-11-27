package automata

import "testing"

func TestAhoCorasickMultiPatternAndSuffixAutomatonLCS(t *testing.T) {
	// 1. Classic Aho-Corasick overlapping pattern test ("he", "she", "his", "hers" in "ahishers")
	patterns := []string{"he", "she", "his", "hers"}
	ac := BuildAhoCorasick(patterns)
	matches := ac.Scan("ahishers")
	if len(matches) != 4 {
		t.Fatalf("expected 4 overlapping Aho-Corasick matches in 'ahishers', got %d: %+v", len(matches), matches)
	}
	expected := map[string]int{"his": 1, "she": 3, "he": 4, "hers": 4}
	for _, m := range matches {
		if wantStart, ok := expected[m.Pattern]; !ok || m.StartOffset != wantStart {
			t.Fatalf("unexpected match %+v", m)
		}
	}

	// 2. Suffix Automaton distinct substring count & Longest Common Substring
	// For "ababa", distinct non-empty substrings are:
	// len 1: "a", "b" (2)
	// len 2: "ab", "ba" (2)
	// len 3: "aba", "bab" (2)
	// len 4: "abab", "baba" (2)
	// len 5: "ababa" (1) -> Total = 9
	sam := BuildSuffixAutomaton("ababa")
	if cnt := sam.CountDistinctSubstrings(); cnt != 9 {
		t.Fatalf("expected 9 distinct substrings in 'ababa', got %d", cnt)
	}
	if ok, pos := sam.Contains("bab"); !ok || pos != 1 {
		t.Fatalf("expected Contains('bab')=(true, 1), got (%v, %d)", ok, pos)
	}
	if ok, _ := sam.Contains("bba"); ok {
		t.Fatalf("expected Contains('bba')=false")
	}

	samCorpus := BuildSuffixAutomaton("rawgo-zero-dependency-autonomous-engine")
	lcs, lcsLen := samCorpus.LongestCommonSubstring("high-speed-zero-dependency-autonomous-runtime")
	if lcs != "-zero-dependency-autonomous-" || lcsLen != len("-zero-dependency-autonomous-") {
		t.Fatalf("unexpected LCS: %q (%d)", lcs, lcsLen)
	}
}
