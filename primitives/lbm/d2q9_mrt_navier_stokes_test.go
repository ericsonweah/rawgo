package lbm

import (
	"math"
	"testing"
)

func TestD2Q9MRTAlgebraicInvariantsAndZouHeMoments(t *testing.T) {
	// 1. Verify D2Q9 weights & second-order isotropy c_s^2 = 1/3
	w := D2Q9Weights()
	ex, ey := D2Q9Velocities()
	if math.Abs(w[0]-4.0/9.0) > 1e-16 || math.Abs(w[1]-1.0/9.0) > 1e-16 || math.Abs(w[5]-1.0/36.0) > 1e-16 {
		t.Fatalf("unexpected D2Q9 weights: %v", w)
	}
	var sumW, sumWxx, sumWyy, sumWxy float64
	for i := 0; i < 9; i++ {
		sumW += w[i]
		sumWxx += w[i] * float64(ex[i]*ex[i])
		sumWyy += w[i] * float64(ey[i]*ey[i])
		sumWxy += w[i] * float64(ex[i]*ey[i])
	}
	if math.Abs(sumW-1.0) > 1e-15 || math.Abs(sumWxx-D2Q9SpeedOfSoundSq) > 1e-15 ||
		math.Abs(sumWyy-D2Q9SpeedOfSoundSq) > 1e-15 || math.Abs(sumWxy) > 1e-15 {
		t.Fatalf("D2Q9 isotropy failed: sumW=%g, xx=%g, yy=%g, xy=%g", sumW, sumWxx, sumWyy, sumWxy)
	}
	if math.Abs(D2Q9KinematicViscosity(0.8)-0.1) > 1e-15 {
		t.Fatalf("expected nu(0.8) == 0.1, got %g", D2Q9KinematicViscosity(0.8))
	}

	// 2. Verify M * M^{-1} = I_9 and pairwise row orthogonality of Lallemand-Luo 9x9 matrix M
	M := D2Q9MRTMatrix()
	MInv := D2Q9MRTInverseMatrix()
	for r := 0; r < 9; r++ {
		for c := 0; c < 9; c++ {
			dotRow := 0.0
			prod := 0.0
			for k := 0; k < 9; k++ {
				dotRow += M[r][k] * M[c][k]
				prod += M[r][k] * MInv[k][c]
			}
			if r != c && math.Abs(dotRow) > 1e-15 {
				t.Fatalf("MRT rows %d and %d not orthogonal: dot=%g", r, c, dotRow)
			}
			want := 0.0
			if r == c {
				want = 1.0
			}
			if math.Abs(prod-want) > 1e-15 {
				t.Fatalf("(M * MInv)[%d][%d] = %g, want %g", r, c, prod, want)
			}
		}
	}

	// 3. Verify MRT reduces identically to BGK when all relaxation rates equal omega = 1/tau,
	// and conserves mass + adds exact body-force impulse for arbitrary rates.
	fSample := [9]float64{0.44, 0.12, 0.10, 0.11, 0.09, 0.032, 0.026, 0.025, 0.029}
	tau := 0.72
	omega := 1.0 / tau
	fx, fy := 2e-4, -1e-4

	fBGK := CollideD2Q9BGK(fSample, tau, fx, fy)
	fMRTEq := CollideD2Q9MRT(fSample, tau, omega, omega, omega, fx, fy)
	fMRT := CollideD2Q9MRT(fSample, tau, 1.19, 1.40, 1.20, fx, fy)

	var rhoBefore, jxBefore, jyBefore, rhoAfter, jxAfter, jyAfter float64
	for i := 0; i < 9; i++ {
		if math.Abs(fBGK[i]-fMRTEq[i]) > 1e-15 {
			t.Fatalf("BGK vs equal-rate MRT mismatch at %d: %g vs %g", i, fBGK[i], fMRTEq[i])
		}
		rhoBefore += fSample[i]
		jxBefore += fSample[i] * float64(ex[i])
		jyBefore += fSample[i] * float64(ey[i])
		rhoAfter += fMRT[i]
		jxAfter += fMRT[i] * float64(ex[i])
		jyAfter += fMRT[i] * float64(ey[i])
	}
	if math.Abs(rhoAfter-rhoBefore) > 1e-15 || math.Abs(jxAfter-(jxBefore+fx)) > 1e-15 || math.Abs(jyAfter-(jyBefore+fy)) > 1e-15 {
		t.Fatalf("MRT conservation failed: dRho=%g, dJx=%g (want %g), dJy=%g (want %g)",
			rhoAfter-rhoBefore, jxAfter-jxBefore, fx, jyAfter-jyBefore, fy)
	}

	// 4. Verify Zou-He exact non-equilibrium velocity & pressure boundary conditions
	checkMoments := func(name string, f [9]float64, wantUx, wantUy float64, checkRho bool, wantRho float64) {
		var r, jx, jy float64
		for i := 0; i < 9; i++ {
			r += f[i]
			jx += f[i] * float64(ex[i])
			jy += f[i] * float64(ey[i])
		}
		if checkRho && math.Abs(r-wantRho) > 1e-14 {
			t.Fatalf("%s: rho=%g, want %g", name, r, wantRho)
		}
		if math.Abs(jx/r-wantUx) > 1e-14 || math.Abs(jy/r-wantUy) > 1e-14 {
			t.Fatalf("%s: u=(%g, %g), want (%g, %g)", name, jx/r, jy/r, wantUx, wantUy)
		}
	}
	checkMoments("ZouHeWest", ZouHeWestVelocityBC(fSample, 0.06, -0.02), 0.06, -0.02, false, 0)
	fEast := ZouHeEastPressureBC(fSample, 1.02, 0.01)
	var rE, jyE float64
	for i := 0; i < 9; i++ {
		rE += fEast[i]
		jyE += fEast[i] * float64(ey[i])
	}
	if math.Abs(rE-1.02) > 1e-14 || math.Abs(jyE/rE-0.01) > 1e-14 {
		t.Fatalf("ZouHeEast failed: rho=%g, uy=%g", rE, jyE/rE)
	}
	checkMoments("ZouHeNorth", ZouHeNorthVelocityBC(fSample, 0.10, 0.0), 0.10, 0.0, false, 0)
	checkMoments("ZouHeSouth", ZouHeSouthVelocityBC(fSample, -0.04, 0.01), -0.04, 0.01, false, 0)
}

