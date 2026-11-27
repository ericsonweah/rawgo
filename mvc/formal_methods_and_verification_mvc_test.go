// Domain MVC Verification Suite: Formal Methods, Dependent/Homotopy/Linear Type Kernels, Hybrid Control, Sheaf Cohomology & Stochastic Games.
package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/beliefprop"
	"github.com/ericsonweah/rawgo/primitives/blackwell"
	"github.com/ericsonweah/rawgo/primitives/byzquorum"
	"github.com/ericsonweah/rawgo/primitives/cegar"
	"github.com/ericsonweah/rawgo/primitives/cfrregret"
	"github.com/ericsonweah/rawgo/primitives/cmdp"
	"github.com/ericsonweah/rawgo/primitives/conformal"
	"github.com/ericsonweah/rawgo/primitives/convexhull"
	"github.com/ericsonweah/rawgo/primitives/corecoalition"
	"github.com/ericsonweah/rawgo/primitives/cvares"
	"github.com/ericsonweah/rawgo/primitives/dpor"
	"github.com/ericsonweah/rawgo/primitives/driftpenalty"
	"github.com/ericsonweah/rawgo/primitives/eprocess"
	"github.com/ericsonweah/rawgo/primitives/farkasdual"
	"github.com/ericsonweah/rawgo/primitives/galeshapley"
	"github.com/ericsonweah/rawgo/primitives/hawkesproc"
	"github.com/ericsonweah/rawgo/primitives/hjireach"
	"github.com/ericsonweah/rawgo/primitives/intervalode"
	"github.com/ericsonweah/rawgo/primitives/maxplus"
	"github.com/ericsonweah/rawgo/primitives/meanfield"
	"github.com/ericsonweah/rawgo/primitives/meanpayoff"
	"github.com/ericsonweah/rawgo/primitives/mirrorprox"
	"github.com/ericsonweah/rawgo/primitives/paritygame"
	"github.com/ericsonweah/rawgo/primitives/pomdp"
	"github.com/ericsonweah/rawgo/primitives/prismmdp"
	"github.com/ericsonweah/rawgo/primitives/ramadge"
	"github.com/ericsonweah/rawgo/primitives/relalg"
	"github.com/ericsonweah/rawgo/primitives/roughpath"
	"github.com/ericsonweah/rawgo/primitives/sdfdataflow"
	"github.com/ericsonweah/rawgo/primitives/sncbounds"
	"github.com/ericsonweah/rawgo/primitives/sosprog"
	"github.com/ericsonweah/rawgo/primitives/stlrobust"
	"github.com/ericsonweah/rawgo/primitives/submodular"
	"github.com/ericsonweah/rawgo/primitives/vcgmech"
	"github.com/ericsonweah/rawgo/primitives/wassersteindro"
	"github.com/ericsonweah/rawgo/primitives/zonotope"
)

func TestWave25MVCComposition(t *testing.T) {
	bundle, err := VerifyWave25Assurance(
		relalg.PresetRewriteSpec("certified_zero_downtime_view_rewrite", "mvc-relalg"),
		hjireach.PresetHostHJISpec("certified_backward_safe_canary", "mvc-hji", 0),
		roughpath.PresetSignatureSpec("stationary_reparameterized_baseline", "mvc-roughpath", 0),
		vcgmech.PresetClearingSpec("certified_clarke_pivot_burst_clearing", "mvc-vcg"),
	)
	if err != nil {
		t.Fatalf("VerifyWave25Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected all 4 Wave 25 gates passed, got rel=%s hji=%s rp=%s vcg=%s",
			bundle.RelAlg.Verdict, bundle.HJIReach.Verdict, bundle.RoughPath.Verdict, bundle.VCGMech.Verdict)
	}

	failBundle, err := VerifyWave25Assurance(
		relalg.PresetRewriteSpec("join_cartesian_drift_rewrite", "mvc-relalg-fail"),
		hjireach.PresetHostHJISpec("unavoidable_adversarial_reach_breach", "mvc-hji-fail", 0),
		roughpath.PresetSignatureSpec("cascading_tensor_regime_break", "mvc-rp-fail", 0),
		vcgmech.PresetClearingSpec("first_price_strategic_shade_exploit", "mvc-vcg-fail"),
	)
	if err != nil {
		t.Fatalf("VerifyWave25Assurance failure drills erred: %v", err)
	}
	if failBundle.AllPassed || failBundle.RelAlg.GatePassed || failBundle.HJIReach.GateAllowed || failBundle.RoughPath.GateHealthy || failBundle.VCGMech.GatePassed {
		t.Fatalf("expected all 4 fault drills rejected")
	}
}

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

