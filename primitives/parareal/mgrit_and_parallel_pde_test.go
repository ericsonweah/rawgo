package parareal

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"testing"
)

func TestSolvePararealConcurrentBitForBitDeterminismAndExactTermination(t *testing.T) {
	ctx := context.Background()
	pde := AdvectionDiffusionReactionPDE1D{
		Nx:           32,
		DomainLength: 1.0,
		AdvectionC:   0.25,
		DiffusionNu:  0.04,
		LinearDecayK: 0.2,
		CubicGamma:   0.3,
	}
	u0 := pde.InitialCondition()
	const nSlices = 16
	fineProp := pde.FineStepPropagator(24)
	coarseProp := pde.CoarseStepPropagator(2)

	workerCounts := []int{1, 2, 4, 8, 16}
	var baseline ConcurrentPararealResult

	for idx, w := range workerCounts {
		res, err := SolvePararealConcurrent(ctx, ConcurrentPararealConfig{
			T0:                    0.0,
			TEnd:                  0.6,
			InitialState:          u0,
			NSlices:               nSlices,
			Workers:               w,
			Tolerance:             1e-11,
			MaxIterations:         nSlices,
			FinePropagator:        fineProp,
			CoarsePropagator:      coarseProp,
			VerifySerialReference: idx == 0,
		})
		if err != nil {
			t.Fatalf("SolvePararealConcurrent(workers=%d): %v", w, err)
		}
		if !res.Converged || res.Iterations >= nSlices {
			t.Fatalf("workers=%d: expected convergence in k=%d < N=%d", w, res.Iterations, nSlices)
		}
		if idx == 0 {
			if !res.SuperlinearContractionValid {
				t.Fatalf("expected superlinear contraction valid, got factors=%v", res.ContractionFactors)
			}
			if res.MaxErrorVsSerialFineLInf > 1e-10 {
				t.Fatalf("expected error vs serial fine <= 1e-10, got %.3e", res.MaxErrorVsSerialFineLInf)
			}
			baseline = res
			continue
		}

		// Certify 100% bit-for-bit IEEE-754 determinism across worker counts!
		if res.Iterations != baseline.Iterations {
			t.Fatalf("workers=%d iterations=%d != baseline=%d", w, res.Iterations, baseline.Iterations)
		}
		for i := range baseline.ResidualHistoryLInf {
			if math.Float64bits(res.ResidualHistoryLInf[i]) != math.Float64bits(baseline.ResidualHistoryLInf[i]) {
				t.Fatalf("workers=%d residual[%d] not bit-identical: %x vs %x",
					w, i, math.Float64bits(res.ResidualHistoryLInf[i]), math.Float64bits(baseline.ResidualHistoryLInf[i]))
			}
		}
		for n := 0; n <= nSlices; n++ {
			for j := range baseline.States[n] {
				if math.Float64bits(res.States[n][j]) != math.Float64bits(baseline.States[n][j]) {
					t.Fatalf("workers=%d state[%d][%d] not bit-identical: %x vs %x",
						w, n, j, math.Float64bits(res.States[n][j]), math.Float64bits(baseline.States[n][j]))
				}
			}
		}
	}

	// Verify exact finite-step termination at k = NSlices (< 1e-14, in fact 0.0!).
	exactRes, err := SolvePararealConcurrent(ctx, ConcurrentPararealConfig{
		T0:                    0.0,
		TEnd:                  0.9,
		InitialState:          u0,
		NSlices:               8,
		Workers:               4,
		Tolerance:             1e-30,
		MaxIterations:         8,
		FinePropagator:        fineProp,
		CoarsePropagator:      coarseProp,
		VerifySerialReference: true,
	})
	if err != nil {
		t.Fatalf("SolvePararealConcurrent exact termination test: %v", err)
	}
	if !exactRes.ExactTerminationValid || exactRes.MaxErrorVsSerialFineLInf >= 1e-14 {
		t.Fatalf("expected exact finite-step termination < 1e-14 at k=N, got %.3e", exactRes.MaxErrorVsSerialFineLInf)
	}
}

