package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/borwein"
	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
	"github.com/ericsonweah/rawgo/primitives/colussigalil"
	"github.com/ericsonweah/rawgo/primitives/smythrun"
)

func TestWave78MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave78Assurance(
		colussigalil.PresetColussiGalilSpec("clean_seccomp_bpf_audit", "mvc-cgl-533"),
		cherkasskygoldberg.PresetCherkasskyGoldbergSpec("resilient_anycast_mesh", "mvc-chg-534"),
		smythrun.PresetSmythRunSpec("clean_aperiodic_span_trace", "mvc-smr-535"),
		borwein.PresetBorweinSpec("chebyshev_rebate_equilibrium", "mvc-brw-536"),
	)
	if err != nil {
		t.Fatalf("VerifyWave78Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 536 {
		t.Fatalf("unexpected Wave 78 bundle: %+v", bundle)
	}
}
