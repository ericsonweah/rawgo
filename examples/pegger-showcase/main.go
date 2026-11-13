package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/pegger"
)

func runShowcase() (pegger.ParseResult, error) {
	return pegger.ParsePEG(pegger.ParseRequest{
		StartRule:        "S",
		Rules:            pegger.BuildAnBnCnGrammar(),
		Input:            "aaaabbbbcccc",
		RequireFullMatch: true,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pegger showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Matched=%v Consumed=%d MemoEvaluations=%d LinearBound=%v\n",
		res.Matched, res.ConsumedBytes, res.Memo.TotalRuleEvaluations, res.LinearBoundVerified)
}
