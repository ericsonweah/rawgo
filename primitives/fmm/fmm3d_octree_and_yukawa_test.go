package fmm

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

func TestSolve3DLaplaceFMM1024ClusteredAccuracy(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %s", Version)
	}
	particles := BuildClustered3DPlumeBenchmark(1024, 1.0)
	res, err := Solve3DLaplaceFMM(context.Background(), Solve3DRequest{
		Name:              "laplace_3d_clustered_1024",
		Particles:         particles,
		OrderP:            12,
		OpeningTheta:      0.38,
		MaxLeafCapacity:   24,
		Workers:           4,
		VerifyDirectNBody: true,
	})
	if err != nil {
		t.Fatalf("Solve3DLaplaceFMM failed: %v", err)
	}
	if !res.WellSeparatedCriterionVerified || !res.DirectNBodyRelativeErrorVerified || !res.ZeroNetForceNewtonThirdLawVerified {
		t.Fatalf("3D Laplace FMM certificate failed: potErr=%.3e fldErr=%.3e netF=%.3e comp=%.3f",
			res.PotentialRelL2Error, res.FieldRelL2Error, res.NormalizedNetForceMagnitude, res.FarFieldCompressionRatio)
	}
	if res.PotentialRelL2Error >= 1e-7 || res.FieldRelL2Error >= 1e-7 {
		t.Fatalf("expected 3D Laplace rel L2 potential & force error < 1e-7 on N=1024, got pot=%.3e field=%.3e",
			res.PotentialRelL2Error, res.FieldRelL2Error)
	}
	// Verify relative L2 force error F_i = q_i * E_i explicitly against DirectEvaluate3D
	dPot, dFX, dFY, dFZ, err := DirectEvaluate3D(context.Background(), particles, 0)
	if err != nil {
		t.Fatalf("DirectEvaluate3D failed: %v", err)
	}
	_ = dPot
	var forceDiffSq, forceRefSq float64
	for i, pt := range particles {
		q2 := pt.Charge * pt.Charge
		dx := res.FieldX[i] - dFX[i]
		dy := res.FieldY[i] - dFY[i]
		dz := res.FieldZ[i] - dFZ[i]
		forceDiffSq += q2 * (dx*dx + dy*dy + dz*dz)
		forceRefSq += q2 * (dFX[i]*dFX[i] + dFY[i]*dFY[i] + dFZ[i]*dFZ[i])
	}
	forceRelErr := math.Sqrt(forceDiffSq / forceRefSq)
	if forceRelErr >= 1e-7 {
		t.Fatalf("expected 3D Laplace relative L2 force error < 1e-7, got %.3e", forceRelErr)
	}
	if res.FarFieldCompressionRatio < 0.80 {
		t.Fatalf("expected >= 80%% far-field compression on N=1024 clustered 3D plume, got %.4f", res.FarFieldCompressionRatio)
	}
	if res.NormalizedNetForceMagnitude > 1e-12 {
		t.Fatalf("expected symmetric dual-tree exact momentum conservation < 1e-12, got %.3e", res.NormalizedNetForceMagnitude)
	}
}

func TestSolve3DScreenedYukawaFMM1024ClusteredAccuracy(t *testing.T) {
	particles := BuildClustered3DPlumeBenchmark(1024, 1.0)
	kappa := 0.85
	res, err := Solve3DScreenedYukawaFMM(context.Background(), Solve3DRequest{
		Name:              "yukawa_3d_clustered_1024",
		Particles:         particles,
		OrderP:            12,
		YukawaKappa:       kappa,
		OpeningTheta:      0.38,
		MaxLeafCapacity:   24,
		Workers:           4,
		VerifyDirectNBody: true,
	})
	if err != nil {
		t.Fatalf("Solve3DScreenedYukawaFMM failed: %v", err)
	}
	if res.PotentialRelL2Error >= 1e-7 || res.FieldRelL2Error >= 1e-7 {
		t.Fatalf("expected 3D Yukawa rel L2 potential & field error < 1e-7 on N=1024, got pot=%.3e field=%.3e",
			res.PotentialRelL2Error, res.FieldRelL2Error)
	}
	if res.NormalizedNetForceMagnitude > 1e-12 {
		t.Fatalf("expected 3D Yukawa exact momentum conservation < 1e-12, got %.3e", res.NormalizedNetForceMagnitude)
	}
}

