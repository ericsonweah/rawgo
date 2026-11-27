package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/beliefprop"
	"github.com/ericsonweah/rawgo/primitives/cvares"
	"github.com/ericsonweah/rawgo/primitives/meanfield"
	"github.com/ericsonweah/rawgo/primitives/sncbounds"
)

func TestWave29MVCComposition(t *testing.T) {
	bundle, err := VerifyWave29Assurance(
		meanfield.PresetMeanFieldSpec("certified_monotone_lasry_lions_damped", "mvc-mfg"),
		sncbounds.PresetSNCSpec("certified_subgaussian_mgf_sla_envelope", "mvc-snc"),
		beliefprop.PresetFactorGraphSpec("single_root_cause_isolated_bethe", "mvc-bp"),
		cvares.PresetCVaRPlanningSpec("certified_coherent_cvar_hedged_commitment", "mvc-cvar"),
	)
	if err != nil {
		t.Fatalf("VerifyWave29Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got mfg=%s snc=%s bp=%s cvar=%s",
			bundle.MeanField.Verdict, bundle.SNCBounds.Verdict, bundle.BeliefProp.Verdict, bundle.CVaRES.Verdict)
	}
}
