package main

import (
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dmd"
)

func runShowcase() (dmd.DMDResult, error) {
	omega := 2.0 * math.Pi * 2.0 // 2.0 Hz
	dt := 0.04
	nStates := 4
	mSteps := 20
	snapshots := make([][]float64, nStates)
	for i := 0; i < nStates; i++ {
		snapshots[i] = make([]float64, mSteps)
	}
	for step := 0; step < mSteps; step++ {
		t := float64(step) * dt
		decay := math.Exp(-0.05 * t)
		for i := 0; i < nStates; i++ {
			kx := float64(i+1) * 0.5
			snapshots[i][step] = decay * math.Cos(omega*t+kx)
		}
	}
	return dmd.ComputeDMD(dmd.DMDRequest{
		Snapshots:  snapshots,
		Dt:         dt,
		TargetRank: 2,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dmd showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Rank=%d Energy=%.6f ReconL2=%e SpectralInvariantsValid=%v\n",
		res.TruncationRank, res.EnergyCapturedRatio, res.RelativeReconstructionL2, res.SpectralInvariantsValid)
}
