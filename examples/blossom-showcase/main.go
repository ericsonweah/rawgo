package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/blossom"
)

func runShowcase() (blossom.MatchingResult, error) {
	n, edges := blossom.BuildWeightedBlossomBenchmark()
	return blossom.SolveMatching(blossom.MatchingRequest{
		NumVertices: n,
		Edges:       edges,
		Weighted:    true,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "blossom showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
