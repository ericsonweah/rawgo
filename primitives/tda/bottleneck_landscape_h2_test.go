package tda

import (
	"math"
	"testing"
)

func regularOctahedronS2() [][]float64 {
	// 6 vertices of a hollow unit octahedron (homeomorphic to 2-sphere S^2):
	// adjacent edge length = sqrt(2) ~= 1.41421356, antipodal diameter = 2.0.
	// For sqrt(2) <= eps < 2.0: V=6, E=12, F=8, T=0 => chi = 6 - 12 + 8 = 2,
	// and Betti numbers are (beta_0=1, beta_1=0, beta_2=1) -> 1 - 0 + 1 = 2!
	return [][]float64{
		{1, 0, 0},
		{-1, 0, 0},
		{0, 1, 0},
		{0, -1, 0},
		{0, 0, 1},
		{0, 0, -1},
	}
}

func TestH2VoidDetectionOctahedronAndEulerPoincare(t *testing.T) {
	oct := regularOctahedronS2()
	summary, err := ComputePersistentHomologyUpToDim(oct, 2, 2.2, 1.7)
	if err != nil {
		t.Fatalf("ComputePersistentHomologyUpToDim failed: %v", err)
	}
	if !summary.EulerPoincareVerified {
		t.Fatalf("expected Euler-Poincare identity verified, got %+v", summary)
	}
	// At probeScale = 1.7 in (sqrt(2), 2.0): hollow S^2 has (beta_0=1, beta_1=0, beta_2=1) and chi=2!
	if len(summary.BettiAtProbeScale) != 3 ||
		summary.BettiAtProbeScale[0] != 1 ||
		summary.BettiAtProbeScale[1] != 0 ||
		summary.BettiAtProbeScale[2] != 1 {
		t.Fatalf("expected S^2 Betti numbers [1, 0, 1] at scale 1.7, got %v", summary.BettiAtProbeScale)
	}
	if summary.EulerCharacteristicProbe != 2 {
		t.Fatalf("expected S^2 Euler characteristic chi=2 at scale 1.7, got %d", summary.EulerCharacteristicProbe)
	}
	wantH2Life := 2.0 - math.Sqrt2
	if math.Abs(summary.MaxH2Lifetime-wantH2Life) > 1e-9 {
		t.Fatalf("expected H_2 cavity lifetime 2 - sqrt(2) = %.6f, got %.6f", wantH2Life, summary.MaxH2Lifetime)
	}
}

func TestExactBottleneckHungarianWassersteinStabilityAndLandscapes(t *testing.T) {
	// 1. Construct a case where greedy lifetime-sorting overestimates distance while exact bipartite matching is optimal:
	//    D1 = {(0.0, 1.00), (5.0, 5.98)} (lifetimes 1.00, 0.98)
	//    D2 = {(5.0, 6.00), (0.0, 0.98)} (lifetimes 1.00, 0.98 — swapped birth locations!)
	//    Exact matching pairs (0, 1.00)<->(0, 0.98) and (5, 5.98)<->(5, 6.00) with d_B = 0.02!
	d1 := []PersistenceInterval{
		{Dimension: 1, Birth: 0.0, Death: 1.00, Persistence: 1.00},
		{Dimension: 1, Birth: 5.0, Death: 5.98, Persistence: 0.98},
	}
	d2 := []PersistenceInterval{
		{Dimension: 1, Birth: 5.0, Death: 6.00, Persistence: 1.00},
		{Dimension: 1, Birth: 0.0, Death: 0.98, Persistence: 0.98},
	}
	dB := ExactBottleneckDistance(d1, d2, 1, 10.0)
	if math.Abs(dB-0.02) > 1e-9 {
		t.Fatalf("expected exact Bottleneck distance 0.02, got %.8f", dB)
	}
	w2, err := ExactDiagramWassersteinDistance(d1, d2, 1, 2.0, 10.0)
	if err != nil {
		t.Fatalf("ExactDiagramWassersteinDistance failed: %v", err)
	}
	wantW2 := math.Sqrt(0.02*0.02 + 0.02*0.02)
	if math.Abs(w2-wantW2) > 1e-9 {
		t.Fatalf("expected exact W_2 = %.8f, got %.8f", wantW2, w2)
	}

	// 2. Verify Cohen-Steiner-Edelsbrunner-Harer Bottleneck Stability on perturbed circle S^1
	const nPts = 16
	circle := make([][]float64, nPts)
	perturbed := make([][]float64, nPts)
	for i := 0; i < nPts; i++ {
		theta := 2.0 * math.Pi * float64(i) / float64(nPts)
		x, y := math.Cos(theta), math.Sin(theta)
		circle[i] = []float64{x, y}
		perturbed[i] = []float64{x + 0.03*math.Sin(float64(3*i+1)), y - 0.02*math.Cos(float64(2*i))}
	}
	stab, err := VerifyBottleneckStability(circle, perturbed, 1, 2.1)
	if err != nil {
		t.Fatalf("VerifyBottleneckStability failed: %v", err)
	}
	if !stab.StabilityBoundSatisfied || stab.BottleneckDistance <= 0 {
		t.Fatalf("expected Cohen-Steiner stability bound satisfied, got %+v", stab)
	}

	// 3. Persistence Landscapes Hilbert-space norm & distance
	lA := ComputePersistenceLandscape(d1, 1, 2, 256, 0.0, 7.0)
	lB := ComputePersistenceLandscape(d2, 1, 2, 256, 0.0, 7.0)
	distL2, ip := LandscapeL2DistanceAndInnerProduct(lA, lB)
	if lA.L2Norm <= 0 || ip <= 0 || distL2 >= 0.05 {
		t.Fatalf("unexpected landscape metrics: norm=%.4f ip=%.4f distL2=%.4f", lA.L2Norm, ip, distL2)
	}
}

func BenchmarkExactBottleneckAndH2Homology(b *testing.B) {
	oct := regularOctahedronS2()
	pert := regularOctahedronS2()
	for i := range pert {
		pert[i][0] += 0.02 * float64(i%3-1)
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyBottleneckStability(oct, pert, 2, 2.2)
		if err != nil || !rep.StabilityBoundSatisfied {
			b.Fatalf("TDA benchmark failed: %v", err)
		}
	}
}