func TestSolvePararealConcurrentAndMGRITContextCancellation(t *testing.T) {
	pde := AdvectionDiffusionReactionPDE1D{
		Nx:           32,
		DomainLength: 1.0,
		AdvectionC:   1.0,
		DiffusionNu:  0.01,
		LinearDecayK: 0.1,
		CubicGamma:   0.2,
	}
	u0 := pde.InitialCondition()
	baseFine := pde.FineStepPropagator(16)
	coarse := pde.CoarseStepPropagator(1)

	// 1. Pre-canceled context
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	_, err := SolvePararealConcurrent(preCtx, ConcurrentPararealConfig{
		T0: 0, TEnd: 1.0, InitialState: u0, NSlices: 8, Workers: 4,
		FinePropagator: baseFine, CoarsePropagator: coarse,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on pre-canceled Parareal, got %v", err)
	}

	// 2. Mid-flight cancellation during concurrent MGRIT FCF execution
	midCtx, midCancel := context.WithCancel(context.Background())
	var calls int64
	cancelingFine := func(ctx context.Context, tStart, tEnd float64, uStart, uOut []float64) error {
		if atomic.AddInt64(&calls, 1) >= 12 {
			midCancel()
		}
		return baseFine(ctx, tStart, tEnd, uStart, uOut)
	}
	_, err = SolveMGRITTwoLevel(midCtx, MGRITConfig{
		T0: 0, TEnd: 1.0, InitialState: u0, NumFineSteps: 32, CoarseningFactor: 4,
		Relaxation: RelaxFCF, Workers: 4, FinePropagator: cancelingFine, CoarsePropagator: coarse,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on mid-flight MGRIT cancellation, got %v", err)
	}
}

func TestMGRITTwoLevelEquivalenceAndFCFFiniteTermination(t *testing.T) {
	ctx := context.Background()
	pde := AdvectionDiffusionReactionPDE1D{
		Nx:           24,
		DomainLength: 1.0,
		AdvectionC:   0.9,
		DiffusionNu:  0.015,
		LinearDecayK: 0.1,
		CubicGamma:   0.4, // Strong cubic nonlinearity exercises FAS!
	}
	u0 := pde.InitialCondition()
	const (
		nCoarse = 8
		m       = 4
		nFine   = nCoarse * m
	)
	fineStep := pde.FineStepPropagator(4)
	fineSlice := pde.FineStepPropagator(m * 4)
	coarseStep := pde.CoarseStepPropagator(1)

	parRes, err := SolvePararealConcurrent(ctx, ConcurrentPararealConfig{
		T0: 0, TEnd: 0.8, InitialState: u0, NSlices: nCoarse, Workers: 4,
		Tolerance: 1e-11, MaxIterations: nCoarse,
		FinePropagator: fineSlice, CoarsePropagator: coarseStep,
	})
	if err != nil {
		t.Fatalf("SolvePararealConcurrent: %v", err)
	}

	mgritF, err := SolveMGRITTwoLevel(ctx, MGRITConfig{
		T0: 0, TEnd: 0.8, InitialState: u0, NumFineSteps: nFine, CoarseningFactor: m,
		Relaxation: RelaxF, Workers: 4, Tolerance: 1e-11, MaxIterations: nCoarse,
		FinePropagator: fineStep, CoarsePropagator: coarseStep,
	})
	if err != nil {
		t.Fatalf("SolveMGRITTwoLevel(RelaxF): %v", err)
	}

	// Theorem 3.1 (Falgout et al.): 2-level FAS MGRIT with F-relaxation == Parareal!
	if mgritF.Iterations != parRes.Iterations {
		t.Fatalf("expected 2-level MGRIT(F) iterations (%d) == Parareal (%d)", mgritF.Iterations, parRes.Iterations)
	}
	for k := range parRes.ResidualHistoryLInf {
		diff := math.Abs(mgritF.ResidualHistoryLInf[k] - parRes.ResidualHistoryLInf[k])
		if diff > 1e-13 {
			t.Fatalf("residual mismatch at iter %d: MGRIT(F)=%.6e vs Parareal=%.6e",
				k, mgritF.ResidualHistoryLInf[k], parRes.ResidualHistoryLInf[k])
		}
	}

	// Proposition 2.2 (Falgout et al.): 2-level MGRIT with FCF-relaxation terminates EXACTLY
	// in at most ceil(N_c / 2) = 4 iterations on N_c = 8 coarse intervals!
	mgritFCFExact, err := SolveMGRITTwoLevel(ctx, MGRITConfig{
		T0: 0, TEnd: 0.8, InitialState: u0, NumFineSteps: nFine, CoarseningFactor: m,
		Relaxation: RelaxFCF, Workers: 4, Tolerance: 1e-30, MaxIterations: nCoarse / 2,
		FinePropagator: fineStep, CoarsePropagator: coarseStep, VerifySerialReference: true,
	})
	if err != nil {
		t.Fatalf("SolveMGRITTwoLevel(RelaxFCF exact): %v", err)
	}
	if mgritFCFExact.MaxErrorVsSerialFineLInf >= 1e-14 {
		t.Fatalf("expected FCF exact termination at k=N_c/2=4 (<1e-14), got %.3e",
			mgritFCFExact.MaxErrorVsSerialFineLInf)
	}

	// Independently verify all fine-grid F-point and C-point residuals on converged FCF trajectory.
	tmp := make([]float64, pde.Nx)
	dt0 := 0.8 / float64(nFine)
	maxAllRes := 0.0
	for i := 1; i <= nFine; i++ {
		if err := fineStep(ctx, float64(i-1)*dt0, float64(i)*dt0, mgritFCFExact.FineStates[i-1], tmp); err != nil {
			t.Fatalf("fineStep check: %v", err)
		}
		if d := maxAbsDiff(tmp, mgritFCFExact.FineStates[i]); d > maxAllRes {
			maxAllRes = d
		}
	}
	if maxAllRes >= 1e-14 {
		t.Fatalf("expected full fine-grid discrete residual < 1e-14, got %.3e", maxAllRes)
	}
}

func TestVerifyPinTContractionSuiteADR(t *testing.T) {
	suite, err := VerifyPinTContractionSuite(context.Background(), 4)
	if err != nil {
		t.Fatalf("VerifyPinTContractionSuite: %v", err)
	}
	if !suite.AllTrajectoriesMatchSerialFine {
		t.Fatalf("expected all PinT trajectories to match serial fine: par=%v, F=%v, FCF=%v, ML=%v",
			suite.PararealResult.Converged, suite.MGRITFResult.Converged,
			suite.MGRITFCFResult.Converged, suite.MGRITMultiLevelFCFResult.Converged)
	}
	if !suite.FCFFewerIterationsThanParareal || !suite.FCFSmallerContractionFactor {
		t.Fatalf("expected MGRIT FCF (iters=%d, rho=%.4f) to beat Parareal/MGRIT-F (iters=%d, rho=%.4f)",
			suite.MGRITFCFResult.Iterations, suite.MGRITFCFResult.MeanContractionFactor,
			suite.PararealResult.Iterations, suite.MGRITFResult.MeanContractionFactor)
	}
	t.Logf("ADR PinT Contraction Suite: Parareal=%d iters, MGRIT-F=%d iters (rho=%.4f), 2L-MGRIT-FCF=%d iters (rho=%.4f), 3L-MGRIT-FCF=%d iters (rho=%.4f)",
		suite.PararealResult.Iterations,
		suite.MGRITFResult.Iterations, suite.MGRITFResult.MeanContractionFactor,
		suite.MGRITFCFResult.Iterations, suite.MGRITFCFResult.MeanContractionFactor,
		suite.MGRITMultiLevelFCFResult.Iterations, suite.MGRITMultiLevelFCFResult.MeanContractionFactor)
}

// ============================================================================
// Benchmarks: Serial Fine vs Concurrent Parareal vs MGRIT FCF
// ============================================================================

func benchmarkADRSetup() (AdvectionDiffusionReactionPDE1D, []float64, StepPropagatorFunc, StepPropagatorFunc, StepPropagatorFunc) {
	pde := AdvectionDiffusionReactionPDE1D{
		Nx:           128,
		DomainLength: 1.0,
		AdvectionC:   0.35,
		DiffusionNu:  0.02,
		LinearDecayK: 0.15,
		CubicGamma:   0.15,
	}
	u0 := pde.InitialCondition()
	// Explicit RK4 fine propagator is CFL-bound (128 substeps per fine step, 512 per coarse slice),
	// whereas L-stable implicit Backward-Euler coarse propagator takes 1 O(Nx) step per slice!
	fineStep := pde.FineStepPropagator(128)
	fineSlice := pde.FineStepPropagator(4 * 128)
	coarseStep := pde.CoarseStepPropagator(1)
	return pde, u0, fineStep, fineSlice, coarseStep
}

func BenchmarkPinTSerialFine(b *testing.B) {
	_, u0, fineStep, _, _ := benchmarkADRSetup()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveSerialFine(ctx, 0.0, 0.24, u0, 64, fineStep); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPinTConcurrentParareal(b *testing.B) {
	_, u0, _, fineSlice, coarseStep := benchmarkADRSetup()
	ctx := context.Background()
	cfg := ConcurrentPararealConfig{
		T0:               0.0,
		TEnd:             0.24,
		InitialState:     u0,
		NSlices:          16,
		Workers:          16,
		Tolerance:        1e-6,
		MaxIterations:    16,
		FinePropagator:   fineSlice,
		CoarsePropagator: coarseStep,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolvePararealConcurrent(ctx, cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPinTMGRITFCF(b *testing.B) {
	_, u0, fineStep, _, coarseStep := benchmarkADRSetup()
	ctx := context.Background()
	cfg := MGRITConfig{
		T0:               0.0,
		TEnd:             0.24,
		InitialState:     u0,
		NumFineSteps:     64,
		CoarseningFactor: 4,
		Relaxation:       RelaxFCF,
		Workers:          16,
		Tolerance:        1e-6,
		MaxIterations:    16,
		FinePropagator:   fineStep,
		CoarsePropagator: coarseStep,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveMGRITTwoLevel(ctx, cfg); err != nil {
			b.Fatal(err)
		}
	}
}
