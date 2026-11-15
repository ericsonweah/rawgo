package sinkhorn

import (
	"math"
	"sync"
	"testing"
)

func build1DGrid(n int, xMin, xMax float64) ([]float64, [][]float64) {
	xs := make([]float64, n)
	pts := make([][]float64, n)
	dx := (xMax - xMin) / float64(n-1)
	for i := 0; i < n; i++ {
		x := xMin + float64(i)*dx
		xs[i] = x
		pts[i] = []float64{x}
	}
	return xs, pts
}

func discreteMeanAndVariance(xs, rho []float64) (float64, float64) {
	mean := 0.0
	for i, x := range xs {
		mean += x * rho[i]
	}
	variance := 0.0
	for i, x := range xs {
		d := x - mean
		variance += d * d * rho[i]
	}
	return mean, variance
}

func TestJKOWassersteinOrnsteinUhlenbeckFokkerPlanck(t *testing.T) {
	const (
		n     = 41
		diffD = 0.25
		tau   = 0.10
		steps = 70
		eps   = 0.025
	)
	xs, pts := build1DGrid(n, -2.0, 2.0)

	pot := make([]float64, n)
	rho0 := make([]float64, n)
	for i, x := range xs {
		// V(x) = 0.5 * (x - 0.4)^2
		pot[i] = 0.5 * (x - 0.4) * (x - 0.4)
		// Shifted off-center Gaussian centered at x = -0.9
		rho0[i] = math.Exp(-0.5 * math.Pow((x+0.9)/0.30, 2))
	}

	res, err := SolveJKOWassersteinFlow(JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Potential:      pot,
		DiffusionD:     diffD,
		Tau:            tau,
		NumSteps:       steps,
		Epsilon:        eps,
	})
	if err != nil {
		t.Fatalf("SolveJKOWassersteinFlow OU failed: %v", err)
	}
	if len(res.Snapshots) != steps+1 || len(res.FreeEnergyTrace) != steps+1 || len(res.StepW2Squared) != steps {
		t.Fatalf("unexpected trace lengths: snapshots=%d freeEnergy=%d stepW2=%d",
			len(res.Snapshots), len(res.FreeEnergyTrace), len(res.StepW2Squared))
	}
	if res.MassConservationMaxErr >= 1e-12 {
		t.Fatalf("expected strict mass conservation < 1e-12, got %e", res.MassConservationMaxErr)
	}
	if !res.FreeEnergyMonotone {
		t.Fatalf("expected monotone free-energy dissipation across all %d JKO steps", steps)
	}
	for k := 0; k < steps; k++ {
		if res.FreeEnergyTrace[k+1] > res.FreeEnergyTrace[k]+1e-10 {
			t.Fatalf("free energy increased at step %d: %v -> %v", k, res.FreeEnergyTrace[k], res.FreeEnergyTrace[k+1])
		}
		// Variational JKO energy-dissipation inequality: F(rho_{k+1}) + W_{2,eps}^2/(2*tau) <= F(rho_k)
		if res.FreeEnergyTrace[k+1]+res.StepW2Squared[k]/(2.0*tau) > res.FreeEnergyTrace[k]+1e-9 {
			t.Fatalf("variational dissipation violated at step %d", k)
		}
	}
	if res.StationaryGibbsL1Error >= 0.03 {
		t.Fatalf("expected StationaryGibbsL1Error < 0.03 (target < 0.02), got %.6f", res.StationaryGibbsL1Error)
	}
	if res.StationaryGibbsL1Error >= 0.015 {
		t.Logf("note: StationaryGibbsL1Error = %.6f", res.StationaryGibbsL1Error)
	}

	mean0, _ := discreteMeanAndVariance(xs, res.Snapshots[0])
	meanFinal, varFinal := discreteMeanAndVariance(xs, res.FinalDensity)
	if math.Abs(mean0-(-0.9)) > 0.05 || math.Abs(meanFinal-0.385) > 0.04 {
		t.Fatalf("unexpected OU mean evolution: mean0=%.4f -> meanFinal=%.4f", mean0, meanFinal)
	}
	if varFinal < 0.18 || varFinal > 0.28 {
		t.Fatalf("unexpected OU equilibrium variance %.4f (analytical truncated ~0.23-0.25)", varFinal)
	}
}

