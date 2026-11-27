package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/christofides"
)

func runDemo() (christofides.TSPResult, error) {
	return christofides.SolveMetricTSP(christofides.TSPRequest{
		Points: []christofides.Point2D{
			{X: 0, Y: 0},
			{X: 2, Y: 0},
			{X: 4, Y: 0},
			{X: 4, Y: 2},
			{X: 4, Y: 4},
			{X: 2, Y: 4},
			{X: 0, Y: 4},
			{X: 0, Y: 2},
		},
		HeldKarpSteps: 80,
	})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "christofides-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
