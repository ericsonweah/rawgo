package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/lyndon"
)

func runShowcase() (lyndon.AnalyzeResult, error) {
	return lyndon.Analyze(lyndon.BuildDeBruijnAndPlasmidLyndonBenchmark())
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lyndon-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
