package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/hypergraph"
)

func runSummary() (hypergraph.Analysis, error) {
	return hypergraph.AnalyzeHypergraph(hypergraph.Config{
		NumVertices: 7,
		Hyperedges: [][]int{
			{0, 1, 3}, {1, 2, 4}, {2, 3, 5}, {3, 4, 6},
			{4, 5, 0}, {5, 6, 1}, {6, 0, 2},
		},
	})
}

func main() {
	res, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Hypergraph Fano: transversals=%d minHit=%d propB=%v\n",
		len(res.MinimalTransversals), res.MinHittingSetSize, res.HasPropertyB2Color)
}
