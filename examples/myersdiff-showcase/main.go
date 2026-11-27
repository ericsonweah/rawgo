package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/myersdiff"
)

func runSummary() (myersdiff.DiffResult, error) {
	return myersdiff.Diff(myersdiff.BuildSourceRefactoringDiffBenchmark())
}

func main() {
	res, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "myersdiff-showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Myers O(ND) Linear-Space Diff Showcase — Old=%d, New=%d, SES_D=%d, LCS=%d, UnifiedRoundtrip=%v\n",
		res.OldLineCount, res.NewLineCount, res.EditDistance, res.LCSLength, res.UnifiedDiffRoundtripVerified)
}
