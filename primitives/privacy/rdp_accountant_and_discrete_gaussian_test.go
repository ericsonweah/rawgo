package privacy

import (
	"math"
	"testing"
)

func TestPrivacyVersionV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}
}

func TestRDPAccountantCompositionAndTightConversionSavings(t *testing.T) {
	acc := NewRDPAccountant()
	orders := acc.Orders()
	if len(orders) != 12 || orders[0] != 1.25 || orders[len(orders)-1] != 256 {
		t.Fatalf("unexpected default RDP orders grid: %v", orders)
	}

	// 100 adaptive Gaussian steps with sigma=10.0, L2 sensitivity=1.0, target total delta=1e-5
	const (
		steps       = 100
		sigma       = 10.0
		sensitivity = 1.0
		targetDelta = 1e-5
	)
	for i := 0; i < steps; i++ {
		if err := acc.RecordGaussianMechanism(sigma, sensitivity); err != nil {
			t.Fatalf("RecordGaussianMechanism step %d: %v", i, err)
		}
	}
	epsRDP, optAlpha := acc.ConvertToApproxDP(targetDelta)

	// Naive linear (epsilon, delta) composition: each step uses delta_0 = targetDelta / steps = 1e-7
	perStepDelta := targetDelta / float64(steps)
	perStepEps := sensitivity * math.Sqrt(2.0*math.Log(1.25/perStepDelta)) / sigma
	naiveLinearEps := float64(steps) * perStepEps

	if epsRDP <= 0 || optAlpha <= 1 {
		t.Fatalf("invalid ConvertToApproxDP output: eps=%f alpha=%f", epsRDP, optAlpha)
	}
	if epsRDP >= naiveLinearEps/8.0 {
		t.Fatalf("expected dramatic RDP composition savings (>8x): rdpEps=%.4f vs naiveLinearEps=%.4f (optAlpha=%.2f)",
			epsRDP, naiveLinearEps, optAlpha)
	}

	// Verify BBG/CKS conversion is strictly tighter than classical Mironov eps(alpha) + ln(1/delta)/(alpha-1)
	curve := acc.RDPCurve()
	mironovAtOpt := curve[optAlpha] + math.Log(1.0/targetDelta)/(optAlpha-1.0)
	if epsRDP >= mironovAtOpt {
		t.Fatalf("expected BBG/CKS conversion (%.6f) to be strictly tighter than classical Mironov (%.6f)", epsRDP, mironovAtOpt)
	}

	// Subsampled Gaussian (DP-SGD: q=0.01, sigma=2.0, T=1000 steps, delta=1e-5)
	sgmAcc := NewRDPAccountant()
	if err := sgmAcc.RecordSubsampledGaussian(0.01, 2.0, 1000); err != nil {
		t.Fatalf("RecordSubsampledGaussian: %v", err)
	}
	sgmEps, sgmAlpha := sgmAcc.ConvertToApproxDP(1e-5)
	if sgmEps >= 1.5 || sgmAlpha < 8 {
		t.Fatalf("expected tight subsampled Gaussian epsilon < 1.5, got eps=%.4f at alpha=%.2f", sgmEps, sgmAlpha)
	}
}

