package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/waveeq"
)

func runShowcase() (waveeq.WaveSimulationResult, error) {
	return waveeq.SimulateHyperbolicWaveFDTD(waveeq.WaveSimulationRequest{
		Nx:        41,
		Ny:        41,
		WaveSpeed: 1.0,
		Steps:     50,
		Boundary:  "dirichlet",
		StandingMode: &waveeq.StandingMode{
			ModeX:     1,
			ModeY:     1,
			Amplitude: 1.0,
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		panic(err)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
}
