package meanfield

import (
	"encoding/json"
	"testing"
)

func TestSolveMeanFieldEquilibriumPresets(t *testing.T) {
	cert, err := SolveMeanFieldEquilibrium(PresetMeanFieldSpec("certified_monotone_lasry_lions_damped", "mfg-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedMFGNashConverged || !cert.GateAllowed || !cert.LasryLionsMonotone {
		t.Fatalf("expected %s allowed, got %s (pk=%.4f res=%.2e diag=%s)",
			VerdictCertifiedMFGNashConverged, cert.Verdict, cert.PeakBinConcentration, cert.FinalL1Residual, cert.Diagnostic)
	}
	if cert.MassConservationMaxErr > 1e-9 {
		t.Fatalf("expected exact KFP mass conservation < 1e-9, got %.2e", cert.MassConservationMaxErr)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	warnRep, err := SolveMeanFieldEquilibrium(PresetMeanFieldSpec("high_congestion_slow_fixed_point_margin", "mfg-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != VerdictWarnCongestionSlowFP || !warnRep.GateAllowed {
		t.Fatalf("expected %s warn-allowed, got %s (pk=%.4f diag=%s)",
			VerdictWarnCongestionSlowFP, warnRep.Verdict, warnRep.PeakBinConcentration, warnRep.Diagnostic)
	}
	if _, jErr := json.Marshal(warnRep); jErr != nil {
		t.Fatalf("json.Marshal(warnRep): %v", jErr)
	}

	div, err := SolveMeanFieldEquilibrium(PresetMeanFieldSpec("unjittered_herd_synchronization_instability", "mfg-div"))
	if err != nil {
		t.Fatalf("diverged preset failed: %v", err)
	}
	if div.Verdict != VerdictDivergedHerdInstability || div.GateAllowed {
		t.Fatalf("expected %s blocked, got %s (pk=%.4f res=%.4e diag=%s)",
			VerdictDivergedHerdInstability, div.Verdict, div.PeakBinConcentration, div.FinalL1Residual, div.Diagnostic)
	}
	if _, jErr := json.Marshal(div); jErr != nil {
		t.Fatalf("json.Marshal(div): %v", jErr)
	}
}
