package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/ergodic"
)

func main() {
	p := [][]float64{
		{0.50, 0.25, 0.25},
		{0.25, 0.50, 0.25},
		{0.25, 0.25, 0.50},
	}
	rep, err := ergodic.AnalyzeMarkovChainErgodicity(p, 1e-4)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ergodic error: %v\n", err)
		os.Exit(1)
	}
	cftp, _ := ergodic.SampleCouplingFromThePast(p, 512, 99)

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"ergodic_report": rep,
		"cftp_sample":    cftp,
	})
}
