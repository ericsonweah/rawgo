package fvm

import (
	"math"
	"testing"
)

func TestSolve2DEulerMUSCLHLLCCylindricalBlastSymmetryAndConservation(t *testing.T) {
	cfg, err := BuildCylindricalBlastEuler2D(48, 48, 0.12)
	if err != nil {
		t.Fatalf("BuildCylindricalBlastEuler2D error: %v", err)
	}
	res, err := Solve2DEulerMUSCLHLLC(cfg)
	if err != nil {
		t.Fatalf("Solve2DEulerMUSCLHLLC error: %v", err)
	}
	if !res.PositivityVerified || res.MinDensity <= 0 || res.MinPressure <= 0 {
		t.Fatalf("expected strict positivity, got minRho=%e minP=%e ok=%v", res.MinDensity, res.MinPressure, res.PositivityVerified)
	}
	if !res.ConservationVerified || res.MassConservationDefect > 1e-12 || res.EnergyConservationDefect > 1e-12 {
		t.Fatalf("expected mass & energy conservation < 1e-12, got massDef=%e energyDef=%e",
			res.MassConservationDefect, res.EnergyConservationDefect)
	}
	if res.D4TransposeSymmetryDefect > 1e-12 {
		t.Fatalf("expected exact D4 transpose symmetry < 1e-12, got %e", res.D4TransposeSymmetryDefect)
	}
	if res.AzimuthalShellRelSpread > 0.035 {
		t.Fatalf("expected tight cylindrical radial symmetry (shell spread <= 3.5%%), got %.4f", res.AzimuthalShellRelSpread)
	}
	if res.MaxMach <= 0.4 {
		t.Fatalf("expected supersonic/transonic radial blast wave (MaxMach > 0.4), got %f", res.MaxMach)
	}

	// Verify periodic boundary also conserves mass, energy, AND both momentum components to < 1e-12
	cfgPer, _ := BuildCylindricalBlastEuler2D(32, 32, 0.08)
	cfgPer.Boundary = "periodic"
	cfgPer.Limiter = "vanleer"
	for idx := range cfgPer.InitialCells {
		c := cfgPer.InitialCells[idx]
		// Add uniform background drift (u0 = 0.25, v0 = -0.15)
		rho, _, _, p, _ := ConservativeToPrimitiveEuler2D(c, cfgPer.Gamma)
		cfgPer.InitialCells[idx] = PrimitiveToConservativeEuler2D(rho, 0.25, -0.15, p, cfgPer.Gamma)
	}
	var initPX, initPY float64
	for _, c := range cfgPer.InitialCells {
		initPX += c.RhoU
		initPY += c.RhoV
	}
	resPer, err := Solve2DEulerMUSCLHLLC(cfgPer)
	if err != nil {
		t.Fatalf("periodic Solve2DEulerMUSCLHLLC error: %v", err)
	}
	var finalPX, finalPY float64
	for _, c := range resPer.FinalCells {
		finalPX += c.RhoU
		finalPY += c.RhoV
	}
	if !resPer.ConservationVerified || math.Abs(finalPX-initPX) > 1e-11 || math.Abs(finalPY-initPY) > 1e-11 {
		t.Fatalf("periodic conservation violated: massDef=%e energyDef=%e dPX=%e dPY=%e",
			resPer.MassConservationDefect, resPer.EnergyConservationDefect,
			math.Abs(finalPX-initPX), math.Abs(finalPY-initPY))
	}
}

func TestSolve2DShallowWaterHLLCLakeAtRestCPropertyAndCircularDamBreak(t *testing.T) {
	// 1. Audusse Well-Balanced Lake-at-Rest C-Property over non-flat seamount bathymetry:
	//    eta = h + z_b == 1.0, u = v = 0 MUST remain at rest to machine precision (< 1e-13)!
	lakeCfg, err := BuildCircularDamBreakSWE2D(32, 32, 0.0, 0.15)
	if err != nil {
		t.Fatalf("BuildCircularDamBreakSWE2D(lake) error: %v", err)
	}
	lakeRes, err := Solve2DShallowWaterHLLC(lakeCfg)
	if err != nil {
		t.Fatalf("Solve2DShallowWaterHLLC(lake) error: %v", err)
	}
	if !lakeRes.LakeAtRestCPropertyOK || lakeRes.MaxRHSResidualInitial > 1e-13 {
		t.Fatalf("Lake-at-rest C-property violated: initRHS=%e ok=%v",
			lakeRes.MaxRHSResidualInitial, lakeRes.LakeAtRestCPropertyOK)
	}
	if math.Abs(lakeRes.MaxSurfaceEta-1.0) > 1e-12 || math.Abs(lakeRes.MinSurfaceEta-1.0) > 1e-12 {
		t.Fatalf("Lake-at-rest free surface drifted: minEta=%.15f maxEta=%.15f",
			lakeRes.MinSurfaceEta, lakeRes.MaxSurfaceEta)
	}
	for idx, c := range lakeRes.FinalCells {
		if math.Abs(c.HU) > 1e-12 || math.Abs(c.HV) > 1e-12 {
			t.Fatalf("spurious lake-at-rest current at cell %d: hu=%e hv=%e", idx, c.HU, c.HV)
		}
	}

	// 2. Nonlinear 2D Circular Dam-Break over submerged seamount bathymetry
	damCfg, err := BuildCircularDamBreakSWE2D(40, 40, 0.65, 0.12)
	if err != nil {
		t.Fatalf("BuildCircularDamBreakSWE2D(dam) error: %v", err)
	}
	damRes, err := Solve2DShallowWaterHLLC(damCfg)
	if err != nil {
		t.Fatalf("Solve2DShallowWaterHLLC(dam) error: %v", err)
	}
	if damRes.VolumeConservationDefect > 1e-12 {
		t.Fatalf("expected SWE volume conservation < 1e-12, got %e", damRes.VolumeConservationDefect)
	}
	if damRes.MinDepth <= 0 {
		t.Fatalf("expected strictly positive wet depth, got %e", damRes.MinDepth)
	}
	// Verify exact D4 transpose symmetry on symmetric bathymetry + circular dam
	for j := 0; j < damRes.NY; j++ {
		for i := j + 1; i < damRes.NX; i++ {
			d := math.Abs(damRes.SurfaceEtaField[j*damRes.NX+i] - damRes.SurfaceEtaField[i*damRes.NX+j])
			if d > 1e-12 {
				t.Fatalf("2D SWE dam-break symmetry defect at (%d,%d): %e", i, j, d)
			}
		}
	}
}

func BenchmarkSolve2DEulerMUSCLHLLC32x32(b *testing.B) {
	cfg, err := BuildCylindricalBlastEuler2D(32, 32, 0.06)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Solve2DEulerMUSCLHLLC(cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSolve2DShallowWaterHLLC32x32(b *testing.B) {
	cfg, err := BuildCircularDamBreakSWE2D(32, 32, 0.65, 0.06)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Solve2DShallowWaterHLLC(cfg); err != nil {
			b.Fatal(err)
		}
	}
}
