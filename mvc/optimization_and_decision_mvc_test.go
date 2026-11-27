// Domain MVC Verification Suite: Mathematical Optimization, Decomposition, Interior-Point, Bandits, Matching & Matrix Factorizations.
package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admmconvex"
	"github.com/ericsonweah/rawgo/primitives/astar"
	"github.com/ericsonweah/rawgo/primitives/aumanncep"
	"github.com/ericsonweah/rawgo/primitives/bellmanford"
	"github.com/ericsonweah/rawgo/primitives/bendersdecomp"
	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
	"github.com/ericsonweah/rawgo/primitives/boruvka"
	"github.com/ericsonweah/rawgo/primitives/branchbound"
	"github.com/ericsonweah/rawgo/primitives/brent"
	"github.com/ericsonweah/rawgo/primitives/cholesky"
	"github.com/ericsonweah/rawgo/primitives/conjugategrad"
	"github.com/ericsonweah/rawgo/primitives/conjugateresidual"
	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/dualaveraging"
	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
	"github.com/ericsonweah/rawgo/primitives/ellipsoid"
	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
	"github.com/ericsonweah/rawgo/primitives/frankwolfelp"
	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
	"github.com/ericsonweah/rawgo/primitives/gmres"
	"github.com/ericsonweah/rawgo/primitives/gomorycut"
	"github.com/ericsonweah/rawgo/primitives/grahamscan"
	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/isotonicreg"
	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
	"github.com/ericsonweah/rawgo/primitives/kaczmarz"
	"github.com/ericsonweah/rawgo/primitives/kalmanukf"
	"github.com/ericsonweah/rawgo/primitives/karmarkar"
	"github.com/ericsonweah/rawgo/primitives/kellycriterion"
	"github.com/ericsonweah/rawgo/primitives/kruskal"
	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
	"github.com/ericsonweah/rawgo/primitives/levinson"
	"github.com/ericsonweah/rawgo/primitives/minres"
	"github.com/ericsonweah/rawgo/primitives/neldermead"
	"github.com/ericsonweah/rawgo/primitives/pagerank"
	"github.com/ericsonweah/rawgo/primitives/pontryagin"
	"github.com/ericsonweah/rawgo/primitives/prim"
	"github.com/ericsonweah/rawgo/primitives/proximalgrad"
	"github.com/ericsonweah/rawgo/primitives/qrhouseholder"
	"github.com/ericsonweah/rawgo/primitives/simplex"
	"github.com/ericsonweah/rawgo/primitives/sinkhornbary"
	"github.com/ericsonweah/rawgo/primitives/sinkhornknopp"
	"github.com/ericsonweah/rawgo/primitives/steinvariational"
	"github.com/ericsonweah/rawgo/primitives/subgradient"
	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
	"github.com/ericsonweah/rawgo/primitives/thompsonsamp"
	"github.com/ericsonweah/rawgo/primitives/viterbihmm"
	"github.com/ericsonweah/rawgo/primitives/waldsequential"
)

