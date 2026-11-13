package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/karger"
)

func runShowcase() (karger.MinCutResult, error) {
	n, edges := karger.BuildBarbellBridgeBenchmark()
	return karger.ComputeGlobalMinCut(karger.MinCutRequest{
		NumVertices: n,
		Edges:       edges,
		Algorithm:   "karger_stein",
		Seed:        20261110,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "karger showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
