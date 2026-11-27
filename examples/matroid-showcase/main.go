package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/matroid"
)

func runReport() (map[string]any, error) {
	edges := []matroid.ColoredEdge{
		{ID: 10, U: 0, V: 1, Color: 0, Weight: 10},
		{ID: 20, U: 1, V: 2, Color: 0, Weight: 9},
		{ID: 30, U: 0, V: 1, Color: 1, Weight: 8},
		{ID: 40, U: 2, V: 3, Color: 2, Weight: 7},
	}
	inter, err := matroid.IntersectGraphicAndPartitionMatroids(4, edges, map[int]int{0: 1, 1: 1, 2: 1})
	if err != nil {
		return nil, err
	}
	greedy, err := matroid.SolveRadoEdmondsGreedy(4, edges)
	if err != nil {
		return nil, err
	}
	sub, err := matroid.MaximizeSubmodularCoverage(
		[]float64{10, 10, 5, 5, 2},
		[][]int{{0, 1}, {1, 2, 3}, {3, 4}},
		2,
	)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"subsystem":    "matroid",
		"intersection": inter,
		"greedy":       greedy,
		"submodular":   sub,
	}, nil
}

func main() {
	rep, err := runReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
