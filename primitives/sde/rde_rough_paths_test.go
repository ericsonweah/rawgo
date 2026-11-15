package sde

import (
	"math"
	"testing"
)

func TestSolveRDEDavieAndLogODEConsistencyDriftAndStep3(t *testing.T) {
	// 1. Exact Stratonovich Geometric Invariance Test:
	// dY_t = alpha Y_t dt + sigma_1 Y_t dX^1_t + sigma_2 Y_t dX^2_t (commuting scalar-diagonal fields)
	// Exact geometric rough-path solution: Y_T = Y_0 * exp(alpha*T + sigma_1*(X^1_T - X^1_0) + sigma_2*(X^2_T - X^2_0)).
	const alpha, sig1, sig2, horizon = 0.15, 0.40, -0.35, 1.2
	rng := NewBoxMullerPRNG(424242)
	const nFine = 128
	driver2D := make([][]float64, nFine+1)
	driver2D[0] = []float64{0.1, -0.2}
	for k := 1; k <= nFine; k++ {
		driver2D[k] = []float64{
			driver2D[k-1][0] + 0.06*rng.NextNormal(),
			driver2D[k-1][1] + 0.07*rng.NextNormal(),
		}
	}
	dx1 := driver2D[nFine][0] - driver2D[0][0]
	dx2 := driver2D[nFine][1] - driver2D[0][1]
	y0Geom := []float64{2.5}
	exactGeom := y0Geom[0] * math.Exp(alpha*horizon+sig1*dx1+sig2*dx2)

	driftG := func(y []float64) []float64 { return []float64{alpha * y[0]} }
	diffG1 := func(y []float64) []float64 { return []float64{sig1 * y[0]} }
	diffG2 := func(y []float64) []float64 { return []float64{sig2 * y[0]} }

	resLogGeom, err := SolveRDELogODE(RDEConfig{
		Y0:           y0Geom,
		Drift:        driftG,
		Diffusions:   []RDEVectorField{diffG1, diffG2},
		HorizonT:     horizon,
		DriverPath:   driver2D,
		SubIntervals: 16,
		LogODEDepth:  3,
		RK4Substeps:  24,
	})
	if err != nil {
		t.Fatalf("SolveRDELogODE geometric: %v", err)
	}
	if math.Abs(resLogGeom.TerminalState[0]-exactGeom) > 1e-10 {
		t.Fatalf("Log-ODE commuting geometric exactness err=%.3e (got %.12f want %.12f)",
			math.Abs(resLogGeom.TerminalState[0]-exactGeom), resLogGeom.TerminalState[0], exactGeom)
	}

	resDavie2Geom, err := SolveRDEDavie(RDEConfig{
		Y0:           y0Geom,
		Drift:        driftG,
		Diffusions:   []RDEVectorField{diffG1, diffG2},
		HorizonT:     horizon,
		DriverPath:   driver2D,
		SubIntervals: 64,
		DavieOrder:   2,
	})
	if err != nil {
		t.Fatalf("SolveRDEDavie step-2 geometric: %v", err)
	}
	resDavie3Geom, err := SolveRDEDavie(RDEConfig{
		Y0:           y0Geom,
		Drift:        driftG,
		Diffusions:   []RDEVectorField{diffG1, diffG2},
		HorizonT:     horizon,
		DriverPath:   driver2D,
		SubIntervals: 64,
		DavieOrder:   3,
	})
	if err != nil {
		t.Fatalf("SolveRDEDavie step-3 geometric: %v", err)
	}
	errD2G := math.Abs(resDavie2Geom.TerminalState[0] - exactGeom)
	errD3G := math.Abs(resDavie3Geom.TerminalState[0] - exactGeom)
	if errD3G > 3e-4 || errD3G >= 0.25*errD2G {
		t.Fatalf("Davie step-3 geometric err=%.3e vs step-2 err=%.3e", errD3G, errD2G)
	}

	// 2. Non-commuting nonlinear SO(3)-like + cubic drift RDE: verify Depth-3 Log-ODE & Step-3 Davie outperform Step-2!
	vDrift := func(y []float64) []float64 {
		return []float64{-0.1 * y[0], -0.1 * y[1], -0.1 * y[2]}
	}
	vRotX := func(y []float64) []float64 {
		return []float64{0.0, -y[2], y[1]}
	}
	vRotY := func(y []float64) []float64 {
		return []float64{y[2], 0.0, -y[0]}
	}
	y0Rot := []float64{1.0, 0.2, -0.4}

	// Reference ultra-fine Log-ODE solution over all 128 fine segments
	refRot, err := SolveRDELogODE(RDEConfig{
		Y0:           y0Rot,
		Drift:        vDrift,
		Diffusions:   []RDEVectorField{vRotX, vRotY},
		HorizonT:     1.0,
		DriverPath:   driver2D,
		SubIntervals: nFine,
		LogODEDepth:  3,
		RK4Substeps:  12,
	})
	if err != nil {
		t.Fatalf("reference SolveRDELogODE: %v", err)
	}

	coarseLog2, _ := SolveRDELogODE(RDEConfig{
		Y0:           y0Rot,
		Drift:        vDrift,
		Diffusions:   []RDEVectorField{vRotX, vRotY},
		HorizonT:     1.0,
		DriverPath:   driver2D,
		SubIntervals: 8,
		LogODEDepth:  2,
	})
	coarseLog3, _ := SolveRDELogODE(RDEConfig{
		Y0:           y0Rot,
		Drift:        vDrift,
		Diffusions:   []RDEVectorField{vRotX, vRotY},
		HorizonT:     1.0,
		DriverPath:   driver2D,
		SubIntervals: 8,
		LogODEDepth:  3,
	})
	coarseDav2, _ := SolveRDEDavie(RDEConfig{
		Y0:           y0Rot,
		Drift:        vDrift,
		Diffusions:   []RDEVectorField{vRotX, vRotY},
		HorizonT:     1.0,
		DriverPath:   driver2D,
		SubIntervals: 64,
		DavieOrder:   2,
	})
	coarseDav3, _ := SolveRDEDavie(RDEConfig{
		Y0:           y0Rot,
		Drift:        vDrift,
		Diffusions:   []RDEVectorField{vRotX, vRotY},
		HorizonT:     1.0,
		DriverPath:   driver2D,
		SubIntervals: 64,
		DavieOrder:   3,
	})

	l2Dist := func(a, b []float64) float64 {
		var s float64
		for i := range a {
			d := a[i] - b[i]
			s += d * d
		}
		return math.Sqrt(s)
	}
	errLog2 := l2Dist(coarseLog2.TerminalState, refRot.TerminalState)
	errLog3 := l2Dist(coarseLog3.TerminalState, refRot.TerminalState)
	errDav2 := l2Dist(coarseDav2.TerminalState, refRot.TerminalState)
	errDav3 := l2Dist(coarseDav3.TerminalState, refRot.TerminalState)

	if errLog3 >= errLog2 || errLog3 > 2e-3 {
		t.Fatalf("expected Depth-3 Log-ODE (%.3e) < Depth-2 Log-ODE (%.3e)", errLog3, errLog2)
	}
	if errDav3 >= errDav2 || errDav3 > 2e-3 {
		t.Fatalf("expected Step-3 Davie (%.3e) < Step-2 Davie (%.3e)", errDav3, errDav2)
	}
}

