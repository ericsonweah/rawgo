package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/chordal"
)

func main() {
	edges := []chordal.Edge{
		{U: 0, V: 1}, {U: 0, V: 2}, {U: 0, V: 3},
		{U: 1, V: 2}, {U: 1, V: 3}, {U: 2, V: 3},
		{U: 4, V: 1}, {U: 4, V: 2}, {U: 4, V: 3},
	}
	rep, err := chordal.AnalyzeChordalGraph(5, edges)
	if err != nil {
		fmt.Fprintf(os.Stderr, "chordal error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
