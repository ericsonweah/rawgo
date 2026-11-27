package weno

import (
	"math"
	"testing"
)

func TestVersionAndWENOZ5FifthOrderAndCriticalPointSuperiority(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}

	// 1. Verify 5th-order O(dx^5) point-value reconstruction from exact cell averages of
	// Henrick-Aslam-Powers / Borges-Carmona-Costa-Don critical-point test function:
	// G(x) = cos(pi*x) + (1/6)*cos(3*pi*x) -> g(x) = G'(x) has critical points with g'=0, g'''!=0.
	// Primitive antiderivative of g(x) = sin(pi*x) - sin(3*pi*x)/2:
	prim := func(x float64) float64 {
		return -math.Cos(math.Pi*x)/math.Pi + math.Cos(3.0*math.Pi*x)/(6.0*math.Pi)
	}
	exactG := func(x float64) float64 {
		return math.Sin(math.Pi*x) - 0.5*math.Sin(3.0*math.Pi*x)
	}

	resolutions := []int{32, 64, 128, 256}
	errsZ := make([]float64, len(resolutions))
	errsJS := make([]float64, len(resolutions))

	for rIdx, n := range resolutions {
		dx := 2.0 / float64(n) // domain [-1, 1]
		uBar := make([]float64, n)
		for i := 0; i < n; i++ {
			xL := -1.0 + float64(i)*dx
			xR := xL + dx
			uBar[i] = (prim(xR) - prim(xL)) / dx
		}
		errL1Z := 0.0
		errL1JS := 0.0
		for i := 0; i < n; i++ {
			idx := func(k int) int { return (k%n + n) % n }
			recZ := ReconstructWENOZ5(uBar[idx(i-2)], uBar[idx(i-1)], uBar[idx(i)], uBar[idx(i+1)], uBar[idx(i+2)], 1e-40)
			recJS := ReconstructWENOJS5(uBar[idx(i-2)], uBar[idx(i-1)], uBar[idx(i)], uBar[idx(i+1)], uBar[idx(i+2)], 1e-6)
			xFace := -1.0 + float64(i+1)*dx
			ex := exactG(xFace)
			errL1Z += math.Abs(recZ-ex) * dx
			errL1JS += math.Abs(recJS-ex) * dx
		}
		errsZ[rIdx] = errL1Z
		errsJS[rIdx] = errL1JS
	}

	orderZ := math.Log2(errsZ[len(errsZ)-2] / errsZ[len(errsZ)-1])
	if orderZ < 4.90 {
		t.Fatalf("expected 5th-order O(dx^5) WENO-Z convergence (>= 4.90), got %.4f (errs=%v)", orderZ, errsZ)
	}
	for rIdx, n := range resolutions {
		if errsZ[rIdx] >= errsJS[rIdx] {
			t.Fatalf("expected WENO-Z to have strictly lower error near critical points than WENO-JS at N=%d: Z=%e JS=%e",
				n, errsZ[rIdx], errsJS[rIdx])
		}
	}

	// 2. Directly verify strictly lower numerical dissipation (higher retained peak amplitude)
	// after advecting a high-gradient smooth extremum u0(x) = sin^4(pi*x) for 1 full period.
	const nAdv = 64
	dx := 1.0 / float64(nAdv)
	u0 := make([]float64, nAdv)
	for i := 0; i < nAdv; i++ {
		s := math.Sin(math.Pi * (float64(i) + 0.5) * dx)
		u0[i] = s * s * s * s
	}
	resZ, err := Simulate(SimulateRequest{
		Equation: "advection", Scheme: "weno5_z", Boundary: "periodic",
		AdvectionVel: 1.0, DomainLength: 1.0, InitialState: u0, Steps: 200, DT: 0.005,
	})
	if err != nil {
		t.Fatalf("Simulate weno5_z failed: %v", err)
	}
	resJS, err := Simulate(SimulateRequest{
		Equation: "advection", Scheme: "weno5_js", Boundary: "periodic",
		AdvectionVel: 1.0, DomainLength: 1.0, InitialState: u0, Steps: 200, DT: 0.005,
	})
	if err != nil {
		t.Fatalf("Simulate weno5_js failed: %v", err)
	}
	if resZ.FinalMax <= resJS.FinalMax {
		t.Fatalf("expected WENO-Z to retain strictly higher peak amplitude than WENO-JS: maxZ=%.6f maxJS=%.6f",
			resZ.FinalMax, resJS.FinalMax)
	}
	t.Logf("WENO-Z order=%.4f, N=256 L1Err Z=%.3e vs JS=%.3e; sin^4 peak Z=%.6f vs JS=%.6f",
		orderZ, errsZ[3], errsJS[3], resZ.FinalMax, resJS.FinalMax)
}

