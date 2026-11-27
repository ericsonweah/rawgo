package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/opt"
)

func runShowcase() (float64, []float64, error) {
	cost := [][]float64{
		{90, 75, 75, 80},
		{35, 85, 55, 65},
		{125, 95, 90, 105},
		{45, 110, 95, 115},
	}
	hRes, err := opt.SolveHungarianAssignment(cost)
	if err != nil {
		return 0, nil, err
	}
	q := [][]float64{{1, 0}, {0, 1}}
	c := []float64{-0.7, -0.3}
	qpRes, err := opt.SolveSimplexQP(q, c, 200, 1e-9)
	if err != nil {
		return 0, nil, err
	}
	return hRes.TotalCost, qpRes.X, nil
}

func main() {
	totalCost, weights, err := runShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Opt HungarianCost=%.1f SimplexWeights=%v\n", totalCost, weights)
}
