// Domain MVC Verification Suite: Balanced/Dynamic Trees, Linear-Time Suffix/LCP Indexing & High-Order Numerical Quadrature.
package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/aatree"
	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
	"github.com/ericsonweah/rawgo/primitives/aitken"
	"github.com/ericsonweah/rawgo/primitives/apostolico"
	"github.com/ericsonweah/rawgo/primitives/avltree"
	"github.com/ericsonweah/rawgo/primitives/barycentric"
	"github.com/ericsonweah/rawgo/primitives/bndm"
	"github.com/ericsonweah/rawgo/primitives/boyermoore"
	"github.com/ericsonweah/rawgo/primitives/bplustree"
	"github.com/ericsonweah/rawgo/primitives/clenshawcurtis"
	"github.com/ericsonweah/rawgo/primitives/colussi"
	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
	"github.com/ericsonweah/rawgo/primitives/dc3skew"
	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
	"github.com/ericsonweah/rawgo/primitives/filonquad"
	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
	"github.com/ericsonweah/rawgo/primitives/gausschebyshev"
	"github.com/ericsonweah/rawgo/primitives/gausshermite"
	"github.com/ericsonweah/rawgo/primitives/gaussjacobi"
	"github.com/ericsonweah/rawgo/primitives/gausskronrod"
	"github.com/ericsonweah/rawgo/primitives/gausslaguerre"
	"github.com/ericsonweah/rawgo/primitives/gausslobatto"
	"github.com/ericsonweah/rawgo/primitives/gaussradau"
	"github.com/ericsonweah/rawgo/primitives/gcr"
	"github.com/ericsonweah/rawgo/primitives/haoorlin"
	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
	"github.com/ericsonweah/rawgo/primitives/horspool"
	"github.com/ericsonweah/rawgo/primitives/inducedsa"
	"github.com/ericsonweah/rawgo/primitives/karkkainensanders"
	"github.com/ericsonweah/rawgo/primitives/kasai"
	"github.com/ericsonweah/rawgo/primitives/kmp"
	"github.com/ericsonweah/rawgo/primitives/larssonsadakane"
	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
	"github.com/ericsonweah/rawgo/primitives/mainlorentz"
	"github.com/ericsonweah/rawgo/primitives/manbermyers"
	"github.com/ericsonweah/rawgo/primitives/newtoncotes"
	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
	"github.com/ericsonweah/rawgo/primitives/raita"
	"github.com/ericsonweah/rawgo/primitives/redblack"
	"github.com/ericsonweah/rawgo/primitives/romberg"
	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
	"github.com/ericsonweah/rawgo/primitives/shiftor"
	"github.com/ericsonweah/rawgo/primitives/simonstrings"
	"github.com/ericsonweah/rawgo/primitives/simpsonquad"
	"github.com/ericsonweah/rawgo/primitives/skiplist"
	"github.com/ericsonweah/rawgo/primitives/splaytree"
	"github.com/ericsonweah/rawgo/primitives/suffixautomaton"
	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
	"github.com/ericsonweah/rawgo/primitives/tanhsinh"
	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
	"github.com/ericsonweah/rawgo/primitives/treap"
	"github.com/ericsonweah/rawgo/primitives/twoway"
	"github.com/ericsonweah/rawgo/primitives/ukkonenlcp"
	"github.com/ericsonweah/rawgo/primitives/wbtree"
	"github.com/ericsonweah/rawgo/primitives/zalgorithm"
)

