package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/automata"
)

func runShowcase() (int, int64, string) {
	ac := automata.BuildAhoCorasick([]string{"he", "she", "his", "hers"})
	matches := ac.Scan("ahishers")

	sam := automata.BuildSuffixAutomaton("ababa")
	distinct := sam.CountDistinctSubstrings()

	sam2 := automata.BuildSuffixAutomaton("alpha-zero-dependency-omega")
	lcs, _ := sam2.LongestCommonSubstring("beta-zero-dependency-delta")
	return len(matches), distinct, lcs
}

func main() {
	mCount, distinct, lcs := runShowcase()
	fmt.Printf("Automata Matches=%d Distinct=%d LCS=%q\n", mCount, distinct, lcs)
}
