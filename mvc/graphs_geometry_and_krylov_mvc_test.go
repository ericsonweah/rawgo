// Domain MVC Verification Suite: Graph Connectivity, Computational Geometry, Krylov Subspace Solvers & Superlinear Root-Finding.
package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bicg"
	"github.com/ericsonweah/rawgo/primitives/biconnected"
	"github.com/ericsonweah/rawgo/primitives/cgs"
	"github.com/ericsonweah/rawgo/primitives/chanhull"
	"github.com/ericsonweah/rawgo/primitives/dekkerroot"
	"github.com/ericsonweah/rawgo/primitives/dialshortest"
	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
	"github.com/ericsonweah/rawgo/primitives/eulerian"
	"github.com/ericsonweah/rawgo/primitives/floydcycle"
	"github.com/ericsonweah/rawgo/primitives/gabowscc"
	"github.com/ericsonweah/rawgo/primitives/goldensection"
	"github.com/ericsonweah/rawgo/primitives/halleyroot"
	"github.com/ericsonweah/rawgo/primitives/idrs"
	"github.com/ericsonweah/rawgo/primitives/illinoisroot"
	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
	"github.com/ericsonweah/rawgo/primitives/kargermincut"
	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
	"github.com/ericsonweah/rawgo/primitives/lsmr"
	"github.com/ericsonweah/rawgo/primitives/lsqr"
	"github.com/ericsonweah/rawgo/primitives/monotonechain"
	"github.com/ericsonweah/rawgo/primitives/mullerroot"
	"github.com/ericsonweah/rawgo/primitives/qmr"
	"github.com/ericsonweah/rawgo/primitives/quickhull"
	"github.com/ericsonweah/rawgo/primitives/ridderroot"
	"github.com/ericsonweah/rawgo/primitives/shubertpiyavskii"
	"github.com/ericsonweah/rawgo/primitives/spfa"
	"github.com/ericsonweah/rawgo/primitives/steffensen"
	"github.com/ericsonweah/rawgo/primitives/symmlq"
	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
	"github.com/ericsonweah/rawgo/primitives/tfqmr"
)

func TestWave47MVCComposition(t *testing.T) {
	bundle, err := VerifyWave47Assurance(
		tarjanbridge.PresetTarjanBridgeSpec("certified_biconnected_zero_spof_fabric", "mvc-tarjanbridge"),
		kargermincut.PresetKargerMinCutSpec("certified_stoer_wagner_backbone_mincut_safe", "mvc-kargermincut"),
		symmlq.PresetSYMMLQSpec("certified_symmlq_indefinite_lanczos_converged", "mvc-symmlq"),
		goldensection.PresetGoldenSectionSpec("certified_golden_fibonacci_unimodal_optimal", "mvc-goldensection"),
	)
	if err != nil {
		t.Fatalf("VerifyWave47Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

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

func TestWave49MVCComposition(t *testing.T) {
	bundle, err := VerifyWave49Assurance(
		edmondsbranching.PresetEdmondsBranchingSpec("certified_edmonds_arborescence_cycle_contracted", "mvc-edmondsbranching"),
		monotonechain.PresetMonotoneChainSpec("certified_monotone_chain_bichain_safe", "mvc-monotonechain"),
		cgs.PresetCGSSpec("certified_cgs_polynomial_squared_converged", "mvc-cgs"),
		mullerroot.PresetMullerRootSpec("certified_muller_parabolic_superlinear_optimal", "mvc-mullerroot"),
	)
	if err != nil {
		t.Fatalf("VerifyWave49Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave50MVCComposition(t *testing.T) {
	bundle, err := VerifyWave50Assurance(
		gabowscc.PresetGabowSCCSpec("certified_gabow_twostack_acyclic_dag", "mvc-gabowscc"),
		chanhull.PresetChanHullSpec("certified_chan_shattered_subhull_safe", "mvc-chanhull"),
		qmr.PresetQMRSpec("certified_qmr_bilanczos_quasiminimal_converged", "mvc-qmr"),
		halleyroot.PresetHalleyRootSpec("certified_halley_cubic_rational_optimal", "mvc-halleyroot"),
	)
	if err != nil {
		t.Fatalf("VerifyWave50Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave51MVCComposition(t *testing.T) {
	bundle, err := VerifyWave51Assurance(
		tarjanlca.PresetTarjanLCASpec("certified_tarjan_offline_lca_blast_contained", "mvc-tarjan-lca"),
		kirkpatrickseidel.PresetKirkpatrickSeidelSpec("certified_kirkpatrick_seidel_bridge_safe", "mvc-ks-bridge"),
		idrs.PresetIDRSSpec("certified_idrs_sonneveld_subspace_converged", "mvc-idrs"),
		ridderroot.PresetRidderRootSpec("certified_ridders_exponential_bracket_optimal", "mvc-ridders"),
	)
	if err != nil {
		t.Fatalf("VerifyWave51Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave52MVCComposition(t *testing.T) {
	bundle, err := VerifyWave52Assurance(
		biconnected.PresetBiconnectedSpec("certified_hopcroft_tarjan_2vertex_mesh", "mvc-bcc"),
		quickhull.PresetQuickhullSpec("certified_quickhull_farthest_apex_safe", "mvc-quickhull"),
		bicg.PresetBiCGSpec("certified_bicg_fletcher_dual_converged", "mvc-bicg"),
		dekkerroot.PresetDekkerRootSpec("certified_dekker_contrapoint_secant_optimal", "mvc-dekker"),
	)
	if err != nil {
		t.Fatalf("VerifyWave52Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave53MVCComposition(t *testing.T) {
	bundle, err := VerifyWave53Assurance(
		eulerian.PresetEulerianSpec("certified_hierholzer_closed_eulerian_ring", "mvc-eulerian"),
		spfa.PresetSPFASpec("certified_spfa_slf_lll_peering_optimal", "mvc-spfa"),
		lsqr.PresetLSQRSpec("certified_lsqr_golub_kahan_damped_optimal", "mvc-lsqr"),
		steffensen.PresetSteffensenSpec("certified_steffensen_aitken_quadratic_optimal", "mvc-steffensen"),
	)
	if err != nil {
		t.Fatalf("VerifyWave53Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave54MVCComposition(t *testing.T) {
	bundle, err := VerifyWave54Assurance(
		floydcycle.PresetFloydCycleSpec("certified_brent_floyd_steady_heartbeat_orbit", "mvc-floydcycle"),
		dialshortest.PresetDialShortestSpec("certified_dial_modulo_bucket_linear_optimal", "mvc-dialshortest"),
		lsmr.PresetLSMRSpec("certified_lsmr_fong_saunders_monotone_optimal", "mvc-lsmr"),
		illinoisroot.PresetIllinoisRootSpec("certified_illinois_half_retention_optimal", "mvc-illinoisroot"),
	)
	if err != nil {
		t.Fatalf("VerifyWave54Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
