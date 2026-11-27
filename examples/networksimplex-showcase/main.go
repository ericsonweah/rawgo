package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/networksimplex"
)

type ShowcaseOutput struct {
	SupplyChain   networksimplex.CirculationResult `json:"supply_chain"`
	NegativeCycle networksimplex.CirculationResult `json:"negative_cycle"`
}

func runShowcase() (ShowcaseOutput, error) {
	r1, err := networksimplex.Solve(networksimplex.BuildGlobalSupplyChainCirculationBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	r2, err := networksimplex.Solve(networksimplex.BuildNegativeCycleArbitrageCirculationBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	return ShowcaseOutput{SupplyChain: r1, NegativeCycle: r2}, nil
}

func main() {
	out, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "networksimplex-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
