package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/admm"
)

func runShowcase() (admm.ADMMResult, error) {
	A := [][]float64{
		{1.0, 0.2, 0.0, 0.1, -0.1},
		{0.1, 1.0, 0.2, 0.0, 0.1},
		{0.0, 0.1, 1.0, 0.2, 0.0},
		{0.2, 0.0, 0.1, 1.0, 0.2},
		{-0.1, 0.2, 0.0, 0.1, 1.0},
		{0.8, -0.3, 0.5, 0.1, -0.2},
	}
	xTrue := []float64{2.5, 0.0, -1.8, 0.0, 0.0}
	b := make([]float64, len(A))
	for i := range A {
		for j := range xTrue {
			b[i] += A[i][j] * xTrue[j]
		}
	}
	return admm.SolveADMM(admm.ADMMRequest{
		Mode:          "lasso",
		A:             A,
		B:             b,
		Lambda:        0.15,
		Rho:           1.0,
		MaxIterations: 500,
		AbsTol:        1e-7,
		RelTol:        1e-5,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "admm showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
