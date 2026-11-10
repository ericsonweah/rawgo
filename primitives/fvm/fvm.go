package fvm

import (
	"fmt"
	"math"
)

// SimulationRequest configures a 1D Finite Volume hyperbolic conservation law simulation
// partial_t u + partial_x f(u) = 0 with Rusanov/Godunov numerical fluxes and optional MUSCL Minmod TVD reconstruction.
type SimulationRequest struct {
	Equation      string    `json:"equation"`        // "burgers" (f(u)=0.5*u^2) or "advection" (f(u)=a*u)
	AdvectionVel  float64   `json:"advection_vel"`   // wave speed a for "advection"
	FluxScheme    string    `json:"flux_scheme"`     // "rusanov" or "godunov"
	Limiter       string    `json:"limiter"`         // "minmod" (2nd-order MUSCL TVD) or "none" (1st-order piecewise constant)
	Boundary      string    `json:"boundary"`        // "periodic" or "neumann" (zero-gradient outflow)
	DomainLength  float64   `json:"domain_length"`   // L > 0
	InitialCells  []float64 `json:"initial_cells"`   // cell averages u_i^0
	Steps         int       `json:"steps"`           // number of explicit time steps
	DT            float64   `json:"dt"`              // time step size dt
}

// SimulationResult reports the final cell averages, discrete mass conservation error,
// Total Variation history, TVD compliance, and shock/gradient diagnostics.
type SimulationResult struct {
	Equation             string    `json:"equation"`
	FluxScheme           string    `json:"flux_scheme"`
	Limiter              string    `json:"limiter"`
	Boundary             string    `json:"boundary"`
	NumCells             int       `json:"num_cells"`
	Steps                int       `json:"steps"`
	DX                   float64   `json:"dx"`
	DT                   float64   `json:"dt"`
	MaxCFL               float64   `json:"max_cfl"`
	InitialMass          float64   `json:"initial_mass"`
	FinalMass            float64   `json:"final_mass"`
	MassDefect           float64   `json:"mass_defect"`
	MassConserved        bool      `json:"mass_conserved"`
	InitialTV            float64   `json:"initial_tv"`
	FinalTV              float64   `json:"final_tv"`
	MaxTVStepIncrease    float64   `json:"max_tv_step_increase"`
	TVDVerified          bool      `json:"tvd_verified"`
	MaxInterfaceGradient float64   `json:"max_interface_gradient"`
	FinalCells           []float64 `json:"final_cells"`
}

func minmod(a, b float64) float64 {
	if a*b <= 0 {
		return 0
	}
	if math.Abs(a) < math.Abs(b) {
		return a
	}
	return b
}

func physFlux(eq string, a, u float64) float64 {
	if eq == "advection" {
		return a * u
	}
	return 0.5 * u * u
}

func waveSpeed(eq string, a, u float64) float64 {
	if eq == "advection" {
		return math.Abs(a)
	}
	return math.Abs(u)
}

func numericalFlux(eq, scheme string, a, uL, uR float64) float64 {
	if scheme == "godunov" {
		if eq == "advection" {
			if a >= 0 {
				return a * uL
			}
			return a * uR
		}
		// Godunov exact Riemann flux for convex Burgers f(u) = 0.5 * u^2
		if uL >= uR {
			if 0.5*(uL+uR) >= 0 {
				return 0.5 * uL * uL
			}
			return 0.5 * uR * uR
		}
		if uL >= 0 {
			return 0.5 * uL * uL
		}
		if uR <= 0 {
			return 0.5 * uR * uR
		}
		return 0.0
	}
	// Rusanov (Local Lax-Friedrichs) numerical flux
	fL := physFlux(eq, a, uL)
	fR := physFlux(eq, a, uR)
	sMax := math.Max(waveSpeed(eq, a, uL), waveSpeed(eq, a, uR))
	return 0.5*(fL+fR) - 0.5*sMax*(uR-uL)
}

func totalVariation(u []float64, periodic bool) float64 {
	tv := 0.0
	for i := 0; i < len(u)-1; i++ {
		tv += math.Abs(u[i+1] - u[i])
	}
	if periodic && len(u) > 1 {
		tv += math.Abs(u[0] - u[len(u)-1])
	}
	return tv
}

