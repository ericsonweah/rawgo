package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/nmf"
)

func runShowcase() (nmf.FactorizeResult, error) {
	wTrue := [][]float64{
		{2.0, 0.2},
		{1.5, 0.5},
		{0.3, 1.8},
		{0.1, 2.2},
		{1.2, 1.1},
	}
	hTrue := [][]float64{
		{1.5, 0.4, 2.0, 0.2, 1.1},
		{0.2, 1.9, 0.3, 2.1, 1.3},
	}
	V := make([][]float64, len(wTrue))
	for i := range wTrue {
		V[i] = make([]float64, len(hTrue[0]))
		for j := range hTrue[0] {
			V[i][j] = wTrue[i][0]*hTrue[0][j] + wTrue[i][1]*hTrue[1][j]
		}
	}
	return nmf.FactorizeNMF(nmf.FactorizeRequest{
		V:             V,
		Rank:          2,
		Objective:     "frobenius",
		MaxIterations: 500,
		Tolerance:     1e-10,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "nmf-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