func TestJKOWassersteinDoubleWellBarrierCrossing(t *testing.T) {
	const (
		n     = 41
		diffD = 0.20
		tau   = 0.50
		steps = 110
		eps   = 0.03
	)
	xs, pts := build1DGrid(n, -2.0, 2.0)

	pot := make([]float64, n)
	rho0 := make([]float64, n)
	for i, x := range xs {
		// Non-convex double-well V(x) = 0.5 * (x^2 - 1)^2 with barrier at x = 0 and wells at x = +/-1
		pot[i] = 0.5 * (x*x - 1.0) * (x*x - 1.0)
		// Unimodal initialization concentrated purely in the left well around x = -1.05
		rho0[i] = math.Exp(-0.5 * math.Pow((x+1.05)/0.22, 2))
	}

	res, err := SolveJKOWassersteinFlow(JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Potential:      pot,
		DiffusionD:     diffD,
		Tau:            tau,
		NumSteps:       steps,
		Epsilon:        eps,
	})
	if err != nil {
		t.Fatalf("SolveJKOWassersteinFlow Double-Well failed: %v", err)
	}
	if res.MassConservationMaxErr >= 1e-12 {
		t.Fatalf("expected mass conservation < 1e-12, got %e", res.MassConservationMaxErr)
	}
	if !res.FreeEnergyMonotone {
		t.Fatalf("expected monotone free-energy dissipation during double-well barrier crossing")
	}

	rightMassInit := 0.0
	rightMassFinal := 0.0
	for i, x := range xs {
		if x > 0 {
			rightMassInit += res.Snapshots[0][i]
			rightMassFinal += res.FinalDensity[i]
		}
	}
	if rightMassInit > 0.005 {
		t.Fatalf("expected initial density localized in left well, got rightMassInit=%.5f", rightMassInit)
	}
	if math.Abs(rightMassFinal-0.5) > 0.04 {
		t.Fatalf("expected symmetric bimodal barrier crossing with right-well mass ~0.50, got %.4f", rightMassFinal)
	}

	// Verify bimodal peaks near x = -1 (idx 10) and x = +1 (idx 30) strictly exceed barrier at x = 0 (idx 20).
	leftWell := res.FinalDensity[10]
	barrier := res.FinalDensity[20]
	rightWell := res.FinalDensity[30]
	if !(leftWell > 3.0*barrier && rightWell > 3.0*barrier) {
		t.Fatalf("expected clear bimodal peaks above x=0 barrier: rho(-1)=%.5f, rho(0)=%.5f, rho(+1)=%.5f",
			leftWell, barrier, rightWell)
	}
	if res.StationaryGibbsL1Error >= 0.04 {
		t.Fatalf("expected convergence to symmetric bimodal Gibbs equilibrium (<0.04 L1), got %.5f", res.StationaryGibbsL1Error)
	}
}

func TestJKOWassersteinMcKeanVlasovQuadraticAttraction(t *testing.T) {
	const (
		n     = 41
		diffD = 0.25
		kappa = 1.50
		tau   = 0.10
		steps = 60
		eps   = 0.025
	)
	xs, pts := build1DGrid(n, -2.0, 2.0)

	pot := make([]float64, n)
	rho0 := make([]float64, n)
	interW := make([][]float64, n)
	for i, x := range xs {
		pot[i] = 0.5 * x * x
		rho0[i] = math.Exp(-0.5 * math.Pow((x-0.35)/0.65, 2))
		interW[i] = make([]float64, n)
		for j, y := range xs {
			d := x - y
			interW[i][j] = 0.5 * kappa * d * d
		}
	}

	freeRes, err := SolveJKOWassersteinFlow(JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Potential:      pot,
		DiffusionD:     diffD,
		Tau:            tau,
		NumSteps:       steps,
		Epsilon:        eps,
	})
	if err != nil {
		t.Fatalf("free Fokker-Planck solve failed: %v", err)
	}

	mvRes, err := SolveJKOWassersteinFlow(JKOFlowRequest{
		Points:            pts,
		InitialDensity:    rho0,
		Potential:         pot,
		DiffusionD:        diffD,
		InteractionKernel: interW,
		Tau:               tau,
		NumSteps:          steps,
		Epsilon:           eps,
	})
	if err != nil {
		t.Fatalf("McKean-Vlasov solve failed: %v", err)
	}

	if mvRes.MassConservationMaxErr >= 1e-12 || !mvRes.FreeEnergyMonotone {
		t.Fatalf("McKean-Vlasov invariants failed: massErr=%e monotone=%v",
			mvRes.MassConservationMaxErr, mvRes.FreeEnergyMonotone)
	}
	if mvRes.StationaryGibbsL1Error >= 0.02 {
		t.Fatalf("expected McKean-Vlasov self-consistent Gibbs L1 error < 0.02, got %.5f", mvRes.StationaryGibbsL1Error)
	}

	_, varNoInter := discreteMeanAndVariance(xs, freeRes.FinalDensity)
	_, varWithInter := discreteMeanAndVariance(xs, mvRes.FinalDensity)

	// Analytical continuum variance contracts from D / 1 = 0.25 to D / (1 + kappa) = 0.25 / 2.5 = 0.10.
	if !(varWithInter < 0.5*varNoInter) {
		t.Fatalf("expected strong McKean-Vlasov variance contraction: var(W=0)=%.4f vs var(kappa=1.5)=%.4f",
			varNoInter, varWithInter)
	}
	if math.Abs(varWithInter-0.10) > 0.015 {
		t.Fatalf("expected McKean-Vlasov stationary variance ~0.10 (= D/(1+kappa)), got %.4f", varWithInter)
	}
}

