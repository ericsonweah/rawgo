package parareal

import "testing"

func TestViscousHeatPararealSuperlinearContractionAndExactTermination(t *testing.T) {
	res, err := Solve(BuildViscousHeatPararealBenchmark())
	if err != nil {
		t.Fatalf("Solve ViscousHeatParareal failed: %v", err)
	}
	if !res.SuperlinearDefectContractionVerified ||
		!res.ExactFiniteStepTerminationAtKeqPVerified ||
		!res.ParallelFineSliceDeterminismVerified ||
		!res.AnalyticalReferenceErrorVerified {
		t.Fatalf("expected all Parareal certificates verified, got %+v", res)
	}
	if res.ConvergedIterations >= res.NumSlicesP || res.IdealParallelSpeedupFactor <= 1.2 {
		t.Fatalf("expected k=%d << P=%d and speedup=%.2f > 1.2",
			res.ConvergedIterations, res.NumSlicesP, res.IdealParallelSpeedupFactor)
	}
}

func TestNonlinearStuartLandauOscillatorFiniteTermination(t *testing.T) {
	res, err := Solve(BuildNonlinearOscillatorFiniteTerminationBenchmark())
	if err != nil {
		t.Fatalf("Solve NonlinearOscillator Parareal failed: %v", err)
	}
	if !res.SuperlinearDefectContractionVerified ||
		!res.ExactFiniteStepTerminationAtKeqPVerified ||
		!res.ParallelFineSliceDeterminismVerified ||
		!res.AnalyticalReferenceErrorVerified {
		t.Fatalf("expected all nonlinear oscillator Parareal certificates verified, got %+v", res)
	}
	if res.TerminationAtPErrorLInf != 0.0 {
		t.Fatalf("expected bitwise 0.0 exact termination at k=P, got %.3e", res.TerminationAtPErrorLInf)
	}
}
