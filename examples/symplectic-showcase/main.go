package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/symplectic"
)

func runShowcase() (symplectic.IntegrateResult, error) {
	q0, p0 := symplectic.BuildEccentricKeplerBenchmark()
	return symplectic.Integrate(symplectic.IntegrateRequest{
		System:     "kepler",
		Method:     "yoshida6",
		Q0:         q0,
		P0:         p0,
		StepSize:   2.0 * math.Pi / 400.0,
		Steps:      400,
		MaxSamples: 8,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "symplectic showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