func TestSolve3DChebyshevFMMBlackBoxKernels(t *testing.T) {
	particles := BuildClustered3DPlumeBenchmark(384, 1.0)

	for _, tc := range []struct {
		name  string
		kType string
		param float64
		p     int
	}{
		{"chebyshev_laplace", "laplace", 0, 8},
		{"chebyshev_yukawa", "yukawa", 0.75, 8},
		{"chebyshev_gaussian_rbf", "gaussian_rbf", 0.35, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Solve3DChebyshevFMM(context.Background(), Chebyshev3DRequest{
				Name:              tc.name,
				Particles:         particles,
				ChebyshevNodesP:   tc.p,
				KernelType:        tc.kType,
				KernelParam:       tc.param,
				OpeningTheta:      0.45,
				MaxLeafCapacity:   24,
				Workers:           4,
				VerifyDirectNBody: true,
			})
			if err != nil {
				t.Fatalf("Solve3DChebyshevFMM(%s) failed: %v", tc.name, err)
			}
			if !res.WellSeparatedCriterionVerified {
				t.Fatalf("%s well-separated pair partition failed: far=%d near=%d", tc.name, res.FarFieldPairCount, res.NearFieldPairCount)
			}
			if res.PotentialRelL2Error >= 1e-7 || res.FieldRelL2Error >= 1e-7 {
				t.Fatalf("%s expected rel L2 error < 1e-7, got pot=%.3e field=%.3e", tc.name, res.PotentialRelL2Error, res.FieldRelL2Error)
			}
		})
	}
}

func TestSolve3DEmpiricalLinearScaling512To4096(t *testing.T) {
	// Construct a well-distributed multi-scale 3D benchmark of size N in {512, 1024, 2048, 4096}
	// and verify O(N) scaling both in exact FMM work counts (nearPairs + m2lCount*numTerms) and wall-clock time.
	buildUniformMultiCluster := func(n int) []Particle3D {
		pts := make([]Particle3D, n)
		const golden = 2.39996322972865332
		// 27 sub-clusters on a 3x3x3 lattice inside [-2, 2]^3 so tree refines uniformly as N grows
		for i := 0; i < n; i++ {
			cid := i % 27
			cx := float64(cid%3-1) * 1.35
			cy := float64((cid/3)%3-1) * 1.35
			cz := float64((cid/9)%3-1) * 1.35
			k := i / 27
			per := (n + 26) / 27
			u := 1.0 - 2.0*(float64(k)+0.5)/float64(per+1)
			r := 0.38 * (0.2 + 0.8*math.Cbrt(float64(k+1)/float64(per+1))) * (1.0 + 0.02*math.Sin(float64(i+1)))
			sp := math.Sqrt(math.Max(0, 1.0-u*u))
			ang := float64(i) * golden
			sgn := 1.0
			if i%2 == 1 {
				sgn = -1.0
			}
			pts[i] = Particle3D{
				X:      cx + r*sp*math.Cos(ang),
				Y:      cy + r*sp*math.Sin(ang),
				Z:      cz + r*u,
				Charge: sgn * (0.7 + 0.3*math.Cos(float64(i)*0.31)),
			}
		}
		return pts
	}

	sizes := []int{512, 1024, 2048, 4096}
	workUnits := make([]float64, len(sizes))
	durations := make([]time.Duration, len(sizes))

	// Warmup JIT/caches
	_, _ = Solve3DLaplaceFMM(context.Background(), Solve3DRequest{
		Particles:       buildUniformMultiCluster(512),
		OrderP:          8,
		OpeningTheta:    0.45,
		MaxLeafCapacity: 32,
		Workers:         4,
	})

	for idx, sz := range sizes {
		pts := buildUniformMultiCluster(sz)
		start := time.Now()
		res, err := Solve3DLaplaceFMM(context.Background(), Solve3DRequest{
			Name:              "scaling_3d",
			Particles:         pts,
			OrderP:            8,
			OpeningTheta:      0.45,
			MaxLeafCapacity:   32,
			Workers:           4,
			VerifyDirectNBody: false,
		})
		durations[idx] = time.Since(start)
		if err != nil {
			t.Fatalf("Solve3DLaplaceFMM(N=%d) failed: %v", sz, err)
		}
		// Exact FMM work proxy: near-field pairwise evaluations + M2L box kernel contractions
		workUnits[idx] = float64(res.NearFieldPairCount) + float64(res.M2LInteractions)*165.0
		if sz == 4096 && res.FarFieldCompressionRatio < 0.85 {
			t.Fatalf("expected >= 85%% far-field pair compression at N=4096, got %.4f", res.FarFieldCompressionRatio)
		}
	}

	// For N: 512 -> 4096 (8x increase), O(N^2) grows by 64x (exponent 2.0), whereas O(N) grows ~8x-14x (exponent ~1.0-1.27).
	workRatio := workUnits[3] / workUnits[0]
	workExponent := math.Log(workRatio) / math.Log(8.0)
	if workExponent > 1.35 {
		t.Fatalf("expected near-linear O(N) FMM work exponent <= 1.35 across N=512..4096 (O(N^2)=2.0), got %.3f (ratio=%.2fx, works=%v)",
			workExponent, workRatio, workUnits)
	}
	timeRatio := float64(durations[3]) / math.Max(float64(durations[0]), 1.0)
	timeExponent := math.Log(math.Max(timeRatio, 1.0)) / math.Log(8.0)
	if timeExponent > 1.60 {
		t.Fatalf("expected sub-quadratic O(N) wall-clock scaling exponent <= 1.60 across N=512..4096, got %.3f (durations=%v)",
			timeExponent, durations)
	}
}

