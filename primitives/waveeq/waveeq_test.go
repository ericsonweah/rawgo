package waveeq

import "testing"

func TestSimulateHyperbolicWaveFDTDStandingAndAbsorbing(t *testing.T) {
	// 1. 2D Standing Eigenmode in a Dirichlet Cavity: verify exact discrete Leapfrog energy conservation and small L2 error
	resStand, err := SimulateHyperbolicWaveFDTD(WaveSimulationRequest{
		Nx:        41,
		Ny:        41,
		WaveSpeed: 1.0,
		Steps:     60,
		Boundary:  "dirichlet",
		StandingMode: &StandingMode{
			ModeX:     1,
			ModeY:     1,
			Amplitude: 1.0,
		},
	})
	if err != nil {
		t.Fatalf("standing mode FDTD failed: %v", err)
	}
	if !resStand.CFLStable || resStand.CourantNumber > 1.0 {
		t.Fatalf("expected CFL stable simulation, got %+v", resStand)
	}
	if resStand.RelativeEnergyDrift > 1e-10 {
		t.Fatalf("expected discrete Leapfrog energy conservation (<1e-10 drift), got %v", resStand.RelativeEnergyDrift)
	}
	if resStand.StandingWaveL2Err > 0.01 {
		t.Fatalf("expected small analytical standing-wave L2 error (<0.01), got %v", resStand.StandingWaveL2Err)
	}

	// 2. 1D Gaussian Pulse with Mur First-Order Absorbing Boundaries: verify energy leaves the domain cleanly
	resMur, err := SimulateHyperbolicWaveFDTD(WaveSimulationRequest{
		Nx:        81,
		Ny:        1,
		WaveSpeed: 1.0,
		Steps:     160,
		Boundary:  "mur",
	})
	if err != nil {
		t.Fatalf("Mur absorbing FDTD failed: %v", err)
	}
	if resMur.FinalEnergy >= 0.05*resMur.InitialEnergy {
		t.Fatalf("expected Mur absorbing boundaries to radiate >95%% of wave energy, initial=%v final=%v", resMur.InitialEnergy, resMur.FinalEnergy)
	}
}
