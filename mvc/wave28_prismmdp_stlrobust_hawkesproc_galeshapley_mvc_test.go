package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/galeshapley"
	"github.com/ericsonweah/rawgo/primitives/hawkesproc"
	"github.com/ericsonweah/rawgo/primitives/prismmdp"
	"github.com/ericsonweah/rawgo/primitives/stlrobust"
)

func TestWave28MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave28Assurance(
		prismmdp.PresetMDPSpec("certified_multi_az_quorum_failover_mdp", "mvc-mdp"),
		stlrobust.PresetSTLSpec("certified_wide_robustness_sla_trace", "mvc-stl"),
		hawkesproc.PresetHawkesSpec("subcritical_damped_backoff_mesh", "mvc-hawkes"),
		galeshapley.PresetStableMatchingSpec("certified_workload_optimal_stable_placement", "mvc-gs"),
	)
	if err != nil {
		t.Fatalf("VerifyWave28Assurance failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected all 4 Wave 28 gates passed, got mdp=%s stl=%s hk=%s gs=%s",
			okBundle.PRISMMDP.Verdict, okBundle.STLRobust.Verdict, okBundle.HawkesProc.Verdict, okBundle.GaleShapley.Verdict)
	}

	failBundle, err := VerifyWave28Assurance(
		prismmdp.PresetMDPSpec("violated_unhedged_cascading_timeout_mdp", "mvc-mdp-fail"),
		stlrobust.PresetSTLSpec("violated_unrecovered_latency_burst_until", "mvc-stl-fail"),
		hawkesproc.PresetHawkesSpec("supercritical_retry_storm_explosion", "mvc-hawkes-fail"),
		galeshapley.PresetStableMatchingSpec("greedy_fifo_blocking_pair_instability", "mvc-gs-fail"),
	)
	if err != nil {
		t.Fatalf("VerifyWave28Assurance fail bundle erred: %v", err)
	}
	if failBundle.AllPassed || failBundle.PRISMMDP.GateAllowed || failBundle.STLRobust.GateHealthy || failBundle.HawkesProc.GateHealthy || failBundle.GaleShapley.GateStable {
		t.Fatalf("expected all 4 fault drills rejected")
	}
}
