package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tutte"
)

func runSummary() (tutte.Analysis, error) {
	return tutte.AnalyzeTutte(tutte.Config{
		NumVertices: 4,
		Edges: []tutte.Edge{
			{0, 1}, {0, 2}, {0, 3},
			{1, 2}, {1, 3}, {2, 3},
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
