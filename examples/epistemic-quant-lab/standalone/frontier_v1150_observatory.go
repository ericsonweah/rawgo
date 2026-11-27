package standalone

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admm"
	"github.com/ericsonweah/rawgo/primitives/angluin"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/lbm"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/networksimplex"
	"github.com/ericsonweah/rawgo/primitives/sqp"
	"github.com/ericsonweah/rawgo/primitives/vass"
)

// FrontierV1150Request configures an end-to-end standalone <-> MVC parity evaluation across all
// RawGo v1.15.0 Frontier Wave X & Grand Unification VI primitives:
//   - gentzen v0.11.0        (Alexander-Whitney Cap Product & Integral/Mod-2 Poincare Duality on S^2, T^2, Sigma_2 vs Klein Bottle K, Postnikov Towers & Sq^2 k-Invariants, and Cellular Whitehead Homotopy Equivalence)
//   - angluin v0.2.0         (Kearns-Vazirani Discrimination-Tree + Rivest-Schapire O(log |w|) Active DFA & Reactive Mealy Protocol Learning)
//   - vass v0.2.0            (Abdulla-Cerans-Jonsson-Tsay Backward WSTS Coverability, Rackoff omega-Boundedness Witnesses & Farkas/SNF Necessary Reachability Equations)
//   - admm v0.2.0            (Safeguarded Type-II Anderson-Accelerated + Boyd Adaptive-Rho ADMM for Ill-Conditioned Sparse Factor Replication)
//   - sqp v0.2.0             (Powell-Damped BFGS Fletcher-Leyffer Filter-SQP with Maratos Second-Order Correction on HS71 & Curved Rosenbrock)
//   - lbm v0.2.0             (2D D2Q9 Lallemand-Luo MRT Lattice-Boltzmann Navier-Stokes Lid-Driven Cavity at Re=100 & Zou-He Plane Poiseuille Channel)
//   - ledger v0.14.0         (Basel III CRE40-44 SEC-IRBA Senior/Mezzanine/Equity Tranche RWA, RBC25 72.5% Output Floor + MDA Stack & ISO 20022 colr.016.001.05 Triparty Valuation)
//   - networksimplex v0.2.0  (Cunningham Strongly-Feasible Spanning-Tree Primal Network Simplex Collateral Mobilization with Exact Complementary Slackness)
type FrontierV1150Request struct {
	RunID                  string  `json:"run_id"`
	Currency               string  `json:"currency"`
	PortfolioNotionalMinor int64   `json:"portfolio_notional_minor"`
	CavityLatticeSize      int     `json:"cavity_lattice_size,omitempty"`
	OutputFloorRate        float64 `json:"output_floor_rate,omitempty"`
}

// FrontierWave10Request aliases FrontierV1150Request for /api/lab/frontier-wave10 ergonomics.
type FrontierWave10Request = FrontierV1150Request

// FrontierV1150Report captures 100% deterministic outputs across all Frontier Wave X & v1.15.0 tracks
// so standalone <-> MVC reflect.DeepEqual JSON parity holds bit-for-bit with zero mvc imports.
type FrontierV1150Report struct {
	Mode     string `json:"mode"`
	RunID    string `json:"run_id"`
	Currency string `json:"currency"`

	// 1. Poincare Duality, Postnikov Towers & Whitehead Homotopy Equivalence (gentzen v0.11.0)
	SphereS2PoincareOK          bool   `json:"sphere_s2_poincare_ok"`
	TorusT2BettiZ               []int  `json:"torus_t2_betti_z"`
	TorusT2IntersectionDetAbs   int    `json:"torus_t2_intersection_det_abs"`
	TorusT2IntegralPoincareOK   bool   `json:"torus_t2_integral_poincare_ok"`
	Genus2Sigma2BettiZ          []int  `json:"genus2_sigma2_betti_z"`
	Genus2Sigma2EulerChar       int    `json:"genus2_sigma2_euler_char"`
	Genus2Sigma2PoincareOK      bool   `json:"genus2_sigma2_poincare_ok"`
	KleinOrientableZ            bool   `json:"klein_orientable_z"`
	KleinIntegralPoincareHolds  bool   `json:"klein_integral_poincare_holds"`
	KleinMod2PoincareHolds      bool   `json:"klein_mod2_poincare_holds"`
	KleinIntegralBetti          []int  `json:"klein_integral_betti"`
	KleinMod2Betti              []int  `json:"klein_mod2_betti"`
	KleinH1Torsion              []int  `json:"klein_h1_torsion"`
	KleinH2CohomologyTorsion    []int  `json:"klein_h2_cohomology_torsion"`
	PostnikovS2K3SteenrodExpr   string `json:"postnikov_s2_k3_steenrod_expr"`
	PostnikovS2Stage3BettiQ     []int  `json:"postnikov_s2_stage3_betti_q"`
	PostnikovSplitKZ23BettiQ    []int  `json:"postnikov_split_kz23_betti_q"`
	PostnikovTwistedSq2Order    int    `json:"postnikov_twisted_sq2_order"`
	PostnikovNonSplitSeparatedOK bool  `json:"postnikov_non_split_separated_ok"`
	WhiteheadDeg1EquivOK        bool   `json:"whitehead_deg1_equiv_ok"`
	WhiteheadDeg2RationalOnlyOK bool   `json:"whitehead_deg2_rational_only_ok"`
	WhiteheadDeg2ConeH2Label    string `json:"whitehead_deg2_cone_h2_label"`
	GentzenV110CertifiedOK      bool   `json:"gentzen_v110_certified_ok"`

	// 2. Discrimination-Tree Active Automata Learning (angluin v0.2.0) & Infinite-State VASS Coverability (vass v0.2.0)
	DFADiscTreeStates           int     `json:"dfa_disc_tree_states"`
	DFADiscTreeMQs              int     `json:"dfa_disc_tree_mqs"`
	DFADiscTreeBinSearchMQs     int     `json:"dfa_disc_tree_bin_search_mqs"`
	DFATableBaselineMQs         int     `json:"dfa_table_baseline_mqs"`
	DFAMQSpeedup                float64 `json:"dfa_mq_speedup"`
	MealyProtocolStates         int     `json:"mealy_protocol_states"`
	MealyProtocolOQs            int     `json:"mealy_protocol_oqs"`
	MealyProtocolEQs            int     `json:"mealy_protocol_eqs"`
	AngluinCertifiedOK          bool    `json:"angluin_certified_ok"`
	VASSBatchTargetCoverableOK  bool    `json:"vass_batch_target_coverable_ok"`
	VASSBatchWitnessLen         int     `json:"vass_batch_witness_len"`
	VASSMutexBreachUncoverableOK bool   `json:"vass_mutex_breach_uncoverable_ok"`
	VASSAntichainBasisSize      int     `json:"vass_antichain_basis_size"`
	VASSCounterBounds           []int   `json:"vass_counter_bounds"`
	VASSOmegaPumpVerifiedOK     bool    `json:"vass_omega_pump_verified_ok"`
	VASSFarkasPrunedReason      string  `json:"vass_farkas_pruned_reason"`
	VASSModularGCDDivisor       int     `json:"vass_modular_gcd_divisor"`
	VASSCertifiedOK             bool    `json:"vass_certified_ok"`

	// 3. Safeguarded Type-II AA-ADMM (admm v0.2.0), Filter-SQP + SOC (sqp v0.2.0) & D2Q9 MRT LBM CFD (lbm v0.2.0)
	AAADMMIterations            int       `json:"aa_admm_iterations"`
	PlainADMMIterations         int       `json:"plain_admm_iterations"`
	AAADMMSpeedup               float64   `json:"aa_admm_speedup"`
	AAADMMPrimalResidual        float64   `json:"aa_admm_primal_residual"`
	AAADMMDualResidual          float64   `json:"aa_admm_dual_residual"`
	AAADMMAcceptedSteps         int       `json:"aa_admm_accepted_steps"`
	AAADMMNonZeroSupport        int       `json:"aa_admm_non_zero_support"`
	AAADMMCheckpointBudgets     []int     `json:"aa_admm_checkpoint_budgets"`
	AAADMMResidualCurve         []float64 `json:"aa_admm_residual_curve"`
	PlainADMMResidualCurve      []float64 `json:"plain_admm_residual_curve"`
	AAADMMCertifiedOK           bool      `json:"aa_admm_certified_ok"`
	SQPHS71Iterations           int       `json:"sqp_hs71_iterations"`
	SQPHS71Objective            float64   `json:"sqp_hs71_objective"`
	SQPHS71KKTResidual          float64   `json:"sqp_hs71_kkt_residual"`
	SQPHS71KKTHistory           []float64 `json:"sqp_hs71_kkt_history"`
	SQPRosenbrockIterations     int       `json:"sqp_rosenbrock_iterations"`
	SQPRosenbrockObjective      float64   `json:"sqp_rosenbrock_objective"`
	SQPRosenbrockKKTResidual    float64   `json:"sqp_rosenbrock_kkt_residual"`
	SQPRosenbrockSOCAccepted    int       `json:"sqp_rosenbrock_soc_accepted"`
	SQPCertifiedOK              bool      `json:"sqp_certified_ok"`
	LBMCavitySize               int       `json:"lbm_cavity_size"`
	LBMCavityReynolds           float64   `json:"lbm_cavity_reynolds"`
	LBMCavitySteps              int       `json:"lbm_cavity_steps"`
	LBMCavityMassError          float64   `json:"lbm_cavity_mass_error"`
	LBMCavityVortexX            float64   `json:"lbm_cavity_vortex_x"`
	LBMCavityVortexY            float64   `json:"lbm_cavity_vortex_y"`
	LBMCavityMinCenterUx        float64   `json:"lbm_cavity_min_center_ux"`
	LBMCavityMaxCenterUy        float64   `json:"lbm_cavity_max_center_uy"`
	LBMCavityMinCenterUy        float64   `json:"lbm_cavity_min_center_uy"`
	LBMCenterlineCoords         []float64 `json:"lbm_centerline_coords"`
	LBMCenterlineUxNorm         []float64 `json:"lbm_centerline_ux_norm"`
	LBMCenterlineUyNorm         []float64 `json:"lbm_centerline_uy_norm"`
	LBMCoarseGridN              int       `json:"lbm_coarse_grid_n"`
	LBMCoarseUx                 []float64 `json:"lbm_coarse_ux"`
	LBMCoarseUy                 []float64 `json:"lbm_coarse_uy"`
	LBMCoarseSpeed              []float64 `json:"lbm_coarse_speed"`
	LBMPoiseuilleRelL2Err       float64   `json:"lbm_poiseuille_rel_l2_err"`
	LBMCertifiedOK              bool      `json:"lbm_certified_ok"`

	// 4. Basel III CRE40 SEC-IRBA + RBC25 72.5% Output Floor (ledger v0.14.0) & Cunningham Network Simplex (networksimplex v0.2.0)
	NetworkSimplexNodes           int     `json:"network_simplex_nodes"`
	NetworkSimplexArcs            int     `json:"network_simplex_arcs"`
	NetworkSimplexPivots          int     `json:"network_simplex_pivots"`
	NetworkSimplexOptimalCost     int64   `json:"network_simplex_optimal_cost"`
	NetworkSimplexDualObjective   int64   `json:"network_simplex_dual_objective"`
	NetworkSimplexSlacknessOK     bool    `json:"network_simplex_slackness_ok"`
	SecEquityRWBps                int64   `json:"sec_equity_rw_bps"`
	SecMezzanineRWBps             int64   `json:"sec_mezzanine_rw_bps"`
	SecSeniorNonSTCRWBps          int64   `json:"sec_senior_non_stc_rw_bps"`
	SecSeniorSTCRWBps             int64   `json:"sec_senior_stc_rw_bps"`
	SecTotalRWAMinor              int64   `json:"sec_total_rwa_minor"`
	SecTotalCapitalMinor          int64   `json:"sec_total_capital_minor"`
	SecSubordinationMonotoneOK    bool    `json:"sec_subordination_monotone_ok"`
	SecAuditHashHex               string  `json:"sec_audit_hash_hex"`
	OutputFloorRate               float64 `json:"output_floor_rate"`
	OutputFloorRateBps            int64   `json:"output_floor_rate_bps"`
	UnflooredRWAMinor             int64   `json:"unfloored_rwa_minor"`
	StandardizedRWAMinor          int64   `json:"standardized_rwa_minor"`
	FlooredRWAMinor               int64   `json:"floored_rwa_minor"`
	OutputFloorAddOnMinor         int64   `json:"output_floor_add_on_minor"`
	OutputFloorBinding            bool    `json:"output_floor_binding"`
	CET1RatioBps                  int64   `json:"cet1_ratio_bps"`
	MDATriggerHeadroomBps         int64   `json:"mda_trigger_headroom_bps"`
	OutputFloorAuditHashHex       string  `json:"output_floor_audit_hash_hex"`
	Colr016PostHaircutMinor       int64   `json:"colr016_post_haircut_minor"`
	Colr016SurplusMinor           int64   `json:"colr016_surplus_minor"`
	Colr016XMLSHA256Hex           string  `json:"colr016_xml_sha256_hex"`
	OutputFloorStackCertifiedOK   bool    `json:"output_floor_stack_certified_ok"`
	TotalV1150CapitalHoldMinor    int64   `json:"total_v1150_capital_hold_minor"`
	TotalV1150CapitalHoldMinorStr string  `json:"total_v1150_capital_hold_minor_str"`
	RequiredMarginMinor           int64   `json:"required_margin_minor"`
	RequiredMarginMinorStr        string  `json:"required_margin_minor_str"`
	SeedCashMinor                 int64   `json:"seed_cash_minor"`
	SeedCashMinorStr              string  `json:"seed_cash_minor_str"`
	PostHoldCashMinor             int64   `json:"post_hold_cash_minor"`
	PostHoldCashMinorStr          string  `json:"post_hold_cash_minor_str"`
	LedgerConservationVerifiedOK  bool    `json:"ledger_conservation_verified_ok"`
	AllTracksCertifiedOK          bool    `json:"all_tracks_certified_ok"`
	AllCertified                  bool    `json:"all_certified"`
}

