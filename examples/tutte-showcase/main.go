package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tutte"
)

func runSummary() (tutte.Analysis, error) {
	return tutte.AnalyzeTutte(tutte.Config{
		NumVertices: 4,
		Edges: []tutte.Edge{
			{U: 0, V: 1}, {U: 0, V: 2}, {U: 0, V: 3},
			{U: 1, V: 2}, {U: 1, V: 3}, {U: 2, V: 3},
		},
		EdgeReliability: 0.9,
		ColorCountK:     4,
	})
}

func main() {
	res, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Tutte K4: spanningTrees=%d acyclicOrientations=%d R(0.9)=%.6f\n",
		res.SpanningTrees, res.AcyclicOrientations, res.AllTerminalReliability)
}
