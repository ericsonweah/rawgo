package sim

import (
	"fmt"
	"math"
)

// FVMConservationReport summarizes a 1D MUSCL-Minmod Rusanov Finite Volume conservation simulation.
type FVMConservationReport struct {
	NumCells          int       `json:"num_cells"`
	Steps             int       `json:"steps"`
	InitialMass       float64   `json:"initial_mass"`
	FinalMass         float64   `json:"final_mass"`
	MassDefect        float64   `json:"mass_defect"`
	MassConserved     bool      `json:"mass_conserved"`
	InitialTV         float64   `json:"initial_tv"`
	FinalTV           float64   `json:"final_tv"`
	MaxTVStepIncrease float64   `json:"max_tv_step_increase"`
	TVDVerified       bool      `json:"tvd_verified"`
	FinalCells        []float64 `json:"final_cells"`
}

func simMinmod(a, b float64) float64 {
	if a*b <= 0 {
		return 0
	}
	if math.Abs(a) < math.Abs(b) {
		return a
	}
	return b
}

func simTotalVariationPeriodic(u []float64) float64 {
	tv := 0.0
	for i := 0; i < len(u)-1; i++ {
		tv += math.Abs(u[i+1] - u[i])
	}
	if len(u) > 1 {
		tv += math.Abs(u[0] - u[len(u)-1])
	}
	return tv
}

// SimulateTrafficShockwaveFVM1D evolves a periodic 1D Burgers conservation wave
// using a 2nd-order MUSCL-Minmod TVD slope limiter, Rusanov numerical fluxes, and SSP-RK2 time stepping.
func SimulateTrafficShockwaveFVM1D(initialCells []float64, domainLength float64, steps int, dt float64) (FVMConservationReport, error) {
	n := len(initialCells)
	if n < 4 || steps <= 0 || dt <= 0 {
		return FVMConservationReport{}, fmt.Errorf("sim: valid initialCells (>=4), steps > 0, and dt > 0 required")
	}
	if domainLength <= 0 {
		domainLength = 1.0
	}
	dx := domainLength / float64(n)
	u := make([]float64, n)
	copy(u, initialCells)

	idxWrap := func(i int) int {
		m := i % n
		if m < 0 {
			m += n
		}
		return m
	}

	evolveRHS := func(state []float64) []float64 {
		slopes := make([]float64, n)
		for i := 0; i < n; i++ {
			duL := state[i] - state[idxWrap(i-1)]
			duR := state[idxWrap(i+1)] - state[i]
			slopes[i] = simMinmod(duL, duR)
		}
		fluxes := make([]float64, n+1)
		for face := 0; face < n; face++ {
			l := idxWrap(face - 1)
			r := idxWrap(face)
			uL := state[l] + 0.5*slopes[l]
			uR := state[r] - 0.5*slopes[r]
			fL := 0.5 * uL * uL
			fR := 0.5 * uR * uR
			sMax := math.Max(math.Abs(uL), math.Abs(uR))
			fluxes[face] = 0.5*(fL+fR) - 0.5*sMax*(uR-uL)
		}
		fluxes[n] = fluxes[0]
		rhs := make([]float64, n)
		for i := 0; i < n; i++ {
			rhs[i] = -(fluxes[i+1] - fluxes[i]) / dx
		}
		return rhs
	}

	initMass := 0.0
	for _, v := range u {
		initMass += v * dx
	}
	initTV := simTotalVariationPeriodic(u)
	prevTV := initTV
	maxInc := 0.0

	for step := 0; step < steps; step++ {
		k1 := evolveRHS(u)
		uStar := make([]float64, n)
		for i := 0; i < n; i++ {
			uStar[i] = u[i] + dt*k1[i]
		}
		k2 := evolveRHS(uStar)
		for i := 0; i < n; i++ {
			u[i] = 0.5*u[i] + 0.5*(uStar[i]+dt*k2[i])
		}
		curTV := simTotalVariationPeriodic(u)
		if curTV-prevTV > maxInc {
			maxInc = curTV - prevTV
		}
		prevTV = curTV
	}

	finalMass := 0.0
	for _, v := range u {
		finalMass += v * dx
	}
	defect := math.Abs(finalMass - initMass)

	return FVMConservationReport{
		NumCells:          n,
		Steps:             steps,
		InitialMass:       initMass,
		FinalMass:         finalMass,
		MassDefect:        defect,
		MassConserved:     defect <= 1e-12,
		InitialTV:         initTV,
		FinalTV:           prevTV,
		MaxTVStepIncrease: maxInc,
		TVDVerified:       maxInc <= 1e-11,
		FinalCells:        u,
	}, nil
}
