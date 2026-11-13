package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/rpca"
)

func runShowcase() (rpca.PCPResult, error) {
	M, _, _ := rpca.BuildCorruptedRank1Benchmark(12, 10)
	return rpca.SolvePCP(rpca.PCPRequest{
		Matrix:    M,
		Tolerance: 1e-8,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "rpca showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
