package multigrid

import (
	"math"
	"sync"
	"testing"
)

func TestVersionAndCSROperations(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}

	rows := []int{0, 0, 1, 1, 2, 0}
	cols := []int{0, 1, 0, 1, 2, 0}
	vals := []float64{2.0, -1.0, -1.0, 3.0, 4.0, 1.0} // (0,0) sums to 3.0
	A, err := NewCSRFromTriplets(3, 3, rows, cols, vals)
	if err != nil {
		t.Fatalf("NewCSRFromTriplets failed: %v", err)
	}
	if err := A.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	AT := A.Transpose()
	ATA := AT.SpGEMM(A)
	x := []float64{1.0, 2.0, -1.0}
	ax := A.Apply(x)
	atax := ATA.Apply(x)
	want := AT.Apply(ax)
	for i := range want {
		if math.Abs(atax[i]-want[i]) > 1e-12 {
			t.Fatalf("SpGEMM mismatch at %d: got %v want %v", i, atax[i], want[i])
		}
	}
}

func TestAMGCGMeshIndependent2DPoisson(t *testing.T) {
	grids := []int{32, 64, 96}
	for _, n := range grids {
		A := BuildPoisson2DCSR(n, n)
		b := make([]float64, n*n)
		h := 1.0 / float64(n+1)
		for j := 0; j < n; j++ {
			y := float64(j+1) * h
			for i := 0; i < n; i++ {
				x := float64(i+1) * h
				b[j*n+i] = 1.0 + 3.0*x*(1.0-y)*math.Exp(x-y)
			}
		}

		hier, err := BuildAMGHierarchy(A, AMGConfig{
			Theta:         0.25,
			Cycle:         CycleV,
			PreSmooth:     1,
			PostSmooth:    1,
			Tolerance:     1e-10,
			MaxIterations: 50,
		})
		if err != nil {
			t.Fatalf("BuildAMGHierarchy(%dx%d) failed: %v", n, n, err)
		}

		res, err := SolveAMGCG(hier, b, nil)
		if err != nil {
			t.Fatalf("SolveAMGCG(%dx%d) failed: %v", n, n, err)
		}
		if !res.Converged || res.RelativeResidual >= 1e-10 {
			t.Fatalf("2D Poisson %dx%d did not converge to <1e-10: %+v", n, n, res)
		}
		if res.Iterations > 12 {
			t.Fatalf("expected mesh-independent <= 12 AMGCG iterations on %dx%d, got %d", n, n, res.Iterations)
		}

		if n == 96 {
			cgRes, err := SolveUnpreconditionedCG(A, b, 1e-10, 600)
			if err != nil {
				t.Fatalf("SolveUnpreconditionedCG failed: %v", err)
			}
			if cgRes.Iterations <= 150 {
				t.Fatalf("expected unpreconditioned CG on 96x96 to require >150 iterations, got %d", cgRes.Iterations)
			}
			t.Logf("2D Poisson 96x96: Unpreconditioned CG=%d iters vs AMGCG=%d iters (relRes=%.3e, opComp=%.2f)",
				cgRes.Iterations, res.Iterations, res.RelativeResidual, res.OperatorComplexity)
		}
	}
}

func TestAMGCGMeshIndependent3DPoisson(t *testing.T) {
	grids := []int{10, 16, 22}
	for _, n := range grids {
		A := BuildPoisson3DCSR(n, n, n)
		b := make([]float64, n*n*n)
		h := 1.0 / float64(n+1)
		slab := n * n
		for k := 0; k < n; k++ {
			z := float64(k+1) * h
			for j := 0; j < n; j++ {
				y := float64(j+1) * h
				for i := 0; i < n; i++ {
					x := float64(i+1) * h
					b[k*slab+j*n+i] = 3.0*math.Pi*math.Pi*math.Sin(math.Pi*x)*math.Sin(math.Pi*y)*math.Sin(math.Pi*z) +
						math.Sin(3.0*math.Pi*x)*math.Sin(2.0*math.Pi*y)*math.Sin(4.0*math.Pi*z)
				}
			}
		}

		hier, err := BuildAMGHierarchy(A, AMGConfig{
			Theta:         0.25,
			Cycle:         CycleV,
			PreSmooth:     2,
			PostSmooth:    2,
			Tolerance:     1e-10,
			MaxIterations: 50,
		})
		if err != nil {
			t.Fatalf("BuildAMGHierarchy 3D(%d^3) failed: %v", n, err)
		}

		res, err := SolveAMGCG(hier, b, nil)
		if err != nil {
			t.Fatalf("SolveAMGCG 3D(%d^3) failed: %v", n, err)
		}
		if !res.Converged || res.RelativeResidual >= 1e-10 || res.Iterations > 12 {
			t.Fatalf("expected 3D Poisson %d^3 AMGCG <= 12 iters & <1e-10 relRes, got iters=%d relRes=%e",
				n, res.Iterations, res.RelativeResidual)
		}
		t.Logf("3D Poisson %d^3 (N=%d): AMGCG=%d iters, relRes=%.3e, levels=%d, opComp=%.2f",
			n, n*n*n, res.Iterations, res.RelativeResidual, res.Levels, res.OperatorComplexity)
	}
}

