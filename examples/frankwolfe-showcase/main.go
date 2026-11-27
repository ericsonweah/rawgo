package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/frankwolfe"
)

func runShowcase() (frankwolfe.OptimizeResult, error) {
	Q, c := frankwolfe.BuildPortfolioSimplexBenchmark()
	return frankwolfe.Solve(frankwolfe.OptimizeRequest{
		Domain:        "simplex",
		Variant:       "away",
		Radius:        1.0,
		QuadraticQ:    Q,
		LinearC:       c,
		Tolerance:     1e-10,
		MaxIterations: 200,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "frankwolfe showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
