package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/brezinshanks"
	"github.com/ericsonweah/rawgo/primitives/galilamir"
	"github.com/ericsonweah/rawgo/primitives/kolpakovruns"
	"github.com/ericsonweah/rawgo/primitives/mkmflow"
)

func TestWave82MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave82Assurance(
		galilamir.PresetGalilAmirSpec("clean_witness_duel_lsm", "mvc-gam-549"),
		mkmflow.PresetMKMFlowSpec("mkm_potential_fabric_optimal", "mvc-mkm-550"),
		kolpakovruns.PresetKolpakovRunsSpec("clean_aperiodic_gapped_traces", "mvc-klr-551"),
		brezinshanks.PresetBrezinShanksSpec("theta_lozenge_equilibrium", "mvc-bzs-552"),
	)
	if err != nil {
		t.Fatalf("VerifyWave82Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.Includes550Milestone || bundle.HighestOrdinal != 552 {
		t.Fatalf("unexpected Wave 82 bundle: %+v", bundle)
	}
}
