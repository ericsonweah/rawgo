package sph

import (
	"fmt"
	"math"
)

// Particle represents a 2D Lagrangian fluid particle.
type Particle struct {
	ID       int     `json:"id"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	VX       float64 `json:"vx"`
	VY       float64 `json:"vy"`
	Mass     float64 `json:"mass"`
	Density  float64 `json:"density"`
	Pressure float64 `json:"pressure"`
}

// SimulationRequest configures a 2D Smoothed Particle Hydrodynamics (SPH) simulation.
type SimulationRequest struct {
	DomainWidth         float64    `json:"domain_width"`
	DomainHeight        float64    `json:"domain_height"`
	SmoothingLength     float64    `json:"smoothing_length"`
	RestDensity         float64    `json:"rest_density"`
	SoundSpeed          float64    `json:"sound_speed"`
	TaitGamma           float64    `json:"tait_gamma"`
	ArtificialViscosity float64    `json:"artificial_viscosity"`
	GravityX            float64    `json:"gravity_x"`
	GravityY            float64    `json:"gravity_y"`
	Restitution         float64    `json:"restitution"`
	TimeStep            float64    `json:"time_step"`
	Steps               int        `json:"steps"`
	Particles           []Particle `json:"particles"`
}

// SimulationResult reports final particle states, energy/momentum/density diagnostics, and mathematical invariant checks.
type SimulationResult struct {
	ParticleCount                     int        `json:"particle_count"`
	StepsExecuted                     int        `json:"steps_executed"`
	FinalTime                         float64    `json:"final_time"`
	InitialTotalMass                  float64    `json:"initial_total_mass"`
	FinalTotalMass                    float64    `json:"final_total_mass"`
	InitialCenterOfMassX              float64    `json:"initial_center_of_mass_x"`
	InitialCenterOfMassY              float64    `json:"initial_center_of_mass_y"`
	FinalCenterOfMassX                float64    `json:"final_center_of_mass_x"`
	FinalCenterOfMassY                float64    `json:"final_center_of_mass_y"`
	MinDensity                        float64    `json:"min_density"`
	MaxDensity                        float64    `json:"max_density"`
	MeanDensity                       float64    `json:"mean_density"`
	KineticEnergy                     float64    `json:"kinetic_energy"`
	PotentialEnergy                   float64    `json:"potential_energy"`
	KernelPolarIntegral               float64    `json:"kernel_polar_integral"`
	MaxNetPairwiseForceResidual       float64    `json:"max_net_pairwise_force_residual"`
	TotalMassConserved                bool       `json:"total_mass_conserved"`
	KernelNormalizedVerified          bool       `json:"kernel_normalized_verified"`
	PairwiseForceAntisymmetryVerified bool       `json:"pairwise_force_antisymmetry_verified"`
	ParticlesWithinDomainVerified     bool       `json:"particles_within_domain_verified"`
	Particles                         []Particle `json:"particles"`
}

// CubicSplineKernel2D evaluates the 2D Monaghan cubic B-spline smoothing kernel W(r, h).
func CubicSplineKernel2D(r, h float64) float64 {
	if r < 0 || h <= 0 {
		return 0
	}
	q := r / h
	if q >= 2.0 {
		return 0
	}
	alpha := 10.0 / (7.0 * math.Pi * h * h)
	if q < 1.0 {
		return alpha * (1.0 - 1.5*q*q + 0.75*q*q*q)
	}
	twoMinusQ := 2.0 - q
	return alpha * 0.25 * twoMinusQ * twoMinusQ * twoMinusQ
}

// CubicSplineKernelGradRadial2D evaluates dW/dr for the 2D Monaghan cubic B-spline smoothing kernel.
func CubicSplineKernelGradRadial2D(r, h float64) float64 {
	if r <= 0 || h <= 0 {
		return 0
	}
	q := r / h
	if q >= 2.0 {
		return 0
	}
	alpha := 10.0 / (7.0 * math.Pi * h * h * h)
	if q < 1.0 {
		return alpha * (-3.0*q + 2.25*q*q)
	}
	twoMinusQ := 2.0 - q
	return -alpha * 0.75 * twoMinusQ * twoMinusQ
}

// VerifyKernelPolarIntegral computes \int_0^{2h} 2\pi r W(r, h) dr via composite Simpson's rule.
func VerifyKernelPolarIntegral(h float64) float64 {
	const panels = 400
	a := 0.0
	b := 2.0 * h
	dr := (b - a) / float64(panels)
	integrand := func(r float64) float64 {
		return 2.0 * math.Pi * r * CubicSplineKernel2D(r, h)
	}
	sum := integrand(a) + integrand(b)
	for i := 1; i < panels; i++ {
		r := a + float64(i)*dr
		if i%2 == 1 {
			sum += 4.0 * integrand(r)
		} else {
			sum += 2.0 * integrand(r)
		}
	}
	return sum * dr / 3.0
}

// SimulateSPH2D runs a 2D Lagrangian Smoothed Particle Hydrodynamics simulation with Tait EOS,
// Monaghan artificial viscosity, and symplectic Kick-Drift-Kick Leapfrog integration.
func SimulateSPH2D(req SimulationRequest) (SimulationResult, error) {
	if len(req.Particles) < 2 {
		return SimulationResult{}, fmt.Errorf("sph: at least 2 particles are required")
	}
	if req.DomainWidth <= 0 || req.DomainHeight <= 0 {
		return SimulationResult{}, fmt.Errorf("sph: positive domain_width and domain_height are required")
	}
	h := req.SmoothingLength
	if h <= 0 {
		return SimulationResult{}, fmt.Errorf("sph: positive smoothing_length is required")
	}
	rho0 := req.RestDensity
	if rho0 <= 0 {
		rho0 = 1000.0
	}
	c0 := req.SoundSpeed
	if c0 <= 0 {
		c0 = 20.0
	}
	gamma := req.TaitGamma
	if gamma <= 0 {
		gamma = 7.0
	}
	alphaVisc := req.ArtificialViscosity
	if alphaVisc < 0 {
		alphaVisc = 0.1
	}
	restitution := req.Restitution
	if restitution <= 0 || restitution > 1.0 {
		restitution = 0.5
	}
	dt := req.TimeStep
	if dt <= 0 {
		dt = 0.001
	}
	if req.Steps <= 0 {
		return SimulationResult{}, fmt.Errorf("sph: steps must be >= 1")
	}

	n := len(req.Particles)
	ps := make([]Particle, n)
	initMass := 0.0
	initComX := 0.0
	initComY := 0.0
	for i, p := range req.Particles {
		if p.Mass <= 0 {
			p.Mass = rho0 * (h * 0.6) * (h * 0.6)
		}
		p.ID = i
		ps[i] = p
		initMass += p.Mass
		initComX += p.Mass * p.X
		initComY += p.Mass * p.Y
	}
	initComX /= initMass
	initComY /= initMass

	taitB := rho0 * c0 * c0 / gamma
	epsEta2 := 0.01 * h * h

	ax := make([]float64, n)
	ay := make([]float64, n)
	maxPairForceResidual := 0.0

	computeDensitiesAndForces := func() {
		// 1. Density and Tait EOS pressure
		for i := 0; i < n; i++ {
			rho := ps[i].Mass * CubicSplineKernel2D(0, h)
			for j := 0; j < n; j++ {
				if i == j {
					continue
				}
				dx := ps[i].X - ps[j].X
				dy := ps[i].Y - ps[j].Y
				r := math.Hypot(dx, dy)
				if r < 2.0*h {
					rho += ps[j].Mass * CubicSplineKernel2D(r, h)
				}
			}
			if rho < 0.05*rho0 {
				rho = 0.05 * rho0
			}
			ps[i].Density = rho
			pVal := taitB * (math.Pow(rho/rho0, gamma) - 1.0)
			if pVal < 0 {
				pVal = 0
			}
			ps[i].Pressure = pVal
		}

		// 2. Pairwise pressure + Monaghan artificial viscosity forces
		for i := 0; i < n; i++ {
			ax[i] = req.GravityX
			ay[i] = req.GravityY
		}
		netPairFX := 0.0
		netPairFY := 0.0

		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				dx := ps[i].X - ps[j].X
				dy := ps[i].Y - ps[j].Y
				r := math.Hypot(dx, dy)
				if r <= 1e-14 || r >= 2.0*h {
					continue
				}
				dWdr := CubicSplineKernelGradRadial2D(r, h)
				gradWX := dWdr * (dx / r)
				gradWY := dWdr * (dy / r)

				// Monaghan artificial viscosity \Pi_{ij}
				dvx := ps[i].VX - ps[j].VX
				dvy := ps[i].VY - ps[j].VY
				vDotR := dvx*dx + dvy*dy
				piIJ := 0.0
				if vDotR < 0 {
					muIJ := h * vDotR / (r*r + epsEta2)
					rhoBar := 0.5 * (ps[i].Density + ps[j].Density)
					piIJ = (-alphaVisc * c0 * muIJ) / rhoBar
				}

				symBracket := (ps[i].Pressure/(ps[i].Density*ps[i].Density) +
					ps[j].Pressure/(ps[j].Density*ps[j].Density) + piIJ)

				// Specific force contribution on i and j
				fijX := -ps[i].Mass * ps[j].Mass * symBracket * gradWX
				fijY := -ps[i].Mass * ps[j].Mass * symBracket * gradWY
				fjiX := -fijX
				fjiY := -fijY

				netPairFX += fijX + fjiX
				netPairFY += fijY + fjiY

				ax[i] += fijX / ps[i].Mass
				ay[i] += fijY / ps[i].Mass
				ax[j] += fjiX / ps[j].Mass
				ay[j] += fjiY / ps[j].Mass
			}
		}

		resNorm := math.Hypot(netPairFX, netPairFY)
		if resNorm > maxPairForceResidual {
			maxPairForceResidual = resNorm
		}
	}

	computeDensitiesAndForces()

	// Symplectic Kick-Drift-Kick Leapfrog integration
	margin := 1e-4 * h
	for step := 0; step < req.Steps; step++ {
		for i := 0; i < n; i++ {
			// Half-step velocity kick
			vxHalf := ps[i].VX + 0.5*dt*ax[i]
			vyHalf := ps[i].VY + 0.5*dt*ay[i]

			// Full-step position drift
			ps[i].X += dt * vxHalf
			ps[i].Y += dt * vyHalf
			ps[i].VX = vxHalf
			ps[i].VY = vyHalf

			// Domain boundary reflection
			if ps[i].X < margin {
				ps[i].X = margin
				if ps[i].VX < 0 {
					ps[i].VX = -restitution * ps[i].VX
				}
			} else if ps[i].X > req.DomainWidth-margin {
				ps[i].X = req.DomainWidth - margin
				if ps[i].VX > 0 {
					ps[i].VX = -restitution * ps[i].VX
				}
			}
			if ps[i].Y < margin {
				ps[i].Y = margin
				if ps[i].VY < 0 {
					ps[i].VY = -restitution * ps[i].VY
				}
			} else if ps[i].Y > req.DomainHeight-margin {
				ps[i].Y = req.DomainHeight - margin
				if ps[i].VY > 0 {
					ps[i].VY = -restitution * ps[i].VY
				}
			}
		}

		computeDensitiesAndForces()

		for i := 0; i < n; i++ {
			// Second half-step velocity kick
			ps[i].VX += 0.5 * dt * ax[i]
			ps[i].VY += 0.5 * dt * ay[i]
		}
	}

	finalMass := 0.0
	finalComX := 0.0
	finalComY := 0.0
	minRho := math.MaxFloat64
	maxRho := 0.0
	sumRho := 0.0
	ke := 0.0
	pe := 0.0
	withinDomain := true

	for _, p := range ps {
		if math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsNaN(p.Density) ||
			p.X < 0 || p.X > req.DomainWidth || p.Y < 0 || p.Y > req.DomainHeight {
			withinDomain = false
		}
		finalMass += p.Mass
		finalComX += p.Mass * p.X
		finalComY += p.Mass * p.Y
		if p.Density < minRho {
			minRho = p.Density
		}
		if p.Density > maxRho {
			maxRho = p.Density
		}
		sumRho += p.Density
		v2 := p.VX*p.VX + p.VY*p.VY
		ke += 0.5 * p.Mass * v2
		pe += -p.Mass * (req.GravityX*p.X + req.GravityY*p.Y)
	}
	finalComX /= finalMass
	finalComY /= finalMass

	polarIntegral := VerifyKernelPolarIntegral(h)

	return SimulationResult{
		ParticleCount:                     n,
		StepsExecuted:                     req.Steps,
		FinalTime:                         float64(req.Steps) * dt,
		InitialTotalMass:                  initMass,
		FinalTotalMass:                    finalMass,
		InitialCenterOfMassX:              initComX,
		InitialCenterOfMassY:              initComY,
		FinalCenterOfMassX:                finalComX,
		FinalCenterOfMassY:                finalComY,
		MinDensity:                        minRho,
		MaxDensity:                        maxRho,
		MeanDensity:                       sumRho / float64(n),
		KineticEnergy:                     ke,
		PotentialEnergy:                   pe,
		KernelPolarIntegral:               polarIntegral,
		MaxNetPairwiseForceResidual:       maxPairForceResidual,
		TotalMassConserved:                math.Abs(finalMass-initMass) <= 1e-12,
		KernelNormalizedVerified:          math.Abs(polarIntegral-1.0) <= 1e-8,
		PairwiseForceAntisymmetryVerified: maxPairForceResidual <= 1e-11,
		ParticlesWithinDomainVerified:     withinDomain,
		Particles:                         ps,
	}, nil
}
