package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/gomoryhu"
)

func runDemo() (gomoryhu.CutTreeResult, error) {
	return gomoryhu.BuildGomoryHuTree(gomoryhu.CutTreeRequest{
		NumVertices: 6,
		Edges: []gomoryhu.Edge{
			{U: 0, V: 1, Capacity: 10},
			{U: 0, V: 2, Capacity: 8},
			{U: 1, V: 2, Capacity: 5},
			{U: 1, V: 3, Capacity: 4},
			{U: 2, V: 4, Capacity: 7},
			{U: 3, V: 4, Capacity: 6},
			{U: 3, V: 5, Capacity: 9},
			{U: 4, V: 5, Capacity: 11},
		},
	})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gomoryhu-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