// FrontierWave10Report aliases FrontierV1150Report for /api/lab/frontier-wave10 ergonomics.
type FrontierWave10Report = FrontierV1150Report

func buildWave10SettlementEpochDFAOracle() (*angluin.ExactDFAOracle, error) {
	// 6-state modulo-6 settlement epoch guard DFA on {"TICK", "HEARTBEAT"}:
	//   - "TICK" advances epoch phase 0 -> 1 -> 2 -> 3 -> 4 -> 5 -> 0 (accepting at phase 5)
	//   - "HEARTBEAT" preserves current epoch phase
	req := angluin.LearnRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{5},
		Alphabet:        []string{"TICK", "HEARTBEAT"},
		Transitions: []angluin.DFATransition{
			{From: 0, Symbol: "TICK", To: 1}, {From: 0, Symbol: "HEARTBEAT", To: 0},
			{From: 1, Symbol: "TICK", To: 2}, {From: 1, Symbol: "HEARTBEAT", To: 1},
			{From: 2, Symbol: "TICK", To: 3}, {From: 2, Symbol: "HEARTBEAT", To: 2},
			{From: 3, Symbol: "TICK", To: 4}, {From: 3, Symbol: "HEARTBEAT", To: 3},
			{From: 4, Symbol: "TICK", To: 5}, {From: 4, Symbol: "HEARTBEAT", To: 4},
			{From: 5, Symbol: "TICK", To: 0}, {From: 5, Symbol: "HEARTBEAT", To: 5},
		},
	}
	orc, err := angluin.NewExactDFAOracle(req)
	if err != nil {
		return nil, err
	}
	// Inject realistic long telemetry counterexamples (30 idle heartbeats / full 6-tick cycles)
	// so Kearns-Vazirani Discrimination Tree + Rivest-Schapire O(log |w|) binary search demonstrates
	// >2.5x query savings over classical O(|w|) observation-table prefix expansion in <2ms.
	orc.CustomCounterexampleFn = func(hyp *angluin.DFA, shortest []string) []string {
		for _, sym := range []string{"HEARTBEAT", "TICK"} {
			step := 1
			if sym == "TICK" {
				step = 6
			}
			prefix := make([]string, 0, 30)
			for rep := 0; rep < 30/step; rep++ {
				for s := 0; s < step; s++ {
					prefix = append(prefix, sym)
				}
			}
			cand := append(prefix, shortest...)
			tAns, _ := orc.MembershipQuery(cand)
			hAns, _ := hyp.Accepts(cand)
			if tAns != hAns {
				return cand
			}
		}
		return shortest
	}
	return orc, nil
}

func buildWave10SettlementProtocolMealy() *angluin.MealyMachine {
	// 4-state reactive DvP Escrow Settlement Protocol Mealy machine:
	//   0 = IDLE, 1 = QUOTED, 2 = ESCROW_LOCKED, 3 = SETTLED_AUDIT
	//   Inputs: QUOTE, LOCK, RELEASE, ABORT
	return &angluin.MealyMachine{
		NumStates:     4,
		StartState:    0,
		InputAlphabet: []string{"QUOTE", "LOCK", "RELEASE", "ABORT"},
		Transitions: []angluin.MealyTransition{
			// 0: IDLE
			{From: 0, Input: "QUOTE", To: 1, Output: "FIRM_QUOTE_OK"},
			{From: 0, Input: "LOCK", To: 0, Output: "ERR_NO_QUOTE"},
			{From: 0, Input: "RELEASE", To: 0, Output: "ERR_IDLE"},
			{From: 0, Input: "ABORT", To: 0, Output: "NOP_IDLE"},
			// 1: QUOTED
			{From: 1, Input: "QUOTE", To: 1, Output: "REFRESH_QUOTE"},
			{From: 1, Input: "LOCK", To: 2, Output: "ESCROW_LOCKED_OK"},
			{From: 1, Input: "RELEASE", To: 1, Output: "ERR_NOT_LOCKED"},
			{From: 1, Input: "ABORT", To: 0, Output: "QUOTE_CANCELLED"},
			// 2: ESCROW_LOCKED
			{From: 2, Input: "QUOTE", To: 2, Output: "REJECT_REQUOTE"},
			{From: 2, Input: "LOCK", To: 2, Output: "IDEMPOTENT_LOCK"},
			{From: 2, Input: "RELEASE", To: 3, Output: "DVP_SETTLED_FINAL"},
			{From: 2, Input: "ABORT", To: 0, Output: "ESCROW_REFUNDED"},
			// 3: SETTLED_AUDIT
			{From: 3, Input: "QUOTE", To: 1, Output: "NEW_CYCLE_QUOTE"},
			{From: 3, Input: "LOCK", To: 3, Output: "ERR_ALREADY_SETTLED"},
			{From: 3, Input: "RELEASE", To: 3, Output: "AUDIT_RECEIPT"},
			{From: 3, Input: "ABORT", To: 0, Output: "ARCHIVE_CLOSE"},
		},
	}
}

func buildWave10UnboundedSettlementQueueVASS() *vass.VASS {
	// 3-state, 3-counter unbounded settlement batching VASS:
	//   Counters: inbound_queue (unbounded), batched_legs (unbounded), settlement_mutex (<= 1)
	return &vass.VASS{
		States:         []string{"IntakePump", "BatchReload", "FinalSettled"},
		Dimension:      3,
		Counters:       []string{"inbound_queue", "batched_legs", "settlement_mutex"},
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		Transitions: []vass.VASSTransition{
			{Name: "batch_double", From: 0, To: 0, Pre: []int{1, 0, 1}, Post: []int{0, 2, 1}},
			{Name: "enter_reload", From: 0, To: 1, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
			{Name: "recycle_leg", From: 1, To: 1, Delta: []int{1, -1, 0}},
			{Name: "exit_reload", From: 1, To: 0, Pre: []int{0, 0, 0}, Post: []int{0, 0, 1}},
			{Name: "commit_final", From: 0, To: 2, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
		},
	}
}

func buildWave10AuditConservationVASS() *vass.VASS {
	// Paired bilateral netting legs (c0 + c1 conserved mod 2) + monotone audit sequence counter c2:
	return &vass.VASS{
		States:         []string{"ActiveBook", "VerifyHop"},
		Dimension:      3,
		Counters:       []string{"leg_a", "leg_b", "monotone_audit_seq"},
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		Transitions: []vass.VASSTransition{
			{Name: "pair_shift_fwd", From: 0, To: 0, Delta: []int{-2, 2, 0}},
			{Name: "pair_shift_rev", From: 0, To: 0, Delta: []int{2, -2, 0}},
			{Name: "audit_hop_01", From: 0, To: 1, Delta: []int{0, 0, 1}},
			{Name: "audit_hop_10", From: 1, To: 0, Delta: []int{0, 0, 1}},
		},
	}
}

func buildWave10IllConditionedFactorDesign(m, n int) ([][]float64, []float64) {
	// Correlated + geometrically graded factor exposures (cond(A^T A) ~ 1.6e3)
	A := make([][]float64, m)
	for i := 0; i < m; i++ {
		A[i] = make([]float64, n)
		base := math.Sin(float64(i+1) * 0.37)
		for j := 0; j < n; j++ {
			scale := math.Pow(40.0, -float64(j)/float64(max(1, n-1)))
			osc := math.Cos(float64((i+1)*(j+2)) * 0.29)
			A[i][j] = scale * (0.75*base + 0.25*osc)
		}
	}
	xTrue := make([]float64, n)
	if n >= 12 {
		xTrue[0] = 2.0
		xTrue[3] = -1.5
		xTrue[7] = 3.2
		xTrue[11] = -2.4
	}
	b := make([]float64, m)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			b[i] += A[i][j] * xTrue[j]
		}
		b[i] += 0.01 * math.Sin(float64(i+3)*1.13)
	}
	return A, b
}

func buildWave10CollateralNetworkProblem(scaleFactor int64) networksimplex.NetworkSimplexProblem {
	// 8-node multi-echelon global collateral mobilization directed multigraph:
	//   Nodes 0, 1: NY & London Central Treasury Hubs (+supply)
	//   Nodes 2, 3, 4: Euroclear, DTCC & JSCC Triparty Custody Corridors (transshipment)
	//   Nodes 5, 6, 7: Rates, Credit & Equity Margin-Calling Desks (-demand)
	s := max(int64(1), scaleFactor)
	return networksimplex.NetworkSimplexProblem{
		NumNodes: 8,
		Supply:   []int64{45 * s, 35 * s, 0, 0, 0, -30 * s, -25 * s, -25 * s},
		Arcs: []networksimplex.NetworkSimplexArc{
			{Tail: 0, Head: 2, LowerBound: 5 * s, Capacity: 25 * s, UnitCost: 2, Label: "ny-euroclear-prime"},
			{Tail: 0, Head: 2, LowerBound: 0, Capacity: 20 * s, UnitCost: 7, Label: "ny-euroclear-overflow"},
			{Tail: 0, Head: 3, LowerBound: 4 * s, Capacity: 30 * s, UnitCost: 3, Label: "ny-dtcc-core"},
			{Tail: 1, Head: 2, LowerBound: 3 * s, Capacity: 25 * s, UnitCost: 3, Label: "lon-euroclear-core"},
			{Tail: 1, Head: 4, LowerBound: 0, Capacity: 30 * s, UnitCost: 4, Label: "lon-jscc-bridge"},
			{Tail: 2, Head: 3, LowerBound: 0, Capacity: 15 * s, UnitCost: -2, Label: "triparty-netting-rebate"},
			{Tail: 3, Head: 4, LowerBound: 0, Capacity: 18 * s, UnitCost: 2, Label: "dtcc-jscc-crossmargin"},
			{Tail: 2, Head: 5, LowerBound: 6 * s, Capacity: 35 * s, UnitCost: 4, Label: "euroclear-rates-desk"},
			{Tail: 2, Head: 6, LowerBound: 0, Capacity: 25 * s, UnitCost: 5, Label: "euroclear-credit-desk"},
			{Tail: 3, Head: 5, LowerBound: 0, Capacity: 25 * s, UnitCost: 5, Label: "dtcc-rates-desk"},
			{Tail: 3, Head: 6, LowerBound: 4 * s, Capacity: 30 * s, UnitCost: 3, Label: "dtcc-credit-desk"},
			{Tail: 3, Head: 7, LowerBound: 0, Capacity: 20 * s, UnitCost: 6, Label: "dtcc-equity-desk"},
			{Tail: 4, Head: 7, LowerBound: 5 * s, Capacity: 35 * s, UnitCost: 3, Label: "jscc-equity-desk"},
			{Tail: 4, Head: 6, LowerBound: 0, Capacity: 20 * s, UnitCost: 6, Label: "jscc-credit-desk"},
		},
		BlockSize: 4,
	}
}

