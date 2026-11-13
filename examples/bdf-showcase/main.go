package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bdf"
)

func runSummary() (bdf.IntegrateResult, error) {
	return bdf.Integrate(bdf.BuildRobertsonStiffKineticsBenchmark())
}

func main() {
	res, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bdf-showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Gear Stiff BDF (BDF1..BDF5) Showcase — Preset=%s, Accepted=%d, MaxOrder=%d, StepRange=%.2e, MassDrift=%.2e, DahlquistWedge=%v\n",
		res.Preset, res.StepsAccepted, res.MaxOrderUsed, res.StepDynamicRange, res.MaxLinearInvariantDrift, res.DahlquistWedgeVerified)
}