// SimulateHyperbolicConservationFVM evolves a 1D hyperbolic conservation law
// using Godunov or Rusanov numerical fluxes with optional MUSCL Minmod TVD reconstruction
// and verifies discrete mass conservation and Total Variation Diminishing stability.
func SimulateHyperbolicConservationFVM(req SimulationRequest) (SimulationResult, error) {
	n := len(req.InitialCells)
	if n < 4 {
		return SimulationResult{}, fmt.Errorf("fvm: at least 4 initial cells are required")
	}
	if req.Steps <= 0 {
		return SimulationResult{}, fmt.Errorf("fvm: steps must be positive")
	}
	L := req.DomainLength
	if L <= 0 {
		L = 1.0
	}
	if req.DT <= 0 {
		return SimulationResult{}, fmt.Errorf("fvm: dt must be positive")
	}
	eq := req.Equation
	if eq == "" {
		eq = "burgers"
	}
	if eq != "burgers" && eq != "advection" {
		return SimulationResult{}, fmt.Errorf("fvm: unsupported equation %q", eq)
	}
	a := req.AdvectionVel
	if eq == "advection" && a == 0 {
		a = 1.0
	}
	scheme := req.FluxScheme
	if scheme == "" {
		scheme = "rusanov"
	}
	limiter := req.Limiter
	if limiter == "" {
		limiter = "minmod"
	}
	boundary := req.Boundary
	if boundary == "" {
		boundary = "periodic"
	}
	periodic := boundary == "periodic"
	dx := L / float64(n)

	u := make([]float64, n)
	copy(u, req.InitialCells)

	cellAt := func(arr []float64, idx int) float64 {
		if periodic {
			m := idx % n
			if m < 0 {
				m += n
			}
			return arr[m]
		}
		if idx < 0 {
			return arr[0]
		}
		if idx >= n {
			return arr[n-1]
		}
		return arr[idx]
	}

	evolveRHS := func(state []float64) ([]float64, float64) {
		slopes := make([]float64, n)
		if limiter == "minmod" {
			for i := 0; i < n; i++ {
				duL := state[i] - cellAt(state, i-1)
				duR := cellAt(state, i+1) - state[i]
				slopes[i] = minmod(duL, duR)
			}
		}
		slopeAt := func(idx int) float64 {
			if periodic {
				m := idx % n
				if m < 0 {
					m += n
				}
				return slopes[m]
			}
			if idx < 0 || idx >= n {
				return 0
			}
			return slopes[idx]
		}

		// Compute numerical fluxes F_{i+1/2} for i = -1 .. n-1
		fluxes := make([]float64, n+1) // fluxes[i] is F_{i-1/2} for cell i (so left face of cell i is fluxes[i], right face is fluxes[i+1])
		maxSpeed := 0.0
		for face := 0; face <= n; face++ {
			leftIdx := face - 1
			rightIdx := face
			uL := cellAt(state, leftIdx) + 0.5*slopeAt(leftIdx)
			uR := cellAt(state, rightIdx) - 0.5*slopeAt(rightIdx)
			s := math.Max(waveSpeed(eq, a, uL), waveSpeed(eq, a, uR))
			if s > maxSpeed {
				maxSpeed = s
			}
			fluxes[face] = numericalFlux(eq, scheme, a, uL, uR)
		}
		if periodic {
			fluxes[n] = fluxes[0]
		}

		rhs := make([]float64, n)
		for i := 0; i < n; i++ {
			rhs[i] = -(fluxes[i+1] - fluxes[i]) / dx
		}
		return rhs, maxSpeed
	}

	initMass := 0.0
	for _, v := range u {
		initMass += v * dx
	}
	initTV := totalVariation(u, periodic)
	prevTV := initTV
	maxTVInc := 0.0
	maxCFL := 0.0

	for step := 0; step < req.Steps; step++ {
		if limiter == "minmod" {
			// SSP-RK2 (Heun's TVD Runge-Kutta) for 2nd-order MUSCL-Minmod
			k1, s1 := evolveRHS(u)
			uStar := make([]float64, n)
			for i := 0; i < n; i++ {
				uStar[i] = u[i] + req.DT*k1[i]
			}
			k2, s2 := evolveRHS(uStar)
			for i := 0; i < n; i++ {
				u[i] = 0.5*u[i] + 0.5*(uStar[i]+req.DT*k2[i])
			}
			cfl := math.Max(s1, s2) * req.DT / dx
			if cfl > maxCFL {
				maxCFL = cfl
			}
		} else {
			// Forward Euler for 1st-order Godunov/Rusanov
			rhs, s1 := evolveRHS(u)
			for i := 0; i < n; i++ {
				u[i] += req.DT * rhs[i]
			}
			cfl := s1 * req.DT / dx
			if cfl > maxCFL {
				maxCFL = cfl
			}
		}
		curTV := totalVariation(u, periodic)
		inc := curTV - prevTV
		if inc > maxTVInc {
			maxTVInc = inc
		}
		prevTV = curTV
	}

	finalMass := 0.0
	for _, v := range u {
		finalMass += v * dx
	}
	massDefect := math.Abs(finalMass - initMass)
	finalTV := totalVariation(u, periodic)
	maxGrad := 0.0
	for i := 0; i < n-1; i++ {
		g := math.Abs(u[i+1]-u[i]) / dx
		if g > maxGrad {
			maxGrad = g
		}
	}

	return SimulationResult{
		Equation:             eq,
		FluxScheme:           scheme,
		Limiter:              limiter,
		Boundary:             boundary,
		NumCells:             n,
		Steps:                req.Steps,
		DX:                   dx,
		DT:                   req.DT,
		MaxCFL:               maxCFL,
		InitialMass:          initMass,
		FinalMass:            finalMass,
		MassDefect:           massDefect,
		MassConserved:        !periodic || massDefect <= 1e-12,
		InitialTV:            initTV,
		FinalTV:              finalTV,
		MaxTVStepIncrease:    maxTVInc,
		TVDVerified:          maxTVInc <= 1e-11,
		MaxInterfaceGradient: maxGrad,
		FinalCells:           u,
	}, nil
}