func TestPlanePoiseuilleChannelAnalyticalProfile(t *testing.T) {
	// 1. Zou-He parabolic velocity inlet + constant-pressure outlet Poiseuille channel
	resZouHe, err := SimulateD2Q9PoiseuilleChannel(PoiseuilleChannelConfig{
		Width:          40,
		Height:         22, // H = 20 fluid rows
		Tau:            0.8,
		MaxVelocity:    0.005,
		Steps:          5500,
		CollisionModel: CollisionMRT,
	})
	if err != nil {
		t.Fatalf("SimulateD2Q9PoiseuilleChannel (Zou-He) failed: %v", err)
	}
	if !resZouHe.ParabolicProfileOK || resZouHe.RelativeL2Error >= 1e-3 {
		t.Fatalf("expected Poiseuille Zou-He relative L2 error < 1e-3, got %g", resZouHe.RelativeL2Error)
	}

	// 2. Periodic body-force Poiseuille channel
	resForce, err := SimulateD2Q9PoiseuilleChannel(PoiseuilleChannelConfig{
		Width:             12,
		Height:            22,
		Tau:               0.8,
		MaxVelocity:       0.005,
		Steps:             5500,
		CollisionModel:    CollisionMRT,
		PeriodicBodyForce: true,
	})
	if err != nil {
		t.Fatalf("SimulateD2Q9PoiseuilleChannel (body-force) failed: %v", err)
	}
	if !resForce.ParabolicProfileOK || resForce.RelativeL2Error >= 1e-3 {
		t.Fatalf("expected Poiseuille body-force relative L2 error < 1e-3, got %g", resForce.RelativeL2Error)
	}
	t.Logf("Plane Poiseuille relative L2 error: Zou-He=%g, Periodic-Force=%g (< 1e-3)", resZouHe.RelativeL2Error, resForce.RelativeL2Error)
}

