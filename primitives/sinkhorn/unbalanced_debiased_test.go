package sinkhorn

import (
	"math"
	"testing"
)

func TestUnbalancedSinkhornUnequalMassAndFenchelDuality(t *testing.T) {
	// Source has total mass 2.5, Target has total mass 1.2 (impossible for balanced OT!)
	source := []float64{1.2, 0.8, 0.5}
	target := []float64{0.3, 0.5, 0.4}
	cost := [][]float64{
		{0.0, 1.0, 4.0},
		{1.0, 0.0, 1.0},
		{4.0, 1.0, 0.0},
	}

	res, err := ComputeUnbalancedSinkhornOT(UnbalancedTransportRequest{
		SourceMeasure: source,
		TargetMeasure: target,
		CostMatrix:    cost,
		Epsilon:       0.08,
		TauSource:     1.5,
		TauTarget:     1.5,
		MaxIterations: 1000,
		Tolerance:     1e-12,
	})
	if err != nil {
		t.Fatalf("ComputeUnbalancedSinkhornOT failed: %v", err)
	}
	if !res.FenchelDualityGapVerified {
		t.Fatalf("expected Fenchel-Rockafellar strong duality gap <= 1e-7, got gap=%.3e (primal=%.8f dual=%.8f)",
			res.DualityGap, res.PrimalUnbalancedObjective, res.FenchelRockafellarDual)
	}
	if res.TransportedMass <= 1.0 || res.TransportedMass >= 2.5 {
		t.Fatalf("expected transported mass strictly between target mass 1.2 and source mass 2.5 (or soft compromise), got %.6f", res.TransportedMass)
	}
}

func TestDebiasedSinkhornDivergenceEliminatesEntropicBias(t *testing.T) {
	m := 9
	cost := make([][]float64, m)
	for i := 0; i < m; i++ {
		cost[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			d := float64(i-j) / float64(m-1)
			cost[i][j] = d * d
		}
	}
	p := []float64{0.05, 0.15, 0.30, 0.20, 0.10, 0.08, 0.05, 0.04, 0.03}
	q := []float64{0.03, 0.04, 0.05, 0.08, 0.10, 0.20, 0.30, 0.15, 0.05}

	// 1. Self-divergence S_eps(p, p) MUST be 0 (whereas un-debiased OT_eps(p, p) != 0)!
	selfRes, err := ComputeSinkhornDivergence(p, p, cost, 0.05, 600, 1e-12)
	if err != nil {
		t.Fatalf("ComputeSinkhornDivergence(p, p) failed: %v", err)
	}
	if math.Abs(selfRes.SinkhornDivergence) > 1e-9 {
		t.Fatalf("expected S_eps(p, p) == 0, got %.3e (self OT_eps=%.6f)", selfRes.SinkhornDivergence, selfRes.EntropicSelfSource)
	}

	// 2. Distinct distributions p != q MUST yield strictly positive S_eps(p, q) > 0!
	crossRes, err := ComputeSinkhornDivergence(p, q, cost, 0.05, 600, 1e-12)
	if err != nil {
		t.Fatalf("ComputeSinkhornDivergence(p, q) failed: %v", err)
	}
	if !crossRes.NonNegativeVerified || crossRes.SinkhornDivergence <= 0.05 {
		t.Fatalf("expected strictly positive debiased Sinkhorn divergence on shifted distributions, got %+v", crossRes)
	}
}

func TestLogStabilizedBarycenterExtremeSmallEpsilonSharpUnimodalPeak(t *testing.T) {
	// Grid of 21 points in [0, 1] with eps = 0.0008 (so -1/eps = -1250, which underflows exp(-1250) == 0 in standard matrix Sinkhorn!)
	m := 21
	cost := make([][]float64, m)
	hLeft := make([]float64, m)
	hRight := make([]float64, m)
	for i := 0; i < m; i++ {
		cost[i] = make([]float64, m)
		xi := float64(i) / float64(m-1)
		hLeft[i] = math.Exp(-math.Pow((xi-0.20)/0.06, 2))
		hRight[i] = math.Exp(-math.Pow((xi-0.80)/0.06, 2))
		for j := 0; j < m; j++ {
			xj := float64(j) / float64(m-1)
			d := xi - xj
			cost[i][j] = d * d
		}
	}

	bary, err := ComputeLogStabilizedBarycenter([][]float64{hLeft, hRight}, []float64{0.5, 0.5}, cost, 0.0008, 500, 1e-9)
	if err != nil {
		t.Fatalf("ComputeLogStabilizedBarycenter failed: %v", err)
	}
	if !bary.UnderflowFreeVerified {
		t.Fatalf("expected underflow-free normalized barycenter at eps=0.0008, got %+v", bary)
	}
	// Midpoint index 10 corresponds to x = 0.50: it MUST be the global mode (unimodal displacement interpolation!),
	// whereas Euclidean average 0.5*(hLeft + hRight) has ~0 mass at index 10!
	modeIdx := 0
	for i := 1; i < m; i++ {
		if bary.Barycenter[i] > bary.Barycenter[modeIdx] {
			modeIdx = i
		}
	}
	if modeIdx != 10 || bary.Barycenter[10] < 0.25 {
		t.Fatalf("expected sharp unimodal peak at midpoint index 10 (x=0.50), got modeIdx=%d peak=%.4f bary=%v",
			modeIdx, bary.Barycenter[10], bary.Barycenter)
	}
}

func BenchmarkLogStabilizedBarycenter(b *testing.B) {
	m := 16
	cost := make([][]float64, m)
	h1 := make([]float64, m)
	h2 := make([]float64, m)
	for i := 0; i < m; i++ {
		cost[i] = make([]float64, m)
		xi := float64(i) / float64(m-1)
		h1[i] = math.Exp(-math.Pow((xi-0.25)/0.1, 2))
		h2[i] = math.Exp(-math.Pow((xi-0.75)/0.1, 2))
		for j := 0; j < m; j++ {
			d := xi - float64(j)/float64(m-1)
			cost[i][j] = d * d
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeLogStabilizedBarycenter([][]float64{h1, h2}, []float64{0.5, 0.5}, cost, 0.002, 200, 1e-8); err != nil {
			b.Fatal(err)
		}
	}
}
