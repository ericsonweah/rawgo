package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/cyk"
)

func runShowcase() (cyk.ParseResult, error) {
	return cyk.ParsePCFG(cyk.ParseRequest{
		StartSymbol: "S",
		Rules: []cyk.Rule{
			{LHS: "S", RHS: []string{"NP", "VP"}, Probability: 1.0},
			{LHS: "VP", RHS: []string{"V", "NP"}, Probability: 0.70},
			{LHS: "VP", RHS: []string{"VP", "PP"}, Probability: 0.30},
			{LHS: "NP", RHS: []string{"NP", "PP"}, Probability: 0.40},
			{LHS: "NP", RHS: []string{"astronauts"}, Probability: 0.25},
			{LHS: "NP", RHS: []string{"satellites"}, Probability: 0.20},
			{LHS: "NP", RHS: []string{"telescopes"}, Probability: 0.15},
			{LHS: "PP", RHS: []string{"P", "NP"}, Probability: 1.0},
			{LHS: "V", RHS: []string{"track"}, Probability: 1.0},
			{LHS: "P", RHS: []string{"with"}, Probability: 1.0},
		},
		Tokens: []string{"astronauts", "track", "satellites", "with", "telescopes"},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cyk-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