func TestWave27MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave27Assurance(
		ramadge.PresetPlantSpec("certified_controllable_canary_supervisor", "mvc-ramadge"),
		sosprog.PresetBarrierPolynomialSpec("certified_sos_gram_psd_barrier", "mvc-sos"),
		eprocess.PresetEProcessSpec("null_safe_optional_stopping_canary", "mvc-eprocess"),
		corecoalition.PresetCooperativeCostSpec("certified_submodular_core_nucleolus", "mvc-coalition"),
	)
	if err != nil {
		t.Fatalf("VerifyWave27Assurance failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected all 4 Wave 27 gates passed, got rw=%s sos=%s ep=%s cc=%s",
			okBundle.Ramadge.Verdict, okBundle.SOSProg.Verdict, okBundle.EProcess.Verdict, okBundle.CoreCoalition.Verdict)
	}

	failBundle, err := VerifyWave27Assurance(
		ramadge.PresetPlantSpec("uncontrollable_cascade_unpreventable", "mvc-ramadge-fail"),
		sosprog.PresetBarrierPolynomialSpec("indefinite_thermal_runaway_counterexample", "mvc-sos-fail"),
		eprocess.PresetEProcessSpec("ville_threshold_crossed_canary_regression", "mvc-eprocess-fail"),
		corecoalition.PresetCooperativeCostSpec("blocking_subcoalition_defection_subsidy", "mvc-coalition-fail"),
	)
	if err != nil {
		t.Fatalf("VerifyWave27Assurance fail bundle erred: %v", err)
	}
	if failBundle.AllPassed || failBundle.Ramadge.GateAllowed || failBundle.SOSProg.GateCertified || failBundle.EProcess.GateHealthy || failBundle.CoreCoalition.GateStable {
		t.Fatalf("expected all 4 fault drills rejected")
	}
}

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

func TestWave29MVCComposition(t *testing.T) {
	bundle, err := VerifyWave29Assurance(
		meanfield.PresetMeanFieldSpec("certified_monotone_lasry_lions_damped", "mvc-mfg"),
		sncbounds.PresetSNCSpec("certified_subgaussian_mgf_sla_envelope", "mvc-snc"),
		beliefprop.PresetFactorGraphSpec("single_root_cause_isolated_bethe", "mvc-bp"),
		cvares.PresetCVaRPlanningSpec("certified_coherent_cvar_hedged_commitment", "mvc-cvar"),
	)
	if err != nil {
		t.Fatalf("VerifyWave29Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got mfg=%s snc=%s bp=%s cvar=%s",
			bundle.MeanField.Verdict, bundle.SNCBounds.Verdict, bundle.BeliefProp.Verdict, bundle.CVaRES.Verdict)
	}
}

func TestWave30MVCComposition(t *testing.T) {
	bundle, err := VerifyWave30Assurance(
		zonotope.PresetZonotopeSpec("certified_damped_host_zonotope_tube", "mvc-zono"),
		pomdp.PresetPOMDPSpec("certified_high_confidence_canary_promote", "mvc-pomdp"),
		wassersteindro.PresetWassersteinDROSpec("certified_kantorovich_ball_hedged", "mvc-dro"),
		submodular.PresetSubmodularSpec("certified_lazy_greedy_high_coverage", "mvc-submod"),
	)
	if err != nil {
		t.Fatalf("VerifyWave30Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got zono=%s pomdp=%s dro=%s submod=%s",
			bundle.Zonotope.Verdict, bundle.POMDP.Verdict, bundle.WassersteinDRO.Verdict, bundle.Submodular.Verdict)
	}
}

func TestWave31MVCComposition(t *testing.T) {
	bundle, err := VerifyWave31Assurance(
		maxplus.PresetMaxPlusSpec("certified_sub_sla_tropical_pipeline", "mvc-maxplus"),
		cmdp.PresetCMDPSpec("certified_slater_interior_cmdp_policy", "mvc-cmdp"),
		cegar.PresetCEGARSpec("certified_fenced_epoch_cegar_inductive", "mvc-cegar"),
		mirrorprox.PresetMirrorProxSpec("certified_kl_simplex_minimax_equilibrium", "mvc-mirrorprox"),
	)
	if err != nil {
		t.Fatalf("VerifyWave31Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got maxplus=%s cmdp=%s cegar=%s mirrorprox=%s",
			bundle.MaxPlus.Verdict, bundle.CMDP.Verdict, bundle.CEGAR.Verdict, bundle.MirrorProx.Verdict)
	}
}

func TestWave32MVCComposition(t *testing.T) {
	bundle, err := VerifyWave32Assurance(
		driftpenalty.PresetDriftPenaltySpec("certified_slater_lyapunov_v_balanced", "mvc-dpp"),
		paritygame.PresetParityGameSpec("certified_omega_liveness_winning_controller", "mvc-pg"),
		cfrregret.PresetCFRRegretSpec("certified_honeytoken_cfr_nash_shield", "mvc-cfr"),
		sdfdataflow.PresetSDFDataflowSpec("certified_consistent_pass_bounded_buffers", "mvc-sdf"),
	)
	if err != nil {
		t.Fatalf("VerifyWave32Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave33MVCComposition(t *testing.T) {
	bundle, err := VerifyWave33Assurance(
		meanpayoff.PresetMeanPayoffSpec("certified_zwick_paterson_throughput_floor", "mvc-mpg"),
		intervalode.PresetIntervalODESpec("certified_lohner_qr_thermal_safe_tube", "mvc-ode"),
		blackwell.PresetBlackwellSpec("certified_blackwell_polytope_interior", "mvc-bkw"),
		convexhull.PresetConvexHullSpec("certified_interior_pareto_hull_envelope", "mvc-cvh"),
	)
	if err != nil {
		t.Fatalf("VerifyWave33Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