func TestAMGCGHighContrast1e4DiscontinuousConductivity(t *testing.T) {
	// 10^4x jumping conductivity (2x2 checkerboard + high-permeability fracture channel) on (0,1)^2
	kappa := func(x, y float64) float64 {
		if (x < 0.5 && y < 0.5) || (x >= 0.5 && y >= 0.5) || (y >= 0.2 && y <= 0.3) {
			return 1e4
		}
		return 1.0
	}

	grids := []int{32, 48, 64, 80}
	for _, n := range grids {
		A := BuildHighContrastElliptic2DCSR(n, n, kappa)
		b := make([]float64, n*n)
		h := 1.0 / float64(n+1)
		for j := 0; j < n; j++ {
			y := float64(j+1) * h
			for i := 0; i < n; i++ {
				x := float64(i+1) * h
				b[j*n+i] = 1.0 + math.Sin(2.0*math.Pi*x)*math.Cos(3.0*math.Pi*y)
			}
		}

		hier, err := BuildAMGHierarchy(A, AMGConfig{
			Theta:         0.25,
			Cycle:         CycleV,
			PreSmooth:     2,
			PostSmooth:    2,
			Tolerance:     1e-10,
			MaxIterations: 50,
		})
		if err != nil {
			t.Fatalf("BuildAMGHierarchy high-contrast %dx%d failed: %v", n, n, err)
		}

		amgCGRes, err := SolveAMGCG(hier, b, nil)
		if err != nil {
			t.Fatalf("SolveAMGCG high-contrast %dx%d failed: %v", n, n, err)
		}
		if !amgCGRes.Converged || amgCGRes.RelativeResidual >= 1e-10 {
			t.Fatalf("high-contrast %dx%d failed <1e-10 convergence: %+v", n, n, amgCGRes)
		}
		if amgCGRes.Iterations > 12 {
			t.Fatalf("expected high-contrast 1e4x %dx%d AMGCG <= 12 iterations, got %d", n, n, amgCGRes.Iterations)
		}

		if n == 48 || n == 64 {
			cgRes, err := SolveUnpreconditionedCG(A, b, 1e-10, 2000)
			if err != nil {
				t.Fatalf("SolveUnpreconditionedCG high-contrast failed: %v", err)
			}
			if cgRes.Iterations <= 150 {
				t.Fatalf("expected unpreconditioned CG on 1e4x contrast %dx%d to exceed 150 iters, got %d", n, n, cgRes.Iterations)
			}
			t.Logf("High-Contrast 1e4x (%dx%d): Unpreconditioned CG=%d iters vs AMGCG=%d iters (relRes=%.3e)",
				n, n, cgRes.Iterations, amgCGRes.Iterations, amgCGRes.RelativeResidual)
		}
	}
}

