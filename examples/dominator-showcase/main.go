package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dominator"
)

func runShowcase() (dominator.AnalyzeResult, error) {
	return dominator.AnalyzeDominatorsAndSSA(dominator.AnalyzeRequest{
		NumVertices: 7,
		EntryVertex: 0,
		Edges: []dominator.CFGEdge{
			{From: 0, To: 1},
			{From: 1, To: 2},
			{From: 1, To: 5},
			{From: 2, To: 3},
			{From: 2, To: 4},
			{From: 3, To: 5},
			{From: 4, To: 5},
			{From: 5, To: 1},
			{From: 5, To: 6},
		},
		VariableDefSets: map[string][]int{
			"x": {0, 3},
			"y": {3, 4},
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dominator showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