// ExecuteFrontierV1150Suite delegates directly to RunFrontierV1150Evaluation for uniform wave-runner ergonomics.
func ExecuteFrontierV1150Suite(mode string, led *ledger.Engine, req FrontierV1150Request) (FrontierV1150Report, error) {
	return RunFrontierV1150Evaluation(mode, led, req)
}

// RunFrontierWave10Evaluation aliases RunFrontierV1150Evaluation for /api/lab/frontier-wave10 handlers.
func RunFrontierWave10Evaluation(mode string, led *ledger.Engine, req FrontierV1150Request) (FrontierV1150Report, error) {
	return RunFrontierV1150Evaluation(mode, led, req)
}

// RunFrontierV1150Evaluation executes all Wave X + Grand Unification VI v1.15.0 standalone primitives,
// computes Basel III CRE40-44 SEC-IRBA Tranche RWA + RBC25 72.5% Output Floor + Cunningham Network Simplex
// collateral mobilization + ISO 20022 colr.016.001.05 Triparty Valuation, and posts an exact integer
// minor-unit capital hold onto ledger.Engine with ZERO mvc imports.
func RunFrontierV1150Evaluation(mode string, led *ledger.Engine, req FrontierV1150Request) (FrontierV1150Report, error) {
	if led == nil {
		led = ledger.NewEngine()
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v1150-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 5_000_000
	}
	cavitySize := req.CavityLatticeSize
	if cavitySize <= 0 {
		cavitySize = 33
	}
	if cavitySize < 25 {
		cavitySize = 25
	} else if cavitySize > 49 {
		cavitySize = 49
	}
	floorRate := req.OutputFloorRate
	if floorRate == 0 {
		floorRate = 0.725
	}
	if floorRate < 0.50 || floorRate > 0.725 {
		return FrontierV1150Report{}, fmt.Errorf("unsupported output_floor_rate %.4f (want [0.50, 0.725])", floorRate)
	}

	// =========================================================================
	// 1. Poincare Duality, Postnikov Towers & Whitehead Equivalence (gentzen v0.11.0)
	//    Execute independent pure manifold & LBM evaluations across bounded workers,
	//    joining deterministically before sequential Basel/Ledger hold posting.
	// =========================================================================
	var (
		pdS2, pdT2, pdSigma2, pdKlein *gentzen.PoincareDualityReport
		p4S2, splitKZ23, twistedSq2   *gentzen.PostnikovTowerReport
		whDeg1, whDeg2                *gentzen.WhiteheadEquivalenceReport
		cavRes                        lbm.LidDrivenCavityResult
		poisRes                       lbm.PoiseuilleChannelResult
		errSigma2, errTopo, errLBM    error
		wg                            sync.WaitGroup
	)
	cavitySteps := 680
	if cavitySize > 36 {
		cavitySteps = 980
	}
	uLid := 0.24

	wg.Add(3)
	go func() {
		defer wg.Done()
		s2Spec, e := gentzen.BuildGenus2SurfaceSimplicialDiagonalSpec()
		if e != nil {
			errSigma2 = e
			return
		}
		pdSigma2, errSigma2 = gentzen.CertifyPoincareDuality(s2Spec)
	}()
	go func() {
		defer wg.Done()
		spSpec, e := gentzen.BuildSphereSimplicialDiagonalSpec(2)
		if e != nil {
			errTopo = e
			return
		}
		if pdS2, e = gentzen.CertifyPoincareDuality(spSpec); e != nil {
			errTopo = e
			return
		}
		t2Spec, e := gentzen.BuildTorusSimplicialDiagonalSpec()
		if e != nil {
			errTopo = e
			return
		}
		if pdT2, e = gentzen.CertifyPoincareDuality(t2Spec); e != nil {
			errTopo = e
			return
		}
		klSpec, e := gentzen.BuildKleinBottleSimplicialDiagonalSpec()
		if e != nil {
			errTopo = e
			return
		}
		if pdKlein, e = gentzen.CertifyPoincareDuality(klSpec); e != nil {
			errTopo = e
			return
		}
		if p4S2, e = gentzen.ConstructPostnikovTower(gentzen.NewSphere2PostnikovSpec(4)); e != nil {
			errTopo = e
			return
		}
		if splitKZ23, e = gentzen.ConstructPostnikovTower(gentzen.NewSplitKZ2xKZ3PostnikovSpec()); e != nil {
			errTopo = e
			return
		}
		if twistedSq2, e = gentzen.ConstructPostnikovTower(gentzen.NewTwistedSq2PostnikovSpec()); e != nil {
			errTopo = e
			return
		}
		if whDeg1, e = gentzen.VerifyWhiteheadEquivalence(gentzen.NewSphereCellularMapSpec(2, 1)); e != nil {
			errTopo = e
			return
		}
		whDeg2, errTopo = gentzen.VerifyWhiteheadEquivalence(gentzen.NewSphereCellularMapSpec(2, 2))
	}()
	go func() {
		defer wg.Done()
		var e error
		cavRes, e = lbm.SimulateD2Q9LidDrivenCavity(lbm.LidDrivenCavityConfig{
			Size:           cavitySize,
			Reynolds:       100.0,
			LidVelocity:    uLid,
			Steps:          cavitySteps,
			CollisionModel: lbm.CollisionMRT,
		})
		if e != nil {
			errLBM = e
			return
		}
		poisRes, errLBM = lbm.SimulateD2Q9PoiseuilleChannel(lbm.PoiseuilleChannelConfig{
			Width:             6,
			Height:            10,
			Tau:               0.8,
			MaxVelocity:       0.005,
			Steps:             650,
			CollisionModel:    lbm.CollisionMRT,
			PeriodicBodyForce: true,
		})
	}()
	defer wg.Wait()

	// =========================================================================
	// 2. Discrimination-Tree Automata Learning (angluin v0.2.0) & VASS Coverability (vass v0.2.0)
	// =========================================================================
	orcTree, err := buildWave10SettlementEpochDFAOracle()
	if err != nil {
		return FrontierV1150Report{}, err
	}
	dfaTreeRes, err := angluin.LearnDFADiscriminationTree(orcTree)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	orcTable, err := buildWave10SettlementEpochDFAOracle()
	if err != nil {
		return FrontierV1150Report{}, err
	}
	dfaTableRes, err := angluin.LearnDFATableWithOracle(orcTable)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	dfaMQSpeedup := float64(dfaTableRes.MembershipQueriesCount) / float64(max(1, dfaTreeRes.MembershipQueriesCount))

	mealyTarget := buildWave10SettlementProtocolMealy()
	mealyOracle, err := angluin.NewExactMealyOracle(mealyTarget)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	mealyRes, err := angluin.LearnMealyMachine(mealyOracle)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	mealyIsoOK, err := mealyRes.LearnedMachine.IsIsomorphicTo(mealyTarget)
	if err != nil {
		return FrontierV1150Report{}, err
	}

	angluinOK := dfaTreeRes.LearnedDFA.NumStates == 6 &&
		dfaTreeRes.MinimalCanonicalVerified &&
		dfaTableRes.LearnedNumStates == 6 &&
		dfaTreeRes.BinarySearchQueriesCount > 0 &&
		dfaMQSpeedup > 2.5 &&
		mealyRes.LearnedMachine.NumStates == 4 &&
		mealyRes.MinimalCanonicalVerified &&
		mealyIsoOK

	vassQueue := buildWave10UnboundedSettlementQueueVASS()
	vassCovOK, err := vass.DecideBackwardCoverabilityVASS(vass.BackwardCoverabilityQuery{
		System:         vassQueue,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 6, 0},
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	vassSafetyUncov, err := vass.DecideBackwardCoverabilityVASS(vass.BackwardCoverabilityQuery{
		System:         vassQueue,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 2, 1}, // Settlement mutex >= 1 in FinalSettled is uncoverable!
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	vassBnd, err := vass.AnalyzeVASSBoundedness(vassQueue, 2000)
	if err != nil {
		return FrontierV1150Report{}, err
	}

	auditVASS := buildWave10AuditConservationVASS()
	vassFarkasEq, err := vass.CheckNecessaryReachabilityEquation(vass.ReachabilityEquationQuery{
		System:         auditVASS,
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		TargetState:    0,
		TargetMarking:  []int{2, 2, 0}, // Monotone audit counter cannot decrease -> Farkas cone infeasibility!
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	vassModEq, err := vass.CheckNecessaryReachabilityEquation(vass.ReachabilityEquationQuery{
		System:         auditVASS,
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		TargetState:    0,
		TargetMarking:  []int{3, 1, 2}, // Rationally feasible (0.5 step), Z-infeasible mod 2!
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}

	vassOK := vassCovOK.Coverable && vassCovOK.WitnessVerified && vassCovOK.AntichainVerified &&
		!vassSafetyUncov.Coverable && vassSafetyUncov.AntichainVerified && vassSafetyUncov.TotalBasisElements > 0 &&
		!vassBnd.Bounded && vassBnd.CertificateVerified &&
		reflect.DeepEqual(vassBnd.CounterBounds, []int{vass.Omega, vass.Omega, 1}) &&
		vassBnd.PumpingWitness != nil && vassBnd.PumpingWitness.WitnessVerified &&
		vassFarkasEq.ProvenUnreachable && vassFarkasEq.Reason == "nonnegative_farkas_violation" && vassFarkasEq.CertificateVerified &&
		vassModEq.ProvenUnreachable && vassModEq.Reason == "integer_lattice_gcd_violation" && vassModEq.ModularDivisor == 2 && vassModEq.CertificateVerified

	// =========================================================================
	// 3. Safeguarded AA-ADMM (admm v0.2.0), Filter-SQP + SOC (sqp v0.2.0) & D2Q9 MRT LBM (lbm v0.2.0)
	// =========================================================================
	matA, vecB := buildWave10IllConditionedFactorDesign(24, 14)
	noAdapt := false
	plainADMM, err := admm.SolveLassoElasticNetADMM(admm.LassoElasticNetRequest{
		A:       matA,
		B:       vecB,
		Lambda1: 0.02,
		Lambda2: 1e-4,
		Config: admm.AAADMMConfig{
			Rho:             1.0,
			RelaxationAlpha: 1.0,
			DisableAnderson: true,
			AdaptiveRho:     &noAdapt,
			MaxIterations:   8000,
			AbsTol:          5e-10,
		},
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	aaADMM, err := admm.SolveLassoElasticNetADMM(admm.LassoElasticNetRequest{
		A:       matA,
		B:       vecB,
		Lambda1: 0.02,
		Lambda2: 1e-4,
		Config: admm.AAADMMConfig{
			Rho:             1.0,
			RelaxationAlpha: 1.6,
			AndersonMemory:  5,
			MaxIterations:   8000,
			AbsTol:          5e-10,
		},
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	aaSpeedup := float64(plainADMM.Iterations) / float64(max(1, aaADMM.Iterations))

	// Sample exact solver residual checkpoints across iteration budgets for SVG convergence plotting
	admmBudgets := []int{6, 18, 40, 75, 120, 175}
	aaCurve := make([]float64, len(admmBudgets))
	plainCurve := make([]float64, len(admmBudgets))
	for idx, bIt := range admmBudgets {
		rAA, err1 := admm.SolveLassoElasticNetADMM(admm.LassoElasticNetRequest{
			A:       matA,
			B:       vecB,
			Lambda1: 0.02,
			Lambda2: 1e-4,
			Config: admm.AAADMMConfig{
				Rho:             1.0,
				RelaxationAlpha: 1.6,
				AndersonMemory:  5,
				MaxIterations:   bIt,
				AbsTol:          1e-12,
			},
		})
		if err1 != nil {
			return FrontierV1150Report{}, err1
		}
		rPl, err2 := admm.SolveLassoElasticNetADMM(admm.LassoElasticNetRequest{
			A:       matA,
			B:       vecB,
			Lambda1: 0.02,
			Lambda2: 1e-4,
			Config: admm.AAADMMConfig{
				Rho:             1.0,
				RelaxationAlpha: 1.0,
				DisableAnderson: true,
				AdaptiveRho:     &noAdapt,
				MaxIterations:   bIt,
				AbsTol:          1e-12,
			},
		})
		if err2 != nil {
			return FrontierV1150Report{}, err2
		}
		aaCurve[idx] = math.Max(1e-14, math.Hypot(rAA.PrimalResidualNorm, rAA.DualResidualNorm))
		plainCurve[idx] = math.Max(1e-14, math.Hypot(rPl.PrimalResidualNorm, rPl.DualResidualNorm))
	}

	aaADMMOK := aaADMM.Converged && aaADMM.KKTVerified &&
		aaADMM.PrimalResidualNorm < 1e-9 && aaADMM.DualResidualNorm < 1e-9 &&
		aaADMM.AndersonAcceptedSteps > 0 &&
		aaADMM.Iterations*2 < plainADMM.Iterations &&
		math.Abs(aaADMM.Objective-plainADMM.Objective) < 1e-7

	hs71NLP, x0HS71 := sqp.BuildHS71NonlinearProgram()
	sqpHS71, err := sqp.SolveNonlinearSQP(hs71NLP, sqp.NonlinearSQPConfig{
		InitialX:        x0HS71,
		MaxIterations:   100,
		StationarityTol: 1e-10,
		FeasibilityTol:  1e-11,
		ComplementTol:   1e-11,
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	hs71KKT := math.Max(sqpHS71.StationarityInf, math.Max(sqpHS71.PrimalFeasibilityInf, sqpHS71.ComplementarySlacknessInf))

	// Capture genuine Filter-SQP KKT checkpoints on HS71 (4 outer-iteration caps)
	sqpCaps := []int{1, max(1, sqpHS71.Iterations/3), max(2, (2*sqpHS71.Iterations)/3), max(2, sqpHS71.Iterations)}
	sqpHS71Hist := make([]float64, len(sqpCaps))
	for idx, capK := range sqpCaps[:len(sqpCaps)-1] {
		rk, _ := sqp.SolveNonlinearSQP(hs71NLP, sqp.NonlinearSQPConfig{
			InitialX:        x0HS71,
			MaxIterations:   capK,
			StationarityTol: 1e-12,
			FeasibilityTol:  1e-12,
			ComplementTol:   1e-12,
		})
		kktVal := math.Max(rk.StationarityInf, math.Max(rk.PrimalFeasibilityInf, rk.ComplementarySlacknessInf))
		sqpHS71Hist[idx] = math.Max(1e-14, kktVal)
	}
	sqpHS71Hist[len(sqpCaps)-1] = math.Max(1e-14, hs71KKT)

	rosenNLP, x0Rosen := sqp.BuildCurvedRosenbrockNonlinearProgram()
	sqpRosen, err := sqp.SolveNonlinearSQP(rosenNLP, sqp.NonlinearSQPConfig{
		InitialX:        x0Rosen,
		MaxIterations:   120,
		StationarityTol: 1e-10,
		FeasibilityTol:  1e-11,
		ComplementTol:   1e-11,
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	rosenKKT := math.Max(sqpRosen.StationarityInf, math.Max(sqpRosen.PrimalFeasibilityInf, sqpRosen.ComplementarySlacknessInf))

	sqpOK := sqpHS71.KKTCertified && sqpHS71.HessianSPDVerified &&
		hs71KKT < 1e-9 && math.Abs(sqpHS71.Objective-17.01401728915626) < 1e-6 &&
		sqpRosen.KKTCertified && sqpRosen.HessianSPDVerified &&
		rosenKKT < 1e-9 && sqpRosen.Objective < 1e-12 &&
		math.Abs(sqpRosen.X[0]-1.0) < 1e-7 && math.Abs(sqpRosen.X[1]-1.0) < 1e-7

	wg.Wait()
	if errTopo != nil {
		return FrontierV1150Report{}, errTopo
	}
	if errSigma2 != nil {
		return FrontierV1150Report{}, errSigma2
	}
	if errLBM != nil {
		return FrontierV1150Report{}, errLBM
	}

	s2PD := pdS2.OrientableZ && pdS2.IntegralPoincareDualityHolds && pdS2.Mod2PoincareDualityHolds &&
		pdS2.CapLeibnizVerified && reflect.DeepEqual(pdS2.IntegralCohomologyBetti, []int{1, 0, 1})
	t2PD := pdT2.OrientableZ && pdT2.IntegralPoincareDualityHolds && pdT2.Mod2PoincareDualityHolds &&
		pdT2.CapLeibnizVerified && reflect.DeepEqual(pdT2.IntegralCohomologyBetti, []int{1, 2, 1}) &&
		pdT2.MiddleIntersectionDetAbs == 1
	sigma2PD := pdSigma2.OrientableZ && pdSigma2.IntegralPoincareDualityHolds && pdSigma2.Mod2PoincareDualityHolds &&
		pdSigma2.CapLeibnizVerified && reflect.DeepEqual(pdSigma2.IntegralCohomologyBetti, []int{1, 4, 1}) &&
		pdSigma2.EulerCharacteristic == -2 && pdSigma2.MiddleIntersectionDetAbs == 1
	kleinContrastOK := !pdKlein.OrientableZ && !pdKlein.IntegralPoincareDualityHolds &&
		pdKlein.Mod2PoincareDualityHolds && pdKlein.PseudomanifoldClosedOK && pdKlein.CapLeibnizVerified &&
		reflect.DeepEqual(pdKlein.Mod2Betti, []int{1, 2, 1}) &&
		reflect.DeepEqual(pdKlein.IntegralBetti, []int{1, 1, 0}) &&
		reflect.DeepEqual(pdKlein.IntegralHomologyTorsion[1], []int{2}) &&
		reflect.DeepEqual(pdKlein.IntegralCohomologyTorsion[2], []int{2})

	postnikovOK := p4S2.HasNonTrivialKInvariant && p4S2.NonSplitFromEMProduct && p4S2.AllFiberSequencesExact &&
		p4S2.TruncationInvariantsVerified &&
		!p4S2.Stages[2].IsSplitProductStage && p4S2.Stages[2].SerreTransgressionVerified &&
		p4S2.Stages[2].KInvariant.Mod2SteenrodExpr == "Sq^2(iota_2)" &&
		reflect.DeepEqual(p4S2.Stages[2].RationalBettiThroughNPlus1, []int{1, 0, 1, 0, 0}) &&
		!splitKZ23.HasNonTrivialKInvariant && splitKZ23.Stages[2].IsSplitProductStage &&
		splitKZ23.Stages[2].SerreTransgressionVerified &&
		reflect.DeepEqual(splitKZ23.Stages[2].RationalBettiThroughNPlus1, []int{1, 0, 1, 1, 1}) &&
		twistedSq2.HasNonTrivialKInvariant && twistedSq2.Stages[2].KInvariant.ElementOrder == 2 &&
		twistedSq2.Stages[2].SerreTransgressionVerified

	coneH2 := whDeg2.DegreeReports[2].MappingConeHomology
	whOK := whDeg1.IsIntegralHomotopyEquivalence && !whDeg1.IsRationalOnlyEquivalence &&
		whDeg1.MappingConeAcyclicIntegral && whDeg1.ConeLESConsistencyVerified &&
		!whDeg2.IsIntegralHomotopyEquivalence && whDeg2.IsRationalOnlyEquivalence &&
		!whDeg2.MappingConeAcyclicIntegral && whDeg2.MappingConeAcyclicRational &&
		coneH2.FreeRank == 0 && reflect.DeepEqual(coneH2.TorsionOrders, []int{2})

	gentzenOK := s2PD && t2PD && sigma2PD && kleinContrastOK && postnikovOK && whOK

	const coarseN = 17
	coarseUx := make([]float64, coarseN*coarseN)
	coarseUy := make([]float64, coarseN*coarseN)
	coarseSpd := make([]float64, coarseN*coarseN)
	for j := 0; j < coarseN; j++ {
		sy := (j * (cavitySize - 1)) / (coarseN - 1)
		for i := 0; i < coarseN; i++ {
			sx := (i * (cavitySize - 1)) / (coarseN - 1)
			ux := cavRes.UxField[sy][sx] / uLid
			uy := cavRes.UyField[sy][sx] / uLid
			idx := j*coarseN + i
			coarseUx[idx] = ux
			coarseUy[idx] = uy
			coarseSpd[idx] = math.Hypot(ux, uy)
		}
	}

	lbmOK := cavRes.MassConserved &&
		cavRes.RelativeMassError < 1e-12 &&
		cavRes.PrimaryVortexX > 0.50 && cavRes.PrimaryVortexX < 0.72 &&
		cavRes.PrimaryVortexY > 0.62 && cavRes.PrimaryVortexY < 0.84 &&
		cavRes.MinVerticalCenterlineUx < -0.14 &&
		cavRes.MaxHorizontalCenterlineUy > 0.11 &&
		cavRes.MinHorizontalCenterlineUy < -0.15 &&
		poisRes.ParabolicProfileOK && poisRes.RelativeL2Error < 1e-3

	// =========================================================================
	// 4. Cunningham Network Simplex (networksimplex v0.2.0) & Basel III CRE40 / RBC25 72.5% Floor (ledger v0.14.0)
	// =========================================================================
	scaleFactor := max(int64(1), notional/1_000_000)

	nsProb := buildWave10CollateralNetworkProblem(scaleFactor)
	nsRes, err := networksimplex.SolveNetworkSimplex(nsProb)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	nsSlackErr := networksimplex.VerifyComplementarySlackness(nsRes)
	nsOK := nsSlackErr == nil && nsRes.OptimalCost == nsRes.DualObjective && nsRes.Pivots > 0

	secPortfolio := ledger.SecuritizationPortfolioInput{
		PortfolioID:       "EQ-LAB-WAVE10-CLO-" + runID,
		ReportingCurrency: ccy,
		Tranches: []ledger.SecuritizationTrancheInput{
			{
				TrancheID:               "CLO-EQUITY-FIRSTLOSS",
				PoolID:                  "POOL-CORP-WAVE10",
				ExposureEADMinor:        500_000 * scaleFactor,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.00,
				DetachmentPoint:         0.05,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    0.06,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
			{
				TrancheID:               "CLO-MEZZANINE",
				PoolID:                  "POOL-CORP-WAVE10",
				ExposureEADMinor:        900_000 * scaleFactor,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.05,
				DetachmentPoint:         0.14,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    0.06,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
			{
				TrancheID:               "CLO-SENIOR",
				PoolID:                  "POOL-CORP-WAVE10",
				ExposureEADMinor:        8_600_000 * scaleFactor,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.14,
				DetachmentPoint:         1.00,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    0.06,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
		},
	}
	secRep, err := ledger.ComputeBaselSecuritizationRWA(secPortfolio)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	stcSeniorRes, err := ledger.ComputeSecuritizationTrancheRWA(ledger.SecuritizationTrancheInput{
		TrancheID:               "CLO-SENIOR-STC",
		PoolID:                  "POOL-CORP-WAVE10",
		ExposureEADMinor:        8_600_000 * scaleFactor,
		Approach:                ledger.SecApproachIRBA,
		PoolType:                ledger.SecPoolWholesale,
		AttachmentPoint:         0.14,
		DetachmentPoint:         1.00,
		EffectiveMaturityYears:  3.5,
		IsSTC:                   true,
		KIRB:                    0.06,
		EffectivePoolExposuresN: 50,
		PoolExposureWeightedLGD: 0.45,
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}

	eqTr := secRep.Tranches[0]
	mezzTr := secRep.Tranches[1]
	senTr := secRep.Tranches[2]
	secMonotoneOK := eqTr.RiskWeightBps == 125_000 &&
		senTr.RiskWeightBps == 1_500 &&
		stcSeniorRes.RiskWeightBps == 1_000 &&
		senTr.RiskWeight < mezzTr.RiskWeight &&
		mezzTr.RiskWeight < eqTr.RiskWeight &&
		secRep.TotalCapitalChargeMinor > 0

	// Basel III RBC25 Consolidated Output Floor (72.5% steady-state vs transitional) + RBC30 MDA Stack
	floorRep, err := ledger.ComputeBaselOutputFloorCapitalStack(ledger.BaselOutputFloorCapitalInput{
		EntityID:          "EQ-LAB-WAVE10-HOLDCO",
		ReportingCurrency: ccy,
		ModelledRWA: ledger.BaselModelledRWAComponents{
			CreditIRB:          18_000_000 * scaleFactor,
			MarketIMA_FRTB:     4_500_000 * scaleFactor,
			CVA:                1_800_000 * scaleFactor,
			SecuritizationIRBA: secRep.TotalRWAMinor,
			OpRiskSMA:          4_200_000 * scaleFactor,
		},
		StandardizedRWA: ledger.BaselStandardizedRWAComponents{
			CreditSA:         38_000_000 * scaleFactor,
			MarketSA:         8_500_000 * scaleFactor,
			CVASA:            3_500_000 * scaleFactor,
			SecuritizationSA: secRep.TotalRWAMinor + 4_000_000*scaleFactor,
			OpRiskSMA:        4_200_000 * scaleFactor,
		},
		FloorRate:                 floorRate,
		CET1Minor:                 5_800_000 * scaleFactor,
		AT1Minor:                  800_000 * scaleFactor,
		Tier2Minor:                1_000_000 * scaleFactor,
		CapitalConservationBuffer: 0.025,
		CountercyclicalBuffer:     0.005,
		GSIBBuffer:                0.015,
	})
	if err != nil {
		return FrontierV1150Report{}, err
	}
	expectedFloorBinding := floorRep.FlooredStandardizedBenchmark > floorRep.UnflooredRWA
	floorOK := floorRep.Pillar1MinimumsCompliant &&
		!floorRep.MDARestrictionTriggered &&
		floorRep.MDADistributableFactorPct == 100 &&
		floorRep.MDATriggerHeadroomBps > 0 &&
		floorRep.IsFloorBinding == expectedFloorBinding &&
		(floorRate < 0.70 || (floorRep.IsFloorBinding && floorRep.OutputFloorAddOn > 0))

	// ISO 20022 colr.016.001.05 Triparty Collateral Valuation XML deterministic round-trip
	baseTime := time.Date(2026, time.November, 17, 10, 0, 0, 0, time.UTC)
	colrReport := ledger.CollateralAndExposureReportV05{
		ReportID:            "COLR016-V1150-" + runID,
		ReportDateTime:      baseTime,
		ValuationDate:       "2026-11-17",
		Frequency:           "DAIL",
		AgreementID:         "GMRA-WAVE10-" + runID,
		CollateralAccountID: "TRIPARTY-WAVE10-01",
		ValuationCurrency:   ccy,
		CollateralGiverBIC:  "CHASUS33XXX",
		CollateralGiverName: "Desk Prime Treasury",
		CollateralTakerBIC:  "CITIUS33XXX",
		CollateralTakerName: "Clearing Counterparty",
		TripartyAgentBIC:    "IRVTUS3NXXX",
		TripartyAgentName:   "Triparty Agent Custody",
		RequiredMarginMinor: 6_000_000 * scaleFactor,
		CollateralLots: []ledger.Colr016CollateralLot{
			{
				CollateralID:          "LOT-UST-01",
				AssetType:             "SECU",
				ISIN:                  "US0378331005",
				Description:           "Senior Liquid Collateral Note",
				SafekeepingAccountID:  "SFK-WAVE10-USD",
				QuantityUnits:         25_000,
				LotCurrency:           ccy,
				GrossMarketValueMinor: 4_500_000 * scaleFactor,
				HaircutBps:            200,
			},
			{
				CollateralID:          "LOT-MSFT-02",
				AssetType:             "SECU",
				ISIN:                  "US5949181045",
				Description:           "AAA Corporate Triparty Lot",
				SafekeepingAccountID:  "SFK-WAVE10-USD",
				QuantityUnits:         15_000,
				LotCurrency:           ccy,
				GrossMarketValueMinor: 2_200_000 * scaleFactor,
				HaircutBps:            400,
			},
		},
	}
	colrXML, err := ledger.MarshalISO20022Colr016XML(&colrReport)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	parsedColr, err := ledger.ParseISO20022Colr016XML(colrXML)
	if err != nil {
		return FrontierV1150Report{}, err
	}
	colrHash := sha256.Sum256(colrXML)
	colrOK := parsedColr.CollateralStatus == "SURPLUS" && parsedColr.MarginSurplusDeficitMinor > 0

	// Exact int64 minor-unit Wave X capital hold: CRE40 SEC-IRBA charge + 8% Pillar-1 of RBC25 Output Floor RWA Add-On
	floorAddOnCapitalMinor := (floorRep.OutputFloorAddOn * 8) / 100
	totalHoldMinor := secRep.TotalCapitalChargeMinor + floorAddOnCapitalMinor
	if totalHoldMinor <= 0 {
		return FrontierV1150Report{}, errors.New("expected strictly positive Wave-10 SEC-IRBA + Output Floor capital hold")
	}

	acctMode := strings.TrimSpace(mode)
	if acctMode == "" {
		acctMode = "standalone"
	}
	seedCashMinor := max(int64(40_000_000), totalHoldMinor+15_000_000)

	cashAcct := fmt.Sprintf("lab:%s:v1150:%s:cash", acctMode, runID)
	holdAcct := fmt.Sprintf("lab:%s:v1150:%s:hold", acctMode, runID)
	equityAcct := fmt.Sprintf("lab:%s:v1150:%s:equity", acctMode, runID)

	for _, sp := range []ledger.AccountSpec{
		{ID: cashAcct, Name: "Wave X Operating Nostro Cash", Type: ledger.AccountAsset, Currency: ccy},
		{ID: holdAcct, Name: "Wave X Segregated SEC-IRBA & Output-Floor Capital Hold", Type: ledger.AccountAsset, Currency: ccy},
		{ID: equityAcct, Name: "Wave X Desk Treasury Reserve Equity", Type: ledger.AccountEquity, Currency: ccy},
	} {
		if rErr := led.RegisterAccount(sp); rErr != nil && !errors.Is(rErr, ledger.ErrDuplicateAccount) {
			return FrontierV1150Report{}, rErr
		}
	}

	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v1150-seed-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v1150-seed-" + acctMode + "-" + runID,
		Description:    "v1150-nostro-treasury-seed",
		Timestamp:      baseTime,
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: seedCashMinor, Currency: ccy},
			{AccountID: equityAcct, Type: ledger.EntryCredit, AmountCents: seedCashMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV1150Report{}, err
	}

	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v1150-hold-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v1150-hold-" + acctMode + "-" + runID,
		ExternalRef:    ledger.DeterministicUETR("rawgo:v1150:sec-floor-hold:" + runID),
		Description:    "v1150-basel3-sec-irba-output-floor-capital-hold",
		Timestamp:      baseTime.Add(2 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: holdAcct, Type: ledger.EntryDebit, AmountCents: totalHoldMinor, Currency: ccy},
			{AccountID: cashAcct, Type: ledger.EntryCredit, AmountCents: totalHoldMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV1150Report{}, err
	}

	postCash := led.Balance(cashAcct)
	postHold := led.Balance(holdAcct)
	tbPost, tbErr := led.TrialBalance(ccy)
	conserved := tbErr == nil && tbPost != nil && tbPost.Balanced &&
		(seedCashMinor-totalHoldMinor == postCash) &&
		(postCash+postHold == seedCashMinor) &&
		(postHold == totalHoldMinor)

	allOK := gentzenOK &&
		angluinOK &&
		vassOK &&
		aaADMMOK &&
		sqpOK &&
		lbmOK &&
		nsOK &&
		secMonotoneOK &&
		floorOK &&
		colrOK &&
		conserved

	holdStr := strconv.FormatInt(totalHoldMinor, 10)
	seedStr := strconv.FormatInt(seedCashMinor, 10)
	postCashStr := strconv.FormatInt(postCash, 10)

	return FrontierV1150Report{
		Mode:                          mode,
		RunID:                         runID,
		Currency:                      ccy,
		SphereS2PoincareOK:            s2PD,
		TorusT2BettiZ:                 pdT2.IntegralCohomologyBetti,
		TorusT2IntersectionDetAbs:     pdT2.MiddleIntersectionDetAbs,
		TorusT2IntegralPoincareOK:     t2PD,
		Genus2Sigma2BettiZ:            pdSigma2.IntegralCohomologyBetti,
		Genus2Sigma2EulerChar:         pdSigma2.EulerCharacteristic,
		Genus2Sigma2PoincareOK:        sigma2PD,
		KleinOrientableZ:              pdKlein.OrientableZ,
		KleinIntegralPoincareHolds:    pdKlein.IntegralPoincareDualityHolds,
		KleinMod2PoincareHolds:        pdKlein.Mod2PoincareDualityHolds,
		KleinIntegralBetti:            pdKlein.IntegralBetti,
		KleinMod2Betti:                pdKlein.Mod2Betti,
		KleinH1Torsion:                pdKlein.IntegralHomologyTorsion[1],
		KleinH2CohomologyTorsion:      pdKlein.IntegralCohomologyTorsion[2],
		PostnikovS2K3SteenrodExpr:     p4S2.Stages[2].KInvariant.Mod2SteenrodExpr,
		PostnikovS2Stage3BettiQ:       p4S2.Stages[2].RationalBettiThroughNPlus1,
		PostnikovSplitKZ23BettiQ:      splitKZ23.Stages[2].RationalBettiThroughNPlus1,
		PostnikovTwistedSq2Order:      twistedSq2.Stages[2].KInvariant.ElementOrder,
		PostnikovNonSplitSeparatedOK:  postnikovOK,
		WhiteheadDeg1EquivOK:          whDeg1.IsIntegralHomotopyEquivalence,
		WhiteheadDeg2RationalOnlyOK:   whDeg2.IsRationalOnlyEquivalence,
		WhiteheadDeg2ConeH2Label:      coneH2.Name,
		GentzenV110CertifiedOK:        gentzenOK,
		DFADiscTreeStates:             dfaTreeRes.LearnedDFA.NumStates,
		DFADiscTreeMQs:                dfaTreeRes.MembershipQueriesCount,
		DFADiscTreeBinSearchMQs:       dfaTreeRes.BinarySearchQueriesCount,
		DFATableBaselineMQs:           dfaTableRes.MembershipQueriesCount,
		DFAMQSpeedup:                  dfaMQSpeedup,
		MealyProtocolStates:           mealyRes.LearnedMachine.NumStates,
		MealyProtocolOQs:              mealyRes.OutputQueriesCount,
		MealyProtocolEQs:              mealyRes.EquivalenceQueriesCount,
		AngluinCertifiedOK:            angluinOK,
		VASSBatchTargetCoverableOK:    vassCovOK.Coverable && vassCovOK.WitnessVerified,
		VASSBatchWitnessLen:           len(vassCovOK.WitnessTransitionIndices),
		VASSMutexBreachUncoverableOK:  !vassSafetyUncov.Coverable && vassSafetyUncov.AntichainVerified,
		VASSAntichainBasisSize:        vassSafetyUncov.TotalBasisElements,
		VASSCounterBounds:             vassBnd.CounterBounds,
		VASSOmegaPumpVerifiedOK:       vassBnd.PumpingWitness != nil && vassBnd.PumpingWitness.WitnessVerified,
		VASSFarkasPrunedReason:        vassFarkasEq.Reason,
		VASSModularGCDDivisor:         vassModEq.ModularDivisor,
		VASSCertifiedOK:               vassOK,
		AAADMMIterations:              aaADMM.Iterations,
		PlainADMMIterations:           plainADMM.Iterations,
		AAADMMSpeedup:                 aaSpeedup,
		AAADMMPrimalResidual:          aaADMM.PrimalResidualNorm,
		AAADMMDualResidual:            aaADMM.DualResidualNorm,
		AAADMMAcceptedSteps:           aaADMM.AndersonAcceptedSteps,
		AAADMMNonZeroSupport:          aaADMM.NonZeroSupportCount,
		AAADMMCheckpointBudgets:       admmBudgets,
		AAADMMResidualCurve:           aaCurve,
		PlainADMMResidualCurve:        plainCurve,
		AAADMMCertifiedOK:             aaADMMOK,
		SQPHS71Iterations:             sqpHS71.Iterations,
		SQPHS71Objective:              sqpHS71.Objective,
		SQPHS71KKTResidual:            hs71KKT,
		SQPHS71KKTHistory:             sqpHS71Hist,
		SQPRosenbrockIterations:       sqpRosen.Iterations,
		SQPRosenbrockObjective:        sqpRosen.Objective,
		SQPRosenbrockKKTResidual:      rosenKKT,
		SQPRosenbrockSOCAccepted:      sqpRosen.SecondOrderCorrectionsAccepted,
		SQPCertifiedOK:                sqpOK,
		LBMCavitySize:                 cavitySize,
		LBMCavityReynolds:             cavRes.Reynolds,
		LBMCavitySteps:                cavRes.Steps,
		LBMCavityMassError:            cavRes.RelativeMassError,
		LBMCavityVortexX:              cavRes.PrimaryVortexX,
		LBMCavityVortexY:              cavRes.PrimaryVortexY,
		LBMCavityMinCenterUx:          cavRes.MinVerticalCenterlineUx,
		LBMCavityMaxCenterUy:          cavRes.MaxHorizontalCenterlineUy,
		LBMCavityMinCenterUy:          cavRes.MinHorizontalCenterlineUy,
		LBMCenterlineCoords:           cavRes.NormalizedCoords,
		LBMCenterlineUxNorm:           cavRes.VerticalCenterlineUxNorm,
		LBMCenterlineUyNorm:           cavRes.HorizontalCenterlineUyNorm,
		LBMCoarseGridN:                coarseN,
		LBMCoarseUx:                   coarseUx,
		LBMCoarseUy:                   coarseUy,
		LBMCoarseSpeed:                coarseSpd,
		LBMPoiseuilleRelL2Err:         poisRes.RelativeL2Error,
		LBMCertifiedOK:                lbmOK,
		NetworkSimplexNodes:           nsRes.NumNodes,
		NetworkSimplexArcs:            len(nsRes.Arcs),
		NetworkSimplexPivots:          nsRes.Pivots,
		NetworkSimplexOptimalCost:     nsRes.OptimalCost,
		NetworkSimplexDualObjective:   nsRes.DualObjective,
		NetworkSimplexSlacknessOK:     nsOK,
		SecEquityRWBps:                eqTr.RiskWeightBps,
		SecMezzanineRWBps:             mezzTr.RiskWeightBps,
		SecSeniorNonSTCRWBps:          senTr.RiskWeightBps,
		SecSeniorSTCRWBps:             stcSeniorRes.RiskWeightBps,
		SecTotalRWAMinor:              secRep.TotalRWAMinor,
		SecTotalCapitalMinor:          secRep.TotalCapitalChargeMinor,
		SecSubordinationMonotoneOK:    secMonotoneOK,
		SecAuditHashHex:               secRep.AuditHashHex,
		OutputFloorRate:               floorRep.FloorRate,
		OutputFloorRateBps:            floorRep.FloorRateBps,
		OutputFloorBinding:            floorRep.IsFloorBinding,
		UnflooredRWAMinor:             floorRep.UnflooredRWA,
		StandardizedRWAMinor:          floorRep.StandardizedRWA,
		FlooredRWAMinor:               floorRep.FlooredRWA,
		OutputFloorAddOnMinor:         floorRep.OutputFloorAddOn,
		CET1RatioBps:                  floorRep.CET1RatioBps,
		MDATriggerHeadroomBps:         floorRep.MDATriggerHeadroomBps,
		OutputFloorAuditHashHex:       floorRep.AuditHashHex,
		Colr016PostHaircutMinor:       parsedColr.TotalPostHaircutCollateralMinor,
		Colr016SurplusMinor:           parsedColr.MarginSurplusDeficitMinor,
		Colr016XMLSHA256Hex:           hex.EncodeToString(colrHash[:]),
		OutputFloorStackCertifiedOK:   floorOK && colrOK,
		TotalV1150CapitalHoldMinor:    totalHoldMinor,
		TotalV1150CapitalHoldMinorStr: holdStr,
		RequiredMarginMinor:           totalHoldMinor,
		RequiredMarginMinorStr:        holdStr,
		SeedCashMinor:                 seedCashMinor,
		SeedCashMinorStr:              seedStr,
		PostHoldCashMinor:             postCash,
		PostHoldCashMinorStr:          postCashStr,
		LedgerConservationVerifiedOK:  conserved,
		AllTracksCertifiedOK:          allOK,
		AllCertified:                  allOK,
	}, nil
}

func formatIntSliceCompact(vals []int) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = strconv.Itoa(v)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// RenderWave10PoincarePostnikovVASSInlineSVG renders crisp SSR inline SVG for Panel XI Chart 1:
// Integral vs Mod-2 Poincare Duality (T^2 & Sigma_2 vs Klein Bottle K), Postnikov k-Invariants
// (P_4(S^2) Sq^2 iota_2 vs split K(Z,2)xK(Z,3)) & Whitehead Cone(deg 2) Z/2Z, plus Kearns-Vazirani
// Discrimination-Tree Protocol Learner & Unbounded VASS Coverability.
func RenderWave10PoincarePostnikovVASSInlineSVG(rep FrontierV1150Report) string {
	var sb strings.Builder
	sb.WriteString(`<svg id="svg-poincare-postnikov-vass" class="viz-svg" viewBox="0 0 460 225" role="img" aria-label="Poincare Duality Orientable Torus vs Klein Bottle, Postnikov Sq2 k-Invariants, Whitehead Cone Obstruction, Discrimination-Tree Protocol Learning, and VASS Coverability Diagram">`)
	sb.WriteString(`<title id="svg-wave10-topo-title">Poincare Duality Manifolds, Postnikov k-Invariants, Discrimination-Tree Protocol Learning, and VASS Coverability</title>`)

	// Left Pane: Poincare Duality & Postnikov Tower k-Invariants
	fmt.Fprintf(&sb, `<text x="12" y="18" fill="#bae6fd" font-size="10" font-weight="600">Poincar&eacute; Duality &amp; Postnikov k-Invariants</text>`)
	fmt.Fprintf(&sb, `<rect x="12" y="26" width="208" height="84" rx="7" fill="#13203d" stroke="#34d399" stroke-width="1.2"/>`)
	fmt.Fprintf(&sb, `<text x="20" y="42" fill="#34d399" font-size="8.8" font-weight="600">T&sup2; &beta;_Z=%s (|det Q|=%d) &amp; &Sigma;_2 &beta;_Z=%s (&chi;=%d)</text>`,
		html.EscapeString(formatIntSliceCompact(rep.TorusT2BettiZ)),
		rep.TorusT2IntersectionDetAbs,
		html.EscapeString(formatIntSliceCompact(rep.Genus2Sigma2BettiZ)),
		rep.Genus2Sigma2EulerChar,
	)
	fmt.Fprintf(&sb, `<text x="20" y="57" fill="#e8eefc" font-size="8.3">D_k = (- &frown; [M]) : H^k(M;Z) &rarr;~ H_{n-k}(M;Z): %t</text>`, rep.TorusT2IntegralPoincareOK && rep.Genus2Sigma2PoincareOK)
	fmt.Fprintf(&sb, `<text x="20" y="74" fill="#fb7185" font-size="8.5" font-weight="600">Klein Bottle K: Z-Duality=%t (H_1 Tor=%s)</text>`,
		rep.KleinIntegralPoincareHolds,
		html.EscapeString(formatIntSliceCompact(rep.KleinH1Torsion)),
	)
	fmt.Fprintf(&sb, `<text x="20" y="90" fill="#fbbf24" font-size="8.3">Klein F_2-Duality=%t (&beta;_2=%s, H^2 Tor=%s)</text>`,
		rep.KleinMod2PoincareHolds,
		html.EscapeString(formatIntSliceCompact(rep.KleinMod2Betti)),
		html.EscapeString(formatIntSliceCompact(rep.KleinH2CohomologyTorsion)),
	)
	fmt.Fprintf(&sb, `<text x="20" y="104" fill="#93c5fd" font-size="8">S&sup2; Cap-Leibniz &amp; Z-Poincar&eacute; Certified: %t</text>`, rep.SphereS2PoincareOK)

	// Postnikov + Whitehead box
	fmt.Fprintf(&sb, `<rect x="12" y="118" width="208" height="82" rx="7" fill="#13203d" stroke="#38bdf8" stroke-width="1.2"/>`)
	fmt.Fprintf(&sb, `<text x="20" y="134" fill="#38bdf8" font-size="8.8" font-weight="600">Postnikov P_4(S&sup2;): k_4 = %s &ne; 0</text>`,
		html.EscapeString(rep.PostnikovS2K3SteenrodExpr))
	fmt.Fprintf(&sb, `<text x="20" y="149" fill="#34d399" font-size="8.2">P_3(S&sup2;) Q-Betti=%s vs Split=%s</text>`,
		html.EscapeString(formatIntSliceCompact(rep.PostnikovS2Stage3BettiQ)),
		html.EscapeString(formatIntSliceCompact(rep.PostnikovSplitKZ23BettiQ)),
	)
	fmt.Fprintf(&sb, `<text x="20" y="165" fill="#e8eefc" font-size="8.2">Whitehead deg=1 Equiv: %t (Cone Acyclic)</text>`, rep.WhiteheadDeg1EquivOK)
	fmt.Fprintf(&sb, `<text x="20" y="180" fill="#fb7185" font-size="8.2">Whitehead deg=2: RatOnly=%t, H_2(Cone)=%s</text>`,
		rep.WhiteheadDeg2RationalOnlyOK,
		html.EscapeString(rep.WhiteheadDeg2ConeH2Label),
	)
	fmt.Fprintf(&sb, `<text x="20" y="194" fill="#9fb0d9" font-size="7.9">Twisted Sq&sup2; Element Order = %d | NonSplit=%t</text>`,
		rep.PostnikovTwistedSq2Order, rep.PostnikovNonSplitSeparatedOK)

	// Right Pane: Kearns-Vazirani Discrimination Tree + Mealy & Unbounded VASS Coverability
	fmt.Fprintf(&sb, `<text x="230" y="18" fill="#bae6fd" font-size="10" font-weight="600">Discrimination-Tree L* &amp; VASS Coverability</text>`)
	fmt.Fprintf(&sb, `<rect x="230" y="26" width="218" height="84" rx="7" fill="#13203d" stroke="#a78bfa" stroke-width="1.2"/>`)
	fmt.Fprintf(&sb, `<text x="238" y="42" fill="#ddd6fe" font-size="8.7" font-weight="600">KV Disc-Tree + Rivest–Schapire O(log|w|): %.1fx</text>`, rep.DFAMQSpeedup)
	fmt.Fprintf(&sb, `<text x="238" y="57" fill="#e8eefc" font-size="8.2">Epoch DFA (%d st): Tree MQs=%d vs Table=%d</text>`,
		rep.DFADiscTreeStates, rep.DFADiscTreeMQs, rep.DFATableBaselineMQs)
	fmt.Fprintf(&sb, `<text x="238" y="72" fill="#34d399" font-size="8.2">DvP Escrow Mealy: %d canonical states (%d OQs)</text>`,
		rep.MealyProtocolStates, rep.MealyProtocolOQs)
	// Mini 4-state Mealy cycle diagram
	mealyNodes := [][2]int{{258, 94}, {310, 94}, {366, 94}, {420, 94}}
	mealyLabels := []string{"IDLE", "QUOT", "LOCK", "SETL"}
	mealyCols := []string{"#93c5fd", "#38bdf8", "#fbbf24", "#34d399"}
	for i := 0; i < 3; i++ {
		fmt.Fprintf(&sb, `<line x1="%d" y1="94" x2="%d" y2="94" stroke="#38bdf8" stroke-width="1.6"/>`, mealyNodes[i][0]+14, mealyNodes[i+1][0]-14)
	}
	for i, nd := range mealyNodes {
		fmt.Fprintf(&sb, `<rect x="%d" y="85" width="28" height="17" rx="4" fill="#0b1329" stroke="%s" stroke-width="1.2"/>`, nd[0]-14, mealyCols[i])
		fmt.Fprintf(&sb, `<text x="%d" y="96" text-anchor="middle" fill="#e8eefc" font-size="6.8" font-weight="600">%s</text>`, nd[0], mealyLabels[i])
	}

	// Unbounded VASS WSTS Backward Coverability & Farkas / Modular GCD box
	fmt.Fprintf(&sb, `<rect x="230" y="118" width="218" height="82" rx="7" fill="#13203d" stroke="#fbbf24" stroke-width="1.2"/>`)
	fmt.Fprintf(&sb, `<text x="238" y="134" fill="#fbbf24" font-size="8.7" font-weight="600">Unbounded 3-Counter VASS (Bounds %s)</text>`,
		html.EscapeString(formatIntSliceCompact(rep.VASSCounterBounds)))
	fmt.Fprintf(&sb, `<text x="238" y="149" fill="#34d399" font-size="8.2">Coverable [0,6,0]: %t (witness=%d steps)</text>`,
		rep.VASSBatchTargetCoverableOK, rep.VASSBatchWitnessLen)
	fmt.Fprintf(&sb, `<text x="238" y="165" fill="#fb7185" font-size="8.2">Mutex Breach [0,2,1] Uncoverable: %t (%d antichain)</text>`,
		rep.VASSMutexBreachUncoverableOK, rep.VASSAntichainBasisSize)
	fmt.Fprintf(&sb, `<text x="238" y="180" fill="#e8eefc" font-size="8.1">State-Eq Pruned: %s</text>`,
		html.EscapeString(rep.VASSFarkasPrunedReason))
	fmt.Fprintf(&sb, `<text x="238" y="194" fill="#9fb0d9" font-size="7.9">SNF Lattice GCD Divisor = %d | &omega;-Pump=%t</text>`,
		rep.VASSModularGCDDivisor, rep.VASSOmegaPumpVerifiedOK)

	fmt.Fprintf(&sb, `<text x="12" y="216" fill="#9fb0d9" font-size="8.6">Cunningham NetworkSimplex: %dN/%dA, cost=%d==dual=%d (%d pivots, slackness=%t)</text>`,
		rep.NetworkSimplexNodes, rep.NetworkSimplexArcs, rep.NetworkSimplexOptimalCost, rep.NetworkSimplexDualObjective, rep.NetworkSimplexPivots, rep.NetworkSimplexSlacknessOK)
	sb.WriteString(`</svg>`)
	return sb.String()
}

func buildSVGLogPolyline(vals []float64, leftX, widthX, topY, heightY, yMinLog, yMaxLog float64) string {
	if len(vals) == 0 {
		return ""
	}
	var pts []string
	denX := math.Max(1.0, float64(len(vals)-1))
	denY := math.Max(1e-9, yMaxLog-yMinLog)
	for i, v := range vals {
		lv := math.Log10(math.Max(1e-14, v))
		if lv < yMinLog {
			lv = yMinLog
		} else if lv > yMaxLog {
			lv = yMaxLog
		}
		px := leftX + (float64(i)/denX)*widthX
		py := topY + heightY - ((lv-yMinLog)/denY)*heightY
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", px, py))
	}
	return strings.Join(pts, " ")
}

// RenderWave10AAADMMSQPConvergenceInlineSVG renders crisp SSR inline SVG for Panel XI Chart 2:
// Safeguarded Type-II Anderson AA-ADMM vs Plain ADMM residual convergence, Powell-Damped BFGS
// Filter-SQP + SOC KKT convergence, and Basel III CRE40 SEC-IRBA + RBC25 72.5% Output Floor bars.
func RenderWave10AAADMMSQPConvergenceInlineSVG(rep FrontierV1150Report) string {
	var sb strings.Builder
	sb.WriteString(`<svg id="svg-aaadmm-sqp-convergence" class="viz-svg" viewBox="0 0 460 225" role="img" aria-label="Anderson Accelerated AA-ADMM and Filter-SQP Log10 KKT Convergence Curves with Basel III CRE40 SEC-IRBA and RBC25 72.5% Output Floor Capital Stack">`)
	sb.WriteString(`<title id="svg-wave10-conv-title">Safeguarded Type-II AA-ADMM and Powell-Damped Filter-SQP KKT Convergence with Basel III SEC-IRBA and Output Floor</title>`)

	// Left subplot (x: 28..252, y: 30..176): Log10 KKT / Residual curves for Plain ADMM, AA-ADMM, and Filter-SQP
	sb.WriteString(`<text x="14" y="18" fill="#bae6fd" font-size="10" font-weight="600">AA-ADMM &amp; Filter-SQP Log10 KKT Convergence</text>`)
	sb.WriteString(`<rect x="26" y="28" width="232" height="150" rx="5" fill="#0d162c" stroke="#23345c" stroke-width="1"/>`)
	// -9 tolerance reference line
	const yMinLog, yMaxLog = -13.0, 2.0
	tolY := 28.0 + 150.0 - ((-9.0-yMinLog)/(yMaxLog-yMinLog))*150.0
	fmt.Fprintf(&sb, `<line x1="26" y1="%.1f" x2="258" y2="%.1f" stroke="#fbbf24" stroke-width="1.1" stroke-dasharray="4,3"/>`, tolY, tolY)
	fmt.Fprintf(&sb, `<text x="32" y="%.1f" fill="#fbbf24" font-size="7.6">10^-9 KKT tol</text>`, tolY-3)

	plainPts := buildSVGLogPolyline(rep.PlainADMMResidualCurve, 32, 220, 34, 138, yMinLog, yMaxLog)
	aaPts := buildSVGLogPolyline(rep.AAADMMResidualCurve, 32, 220, 34, 138, yMinLog, yMaxLog)
	sqpPts := buildSVGLogPolyline(rep.SQPHS71KKTHistory, 32, 220, 34, 138, yMinLog, yMaxLog)

	if plainPts != "" {
		fmt.Fprintf(&sb, `<polyline points="%s" fill="none" stroke="#fb7185" stroke-width="2" stroke-dasharray="4,3"/>`, plainPts)
	}
	if aaPts != "" {
		fmt.Fprintf(&sb, `<polyline points="%s" fill="none" stroke="#34d399" stroke-width="2.3"/>`, aaPts)
	}
	if sqpPts != "" {
		fmt.Fprintf(&sb, `<polyline points="%s" fill="none" stroke="#38bdf8" stroke-width="2.2"/>`, sqpPts)
	}
	fmt.Fprintf(&sb, `<text x="32" y="45" fill="#fb7185" font-size="7.8">Plain ADMM (%d it)</text>`, rep.PlainADMMIterations)
	fmt.Fprintf(&sb, `<text x="32" y="57" fill="#34d399" font-size="7.8" font-weight="600">AA-ADMM (%d it, %.1fx)</text>`, rep.AAADMMIterations, rep.AAADMMSpeedup)
	fmt.Fprintf(&sb, `<text x="32" y="69" fill="#38bdf8" font-size="7.8" font-weight="600">Filter-SQP HS71 (%d it, %.1e)</text>`, rep.SQPHS71Iterations, rep.SQPHS71KKTResidual)

	// Right subplot (x: 272..448, y: 28..178): Basel III CRE40 SEC-IRBA Tranches + RBC25 Output Floor RWA Bars
	fmt.Fprintf(&sb, `<text x="272" y="18" fill="#bae6fd" font-size="10" font-weight="600">CRE40 SEC-IRBA &amp; %.1f%% Floor</text>`, rep.OutputFloorRate*100.0)
	sb.WriteString(`<rect x="272" y="28" width="176" height="150" rx="5" fill="#0d162c" stroke="#23345c" stroke-width="1"/>`)

	rwaVals := []float64{
		float64(max(int64(1), rep.UnflooredRWAMinor)),
		float64(max(int64(1), rep.FlooredRWAMinor)),
		float64(max(int64(1), rep.StandardizedRWAMinor)),
	}
	rwaMax := math.Max(rwaVals[2], math.Max(rwaVals[0], rwaVals[1]))
	rwaLabels := []string{"IRB", "FLR", "STD"}
	rwaCols := []string{"#38bdf8", "#34d399", "#a78bfa"}
	for bi, rv := range rwaVals {
		bh := math.Max(8.0, (rv/rwaMax)*96.0)
		bx := 286.0 + float64(bi)*52.0
		by := 142.0 - bh
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="32" height="%.1f" rx="3" fill="%s"/>`, bx, by, bh, rwaCols[bi])
		fmt.Fprintf(&sb, `<text x="%.1f" y="155" text-anchor="middle" fill="#e8eefc" font-size="7.8" font-weight="600">%s</text>`, bx+16, rwaLabels[bi])
	}
	fmt.Fprintf(&sb, `<text x="280" y="171" fill="#fbbf24" font-size="7.7">Tranche RW: %d / %d / %d bps</text>`,
		rep.SecSeniorNonSTCRWBps, rep.SecMezzanineRWBps, rep.SecEquityRWBps)

	fmt.Fprintf(&sb, `<text x="14" y="196" fill="#34d399" font-size="8.3">Rosenbrock Circle SQP: f*=%.1e (KKT=%.1e, SOC=%d) | HS71 f*=%.6f</text>`,
		rep.SQPRosenbrockObjective, rep.SQPRosenbrockKKTResidual, rep.SQPRosenbrockSOCAccepted, rep.SQPHS71Objective)
	fmt.Fprintf(&sb, `<text x="14" y="213" fill="#9fb0d9" font-size="8.3">CET1=%d bps | MDA Headroom=+%d bps | colr.016 Surplus=%d minor | Floor Binding=%t</text>`,
		rep.CET1RatioBps, rep.MDATriggerHeadroomBps, rep.Colr016SurplusMinor, rep.OutputFloorBinding)
	sb.WriteString(`</svg>`)
	return sb.String()
}

func wave10SpeedColor(norm float64) string {
	t := math.Max(0.0, math.Min(1.0, norm))
	r := int(math.Round(12 + 44*t + 195*math.Pow(t, 2.1)))
	g := int(math.Round(24 + 188*math.Pow(t, 0.95)))
	b := int(math.Round(72 + 175*math.Sin(math.Pi*math.Min(1.0, 0.15+0.75*t))))
	return fmt.Sprintf("rgb(%d,%d,%d)", r, g, b)
}

// RenderWave10LBMVelocityVortexInlineSVG renders crisp SSR inline SVG for Panel XI Chart 3:
// 2D D2Q9 MRT Lid-Driven Cavity (Re=100) velocity magnitude heatmap + quiver vectors + primary vortex
// crosshair (x_c, y_c), alongside Ghia-Ghia-Shin centerline profiles u_x(0.5,y) & u_y(x,0.5).
func RenderWave10LBMVelocityVortexInlineSVG(rep FrontierV1150Report) string {
	var sb strings.Builder
	sb.WriteString(`<svg id="svg-lbm-d2q9-cavity" class="viz-svg" viewBox="0 0 460 225" role="img" aria-label="2D D2Q9 MRT Lattice-Boltzmann Lid-Driven Cavity Velocity Field, Primary Vortex Core, and Centerline Profiles">`)
	sb.WriteString(`<title id="svg-wave10-lbm-title">2D D2Q9 MRT Lid-Driven Cavity Velocity Field, Primary Vortex Center, and Ghia Centerline Profiles</title>`)

	fmt.Fprintf(&sb, `<text x="14" y="18" fill="#bae6fd" font-size="10" font-weight="600">D2Q9 MRT Lid-Driven Cavity (%d&times;%d, Re=%.0f)</text>`,
		rep.LBMCavitySize, rep.LBMCavitySize, rep.LBMCavityReynolds)

	// Left square (x: 16..184, y: 26..194 => 168x168): Velocity magnitude field + quiver + vortex core
	gN := rep.LBMCoarseGridN
	if gN >= 4 && len(rep.LBMCoarseSpeed) >= gN*gN {
		maxSpd := 0.01
		for _, v := range rep.LBMCoarseSpeed {
			if v > maxSpd {
				maxSpd = v
			}
		}
		cell := 168.0 / float64(gN)
		for j := 0; j < gN; j++ {
			for i := 0; i < gN; i++ {
				spd := rep.LBMCoarseSpeed[j*gN+i]
				px := 16.0 + float64(i)*cell
				py := 26.0 + float64(gN-1-j)*cell
				fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`,
					px, py, cell+0.6, cell+0.6, wave10SpeedColor(spd/maxSpd))
			}
		}
		// Overlay normalized quiver vectors every 2 coarse cells
		for j := 1; j < gN-1; j += 2 {
			for i := 1; i < gN-1; i += 2 {
				idx := j*gN + i
				ux := rep.LBMCoarseUx[idx]
				uy := rep.LBMCoarseUy[idx]
				mag := math.Hypot(ux, uy)
				if mag < 1e-4 {
					continue
				}
				scale := 7.5 * math.Min(1.0, math.Sqrt(mag)) / mag
				cx := 16.0 + (float64(i)+0.5)*cell
				cy := 26.0 + (float64(gN-1-j)+0.5)*cell
				fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#e8eefc" stroke-opacity="0.72" stroke-width="1"/>`,
					cx, cy, cx+ux*scale, cy-uy*scale)
			}
		}
	} else {
		sb.WriteString(`<rect x="16" y="26" width="168" height="168" fill="#13203d"/>`)
	}
	sb.WriteString(`<rect x="16" y="26" width="168" height="168" fill="none" stroke="#38bdf8" stroke-width="1.2"/>`)

	// Primary vortex crosshair (x_c, y_c) in [0,1]^2
	vxPx := 16.0 + math.Max(0.0, math.Min(1.0, rep.LBMCavityVortexX))*168.0
	vyPx := 26.0 + (1.0-math.Max(0.0, math.Min(1.0, rep.LBMCavityVortexY)))*168.0
	fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="5" fill="none" stroke="#fb7185" stroke-width="1.8"/>`, vxPx, vyPx)
	fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#fb7185" stroke-width="1.4"/>`, vxPx-7, vyPx, vxPx+7, vyPx)
	fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#fb7185" stroke-width="1.4"/>`, vxPx, vyPx-7, vxPx, vyPx+7)

	// Right plot (x: 204..446, y: 26..194): Centerline u_x(0.5, y)/U_lid & u_y(x, 0.5)/U_lid profiles
	sb.WriteString(`<text x="204" y="18" fill="#bae6fd" font-size="10" font-weight="600">Centerline u_x(0.5,y) &amp; u_y(x,0.5) / U_lid</text>`)
	sb.WriteString(`<rect x="204" y="26" width="242" height="168" rx="5" fill="#0d162c" stroke="#23345c" stroke-width="1"/>`)
	// Zero velocity baseline (-0.4 .. +1.05 mapped vertically)
	const uMin, uMax = -0.35, 1.05
	zeroPy := 26.0 + 168.0 - ((0.0-uMin)/(uMax-uMin))*168.0
	fmt.Fprintf(&sb, `<line x1="204" y1="%.1f" x2="446" y2="%.1f" stroke="#475569" stroke-width="1" stroke-dasharray="3,3"/>`, zeroPy, zeroPy)

	coords := rep.LBMCenterlineCoords
	uxProf := rep.LBMCenterlineUxNorm
	uyProf := rep.LBMCenterlineUyNorm
	if len(coords) >= 2 && len(uxProf) == len(coords) && len(uyProf) == len(coords) {
		var uxPts, uyPts []string
		for i, sCoord := range coords {
			px := 210.0 + sCoord*230.0
			pyUx := 32.0 + 156.0 - ((math.Max(uMin, math.Min(uMax, uxProf[i]))-uMin)/(uMax-uMin))*156.0
			pyUy := 32.0 + 156.0 - ((math.Max(uMin, math.Min(uMax, uyProf[i]))-uMin)/(uMax-uMin))*156.0
			uxPts = append(uxPts, fmt.Sprintf("%.1f,%.1f", px, pyUx))
			uyPts = append(uyPts, fmt.Sprintf("%.1f,%.1f", px, pyUy))
		}
		fmt.Fprintf(&sb, `<polyline points="%s" fill="none" stroke="#34d399" stroke-width="2.2"/>`, strings.Join(uxPts, " "))
		fmt.Fprintf(&sb, `<polyline points="%s" fill="none" stroke="#fbbf24" stroke-width="2" stroke-dasharray="5,3"/>`, strings.Join(uyPts, " "))
	}
	fmt.Fprintf(&sb, `<text x="212" y="43" fill="#34d399" font-size="8" font-weight="600">u_x(0.5,y) min=%.3f</text>`, rep.LBMCavityMinCenterUx)
	fmt.Fprintf(&sb, `<text x="212" y="56" fill="#fbbf24" font-size="8" font-weight="600">u_y(x,0.5) [%.3f, +%.3f]</text>`, rep.LBMCavityMinCenterUy, rep.LBMCavityMaxCenterUy)
	fmt.Fprintf(&sb, `<text x="212" y="185" fill="#9fb0d9" font-size="7.9">Poiseuille L2 Err = %.2e (&lt;1e-3)</text>`, rep.LBMPoiseuilleRelL2Err)

	fmt.Fprintf(&sb, `<text x="14" y="213" fill="#34d399" font-size="8.4">Vortex Core=(%.3f, %.3f) | Mass Defect |&Delta;M|/M_0 = %.2e (&lt;1e-12)</text>`,
		rep.LBMCavityVortexX, rep.LBMCavityVortexY, rep.LBMCavityMassError)
	sb.WriteString(`</svg>`)
	return sb.String()
}

// RenderPanelXIHTML renders the complete dark-theme Panel XI card for /lab/observatory,
// embedding crisp SSR inline SVG charts for Poincare Duality / Postnikov k-invariants,
// AA-ADMM & Filter-SQP KKT convergence, and 2D D2Q9 MRT lid-driven cavity velocity/vortex fields,
// plus accessible live re-solve controls and BigInt capital-hold conservation verification.
func RenderPanelXIHTML(rep FrontierV1150Report) string {
	svgTopo := RenderWave10PoincarePostnikovVASSInlineSVG(rep)
	svgConv := RenderWave10AAADMMSQPConvergenceInlineSVG(rep)
	svgLBM := RenderWave10LBMVelocityVortexInlineSVG(rep)

	return fmt.Sprintf(`    <section id="panel-wave10-poincare-vass-aaadmm-sqp-lbm" class="card" aria-labelledby="panel-wave10-heading" style="grid-column: 1 / -1;">
      <h2 id="panel-wave10-heading">XI. Frontier Wave X &amp; Grand Unification VI (v1.15.0) — Postnikov &amp; Poincar&eacute;-Duality Manifolds &times; Discrimination-Tree Protocol Learning &amp; VASS Coverability &times; Anderson AA-ADMM, Filter-SQP &amp; D2Q9 MRT Lattice-Boltzmann CFD</h2>
      <div class="controls">
        <label for="select-wave10-cavity" style="font-size:0.84rem;">D2Q9 Lattice:</label>
        <select id="select-wave10-cavity">
          <option value="29">29&times;29 Lattice</option>
          <option value="33" selected>33&times;33 Lattice (Re=100)</option>
          <option value="41">41&times;41 Lattice (Re=100)</option>
        </select>
        <label for="select-wave10-floor" style="font-size:0.84rem;">RBC25 Output Floor:</label>
        <select id="select-wave10-floor">
          <option value="0.725" selected>72.5%% Steady-State Floor</option>
          <option value="0.600">60.0%% Transitional Floor</option>
          <option value="0.500">50.0%% Initial Floor</option>
        </select>
        <label for="select-wave10-notional" style="font-size:0.84rem;">Notional:</label>
        <select id="select-wave10-notional">
          <option value="5000000" selected>$50,000 (5M minor)</option>
          <option value="10000000">$100,000 (10M minor)</option>
          <option value="25000000">$250,000 (25M minor)</option>
        </select>
        <button type="button" id="btn-wave10-resolve">Live Re-Solve Wave X (/api/lab/frontier-wave10)</button>
        <span id="v1150-live-status" role="status" aria-live="polite" style="font-size:0.82rem;color:var(--amber);"></span>
        <span style="font-size:0.84rem;margin-left:auto;">
          Wave X <code>BigInt</code> Capital Hold:
          <strong id="obs-v1150-bigint-conservation" role="status" aria-live="polite" data-seed="%s" data-cash="%s" data-hold="%s">verifying...</strong>
        </span>
      </div>
      <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(300px,1fr));gap:1rem;">
        <div id="wave10-svg-slot-topo">%s</div>
        <div id="wave10-svg-slot-conv">%s</div>
        <div id="wave10-svg-slot-lbm">%s</div>
      </div>
      <div class="stat-row">
        <span>Poincar&eacute; Duality (T&sup2;=%s vs Klein Z=%t/F&#8322;=%t) &amp; Postnikov (%s) + Whitehead Cone=%s: <strong id="v1150-gentzen-ok">%t</strong></span>
        <span>KV Disc-Tree L* (%.1fx, %d st) + Mealy (%d st) &amp; VASS ([0,6,0]=%t, MutexSafe=%t, GCD=%d): <strong id="v1150-vass-ok">%t</strong></span>
        <span>AA-ADMM (%.1fx, %d&lt;%d it) + Filter-SQP (HS71=%.1e, Rosen=%.1e): <strong id="v1150-opt-ok">%t</strong></span>
        <span>D2Q9 MRT (%d&times;%d Re=100, Vortex=(%.3f,%.3f), |&Delta;M|=%.1e, Pois=%.1e): <strong id="v1150-lbm-ok">%t</strong></span>
        <span>CRE40 SEC-IRBA (%d/%d/%d bps) + %.1f%% Floor (AddOn=%d) + NetworkSimplex (cost=%d): <strong id="v1150-sec-floor-cap">%s minor (cert=%t)</strong></span>
      </div>
    </section>`,
		html.EscapeString(rep.SeedCashMinorStr),
		html.EscapeString(rep.PostHoldCashMinorStr),
		html.EscapeString(rep.TotalV1150CapitalHoldMinorStr),
		svgTopo,
		svgConv,
		svgLBM,
		html.EscapeString(formatIntSliceCompact(rep.TorusT2BettiZ)),
		rep.KleinIntegralPoincareHolds,
		rep.KleinMod2PoincareHolds,
		html.EscapeString(rep.PostnikovS2K3SteenrodExpr),
		html.EscapeString(rep.WhiteheadDeg2ConeH2Label),
		rep.GentzenV110CertifiedOK,
		rep.DFAMQSpeedup,
		rep.DFADiscTreeStates,
		rep.MealyProtocolStates,
		rep.VASSBatchTargetCoverableOK,
		rep.VASSMutexBreachUncoverableOK,
		rep.VASSModularGCDDivisor,
		rep.AngluinCertifiedOK && rep.VASSCertifiedOK,
		rep.AAADMMSpeedup,
		rep.AAADMMIterations,
		rep.PlainADMMIterations,
		rep.SQPHS71KKTResidual,
		rep.SQPRosenbrockKKTResidual,
		rep.AAADMMCertifiedOK && rep.SQPCertifiedOK,
		rep.LBMCavitySize,
		rep.LBMCavitySize,
		rep.LBMCavityVortexX,
		rep.LBMCavityVortexY,
		rep.LBMCavityMassError,
		rep.LBMPoiseuilleRelL2Err,
		rep.LBMCertifiedOK,
		rep.SecSeniorNonSTCRWBps,
		rep.SecMezzanineRWBps,
		rep.SecEquityRWBps,
		rep.OutputFloorRate*100.0,
		rep.OutputFloorAddOnMinor,
		rep.NetworkSimplexOptimalCost,
		html.EscapeString(rep.TotalV1150CapitalHoldMinorStr),
		rep.AllCertified,
	)
}