func TestSolve3DContextCancellationAndWorkerDeterminism(t *testing.T) {
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()
	pts := BuildClustered3DPlumeBenchmark(256, 1.0)
	if _, err := Solve3DLaplaceFMM(ctxCancel, Solve3DRequest{Particles: pts}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Verify Workers=1 and Workers=8 produce identical results to machine precision
	r1, err := Solve3DScreenedYukawaFMM(context.Background(), Solve3DRequest{
		Particles:   pts,
		OrderP:      9,
		YukawaKappa: 0.6,
		Workers:     1,
	})
	if err != nil {
		t.Fatalf("Workers=1 failed: %v", err)
	}
	r8, err := Solve3DScreenedYukawaFMM(context.Background(), Solve3DRequest{
		Particles:   pts,
		OrderP:      9,
		YukawaKappa: 0.6,
		Workers:     8,
	})
	if err != nil {
		t.Fatalf("Workers=8 failed: %v", err)
	}
	for i := range pts {
		if math.Abs(r1.Potentials[i]-r8.Potentials[i]) > 1e-13 {
			t.Fatalf("worker mismatch at %d: %v vs %v", i, r1.Potentials[i], r8.Potentials[i])
		}
	}
}

func BenchmarkSolve3DLaplaceFMM1024(b *testing.B) {
	pts := BuildClustered3DPlumeBenchmark(1024, 1.0)
	req := Solve3DRequest{
		Particles:       pts,
		OrderP:          9,
		OpeningTheta:    0.42,
		MaxLeafCapacity: 28,
		Workers:         4,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Solve3DLaplaceFMM(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSolve3DScreenedYukawaFMM1024(b *testing.B) {
	pts := BuildClustered3DPlumeBenchmark(1024, 1.0)
	req := Solve3DRequest{
		Particles:       pts,
		OrderP:          9,
		YukawaKappa:     0.85,
		OpeningTheta:    0.42,
		MaxLeafCapacity: 28,
		Workers:         4,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Solve3DScreenedYukawaFMM(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}
