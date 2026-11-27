package conjugategrad

import "testing"

func TestConjugateGradPresetsAndKrylovInvariants(t *testing.T) {
	okRep, err := SolveConjugateGradKrylov(PresetConjugateGradSpec("certified_pcg_krylov_well_conditioned", "test-pcg-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_PCG_KRYLOV_CONVERGED" || !okRep.GateConverged || !okRep.SymmetricPositiveDefiniteOK || !okRep.KrylovAConjugacyVerified || !okRep.ResidualConvergedOK {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := SolveConjugateGradKrylov(PresetConjugateGradSpec("ill_conditioned_stiff_coupling_warn", "test-pcg-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_CONDITION_NUMBER_ELEVATED" || !warnRep.GateConverged || !warnRep.SymmetricPositiveDefiniteOK {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := SolveConjugateGradKrylov(PresetConjugateGradSpec("indefinite_negative_feedback_curvature_breach", "test-pcg-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_NON_SPD_CURVATURE_BREACH" || brkRep.GateConverged || brkRep.SymmetricPositiveDefiniteOK {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