func TestJKOWasserstein2DGridAndValidation(t *testing.T) {
	// 5x5 2D grid on [-1, 1]^2 relaxing under isotropic quadratic confinement V(x,y) = 0.5*(x^2 + y^2).
	var pts [][]float64
	var pot []float64
	var rho0 []float64
	for ix := 0; ix < 5; ix++ {
		x := -1.0 + 0.5*float64(ix)
		for iy := 0; iy < 5; iy++ {
			y := -1.0 + 0.5*float64(iy)
			pts = append(pts, []float64{x, y})
			pot = append(pot, 0.5*(x*x+y*y))
			rho0 = append(rho0, math.Exp(-2.0*((x-0.5)*(x-0.5)+(y+0.5)*(y+0.5))))
		}
	}
	res, err := SolveJKOWassersteinFlow(JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Potential:      pot,
		DiffusionD:     0.3,
		Tau:            0.20,
		NumSteps:       35,
		Epsilon:        0.25, // Matches coarse 2D lattice spacing h^2 = 0.5^2 = 0.25
	})
	if err != nil {
		t.Fatalf("2D JKO flow failed: %v", err)
	}
	if !res.FreeEnergyMonotone || res.MassConservationMaxErr >= 1e-12 || res.StationaryGibbsL1Error >= 0.02 {
		t.Fatalf("2D JKO checks failed: monotone=%v massErr=%e gibbsErr=%.5f",
			res.FreeEnergyMonotone, res.MassConservationMaxErr, res.StationaryGibbsL1Error)
	}

	if _, err := SolveJKOWassersteinFlow(JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Tau:            -0.1,
		NumSteps:       5,
		Epsilon:        0.05,
	}); err == nil {
		t.Fatalf("expected error for negative Tau")
	}

	// Concurrent race-safety verification across independent JKO solves sharing read-only Points/Potential.
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			r, gErr := SolveJKOWassersteinFlow(JKOFlowRequest{
				Points:         pts,
				InitialDensity: rho0,
				Potential:      pot,
				DiffusionD:     0.25 + 0.05*float64(id),
				Tau:            0.20,
				NumSteps:       8,
				Epsilon:        0.25,
			})
			if gErr != nil {
				errCh <- gErr
				return
			}
			if !r.FreeEnergyMonotone || r.MassConservationMaxErr >= 1e-12 {
				t.Errorf("goroutine %d JKO invariants violated", id)
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for cErr := range errCh {
		t.Fatalf("concurrent JKO failed: %v", cErr)
	}
}

func BenchmarkJKOWassersteinGradientFlow(b *testing.B) {
	xs, pts := build1DGrid(41, -2.0, 2.0)
	pot := make([]float64, 41)
	rho0 := make([]float64, 41)
	for i, x := range xs {
		pot[i] = 0.5 * (x - 0.4) * (x - 0.4)
		rho0[i] = math.Exp(-0.5 * math.Pow((x+0.9)/0.30, 2))
	}
	req := JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Potential:      pot,
		DiffusionD:     0.25,
		Tau:            0.10,
		NumSteps:       25,
		Epsilon:        0.025,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveJKOWassersteinFlow(req)
		if err != nil || !res.FreeEnergyMonotone {
			b.Fatalf("benchmark JKO failed: err=%v monotone=%v", err, res.FreeEnergyMonotone)
		}
	}
}
