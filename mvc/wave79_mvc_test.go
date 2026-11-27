package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
	"github.com/ericsonweah/rawgo/primitives/franeksmyth"
	"github.com/ericsonweah/rawgo/primitives/homeier"
	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
)

func TestWave79MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave79Assurance(
		crochemoreriposta.PresetCrochemoreRipostaSpec("clean_apparmor_lsm_stream", "mvc-crp-537"),
		orlinmaxflow.PresetOrlinMaxFlowSpec("compact_abundant_fabric", "mvc-orl-538"),
		franeksmyth.PresetFranekSmythSpec("clean_subcubic_spans", "mvc-fsm-539"),
		homeier.PresetHomeierSpec("homeier_j_horizon_equilibrium", "mvc-hmr-540"),
	)
	if err != nil {
		t.Fatalf("VerifyWave79Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 540 {
		t.Fatalf("unexpected Wave 79 540th-milestone bundle: %+v", bundle)
	}
}
