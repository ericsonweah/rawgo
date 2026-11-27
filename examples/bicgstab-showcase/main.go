package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bicgstab"
)

func runSummary() (bicgstab.SolveResult, error) {
	return bicgstab.Solve(bicgstab.Build2DAdvectionDiffusionBiCGSTABBenchmark())
}

func main() {
	res, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bicgstab-showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("ILU(0)-BiCGSTAB Showcase — Dim=%d, Iters=%d (vs %d unprecond), RelRes=%.2e, ZeroFill=%v\n",
		res.Dimension, res.Iterations, res.UnpreconditionedIterations, res.RelativeResidual, res.ZeroFillSparsityVerified)
}
