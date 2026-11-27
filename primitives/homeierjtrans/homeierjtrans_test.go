package homeierjtrans

import (
	"math"
	"testing"
)

func TestPresetsAndSchemaV102Readiness(t *testing.T) {
	eq, err := SolveHomeierJ(PresetHomeierJSpec("homeier_j_schema_v102_equilibrium", "test-eq"))
	if err != nil {
		t.Fatalf("equilibrium preset failed: %v", err)
	}
	if !eq.GateHomeierJSafe || !eq.SchemaV102Ready || eq.Verdict != VerdictHomeierJEquilibrium || eq.PrimitiveOrdinal != 616 {
		t.Fatalf("unexpected equilibrium report: %+v", eq)
	}
	if eq.AbsoluteErrorUSD > 1e-9 || eq.PrecisionGainOverRaw < 1e8 || !eq.DividedDiffKernelOK {
		t.Fatalf("expected sub-nanodollar precision & >1e8x gain, got %+v", eq)
	}

	warnRep, err := SolveHomeierJ(PresetHomeierJSpec("margin_homeier_j_drift_warn", "test-warn"))
	if err != nil || warnRep.Verdict != VerdictHomeierJDriftWarn || warnRep.GateHomeierJSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	breach, err := SolveHomeierJ(PresetHomeierJSpec("overcap_homeier_j_budget_breach", "test-breach"))
	if err != nil || breach.Verdict != VerdictHomeierJBudgetBreach || breach.GateHomeierJSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestMonotoneBaselSeriesLogarithmicAcceleration(t *testing.T) {
	// Monotone Basel series sum_{m=1}^16 1/m^2 = pi^2 / 6 (where Wynn's epsilon stagnates)
	exact := (math.Pi * math.Pi) / 6.0
	const n = 16
	ps := make([]float64, n)
	acc := 0.0
	for m := 1; m <= n; m++ {
		acc += 1.0 / float64(m*m)
		ps[m-1] = acc
	}
	est, err := HomeierJTransform(ps, 6, 1.0, "v_aitken")
	if err != nil {
		t.Fatalf("HomeierJTransform(Basel): %v", err)
	}
	if diff := math.Abs(est - exact); diff > 1e-7 {
		t.Fatalf("expected Basel error < 1e-7, got %e (est=%0.12f want=%0.12f)", diff, est, exact)
	}
}
