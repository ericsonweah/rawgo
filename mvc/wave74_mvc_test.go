package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/bulirschstoer"
	"github.com/ericsonweah/rawgo/primitives/matula"
	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
	"github.com/ericsonweah/rawgo/primitives/shiloachvishkin"
)

func TestWave74MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave74Assurance(
		reversecolussi.PresetReverseColussiSpec("certified_reversecolussi_clean", "mvc-517"),
		matula.PresetMatulaSpec("certified_matula_resilient", "mvc-518"),
		shiloachvishkin.PresetShiloachVishkinSpec("certified_shiloach_clean", "mvc-519"),
		bulirschstoer.PresetBulirschStoerSpec("certified_bulirsch_optimal", "mvc-520"),
	)
	if err != nil {
		t.Fatalf("VerifyWave74Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 520 {
		t.Fatalf("unexpected Wave 74 MVC bundle: %+v", bundle)
	}
}
