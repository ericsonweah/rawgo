package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/lattice"
)

func runReport() (map[string]any, error) {
	basis := [][]int64{
		{1, 1, 1},
		{-1, 0, 2},
		{3, 5, 6},
	}
	lllRes, err := lattice.LLLReduce(basis, 0.75)
	if err != nil {
		return nil, err
	}

	cvpBasis := [][]int64{
		{10, 1, 0},
		{13, 4, 2},
		{19, 7, 5},
	}
	cvpRes, err := lattice.BabaiNearestPlane(cvpBasis, []float64{64.15, 18.90, 13.10}, 0.75)
	if err != nil {
		return nil, err
	}

	sisA := [][]int64{
		{17, 29, 43, 61},
		{11, 37, 53, 71},
	}
	sisRes, err := lattice.FindSISShortVector(sisA, 97, 0.75)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"subsystem": "lattice",
		"lll":       lllRes,
		"cvp":       cvpRes,
		"sis":       sisRes,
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
