package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/branchbound"
	"github.com/ericsonweah/rawgo/primitives/pontryagin"
	"github.com/ericsonweah/rawgo/primitives/steinvariational"
	"github.com/ericsonweah/rawgo/primitives/viterbihmm"
)

func TestWave35MVCComposition(t *testing.T) {
	bundle, err := VerifyWave35Assurance(
		branchbound.PresetBranchBoundSpec("certified_zero_gap_anti_affinity_milp", "mvc-bnb-v39"),
		pontryagin.PresetPontryaginSpec("certified_pontryagin_prewarm_tpbvp", "mvc-pmp-v39"),
		steinvariational.PresetSteinVariationalSpec("certified_bimodal_svgd_posterior_safe", "mvc-svg-v39"),
		viterbihmm.PresetViterbiHMMSpec("certified_nominal_transient_jitter_filtered", "mvc-vhm-v39"),
	)
	if err != nil {
		t.Fatalf("VerifyWave35Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got bnb=%s pmp=%s svg=%s vhm=%s",
			bundle.BranchBound.Verdict, bundle.Pontryagin.Verdict, bundle.SteinVariational.Verdict, bundle.ViterbiHMM.Verdict)
	}
}