func TestWave55MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave55Assurance(
		ahocorasick.PresetAhoCorasickSpec("certified_aho_corasick_clean_audit_stream", "mvc-ahc-ok"),
		splaytree.PresetSplayTreeSpec("certified_splay_working_set_zipf_optimal", "mvc-splay-ok"),
		gcr.PresetGCRSpec("certified_gcr_eisenstat_ata_ortho_optimal", "mvc-gcr-ok"),
		aitken.PresetAitkenSpec("certified_aitken_wynn_epsilon_optimal", "mvc-aitken-ok"),
	)
	if err != nil {
		t.Fatalf("VerifyWave55Assurance certified failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected AllPassed=true on certified Wave 55 bundle: %+v", okBundle)
	}

	breachBundle, err := VerifyWave55Assurance(
		ahocorasick.PresetAhoCorasickSpec("critical_ioc_multi_pattern_intrusion_breach", "mvc-ahc-brk"),
		splaytree.PresetSplayTreeSpec("adversarial_deep_comb_latency_cap_breach", "mvc-splay-brk"),
		gcr.PresetGCRSpec("indefinite_zero_ap_breakdown_or_stagnation_breach", "mvc-gcr-brk"),
		aitken.PresetAitkenSpec("divergent_or_surge_fixed_point_cap_breach", "mvc-aitken-brk"),
	)
	if err != nil {
		t.Fatalf("VerifyWave55Assurance breach failed: %v", err)
	}
	if breachBundle.AllPassed {
		t.Fatalf("expected AllPassed=false on breach Wave 55 bundle")
	}
}

func TestWave56MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave56Assurance(
		kmp.PresetKMPSpec("certified_kmp_border_frame_sync_clean", "mvc-kmp-ok"),
		treap.PresetTreapSpec("certified_treap_splitmix_logarithmic_optimal", "mvc-treap-ok"),
		boyermoore.PresetBoyerMooreSpec("certified_boyer_moore_sublinear_telemetry_clean", "mvc-bm-ok"),
		romberg.PresetRombergSpec("certified_romberg_richardson_tableau_optimal", "mvc-romberg-ok"),
	)
	if err != nil {
		t.Fatalf("VerifyWave56Assurance certified failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected AllPassed=true on certified Wave 56 bundle: %+v", okBundle)
	}

	breachBundle, err := VerifyWave56Assurance(
		kmp.PresetKMPSpec("critical_frame_desync_or_ioc_breach", "mvc-kmp-brk"),
		treap.PresetTreapSpec("degenerate_monotone_priority_spine_breach", "mvc-treap-brk"),
		boyermoore.PresetBoyerMooreSpec("critical_oom_corruption_signature_breach", "mvc-bm-brk"),
		romberg.PresetRombergSpec("sustained_demand_surge_budget_cap_breach", "mvc-romberg-brk"),
	)
	if err != nil {
		t.Fatalf("VerifyWave56Assurance breach failed: %v", err)
	}
	if breachBundle.AllPassed {
		t.Fatalf("expected AllPassed=false on breach Wave 56 bundle")
	}
}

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

