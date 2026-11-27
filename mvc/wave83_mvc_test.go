package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
	"github.com/ericsonweah/rawgo/primitives/lubkinw"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzruns"
	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
)

func TestWave83MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave83Assurance(
		vishkinwitness.PresetVishkinWitnessSpec("clean_deterministic_sample_lsm", "mvc-vkw-553"),
		karzanovflow.PresetKarzanovFlowSpec("karzanov_wave_fabric_optimal", "mvc-krz-554"),
		mainlorentzruns.PresetMainLorentzRunsSpec("clean_squarefree_thuemorse", "mvc-mlr-555"),
		lubkinw.PresetLubkinWSpec("lubkin_w_horizon_equilibrium", "mvc-lbw-556"),
	)
	if err != nil {
		t.Fatalf("VerifyWave83Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 556 {
		t.Fatalf("unexpected Wave 83 bundle: %+v", bundle)
	}
}
