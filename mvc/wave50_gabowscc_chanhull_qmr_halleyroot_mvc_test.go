package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/chanhull"
	"github.com/ericsonweah/rawgo/primitives/gabowscc"
	"github.com/ericsonweah/rawgo/primitives/halleyroot"
	"github.com/ericsonweah/rawgo/primitives/qmr"
)

func TestWave50MVCComposition(t *testing.T) {
	bundle, err := VerifyWave50Assurance(
		gabowscc.PresetGabowSCCSpec("certified_gabow_twostack_acyclic_dag", "mvc-gabowscc"),
		chanhull.PresetChanHullSpec("certified_chan_shattered_subhull_safe", "mvc-chanhull"),
		qmr.PresetQMRSpec("certified_qmr_bilanczos_quasiminimal_converged", "mvc-qmr"),
		halleyroot.PresetHalleyRootSpec("certified_halley_cubic_rational_optimal", "mvc-halleyroot"),
	)
	if err != nil {
		t.Fatalf("VerifyWave50Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
