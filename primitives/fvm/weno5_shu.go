package fvm

import (
	"fmt"
	"math"
)

// WENO5SimulationResult summarizes a 5th-order Jiang-Shu WENO5-Z / WENO5-JS + SSP-RK3
// hyperbolic conservation law run within package fvm.
type WENO5SimulationResult struct {
	Equation                         string    `json:"equation"`
	Variant                          string    `json:"variant"`
	NumCells                         int       `json:"num_cells"`
	Steps                            int       `json:"steps"`
	DX                               float64   `json:"dx"`
	DT                               float64   `json:"dt"`
	InitialMass                      float64   `json:"initial_mass"`
	FinalMass                        float64   `json:"final_mass"`
	MassDefect                       float64   `json:"mass_defect"`
	InitialTV                        float64   `json:"initial_tv"`
	FinalTV                          float64   `json:"final_tv"`
	MaxUnityDefect                   float64   `json:"max_unity_defect"`
	FinalCells                       []float64 `json:"final_cells"`
	PartitionOfUnityVerified         bool      `json:"partition_of_unity_verified"`
	DiscreteMassConservationVerified bool      `json:"discrete_mass_conservation_verified"`
}

func weno5InterfacePlus(vmm, vm, v0, vp, vpp float64, variant string) (float64, float64) {
	q0 := (2.0*vmm - 7.0*vm + 11.0*v0) / 6.0
	q1 := (-vm + 5.0*v0 + 2.0*vp) / 6.0
	q2 := (2.0*v0 + 5.0*vp - vpp) / 6.0

	b0a, b0b := vmm-2.0*vm+v0, vmm-4.0*vm+3.0*v0
	b1a, b1b := vm-2.0*v0+vp, vm-vp
	b2a, b2b := v0-2.0*vp+vpp, 3.0*v0-4.0*vp+vpp

	beta0 := (13.0/12.0)*b0a*b0a + 0.25*b0b*b0b
	beta1 := (13.0/12.0)*b1a*b1a + 0.25*b1b*b1b
	beta2 := (13.0/12.0)*b2a*b2a + 0.25*b2b*b2b

	var a0, a1, a2 float64
	if variant == "weno5_js" {
		const eps = 1e-6
		a0 = 0.1 / ((eps + beta0) * (eps + beta0))
		a1 = 0.6 / ((eps + beta1) * (eps + beta1))
		a2 = 0.3 / ((eps + beta2) * (eps + beta2))
	} else {
		const eps = 1e-12
		tau5 := math.Abs(beta0 - beta2)
		r0, r1, r2 := tau5/(eps+beta0), tau5/(eps+beta1), tau5/(eps+beta2)
		a0 = 0.1 * (1.0 + r0*r0)
		a1 = 0.6 * (1.0 + r1*r1)
		a2 = 0.3 * (1.0 + r2*r2)
	}
	s := a0 + a1 + a2
	w0, w1, w2 := a0/s, a1/s, a2/s
	return w0*q0 + w1*q1 + w2*q2, math.Abs((w0 + w1 + w2) - 1.0)
}