func TestLidDrivenCavityRe100GhiaGhiaShinBenchmark(t *testing.T) {
	res, err := SimulateD2Q9LidDrivenCavity(LidDrivenCavityConfig{
		Size:           56,
		Reynolds:       100.0,
		LidVelocity:    0.12,
		Steps:          6000,
		CollisionModel: CollisionMRT,
	})
	if err != nil {
		t.Fatalf("SimulateD2Q9LidDrivenCavity(Re=100) failed: %v", err)
	}

	// 1. Strict total fluid mass conservation < 1e-12
	if !res.MassConserved || res.RelativeMassError >= 1e-12 {
		t.Fatalf("expected cavity relative mass error < 1e-12, got %g", res.RelativeMassError)
	}

	// 2. Primary vortex center matching Ghia, Ghia & Shin (1982): (x_c, y_c) ~ (0.6172, 0.7344)
	if math.Abs(res.PrimaryVortexX-0.6172) > 0.03 || math.Abs(res.PrimaryVortexY-0.7344) > 0.03 {
		t.Fatalf("primary vortex center (%.4f, %.4f) deviates from Ghia et al. (0.6172, 0.7344)",
			res.PrimaryVortexX, res.PrimaryVortexY)
	}

	// 3. Centerline velocity extrema matching Ghia, Ghia & Shin (1982) Re=100:
	//    u_x,min(0.5, y)/U_lid = -0.21090
	//    u_y,max(x, 0.5)/U_lid = +0.17527
	//    u_y,min(x, 0.5)/U_lid = -0.24533
	if math.Abs(res.MinVerticalCenterlineUx-(-0.21090)) > 0.02 {
		t.Fatalf("u_x,min/U_lid = %.5f, want ~ -0.21090 (Ghia et al. 1982)", res.MinVerticalCenterlineUx)
	}
	if math.Abs(res.MaxHorizontalCenterlineUy-0.17527) > 0.02 {
		t.Fatalf("u_y,max/U_lid = %.5f, want ~ +0.17527 (Ghia et al. 1982)", res.MaxHorizontalCenterlineUy)
	}
	if math.Abs(res.MinHorizontalCenterlineUy-(-0.24533)) > 0.025 {
		t.Fatalf("u_y,min/U_lid = %.5f, want ~ -0.24533 (Ghia et al. 1982)", res.MinHorizontalCenterlineUy)
	}

	t.Logf("Re=100 Cavity (64x64 MRT): massErr=%g, vortex=(%.4f, %.4f), uxMin=%.4f (Ghia -0.2109), uyMax=%.4f (Ghia +0.1753), uyMin=%.4f (Ghia -0.2453)",
		res.RelativeMassError, res.PrimaryVortexX, res.PrimaryVortexY,
		res.MinVerticalCenterlineUx, res.MaxHorizontalCenterlineUy, res.MinHorizontalCenterlineUy)
}