func TestVerifyPureLevyAreaRDEConvergence(t *testing.T) {
	rep, err := VerifyPureLevyAreaRDEConvergence()
	if err != nil {
		t.Fatalf("VerifyPureLevyAreaRDEConvergence: %v", err)
	}
	if !rep.Certified {
		t.Fatalf("VerifyPureLevyAreaRDEConvergence failed certification: %+v", rep)
	}
	if math.Abs(rep.HeisenbergNaiveEulerErr-math.Pi) > 1e-14 {
		t.Fatalf("expected naive Euler error == pi, got %.15f", rep.HeisenbergNaiveEulerErr)
	}
	if rep.HeisenbergPureAreaDavieErr >= 1e-12 || rep.HeisenbergPureAreaLogODEErr >= 1e-12 {
		t.Fatalf("pure-area Heisenberg errors exceeded 1e-12: davie=%.3e logODE=%.3e",
			rep.HeisenbergPureAreaDavieErr, rep.HeisenbergPureAreaLogODEErr)
	}
	if rep.HeisenbergOscDavieErr >= 1e-4 || rep.HeisenbergOscLogODEErr >= 1e-4 {
		t.Fatalf("oscillating Heisenberg errors exceeded 1e-4: davie=%.3e logODE=%.3e",
			rep.HeisenbergOscDavieErr, rep.HeisenbergOscLogODEErr)
	}
	if rep.NonlinearPureAreaLogODEErr >= 1e-12 {
		t.Fatalf("nonlinear pure-area Log-ODE error exceeded 1e-12: %.3e", rep.NonlinearPureAreaLogODEErr)
	}
	if !rep.NonlinearOscConverging || rep.NonlinearPureAreaDavieErr > 3e-3 {
		t.Fatalf("nonlinear pure-area/oscillating convergence failed: %+v", rep)
	}
}