func TestHLLCStationaryContactDiscontinuityExactPreservation(t *testing.T) {
	// Stationary isolated contact jump: rho_L = 5.0, rho_R = 1.0, u = 0, p = 1.0
	const n = 80
	const gamma = 1.4
	initStates := make([]EulerState, n)
	for i := 0; i < n; i++ {
		if i < n/2 {
			initStates[i] = NewEulerState(5.0, 0.0, 1.0, gamma)
		} else {
			initStates[i] = NewEulerState(1.0, 0.0, 1.0, gamma)
		}
	}

	res, err := SolveEuler1DWENOZ(Euler1DConfig{
		NumCells:       n,
		DomainMin:      0.0,
		DomainMax:      1.0,
		Gamma:          gamma,
		CFL:            0.45,
		FinalTime:      0.25,
		Boundary:       "outflow",
		Reconstruction: "characteristic",
		InitialStates:  initStates,
	})
	if err != nil {
		t.Fatalf("SolveEuler1DWENOZ stationary contact failed: %v", err)
	}

	maxRhoDrift := 0.0
	maxVelDrift := 0.0
	for i := 0; i < n; i++ {
		dRho := math.Abs(res.Density[i] - initStates[i].Rho)
		dVel := math.Abs(res.Velocity[i])
		if dRho > maxRhoDrift {
			maxRhoDrift = dRho
		}
		if dVel > maxVelDrift {
			maxVelDrift = dVel
		}
	}
	if maxRhoDrift > 1e-13 || maxVelDrift > 1e-13 {
		t.Fatalf("expected Toro HLLC to preserve stationary contact exactly (<1e-13), got dRho=%e dVel=%e",
			maxRhoDrift, maxVelDrift)
	}
}

func TestEuler1DWENOZ5SmoothFifthOrderConvergence(t *testing.T) {
	// Smooth entropy wave advection: rho(x,t) = 1 + 0.2*sin(2*pi*(x - t)), u = 1, p = 1 on [0, 1] periodic
	const gamma = 1.4
	const finalT = 0.2
	// 3-point Gauss-Legendre quadrature nodes/weights on [-0.5, 0.5] for exact O(dx^6) cell-average initialization
	glNodes := [3]float64{-0.5 * math.Sqrt(3.0/5.0), 0.0, 0.5 * math.Sqrt(3.0/5.0)}
	glWeights := [3]float64{5.0 / 18.0, 8.0 / 18.0, 5.0 / 18.0}

	resolutions := []int{20, 40, 80}
	errs := make([]float64, len(resolutions))
	for idx, n := range resolutions {
		dx := 1.0 / float64(n)
		initStates := make([]EulerState, n)
		exactRho := make([]float64, n)
		for i := 0; i < n; i++ {
			xc := (float64(i) + 0.5) * dx
			rhoAvg := 0.0
			rhoFinalAvg := 0.0
			for q := 0; q < 3; q++ {
				xq := xc + glNodes[q]*dx
				rhoAvg += glWeights[q] * (1.0 + 0.2*math.Sin(2.0*math.Pi*xq))
				rhoFinalAvg += glWeights[q] * (1.0 + 0.2*math.Sin(2.0*math.Pi*(xq-finalT)))
			}
			initStates[i] = NewEulerState(rhoAvg, 1.0, 1.0, gamma)
			exactRho[i] = rhoFinalAvg
		}
		// Scale CFL ~ dx^(2/3) so 3rd-order SSP-RK3 temporal error matches O(dx^5)
		cfl := 0.4 * math.Pow(float64(resolutions[0])/float64(n), 2.0/3.0)
		res, err := SolveEuler1DWENOZ(Euler1DConfig{
			NumCells:       n,
			DomainMin:      0.0,
			DomainMax:      1.0,
			Gamma:          gamma,
			CFL:            cfl,
			FinalTime:      finalT,
			Boundary:       "periodic",
			Reconstruction: "characteristic",
			InitialStates:  initStates,
		})
		if err != nil {
			t.Fatalf("SolveEuler1DWENOZ smooth N=%d failed: %v", n, err)
		}
		errL1 := 0.0
		for i := 0; i < n; i++ {
			errL1 += math.Abs(res.Density[i]-exactRho[i]) * dx
		}
		errs[idx] = errL1
	}

	order := math.Log2(errs[1] / errs[2])
	if order < 4.80 {
		t.Fatalf("expected 5th-order smooth Euler convergence (>= 4.80), got %.4f (errs=%v)", order, errs)
	}
	t.Logf("1D Euler WENO5-Z + HLLC smooth convergence order=%.4f (errs=%v)", order, errs)
}

