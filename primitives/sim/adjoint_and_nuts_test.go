package sim

import (
	"context"
	"math"
	"testing"
)

func TestCheckpointedPontryaginAdjointLotkaVolterraAndMemoryBound(t *testing.T) {
	// Lotka-Volterra predator-prey system:
	// dx0/dt = theta[0]*x0 - theta[1]*x0*x1
	// dx1/dt = theta[2]*x0*x1 - theta[3]*x1
	rhs := func(_ float64, x, th []float64) ([]float64, error) {
		return []float64{
			th[0]*x[0] - th[1]*x[0]*x[1],
			th[2]*x[0]*x[1] - th[3]*x[1],
		}, nil
	}
	jacX := func(_ float64, x, th []float64) ([][]float64, error) {
		return [][]float64{
			{th[0] - th[1]*x[1], -th[1] * x[0]},
			{th[2] * x[1], th[2]*x[0] - th[3]},
		}, nil
	}
	jacTheta := func(_ float64, x, _ []float64) ([][]float64, error) {
		return [][]float64{
			{x[0], -x[0] * x[1], 0, 0},
			{0, 0, x[0] * x[1], -x[1]},
		}, nil
	}
	termLoss := func(xf []float64) (float64, []float64, error) {
		t0, t1 := 1.4, 0.9
		d0 := xf[0] - t0
		d1 := xf[1] - t1
		return 0.5 * (2.0*d0*d0 + 1.5*d1*d1), []float64{2.0 * d0, 1.5 * d1}, nil
	}

	x0 := []float64{1.8, 1.1}
	theta := []float64{1.1, 0.4, 0.3, 0.8}
	obs := []ODEObservation{
		{StepIndex: 100, Observed: []float64{2.1, 1.3}, Weights: []float64{1.0, 0.8}},
		{StepIndex: 250, Observed: []float64{1.2, 1.7}, Weights: []float64{1.2, 1.0}},
	}

	cfg := ODEAdjointConfig{
		T0:            0.0,
		T1:            4.0,
		Steps:         400,
		InitialState:  x0,
		Theta:         theta,
		Observations:  obs,
		RHS:           rhs,
		JacobianX:     jacX,
		JacobianTheta: jacTheta,
		TerminalLoss:  termLoss,
	}

	res, err := SolveODEAdjointSensitivity(context.Background(), cfg)
	if err != nil {
		t.Fatalf("SolveODEAdjointSensitivity failed: %v", err)
	}
	// sqrt(400) == 20 => exactly 20 checkpoints stored and max segment buffer == 20!
	if res.CheckpointsStored != 20 || res.MaxSegmentBuffer != 20 {
		t.Fatalf("expected O(sqrt(N))=20 checkpoints/buffer, got checkpoints=%d buffer=%d", res.CheckpointsStored, res.MaxSegmentBuffer)
	}

	// Verify GradTheta against 4th-order Richardson finite differences of forward loss
	const h = 1e-4
	evalLossAt := func(xInit, th []float64) float64 {
		c := cfg
		c.InitialState = xInit
		c.Theta = th
		r, rErr := SolveODEAdjointSensitivity(context.Background(), c)
		if rErr != nil {
			t.Fatalf("perturbed SolveODEAdjointSensitivity failed: %v", rErr)
		}
		return r.Loss
	}

	for j := range theta {
		pert := func(delta float64) float64 {
			th := append([]float64(nil), theta...)
			th[j] += delta
			return evalLossAt(x0, th)
		}
		fd := (-pert(2*h) + 8*pert(h) - 8*pert(-h) + pert(-2*h)) / (12 * h)
		if math.Abs(res.GradTheta[j]-fd) > 1e-9 {
			t.Fatalf("GradTheta[%d] = %.14g, Richardson FD = %.14g", j, res.GradTheta[j], fd)
		}
	}

	// Verify InitialCostate lambda(T0) == dL/dx0
	for i := range x0 {
		pertX := func(delta float64) float64 {
			xi := append([]float64(nil), x0...)
			xi[i] += delta
			return evalLossAt(xi, theta)
		}
		fd := (-pertX(2*h) + 8*pertX(h) - 8*pertX(-h) + pertX(-2*h)) / (12 * h)
		if math.Abs(res.InitialCostate[i]-fd) > 1e-9 {
			t.Fatalf("InitialCostate[%d] = %.14g, Richardson FD = %.14g", i, res.InitialCostate[i], fd)
		}
	}

	// Verify automatic finite-difference Jacobian fallback matches analytical Jacobians closely
	cfgAuto := cfg
	cfgAuto.JacobianX = nil
	cfgAuto.JacobianTheta = nil
	resAuto, err := SolveODEAdjointSensitivity(context.Background(), cfgAuto)
	if err != nil {
		t.Fatalf("auto-Jacobian SolveODEAdjointSensitivity failed: %v", err)
	}
	for j := range theta {
		if math.Abs(resAuto.GradTheta[j]-res.GradTheta[j]) > 1e-7 {
			t.Fatalf("auto-Jacobian GradTheta[%d]=%.12g vs analytical=%.12g", j, resAuto.GradTheta[j], res.GradTheta[j])
		}
	}
}