func TestExactDiscreteLaplaceAndDiscreteGaussianDistributions(t *testing.T) {
	if _, err := SampleDiscreteLaplace(0, 1); err != ErrInvalidDiscreteScale {
		t.Fatalf("expected ErrInvalidDiscreteScale, got %v", err)
	}
	if _, err := SampleDiscreteGaussian(3, 0); err != ErrInvalidDiscreteScale {
		t.Fatalf("expected ErrInvalidDiscreteScale, got %v", err)
	}

	const numSamples = 8000

	// 1. Empirical PMF check for SampleDiscreteLaplace(scale = 5/2 = 2.5)
	lapCounts := make(map[int64]int)
	for i := 0; i < numSamples; i++ {
		z, err := SampleDiscreteLaplace(5, 2)
		if err != nil {
			t.Fatalf("SampleDiscreteLaplace: %v", err)
		}
		lapCounts[z]++
	}
	invT := 2.0 / 5.0
	normLap := (math.Exp(invT) - 1.0) / (math.Exp(invT) + 1.0)
	var lapTVD float64
	for z := int64(-25); z <= 25; z++ {
		empP := float64(lapCounts[z]) / float64(numSamples)
		trueP := normLap * math.Exp(-math.Abs(float64(z))*invT)
		lapTVD += 0.5 * math.Abs(empP-trueP)
	}
	if lapTVD > 0.05 {
		t.Fatalf("SampleDiscreteLaplace empirical TVD %.4f exceeded 0.05", lapTVD)
	}

	// 2. Empirical PMF check for SampleDiscreteGaussian(sigma = 5/2 = 2.5)
	gaussCounts := make(map[int64]int)
	var sum float64
	for i := 0; i < numSamples; i++ {
		x, err := SampleDiscreteGaussian(5, 2)
		if err != nil {
			t.Fatalf("SampleDiscreteGaussian: %v", err)
		}
		gaussCounts[x]++
		sum += float64(x)
	}
	sigma := 2.5
	var zNorm float64
	for k := -30; k <= 30; k++ {
		zNorm += math.Exp(-float64(k*k) / (2.0 * sigma * sigma))
	}
	var gaussTVD float64
	for k := int64(-20); k <= 20; k++ {
		empP := float64(gaussCounts[k]) / float64(numSamples)
		trueP := math.Exp(-float64(k*k)/(2.0*sigma*sigma)) / zNorm
		gaussTVD += 0.5 * math.Abs(empP-trueP)
	}
	if gaussTVD > 0.05 {
		t.Fatalf("SampleDiscreteGaussian empirical TVD %.4f exceeded 0.05", gaussTVD)
	}
	if mean := math.Abs(sum / float64(numSamples)); mean > 0.15 {
		t.Fatalf("SampleDiscreteGaussian sample mean %.4f too far from 0", mean)
	}
}

func TestReleaseDPInt64SumAndQuantileExponential(t *testing.T) {
	rdp := NewRDPAccountant()
	// 100 normal values = 10, plus 1 outlier = 999999 clamped to upperBound=20 => clamped sum = 1020
	vals := make([]int64, 101)
	for i := 0; i < 100; i++ {
		vals[i] = 10
	}
	vals[100] = 999999

	dpSum, err := ReleaseDPInt64Sum(vals, 0, 20, 8, 1, rdp)
	if err != nil {
		t.Fatalf("ReleaseDPInt64Sum: %v", err)
	}
	if dpSum < 940 || dpSum > 1100 {
		t.Fatalf("unexpected ReleaseDPInt64Sum=%d around clamped sum 1020", dpSum)
	}
	if rdp.Compositions() != 1 {
		t.Fatalf("expected RDPAccountant to record 1 composition, got %d", rdp.Compositions())
	}

	// Quantile exponential mechanism over wide integer bounds [-100000, 100000]
	dataset := make([]int64, 201)
	for i := 0; i <= 200; i++ {
		dataset[i] = int64(i)
	}
	median, err := ReleaseDPQuantileExponential(dataset, -100000, 100000, 0.5, 2.0)
	if err != nil {
		t.Fatalf("ReleaseDPQuantileExponential median: %v", err)
	}
	if median < 75 || median > 125 {
		t.Fatalf("expected DP median near 100, got %d", median)
	}

	p90, err := ReleaseDPQuantileExponential(dataset, -100000, 100000, 0.9, 2.0)
	if err != nil {
		t.Fatalf("ReleaseDPQuantileExponential p90: %v", err)
	}
	if p90 < 155 || p90 > 200 {
		t.Fatalf("expected DP p90 near 180, got %d", p90)
	}
}

func BenchmarkRDPAccountantSubsampledGaussian(b *testing.B) {
	for i := 0; i < b.N; i++ {
		acc := NewRDPAccountant()
		if err := acc.RecordSubsampledGaussian(0.01, 2.0, 500); err != nil {
			b.Fatal(err)
		}
		_, _ = acc.ConvertToApproxDP(1e-5)
	}
}

func BenchmarkSampleDiscreteLaplace(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := SampleDiscreteLaplace(10, 3); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSampleDiscreteGaussian(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := SampleDiscreteGaussian(10, 3); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReleaseDPQuantileExponential(b *testing.B) {
	data := make([]int64, 500)
	for i := range data {
		data[i] = int64(i * 10)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ReleaseDPQuantileExponential(data, 0, 100000, 0.5, 1.0); err != nil {
			b.Fatal(err)
		}
	}
}
