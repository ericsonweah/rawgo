package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/radau"
)

func runSummary() (radau.IntegrateResult, error) {
	return radau.Integrate(radau.BuildRobertsonIndex1DAEBenchmark())
}

func main() {
	res, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "radau-showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Radau IIA (3-Stage Order-5 L-Stable DAE) Showcase — Accepted=%d, LUPairs=%d, StepRange=%.2e, AlgDrift=%.2e, LStable=%v\n",
		res.StepsAccepted, res.RealAndComplexLUPairs, res.StepDynamicRange, res.MaxAlgebraicOrExactError, res.LStabilityAndSplitVerified)
}
