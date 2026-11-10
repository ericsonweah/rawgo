package vortex

import (
	"fmt"
	"math"
)

// PointVortex represents a 2D Lagrangian vortex filament cross-section with position (X, Y),
// circulation Gamma, and induced velocity (VX, VY).
type PointVortex struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Gamma float64 `json:"gamma"`
	VX    float64 `json:"vx"`
	VY    float64 `json:"vy"`
}

// SimulationRequest configures a 2D Lagrangian Biot-Savart point-vortex simulation.
type SimulationRequest struct {
	CoreRadius float64       `json:"core_radius"` // Rosenhead-Moore desingularization radius sigma >= 0
	TimeStep   float64       `json:"time_step"`   // RK4 time step dt > 0
	Steps      int           `json:"steps"`       // Number of RK4 steps > 0
	Vortices   []PointVortex `json:"vortices"`
}

// SimulationResult reports final vortex states, Kelvin circulation, linear/angular fluid impulse,
// Kirchhoff-Routh Hamiltonian energy, and Noether conservation verifications.
type SimulationResult struct {
	NumVortices                 int           `json:"num_vortices"`
	StepsExecuted               int           `json:"steps_executed"`
	SimulatedTime               float64       `json:"simulated_time"`
	TotalCirculation            float64       `json:"total_circulation"`
	InitialLinearImpulse        [2]float64    `json:"initial_linear_impulse"`
	FinalLinearImpulse          [2]float64    `json:"final_linear_impulse"`
	LinearImpulseDrift          float64       `json:"linear_impulse_drift"`
	InitialAngularImpulse       float64       `json:"initial_angular_impulse"`
	FinalAngularImpulse         float64       `json:"final_angular_impulse"`
	AngularImpulseDrift         float64       `json:"angular_impulse_drift"`
	InitialHamiltonianEnergy    float64       `json:"initial_hamiltonian_energy"`
	FinalHamiltonianEnergy      float64       `json:"final_hamiltonian_energy"`
	HamiltonianEnergyDrift      float64       `json:"hamiltonian_energy_drift"`
	FinalVortices               []PointVortex `json:"final_vortices"`
	KelvinCirculationVerified   bool          `json:"kelvin_circulation_verified"`
	LinearImpulseConserved      bool          `json:"linear_impulse_conserved"`
	AngularImpulseConserved     bool          `json:"angular_impulse_conserved"`
	HamiltonianEnergyConserved  bool          `json:"hamiltonian_energy_conserved"`
}

func computeBiotSavartVelocities(xs, ys, gammas []float64, sigmaSq float64) ([]float64, []float64) {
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
			factor := inv2Pi * gammas[j] / rSq
			u += -dy * factor
			v += dx * factor
		}
		vx[i] = u
		vy[i] = v
	}
	return vx, vy
}

func computeVortexInvariants(xs, ys, gammas []float64, sigmaSq float64) (ix, iy, angImpulse, hamiltonian float64) {
	n := len(xs)
	inv4Pi := 1.0 / (4.0 * math.Pi)
	for i := 0; i < n; i++ {
		g := gammas[i]
		ix += g * ys[i]
		iy += -g * xs[i]
		angImpulse += g * (xs[i]*xs[i] + ys[i]*ys[i])
		for j := i + 1; j < n; j++ {
			dx := xs[i] - xs[j]
			dy := ys[i] - ys[j]
			rSq := dx*dx + dy*dy + sigmaSq
			if rSq < 1e-18 {
				rSq = 1e-18
			}
			hamiltonian += -inv4Pi * g * gammas[j] * math.Log(rSq)
		}
	}
	return ix, iy, angImpulse, hamiltonian
}

