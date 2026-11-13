package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/cmaes"
)

type ShowcaseOutput struct {
	RotatedRosenbrock cmaes.MinimizeResult `json:"rotated_rosenbrock"`
	RotatedEllipsoid  cmaes.MinimizeResult `json:"rotated_ellipsoid"`
	RastriginIPOP     cmaes.MinimizeResult `json:"rastrigin_ipop"`
}

func runShowcase() (ShowcaseOutput, error) {
	r1, err := cmaes.Minimize(cmaes.BuildRotatedRosenbrockCMAESBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	r2, err := cmaes.Minimize(cmaes.BuildRotatedEllipsoidMetricBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	r3, err := cmaes.Minimize(cmaes.BuildMultimodalRastriginIPOPBenchmark())
	if err != nil {
		return ShowcaseOutput{}, err
	}
	return ShowcaseOutput{
		RotatedRosenbrock: r1,
		RotatedEllipsoid:  r2,
		RastriginIPOP:     r3,
	}, nil
}

func main() {
	out, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cmaes-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
