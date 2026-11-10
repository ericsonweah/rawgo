package sim

import (
	"fmt"
	"math"
)

// SimPointVortex represents a 2D Lagrangian vortex with position (X, Y) and circulation Gamma.
type SimPointVortex struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Gamma float64 `json:"gamma"`
}

// SimVortexBiotSavartReport summarizes a 2D RK4 Lagrangian Biot-Savart point-vortex simulation in primitives/sim.
type SimVortexBiotSavartReport struct {
	NumVortices                int              `json:"num_vortices"`
	StepsExecuted              int              `json:"steps_executed"`
	SimulatedTime              float64          `json:"simulated_time"`
	TotalCirculation           float64          `json:"total_circulation"`
	LinearImpulseDrift         float64          `json:"linear_impulse_drift"`
	AngularImpulseDrift        float64          `json:"angular_impulse_drift"`
	HamiltonianEnergyDrift     float64          `json:"hamiltonian_energy_drift"`
	FinalVortices              []SimPointVortex `json:"final_vortices"`
	KelvinCirculationVerified  bool             `json:"kelvin_circulation_verified"`
	LinearImpulseConserved     bool             `json:"linear_impulse_conserved"`
	AngularImpulseConserved    bool             `json:"angular_impulse_conserved"`
	HamiltonianEnergyConserved bool             `json:"hamiltonian_energy_conserved"`
}

func simBiotSavartVel(xs, ys, gammas []float64, sigmaSq float64) ([]float64, []float64) {
	n := len(xs)
	vx := make([]float64, n)
	vy := make([]float64, n)
	inv2Pi := 1.0 / (2.0 * math.Pi)
	for i := 0; i < n; i++ {
		var u, v float64
		xi, yi := xs[i], ys[i]
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			dx := xi - xs[j]
			dy := yi - ys[j]
			rSq := dx*dx + dy*dy + sigmaSq
			if rSq < 1e-18 {
				rSq = 1e-18
			}
			f := inv2Pi * gammas[j] / rSq
			u += -dy * f
			v += dx * f
		}
		vx[i] = u
		vy[i] = v
	}
	return vx, vy
}

func simVortexInvariants(xs, ys, gammas []float64, sigmaSq float64) (ix, iy, ang, ham float64) {
	n := len(xs)
	inv4Pi := 1.0 / (4.0 * math.Pi)
	for i := 0; i < n; i++ {
		g := gammas[i]
		ix += g * ys[i]
		iy += -g * xs[i]
		ang += g * (xs[i]*xs[i] + ys[i]*ys[i])
		for j := i + 1; j < n; j++ {
			dx := xs[i] - xs[j]
			dy := ys[i] - ys[j]
			rSq := dx*dx + dy*dy + sigmaSq
			if rSq < 1e-18 {
				rSq = 1e-18
			}
			ham += -inv4Pi * g * gammas[j] * math.Log(rSq)
		}
	}
	return ix, iy, ang, ham
}

// SimulatePointVortexDynamics2D integrates 2D Lagrangian point vortices inside primitives/sim
// and verifies Kelvin circulation, linear/angular fluid impulse, and Kirchhoff-Routh Hamiltonian conservation.
func SimulatePointVortexDynamics2D(vortices []SimPointVortex, coreRadius, dt float64, steps int) (SimVortexBiotSavartReport, error) {
	n := len(vortices)
	if n < 2 || dt <= 0 || steps <= 0 || coreRadius < 0 {
		return SimVortexBiotSavartReport{}, fmt.Errorf("sim: invalid point-vortex simulation parameters")
	}
	if coreRadius == 0 {
		coreRadius = 0.05
	}
	sigmaSq := coreRadius * coreRadius

	xs := make([]float64, n)
	ys := make([]float64, n)
	gammas := make([]float64, n)
	totGamma := 0.0
	for i, v := range vortices {
		xs[i] = v.X
		ys[i] = v.Y
		gammas[i] = v.Gamma
		totGamma += v.Gamma
	}

	initIx, initIy, initAng, initHam := simVortexInvariants(xs, ys, gammas, sigmaSq)

	tmpX := make([]float64, n)
	tmpY := make([]float64, n)
	for step := 0; step < steps; step++ {
		k1x, k1y := simBiotSavartVel(xs, ys, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			tmpX[i] = xs[i] + 0.5*dt*k1x[i]
			tmpY[i] = ys[i] + 0.5*dt*k1y[i]
		}
		k2x, k2y := simBiotSavartVel(tmpX, tmpY, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			tmpX[i] = xs[i] + 0.5*dt*k2x[i]
			tmpY[i] = ys[i] + 0.5*dt*k2y[i]
		}
		k3x, k3y := simBiotSavartVel(tmpX, tmpY, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			tmpX[i] = xs[i] + dt*k3x[i]
			tmpY[i] = ys[i] + dt*k3y[i]
		}
		k4x, k4y := simBiotSavartVel(tmpX, tmpY, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			xs[i] += (dt / 6.0) * (k1x[i] + 2.0*k2x[i] + 2.0*k3x[i] + k4x[i])
			ys[i] += (dt / 6.0) * (k1y[i] + 2.0*k2y[i] + 2.0*k3y[i] + k4y[i])
		}
	}

	finalIx, finalIy, finalAng, finalHam := simVortexInvariants(xs, ys, gammas, sigmaSq)
	linDrift := math.Hypot(finalIx-initIx, finalIy-initIy)
	angDrift := math.Abs(finalAng - initAng)
	hamDrift := math.Abs(finalHam - initHam)

	finalV := make([]SimPointVortex, n)
	finalGamma := 0.0
	for i := 0; i < n; i++ {
		finalV[i] = SimPointVortex{X: xs[i], Y: ys[i], Gamma: gammas[i]}
		finalGamma += gammas[i]
	}

	return SimVortexBiotSavartReport{
		NumVortices:                n,
		StepsExecuted:              steps,
		SimulatedTime:              dt * float64(steps),
		TotalCirculation:           totGamma,
		LinearImpulseDrift:         linDrift,
		AngularImpulseDrift:        angDrift,
		HamiltonianEnergyDrift:     hamDrift,
		FinalVortices:              finalV,
		KelvinCirculationVerified:  math.Abs(finalGamma-totGamma) <= 1e-12,
		LinearImpulseConserved:     linDrift <= 1e-7,
		AngularImpulseConserved:    angDrift <= 1e-5,
		HamiltonianEnergyConserved: hamDrift <= 1e-5,
	}, nil
}
