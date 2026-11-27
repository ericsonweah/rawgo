package standalone

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/etdrk4"
	"github.com/ericsonweah/rawgo/primitives/fmm"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/tucker"
)

// FrontierV170Request configures an end-to-end standalone <-> MVC parity run across all
// RawGo v1.7.0 Frontier Wave VII & Grand Unification III primitives:
//   - gentzen v0.8.0   (Homotopy Pushouts, 2-Torus T^2 Surf 2-Cell, Synthetic Mayer-Vietoris & RP^2 SNF Torsion)
//   - timedauto v0.2.0 (Alur-Dill Timed Automata Extra_{LU}^+ Dead-Clock Zone Reduction & 301ms CLS SLA Witness)
//   - egraph v0.3.0    (Constant/Interval E-Class Analysis, Conditional Rewrites & DAG-Shared Extraction)
//   - datalog v0.2.0   (Tarjan Stratified Semi-Naive, N[X] Why-Provenance Lineage & Magic Sets SIPS Rewriting)
//   - fmm v0.2.0       (3D Adaptive Octree Screened Yukawa Fast Multipole Method vs Direct N-Body)
//   - etdrk4 v0.2.0    (Merton Jump-Diffusion Fourier-ETDRK4 PIDE vs Exact Series & Adaptive ETDRK4(3))
//   - tucker v0.2.0    (Coupled 6D 16^6 = 16,777,216-Node Basket PDE via MPO & TT-ALS >10,000x Compression)
//   - pqc v0.2.0       (NIST FIPS 204 ML-DSA-65 Lattice & FIPS 205 SLH-DSA-SHA2-128f Post-Quantum Attestation)
//   - ledger v0.11.0   (Basel III SRP31 IRRBB 6-Shock / 19-Bucket + BCP40 LCR + NSF30 NSFR & Exact int64 Hold)
type FrontierV170Request struct {
	RunID                  string  `json:"run_id"`
	Currency               string  `json:"currency"`
	PortfolioNotionalMinor int64   `json:"portfolio_notional_minor"`
	YukawaKappa            float64 `json:"yukawa_kappa,omitempty"`
}

