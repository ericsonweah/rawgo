package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/vortex"
)

func runShowcase() (vortex.SimulationResult, error) {
	return vortex.SimulatePointVortices2D(vortex.SimulationRequest{
		CoreRadius: 0.05,
		TimeStep:   0.005,
		Steps:      80,
		Vortices: []vortex.PointVortex{
			{X: -0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.0, Y: 0.8, Gamma: -0.5 * math.Pi},
			{X: 0.2, Y: -0.6, Gamma: 0.75 * math.Pi},
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "vortex showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
