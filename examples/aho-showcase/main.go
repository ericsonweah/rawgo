package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/aho"
)

func runSummary() (aho.ScanSummary, error) {
	return aho.ScanMultiPattern(aho.ScanRequest{
		Patterns:          []string{"he", "she", "his", "hers"},
		Text:              "ushers",
		RedactReplacement: "***",
	})
}

func main() {
	res, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Aho-Corasick: states=%d matches=%d redacted=%q\n",
		res.AutomatonStates, res.TotalMatches, res.RedactedText)
}
