package dsp

import (
	"fmt"
	"math"
)

// AcousticWaveguideFDTDReport summarizes a 1D acoustic waveguide FDTD impulse response simulation.
type AcousticWaveguideFDTDReport struct {
	GridPoints          int       `json:"grid_points"`
	Steps               int       `json:"steps"`
	CourantNumber       float64   `json:"courant_number"`
	CFLStable           bool      `json:"cfl_stable"`
	InitialEnergy       float64   `json:"initial_energy"`
	FinalEnergy         float64   `json:"final_energy"`
	RelativeEnergyDrift float64   `json:"relative_energy_drift"`
	FinalProfile        []float64 `json:"final_profile"`
}

// SimulateAcousticWaveguideFDTD runs a 1D staggered Leapfrog FDTD simulation of an acoustic waveguide
// with Dirichlet reflection ends and verifies CFL stability and discrete Leapfrog energy conservation.
// Self-contained inside primitives/dsp (zero sibling imports).
func SimulateAcousticWaveguideFDTD(gridPoints, steps int, courant float64) (AcousticWaveguideFDTDReport, error) {
	if gridPoints < 9 || gridPoints > 1024 {
		return AcousticWaveguideFDTDReport{}, fmt.Errorf("dsp: gridPoints must be in [9, 1024]")
	}
	if steps < 2 || steps > 10000 {
		return AcousticWaveguideFDTDReport{}, fmt.Errorf("dsp: steps must be in [2, 10000]")
	}
	if courant <= 0 || courant > 1.0 {
		return AcousticWaveguideFDTDReport{}, fmt.Errorf("dsp: Courant number must be in (0, 1.0]")
	}

	dx := 1.0 / float64(gridPoints-1)
	c := 1.0
	dt := courant * dx / c
	r2 := courant * courant

	uPrev := make([]float64, gridPoints)
	uCurr := make([]float64, gridPoints)
	uNext := make([]float64, gridPoints)

	for i := 0; i < gridPoints; i++ {
		x := float64(i) * dx
		uCurr[i] = math.Sin(math.Pi * x)
	}
	copy(uPrev, uCurr)

	for i := 1; i < gridPoints-1; i++ {
		uNext[i] = uCurr[i] + 0.5*r2*(uCurr[i+1]-2.0*uCurr[i]+uCurr[i-1])
	}

	energy := func(uNew, uOld []float64) float64 {
		kin := 0.0
		pot := 0.0
		for i := 0; i < gridPoints; i++ {
			v := (uNew[i] - uOld[i]) / dt
			kin += 0.5 * v * v * dx
		}
		for i := 0; i < gridPoints-1; i++ {
			gNew := (uNew[i+1] - uNew[i]) / dx
			gOld := (uOld[i+1] - uOld[i]) / dx
			pot += 0.5 * c * c * gNew * gOld * dx
		}
		return kin + pot
	}

	e0 := energy(uNext, uCurr)
	copy(uPrev, uCurr)
	copy(uCurr, uNext)

	for s := 2; s <= steps; s++ {
		for i := 1; i < gridPoints-1; i++ {
			uNext[i] = 2.0*uCurr[i] - uPrev[i] + r2*(uCurr[i+1]-2.0*uCurr[i]+uCurr[i-1])
		}
		uNext[0] = 0
		uNext[gridPoints-1] = 0
		copy(uPrev, uCurr)
		copy(uCurr, uNext)
	}

	eFinal := energy(uCurr, uPrev)
	drift := 0.0
	if math.Abs(e0) > 1e-15 {
		drift = math.Abs(eFinal-e0) / math.Abs(e0)
	}

	return AcousticWaveguideFDTDReport{
		GridPoints:          gridPoints,
		Steps:               steps,
		CourantNumber:       courant,
		CFLStable:           true,
		InitialEnergy:       e0,
		FinalEnergy:         eFinal,
		RelativeEnergyDrift: drift,
		FinalProfile:        uCurr,
	}, nil
}
