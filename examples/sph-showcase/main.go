package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sph"
)

func runShowcase() (sph.SimulationResult, error) {
	var particles []sph.Particle
	dx := 0.05
	for ix := 0; ix < 5; ix++ {
		for iy := 0; iy < 5; iy++ {
			particles = append(particles, sph.Particle{
				X:    0.05 + float64(ix)*dx,
				Y:    0.05 + float64(iy)*dx,
				Mass: 1000.0 * dx * dx,
			})
		}
	}
	return sph.SimulateSPH2D(sph.SimulationRequest{
		DomainWidth:         1.0,
		DomainHeight:        1.0,
		SmoothingLength:     0.065,
		RestDensity:         1000.0,
		SoundSpeed:          15.0,
		TaitGamma:           7.0,
		ArtificialViscosity: 0.15,
		GravityX:            0.0,
		GravityY:            -9.81,
		Restitution:         0.5,
		TimeStep:            0.0005,
		Steps:               35,
		Particles:           particles,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sph-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
