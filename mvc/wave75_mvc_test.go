package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
	"github.com/ericsonweah/rawgo/primitives/jeuring"
	"github.com/ericsonweah/rawgo/primitives/tunedbm"
	"github.com/ericsonweah/rawgo/primitives/wynnepsilon"
)

func TestWave75MVCComposition(t *testing.T) {
	bundle, err := VerifyWave75Assurance(
		tunedbm.PresetTunedBMSpec("clean_elf_fleet", "mvc-tunedbm"),
		gabowmincut.PresetGabowMinCutSpec("hypercube_redundant_backbone", "mvc-gabow"),
		jeuring.PresetJeuringSpec("acyclic_trace_pipeline", "mvc-jeuring"),
		wynnepsilon.PresetWynnEpsilonSpec("convergent_sla_tail_forecast", "mvc-wynn"),
	)
	if err != nil {
		t.Fatalf("VerifyWave75Assurance failed: %v", err)
	}
	if bundle.HighestOrdinal != 524 || !bundle.AllPassed {
		t.Fatalf("expected HighestOrdinal=524 and AllPassed=true, got %+v", bundle)
	}
	if bundle.TunedBM.PrimitiveOrdinal != 521 || bundle.GabowMinCut.PrimitiveOrdinal != 522 ||
		bundle.Jeuring.PrimitiveOrdinal != 523 || bundle.WynnEpsilon.PrimitiveOrdinal != 524 {
		t.Fatalf("unexpected primitive ordinals in Wave75AssuranceBundle: %+v", bundle)
	}
}
