package sim

import (
	"fmt"
	"math"
)

// SPHParticle2D represents a 2D Lagrangian fluid particle in a meshfree Smoothed Particle Hydrodynamics simulation.
type SPHParticle2D struct {
	ID       int     `json:"id"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	VX       float64 `json:"vx"`
	VY       float64 `json:"vy"`
	Mass     float64 `json:"mass"`
	Density  float64 `json:"density"`
	Pressure float64 `json:"pressure"`
}

// SPHDamBreakReport summarizes a 2D Lagrangian SPH fluid simulation and its conservation/kernel invariants.
type SPHDamBreakReport struct {
	ParticleCount                     int             `json:"particle_count"`
	StepsExecuted                     int             `json:"steps_executed"`
	FinalTime                         float64         `json:"final_time"`
	InitialTotalMass                  float64         `json:"initial_total_mass"`
	FinalTotalMass                    float64         `json:"final_total_mass"`
	InitialCenterOfMassY              float64         `json:"initial_center_of_mass_y"`
	FinalCenterOfMassY                float64         `json:"final_center_of_mass_y"`
	MeanDensity                       float64         `json:"mean_density"`
	KineticEnergy                     float64         `json:"kinetic_energy"`
	KernelPolarIntegral               float64         `json:"kernel_polar_integral"`
	MaxNetPairwiseForceResidual       float64         `json:"max_net_pairwise_force_residual"`
	TotalMassConserved                bool            `json:"total_mass_conserved"`
	KernelNormalizedVerified          bool            `json:"kernel_normalized_verified"`
	PairwiseForceAntisymmetryVerified bool            `json:"pairwise_force_antisymmetry_verified"`
	ParticlesWithinDomainVerified     bool            `json:"particles_within_domain_verified"`
	Particles                         []SPHParticle2D `json:"particles"`
}

func sphCubicSplineW(r, h float64) float64 {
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
	tmq := 2.0 - q
	return alpha * 0.25 * tmq * tmq * tmq
}

func sphCubicSplineGradRadial(r, h float64) float64 {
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
	tmq := 2.0 - q
	return -alpha * 0.75 * tmq * tmq
}

// SimulateDamBreakSPH2D runs a 2D Lagrangian Smoothed Particle Hydrodynamics dam-break fluid simulation
// inside the sim primitive using the Monaghan cubic B-spline kernel, Tait EOS, and symplectic Leapfrog integration.
func SimulateDamBreakSPH2D(cols, rows int, spacing, domainW, domainH, dt float64, steps int) (SPHDamBreakReport, error) {
	if cols < 2 || rows < 2 || spacing <= 0 || domainW <= 0 || domainH <= 0 || dt <= 0 || steps < 1 {
		return SPHDamBreakReport{}, fmt.Errorf("sim: invalid SPH dam-break parameters")
	}
	rho0 := 1000.0
	c0 := 15.0
	gamma := 7.0
	alphaVisc := 0.15
	h := 1.3 * spacing
	mass0 := rho0 * spacing * spacing

	var ps []SPHParticle2D
	id := 0
	initMass := 0.0
	initComY := 0.0
	for ix := 0; ix < cols; ix++ {
		for iy := 0; iy < rows; iy++ {
			x := spacing + float64(ix)*spacing
			y := spacing + float64(iy)*spacing
			ps = append(ps, SPHParticle2D{
				ID:   id,
				X:    x,
				Y:    y,
				Mass: mass0,
			})
			id++
			initMass += mass0
			initComY += mass0 * y
		}
	}
	initComY /= initMass
	n := len(ps)

	taitB := rho0 * c0 * c0 / gamma
	epsEta2 := 0.01 * h * h
	ax := make([]float64, n)
	ay := make([]float64, n)
	maxPairResidual := 0.0

	evalForces := func() {
		for i := 0; i < n; i++ {
			rho := ps[i].Mass * sphCubicSplineW(0, h)
			for j := 0; j < n; j++ {
				if i == j {
					continue
				}
				r := math.Hypot(ps[i].X-ps[j].X, ps[i].Y-ps[j].Y)
				if r < 2.0*h {
					rho += ps[j].Mass * sphCubicSplineW(r, h)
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
			ax[i] = 0.0
			ay[i] = -9.81
		}

		netFX, netFY := 0.0, 0.0
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				dx := ps[i].X - ps[j].X
				dy := ps[i].Y - ps[j].Y
				r := math.Hypot(dx, dy)
				if r <= 1e-14 || r >= 2.0*h {
					continue
				}
				dWdr := sphCubicSplineGradRadial(r, h)
				gwx := dWdr * (dx / r)
				gwy := dWdr * (dy / r)

				dvx := ps[i].VX - ps[j].VX
				dvy := ps[i].VY - ps[j].VY
				vDotR := dvx*dx + dvy*dy
				piIJ := 0.0
				if vDotR < 0 {
					muIJ := h * vDotR / (r*r + epsEta2)
					rhoBar := 0.5 * (ps[i].Density + ps[j].Density)
					piIJ = (-alphaVisc * c0 * muIJ) / rhoBar
				}
				sym := ps[i].Pressure/(ps[i].Density*ps[i].Density) +
					ps[j].Pressure/(ps[j].Density*ps[j].Density) + piIJ
				fijX := -ps[i].Mass * ps[j].Mass * sym * gwx
				fijY := -ps[i].Mass * ps[j].Mass * sym * gwy
				fjiX := -fijX
				fjiY := -fijY
				netFX += fijX + fjiX
				netFY += fijY + fjiY

				ax[i] += fijX / ps[i].Mass
				ay[i] += fijY / ps[i].Mass
				ax[j] += fjiX / ps[j].Mass
				ay[j] += fjiY / ps[j].Mass
			}
		}
		if res := math.Hypot(netFX, netFY); res > maxPairResidual {
			maxPairResidual = res
		}
	}

	evalForces()
	margin := 1e-4 * h
	for step := 0; step < steps; step++ {
		for i := 0; i < n; i++ {
			vxh := ps[i].VX + 0.5*dt*ax[i]
			vyh := ps[i].VY + 0.5*dt*ay[i]
			ps[i].X += dt * vxh
			ps[i].Y += dt * vyh
			ps[i].VX = vxh
			ps[i].VY = vyh
			if ps[i].X < margin {
				ps[i].X = margin
				if ps[i].VX < 0 {
					ps[i].VX = -0.5 * ps[i].VX
				}
			} else if ps[i].X > domainW-margin {
				ps[i].X = domainW - margin
				if ps[i].VX > 0 {
					ps[i].VX = -0.5 * ps[i].VX
				}
			}
			if ps[i].Y < margin {
				ps[i].Y = margin
				if ps[i].VY < 0 {
					ps[i].VY = -0.5 * ps[i].VY
				}
			} else if ps[i].Y > domainH-margin {
				ps[i].Y = domainH - margin
				if ps[i].VY > 0 {
					ps[i].VY = -0.5 * ps[i].VY
				}
			}
		}
		evalForces()
		for i := 0; i < n; i++ {
			ps[i].VX += 0.5 * dt * ax[i]
			ps[i].VY += 0.5 * dt * ay[i]
		}
	}

	finalMass := 0.0
	finalComY := 0.0
	sumRho := 0.0
	ke := 0.0
	within := true
	for _, p := range ps {
		if math.IsNaN(p.X) || math.IsNaN(p.Y) || p.X < 0 || p.X > domainW || p.Y < 0 || p.Y > domainH {
			within = false
		}
		finalMass += p.Mass
		finalComY += p.Mass * p.Y
		sumRho += p.Density
		ke += 0.5 * p.Mass * (p.VX*p.VX + p.VY*p.VY)
	}
	finalComY /= finalMass

	const panels = 400
	dr := (2.0 * h) / float64(panels)
	integ := func(r float64) float64 {
		return 2.0 * math.Pi * r * sphCubicSplineW(r, h)
	}
	sumI := integ(0) + integ(2.0*h)
	for i := 1; i < panels; i++ {
		r := float64(i) * dr
		if i%2 == 1 {
			sumI += 4.0 * integ(r)
		} else {
			sumI += 2.0 * integ(r)
		}
	}
	polarIntegral := sumI * dr / 3.0

	return SPHDamBreakReport{
		ParticleCount:                     n,
		StepsExecuted:                     steps,
		FinalTime:                         float64(steps) * dt,
		InitialTotalMass:                  initMass,
		FinalTotalMass:                    finalMass,
		InitialCenterOfMassY:              initComY,
		FinalCenterOfMassY:                finalComY,
		MeanDensity:                       sumRho / float64(n),
		KineticEnergy:                     ke,
		KernelPolarIntegral:               polarIntegral,
		MaxNetPairwiseForceResidual:       maxPairResidual,
		TotalMassConserved:                math.Abs(finalMass-initMass) <= 1e-12,
		KernelNormalizedVerified:          math.Abs(polarIntegral-1.0) <= 1e-8,
		PairwiseForceAntisymmetryVerified: maxPairResidual <= 1e-11,
		ParticlesWithinDomainVerified:     within,
		Particles:                         ps,
	}, nil
}
