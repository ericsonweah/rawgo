package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
	"github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg"
	"github.com/ericsonweah/rawgo/primitives/levinu"
	"github.com/ericsonweah/rawgo/primitives/padbergrao"
)

func TestWave76MVCComposition(t *testing.T) {
	bundle, err := VerifyWave76Assurance(
		apostolicogiancarlo.PresetApostolicoGiancarloSpec("clean_host_kmod_table", "mvc-ag"),
		padbergrao.PresetPadbergRaoSpec("resilient_quorum_odd_cut", "mvc-pbr"),
		karpmillerrosenberg.PresetKarpMillerRosenbergSpec("unique_span_correlation", "mvc-kmr"),
		levinu.PresetLevinUSpec("convergent_logarithmic_sla_tail", "mvc-levinu"),
	)
	if err != nil {
		t.Fatalf("VerifyWave76Assurance failed: %v", err)
	}
	if bundle.HighestOrdinal != 528 || !bundle.AllPassed {
		t.Fatalf("expected HighestOrdinal=528 and AllPassed=true, got %+v", bundle)
	}
	if bundle.ApostolicoGiancarlo.PrimitiveOrdinal != 525 || bundle.PadbergRao.PrimitiveOrdinal != 526 ||
		bundle.KarpMillerRosenberg.PrimitiveOrdinal != 527 || bundle.LevinU.PrimitiveOrdinal != 528 {
		t.Fatalf("unexpected ordinals in Wave76AssuranceBundle: %+v", bundle)
	}
}
