package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/byzquorum"
	"github.com/ericsonweah/rawgo/primitives/conformal"
	"github.com/ericsonweah/rawgo/primitives/dpor"
	"github.com/ericsonweah/rawgo/primitives/farkasdual"
)

func TestWave26MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave26Assurance(
		byzquorum.PresetAsymmetricQuorumSpec("certified_multi_region_b3_quorum", "mvc-b3"),
		dpor.PresetConcurrencySpec("fenced_linearizable_cache_protocol", "mvc-dpor"),
		conformal.PresetConformalSpec("exchangeable_stationary_sla_stream", "mvc-conf"),
		farkasdual.PresetQuotaLPSpec("certified_balanced_quota_envelope", "mvc-farkas"),
	)
	if err != nil {
		t.Fatalf("VerifyWave26Assurance failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected all 4 Wave 26 gates passed, got bq=%s dp=%s cf=%s fk=%s",
			okBundle.ByzQuorum.Verdict, okBundle.DPOR.Verdict, okBundle.Conformal.Verdict, okBundle.FarkasDual.Verdict)
	}

	failBundle, err := VerifyWave26Assurance(
		byzquorum.PresetAsymmetricQuorumSpec("split_brain_disjoint_trust_cliques", "mvc-b3-fail"),
		dpor.PresetConcurrencySpec("read_populate_stale_cache_anomaly", "mvc-dpor-fail"),
		conformal.PresetConformalSpec("abrupt_adversarial_regime_collapse", "mvc-conf-fail"),
		farkasdual.PresetQuotaLPSpec("contradictory_sla_farkas_infeasible", "mvc-farkas-fail"),
	)
	if err != nil {
		t.Fatalf("VerifyWave26Assurance fail bundle erred: %v", err)
	}
	if failBundle.AllPassed || failBundle.ByzQuorum.GateAllowed || failBundle.DPOR.GatePassed || failBundle.Conformal.GateHealthy || failBundle.FarkasDual.GatePassed {
		t.Fatalf("expected all 4 fault drills rejected")
	}
}
