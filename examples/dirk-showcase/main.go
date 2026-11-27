package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dirk"
)

type ShowcaseOutput struct {
	RobertsonSDIRK4          dirk.IntegrateResult `json:"robertson_sdirk4"`
	ProtheroRobinsonESDIRK32 dirk.IntegrateResult `json:"prothero_robinson_esdirk32"`
}

func runShowcase() (ShowcaseOutput, error) {
	r1, err := dirk.Integrate(dirk.BuildRobertsonSDIRKDAEBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	r2, err := dirk.Integrate(dirk.BuildProtheroRobinsonESDIRKStageOrderBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	return ShowcaseOutput{
		RobertsonSDIRK4:          r1,
		ProtheroRobinsonESDIRK32: r2,
	}, nil
}

func main() {
	out, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dirk-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