func TestCylinderObstacleDragAndHighReMRTStabilityVsBGK(t *testing.T) {
	// 1. Moderate Re laminar flow past circular cylinder: positive C_D > 0 and exact zero interior velocity
	resMod, err := SimulateD2Q9CylinderObstacle(CylinderObstacleConfig{
		Width:          100,
		Height:         36,
		CenterX:        25.0,
		CenterY:        17.5,
		Radius:         4.0,
		Tau:            0.62,
		InletVelocity:  0.08,
		Steps:          900,
		CollisionModel: CollisionMRT,
	})
	if err != nil {
		t.Fatalf("SimulateD2Q9CylinderObstacle failed: %v", err)
	}
	if resMod.Diverged || resMod.DragCoefficient <= 0 || resMod.DragForce <= 0 {
		t.Fatalf("expected stable cylinder flow with C_D > 0, got C_D=%g diverged=%v", resMod.DragCoefficient, resMod.Diverged)
	}
	if resMod.MaxObstacleInteriorSpeed != 0.0 {
		t.Fatalf("expected exact zero velocity inside solid cylinder, got %g", resMod.MaxObstacleInteriorSpeed)
	}

	// 2. High-Re low-viscosity regime (tau -> 0.506, U_in = 0.14):
	//    Verify Lallemand-Luo MRT damps acoustic/ghost modes and stays smooth & stable where BGK exhibits checkerboard oscillations or diverges!
	highReCfg := CylinderObstacleConfig{
		Width:         110,
		Height:        36,
		CenterX:       24.0,
		CenterY:       17.5,
		Radius:        4.0,
		Tau:           0.506,
		InletVelocity: 0.14,
		Steps:         1200,
	}

	highReCfg.CollisionModel = CollisionMRT
	mrtHigh, err := SimulateD2Q9CylinderObstacle(highReCfg)
	if err != nil {
		t.Fatalf("high-Re MRT cylinder failed: %v", err)
	}
	if mrtHigh.Diverged || mrtHigh.DragCoefficient <= 0 || mrtHigh.MaxObstacleInteriorSpeed != 0 {
		t.Fatalf("expected high-Re MRT (tau=0.506) to remain unconditionally stable with C_D > 0, got diverged=%v C_D=%g", mrtHigh.Diverged, mrtHigh.DragCoefficient)
	}

	highReCfg.CollisionModel = CollisionBGK
	bgkHigh, err := SimulateD2Q9CylinderObstacle(highReCfg)
	if err != nil {
		t.Fatalf("high-Re BGK cylinder returned error: %v", err)
	}
	if !bgkHigh.Diverged && bgkHigh.CheckerboardOscillation <= 1.25*mrtHigh.CheckerboardOscillation {
		t.Fatalf("expected BGK at tau=0.506 to diverge or exhibit higher checkerboard oscillation vs MRT (BGK cb=%g, MRT cb=%g)",
			bgkHigh.CheckerboardOscillation, mrtHigh.CheckerboardOscillation)
	}
	t.Logf("Cylinder (tau=0.62 MRT): Re=%.1f C_D=%.3f | High-Re (tau=0.506, Re=%.1f): MRT stable (C_D=%.3f, cb=%g) vs BGK (diverged=%v, cb=%g)",
		resMod.Reynolds, resMod.DragCoefficient, mrtHigh.Reynolds, mrtHigh.DragCoefficient, mrtHigh.CheckerboardOscillation,
		bgkHigh.Diverged, bgkHigh.CheckerboardOscillation)
}

func BenchmarkCollideD2Q9MRT(b *testing.B) {
	f := [9]float64{0.44, 0.12, 0.10, 0.11, 0.09, 0.032, 0.026, 0.025, 0.029}
	var out [9]float64
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out = CollideD2Q9MRT(f, 0.65, 1.19, 1.40, 1.20, 1e-5, 0)
	}
	if out[0] <= 0 {
		b.Fatal("unexpected non-positive rest population")
	}
}

func BenchmarkLidDrivenCavityMRT(b *testing.B) {
	cfg := LidDrivenCavityConfig{
		Size:           32,
		Reynolds:       100,
		LidVelocity:    0.10,
		Steps:          200,
		CollisionModel: CollisionMRT,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SimulateD2Q9LidDrivenCavity(cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCylinderObstacleMRT(b *testing.B) {
	cfg := CylinderObstacleConfig{
		Width:          80,
		Height:         30,
		CenterX:        20,
		CenterY:        14.5,
		Radius:         3.5,
		Tau:            0.55,
		InletVelocity:  0.08,
		Steps:          150,
		CollisionModel: CollisionMRT,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SimulateD2Q9CylinderObstacle(cfg); err != nil {
			b.Fatal(err)
		}
	}
}