func TestStandaloneAMGVAndWCyclesAndConcurrentSafety(t *testing.T) {
	const n = 40
	A := BuildPoisson2DCSR(n, n)
	b := make([]float64, n*n)
	for i := range b {
		b[i] = 1.0
	}

	for _, cyc := range []CycleType{CycleV, CycleW} {
		hier, err := BuildAMGHierarchy(A, AMGConfig{
			Theta:         0.25,
			Cycle:         cyc,
			PreSmooth:     2,
			PostSmooth:    2,
			Tolerance:     1e-10,
			MaxIterations: 40,
		})
		if err != nil {
			t.Fatalf("BuildAMGHierarchy(%s) failed: %v", cyc, err)
		}
		res, err := SolveAMG(hier, b, nil)
		if err != nil {
			t.Fatalf("SolveAMG(%s) failed: %v", cyc, err)
		}
		if !res.Converged || res.RelativeResidual >= 1e-10 || res.Iterations > 18 {
			t.Fatalf("standalone SolveAMG(%s) unexpected result: iters=%d relRes=%e", cyc, res.Iterations, res.RelativeResidual)
		}
	}

	// Verify concurrent race-free execution on shared *AMGHierarchy
	hier, err := BuildAMGHierarchy(A, AMGConfig{Tolerance: 1e-10})
	if err != nil {
		t.Fatalf("BuildAMGHierarchy failed: %v", err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(scale float64) {
			defer wg.Done()
			rhs := make([]float64, len(b))
			for i := range b {
				rhs[i] = scale * b[i]
			}
			r, err := SolveAMGCG(hier, rhs, nil)
			if err != nil || !r.Converged || r.RelativeResidual >= 1e-10 {
				t.Errorf("concurrent SolveAMGCG failed: err=%v res=%+v", err, r)
			}
		}(float64(g + 1))
	}
	wg.Wait()
}

func TestSolveFMG2DSinglePassDiscretizationAccuracy(t *testing.T) {
	// Smooth non-homogeneous Dirichlet + Helmholtz problem u*(x,y) = exp(0.5*x + 0.3*y) * sin(pi*x) * sin(pi*y) + 0.2*(x^2 + y^2)
	// Let's test on sin(2*pi*x)*sin(pi*y) across levels L = 4, 5, 6, 7 in a SINGLE FMG pass (VCyclesPerLevel = 1)
	var prevErr float64
	for L := 4; L <= 7; L++ {
		res, err := SolveFMG2D(FMG2DRequest{
			Levels:           L,
			VCyclesPerLevel:  1,
			PreSmooth:        2,
			PostSmooth:       2,
			FMGInterpolation: "bicubic",
			HelmholtzKappa:   2.5,
			ModeX:            2,
			ModeY:            1,
		})
		if err != nil {
			t.Fatalf("SolveFMG2D(L=%d) failed: %v", L, err)
		}
		if L > 4 {
			order := math.Log2(prevErr / res.DiscretizationL2Error)
			if order < 1.97 {
				t.Fatalf("expected O(h^2) single-pass FMG accuracy (order ~ 2.0) from L=%d to L=%d, got order=%.4f (prev=%e cur=%e)",
					L-1, L, order, prevErr, res.DiscretizationL2Error)
			}
		}
		prevErr = res.DiscretizationL2Error
	}

	// Verify bilinear FMG option also achieves O(h^2)
	resBi4, err := SolveFMG2D(FMG2DRequest{Levels: 5, VCyclesPerLevel: 1, FMGInterpolation: "bilinear"})
	if err != nil {
		t.Fatalf("SolveFMG2D bilinear L=5 failed: %v", err)
	}
	resBi6, err := SolveFMG2D(FMG2DRequest{Levels: 6, VCyclesPerLevel: 1, FMGInterpolation: "bilinear"})
	if err != nil {
		t.Fatalf("SolveFMG2D bilinear L=6 failed: %v", err)
	}
	if order := math.Log2(resBi4.DiscretizationL2Error / resBi6.DiscretizationL2Error); order < 1.95 {
		t.Fatalf("expected bilinear FMG O(h^2) order >= 1.95, got %.4f", order)
	}
}

func BenchmarkSolveAMGCG(b *testing.B) {
	const n = 64
	kappa := func(x, y float64) float64 {
		if (x < 0.5 && y < 0.5) || (x >= 0.5 && y >= 0.5) || (y >= 0.2 && y <= 0.3) {
			return 1e4
		}
		return 1.0
	}
	A := BuildHighContrastElliptic2DCSR(n, n, kappa)
	rhs := make([]float64, n*n)
	for i := range rhs {
		rhs[i] = 1.0
	}
	hier, err := BuildAMGHierarchy(A, AMGConfig{
		Theta:      0.25,
		Cycle:      CycleV,
		PreSmooth:  1,
		PostSmooth: 1,
		Tolerance:  1e-10,
	})
	if err != nil {
		b.Fatalf("BuildAMGHierarchy failed: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveAMGCG(hier, rhs, nil)
		if err != nil || !res.Converged {
			b.Fatalf("SolveAMGCG benchmark failed: err=%v converged=%v", err, res.Converged)
		}
	}
}