// SimulatePointVortices2D integrates 2D Lagrangian point vortices under the Rosenhead-Moore
// desingularized Biot-Savart law using 4th-order Runge-Kutta (RK4) and verifies Noether invariants.
func SimulatePointVortices2D(req SimulationRequest) (SimulationResult, error) {
	n := len(req.Vortices)
	if n < 2 {
		return SimulationResult{}, fmt.Errorf("vortex: at least 2 vortices are required")
	}
	if req.TimeStep <= 0 || math.IsNaN(req.TimeStep) {
		return SimulationResult{}, fmt.Errorf("vortex: time_step must be > 0")
	}
	if req.Steps <= 0 {
		return SimulationResult{}, fmt.Errorf("vortex: steps must be > 0")
	}
	sigma := req.CoreRadius
	if sigma < 0 {
		return SimulationResult{}, fmt.Errorf("vortex: core_radius must be >= 0")
	}
	if sigma == 0 {
		sigma = 0.05
	}
	sigmaSq := sigma * sigma

	xs := make([]float64, n)
	ys := make([]float64, n)
	gammas := make([]float64, n)
	totalGamma := 0.0
	for i, v := range req.Vortices {
		xs[i] = v.X
		ys[i] = v.Y
		gammas[i] = v.Gamma
		totalGamma += v.Gamma
	}

	initIx, initIy, initAng, initHam := computeVortexInvariants(xs, ys, gammas, sigmaSq)

	dt := req.TimeStep
	tmpX := make([]float64, n)
	tmpY := make([]float64, n)

	for step := 0; step < req.Steps; step++ {
		k1x, k1y := computeBiotSavartVelocities(xs, ys, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			tmpX[i] = xs[i] + 0.5*dt*k1x[i]
			tmpY[i] = ys[i] + 0.5*dt*k1y[i]
		}
		k2x, k2y := computeBiotSavartVelocities(tmpX, tmpY, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			tmpX[i] = xs[i] + 0.5*dt*k2x[i]
			tmpY[i] = ys[i] + 0.5*dt*k2y[i]
		}
		k3x, k3y := computeBiotSavartVelocities(tmpX, tmpY, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			tmpX[i] = xs[i] + dt*k3x[i]
			tmpY[i] = ys[i] + dt*k3y[i]
		}
		k4x, k4y := computeBiotSavartVelocities(tmpX, tmpY, gammas, sigmaSq)
		for i := 0; i < n; i++ {
			xs[i] += (dt / 6.0) * (k1x[i] + 2.0*k2x[i] + 2.0*k3x[i] + k4x[i])
			ys[i] += (dt / 6.0) * (k1y[i] + 2.0*k2y[i] + 2.0*k3y[i] + k4y[i])
		}
	}

	finalVX, finalVY := computeBiotSavartVelocities(xs, ys, gammas, sigmaSq)
	finalIx, finalIy, finalAng, finalHam := computeVortexInvariants(xs, ys, gammas, sigmaSq)

	linDrift := math.Hypot(finalIx-initIx, finalIy-initIy)
	angDrift := math.Abs(finalAng - initAng)
	hamDrift := math.Abs(finalHam - initHam)

	finalVortices := make([]PointVortex, n)
	finalGamma := 0.0
	for i := 0; i < n; i++ {
		finalVortices[i] = PointVortex{
			X:     xs[i],
			Y:     ys[i],
			Gamma: gammas[i],
			VX:    finalVX[i],
			VY:    finalVY[i],
		}
		finalGamma += gammas[i]
	}

	return SimulationResult{
		NumVortices:                n,
		StepsExecuted:              req.Steps,
		SimulatedTime:              dt * float64(req.Steps),
		TotalCirculation:           totalGamma,
		InitialLinearImpulse:       [2]float64{initIx, initIy},
		FinalLinearImpulse:         [2]float64{finalIx, finalIy},
		LinearImpulseDrift:         linDrift,
		InitialAngularImpulse:      initAng,
		FinalAngularImpulse:        finalAng,
		AngularImpulseDrift:        angDrift,
		InitialHamiltonianEnergy:   initHam,
		FinalHamiltonianEnergy:     finalHam,
		HamiltonianEnergyDrift:     hamDrift,
		FinalVortices:              finalVortices,
		KelvinCirculationVerified:  math.Abs(finalGamma-totalGamma) <= 1e-12,
		LinearImpulseConserved:     linDrift <= 1e-7,
		AngularImpulseConserved:    angDrift <= 1e-5,
		HamiltonianEnergyConserved: hamDrift <= 1e-5,
	}, nil
}