func TestSampleNUTSAnisotropicCorrelatedGaussianAndDeterminism(t *testing.T) {
	// Target: 3D correlated anisotropic Gaussian with exact mean mu = [1.5, -2.0, 0.75]
	// and covariance Sigma = [[0.04, 0.09, 0.0], [0.09, 2.25, -0.25], [0.0, -0.25, 0.36]]
	// Marginal SDs: [0.20, 1.50, 0.60] (factor 7.5x anisotropy across coordinates!)
	mu := []float64{1.5, -2.0, 0.75}
	Sigma := [][]float64{
		{0.04, 0.09, 0.0},
		{0.09, 2.25, -0.25},
		{0.0, -0.25, 0.36},
	}
	prec, _, ok := invertMatrixGaussian(Sigma)
	if !ok {
		t.Fatal("failed to invert test covariance")
	}
	wantSD := []float64{math.Sqrt(Sigma[0][0]), math.Sqrt(Sigma[1][1]), math.Sqrt(Sigma[2][2])}

	logProbGrad := func(th []float64) (float64, []float64, error) {
		diff := []float64{th[0] - mu[0], th[1] - mu[1], th[2] - mu[2]}
		grad := make([]float64, 3)
		quad := 0.0
		for i := 0; i < 3; i++ {
			rowDot := 0.0
			for j := 0; j < 3; j++ {
				rowDot += prec[i][j] * diff[j]
			}
			grad[i] = -rowDot
			quad += diff[i] * rowDot
		}
		return -0.5 * quad, grad, nil
	}

	nutsCfg := NUTSConfig{
		InitialTheta:    []float64{0.0, 0.0, 0.0},
		NumWarmup:       350,
		NumSamples:      450,
		NumChains:       4,
		TargetAccept:    0.80,
		AdaptMassMatrix: true,
		Seed:            20261114,
		LogProbGrad:     logProbGrad,
	}

	res1, err := SampleNUTS(context.Background(), nutsCfg)
	if err != nil {
		t.Fatalf("SampleNUTS failed: %v", err)
	}
	res2, err := SampleNUTS(context.Background(), nutsCfg)
	if err != nil {
		t.Fatalf("SampleNUTS repeat failed: %v", err)
	}

	// Bit-for-bit determinism across multi-chain concurrent execution
	for i := 0; i < 3; i++ {
		if res1.PosteriorMean[i] != res2.PosteriorMean[i] || res1.SplitRHat[i] != res2.SplitRHat[i] {
			t.Fatalf("SampleNUTS non-deterministic at dim %d", i)
		}
	}

	if !res1.ConvergedSplitRHat {
		t.Fatalf("expected ConvergedSplitRHat=true, got SplitRHat=%v", res1.SplitRHat)
	}
	if res1.DivergentTransitions != 0 {
		t.Fatalf("expected 0 divergent transitions on smooth Gaussian, got %d", res1.DivergentTransitions)
	}
	// Verify diagonal mass adaptation learned the ~56x variance ratio between dim 1 and dim 0
	if res1.InvMassDiag[1] <= 10.0*res1.InvMassDiag[0] {
		t.Fatalf("expected adapted InvMassDiag[1] >> InvMassDiag[0], got %v", res1.InvMassDiag)
	}

	for i := 0; i < 3; i++ {
		if res1.SplitRHat[i] >= 1.04 {
			t.Fatalf("dim %d SplitRHat = %.4f >= 1.04", i, res1.SplitRHat[i])
		}
		if res1.EffectiveSampleSize[i] < 250 {
			t.Fatalf("dim %d ESS = %.1f < 250", i, res1.EffectiveSampleSize[i])
		}
		if math.Abs(res1.PosteriorMean[i]-mu[i]) > 0.15*wantSD[i] {
			t.Fatalf("dim %d PosteriorMean = %.4f, want %.4f (tol %.4f)", i, res1.PosteriorMean[i], mu[i], 0.15*wantSD[i])
		}
		if math.Abs(res1.PosteriorSD[i]-wantSD[i]) > 0.18*wantSD[i] {
			t.Fatalf("dim %d PosteriorSD = %.4f, want %.4f", i, res1.PosteriorSD[i], wantSD[i])
		}
	}

	// Also verify SampleHMC on Bayesian logistic regression posterior
	xObs := []float64{-2.0, -1.2, -0.5, 0.3, 1.1, 1.9, 2.5}
	yObs := []float64{0, 0, 0, 1, 1, 1, 1}
	logisticLP := func(th []float64) (float64, []float64, error) {
		b0, b1 := th[0], th[1]
		// Prior N(0, 4) => -0.5*(b^2 / 4)
		lp := -0.125 * (b0*b0 + b1*b1)
		g0 := -0.25 * b0
		g1 := -0.25 * b1
		for k, x := range xObs {
			eta := b0 + b1*x
			var logOnePlusExp, sig float64
			if eta >= 0 {
				e := math.Exp(-eta)
				logOnePlusExp = eta + math.Log1p(e)
				sig = 1.0 / (1.0 + e)
			} else {
				e := math.Exp(eta)
				logOnePlusExp = math.Log1p(e)
				sig = e / (1.0 + e)
			}
			lp += yObs[k]*eta - logOnePlusExp
			diff := yObs[k] - sig
			g0 += diff
			g1 += diff * x
		}
		return lp, []float64{g0, g1}, nil
	}

	hmcRes, err := SampleHMC(context.Background(), HMCConfig{
		InitialTheta:     []float64{0.0, 0.5},
		NumWarmup:        200,
		NumSamples:       300,
		NumChains:        3,
		NumLeapfrogSteps: 12,
		TargetAccept:     0.75,
		Seed:             777,
		LogProbGrad:      logisticLP,
	})
	if err != nil {
		t.Fatalf("SampleHMC failed: %v", err)
	}
	if !hmcRes.ConvergedSplitRHat || hmcRes.PosteriorMean[1] <= 0.8 {
		t.Fatalf("unexpected HMC logistic result: SplitRHat=%v, mean=%v", hmcRes.SplitRHat, hmcRes.PosteriorMean)
	}
}