func TestSimulateFractionalBrownianMotionVariogramAcrossHurstRegimes(t *testing.T) {
	regimes := []struct {
		hurst float64
		seed  uint64
	}{
		{hurst: 0.15, seed: 202601}, // rough anti-persistent volatility regime
		{hurst: 0.50, seed: 202602}, // standard Markovian Wiener regime
		{hurst: 0.80, seed: 202603}, // persistent long-memory regime
	}

	for _, tc := range regimes {
		res, err := SimulateFractionalBrownianMotion(tc.hurst, 1.0, 64, 6000, tc.seed)
		if err != nil {
			t.Fatalf("SimulateFractionalBrownianMotion(H=%.2f): %v", tc.hurst, err)
		}
		relStepErr := math.Abs(res.StepVariogramEmpirical-res.StepVariogramExact) / res.StepVariogramExact
		relLag2Err := math.Abs(res.Lag2VariogramEmpirical-res.Lag2VariogramExact) / res.Lag2VariogramExact
		relTermErr := math.Abs(res.TerminalVarianceEmpirical-res.TerminalVarianceExact) / res.TerminalVarianceExact

		if relStepErr > 0.04 || relLag2Err > 0.04 || relTermErr > 0.05 {
			t.Fatalf("H=%.2f variogram mismatch: stepRel=%.4f lag2Rel=%.4f termRel=%.4f",
				tc.hurst, relStepErr, relLag2Err, relTermErr)
		}
		if math.Abs(res.EmpiricalHurstExponent-tc.hurst) > 0.025 {
			t.Fatalf("H=%.2f empirical Hurst=%.4f outside tolerance", tc.hurst, res.EmpiricalHurstExponent)
		}

		// Verify theoretical adjacent-increment correlation rho_1 = 2^{2H - 1} - 1!
		var sumProd, sumSq float64
		for _, p := range res.Paths {
			for k := 0; k+1 < 64; k++ {
				inc0 := p[k+1] - p[k]
				inc1 := p[k+2] - p[k+1]
				sumProd += inc0 * inc1
				sumSq += inc0 * inc0
			}
		}
		empCorr := sumProd / sumSq
		wantCorr := math.Pow(2.0, 2.0*tc.hurst-1.0) - 1.0
		if math.Abs(empCorr-wantCorr) > 0.03 {
			t.Fatalf("H=%.2f adjacent increment correlation got=%.4f want=%.4f", tc.hurst, empCorr, wantCorr)
		}
	}
}