// FrontierV170Report captures 100% bit-exact deterministic outputs across all Frontier Wave VII & v1.7.0 tracks
// so standalone <-> MVC reflect.DeepEqual JSON parity holds bit-for-bit.
type FrontierV170Report struct {
	Mode     string `json:"mode"`
	RunID    string `json:"run_id"`
	Currency string `json:"currency"`

	// Track A1: Homotopy Pushouts, Torus T^2 & Synthetic Mayer-Vietoris (gentzen v0.8.0)
	PushoutBetaAndApdGlueOK     bool   `json:"pushout_beta_and_apd_glue_ok"`
	SuspensionBoolS1EquivOK     bool   `json:"suspension_bool_s1_equiv_ok"`
	SuspensionMeridWinding      int    `json:"suspension_merid_winding"`
	TorusSurfCommutativityOK    bool   `json:"torus_surf_commutativity_ok"`
	TorusEncodeDecodeOK         bool   `json:"torus_encode_decode_ok"`
	TorusPQWinding              [2]int `json:"torus_pq_winding"`
	TorusQPWinding              [2]int `json:"torus_qp_winding"`
	TorusCommutatorWinding      [2]int `json:"torus_commutator_winding"`
	WedgeS1S1NonAbelianSepOK    bool   `json:"wedge_s1_s1_non_abelian_sep_ok"`
	MayerVietorisS1Betti        []int  `json:"mayer_vietoris_s1_betti"`
	MayerVietorisS2Betti        []int  `json:"mayer_vietoris_s2_betti"`
	MayerVietorisTorusBetti     []int  `json:"mayer_vietoris_torus_betti"`
	MayerVietorisRP2H1Torsion   []int  `json:"mayer_vietoris_rp2_h1_torsion"`
	MayerVietorisExactnessOK    bool   `json:"mayer_vietoris_exactness_ok"`
	HomotopyPushoutTorusSuiteOK bool   `json:"homotopy_pushout_torus_suite_ok"`

	// Track A2: Timed Automata ExtraLUPlus & 301ms CLS Witness (timedauto v0.2.0),
	//           Conditional E-Graph DAG Extraction (egraph v0.3.0) & Provenance Datalog (datalog v0.2.0)
	TimedSLADeadlineMs            int       `json:"timed_sla_deadline_ms"`
	TimedCompliantWindowSafeOK    bool      `json:"timed_compliant_window_safe_ok"`
	TimedExtraLUPlusZones         int       `json:"timed_extra_lu_plus_zones"`
	TimedNormalizeKZones          int       `json:"timed_normalize_k_zones"`
	TimedExtraLUPlusCoarserOK     bool      `json:"timed_extra_lu_plus_coarser_ok"`
	TimedReachabilityExactOK      bool      `json:"timed_reachability_exact_ok"`
	TimedLaggingBreachDetectedOK  bool      `json:"timed_lagging_breach_detected_ok"`
	TimedSuiteWitnessRationalMs   string    `json:"timed_suite_witness_rational_ms"`
	TimedWitness301MsReplayOK     bool      `json:"timed_witness_301ms_replay_ok"`
	TimedWitness301MsLocations    []string  `json:"timed_witness_301ms_locations"`
	TimedWitness301MsTimestamps   []float64 `json:"timed_witness_301ms_timestamps"`
	EGraphConditionalSimplified   string    `json:"egraph_conditional_simplified"`
	EGraphDAGSharedClasses        int       `json:"egraph_dag_shared_classes"`
	EGraphTotalDAGCost            float64   `json:"egraph_total_dag_cost"`
	EGraphEquivalentTreeCost      float64   `json:"egraph_equivalent_tree_cost"`
	EGraphDAGBeatsTreeOK          bool      `json:"egraph_dag_beats_tree_ok"`
	DatalogStrataCount            int       `json:"datalog_strata_count"`
	DatalogWhyProvenancePoly      string    `json:"datalog_why_provenance_poly"`
	DatalogMinimalWitnessCount    int       `json:"datalog_minimal_witness_count"`
	DatalogFullDerivedIDBFacts    int       `json:"datalog_full_derived_idb_facts"`
	DatalogMagicDerivedIDBFacts   int       `json:"datalog_magic_derived_idb_facts"`
	DatalogMagicSetsExactParityOK bool      `json:"datalog_magic_sets_exact_parity_ok"`

	// Track B: 3D Screened Yukawa FMM (fmm v0.2.0), Merton Jump-Diffusion PIDE (etdrk4 v0.2.0)
	//          & 6D 16^6 Tensor-Train Basket PDE (tucker v0.2.0)
	FMM3DParticles             int       `json:"fmm3d_particles"`
	FMM3DOrderP                int       `json:"fmm3d_order_p"`
	FMM3DYukawaKappa           float64   `json:"fmm3d_yukawa_kappa"`
	FMM3DPotentialRelL2Err     float64   `json:"fmm3d_potential_rel_l2_err"`
	FMM3DFieldRelL2Err         float64   `json:"fmm3d_field_rel_l2_err"`
	FMM3DNewtonThirdLawOK      bool      `json:"fmm3d_newton_third_law_ok"`
	FMM3DAccuracyUnder1e6OK    bool      `json:"fmm3d_accuracy_under_1e6_ok"`
	MertonStrikes              []float64 `json:"merton_strikes"`
	MertonPIDEPrices           []float64 `json:"merton_pide_prices"`
	MertonExactPrices          []float64 `json:"merton_exact_prices"`
	MertonATMCallPIDE          float64   `json:"merton_atm_call_pide"`
	MertonMaxAbsErr            float64   `json:"merton_max_abs_err"`
	MertonAgreementUnder1e4OK  bool      `json:"merton_agreement_under_1e4_ok"`
	ETDRK43AcceptedSteps       int       `json:"etdrk43_accepted_steps"`
	ETDRK43PhiCacheHits        int       `json:"etdrk43_phi_cache_hits"`
	TT6DDimensions             int       `json:"tt6d_dimensions"`
	TT6DGridPerAxis            int       `json:"tt6d_grid_per_axis"`
	TT6DDenseNodes             int64     `json:"tt6d_dense_nodes"`
	TT6DStorageElements        int       `json:"tt6d_storage_elements"`
	TT6DCompressionRatio       float64   `json:"tt6d_compression_ratio"`
	TT6DRelativeResidual       float64   `json:"tt6d_relative_residual"`
	TT6DSweepsExecuted         int       `json:"tt6d_sweeps_executed"`
	TT6DSliceGridX             []float64 `json:"tt6d_slice_grid_x"`
	TT6DSliceValues            []float64 `json:"tt6d_slice_values"`
	TT6DCrossSliceValues       []float64 `json:"tt6d_cross_slice_values"`
	TT6DCenterBasketValue       float64   `json:"tt6d_center_basket_value"`
	TT6DCompressedAndAccurateOK bool      `json:"tt6d_compressed_and_accurate_ok"`

	// Track C: Post-Quantum FIPS 204 ML-DSA-65 & FIPS 205 SLH-DSA-SHA2-128f Attestation (pqc v0.2.0)
	RiskAttestationDigestHex    string `json:"risk_attestation_digest_hex"`
	MLDSA65PublicKeyBytes       int    `json:"mldsa65_public_key_bytes"`
	MLDSA65SignatureBytes       int    `json:"mldsa65_signature_bytes"`
	MLDSA65PublicKeySHA256Hex   string `json:"mldsa65_public_key_sha256_hex"`
	MLDSA65SignatureSHA256Hex   string `json:"mldsa65_signature_sha256_hex"`
	MLDSA65NTTAndHintLemmaOK    bool   `json:"mldsa65_ntt_and_hint_lemma_ok"`
	MLDSA65VerifiedOK           bool   `json:"mldsa65_verified_ok"`
	SLHDSA128fPublicKeyBytes    int    `json:"slhdsa128f_public_key_bytes"`
	SLHDSA128fSignatureBytes    int    `json:"slhdsa128f_signature_bytes"`
	SLHDSA128fPublicKeySHA256   string `json:"slhdsa128f_public_key_sha256"`
	SLHDSA128fSignatureSHA256   string `json:"slhdsa128f_signature_sha256"`
	SLHDSA128fVerifiedOK        bool   `json:"slhdsa128f_verified_ok"`

	// Track D: Basel III SRP31 IRRBB (6 Shocks / 19 Buckets) + BCP40 LCR + NSF30 NSFR (ledger v0.11.0)
	//          -> Exact Rational Ceiling int64 Ledger Margin Hold
	IRRBBNumBuckets              int      `json:"irrbb_num_buckets"`
	IRRBBScenarioNames           []string `json:"irrbb_scenario_names"`
	IRRBBScenarioDeltaEVEMinor   []int64  `json:"irrbb_scenario_delta_eve_minor"`
	IRRBBScenarioEVELossMinor    []int64  `json:"irrbb_scenario_eve_loss_minor"`
	IRRBBMaxEVEScenario          string   `json:"irrbb_max_eve_scenario"`
	IRRBBMaxEVELossMinor         int64    `json:"irrbb_max_eve_loss_minor"`
	IRRBBDeltaNIIParallelUpMinor int64    `json:"irrbb_delta_nii_parallel_up_minor"`
	IRRBBEVEToTier1Bps           int64    `json:"irrbb_eve_to_tier1_bps"`
	IRRBBOutlierCompliantOK      bool     `json:"irrbb_outlier_compliant_ok"`
	IRRBBAuditHashHex            string   `json:"irrbb_audit_hash_hex"`
	LCREligibleHQLAMinor         int64    `json:"lcr_eligible_hqla_minor"`
	LCRNetCashOutflowsMinor      int64    `json:"lcr_net_cash_outflows_minor"`
	LCRRatioBps                  int64    `json:"lcr_ratio_bps"`
	LCRCompliantOK               bool     `json:"lcr_compliant_ok"`
	NSFRAvailableStableMinor     int64    `json:"nsfr_available_stable_minor"`
	NSFRRequiredStableMinor      int64    `json:"nsfr_required_stable_minor"`
	NSFRRatioBps                 int64    `json:"nsfr_ratio_bps"`
	NSFRCompliantOK              bool     `json:"nsfr_compliant_ok"`
	Wave7MarginRational          string   `json:"wave7_margin_rational"`
	RequiredMarginMinor          int64    `json:"required_margin_minor"`
	RequiredMarginMinorStr       string   `json:"required_margin_minor_str"`
	SeedCashMinor                int64    `json:"seed_cash_minor"`
	SeedCashMinorStr             string   `json:"seed_cash_minor_str"`
	PostHoldCashMinor            int64    `json:"post_hold_cash_minor"`
	PostHoldCashMinorStr         string   `json:"post_hold_cash_minor_str"`
	LedgerConservationVerifiedOK bool     `json:"ledger_conservation_verified_ok"`
	AllTracksCertifiedOK         bool     `json:"all_tracks_certified_ok"`
}