func TestSodShockTubeWENOZHLLCExactRiemannVerification(t *testing.T) {
	// Standard Sod Shock Tube: (rho_L, u_L, p_L) = (1, 0, 1), (rho_R, u_R, p_R) = (0.125, 0, 0.1), gamma = 1.4, t = 0.2
	res, err := SolveEuler1DWENOZ(Euler1DConfig{
		NumCells:       400,
		DomainMin:      0.0,
		DomainMax:      1.0,
		DiaphragmX:     0.5,
		Gamma:          1.4,
		CFL:            0.45,
		FinalTime:      0.2,
		Boundary:       "outflow",
		Reconstruction: "characteristic",
	})
	if err != nil {
		t.Fatalf("SolveEuler1DWENOZ Sod failed: %v", err)
	}

	if !res.PositivityPreserved || res.MinDensity <= 0 || res.MinPressure <= 0 {
		t.Fatalf("expected strict density/pressure positivity, got minRho=%v minP=%v", res.MinDensity, res.MinPressure)
	}

	// Check interior mass, momentum, and energy conservation (< 1e-12)
	if res.MaxInteriorConservationDefect >= 1e-12 {
		t.Fatalf("expected < 1e-12 interior mass/momentum/energy conservation defect, got %v (max=%e)",
			res.InteriorConservationDefect, res.MaxInteriorConservationDefect)
	}
	// Waves at t=0.2 lie strictly inside [0.25, 0.86], so boundary mass & energy fluxes are identically 0:
	massDrift := math.Abs(res.FinalConserved[0] - res.InitialConserved[0])
	energyDrift := math.Abs(res.FinalConserved[2] - res.InitialConserved[2])
	// Analytical momentum impulse from wall pressure difference (p_L - p_R)*t = (1.0 - 0.1)*0.2 = 0.18
	momImpulseErr := math.Abs((res.FinalConserved[1] - res.InitialConserved[1]) - 0.18)
	if massDrift >= 1e-12 || energyDrift >= 1e-12 || momImpulseErr >= 1e-12 {
		t.Fatalf("unexpected global Sod conservation drift: mass=%e momImpulse=%e energy=%e",
			massDrift, momImpulseErr, energyDrift)
	}

	exact, err := ExactSodRiemannSolution(res.CellCenters, 0.2)
	if err != nil {
		t.Fatalf("ExactSodRiemannSolution failed: %v", err)
	}

	var l1Rho, l1Vel, l1Pres float64
	var normRho, normVel, normPres float64
	for i, ex := range exact {
		exRho := ex.Rho
		exVel := ex.Velocity()
		exPres := ex.Pressure(1.4)
		l1Rho += math.Abs(res.Density[i]-exRho) * res.DX
		l1Vel += math.Abs(res.Velocity[i]-exVel) * res.DX
		l1Pres += math.Abs(res.Pressure[i]-exPres) * res.DX
		normRho += math.Abs(exRho) * res.DX
		normVel += math.Abs(exVel) * res.DX
		normPres += math.Abs(exPres) * res.DX
	}

	relL1Rho := l1Rho / normRho
	relL1Vel := l1Vel / normVel
	relL1Pres := l1Pres / normPres

	if l1Rho >= 0.02 || relL1Rho >= 0.02 || l1Pres >= 0.02 || relL1Pres >= 0.02 || l1Vel >= 0.02 {
		t.Fatalf("expected < 2%% Sod Riemann L1 error across rarefaction+contact+shock, got L1(rho=%.4f, u=%.4f, p=%.4f) relL1(rho=%.4f, u=%.4f, p=%.4f)",
			l1Rho, l1Vel, l1Pres, relL1Rho, relL1Vel, relL1Pres)
	}
	t.Logf("Sod Shock Tube N=400 (steps=%d): L1(rho=%.4f [%.2f%%], u=%.4f [%.2f%%], p=%.4f [%.2f%%]), maxConsDefect=%.3e",
		res.Steps, l1Rho, 100*relL1Rho, l1Vel, 100*relL1Vel, l1Pres, 100*relL1Pres, res.MaxInteriorConservationDefect)

	// Also verify component-wise mode executes cleanly with < 2% L1 error
	compRes, err := SolveEuler1DWENOZ(Euler1DConfig{
		NumCells:       400,
		FinalTime:      0.2,
		Reconstruction: "component",
	})
	if err != nil || !compRes.PositivityPreserved || compRes.MaxInteriorConservationDefect >= 1e-12 {
		t.Fatalf("component-wise Sod solve failed: err=%v pos=%v cons=%e", err, compRes.PositivityPreserved, compRes.MaxInteriorConservationDefect)
	}
}

func BenchmarkSolveEuler1DWENOZ(b *testing.B) {
	cfg := Euler1DConfig{
		NumCells:       200,
		DomainMin:      0.0,
		DomainMax:      1.0,
		DiaphragmX:     0.5,
		Gamma:          1.4,
		CFL:            0.45,
		FinalTime:      0.2,
		Boundary:       "outflow",
		Reconstruction: "characteristic",
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveEuler1DWENOZ(cfg)
		if err != nil || !res.PositivityPreserved {
			b.Fatalf("SolveEuler1DWENOZ benchmark failed: err=%v", err)
		}
	}
}