func TestWave58MVCComposition(t *testing.T) {
	bundle, err := VerifyWave58Assurance(
		horspool.PresetHorspoolSpec("certified_horspool_sublinear_stream_clean", "mvc-horspool"),
		avltree.PresetAVLTreeSpec("certified_avl_balanced_interpop_optimal", "mvc-avltree"),
		suffixautomaton.PresetSuffixAutomatonSpec("certified_suffix_automaton_dawg_clean", "mvc-suffixautomaton"),
		gausskronrod.PresetGaussKronrodSpec("certified_gauss_kronrod_g7k15_optimal", "mvc-gausskronrod"),
	)
	if err != nil {
		t.Fatalf("VerifyWave58Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.Horspool.SublinearByteSkipVerified || !bundle.AVLTree.StrictAVLBalanceVerified || !bundle.SuffixAutomaton.DistinctSubstringsExactOK || !bundle.GaussKronrod.PolynomialDegreeExactOK {
		t.Fatalf("expected all Wave 58 mathematical invariants verified, got hp=%+v avl=%+v sam=%+v gk=%+v",
			bundle.Horspool, bundle.AVLTree, bundle.SuffixAutomaton, bundle.GaussKronrod)
	}
}

func TestWave59MVCComposition(t *testing.T) {
	bundle, err := VerifyWave59Assurance(
		sundaysearch.PresetSundaySpec("certified_sunday_quicksearch_stream_clean", "mvc-sundaysearch"),
		redblack.PresetRedBlackSpec("certified_redblack_interpop_balanced", "mvc-redblack"),
		twoway.PresetTwoWaySpec("certified_twoway_critical_factorization_clean", "mvc-twoway"),
		clenshawcurtis.PresetClenshawCurtisSpec("certified_clenshaw_curtis_spectral_optimal", "mvc-clenshawcurtis"),
	)
	if err != nil {
		t.Fatalf("VerifyWave59Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.SundaySearch.MaxShiftMPlus1Verified || !bundle.RedBlack.UniformBlackHeightOK || !bundle.TwoWay.TwoNComparisonBoundOK || !bundle.ClenshawCurtis.ChebyshevDegreeExactOK {
		t.Fatalf("expected all Wave 59 mathematical invariants verified, got sun=%+v rb=%+v tw=%+v cc=%+v",
			bundle.SundaySearch, bundle.RedBlack, bundle.TwoWay, bundle.ClenshawCurtis)
	}
}

func TestWave60MVCComposition(t *testing.T) {
	bundle, err := VerifyWave60Assurance(
		shiftor.PresetShiftOrSpec("certified_shiftor_bitparallel_stream_clean", "mvc-shiftor"),
		patriciatrie.PresetPatriciaSpec("certified_patricia_critbit_lpm_optimal", "mvc-patriciatrie"),
		bplustree.PresetBPlusSpec("certified_bplustree_linked_leaf_clean", "mvc-bplustree"),
		tanhsinh.PresetTanhSinhSpec("certified_tanhsinh_double_exp_optimal", "mvc-tanhsinh"),
	)
	if err != nil {
		t.Fatalf("VerifyWave60Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.ShiftOr.BitMaskWidthBoundOK || !bundle.PatriciaTrie.ZeroUnaryBranchNodesOK || !bundle.BPlusTree.LinkedLeafRangeExactOK || !bundle.TanhSinh.EndpointSingularityExactOK {
		t.Fatalf("expected all Wave 60 mathematical invariants verified, got so=%+v pt=%+v bp=%+v ts=%+v",
			bundle.ShiftOr, bundle.PatriciaTrie, bundle.BPlusTree, bundle.TanhSinh)
	}
}

func TestWave61MVCComposition(t *testing.T) {
	bundle, err := VerifyWave61Assurance(
		bndm.PresetBNDMSpec("certified_bndm_backward_dawg_clean", "mvc-bndm"),
		aatree.PresetAATreeSpec("certified_aatree_skew_split_optimal", "mvc-aatree"),
		kasai.PresetKasaiSpec("certified_kasai_lcp_telemetry_clean", "mvc-kasai"),
		gausslobatto.PresetGaussLobattoSpec("certified_gauss_lobatto_endpoint_optimal", "mvc-gausslobatto"),
	)
	if err != nil {
		t.Fatalf("VerifyWave61Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.BNDM.SublinearByteSkipVerified || !bundle.AATree.NoLeftHorizontalLinksOK || !bundle.Kasai.LinearTwoNBoundOK || !bundle.GaussLobatto.Degree5And9ExactOK {
		t.Fatalf("expected all Wave 61 mathematical invariants verified, got bn=%+v aa=%+v ks=%+v gl=%+v",
			bundle.BNDM, bundle.AATree, bundle.Kasai, bundle.GaussLobatto)
	}
}

func TestWave62MVCComposition(t *testing.T) {
	bundle, err := VerifyWave62Assurance(
		galilseiferas.PresetGalilSeiferasSpec("certified_galil_seiferas_constant_space_clean", "mvc-galilseiferas"),
		scapegoattree.PresetScapegoatSpec("certified_scapegoat_alpha_balanced_optimal", "mvc-scapegoattree"),
		ukkonenlcp.PresetUkkonenLCPSpec("certified_ukkonenlcp_phi_conservation_clean", "mvc-ukkonenlcp"),
		gaussradau.PresetGaussRadauSpec("certified_gauss_radau_left_pinned_optimal", "mvc-gaussradau"),
	)
	if err != nil {
		t.Fatalf("VerifyWave62Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.GalilSeiferas.FourPowerFreeSuffixOK || !bundle.ScapegoatTree.AlphaHeightBoundOK || !bundle.UkkonenLCP.SuffixLinkConservationOK || !bundle.GaussRadau.Degree4And8ExactOK {
		t.Fatalf("expected all Wave 62 mathematical invariants verified, got gs=%+v sg=%+v uk=%+v gr=%+v",
			bundle.GalilSeiferas, bundle.ScapegoatTree, bundle.UkkonenLCP, bundle.GaussRadau)
	}
}

func TestWave63MVCComposition(t *testing.T) {
	bundle, err := VerifyWave63Assurance(
		apostolico.PresetApostolicoSpec("certified_apostolico_three_halves_clean", "mvc-apostolico"),
		wbtree.PresetWBTreeSpec("certified_wbtree_delta3_gamma2_optimal", "mvc-wbtree"),
		dc3skew.PresetDC3SkewSpec("certified_dc3_skew_mod3_linear_clean", "mvc-dc3skew"),
		filonquad.PresetFilonQuadSpec("certified_filon_oscillatory_optimal", "mvc-filonquad-475"),
	)
	if err != nil {
		t.Fatalf("VerifyWave63Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.Apostolico.ThreeHalvesNBoundOK || !bundle.WBTree.RankSelectBijectionOK || !bundle.DC3Skew.CoverMod3PartitionOK || !bundle.FilonQuad.HighFreqQuadraticExactOK {
		t.Fatalf("expected all Wave 63 mathematical invariants verified, got ap=%+v wb=%+v dc=%+v fq=%+v",
			bundle.Apostolico, bundle.WBTree, bundle.DC3Skew, bundle.FilonQuad)
	}
}

func TestWave64MVCComposition(t *testing.T) {
	bundle, err := VerifyWave64Assurance(
		colussi.PresetColussiSpec("certified_colussi_partition_bound_clean", "mvc-colussi"),
		linkcuttree.PresetLinkCutSpec("certified_linkcut_sleator_tarjan_optimal", "mvc-linkcuttree"),
		larssonsadakane.PresetLarssonSadakaneSpec("certified_larsson_sadakane_doubling_clean", "mvc-larssonsadakane"),
		gausslaguerre.PresetGaussLaguerreSpec("certified_gauss_laguerre_tail_optimal", "mvc-gausslaguerre-479"),
	)
	if err != nil {
		t.Fatalf("VerifyWave64Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.Colussi.PartitionBijectionOK || !bundle.LinkCutTree.SplayPathAggExactOK || !bundle.LarssonSadakane.SingletonRunSkipValidOK || !bundle.GaussLaguerre.MomentExact2NMinus1OK {
		t.Fatalf("expected all Wave 64 mathematical invariants verified, got co=%+v lc=%+v ls=%+v gl=%+v",
			bundle.Colussi, bundle.LinkCutTree, bundle.LarssonSadakane, bundle.GaussLaguerre)
	}
}

func TestWave65MVCComposition(t *testing.T) {
	bundle, err := VerifyWave65Assurance(
		crochemoreperrin.PresetCrochemorePerrinSpec("certified_crochemore_perrin_twoway_clean", "mvc-crochemoreperrin-480"),
		eulertourtree.PresetEulerTourSpec("certified_euler_tour_henzinger_king_optimal", "mvc-eulertourtree"),
		manbermyers.PresetManberMyersSpec("certified_manber_myers_bucket_lcp_clean", "mvc-manbermyers"),
		gausshermite.PresetGaussHermiteSpec("certified_gauss_hermite_shock_optimal", "mvc-gausshermite-483"),
	)
	if err != nil {
		t.Fatalf("VerifyWave65Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.CrochemorePerrin.CriticalFactTheoremOK || !bundle.EulerTourTree.TourLength3KMinus2OK || !bundle.ManberMyers.LCPAccelIntervalExactOK || !bundle.GaussHermite.MomentExact2NMinus1OK {
		t.Fatalf("expected all Wave 65 mathematical invariants verified, got cp=%+v et=%+v mm=%+v gh=%+v",
			bundle.CrochemorePerrin, bundle.EulerTourTree, bundle.ManberMyers, bundle.GaussHermite)
	}
}

func TestWave66MVCComposition(t *testing.T) {
	bundle, err := VerifyWave66Assurance(
		simonstrings.PresetSimonSpec("certified_simon_sparse_automaton_clean", "mvc-simonstrings-484"),
		heavyedgepath.PresetHeavyEdgeSpec("certified_heavy_light_sleator_tarjan_optimal", "mvc-heavyedgepath-485"),
		karkkainensanders.PresetKarkkainenSandersSpec("certified_dc7_karkkainen_sanders_clean", "mvc-dc7-486"),
		gaussjacobi.PresetGaussJacobiSpec("certified_gauss_jacobi_beta_optimal", "mvc-gaussjacobi-487"),
	)
	if err != nil {
		t.Fatalf("VerifyWave66Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.SimonStrings.SparseBackEdgeBoundMOK || !bundle.HeavyEdgePath.LightEdgeLogBoundOK || !bundle.KarkkainenSanders.DifferenceCoverMod7ValidOK || !bundle.GaussJacobi.MomentExact2NMinus1OK {
		t.Fatalf("expected all Wave 66 mathematical invariants verified, got si=%+v he=%+v ks=%+v gj=%+v",
			bundle.SimonStrings, bundle.HeavyEdgePath, bundle.KarkkainenSanders, bundle.GaussJacobi)
	}
}

func TestWave67MVCComposition(t *testing.T) {
	bundle, err := VerifyWave67Assurance(
		galilgiancarlo.PresetGalilGiancarloSpec("certified_galil_giancarlo_4n3_clean", "mvc-gg-488"),
		tarjanvishkin.PresetTarjanVishkinSpec("certified_tarjan_vishkin_open_ear_optimal", "mvc-tv-489"),
		inducedsa.PresetInducedSASpec("certified_induced_sa_lms_490_clean", "mvc-isa-490"),
		gausschebyshev.PresetGaussChebyshevSpec("certified_gauss_chebyshev_arcsine_optimal", "mvc-gc-491"),
	)
	if err != nil {
		t.Fatalf("VerifyWave67Assurance error: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.GalilGiancarlo.FourThirdsBoundVerifiedOK || !bundle.TarjanVishkin.WhitneyOpenEarValidOK || !bundle.InducedSA.DirectSuffixOracleExactOK || !bundle.GaussChebyshev.MomentExact2NMinus1OK {
		t.Fatalf("unexpected invariant failure in Wave67AssuranceBundle: %+v", bundle)
	}
}

func TestWave69Milestone500MVCComposition(t *testing.T) {
	t.Parallel()

	bundle, err := VerifyWave69Milestone500Assurance(
		raita.PresetRaitaSpec("certified_raita_lfm_clean", "mvc-raita-496"),
		haoorlin.PresetHaoOrlinSpec("certified_haoorlin_dircut_resilient", "mvc-haoorlin-497"),
		mainlorentz.PresetMainLorentzSpec("certified_mainlorentz_trace_clean", "mvc-mainlorentz-498"),
		newtoncotes.PresetNewtonCotesSpec("optimal_newtoncotes_boole_sla", "mvc-newtoncotes-499"),
		barycentric.PresetBarycentricSpec("milestone500_barycentric_spectral_optimal", "mvc-barycentric-500"),
	)
	if err != nil {
		t.Fatalf("VerifyWave69Milestone500Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.MilestoneOrdinal != 500 {
		t.Fatalf("expected AllPassed=true and MilestoneOrdinal=500, got %+v", bundle)
	}
}
