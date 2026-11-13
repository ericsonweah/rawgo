package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/trustregion"
)

type ShowcaseOutput struct {
	SaddleQuartic     trustregion.MinimizeResult `json:"saddle_quartic"`
	ChainedRosenbrock trustregion.MinimizeResult `json:"chained_rosenbrock"`
}

func runShowcase() (ShowcaseOutput, error) {
	r1, err := trustregion.Minimize(trustregion.BuildSaddleRiddenQuarticBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	r2, err := trustregion.Minimize(trustregion.BuildChainedRosenbrockTrustRegionBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	return ShowcaseOutput{SaddleQuartic: r1, ChainedRosenbrock: r2}, nil
}

func main() {
	out, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "trustregion-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
