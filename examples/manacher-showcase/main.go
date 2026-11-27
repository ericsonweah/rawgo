package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/manacher"
)

func runShowcase() (manacher.AnalyzeResult, error) {
	return manacher.Analyze(manacher.BuildCRISPRInvertedRepeatPalindromeBenchmark())
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "manacher-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
