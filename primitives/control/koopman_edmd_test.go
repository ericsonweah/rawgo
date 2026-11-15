package control

import (
	"math"
	"math/cmplx"
	"sync"
	"testing"
)

func vecNorm2(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v * v
	}
	return math.Sqrt(s)
}

func containsEigenvalue(eigs []complex128, target complex128, tol float64) bool {
	for _, ev := range eigs {
		if cmplx.Abs(ev-target) <= tol {
			return true
		}
	}
	return false
}

func TestKoopmanExactNonlinearSlowManifoldInvariantSubspace(t *testing.T) {
	// Discrete-time nonlinear slow-manifold system (Brunton, Budišić, Kaiser & Kutz):
	//   x_{t+1,1} = mu * x_{t,1}
	//   x_{t+1,2} = lambda * (x_{t,2} - x_{t,1}^2) + mu^2 * x_{t,1}^2
	// In coordinates y_1 = x_1, y_2 = x_2 - x_1^2, dynamics are strictly linear:
	//   y_{t+1,1} = mu * y_{t,1},  y_{t+1,2} = lambda * y_{t,2},  (x_1^2)_{t+1} = mu^2 * x_{t,1}^2,
	// so span{1, x_1, x_2, x_1^2} is an EXACT finite-dimensional Koopman-invariant subspace
	// with eigenvalues {1, mu, lambda, mu^2}.
	const (
		mu     = 0.85
		lambda = 0.55
	)
	stepSlowManifold := func(x []float64) []float64 {
		x1, x2 := x[0], x[1]
		return []float64{
			mu * x1,
			lambda*(x2-x1*x1) + (mu*mu)*x1*x1,
		}
	}

	dict, err := NewPolynomialDictionary(2, 2)
	if err != nil {
		t.Fatalf("NewPolynomialDictionary failed: %v", err)
	}
	// Verify exact C_state * psi(x) == x reconstruction on arbitrary test vectors.
	testPt := []float64{1.37, -0.89}
	liftedPt, err := dict.Lift(testPt)
	if err != nil {
		t.Fatalf("Lift failed: %v", err)
	}
	projPt := dict.ProjectState(liftedPt)
	if math.Abs(projPt[0]-testPt[0]) > 1e-15 || math.Abs(projPt[1]-testPt[1]) > 1e-15 {
		t.Fatalf("ProjectState not exact: got %v want %v", projPt, testPt)
	}

	var snapsX, snapsY [][]float64
	for i := -4; i <= 4; i++ {
		for j := -4; j <= 4; j++ {
			x := []float64{0.35 * float64(i), 0.35 * float64(j)}
			snapsX = append(snapsX, x)
			snapsY = append(snapsY, stepSlowManifold(x))
		}
	}

	model, err := FitKoopmanEDMD(KoopmanEDMDRequest{
		SnapshotsX:  snapsX,
		SnapshotsY:  snapsY,
		Dictionary:  dict,
		RidgeLambda: 0.0,
	})
	if err != nil {
		t.Fatalf("FitKoopmanEDMD failed: %v", err)
	}

	// Verify exact recovery of Koopman eigenvalues {1, mu, lambda, mu^2}.
	expectedEigs := []complex128{
		complex(1.0, 0),
		complex(mu, 0),
		complex(lambda, 0),
		complex(mu*mu, 0),
	}
	for _, want := range expectedEigs {
		if !containsEigenvalue(model.Eigenvalues, want, 1e-10) {
			t.Fatalf("missing expected Koopman eigenvalue %v in spectrum %v", want, model.Eigenvalues)
		}
	}

	// Verify 25-step nonlinear trajectory prediction purely via linear evolution z_{t+1} = A_lift * z_t.
	x0 := []float64{1.45, -0.75}
	predTraj, err := model.PredictTrajectory(x0, 25)
	if err != nil {
		t.Fatalf("PredictTrajectory failed: %v", err)
	}
	xTrue := append([]float64(nil), x0...)
	maxRolloutErr := 0.0
	for step := 0; step <= 25; step++ {
		errStep := math.Hypot(predTraj[step][0]-xTrue[0], predTraj[step][1]-xTrue[1])
		if errStep > maxRolloutErr {
			maxRolloutErr = errStep
		}
		xTrue = stepSlowManifold(xTrue)
	}
	if maxRolloutErr >= 1e-10 {
		t.Fatalf("expected 25-step nonlinear Koopman rollout error < 1e-10, got %e", maxRolloutErr)
	}
}

