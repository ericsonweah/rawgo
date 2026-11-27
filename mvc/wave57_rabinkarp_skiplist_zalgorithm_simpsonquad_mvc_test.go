package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
	"github.com/ericsonweah/rawgo/primitives/simpsonquad"
	"github.com/ericsonweah/rawgo/primitives/skiplist"
	"github.com/ericsonweah/rawgo/primitives/zalgorithm"
)

func TestWave57MVCComposition(t *testing.T) {
	bundle, err := VerifyWave57Assurance(
		rabinkarp.PresetRabinKarpSpec("certified_rabin_karp_rolling_stream_clean", "mvc-rabinkarp"),
		skiplist.PresetSkipListSpec("certified_skiplist_pugh_express_lanes_optimal", "mvc-skiplist"),
		zalgorithm.PresetZAlgorithmSpec("certified_gusfield_zbox_motif_clean", "mvc-zalgorithm"),
		simpsonquad.PresetSimpsonQuadSpec("certified_lyness_adaptive_simpson_optimal", "mvc-simpsonquad"),
	)
	if err != nil {
		t.Fatalf("VerifyWave57Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.RabinKarp.RollingHornerExactOK || !bundle.SkipList.ExpressSpeedupVerified || !bundle.ZAlgorithm.ZArrayExactVerified || !bundle.SimpsonQuad.AdaptiveMeshGainVerified {
		t.Fatalf("expected all Wave 57 mathematical invariants verified, got rk=%+v sk=%+v za=%+v sq=%+v",
			bundle.RabinKarp, bundle.SkipList, bundle.ZAlgorithm, bundle.SimpsonQuad)
	}
}