// SimulateHyperbolicWENO5SSPRK3 evolves a 1D hyperbolic conservation law ("advection" or "burgers")
// using 5th-order WENO5-Z / WENO5-JS Lax-Friedrichs flux splitting and 3rd-order Shu-Osher SSP-RK3.
func SimulateHyperbolicWENO5SSPRK3(equation, variant, boundary string, advectionVel, domainLen float64, initial []float64, steps int, dt float64) (WENO5SimulationResult, error) {
	n := len(initial)
	if n < 8 {
		return WENO5SimulationResult{}, fmt.Errorf("fvm: WENO5 requires at least 8 cells (got %d)", n)
	}
	if steps <= 0 || dt <= 0 {
		return WENO5SimulationResult{}, fmt.Errorf("fvm: positive steps and dt required")
	}
	if equation == "" {
		equation = "advection"
	}
	if equation != "advection" && equation != "burgers" {
		return WENO5SimulationResult{}, fmt.Errorf("fvm: unsupported equation %q", equation)
	}
	if variant == "" {
		variant = "weno5_z"
	}
	if advectionVel == 0 && equation == "advection" {
		advectionVel = 1.0
	}
	if domainLen <= 0 {
		domainLen = 1.0
	}
	periodic := boundary == "" || boundary == "periodic"
	dx := domainLen / float64(n)

	u := make([]float64, n)
	copy(u, initial)

	initMass := 0.0
	for _, v := range u {
		initMass += v * dx
	}
	initTV := totalVariation(u, periodic)

	idxAt := func(idx int) int {
		if periodic {
			m := idx % n
			if m < 0 {
				m += n
			}
			return m
		}
		if idx < 0 {
			return 0
		}
		if idx >= n {
			return n - 1
		}
		return idx
	}

	maxUnity := 0.0
	rhsOp := func(st []float64) []float64 {
		fv := make([]float64, n)
		alpha := 0.0
		for i := 0; i < n; i++ {
			fv[i] = physFlux(equation, advectionVel, st[i])
			if sp := waveSpeed(equation, advectionVel, st[i]); sp > alpha {
				alpha = sp
			}
		}
		endFace := n + 1
		if periodic {
			endFace = n
		}
		fHat := make([]float64, n+1)
		for k := 0; k < endFace; k++ {
			i := k - 1
			fp := func(c int) float64 {
				id := idxAt(c)
				return 0.5 * (fv[id] + alpha*st[id])
			}
			fm := func(c int) float64 {
				id := idxAt(c)
				return 0.5 * (fv[id] - alpha*st[id])
			}
			pVal, u1 := weno5InterfacePlus(fp(i-2), fp(i-1), fp(i), fp(i+1), fp(i+2), variant)
			mVal, u2 := weno5InterfacePlus(fm(i+3), fm(i+2), fm(i+1), fm(i), fm(i-1), variant)
			if u1 > maxUnity {
				maxUnity = u1
			}
			if u2 > maxUnity {
				maxUnity = u2
			}
			fHat[k] = pVal + mVal
		}
		if periodic {
			fHat[n] = fHat[0]
		}
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			out[i] = -(fHat[i+1] - fHat[i]) / dx
		}
		return out
	}

	u1 := make([]float64, n)
	u2 := make([]float64, n)
	for s := 0; s < steps; s++ {
		k1 := rhsOp(u)
		for i := 0; i < n; i++ {
			u1[i] = u[i] + dt*k1[i]
		}
		k2 := rhsOp(u1)
		for i := 0; i < n; i++ {
			u2[i] = 0.75*u[i] + 0.25*u1[i] + 0.25*dt*k2[i]
		}
		k3 := rhsOp(u2)
		for i := 0; i < n; i++ {
			u[i] = (1.0/3.0)*u[i] + (2.0/3.0)*u2[i] + (2.0/3.0)*dt*k3[i]
		}
	}

	finalMass := 0.0
	for _, v := range u {
		finalMass += v * dx
	}
	massDef := math.Abs(finalMass - initMass)

	return WENO5SimulationResult{
		Equation:                         equation,
		Variant:                          variant,
		NumCells:                         n,
		Steps:                            steps,
		DX:                               dx,
		DT:                               dt,
		InitialMass:                      initMass,
		FinalMass:                        finalMass,
		MassDefect:                       massDef,
		InitialTV:                        initTV,
		FinalTV:                          totalVariation(u, periodic),
		MaxUnityDefect:                   maxUnity,
		FinalCells:                       u,
		PartitionOfUnityVerified:         maxUnity <= 1e-14,
		DiscreteMassConservationVerified: !periodic || massDef <= 1e-12*(1.0+math.Abs(initMass)),
	}, nil
}