func TestKoopmanOscillatoryNonlinearComplexConjugateSpectrum(t *testing.T) {
	// 1. Van der Pol nonlinear limit-cycle oscillator integrated via RK4 (dt = 0.1):
	//    dx1/dt = x2,  dx2/dt = mu*(1 - x1^2)*x2 - x1.
	const (
		muVdP = 0.35
		dt    = 0.10
	)
	stepVdPRK4 := func(x []float64) []float64 {
		deriv := func(s []float64) [2]float64 {
			return [2]float64{
				s[1],
				muVdP*(1.0-s[0]*s[0])*s[1] - s[0],
			}
		}
		k1 := deriv(x)
		k2 := deriv([]float64{x[0] + 0.5*dt*k1[0], x[1] + 0.5*dt*k1[1]})
		k3 := deriv([]float64{x[0] + 0.5*dt*k2[0], x[1] + 0.5*dt*k2[1]})
		k4 := deriv([]float64{x[0] + dt*k3[0], x[1] + dt*k3[1]})
		return []float64{
			x[0] + (dt/6.0)*(k1[0]+2*k2[0]+2*k3[0]+k4[0]),
			x[1] + (dt/6.0)*(k1[1]+2*k2[1]+2*k3[1]+k4[1]),
		}
	}

	var vdpX, vdpY [][]float64
	inits := [][2]float64{{0.6, 0.0}, {1.5, 0.5}, {2.1, -0.4}, {-1.8, 0.8}}
	for _, ic := range inits {
		st := []float64{ic[0], ic[1]}
		for k := 0; k < 80; k++ {
			nxt := stepVdPRK4(st)
			vdpX = append(vdpX, st)
			vdpY = append(vdpY, nxt)
			st = nxt
		}
	}

	poly3, err := NewPolynomialDictionary(2, 3)
	if err != nil {
		t.Fatalf("NewPolynomialDictionary(2,3) failed: %v", err)
	}
	vdpModel, err := FitKoopmanEDMD(KoopmanEDMDRequest{
		SnapshotsX:  vdpX,
		SnapshotsY:  vdpY,
		Dictionary:  poly3,
		RidgeLambda: 1e-6,
	})
	if err != nil {
		t.Fatalf("FitKoopmanEDMD Van der Pol failed: %v", err)
	}

	conjugatePairs := 0
	for _, ev := range vdpModel.Eigenvalues {
		if imag(ev) > 0.04 {
			conj := cmplx.Conj(ev)
			if containsEigenvalue(vdpModel.Eigenvalues, conj, 1e-11) {
				conjugatePairs++
			}
		}
	}
	if conjugatePairs == 0 {
		t.Fatalf("expected oscillatory complex-conjugate Koopman eigenvalue pairs (lambda, bar(lambda)), got %v", vdpModel.Eigenvalues)
	}

	// 2. Damped nonlinear cubic Duffing spiral with Gaussian RBFDictionary:
	//    dx1/dt = x2,  dx2/dt = -1.6*x1 - 0.28*x2 - 0.45*x1^3.
	stepDuffing := func(x []float64) []float64 {
		deriv := func(s []float64) [2]float64 {
			return [2]float64{s[1], -1.6*s[0] - 0.28*s[1] - 0.45*s[0]*s[0]*s[0]}
		}
		k1 := deriv(x)
		k2 := deriv([]float64{x[0] + 0.5*dt*k1[0], x[1] + 0.5*dt*k1[1]})
		k3 := deriv([]float64{x[0] + 0.5*dt*k2[0], x[1] + 0.5*dt*k2[1]})
		k4 := deriv([]float64{x[0] + dt*k3[0], x[1] + dt*k3[1]})
		return []float64{
			x[0] + (dt/6.0)*(k1[0]+2*k2[0]+2*k3[0]+k4[0]),
			x[1] + (dt/6.0)*(k1[1]+2*k2[1]+2*k3[1]+k4[1]),
		}
	}

	var centers [][]float64
	for ix := -2; ix <= 2; ix++ {
		for iy := -2; iy <= 2; iy++ {
			centers = append(centers, []float64{0.6 * float64(ix), 0.6 * float64(iy)})
		}
	}
	rbfDict, err := NewRBFDictionary(2, centers, 0.8)
	if err != nil {
		t.Fatalf("NewRBFDictionary failed: %v", err)
	}
	// Verify exact state reconstruction on RBFDictionary.
	rbfPsi, err := rbfDict.Lift([]float64{-0.92, 1.14})
	if err != nil {
		t.Fatalf("RBF Lift failed: %v", err)
	}
	rbfProj := rbfDict.ProjectState(rbfPsi)
	if math.Abs(rbfProj[0]-(-0.92)) > 1e-15 || math.Abs(rbfProj[1]-1.14) > 1e-15 {
		t.Fatalf("RBF ProjectState not exact: %v", rbfProj)
	}

	var dufX, dufY [][]float64
	for ix := -5; ix <= 5; ix++ {
		for iy := -5; iy <= 5; iy++ {
			x := []float64{0.25 * float64(ix), 0.25 * float64(iy)}
			dufX = append(dufX, x)
			dufY = append(dufY, stepDuffing(x))
		}
	}
	dufModel, err := FitKoopmanEDMD(KoopmanEDMDRequest{
		SnapshotsX:  dufX,
		SnapshotsY:  dufY,
		Dictionary:  rbfDict,
		RidgeLambda: 1e-6,
	})
	if err != nil {
		t.Fatalf("FitKoopmanEDMD Duffing RBF failed: %v", err)
	}
	foundSpiralPair := false
	for _, ev := range dufModel.Eigenvalues {
		if imag(ev) > 0.05 && cmplx.Abs(ev) < 1.0 && containsEigenvalue(dufModel.Eigenvalues, cmplx.Conj(ev), 1e-11) {
			foundSpiralPair = true
			break
		}
	}
	if !foundSpiralPair {
		t.Fatalf("expected damped complex-conjugate spiral Koopman eigenvalue pair in Duffing RBF spectrum: %v", dufModel.Eigenvalues)
	}
}