func BenchmarkPontryaginODEAdjointLotkaVolterra(b *testing.B) {
	rhs := func(_ float64, x, th []float64) ([]float64, error) {
		return []float64{th[0]*x[0] - th[1]*x[0]*x[1], th[2]*x[0]*x[1] - th[3]*x[1]}, nil
	}
	jacX := func(_ float64, x, th []float64) ([][]float64, error) {
		return [][]float64{{th[0] - th[1]*x[1], -th[1] * x[0]}, {th[2] * x[1], th[2]*x[0] - th[3]}}, nil
	}
	jacTheta := func(_ float64, x, _ []float64) ([][]float64, error) {
		return [][]float64{{x[0], -x[0] * x[1], 0, 0}, {0, 0, x[0] * x[1], -x[1]}}, nil
	}
	termLoss := func(xf []float64) (float64, []float64, error) {
		return 0.5 * (xf[0]*xf[0] + xf[1]*xf[1]), []float64{xf[0], xf[1]}, nil
	}
	cfg := ODEAdjointConfig{
		T0: 0, T1: 2.0, Steps: 100,
		InitialState: []float64{1.5, 1.0}, Theta: []float64{1.1, 0.4, 0.3, 0.8},
		RHS: rhs, JacobianX: jacX, JacobianTheta: jacTheta, TerminalLoss: termLoss,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveODEAdjointSensitivity(ctx, cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSampleNUTS2DPosterior(b *testing.B) {
	lp := func(th []float64) (float64, []float64, error) {
		d0 := th[0] - 1.0
		d1 := th[1] + 0.5
		return -0.5 * (d0*d0 + 2.0*d1*d1), []float64{-d0, -2.0 * d1}, nil
	}
	cfg := NUTSConfig{
		InitialTheta:    []float64{0, 0},
		NumWarmup:       60,
		NumSamples:      80,
		NumChains:       2,
		AdaptMassMatrix: false,
		Seed:            42,
		LogProbGrad:     lp,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SampleNUTS(ctx, cfg); err != nil {
			b.Fatal(err)
		}
	}
}
