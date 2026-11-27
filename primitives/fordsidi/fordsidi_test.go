package fordsidi_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/fordsidi"
)

func TestFordSidiExactKernelOracleAndBaselPrecision(t *testing.T) {
	if fordsidi.PrimitiveOrdinal != 596 {
		t.Fatalf("expected PrimitiveOrdinal=596, got %d", fordsidi.PrimitiveOrdinal)
	}

	eq, err := fordsidi.SolveFordSidi(fordsidi.PresetFordSidiSpec("ford_sidi_psi_equilibrium", "fs-eq"))
	if err != nil {
		t.Fatalf("SolveFordSidi(equilibrium): %v", err)
	}
	if !eq.ExactKernelAnnihilationOK || !eq.BorderedGaussianOracleOK || !eq.SubNanodollarPrecisionOK || !eq.GateFordSidiSafe {
		t.Fatalf("expected all Ford-Sidi mathematical invariants true, got %+v", eq)
	}
	if eq.MaxExtrapolatedErrorUSD >= 1e-9 || eq.MinAccelerationGain < 1e10 {
		t.Fatalf("expected < 1e-9 nanodollar error and > 1e10x gain, got maxErr=%e minGain=%e",
			eq.MaxExtrapolatedErrorUSD, eq.MinAccelerationGain)
	}
	if eq.Verdict != "FORD_SIDI_PSI_EQUILIBRIUM" {
		t.Fatalf("expected FORD_SIDI_PSI_EQUILIBRIUM, got %s", eq.Verdict)
	}

	warn, err := fordsidi.SolveFordSidi(fordsidi.PresetFordSidiSpec("ford_sidi_psi_drift_warn", "fs-warn"))
	if err != nil || !warn.GateFordSidiSafe || warn.Verdict != "FORD_SIDI_PSI_DRIFT_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := fordsidi.SolveFordSidi(fordsidi.PresetFordSidiSpec("ford_sidi_psi_budget_breach", "fs-breach"))
	if err != nil || breach.GateFordSidiSafe || breach.Verdict != "FORD_SIDI_PSI_BUDGET_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