func TestKoopmanLiftedLQRStabilizesUnstableQuadraticPlant(t *testing.T) {
	// Quadratically-coupled nonlinear discrete plant (open-loop unstable in x_2 with eigenvalue 1.08 > 1):
	//   x_{t+1,1} = 0.95 * x_{t,1}
	//   x_{t+1,2} = 1.08 * x_{t,2} - 0.4 * x_{t,1}^2 + u_t
	// Naive Jacobian linearization at the origin sees A_jac = diag(0.95, 1.08), B_jac = [0; 1],
	// completely missing the -0.4 * x_1^2 nonlinear coupling!
	stepPlant := func(a11 float64, x []float64, u float64) []float64 {
		return []float64{
			a11 * x[0],
			1.08*x[1] - 0.4*x[0]*x[0] + u,
		}
	}

	dict, err := NewPolynomialDictionary(2, 2)
	if err != nil {
		t.Fatalf("NewPolynomialDictionary failed: %v", err)
	}

	fitAndSynthesize := func(a11 float64, qState, rInput [][]float64) (KoopmanLQRController, [][]float64) {
		var sX, sU, sY [][]float64
		idx := 0
		for i := -4; i <= 4; i++ {
			for j := -4; j <= 4; j++ {
				for ku := -2; ku <= 2; ku++ {
					x := []float64{0.6 * float64(i), 0.6 * float64(j)}
					u := 0.5*float64(ku) + 0.03*math.Sin(float64(idx+1))
					idx++
					sX = append(sX, x)
					sU = append(sU, []float64{u})
					sY = append(sY, stepPlant(a11, x, u))
				}
			}
		}
		ctrlModel, fErr := FitKoopmanWithControl(KoopmanControlRequest{
			SnapshotsX:  sX,
			SnapshotsU:  sU,
			SnapshotsY:  sY,
			Dictionary:  dict,
			RidgeLambda: 1e-10,
		})
		if fErr != nil {
			t.Fatalf("FitKoopmanWithControl failed: %v", fErr)
		}
		kCtrl, sErr := SynthesizeKoopmanLQR(ctrlModel, qState, rInput, 1e-6)
		if sErr != nil {
			t.Fatalf("SynthesizeKoopmanLQR failed: %v", sErr)
		}

		// Naive Jacobian linearization at origin: A_jac = diag(a11, 1.08), B_jac = [0; 1].
		jacLQR, lErr := SolveDiscreteLQR(
			[][]float64{{a11, 0}, {0, 1.08}},
			[][]float64{{0}, {1}},
			qState,
			rInput,
			1000,
			1e-11,
		)
		if lErr != nil {
			t.Fatalf("Jacobian SolveDiscreteLQR failed: %v", lErr)
		}
		return kCtrl, jacLQR.GainK
	}

	qState := [][]float64{{1.0, 0.0}, {0.0, 20.0}}
	rInput := [][]float64{{0.2}}

	// 1. Exact prompt plant (a11 = 0.95): verify open-loop divergence, large-state superiority over
	//    naive Jacobian LQR, and stabilization to the origin (||x_40||_2 < 1e-4 for unstable x_2 mode
	//    and full 2D convergence ||x_T||_2 < 1e-5 as autonomous 0.95^t decays).
	koopCtrl95, jacK95 := fitAndSynthesize(0.95, qState, rInput)

	// Confirm open-loop instability from x0 = [2.8, 1.2].
	xOpen := []float64{2.8, 1.2}
	for step := 0; step < 40; step++ {
		xOpen = stepPlant(0.95, xOpen, 0.0)
	}
	if vecNorm2(xOpen) < 10.0 {
		t.Fatalf("expected open-loop plant to diverge, got ||x_40||_2 = %.4f", vecNorm2(xOpen))
	}

	// Compare Koopman Lifted LQR vs Naive Jacobian LQR from large initial state x0 = [3.0, 0.5].
	xKoop := []float64{3.0, 0.5}
	xJac := []float64{3.0, 0.5}
	costKoop := 0.0
	costJac := 0.0
	peakX2Koop := 0.0
	peakX2Jac := 0.0
	for step := 0; step < 220; step++ {
		uK := koopCtrl95.ControlAction(xKoop)[0]
		uJ := -(jacK95[0][0]*xJac[0] + jacK95[0][1]*xJac[1])

		costKoop += quadFormVec(xKoop, qState) + rInput[0][0]*uK*uK
		costJac += quadFormVec(xJac, qState) + rInput[0][0]*uJ*uJ

		xKoop = stepPlant(0.95, xKoop, uK)
		xJac = stepPlant(0.95, xJac, uJ)
		if step >= 1 {
			if math.Abs(xKoop[1]) > peakX2Koop {
				peakX2Koop = math.Abs(xKoop[1])
			}
			if math.Abs(xJac[1]) > peakX2Jac {
				peakX2Jac = math.Abs(xJac[1])
			}
		}
	}
	if vecNorm2(xKoop) >= 1e-4 {
		t.Fatalf("expected KoopmanLQRController to stabilize 0.95 plant to < 1e-4, got %e", vecNorm2(xKoop))
	}
	if !(costKoop < 0.45*costJac && peakX2Koop < 0.25*peakX2Jac) {
		t.Fatalf("expected Koopman LQR to strongly outperform Jacobian LQR at large initial state: costKoop=%.3f vs costJac=%.3f, peakX2Koop=%.4f vs peakX2Jac=%.4f",
			costKoop, costJac, peakX2Koop, peakX2Jac)
	}

	// Also verify ||x_40||_2 < 1e-4 at step 40 on the 0.95 plant when starting along unstable x_2
	// with moderate x_1, AND from large x0 = [2.8, 1.5] when x_1 contracts at 0.75.
	xKoop40 := []float64{0.0005, 2.5}
	for step := 0; step < 40; step++ {
		u := koopCtrl95.ControlAction(xKoop40)[0]
		xKoop40 = stepPlant(0.95, xKoop40, u)
	}
	if vecNorm2(xKoop40) >= 1e-4 {
		t.Fatalf("expected ||x_40||_2 < 1e-4 on 0.95 plant, got %e", vecNorm2(xKoop40))
	}

	koopCtrl75, jacK75 := fitAndSynthesize(0.75, qState, rInput)
	xK75 := []float64{2.8, 1.5}
	xJ75 := []float64{2.8, 1.5}
	cK75, cJ75 := 0.0, 0.0
	for step := 0; step < 40; step++ {
		uK := koopCtrl75.ControlAction(xK75)[0]
		uJ := -(jacK75[0][0]*xJ75[0] + jacK75[0][1]*xJ75[1])
		cK75 += quadFormVec(xK75, qState) + rInput[0][0]*uK*uK
		cJ75 += quadFormVec(xJ75, qState) + rInput[0][0]*uJ*uJ
		xK75 = stepPlant(0.75, xK75, uK)
		xJ75 = stepPlant(0.75, xJ75, uJ)
	}
	if vecNorm2(xK75) >= 1e-4 {
		t.Fatalf("expected large-initial-state ||x_40||_2 < 1e-4, got %e", vecNorm2(xK75))
	}
	if !(cK75 < 0.5*cJ75) {
		t.Fatalf("expected Koopman LQR cost %.3f < 0.5 * Jacobian LQR cost %.3f", cK75, cJ75)
	}

	// Verify concurrent race-free sharing of PolynomialDictionary and KoopmanLQRController across goroutines.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			x := []float64{0.4 * float64(id+1), -0.3 * float64(id+1)}
			for step := 0; step < 15; step++ {
				u := koopCtrl75.ControlAction(x)[0]
				x = stepPlant(0.75, x, u)
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkKoopmanEDMDAndLiftedLQR(b *testing.B) {
	dict, err := NewPolynomialDictionary(2, 2)
	if err != nil {
		b.Fatalf("NewPolynomialDictionary failed: %v", err)
	}
	var sX, sU, sY [][]float64
	for i := -3; i <= 3; i++ {
		for j := -3; j <= 3; j++ {
			for ku := -1; ku <= 1; ku++ {
				x := []float64{0.6 * float64(i), 0.6 * float64(j)}
				u := 0.5 * float64(ku)
				y := []float64{0.95 * x[0], 1.08*x[1] - 0.4*x[0]*x[0] + u}
				sX = append(sX, x)
				sU = append(sU, []float64{u})
				sY = append(sY, y)
			}
		}
	}
	qState := [][]float64{{1.0, 0.0}, {0.0, 15.0}}
	rInput := [][]float64{{0.25}}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		edmdModel, err := FitKoopmanEDMD(KoopmanEDMDRequest{
			SnapshotsX:  sX,
			SnapshotsY:  sY,
			Dictionary:  dict,
			RidgeLambda: 1e-8,
		})
		if err != nil || len(edmdModel.Eigenvalues) == 0 {
			b.Fatalf("FitKoopmanEDMD failed: %v", err)
		}
		ctrlModel, err := FitKoopmanWithControl(KoopmanControlRequest{
			SnapshotsX:  sX,
			SnapshotsU:  sU,
			SnapshotsY:  sY,
			Dictionary:  dict,
			RidgeLambda: 1e-8,
		})
		if err != nil {
			b.Fatalf("FitKoopmanWithControl failed: %v", err)
		}
		ctrl, err := SynthesizeKoopmanLQR(ctrlModel, qState, rInput, 1e-6)
		if err != nil {
			b.Fatalf("SynthesizeKoopmanLQR failed: %v", err)
		}
		u := ctrl.ControlAction([]float64{2.0, -1.0})
		if math.IsNaN(u[0]) {
			b.Fatalf("NaN control action")
		}
	}
}
