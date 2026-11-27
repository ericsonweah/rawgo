package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/lbfgs"
)

func runShowcase() (lbfgs.MinimizeResult, error) {
	req := lbfgs.BuildChainedRosenbrockBenchmark(6)
	return lbfgs.Minimize(req)
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lbfgs-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