func TestWave34MVCComposition(t *testing.T) {
	bundle, err := VerifyWave34Assurance(
		dantzigwolfe.PresetDantzigWolfeSpec("certified_column_gen_irup_optimal", "mvc-dw"),
		aumanncep.PresetAumannCEPSpec("certified_welfare_optimal_correlated_eq", "mvc-cep"),
		kellycriterion.PresetKellyCriterionSpec("certified_doob_supermartingale_fractional_kelly", "mvc-kly"),
		sinkhornbary.PresetSinkhornBarySpec("certified_coherent_multiregion_barycenter", "mvc-skb"),
	)
	if err != nil {
		t.Fatalf("VerifyWave34Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave35MVCComposition(t *testing.T) {
	bundle, err := VerifyWave35Assurance(
		branchbound.PresetBranchBoundSpec("certified_zero_gap_anti_affinity_milp", "mvc-bnb-v39"),
		pontryagin.PresetPontryaginSpec("certified_pontryagin_prewarm_tpbvp", "mvc-pmp-v39"),
		steinvariational.PresetSteinVariationalSpec("certified_bimodal_svgd_posterior_safe", "mvc-svg-v39"),
		viterbihmm.PresetViterbiHMMSpec("certified_nominal_transient_jitter_filtered", "mvc-vhm-v39"),
	)
	if err != nil {
		t.Fatalf("VerifyWave35Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got bnb=%s pmp=%s svg=%s vhm=%s",
			bundle.BranchBound.Verdict, bundle.Pontryagin.Verdict, bundle.SteinVariational.Verdict, bundle.ViterbiHMM.Verdict)
	}
}

func TestWave36MVCComposition(t *testing.T) {
	bundle, err := VerifyWave36Assurance(
		gittinsindex.PresetGittinsIndexSpec("certified_gittins_whittle_canary_optimal", "mvc-gittins-v40"),
		birkhoffvon.PresetBirkhoffSwitchSpec("certified_birkhoff_clos_schedule_exact", "mvc-birkhoff-v40"),
		waldsequential.PresetWaldSPRTSpec("certified_clean_canary_early_accept", "mvc-wald-v40"),
		kalmanukf.PresetKalmanUKFSpec("certified_ukf_nonlinear_sigma_solvent", "mvc-ukf-v40"),
	)
	if err != nil {
		t.Fatalf("VerifyWave36Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected Wave36AssuranceBundle.AllPassed=true, got %+v", bundle)
	}
}

func TestWave37MVCComposition(t *testing.T) {
	bundle, err := VerifyWave37Assurance(
		hungarian.PresetHungarianSpec("certified_hungarian_nvlink_zero_gap", "mvc-hungarian-v41"),
		lagrangiandual.PresetLagrangianDualSpec("certified_lagrangian_zero_gap_coupled", "mvc-lagrangian-v41"),
		isotonicreg.PresetIsotonicRegSpec("certified_pava_monotone_calibrated_safe", "mvc-isotonic-v41"),
		thompsonsamp.PresetThompsonSampSpec("certified_thompson_conjugate_spot_optimal", "mvc-thompson-v41"),
	)
	if err != nil {
		t.Fatalf("VerifyWave37Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected Wave37AssuranceBundle.AllPassed=true, got %+v", bundle)
	}
}

func TestWave38MVCComposition(t *testing.T) {
	bundle, err := VerifyWave38Assurance(
		admmconvex.PresetADMMConvexSpec("certified_admm_consensus_power_optimal", "mvc-admm"),
		edmondskarp.PresetEdmondsKarpSpec("certified_maxflow_mincut_fabric_optimal", "mvc-edmondskarp"),
		bendersdecomp.PresetBendersDecompSpec("certified_benders_stochastic_failover_optimal", "mvc-benders"),
		dualaveraging.PresetDualAveragingSpec("certified_dual_averaging_ergodic_optimal", "mvc-dualaveraging"),
	)
	if err != nil {
		t.Fatalf("VerifyWave38Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave39MVCComposition(t *testing.T) {
	bundle, err := VerifyWave39Assurance(
		bellmanford.PresetBellmanFordSpec("certified_bellmanford_potential_consistent", "mvc-bellmanford"),
		tarjanscc.PresetTarjanSCCSpec("certified_tarjan_dag_2sat_condensation", "mvc-tarjanscc"),
		ellipsoid.PresetEllipsoidSpec("certified_ellipsoid_deep_cut_feasible", "mvc-ellipsoid"),
		kaczmarz.PresetKaczmarzSpec("certified_kaczmarz_tomography_healthy", "mvc-kaczmarz"),
	)
	if err != nil {
		t.Fatalf("VerifyWave39Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave40MVCComposition(t *testing.T) {
	bundle, err := VerifyWave40Assurance(
		floydwarshall.PresetFloydWarshallSpec("certified_floyd_warshall_all_pairs_metric", "mvc-floydwarshall"),
		boruvka.PresetBoruvkaSpec("certified_boruvka_mst_cut_optimal", "mvc-boruvka"),
		sinkhornknopp.PresetSinkhornKnoppSpec("certified_sinkhorn_marginals_balanced", "mvc-sinkhornknopp"),
		gomorycut.PresetGomoryCutSpec("certified_gomory_integral_optimum", "mvc-gomorycut"),
	)
	if err != nil {
		t.Fatalf("VerifyWave40Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave41MVCComposition(t *testing.T) {
	bundle, err := VerifyWave41Assurance(
		astar.PresetAStarSpec("certified_astar_admissible_consistent", "mvc-astar"),
		kruskal.PresetKruskalSpec("certified_kruskal_matroid_basis_optimal", "mvc-kruskal"),
		conjugategrad.PresetConjugateGradSpec("certified_pcg_krylov_well_conditioned", "mvc-conjugategrad"),
		karmarkar.PresetKarmarkarSpec("certified_karmarkar_central_path_optimal", "mvc-karmarkar"),
	)
	if err != nil {
		t.Fatalf("VerifyWave41Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave42MVCComposition(t *testing.T) {
	bundle, err := VerifyWave42Assurance(
		dijkstra.PresetDijkstraSpec("certified_dijkstra_arborescence_optimal", "mvc-dijkstra"),
		prim.PresetPrimSpec("certified_prim_cut_bottleneck_optimal", "mvc-prim"),
		gmres.PresetGMRESSpec("certified_gmres_arnoldi_non_symmetric", "mvc-gmres"),
		proximalgrad.PresetProximalGradSpec("certified_fista_sparse_pruning_optimal", "mvc-proximalgrad"),
	)
	if err != nil {
		t.Fatalf("VerifyWave42Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave43MVCComposition(t *testing.T) {
	bundle, err := VerifyWave43Assurance(
		simplex.PresetSimplexSpec("certified_simplex_vertex_optimal", "mvc-simplex"),
		pagerank.PresetPageRankSpec("certified_pagerank_spectral_balanced", "mvc-pagerank"),
		qrhouseholder.PresetQRHouseholderSpec("certified_rrqr_full_rank_orthogonal", "mvc-qrhouseholder"),
		neldermead.PresetNelderMeadSpec("certified_nelder_mead_simplex_optimal", "mvc-neldermead"),
	)
	if err != nil {
		t.Fatalf("VerifyWave43Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave44MVCComposition(t *testing.T) {
	bundle, err := VerifyWave44Assurance(
		cholesky.PresetCholeskySpec("certified_cholesky_spd_inertia_positive", "mvc-cholesky"),
		fordfulkerson.PresetFordFulkersonSpec("certified_scaling_maxflow_surplus", "mvc-fordfulkerson"),
		levinson.PresetLevinsonSpec("certified_levinson_schur_minimum_phase", "mvc-levinson"),
		subgradient.PresetSubgradientSpec("certified_polyak_subgradient_optimal", "mvc-subgradient"),
	)
	if err != nil {
		t.Fatalf("VerifyWave44Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave45MVCComposition(t *testing.T) {
	bundle, err := VerifyWave45Assurance(
		edmondsblossom.PresetEdmondsBlossomSpec("certified_blossom_perfect_failover_paired", "mvc-edmondsblossom"),
		johnsonsapsp.PresetJohnsonsAPSPSpec("certified_johnson_apsp_potential_balanced", "mvc-johnsonsapsp"),
		minres.PresetMINRESSpec("certified_minres_indefinite_saddle_converged", "mvc-minres"),
		brent.PresetBrentSpec("certified_brent_parabolic_equilibrium_optimal", "mvc-brent"),
	)
	if err != nil {
		t.Fatalf("VerifyWave45Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}

func TestWave46MVCComposition(t *testing.T) {
	bundle, err := VerifyWave46Assurance(
		kuhnmunkres.PresetKuhnMunkresSpec("certified_kuhn_munkres_numa_bijection_optimal", "mvc-kuhnmunkres"),
		grahamscan.PresetGrahamScanSpec("certified_graham_hull_pareto_envelope_safe", "mvc-grahamscan"),
		conjugateresidual.PresetConjugateResidualSpec("certified_cr_indefinite_conservation_converged", "mvc-conjugateresidual"),
		frankwolfelp.PresetFrankWolfeLPSpec("certified_frank_wolfe_polytope_optimal", "mvc-frankwolfelp"),
	)
	if err != nil {
		t.Fatalf("VerifyWave46Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
