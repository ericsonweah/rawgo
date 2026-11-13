package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/rk45"
)

func runShowcase() (rk45.IntegrateResult, error) {
	return rk45.Integrate(rk45.IntegrateRequest{
		System:           "harmonic",
		T0:               0.0,
		TEnd:             2.0 * math.Pi,
		Y0:               []float64{1.0, 0.0},
		Params:           []float64{2.0, 0.0},
		AbsTol:           1e-11,
		RelTol:           1e-10,
		DenseSampleCount: 13,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "rk45 showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
