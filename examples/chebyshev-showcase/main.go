package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/chebyshev"
)

func runShowcase() (chebyshev.SolveResult, error) {
	req := chebyshev.BuildHelmholtzSpectralBenchmark()
	return chebyshev.Solve(req)
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "chebyshev-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