func buildWave7BasketAnalyticalTT(d, n int, cWeights []float64) (*tucker.TTTensor, error) {
	h := 1.0 / float64(n+1)

	// Term 1 (exact TT rank 2): (1 + sum_{k=0}^{d-1} cWeights[k]*x_k) * prod_{k=0}^{d-1} sin(pi*x_k)
	ranks1 := make([]int, d+1)
	ranks1[0], ranks1[d] = 1, 1
	for k := 1; k < d; k++ {
		ranks1[k] = 2
	}
	dims := make([]int, d)
	cores1 := make([][]float64, d)
	for k := 0; k < d; k++ {
		dims[k] = n
		rL, rR := ranks1[k], ranks1[k+1]
		ck := make([]float64, rL*n*rR)
		for i := 0; i < n; i++ {
			x := float64(i+1) * h
			s := math.Sin(math.Pi * x)
			cx := cWeights[k] * x * s
			if k == 0 {
				ck[i*2+0] = s + cx
				ck[i*2+1] = s
			} else if k == d-1 {
				ck[0*n+i] = s
				ck[1*n+i] = cx
			} else {
				ck[(0*n+i)*2+0] = s
				ck[(1*n+i)*2+0] = cx
				ck[(1*n+i)*2+1] = s
			}
		}
		cores1[k] = ck
	}
	term1 := &tucker.TTTensor{Dims: dims, Ranks: ranks1, Cores: cores1}

	// Term 2 (exact TT rank 1): 0.4 * prod_{k=0}^{d-1} (4*x_k*(1-x_k)*exp(0.12*(k+1)*x_k))
	vecs2 := make([][]float64, d)
	for k := 0; k < d; k++ {
		vk := make([]float64, n)
		for i := 0; i < n; i++ {
			x := float64(i+1) * h
			val := 4.0 * x * (1.0 - x) * math.Exp(0.12*float64(k+1)*x)
			if k == 0 {
				val *= 0.4
			}
			vk[i] = val
		}
		vecs2[k] = vk
	}
	term2, err := tucker.NewRank1TT(vecs2)
	if err != nil {
		return nil, err
	}
	return tucker.TTAdd(term1, term2)
}

