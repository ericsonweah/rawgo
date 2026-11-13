package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/fem"
)

func runSummary() (fem.Solution, error) {
	return fem.SolveEllipticP12D(fem.Config{
		GridNx:                10,
		GridNy:                10,
		Alpha:                 1.0,
		Kappa:                 1.0,
		ManufacturedEigenmode: true,
	})
}

func main() {
	sol, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("FEM P1 2D: tris=%d dofs=%d center=%.5f l2Err=%.5f energy=%.4f\n",
		sol.NumTriangles, sol.InteriorDOFs, sol.CenterValue, sol.L2Error, sol.EnergyNorm)
}
