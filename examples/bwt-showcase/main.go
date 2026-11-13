package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bwt"
)

func runShowcase() (bwt.TransformResult, error) {
	corpus, queries := bwt.BuildRepetitiveCorpusBenchmark()
	return bwt.Transform(bwt.TransformRequest{
		Input:         corpus,
		QueryPatterns: queries,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bwt showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
