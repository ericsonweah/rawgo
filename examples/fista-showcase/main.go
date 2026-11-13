package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fista"
)

func main() {
	lassoRes, err := fista.Solve(fista.BuildCorrelatedLassoFISTABenchmark())
	if err != nil {
		fmt.Fprintf(os.Stderr, "fista Lasso benchmark failed: %v\n", err)
		os.Exit(1)
	}
	grpReq, simReq := fista.BuildGroupLassoAndSimplexBenchmarks()
	grpRes, err := fista.Solve(grpReq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fista Group-Lasso benchmark failed: %v\n", err)
		os.Exit(1)
	}
	simRes, err := fista.Solve(simReq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fista Simplex benchmark failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(map[string]any{
		"correlated_lasso_fista": lassoRes,
		"group_lasso_l21":        grpRes,
		"simplex_projection":     simRes,
	}, "", "  ")
	fmt.Println(string(out))
}
