package overholtprocess_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/overholtprocess"
)

func TestOverholtProcessPresetsAndOrdinal604(t *testing.T) {
	if overholtprocess.PrimitiveOrdinal != 604 {
		t.Fatalf("expected PrimitiveOrdinal 604, got %d", overholtprocess.PrimitiveOrdinal)
	}

	eq, err := overholtprocess.SolveOverholtProcess(overholtprocess.PresetOverholtProcessSpec("overholt_v_equilibrium", "ovp-eq"))
	if err != nil {
		t.Fatalf("SolveOverholtProcess(eq): %v", err)
	}
	if eq.Verdict != "OVERHOLT_V_EQUILIBRIUM" || !eq.GateOverholtProcessSafe || !eq.HigherOrderKernelVerified || !eq.TwoDimTriangleOracleOK || !eq.SubPicodollarPrecisionOK || eq.MinGainVsAitken < 1e4 {
		t.Fatalf("unexpected equilibrium report: %+v", eq)
	}

	warn, err := overholtprocess.SolveOverholtProcess(overholtprocess.PresetOverholtProcessSpec("overholt_v_drift_warn", "ovp-warn"))
	if err != nil || warn.Verdict != "OVERHOLT_V_DRIFT_WARN" || warn.GateOverholtProcessSafe || !warn.SubPicodollarPrecisionOK {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := overholtprocess.SolveOverholtProcess(overholtprocess.PresetOverholtProcessSpec("overholt_v_budget_breach", "ovp-breach"))
	if err != nil || breach.Verdict != "OVERHOLT_V_BUDGET_BREACH" || breach.GateOverholtProcessSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestOverholtProcessNonlinearCosineAndExpFixedPoints(t *testing.T) {
	// Classic Dottie number: x_{n+1} = cos(x_n), x* = 0.7390851332151607 (oscillatory lambda = -sin(x*) ~ -0.6736)
	const dottie = 0.73908513321516064166
	seq := make([]float64, 14)
	x := 0.5
	for i := range seq {
		seq[i] = x
		x = math.Cos(x)
	}
	est, ord, err := overholtprocess.ExtrapolateOverholtV(seq)
	if err != nil {
		t.Fatalf("ExtrapolateOverholtV(Dottie): %v", err)
	}
	if ord < 5 || math.Abs(est-dottie) > 1e-12 {
		t.Fatalf("expected Dottie fixed point < 1e-12 error in 14 iterates, got est=%.16f err=%.3e ord=%d", est, math.Abs(est-dottie), ord)
	}
}