func TestPriceRoughBergomiCallVarianceReductionParityAndATMSkew(t *testing.T) {
	// 1. Verify ImpliedVolatilityCall exact round-trip inversion
	bsCheck, err := BlackScholesAnalytical(100.0, 105.0, 0.03, 0.24, 0.5)
	if err != nil {
		t.Fatalf("BlackScholesAnalytical: %v", err)
	}
	ivRec, err := ImpliedVolatilityCall(bsCheck.CallPrice, 100.0, 105.0, 0.03, 0.5)
	if err != nil || math.Abs(ivRec-0.24) > 1e-12 {
		t.Fatalf("ImpliedVolatilityCall round-trip got=%.15f want=0.24 err=%v", ivRec, err)
	}

	// 2. Compare short-dated ATM implied-volatility skew under Rough Bergomi (H = 0.15) vs Markovian Bergomi (H = 0.50)
	base := RoughBergomiParams{
		Spot:     100.0,
		Strike:   100.0,
		Rate:     0.02,
		Maturity: 0.04, // ~2 weeks short maturity
		V0:       0.04, // 20% initial volatility
		Eta:      1.90,
		Rho:      -0.80,
		Hurst:    0.15,
	}
	resRough, err := PriceRoughBergomiCall(base, 48, 3000, 20261115)
	if err != nil {
		t.Fatalf("PriceRoughBergomiCall(H=0.15): %v", err)
	}

	markov := base
	markov.Hurst = 0.50
	resMarkov, err := PriceRoughBergomiCall(markov, 48, 3000, 20261115)
	if err != nil {
		t.Fatalf("PriceRoughBergomiCall(H=0.50): %v", err)
	}

	// Exact Put-Call parity check (< 1e-12 thanks to unbiased pathwise control variate!)
	wantParity := base.Spot - base.Strike*math.Exp(-base.Rate*base.Maturity)
	if math.Abs((resRough.CallPrice-resRough.PutPrice)-wantParity) > 1e-11 {
		t.Fatalf("rough Put-Call parity violated: got %.14f want %.14f",
			resRough.CallPrice-resRough.PutPrice, wantParity)
	}
	if math.Abs((resMarkov.CallPrice-resMarkov.PutPrice)-wantParity) > 1e-11 {
		t.Fatalf("Markov Put-Call parity violated: got %.14f want %.14f",
			resMarkov.CallPrice-resMarkov.PutPrice, wantParity)
	}

	// Forward variance & conditional spot martingale conservation
	if math.Abs(resRough.ForwardVarianceMean-base.V0) > 2e-3 || math.Abs(resRough.MartingaleSpotMean-base.Spot) > 0.25 {
		t.Fatalf("rough forward variance / martingale drift: fwdVar=%.5f spotMean=%.4f",
			resRough.ForwardVarianceMean, resRough.MartingaleSpotMean)
	}
	if resRough.StandardError > 0.015 || resMarkov.StandardError > 0.015 {
		t.Fatalf("expected tight Romano-Touzi antithetic standard error < 0.015, got rough=%.5f markov=%.5f",
			resRough.StandardError, resMarkov.StandardError)
	}

	// Steep negative short-dated ATM skew under Rough Volatility (H = 0.15 vs H = 0.50)!
	if resRough.ATMSkew >= 0 || resMarkov.ATMSkew >= 0 {
		t.Fatalf("expected negative ATM skew for rho=-0.80, got rough=%.4f markov=%.4f",
			resRough.ATMSkew, resMarkov.ATMSkew)
	}
	if math.Abs(resRough.ATMSkew) < 2.2*math.Abs(resMarkov.ATMSkew) {
		t.Fatalf("expected rough volatility H=0.15 short-dated ATM skew (%.4f) > 2.2x steeper than H=0.50 (%.4f)",
			resRough.ATMSkew, resMarkov.ATMSkew)
	}

	// 3. Verify T^{H - 1/2} term-structure explosion of ATM skew at H = 0.14 (T = 0.03 vs T = 0.25)
	pShort := base
	pShort.Hurst = 0.14
	pShort.Maturity = 0.03
	resShort14, err := PriceRoughBergomiCall(pShort, 48, 2500, 77777)
	if err != nil {
		t.Fatalf("PriceRoughBergomiCall(H=0.14, T=0.03): %v", err)
	}

	pLong := pShort
	pLong.Maturity = 0.25
	resLong14, err := PriceRoughBergomiCall(pLong, 48, 2500, 77777)
	if err != nil {
		t.Fatalf("PriceRoughBergomiCall(H=0.14, T=0.25): %v", err)
	}
	if math.Abs(resShort14.ATMSkew) < 1.6*math.Abs(resLong14.ATMSkew) {
		t.Fatalf("expected H=0.14 ATM skew to steepen sharply at short maturity: T=0.03 (%.4f) vs T=0.25 (%.4f)",
			resShort14.ATMSkew, resLong14.ATMSkew)
	}
}

func BenchmarkRDELogODEAndRoughBergomi(b *testing.B) {
	heisV1 := func(y []float64) []float64 { return []float64{1.0, 0.0, -0.5 * y[1]} }
	heisV2 := func(y []float64) []float64 { return []float64{0.0, 1.0, 0.5 * y[0]} }
	rng := NewBoxMullerPRNG(12345)
	driver := make([][]float64, 65)
	driver[0] = []float64{0, 0}
	for k := 1; k <= 64; k++ {
		driver[k] = []float64{
			driver[k-1][0] + 0.08*rng.NextNormal(),
			driver[k-1][1] + 0.08*rng.NextNormal(),
		}
	}
	rdeCfg := RDEConfig{
		Y0:           []float64{0, 0, 0},
		Diffusions:   []RDEVectorField{heisV1, heisV2},
		DriverPath:   driver,
		SubIntervals: 16,
		LogODEDepth:  3,
		RK4Substeps:  4,
	}
	rbParams := RoughBergomiParams{
		Spot:     100.0,
		Strike:   100.0,
		Rate:     0.02,
		Maturity: 0.05,
		V0:       0.04,
		Eta:      1.80,
		Rho:      -0.80,
		Hurst:    0.14,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveRDELogODE(rdeCfg); err != nil {
			b.Fatal(err)
		}
		if _, err := PriceRoughBergomiCall(rbParams, 24, 256, 98765); err != nil {
			b.Fatal(err)
		}
	}
}
