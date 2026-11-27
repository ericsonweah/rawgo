package gcr

import "testing"

func TestScanGCRPresets(t *testing.T) {
	okRep, err := ScanGCR(PresetGCRSpec("certified_gcr_eisenstat_ata_ortho_optimal", "prod-gcr"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GCR_ATA_ORTHOGONAL_CONVERGED" || !okRep.GateGCRSafe || !okRep.ATAOrthogonalityVerified || !okRep.MonotoneResidualVerified || !okRep.ResidualConvergedOK {
		t.Fatalf("expected CERTIFIED_GCR_ATA_ORTHOGONAL_CONVERGED, got %+v", okRep)
	}

	warnRep, err := ScanGCR(PresetGCRSpec("high_skew_truncated_gcrm_near_cap_warn", "warn-gcr"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_GCR_NONNORMAL_SKEW_NEAR_CAP" || !warnRep.GateGCRSafe || !warnRep.ResidualConvergedOK {
		t.Fatalf("expected WARN_GCR_NONNORMAL_SKEW_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := ScanGCR(PresetGCRSpec("indefinite_zero_ap_breakdown_or_stagnation_breach", "breach-gcr"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_GCR_SKEW_STAGNATION_BREACH" || brkRep.GateGCRSafe {
		t.Fatalf("expected VIOLATED_GCR_SKEW_STAGNATION_BREACH, got %+v", brkRep)
	}
}
