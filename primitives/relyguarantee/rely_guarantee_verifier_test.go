package relyguarantee

import "testing"

func TestVerifyConcurrentMigrationInterference(t *testing.T) {
	okRep, err := VerifyConcurrentMigrationInterference(RelyGuaranteeSpec{
		ChoreographyName: "prod-expand-contract",
		Preset:           "expand_contract_fenced_non_interference",
	})
	if err != nil {
		t.Fatalf("expand_contract_fenced_non_interference failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_NON_INTERFERING_COMPOSITION" || !okRep.GatePassed || !okRep.AllPairsNonInterfering || !okRep.AllPrePostStable || !okRep.CKAExchangeLawVerified {
		t.Fatalf("expected CERTIFIED_NON_INTERFERING_COMPOSITION, got %+v", okRep)
	}

	interfRep, err := VerifyConcurrentMigrationInterference(RelyGuaranteeSpec{
		ChoreographyName: "premature-column-drop",
		Preset:           "destructive_column_drop_mid_cutover",
	})
	if err != nil {
		t.Fatalf("destructive_column_drop_mid_cutover failed: %v", err)
	}
	if interfRep.Verdict != "BLOCKED_RELY_GUARANTEE_INTERFERENCE" || interfRep.AllPairsNonInterfering || interfRep.GatePassed {
		t.Fatalf("expected BLOCKED_RELY_GUARANTEE_INTERFERENCE, got %+v", interfRep)
	}

	instabRep, err := VerifyConcurrentMigrationInterference(RelyGuaranteeSpec{
		ChoreographyName: "scale-to-zero-instability",
		Preset:           "unstabilized_autoscaler_scale_to_zero",
	})
	if err != nil {
		t.Fatalf("unstabilized_autoscaler_scale_to_zero failed: %v", err)
	}
	if instabRep.Verdict != "BLOCKED_INVARIANT_INSTABILITY" || instabRep.AllPrePostStable || instabRep.GatePassed {
		t.Fatalf("expected BLOCKED_INVARIANT_INSTABILITY, got %+v", instabRep)
	}
}
