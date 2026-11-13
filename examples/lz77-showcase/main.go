package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/lz77"
)

func runShowcase() (lz77.CompressResult, error) {
	corpus := lz77.BuildStructuredLogCorpusBenchmark()
	return lz77.Compress(lz77.CompressRequest{
		Input:    corpus,
		Strategy: "optimal",
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lz77-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
