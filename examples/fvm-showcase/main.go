package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fvm"
)

func runDemo() (fvm.SimulationResult, error) {
	n := 48
	initCells := make([]float64, n)
	for i := 0; i < n; i++ {
		x := (float64(i) + 0.5) / float64(n)
		initCells[i] = 1.0 + 0.5*math.Sin(2.0*math.Pi*x)
	}
	return fvm.SimulateHyperbolicConservationFVM(fvm.SimulationRequest{
		Equation:     "burgers",
		FluxScheme:   "rusanov",
		Limiter:      "minmod",
		Boundary:     "periodic",
		DomainLength: 1.0,
		InitialCells: initCells,
		Steps:        35,
		DT:           0.004,
	})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "fvm-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
