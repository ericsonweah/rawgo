package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
	"github.com/ericsonweah/rawgo/primitives/shubertpiyavskii"
	"github.com/ericsonweah/rawgo/primitives/tfqmr"
)

func TestWave48MVCComposition(t *testing.T) {
	bundle, err := VerifyWave48Assurance(
		kosarajuscc.PresetKosarajuSCCSpec("certified_kosaraju_acyclic_boot_dag", "mvc-kosarajuscc"),
		jarvismarch.PresetJarvisMarchSpec("certified_jarvis_giftwrap_compact_cloud", "mvc-jarvismarch"),
		tfqmr.PresetTFQMRSpec("certified_tfqmr_nonsymmetric_advection_converged", "mvc-tfqmr"),
		shubertpiyavskii.PresetShubertPiyavskiiSpec("certified_shubert_global_multimodal_optimal", "mvc-shubertpiyavskii"),
	)
	if err != nil {
		t.Fatalf("VerifyWave48Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
