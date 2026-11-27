package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/treewidth"
)

func main() {
	edges := []treewidth.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2},
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 2, V: 4},
		{U: 4, V: 5},
	}
	weights := []float64{10, 25, 30, 20, 15, 40}
	td, err := treewidth.BuildTreeDecomposition(6, edges)
	if err != nil {
		fmt.Fprintf(os.Stderr, "treewidth error: %v\n", err)
		os.Exit(1)
	}
	mwis, _ := treewidth.SolveExactMWISOnTreeDecomposition(td, edges, weights)

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"decomposition": td,
		"mwis":          mwis,
	})
}
