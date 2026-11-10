package sph

import "testing"

func TestSimulateSPH2DDamBreakAndConservation(t *testing.T) {
	var particles []Particle
	dx := 0.05
	for ix := 0; ix < 5; ix++ {
		for iy := 0; iy < 5; iy++ {
			particles = append(particles, Particle{
				X:    0.05 + float64(ix)*dx,
				Y:    0.05 + float64(iy)*dx,
				Mass: 1000.0 * dx * dx,
			})
		}
	}

	res, err := SimulateSPH2D(SimulationRequest{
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
		Steps:               40,
		Particles:           particles,
	})
	if err != nil {
		t.Fatalf("SimulateSPH2D failed: %v", err)
	}
	if !res.TotalMassConserved {
		t.Fatalf("expected total mass conserved: init=%f final=%f", res.InitialTotalMass, res.FinalTotalMass)
	}
	if !res.KernelNormalizedVerified {
		t.Fatalf("expected 2D cubic B-spline kernel integral = 1.0, got %.10f", res.KernelPolarIntegral)
	}
	if !res.PairwiseForceAntisymmetryVerified {
		t.Fatalf("expected pairwise force antisymmetry residual <= 1e-11, got %e", res.MaxNetPairwiseForceResidual)
	}
	if !res.ParticlesWithinDomainVerified {
		t.Fatalf("expected all particles within domain")
	}
	if res.FinalCenterOfMassY >= res.InitialCenterOfMassY {
		t.Fatalf("expected dam-break column center-of-mass Y to descend under gravity: init=%f final=%f", res.InitialCenterOfMassY, res.FinalCenterOfMassY)
	}
}
