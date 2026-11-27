package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/stoerwagner"
)

func runShowcase() (stoerwagner.GlobalMinCutResult, error) {
	return stoerwagner.ComputeStoerWagnerMinCut(stoerwagner.GlobalMinCutRequest{
		NumVertices: 8,
		Edges: []stoerwagner.Edge{
			{U: 0, V: 1, Capacity: 2},
			{U: 0, V: 2, Capacity: 3},
			{U: 0, V: 3, Capacity: 3},
			{U: 1, V: 2, Capacity: 3},
			{U: 2, V: 3, Capacity: 2},
			{U: 1, V: 4, Capacity: 2},
			{U: 2, V: 6, Capacity: 2},
			{U: 4, V: 5, Capacity: 3},
			{U: 4, V: 6, Capacity: 2},
			{U: 4, V: 7, Capacity: 2},
			{U: 5, V: 6, Capacity: 1},
			{U: 5, V: 7, Capacity: 3},
			{U: 6, V: 7, Capacity: 3},
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "stoerwagner-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
