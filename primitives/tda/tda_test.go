package tda

import (
	"math"
	"testing"
)

func TestVietorisRipsPersistentHomologyCircleAndTakensEmbedding(t *testing.T) {
	// 1. Sample 12 points uniformly around a unit circle in R^2:
	//Adjacent chord length = 2*sin(pi/12) ≈ 0.5176.
	// Triangle filling diameter =sqrt(3) ≈ 1.732 (or circumradius / next chords).
	// Specifically, at scale epsilon = 0.6, all 12 points merge into 1 connected component (beta_0 = 1)
	// and form a single 1-cycle loop (beta_1 = 1) that persists until chords across the circle fill triangles!
	const n = 12
	circle := make([][]float64, n)
	for i := 0; i < n; i++ {
		theta := 2.0 * math.Pi * float64(i) / float64(n)
		circle[i] = []float64{math.Cos(theta), math.Sin(theta)}
	}

	summary, err := ComputePersistentHomology(circle, 1, 1.8)
	if err != nil {
		t.Fatalf("ComputePersistentHomology failed: %v", err)
	}
	if summary.MaxH1Lifetime < 1.0 {
		t.Fatalf("expected dominant H_1 loop persistence > 1.0 on unit circle (sqrt(3) - 2*sin(pi/12) ≈ 1.214), got %.4f", summary.MaxH1Lifetime)
	}

	betti := BettiNumbersAtScale(summary.Intervals, 0.75, 1)
	if len(betti) != 2 || betti[0] != 1 || betti[1] != 1 {
		t.Fatalf("expected Betti numbers [beta_0=1, beta_1=1] at scale 0.75 on unit circle, got %v", betti)
	}

	// 2. Compare against a contractible cluster of points (no large H_1 loop)
	cluster := make([][]float64, n)
	for i := 0; i < n; i++ {
		cluster[i] = []float64{float64(i) * 0.05, float64(i%3) * 0.02}
	}
	clusterSummary, err := ComputePersistentHomology(cluster, 1, 1.5)
	if err != nil {
		t.Fatalf("ComputePersistentHomology cluster failed: %v", err)
	}
	if clusterSummary.MaxH1Lifetime > 0.1 {
		t.Fatalf("expected contractible cluster to have negligible H_1 lifetime, got %.4f", clusterSummary.MaxH1Lifetime)
	}

	wDist := Wasserstein1Distance(summary.Intervals, clusterSummary.Intervals, 1, 1.5)
	if wDist < 0.2 {
		t.Fatalf("expected positive Wasserstein-1 H_1 distance between circle and cluster, got %.4f", wDist)
	}

	// 3. Takens time-delay embedding of a periodic sinusoid into R^2 produces a closed topological loop
	series := make([]float64, 20)
	for t := range series {
		series[t] = math.Sin(2.0 * math.Pi * float64(t) / 10.0)
	}
	cloud, err := TakensDelayEmbedding(series, 2, 2)
	if err != nil {
		t.Fatalf("TakensDelayEmbedding failed: %v", err)
	}
	takensSummary, err := ComputePersistentHomology(cloud, 1, 1.8)
	if err != nil {
		t.Fatalf("ComputePersistentHomology on Takens cloud failed: %v", err)
	}
	if takensSummary.MaxH1Lifetime < 0.3 {
		t.Fatalf("expected Takens embedding of periodic signal to exhibit H_1 loop > 0.3, got %.4f", takensSummary.MaxH1Lifetime)
	}
}