// ExecuteFrontierV170Suite executes all Wave VII + Grand Unification III v1.7.0 standalone primitives,
// attests the canonical risk digest with deterministic FIPS 204 ML-DSA-65 + FIPS 205 SLH-DSA-SHA2-128f
// post-quantum signatures, computes Basel III SRP31 IRRBB + BCP40 LCR + NSF30 NSFR regulatory metrics,
// and posts an exact int64 minor-unit reserve hold onto ledger.Engine with ZERO mvc imports.
func ExecuteFrontierV170Suite(mode string, led *ledger.Engine, req FrontierV170Request) (FrontierV170Report, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v170-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 5_000_000 // $50,000.00 in minor units
	}
	yukawaKappa := req.YukawaKappa
	if yukawaKappa <= 0 {
		yukawaKappa = 0.65
	}

	// 1. Track A1: Homotopy Pushouts, Torus T^2 & Synthetic Mayer-Vietoris (gentzen v0.8.0)
	hpRep, err := gentzen.VerifyHomotopyPushoutTorusSuite()
	if err != nil {
		return FrontierV170Report{}, err
	}
	mvRP2, err := gentzen.ComputeMayerVietorisPushout(gentzen.NewRealProjectivePlaneSpan())
	if err != nil {
		return FrontierV170Report{}, err
	}
	rp2H1Torsion := append([]int(nil), mvRP2.TorsionByDim[1]...)
	rp2TorsionOK := mvRP2.ConeCrossCheckMatch && reflect.DeepEqual(rp2H1Torsion, []int{2})

	// 2. Track A2: Alur-Dill Timed Automata ExtraLUPlus + 301ms CLS SLA Witness (timedauto v0.2.0),
	//              Conditional E-Graph DAG Schedule (egraph v0.3.0) & Provenance Datalog (datalog v0.2.0)
	slaRep, err := timedauto.VerifySettlementSLATimedSuite()
	if err != nil {
		return FrontierV170Report{}, err
	}
	lagProd, err := timedauto.ComposeTimedAutomataProduct(
		timedauto.BuildCLSPvPEngineAutomaton(340, 40, 300),
		timedauto.BuildLiquiditySLAMonitorAutomaton(300),
	)
	if err != nil {
		return FrontierV170Report{}, err
	}
	zeroClocks := map[string]float64{"x_fund": 0, "x_commit": 0, "x_poll": 0, "x_sla": 0}
	zeroRatClocks := map[string]timedauto.TimedRational{
		"x_fund":   timedauto.NewTimedRational(0, 1),
		"x_commit": timedauto.NewTimedRational(0, 1),
		"x_poll":   timedauto.NewTimedRational(0, 1),
		"x_sla":    timedauto.NewTimedRational(0, 1),
	}
	lag301Clocks := map[string]float64{"x_fund": 301, "x_commit": 301, "x_poll": 301, "x_sla": 301}
	lag301RatClocks := map[string]timedauto.TimedRational{
		"x_fund":   timedauto.NewTimedRational(301, 1),
		"x_commit": timedauto.NewTimedRational(301, 1),
		"x_poll":   timedauto.NewTimedRational(301, 1),
		"x_sla":    timedauto.NewTimedRational(301, 1),
	}
	trace301 := []timedauto.TimedTraceStep{
		{
			StepIndex:           0,
			Location:            "pvp_init|mon_idle",
			Urgent:              true,
			Delay:               0,
			DelayRational:       timedauto.NewTimedRational(0, 1),
			EntryClocks:         zeroClocks,
			ExitClocks:          zeroClocks,
			EntryClocksRational: zeroRatClocks,
			ExitClocksRational:  zeroRatClocks,
			Action:              "match_trade",
			NextLocation:        "awaiting_nostro|mon_watching",
			Resets:              []string{"x_fund", "x_poll", "x_sla"},
		},
		{
			StepIndex:           1,
			Location:            "awaiting_nostro|mon_watching",
			Urgent:              false,
			Delay:               301,
			DelayRational:       timedauto.NewTimedRational(301, 1),
			EntryClocks:         zeroClocks,
			ExitClocks:          lag301Clocks,
			EntryClocksRational: zeroRatClocks,
			ExitClocksRational:  lag301RatClocks,
			Action:              "nostro_timeout",
			NextLocation:        "pvp_liquidity_alert|mon_timeout_pending",
		},
		{
			StepIndex:           2,
			Location:            "pvp_liquidity_alert|mon_timeout_pending",
			Urgent:              true,
			Delay:               0,
			DelayRational:       timedauto.NewTimedRational(0, 1),
			EntryClocks:         lag301Clocks,
			ExitClocks:          lag301Clocks,
			EntryClocksRational: lag301RatClocks,
			ExitClocksRational:  lag301RatClocks,
			Action:              "sla_alert",
			NextLocation:        "pvp_aborted|mon_sla_breach",
		},
		{
			StepIndex:           3,
			Location:            "pvp_aborted|mon_sla_breach",
			Urgent:              false,
			Delay:               0,
			DelayRational:       timedauto.NewTimedRational(0, 1),
			EntryClocks:         lag301Clocks,
			ExitClocks:          lag301Clocks,
			EntryClocksRational: lag301RatClocks,
			ExitClocksRational:  lag301RatClocks,
		},
	}
	replay301Err := timedauto.ReplayConcreteTimedTrace(lagProd, trace301, timedauto.TimedSafetySpec{
		UnsafeLocation: "pvp_aborted|mon_sla_breach",
	})
	witness301OK := replay301Err == nil
	witness301Locs := []string{
		"pvp_init|mon_idle",
		"awaiting_nostro|mon_watching",
		"pvp_liquidity_alert|mon_timeout_pending",
		"pvp_aborted|mon_sla_breach",
	}
	witness301Times := []float64{0.0, 0.0, 301.0, 301.0}

	// E-Graph v0.3.0: ConstantAndIntervalAnalysis + ConditionalRewriteRule + ExtractDAGSharedSchedule
	analysis := egraph.NewConstantAndIntervalAnalysis()
	analysis.SetVarInterval("spread", 12.0, 48.0) // [12, 48] => strictly positive => DefinitelyNonZero()
	ag := egraph.NewAnalyzedEGraph[egraph.ConstIntervalData](analysis)
	eRoot1Expr, err := egraph.ParseExpr("(+ (* (/ (+ spread 3) (+ spread 3)) (* (+ spread 4) (+ basis 2))) (* hedge 0))")
	if err != nil {
		return FrontierV170Report{}, err
	}
	eRoot2Expr, err := egraph.ParseExpr("(+ (* (+ spread 4) (+ basis 2)) (* (+ spread 4) (+ basis 2)))")
	if err != nil {
		return FrontierV170Report{}, err
	}
	eRoot1 := ag.AddExpr(eRoot1Expr)
	eRoot2 := ag.AddExpr(eRoot2Expr)

	condRules := egraph.StandardConditionalAlgebraicRules()
	customScaleRule, err := egraph.MakeConditionalRule[egraph.ConstIntervalData](
		"nonzero-self-div-guard",
		"(/ ?u ?u)",
		"1",
		func(eg *egraph.AnalyzedEGraph[egraph.ConstIntervalData], subst map[string]egraph.EClassID) bool {
			return eg.Data(subst["?u"]).DefinitelyNonZero()
		},
	)
	if err != nil {
		return FrontierV170Report{}, err
	}
	condRules = append(condRules, customScaleRule)
	ag.SaturateConditional(condRules, 15, 4000)

	optAST, _, err := ag.ExtractOptimalAST(eRoot1, egraph.DefaultCostModel())
	if err != nil {
		return FrontierV170Report{}, err
	}
	dagSched, err := ag.ExtractDAGSharedSchedule([]egraph.EClassID{eRoot1, eRoot2}, egraph.DefaultCostModel())
	if err != nil {
		return FrontierV170Report{}, err
	}
	dagAcyclicOK := dagSched.VerifyTopologicalAndAcyclic()
	dagBeatsTreeOK := dagAcyclicOK && dagSched.SharedClasses > 0 && dagSched.TotalDAGCost < dagSched.EquivalentTreeCost

	// Datalog v0.2.0: StratifiedProgram + ExplainWhyProvenance N[X] polynomial + RewriteMagicSets
	dlProg := datalog.NewStratifiedProgram()
	if err := dlProg.LoadProgram(`
		[e1] link("desk_ny", "clearing_cls").
		[e2] link("desk_ny", "nostro_ldn").
		[e3] link("nostro_ldn", "clearing_cls").
		[e4] link("desk_ny", "custody_fra").
		[e5] link("custody_fra", "clearing_cls").
		[e6] collateral_tag("clearing_cls").
		sanctioned("shadow_hub").

		exposure_path(X, Y) :- link(X, Y).
		exposure_path(X, Z) :- link(X, Y), exposure_path(Y, Z).
		exposure_path(X, Y) :- link(X, Y), collateral_tag(Y).

		cleared_path(X, Y) :- exposure_path(X, Y), not sanctioned(Y).
		cleared_count(X, COUNT(Y)) :- cleared_path(X, Y).
	`); err != nil {
		return FrontierV170Report{}, err
	}
	for comp := 0; comp < 12; comp++ {
		for step := 0; step < 7; step++ {
			u := fmt.Sprintf("bg%d_%d", comp, step)
			v := fmt.Sprintf("bg%d_%d", comp, step+1)
			if _, err := dlProg.AddFact("link", u, v); err != nil {
				return FrontierV170Report{}, err
			}
		}
	}
	strata, err := dlProg.ComputeStrata()
	if err != nil {
		return FrontierV170Report{}, err
	}
	fullDLStats, err := dlProg.EvaluateSemiNaive()
	if err != nil {
		return FrontierV170Report{}, err
	}
	whyLineage := dlProg.ExplainWhyProvenance("exposure_path", []string{"desk_ny", "clearing_cls"})
	magicGoal, err := datalog.ParseAtom(`exposure_path("desk_ny", Target)`)
	if err != nil {
		return FrontierV170Report{}, err
	}
	magicProg, err := datalog.RewriteMagicSets(dlProg, magicGoal)
	if err != nil {
		return FrontierV170Report{}, err
	}
	magicDLStats, err := magicProg.EvaluateSemiNaive()
	if err != nil {
		return FrontierV170Report{}, err
	}
	fullGoalAns, err := dlProg.QueryAtom(magicGoal)
	if err != nil {
		return FrontierV170Report{}, err
	}
	magicGoalAns, err := magicProg.QueryAtom(magicGoal)
	if err != nil {
		return FrontierV170Report{}, err
	}
	magicExactParityOK := reflect.DeepEqual(fullGoalAns, magicGoalAns) &&
		len(magicGoalAns) == 3 &&
		magicDLStats.DerivedIDBFacts < fullDLStats.DerivedIDBFacts

	// 3. Track B: 3D Screened Yukawa FMM (fmm v0.2.0), Merton Jump-Diffusion PIDE (etdrk4 v0.2.0)
	//             & Coupled 6D 16^6 Tensor-Train Basket PDE (tucker v0.2.0)
	plume := fmm.BuildClustered3DPlumeBenchmark(256, 1.0)
	fmmRes, err := fmm.Solve3DScreenedYukawaFMM(context.Background(), fmm.Solve3DRequest{
		Name:              "wave7-yukawa-plume-256",
		Particles:         plume,
		OrderP:            10,
		YukawaKappa:       yukawaKappa,
		OpeningTheta:      0.38,
		MaxLeafCapacity:   24,
		Workers:           4,
		VerifyDirectNBody: true,
	})
	if err != nil {
		return FrontierV170Report{}, err
	}
	directPot, _, _, _, err := fmm.DirectEvaluate3D(context.Background(), plume, yukawaKappa)
	if err != nil {
		return FrontierV170Report{}, err
	}
	var diffSq, refSq float64
	for i := range directPot {
		d := fmmRes.Potentials[i] - directPot[i]
		diffSq += d * d
		refSq += directPot[i] * directPot[i]
	}
	indepRelL2 := math.Sqrt(diffSq / refSq)
	fmmAccOK := fmmRes.PotentialRelL2Error < 1e-6 && indepRelL2 < 1e-6 && fmmRes.ZeroNetForceNewtonThirdLawVerified

	mertonStrikes := []float64{85, 90, 95, 100, 105, 110, 115}
	mertonPIDE := make([]float64, len(mertonStrikes))
	mertonExact := make([]float64, len(mertonStrikes))
	var mertonMaxAbsErr float64
	var mertonATMCall float64
	for i, kStrike := range mertonStrikes {
		mReq := etdrk4.MertonJumpPIDERequest{
			Spot:          100.0,
			Strike:        kStrike,
			Rate:          0.05,
			Dividend:      0.015,
			Sigma:         0.20,
			Maturity:      0.50,
			JumpIntensity: 0.75,
			JumpMean:      -0.10,
			JumpStd:       0.16,
			IsCall:        true,
			FourierModes:  2048,
			LogDomainHalf: 9.0,
			Steps:         24,
		}
		mRes, mErr := etdrk4.SolveMertonJumpPIDEETDRK4(mReq)
		if mErr != nil {
			return FrontierV170Report{}, mErr
		}
		exPrice, exErr := etdrk4.MertonExactEuropeanOption(mReq)
		if exErr != nil {
			return FrontierV170Report{}, exErr
		}
		mertonPIDE[i] = mRes.PIDEPrice
		mertonExact[i] = exPrice
		absErr := math.Abs(mRes.PIDEPrice - exPrice)
		if absErr > mertonMaxAbsErr {
			mertonMaxAbsErr = absErr
		}
		if kStrike == 100.0 {
			mertonATMCall = mRes.PIDEPrice
		}
	}
	mertonOK := mertonMaxAbsErr < 1e-4 && mertonATMCall > 0

	// Adaptive ETDRK4(3) controller verification on 16 stiff dissipation modes
	const nModes = 16
	lam := make([]complex128, nModes)
	u0 := make([]complex128, nModes)
	for m := 0; m < nModes; m++ {
		kf := float64(m + 1)
		lam[m] = complex(-0.5*kf*kf-0.02*kf*kf*kf*kf, 0)
		u0[m] = complex(1.0/float64((m+1)*(m+1)), 0)
	}
	adaptRes, err := etdrk4.IntegrateAdaptiveETDRK43(etdrk4.AdaptiveETDRK43Request{
		Lambda: lam,
		Nonlinear: func(_ float64, uHat []complex128) []complex128 {
			out := make([]complex128, len(uHat))
			for j, v := range uHat {
				rv := real(v)
				out[j] = complex(-0.05*rv*rv, 0)
			}
			return out
		},
		T0:          0.0,
		TEnd:        0.4,
		U0:          u0,
		InitialStep: 0.05,
		ATol:        1e-9,
		RTol:        1e-8,
	})
	if err != nil {
		return FrontierV170Report{}, err
	}

	// Coupled 6D 16^6 = 16,777,216-node basket PDE via MPO + SolveTTALS
	const ttDim = 6
	const ttGridN = 16
	ttDiff := []float64{0.50, 0.42, 0.38, 0.45, 0.52, 0.40}
	ttDrift := []float64{0.08, -0.05, 0.06, -0.04, 0.07, 0.03}
	ttCorr := []float64{0.12, -0.08, 0.10, 0.09, -0.07}
	ttWeights := []float64{0.35, -0.20, 0.45, 0.15, -0.30, 0.25}

	ttOp, err := tucker.NewCoupledBasketEllipticTTOperator(ttDim, ttGridN, ttDiff, ttDrift, ttCorr, 0.25, 0.15)
	if err != nil {
		return FrontierV170Report{}, err
	}
	exactBasketTT, err := buildWave7BasketAnalyticalTT(ttDim, ttGridN, ttWeights)
	if err != nil {
		return FrontierV170Report{}, err
	}
	rhsRaw, err := tucker.ApplyTTOperator(ttOp, exactBasketTT)
	if err != nil {
		return FrontierV170Report{}, err
	}
	rhsTT, err := tucker.TTRound(rhsRaw, 1e-14, 0)
	if err != nil {
		return FrontierV170Report{}, err
	}
	alsRes, err := tucker.SolveTTALS(ttOp, rhsTT, tucker.TTALSConfig{
		MaxSweeps:    5,
		SolutionRank: 4,
		Tolerance:    1e-11,
	})
	if err != nil {
		return FrontierV170Report{}, err
	}
	ttSliceX := make([]float64, ttGridN)
	ttSliceVals := make([]float64, ttGridN)
	ttCrossVals := make([]float64, ttGridN)
	hStep := 1.0 / float64(ttGridN+1)
	for j := 0; j < ttGridN; j++ {
		ttSliceX[j] = float64(j+1) * hStep
		ttSliceVals[j] = alsRes.Solution.EvalEntry([]int{j, 7, 7, 8, 8, j})
		ttCrossVals[j] = alsRes.Solution.EvalEntry([]int{j, ttGridN - 1 - j, 7, 8, 7, 8})
	}
	ttCenterVal := alsRes.Solution.EvalEntry([]int{7, 7, 7, 7, 7, 7})
	ttOK := alsRes.Converged &&
		int64(alsRes.DenseElements) == 16_777_216 &&
		alsRes.CompressionRatio > 10_000.0 &&
		alsRes.RelativeResidual < 1e-8

	// 4. Track D: Basel III SRP31 IRRBB (6 Shocks / 19 Buckets) + BCP40 LCR + NSF30 NSFR (ledger v0.11.0)
	scaleFactor := max(int64(1), notional/1_000_000)
	irrbbRep, err := ledger.ComputeIRRBBStandardized(ledger.IRRBBPortfolioInput{
		PortfolioID:       "EQ-LAB-WAVE7-IRRBB-" + runID,
		Currency:          ccy,
		Tier1CapitalMinor: 40_000_000 * scaleFactor,
		BaseYieldCurveBps: 300,
		Cashflows: []ledger.IRRBBRepricingCashflow{
			{PositionID: "dep-overnight", Side: "LIABILITY", Bucket: ledger.IRRBBBucketOvernight, AmountMinor: 8_000_000 * scaleFactor},
			{PositionID: "dep-1m-3m", Side: "LIABILITY", Bucket: ledger.IRRBBBucket1MTo3M, AmountMinor: 5_000_000 * scaleFactor},
			{PositionID: "dep-6m-9m", Side: "LIABILITY", Bucket: ledger.IRRBBBucket6MTo9M, AmountMinor: 3_000_000 * scaleFactor},
			{PositionID: "loan-150d", Side: "ASSET", MaturityDays: 150, AmountMinor: 2_500_000 * scaleFactor},
			{PositionID: "swap-18m", Side: "ASSET", Bucket: ledger.IRRBBBucket1YTo1_5Y, AmountMinor: 2_500_000 * scaleFactor},
			{PositionID: "note-3.5y", Side: "ASSET", Bucket: ledger.IRRBBBucket3YTo4Y, AmountMinor: 3_000_000 * scaleFactor},
			{PositionID: "bond-5.5y", Side: "ASSET", Bucket: ledger.IRRBBBucket5YTo6Y, AmountMinor: 3_500_000 * scaleFactor},
			{PositionID: "mtg-12y", Side: "ASSET", Bucket: ledger.IRRBBBucket10YTo15Y, AmountMinor: 4_500_000 * scaleFactor},
			{PositionID: "ust-22y", Side: "ASSET", Bucket: ledger.IRRBBBucketGT20Y, AmountMinor: 3_500_000 * scaleFactor},
		},
	})
	if err != nil {
		return FrontierV170Report{}, err
	}
	irrbbScenNames := make([]string, len(irrbbRep.Scenarios))
	irrbbDeltaEVE := make([]int64, len(irrbbRep.Scenarios))
	irrbbEVELoss := make([]int64, len(irrbbRep.Scenarios))
	for i, sc := range irrbbRep.Scenarios {
		irrbbScenNames[i] = string(sc.Scenario)
		irrbbDeltaEVE[i] = sc.EVEChangeMinor
		irrbbEVELoss[i] = sc.EVELossMinor
	}
	irrbbOK := len(irrbbRep.Buckets) == 19 &&
		len(irrbbRep.Scenarios) == 6 &&
		irrbbRep.MaxEVELossMinor > 0 &&
		!irrbbRep.OutlierBreached

	lcrRep, err := ledger.ComputeBaselLCR(ledger.BaselLCRInput{
		InstitutionID: "EQ-LAB-WAVE7-" + runID,
		Currency:      ccy,
		HQLAAssets: []ledger.LCRHQLAAsset{
			{AssetID: "fed-reserves", Level: ledger.LCRHQLALevel1, MarketValueMinor: 12_000_000 * scaleFactor},
			{AssetID: "agency-mbs-2a", Level: ledger.LCRHQLALevel2A, MarketValueMinor: 8_000_000 * scaleFactor},
			{AssetID: "rmbs-2b", Level: ledger.LCRHQLALevel2BRMBS, MarketValueMinor: 3_200_000 * scaleFactor},
			{AssetID: "ig-corp-2b", Level: ledger.LCRHQLALevel2B, MarketValueMinor: 3_200_000 * scaleFactor},
		},
		CashOutflows: []ledger.LCRCashOutflow{
			{CategoryID: "retail-stable", AmountMinor: 80_000_000 * scaleFactor, RunOffRateBps: 300},
			{CategoryID: "wholesale-nonop", AmountMinor: 54_000_000 * scaleFactor, RunOffRateBps: 4000},
		},
		CashInflows: []ledger.LCRCashInflow{
			{CategoryID: "performing-wholesale", AmountMinor: 40_000_000 * scaleFactor, InflowRateBps: 5000},
		},
	})
	if err != nil {
		return FrontierV170Report{}, err
	}

	nsfrRep, err := ledger.ComputeBaselNSFR(ledger.BaselNSFRInput{
		InstitutionID: "EQ-LAB-WAVE7-" + runID,
		Currency:      ccy,
		FundingItems: []ledger.NSFRFundingItem{
			{ItemID: "tier1-capital", Tier: ledger.NSFRASFCapitalAndLongTerm100, CarryingAmountMinor: 30_000_000 * scaleFactor},
			{ItemID: "stable-retail", Tier: ledger.NSFRASFStableRetail95, CarryingAmountMinor: 80_000_000 * scaleFactor},
			{ItemID: "operational-corp", Tier: ledger.NSFRASFWholesaleOperational50, CarryingAmountMinor: 40_000_000 * scaleFactor},
			{ItemID: "short-interbank", Tier: ledger.NSFRASFShortTermFinancial0, CarryingAmountMinor: 30_000_000 * scaleFactor},
		},
		AssetItems: []ledger.NSFRAssetItem{
			{ItemID: "cb-reserves", Tier: ledger.NSFRRSFCashAndCentralBank0, CarryingAmountMinor: 20_000_000 * scaleFactor},
			{ItemID: "ust-level1", Tier: ledger.NSFRRSFUnencumberedLevel1_5, CarryingAmountMinor: 20_000_000 * scaleFactor},
			{ItemID: "res-mortgages", Tier: ledger.NSFRRSFResidentialMortgage65, CarryingAmountMinor: 80_000_000 * scaleFactor},
			{ItemID: "corp-loans", Tier: ledger.NSFRRSFPerformingLoans85, CarryingAmountMinor: 60_000_000 * scaleFactor},
			{ItemID: "undrawn-lines", Tier: ledger.NSFRRSFOffBalanceCommitment5, CarryingAmountMinor: 20_000_000 * scaleFactor},
		},
	})
	if err != nil {
		return FrontierV170Report{}, err
	}

	// Combine worst-case IRRBB DeltaEVE shock + 6D TT-ALS basket center value + Merton jump-tail multiplier
	// in exact *big.Rat ceiling rounding to int64 minor units!
	ttMertonFactor := 0.015*math.Abs(ttCenterVal) + 0.0025*mertonATMCall
	ttMertonUpliftRat := new(big.Rat).Mul(
		big.NewRat(notional, 1),
		new(big.Rat).SetFloat64(ttMertonFactor),
	)
	totalHoldRat := new(big.Rat).SetInt64(irrbbRep.MaxEVELossMinor)
	totalHoldRat.Add(totalHoldRat, ttMertonUpliftRat)
	holdMinor, err := CeilingMinorFromBigRat(totalHoldRat)
	if err != nil {
		return FrontierV170Report{}, err
	}
	if holdMinor <= 0 {
		holdMinor = irrbbRep.MaxEVELossMinor
	}

	// 5. Track C: Post-Quantum FIPS 204 ML-DSA-65 & FIPS 205 SLH-DSA-SHA2-128f Attestation (pqc v0.2.0)
	canonicalAttest := fmt.Sprintf(
		"rawgo:v1.7.0|run=%s|ccy=%s|torus=%v|rp2=%v|lu=%d/%d|egraph=%.2f/%.2f|dl=%s|fmm=%.3e|merton=%.6f|tt6d=%.2f|irrbb=%s:%d|lcr=%d|nsfr=%d|hold=%d",
		runID,
		ccy,
		hpRep.MayerVietorisTorusBetti,
		rp2H1Torsion,
		slaRep.CompliantExtraLUPlusZones,
		slaRep.CompliantNormalizeKZones,
		dagSched.TotalDAGCost,
		dagSched.EquivalentTreeCost,
		whyLineage.PolynomialString,
		fmmRes.PotentialRelL2Error,
		mertonATMCall,
		alsRes.CompressionRatio,
		irrbbRep.MaxEVEShockScenario,
		irrbbRep.MaxEVELossMinor,
		lcrRep.LCRBps,
		nsfrRep.NSFRBps,
		holdMinor,
	)
	riskDigest := sha256.Sum256([]byte(canonicalAttest))
	pqcCtx := "rawgo/v1.7.0/wave7-risk-attestation"

	mldsaSeed := sha256.Sum256([]byte("rawgo:v170:pqc:mldsa65:" + runID))
	mldsaKP, err := pqc.DeriveMLDSAKeyPairFromSeed(pqc.MLDSA65, mldsaSeed)
	if err != nil {
		return FrontierV170Report{}, err
	}
	mldsaSig, err := pqc.SignMLDSA(mldsaKP, riskDigest[:], pqcCtx, true)
	if err != nil {
		return FrontierV170Report{}, err
	}
	mldsaVerifyOK := pqc.VerifyMLDSA(pqc.MLDSA65, mldsaKP.PublicKeyBytes, riskDigest[:], mldsaSig, pqcCtx) == nil

	// Verify ML-DSA Dilithium ring NTT/InvNTT & FIPS 204 Decompose / UseHint Lemma 1
	var testPoly pqc.MLDSAPoly
	for i := 0; i < pqc.MLDSAN; i++ {
		testPoly[i] = int32((i*7919 + 104729) % int(pqc.MLDSAQ))
	}
	nttRoundTripOK := pqc.MLDSAInvNTT256(pqc.MLDSANTT256(testPoly)) == testPoly
	const gamma2_65 int32 = (pqc.MLDSAQ - 1) / 32
	rSample := int32(4190209)
	zSample := int32(12045)
	r1Sample, r0Sample := pqc.MLDSADecompose(rSample, gamma2_65)
	decompRecomb := ((int64(r1Sample)*int64(2*gamma2_65)+int64(r0Sample))%int64(pqc.MLDSAQ) + int64(pqc.MLDSAQ)) % int64(pqc.MLDSAQ)
	rzSample := int32((int64(rSample) + int64(zSample)) % int64(pqc.MLDSAQ))
	hintBit := pqc.MLDSAMakeHint(zSample, rSample, gamma2_65)
	hintLemmaOK := (decompRecomb == int64(rSample)) &&
		(pqc.MLDSAUseHint(hintBit, rSample, gamma2_65) == pqc.MLDSAHighBits(rzSample, gamma2_65))
	mldsaLatticeOK := nttRoundTripOK && hintLemmaOK

	slhSeedA := sha256.Sum256([]byte("rawgo:v170:pqc:slhdsa128f:a:" + runID))
	slhSeedB := sha256.Sum256([]byte("rawgo:v170:pqc:slhdsa128f:b:" + runID))
	slhSeed48 := make([]byte, 48)
	copy(slhSeed48[:32], slhSeedA[:])
	copy(slhSeed48[32:], slhSeedB[:16])
	slhKP, err := pqc.GenerateSLHDSAKeyPairFromSeed(pqc.SLHDSASHA2_128f, slhSeed48)
	if err != nil {
		return FrontierV170Report{}, err
	}
	slhSig, err := pqc.SignSLHDSA(slhKP, riskDigest[:], pqcCtx, true)
	if err != nil {
		return FrontierV170Report{}, err
	}
	slhVerifyOK := pqc.VerifySLHDSA(pqc.SLHDSASHA2_128f, slhKP.PublicKeyBytes, riskDigest[:], slhSig, pqcCtx) == nil

	mldsaPKHash := sha256.Sum256(mldsaKP.PublicKeyBytes)
	mldsaSigHash := sha256.Sum256(mldsaSig)
	slhPKHash := sha256.Sum256(slhKP.PublicKeyBytes)
	slhSigHash := sha256.Sum256(slhSig)

	// 6. Post exact double-entry margin hold onto ledger.Engine
	seedCashMinor := max(int64(25_000_000), holdMinor+7_500_000) // >= $250,000.00 deterministic desk reserve
	acctMode := strings.TrimSpace(mode)
	if acctMode == "" {
		acctMode = "standalone"
	}
	cashAcct := fmt.Sprintf("lab:%s:v170:%s:cash", acctMode, runID)
	holdAcct := fmt.Sprintf("lab:%s:v170:%s:hold", acctMode, runID)
	if led.Balance(cashAcct)+led.Balance(holdAcct) == 0 {
		if _, err := led.Mint("mint-v170-"+acctMode+"-"+runID, cashAcct, seedCashMinor); err != nil {
			return FrontierV170Report{}, err
		}
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v170-hold-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v170-hold-" + acctMode + "-" + runID,
		Description:    "v170-irrbb-tt6d-merton-pqc-margin-hold",
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: holdMinor, Currency: ccy},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: holdMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV170Report{}, err
	}
	postCash := led.Balance(cashAcct)
	postHold := led.Balance(holdAcct)
	conserved := (seedCashMinor-holdMinor == postCash) &&
		(postCash+postHold == seedCashMinor) &&
		(postHold == holdMinor)

	allOK := hpRep.AllChecksPassed &&
		rp2TorsionOK &&
		slaRep.AllChecksPassed &&
		witness301OK &&
		dagBeatsTreeOK &&
		whyLineage.Found &&
		len(whyLineage.MinimalWitnessSets) == 3 &&
		magicExactParityOK &&
		fmmAccOK &&
		mertonOK &&
		adaptRes.AcceptedSteps > 0 &&
		adaptRes.PhiTableCacheHits > 0 &&
		ttOK &&
		mldsaLatticeOK &&
		mldsaVerifyOK &&
		slhVerifyOK &&
		irrbbOK &&
		lcrRep.Compliant &&
		nsfrRep.Compliant &&
		conserved

	return FrontierV170Report{
		Mode:                          mode,
		RunID:                         runID,
		Currency:                      ccy,
		PushoutBetaAndApdGlueOK:       hpRep.PushoutPointBetaVerified && hpRep.PushoutDependentApdGlueVerified,
		SuspensionBoolS1EquivOK:       hpRep.SuspensionBoolS1EquivVerified && hpRep.SuspensionMeridLoopMappedToS1Loop,
		SuspensionMeridWinding:        hpRep.SuspensionMeridWindingNumber,
		TorusSurfCommutativityOK:      hpRep.TorusSurfCommutativityVerified,
		TorusEncodeDecodeOK:           hpRep.TorusEncodeDecodeRoundTripVerified,
		TorusPQWinding:                hpRep.TorusPQWinding,
		TorusQPWinding:                hpRep.TorusQPWinding,
		TorusCommutatorWinding:        hpRep.TorusCommutatorWinding,
		WedgeS1S1NonAbelianSepOK:      hpRep.WedgeS1S1NonAbelianSeparated,
		MayerVietorisS1Betti:          hpRep.MayerVietorisS1Betti,
		MayerVietorisS2Betti:          hpRep.MayerVietorisS2Betti,
		MayerVietorisTorusBetti:       hpRep.MayerVietorisTorusBetti,
		MayerVietorisRP2H1Torsion:     rp2H1Torsion,
		MayerVietorisExactnessOK:      hpRep.MayerVietorisExactnessVerified,
		HomotopyPushoutTorusSuiteOK:   hpRep.AllChecksPassed && rp2TorsionOK,
		TimedSLADeadlineMs:            slaRep.SLADeadlineMs,
		TimedCompliantWindowSafeOK:    slaRep.CompliantWindowSafe && slaRep.CompliantSettledReachable,
		TimedExtraLUPlusZones:         slaRep.CompliantExtraLUPlusZones,
		TimedNormalizeKZones:          slaRep.CompliantNormalizeKZones,
		TimedExtraLUPlusCoarserOK:     slaRep.ExtraLUPlusStrictlyCoarser,
		TimedReachabilityExactOK:      slaRep.ReachabilityEquivalenceExact,
		TimedLaggingBreachDetectedOK:  slaRep.LaggingNostroBreachDetected && slaRep.LaggingWitnessReplayVerified,
		TimedSuiteWitnessRationalMs:   slaRep.LaggingWitnessRationalMs,
		TimedWitness301MsReplayOK:     witness301OK,
		TimedWitness301MsLocations:    witness301Locs,
		TimedWitness301MsTimestamps:   witness301Times,
		EGraphConditionalSimplified:   optAST.String(),
		EGraphDAGSharedClasses:        dagSched.SharedClasses,
		EGraphTotalDAGCost:            dagSched.TotalDAGCost,
		EGraphEquivalentTreeCost:      dagSched.EquivalentTreeCost,
		EGraphDAGBeatsTreeOK:          dagBeatsTreeOK,
		DatalogStrataCount:            len(strata),
		DatalogWhyProvenancePoly:      whyLineage.PolynomialString,
		DatalogMinimalWitnessCount:    len(whyLineage.MinimalWitnessSets),
		DatalogFullDerivedIDBFacts:    fullDLStats.DerivedIDBFacts,
		DatalogMagicDerivedIDBFacts:   magicDLStats.DerivedIDBFacts,
		DatalogMagicSetsExactParityOK: magicExactParityOK,
		FMM3DParticles:                fmmRes.NumParticles,
		FMM3DOrderP:                   fmmRes.OrderP,
		FMM3DYukawaKappa:              fmmRes.YukawaKappa,
		FMM3DPotentialRelL2Err:        fmmRes.PotentialRelL2Error,
		FMM3DFieldRelL2Err:            fmmRes.FieldRelL2Error,
		FMM3DNewtonThirdLawOK:         fmmRes.ZeroNetForceNewtonThirdLawVerified,
		FMM3DAccuracyUnder1e6OK:       fmmAccOK,
		MertonStrikes:                 mertonStrikes,
		MertonPIDEPrices:              mertonPIDE,
		MertonExactPrices:             mertonExact,
		MertonATMCallPIDE:             mertonATMCall,
		MertonMaxAbsErr:               mertonMaxAbsErr,
		MertonAgreementUnder1e4OK:     mertonOK,
		ETDRK43AcceptedSteps:          adaptRes.AcceptedSteps,
		ETDRK43PhiCacheHits:           adaptRes.PhiTableCacheHits,
		TT6DDimensions:                ttDim,
		TT6DGridPerAxis:               ttGridN,
		TT6DDenseNodes:                int64(alsRes.DenseElements),
		TT6DStorageElements:           alsRes.StorageElements,
		TT6DCompressionRatio:          alsRes.CompressionRatio,
		TT6DRelativeResidual:          alsRes.RelativeResidual,
		TT6DSweepsExecuted:            alsRes.SweepsExecuted,
		TT6DSliceGridX:                ttSliceX,
		TT6DSliceValues:               ttSliceVals,
		TT6DCrossSliceValues:          ttCrossVals,
		TT6DCenterBasketValue:         ttCenterVal,
		TT6DCompressedAndAccurateOK:   ttOK,
		RiskAttestationDigestHex:      hex.EncodeToString(riskDigest[:]),
		MLDSA65PublicKeyBytes:         len(mldsaKP.PublicKeyBytes),
		MLDSA65SignatureBytes:         len(mldsaSig),
		MLDSA65PublicKeySHA256Hex:     hex.EncodeToString(mldsaPKHash[:]),
		MLDSA65SignatureSHA256Hex:     hex.EncodeToString(mldsaSigHash[:]),
		MLDSA65NTTAndHintLemmaOK:      mldsaLatticeOK,
		MLDSA65VerifiedOK:             mldsaVerifyOK,
		SLHDSA128fPublicKeyBytes:      len(slhKP.PublicKeyBytes),
		SLHDSA128fSignatureBytes:      len(slhSig),
		SLHDSA128fPublicKeySHA256:     hex.EncodeToString(slhPKHash[:]),
		SLHDSA128fSignatureSHA256:     hex.EncodeToString(slhSigHash[:]),
		SLHDSA128fVerifiedOK:          slhVerifyOK,
		IRRBBNumBuckets:               len(irrbbRep.Buckets),
		IRRBBScenarioNames:            irrbbScenNames,
		IRRBBScenarioDeltaEVEMinor:    irrbbDeltaEVE,
		IRRBBScenarioEVELossMinor:     irrbbEVELoss,
		IRRBBMaxEVEScenario:           string(irrbbRep.MaxEVEShockScenario),
		IRRBBMaxEVELossMinor:          irrbbRep.MaxEVELossMinor,
		IRRBBDeltaNIIParallelUpMinor:  irrbbRep.DeltaNIIParallelUpMinor,
		IRRBBEVEToTier1Bps:            irrbbRep.EVEToTier1Bps,
		IRRBBOutlierCompliantOK:       !irrbbRep.OutlierBreached,
		IRRBBAuditHashHex:             irrbbRep.AuditHashHex,
		LCREligibleHQLAMinor:          lcrRep.EligibleHQLAMinor,
		LCRNetCashOutflowsMinor:       lcrRep.NetCashOutflowsMinor,
		LCRRatioBps:                   lcrRep.LCRBps,
		LCRCompliantOK:                lcrRep.Compliant,
		NSFRAvailableStableMinor:      nsfrRep.AvailableStableFundingMinor,
		NSFRRequiredStableMinor:       nsfrRep.RequiredStableFundingMinor,
		NSFRRatioBps:                  nsfrRep.NSFRBps,
		NSFRCompliantOK:               nsfrRep.Compliant,
		Wave7MarginRational:           totalHoldRat.RatString(),
		RequiredMarginMinor:           holdMinor,
		RequiredMarginMinorStr:        strconv.FormatInt(holdMinor, 10),
		SeedCashMinor:                 seedCashMinor,
		SeedCashMinorStr:              strconv.FormatInt(seedCashMinor, 10),
		PostHoldCashMinor:             postCash,
		PostHoldCashMinorStr:          strconv.FormatInt(postCash, 10),
		LedgerConservationVerifiedOK:  conserved,
		AllTracksCertifiedOK:          allOK,
	}, nil
}
