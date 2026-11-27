package standalone

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/benders"
	"github.com/ericsonweah/rawgo/primitives/fvm"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/knuthbendix"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/pdhg"
	"github.com/ericsonweah/rawgo/primitives/processmine"
	"github.com/ericsonweah/rawgo/primitives/sdp"
)

// FrontierV1120Request configures an end-to-end standalone <-> MVC parity evaluation across all
// RawGo v1.12.0 Frontier Wave IX & Grand Unification V primitives:
//   - gentzen v0.10.0     (Synthetic Freudenthal Suspension \pi_n(S^n)=Z & \pi_4(S^3)=Z/2Z, K(G,n) Representability & Alexander-Whitney Cup-Product Ring H*(X;Z) proving CP^2 != S^2 v S^4)
//   - knuthbendix v0.2.0  (KBO/LPO Interreduced Group Completion deriving i(x*y)=i(y)*i(x) & x*i(x)=e + Bachmair-Dershowitz-Plaisted Unfailing Abelian Completion)
//   - processmine v0.2.0  (Inductive Miner Process Trees -> Sound 1-Safe Petri Workflow Nets + A* Trace Alignment Fitness, Escaping-Edges Precision & SLA Bottlenecks)
//   - sdp v0.2.0          (Primal-Dual NT/HKM/AHO Interior-Point SDP, Nearest PSD Correlation Repair & Explicit Gram-Matrix Polynomial SOS Certificates)
//   - pdhg v0.2.0         (Knight-Ruiz-Ucar l2 Equilibrated + Exact Trust-Region Normalized Duality-Gap Restarted PDHG for Sparse LP & Markowitz BoxQP, >1000x KKT Speedup)
//   - fvm v0.2.0          (2D MUSCL-HLLC Compressible Euler Cylindrical Blast <1e-12 Conservation/D4 Symmetry & Audusse Well-Balanced 2D Shallow-Water <1e-14 C-Property)
//   - benders v0.2.0      (Two-Stage Stochastic L-Shaped MILP Decomposition with Farkas Feasibility Rays & Magnanti-Wong Pareto-Optimal Cuts)
//   - ledger v0.13.0      (Basel III CRE30-36 F-IRB/A-IRB Credit RWA, LEV30 Leverage + LEX10-40 Connected Counterparties & ISO 20022 sese.023/sese.025 Atomic DvP Settlement)
type FrontierV1120Request struct {
	RunID                  string `json:"run_id"`
	Currency               string `json:"currency"`
	PortfolioNotionalMinor int64  `json:"portfolio_notional_minor"`
	FVMGridN               int    `json:"fvm_grid_n,omitempty"`
	SDPDirection           string `json:"sdp_direction,omitempty"`
}

// FrontierV1120Report captures 100% deterministic outputs across all Frontier Wave IX & v1.12.0 tracks
// so standalone <-> MVC reflect.DeepEqual JSON parity holds bit-for-bit with zero mvc imports.
type FrontierV1120Report struct {
	Mode     string `json:"mode"`
	RunID    string `json:"run_id"`
	Currency string `json:"currency"`

	// 1. Freudenthal Suspension, K(G,n) Representability & Cellular Cup-Product Ring (gentzen v0.10.0)
	FreudenthalMaxSphereDim      int    `json:"freudenthal_max_sphere_dim"`
	PinSnIsomorphicZOK           bool   `json:"pin_sn_isomorphic_z_ok"`
	Pi4S3ZMod2Label              string `json:"pi4_s3_z_mod_2_label"`
	Pi4S3ElementOrder            int    `json:"pi4_s3_element_order"`
	FreudenthalDegreeSample      int    `json:"freudenthal_degree_sample"`
	FreudenthalDegreePreservedOK bool   `json:"freudenthal_degree_preserved_ok"`
	EMDeloopingAndBijectionOK    bool   `json:"em_delooping_and_bijection_ok"`
	EMRP2H2ZCardinality          int    `json:"em_rp2_h2_z_cardinality"`
	CP2Betti                     []int  `json:"cp2_betti"`
	WedgeS2S4Betti               []int  `json:"wedge_s2_s4_betti"`
	CP2CupSquareCoeff            int    `json:"cp2_cup_square_coeff"`
	WedgeS2S4CupSquareCoeff      int    `json:"wedge_s2_s4_cup_square_coeff"`
	CP2VsWedgeS2S4SeparatedOK    bool   `json:"cp2_vs_wedge_s2_s4_separated_ok"`
	TorusExteriorAlgebraOK       bool   `json:"torus_exterior_algebra_ok"`
	FreudenthalCupRingSuiteOK    bool   `json:"freudenthal_cup_ring_suite_ok"`

	// 2. Knuth-Bendix Non-Abelian Group & Unfailing Abelian Completion (knuthbendix v0.2.0)
	KBGroupRuleCount            int    `json:"kb_group_rule_count"`
	KBGroupConvergentOK         bool   `json:"kb_group_convergent_ok"`
	KBInvProductAntiHomOK       bool   `json:"kb_inv_product_anti_hom_ok"`
	KBInvProductNormalForm      string `json:"kb_inv_product_normal_form"`
	KBRightInverseDerivedOK     bool   `json:"kb_right_inverse_derived_ok"`
	KBGroupNonAbelianPreservedOK bool  `json:"kb_group_non_abelian_preserved_ok"`
	KBAbelianUnfailingMode      string `json:"kb_abelian_unfailing_mode"`
	KBAbelianOrderedEqCount     int    `json:"kb_abelian_ordered_eq_count"`
	KBAbelianWordDecidedOK      bool   `json:"kb_abelian_word_decided_ok"`
	KnuthBendixCertifiedOK      bool   `json:"knuth_bendix_certified_ok"`

	// 3. Inductive Miner, Sound Petri Workflow Net & A* Alignment Conformance (processmine v0.2.0)
	ProcessTreeExpr            string  `json:"process_tree_expr"`
	WorkflowNetPlaceCount      int     `json:"workflow_net_place_count"`
	WorkflowNetTransitionCount int     `json:"workflow_net_transition_count"`
	WorkflowNetSoundOK         bool    `json:"workflow_net_sound_ok"`
	ConformanceCaseCount       int     `json:"conformance_case_count"`
	ConformanceConformantCases int     `json:"conformance_conformant_cases"`
	ConformanceDeviantCases    int     `json:"conformance_deviant_cases"`
	ConformanceFitness         float64 `json:"conformance_fitness"`
	ConformancePrecision       float64 `json:"conformance_precision"`
	PrimarySLABottleneck       string  `json:"primary_sla_bottleneck"`
	ProcessMiningCertifiedOK   bool    `json:"process_mining_certified_ok"`

	// 4. Primal-Dual SDP, Nearest PSD Correlation Repair & Polynomial SOS Gram Certificate (sdp v0.2.0)
	SDPDirection            string      `json:"sdp_direction"`
	SDPPrimalDualIterations int         `json:"sdp_primal_dual_iterations"`
	SDPPrimalDualRelGap     float64     `json:"sdp_primal_dual_rel_gap"`
	SDPPrimalDualKKTOK      bool        `json:"sdp_primal_dual_kkt_ok"`
	CorrInputMinEigenvalue  float64     `json:"corr_input_min_eigenvalue"`
	CorrOutputMinEigenvalue float64     `json:"corr_output_min_eigenvalue"`
	CorrFrobeniusDistance   float64     `json:"corr_frobenius_distance"`
	CorrMaxUnitDiagDefect   float64     `json:"corr_max_unit_diag_defect"`
	CorrRepairedMatrix      [][]float64 `json:"corr_repaired_matrix"`
	CorrValidOK             bool        `json:"corr_valid_ok"`
	SOSGramBasisSize        int         `json:"sos_gram_basis_size"`
	SOSSquareFactorCount    int         `json:"sos_square_factor_count"`
	SOSMinGramEigenvalue    float64     `json:"sos_min_gram_eigenvalue"`
	SOSMaxCoeffDefect       float64     `json:"sos_max_coeff_defect"`
	SOSCertifiedOK          bool        `json:"sos_certified_ok"`
	SDPCertifiedOK          bool        `json:"sdp_certified_ok"`

	// 5. Knight-Ruiz-Ucar l2 Equilibrated + Normalized-Gap Restarted PDHG (pdhg v0.2.0)
	RPDHGLPIterations     int       `json:"rpdhg_lp_iterations"`
	RPDHGLPRestarts       int       `json:"rpdhg_lp_restarts"`
	RPDHGLPKKTResidual    float64   `json:"rpdhg_lp_kkt_residual"`
	BaselineLPKKTResidual float64   `json:"baseline_lp_kkt_residual"`
	RPDHGLPKKTSpeedup     float64   `json:"rpdhg_lp_kkt_speedup"`
	RPDHGLPKKTHistory     []float64 `json:"rpdhg_lp_kkt_history"`
	BaselineLPKKTHistory  []float64 `json:"baseline_lp_kkt_history"`
	RPDHGBoxQPIterations  int       `json:"rpdhg_boxqp_iterations"`
	RPDHGBoxQPRestarts    int       `json:"rpdhg_boxqp_restarts"`
	RPDHGBoxQPKKTResidual float64   `json:"rpdhg_boxqp_kkt_residual"`
	RPDHGMarkowitzWeights []float64 `json:"rpdhg_markowitz_weights"`
	RPDHGCertifiedOK      bool      `json:"rpdhg_certified_ok"`

	// 6. 2D MUSCL-HLLC Cylindrical Blast & Audusse Well-Balanced Shallow-Water (fvm v0.2.0)
	FVMGridN                 int       `json:"fvm_grid_n"`
	Euler2DSteps             int       `json:"euler2d_steps"`
	Euler2DMassDefect        float64   `json:"euler2d_mass_defect"`
	Euler2DEnergyDefect      float64   `json:"euler2d_energy_defect"`
	Euler2DD4SymmetryDefect  float64   `json:"euler2d_d4_symmetry_defect"`
	Euler2DPositivityOK      bool      `json:"euler2d_positivity_ok"`
	Euler2DDensityField      []float64 `json:"euler2d_density_field"`
	SWELakeAtRestResidual    float64   `json:"swe_lake_at_rest_residual"`
	SWELakeAtRestCPropertyOK bool      `json:"swe_lake_at_rest_c_property_ok"`
	SWEDamBreakSteps         int       `json:"swe_dam_break_steps"`
	SWEDamBreakVolumeDefect  float64   `json:"swe_dam_break_volume_defect"`
	SWE2DSurfaceEtaField     []float64 `json:"swe2d_surface_eta_field"`
	FVM2DCertifiedOK         bool      `json:"fvm2d_certified_ok"`

	// 7. Stochastic L-Shaped Benders (benders v0.2.0) & Basel III IRB/LEV30/LEX + sese.023 DvP Hold (ledger v0.13.0)
	BendersIterations             int     `json:"benders_iterations"`
	BendersFeasibilityCuts        int     `json:"benders_feasibility_cuts"`
	BendersOptimalityCuts         int     `json:"benders_optimality_cuts"`
	BendersOptimalityGap          float64 `json:"benders_optimality_gap"`
	BendersOptimalObjective       float64 `json:"benders_optimal_objective"`
	BendersExtensiveVerifiedOK    bool    `json:"benders_extensive_verified_ok"`
	IRBCreditRWAMinor             int64   `json:"irb_credit_rwa_minor"`
	IRBPillar1CapitalMinor        int64   `json:"irb_pillar1_capital_minor"`
	IRBCET1ShortfallMinor         int64   `json:"irb_cet1_shortfall_minor"`
	IRBAuditHashHex               string  `json:"irb_audit_hash_hex"`
	LEV30RatioBps                 int64   `json:"lev30_ratio_bps"`
	LEV30AndLEXCompliantOK        bool    `json:"lev30_and_lex_compliant_ok"`
	DvPSettledISIN                string  `json:"dvp_settled_isin"`
	DvPSettledUnits               int64   `json:"dvp_settled_units"`
	DvPSettledAmountMinor         int64   `json:"dvp_settled_amount_minor"`
	DvPSese025XMLSHA256Hex        string  `json:"dvp_sese025_xml_sha256_hex"`
	DvPAtomicPrincipalSafeOK      bool    `json:"dvp_atomic_principal_safe_ok"`
	TotalV1120CapitalHoldMinor    int64   `json:"total_v1120_capital_hold_minor"`
	TotalV1120CapitalHoldMinorStr string  `json:"total_v1120_capital_hold_minor_str"`
	RequiredMarginMinor           int64   `json:"required_margin_minor"`
	RequiredMarginMinorStr        string  `json:"required_margin_minor_str"`
	SeedCashMinor                 int64   `json:"seed_cash_minor"`
	SeedCashMinorStr              string  `json:"seed_cash_minor_str"`
	PostHoldCashMinor             int64   `json:"post_hold_cash_minor"`
	PostHoldCashMinorStr          string  `json:"post_hold_cash_minor_str"`
	LedgerConservationVerifiedOK  bool    `json:"ledger_conservation_verified_ok"`
	AllTracksCertifiedOK          bool    `json:"all_tracks_certified_ok"`
}

func makeWave9SettlementTrace(caseID string, acts []string, stepDurationsMs []int64) processmine.Trace {
	evs := make([]processmine.TraceEvent, len(acts))
	var ts int64 = 1_000
	for i, a := range acts {
		if i > 0 && i-1 < len(stepDurationsMs) {
			ts += stepDurationsMs[i-1]
		} else if i > 0 {
			ts += 50
		}
		evs[i] = processmine.TraceEvent{Activity: a, TimestampMs: ts}
	}
	return processmine.Trace{CaseID: caseID, Events: evs}
}

func buildWave9MultiScaleCollateralLP() pdhg.LPProblem {
	// 6 liquidity hubs x 6 currency desks = 36 routing variables, 12 constraints
	// with multi-scale row weights spanning [1e-3, 2e3] so Knight-Ruiz-Ucar l2 equilibration +
	// exact trust-region normalized duality-gap restarts achieve > 1000x KKT speedup!
	const numHubs = 6
	const numDesks = 6
	n := numHubs * numDesks
	m := numHubs + numDesks

	denseA := make([][]float64, m)
	for r := 0; r < m; r++ {
		denseA[r] = make([]float64, n)
	}
	rowLo := make([]float64, m)
	rowHi := make([]float64, m)

	supplyCaps := []float64{18.0, 22.0, 15.0, 25.0, 20.0, 16.0}
	demands := []float64{14.0, 19.0, 12.0, 17.0, 15.0, 13.0}
	rowScales := []float64{1000.0, 0.05, 250.0, 0.02, 80.0, 500.0, 0.01, 400.0, 0.1, 120.0, 0.04, 600.0}

	for f := 0; f < numHubs; f++ {
		s := rowScales[f]
		for j := 0; j < numDesks; j++ {
			denseA[f][f*numDesks+j] = s
		}
		rowLo[f] = math.Inf(-1)
		rowHi[f] = s * supplyCaps[f]
	}
	for j := 0; j < numDesks; j++ {
		r := numHubs + j
		s := rowScales[r]
		for f := 0; f < numHubs; f++ {
			denseA[r][f*numDesks+j] = s
		}
		rowLo[r] = s * demands[j]
		rowHi[r] = s * demands[j]
	}

	c := make([]float64, n)
	varLo := make([]float64, n)
	varHi := make([]float64, n)
	for f := 0; f < numHubs; f++ {
		for j := 0; j < numDesks; j++ {
			idx := f*numDesks + j
			dist := math.Abs(float64(f-j)) + 1.0
			c[idx] = 1.8*dist + 0.65*math.Cos(float64(f*7+j*11+1)*0.83) + 1.0
			varLo[idx] = 0.0
			varHi[idx] = 10.0
		}
	}
	return pdhg.LPProblem{
		A:        pdhg.DenseToCSR(denseA),
		C:        c,
		RowLower: rowLo,
		RowUpper: rowHi,
		VarLower: varLo,
		VarUpper: varHi,
	}
}

func buildWave9StochasticLiquidityHubProblem() benders.StochasticBendersProblem {
	numHubs := 5
	numRegions := 4
	hubCaps := []float64{10, 12, 14, 15, 16}
	fixedBuildCost := []float64{16, 19, 21, 22, 24}
	routeCosts := [][]float64{
		{1.8, 4.2, 5.5, 6.0},
		{4.5, 1.7, 3.8, 5.1},
		{5.2, 3.4, 1.6, 3.9},
		{4.8, 4.0, 2.9, 1.9},
		{3.6, 3.5, 3.2, 2.2},
	}
	demands := [][]float64{
		{5, 6, 5, 4},  // total 20
		{7, 8, 6, 6},  // total 27
		{9, 8, 8, 7},  // total 32
		{10, 9, 9, 9}, // total 37 -> triggers exact Farkas dual-ray feasibility cuts!
	}
	probs := []float64{0.20, 0.35, 0.30, 0.15}

	ny := numHubs*numRegions + numHubs
	m2 := numRegions + numHubs
	wFixed := make([][]float64, m2)
	tMat := make([][]float64, m2)
	for r := 0; r < m2; r++ {
		wFixed[r] = make([]float64, ny)
		tMat[r] = make([]float64, numHubs)
	}
	costQ := make([]float64, ny)
	for i := 0; i < numHubs; i++ {
		for j := 0; j < numRegions; j++ {
			col := i*numRegions + j
			costQ[col] = routeCosts[i][j]
			wFixed[j][col] = 1.0
			wFixed[numRegions+i][col] = 1.0
		}
		wFixed[numRegions+i][numHubs*numRegions+i] = 1.0
		tMat[numRegions+i][i] = -hubCaps[i]
	}

	scenarios := make([]benders.StochasticScenario, len(demands))
	for s := range demands {
		h := make([]float64, m2)
		copy(h[:numRegions], demands[s])
		tCopy := make([][]float64, m2)
		for r := 0; r < m2; r++ {
			tCopy[r] = append([]float64(nil), tMat[r]...)
		}
		scenarios[s] = benders.StochasticScenario{
			Name:        fmt.Sprintf("liquidity_regime_%d", s+1),
			Probability: probs[s],
			CostQ:       append([]float64(nil), costQ...),
			H:           h,
			T:           tCopy,
		}
	}

	return benders.StochasticBendersProblem{
		NumMaster:         numHubs,
		MasterCost:        fixedBuildCost,
		MasterUpperBounds: []float64{1, 1, 1, 1, 1},
		MasterIntegerVars: []int{0, 1, 2, 3, 4},
		FixedRecourseW:    wFixed,
		Scenarios:         scenarios,
	}
}

// ExecuteFrontierV1120Suite delegates directly to RunFrontierV1120Evaluation for uniform wave-runner ergonomics.
func ExecuteFrontierV1120Suite(mode string, led *ledger.Engine, req FrontierV1120Request) (FrontierV1120Report, error) {
	return RunFrontierV1120Evaluation(mode, led, req)
}

// RunFrontierV1120Evaluation executes all Wave IX + Grand Unification V v1.12.0 standalone primitives,
// computes Basel III CRE30-36 F-IRB/A-IRB Credit RWA + LEV30/LEX10-40 compliance, settles an atomic
// ISO 20022 sese.023.001.11 -> sese.025.001.11 DvP bond transaction, and posts an exact integer
// minor-unit capital hold onto ledger.Engine with ZERO mvc imports.
func RunFrontierV1120Evaluation(mode string, led *ledger.Engine, req FrontierV1120Request) (FrontierV1120Report, error) {
	if led == nil {
		led = ledger.NewEngine()
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v1120-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 5_000_000 // $50,000.00 baseline unit scale
	}
	gridN := req.FVMGridN
	if gridN <= 0 {
		gridN = 32
	}
	if gridN < 16 {
		gridN = 16
	} else if gridN > 64 {
		gridN = 64
	}
	sdpDir := strings.ToUpper(strings.TrimSpace(req.SDPDirection))
	if sdpDir == "" {
		sdpDir = "NT"
	}
	if sdpDir != "NT" && sdpDir != "HKM" && sdpDir != "AHO" {
		return FrontierV1120Report{}, fmt.Errorf("unsupported sdp_direction %q (want NT, HKM, or AHO)", req.SDPDirection)
	}

	// =========================================================================
	// 1. Freudenthal Suspension, K(G,n) Representability & Cup-Product Ring (gentzen v0.10.0)
	// =========================================================================
	freudSuite, err := gentzen.VerifyFreudenthalAndCupRingSuite()
	if err != nil {
		return FrontierV1120Report{}, err
	}
	freudPi4S3, err := gentzen.FreudenthalSuspensionEquiv(gentzen.FreudenthalSpec{
		SphereDimN:   3,
		QueryDegreeK: 4,
		SampleDegree: 3,
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}
	freudStableS3, err := gentzen.FreudenthalSuspensionEquiv(gentzen.FreudenthalSpec{
		SphereDimN:   3,
		QueryDegreeK: 3,
		SampleDegree: 3,
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}

	gentzenOK := freudSuite.AllChecksPassed &&
		freudSuite.PinSnIsomorphicZVerified &&
		freudSuite.Pi3S2InfiniteOrderEtaVerified &&
		freudSuite.Pi4S3ZMod2SigmaEtaVerified &&
		freudPi4S3.DomainHomotopyGroup.Label == "Z/2Z" &&
		freudPi4S3.DomainHomotopyGroup.ElementOrder == 2 &&
		freudPi4S3.IsSurjectionAtBoundary &&
		freudStableS3.IsIsomorphismInStableRange &&
		freudStableS3.DegreePreservationVerified &&
		freudStableS3.DegreeSampleBeforeSusp == 3 &&
		freudStableS3.DegreeSampleAfterSusp == 3 &&
		freudSuite.EMDeloopingAndBijectionVerified &&
		freudSuite.EMRP2H2ZCardinality == 2 &&
		reflect.DeepEqual(freudSuite.CP2Betti, []int{1, 0, 1, 0, 1}) &&
		reflect.DeepEqual(freudSuite.WedgeS2S4Betti, []int{1, 0, 1, 0, 1}) &&
		freudSuite.CP2CupSquareCoeff == 1 &&
		freudSuite.WedgeS2S4CupSquareCoeff == 0 &&
		freudSuite.CP2VsWedgeS2S4SeparatedByCupRing &&
		freudSuite.TorusExteriorAlgebraVerified

	// =========================================================================
	// 2. Knuth-Bendix Non-Abelian Group & Unfailing Abelian Completion (knuthbendix v0.2.0)
	// =========================================================================
	kbGroup, err := knuthbendix.CompleteEquationalTheory(knuthbendix.EquationalTheorySpec{
		Name:       "Classical Non-Abelian Group (3 axioms -> 10 canonical rules)",
		Ordering:   "kbo",
		Precedence: []string{"i", "mul", "e"},
		Variables:  []string{"x", "y", "z"},
		Equations: []knuthbendix.Equation{
			{LHS: "mul(e, x)", RHS: "x"},
			{LHS: "mul(i(x), x)", RHS: "e"},
			{LHS: "mul(mul(x, y), z)", RHS: "mul(x, mul(y, z))"},
		},
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}
	decAntiHom, err := knuthbendix.DecideWordProblem(kbGroup, "i(mul(x, y))", "mul(i(y), i(x))")
	if err != nil {
		return FrontierV1120Report{}, err
	}
	decRightInv, err := knuthbendix.DecideWordProblem(kbGroup, "mul(x, i(x))", "e")
	if err != nil {
		return FrontierV1120Report{}, err
	}
	decNonAbelian, err := knuthbendix.DecideWordProblem(kbGroup, "mul(x, y)", "mul(y, x)")
	if err != nil {
		return FrontierV1120Report{}, err
	}

	kbAbelian, err := knuthbendix.CompleteEquationalTheory(knuthbendix.EquationalTheorySpec{
		Name:       "Abelian Multilateral Netting Commutative Monoid",
		Ordering:   "lpo",
		Precedence: []string{"add", "0"},
		Variables:  []string{"x", "y", "z"},
		Equations: []knuthbendix.Equation{
			{LHS: "add(0, x)", RHS: "x"},
			{LHS: "add(add(x, y), z)", RHS: "add(x, add(y, z))"},
			{LHS: "add(x, y)", RHS: "add(y, x)"},
		},
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}
	decAbelianWord, err := knuthbendix.DecideWordProblem(kbAbelian, "add(add(c, 0), add(b, a))", "add(add(a, c), b)")
	if err != nil {
		return FrontierV1120Report{}, err
	}

	kbGroupConv := kbGroup.Mode == "convergent_trs" &&
		len(kbGroup.Rules) == 10 &&
		kbGroup.TerminationVerified &&
		kbGroup.AxiomsJoinableVerified &&
		kbGroup.InterreducedVerified &&
		kbGroup.ConfluenceVerified
	kbOK := kbGroupConv &&
		decAntiHom.Equal &&
		decRightInv.Equal &&
		!decNonAbelian.Equal &&
		kbAbelian.Mode == "unfailing_ordered_trs" &&
		len(kbAbelian.OrderedEquations) > 0 &&
		kbAbelian.ConfluenceVerified &&
		decAbelianWord.Equal &&
		decAbelianWord.UsedUnfailing

	// =========================================================================
	// 3. Inductive Miner, Sound Petri Workflow Net & A* Conformance (processmine v0.2.0)
	// =========================================================================
	normSettlementLog := []processmine.Trace{
		makeWave9SettlementTrace("norm-1",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 45, 30, 120, 60}),
		makeWave9SettlementTrace("norm-2",
			[]string{"Submit", "SanctionsScreen", "VerifyKYC", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{35, 50, 25, 140, 55}),
		makeWave9SettlementTrace("norm-3",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "ManualReview", "LiquidityLock", "Settle"},
			[]int64{45, 40, 80, 130, 50}),
		makeWave9SettlementTrace("norm-4",
			[]string{"Submit", "SanctionsScreen", "VerifyKYC", "ManualReview", "RequestDocs", "ManualReview", "LiquidityLock", "Settle"},
			[]int64{40, 40, 90, 70, 85, 150, 65}),
		makeWave9SettlementTrace("norm-5",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "ManualReview", "RequestDocs", "ManualReview", "RequestDocs", "ManualReview", "LiquidityLock", "Settle"},
			[]int64{42, 38, 75, 65, 80, 70, 85, 135, 55}),
	}
	procTree, err := processmine.DiscoverProcessTreeInductive(normSettlementLog)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	wfNet, err := processmine.ProcessTreeToWorkflowNet(procTree)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	auditLog := append([]processmine.Trace{}, normSettlementLog...)
	auditLog = append(auditLog,
		makeWave9SettlementTrace("sla-breach-1",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 45, 30, 950, 60}),
		makeWave9SettlementTrace("sla-breach-2",
			[]string{"Submit", "SanctionsScreen", "VerifyKYC", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{35, 45, 30, 1200, 55}),
		makeWave9SettlementTrace("compliance-skip-sanctions",
			[]string{"Submit", "VerifyKYC", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 30, 130, 55}),
		makeWave9SettlementTrace("compliance-rogue-override",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "ForceOverride", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 40, 20, 25, 125, 50}),
	)
	confSuite, err := processmine.EvaluateConformanceSuite(processmine.ConformanceSuiteSpec{
		Net:    wfNet,
		Traces: auditLog,
		SLABudgetsMs: map[string]int64{
			"Submit":          100,
			"VerifyKYC":       150,
			"SanctionsScreen": 150,
			"AutoApprove":     150,
			"ManualReview":    200,
			"RequestDocs":     200,
			"LiquidityLock":   300,
			"Settle":          150,
		},
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}
	pmOK := confSuite.Soundness != nil &&
		confSuite.Soundness.IsSound &&
		confSuite.Soundness.DeadlockFree &&
		confSuite.Soundness.OneSafeBounded &&
		confSuite.CaseCount == 9 &&
		confSuite.ConformantCaseCount == 5 &&
		confSuite.DeviantCaseCount == 4 &&
		confSuite.Fitness > 0.90 &&
		confSuite.Fitness < 1.0 &&
		confSuite.Precision > 0.70 &&
		confSuite.PrimarySLABottleneck == "LiquidityLock"

	// =========================================================================
	// 4. Primal-Dual SDP, Nearest PSD Correlation Repair & Polynomial SOS (sdp v0.2.0)
	// =========================================================================
	sdpSol, err := sdp.SolveSDPPrimalDual(sdp.SDPProblem{
		Dimension: 4,
		C: [][]float64{
			{2.0, 0.5, -0.3, 0.1},
			{0.5, 3.0, 0.4, -0.2},
			{-0.3, 0.4, 2.5, 0.6},
			{0.1, -0.2, 0.6, 1.8},
		},
		A: [][][]float64{
			{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0, 0, 0, 1}},
			{{1, 0.5, 0, 0}, {0.5, 0, 0.5, 0}, {0, 0.5, 0, 0.5}, {0, 0, 0.5, -1}},
			{{0, 0, 1, 0}, {0, 2, 0, 0}, {1, 0, 0, 0}, {0, 0, 0, 1}},
		},
		B:         []float64{4.0, 0.8, 2.2},
		Direction: sdpDir,
		Tolerance: 1e-10,
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}

	// Stressed 4x4 FX/Rates/Credit/Equity correlation matrix with contradictory crisis correlations (lambda_min < -0.34)
	stressedCorr := [][]float64{
		{1.00, 0.92, 0.88, -0.15},
		{0.92, 1.00, -0.45, 0.80},
		{0.88, -0.45, 1.00, 0.78},
		{-0.15, 0.80, 0.78, 1.00},
	}
	corrRep, err := sdp.RepairCorrelationMatrixSDP(sdp.CorrelationRepairRequest{
		Matrix:        stressedCorr,
		MinEigenFloor: 0.02, // Strictly positive definite floor for downstream Markowitz QP!
		Direction:     sdpDir,
		Tolerance:     1e-10,
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}

	// Bivariate quartic collar margin polynomial p(x,y) = 1 - 2*x*y + x^2*y^2 + x^4 + y^4 = (1 - x*y)^2 + x^4 + y^4
	sosCert, err := sdp.CertifyPolynomialSOS(sdp.SOSPolynomialRequest{
		NumVars: 2,
		Terms: []sdp.PolynomialTerm{
			{ExponX: 0, ExponY: 0, Coeff: 1.0},
			{ExponX: 1, ExponY: 1, Coeff: -2.0},
			{ExponX: 2, ExponY: 2, Coeff: 1.0},
			{ExponX: 4, ExponY: 0, Coeff: 1.0},
			{ExponX: 0, ExponY: 4, Coeff: 1.0},
		},
		Direction: sdpDir,
		Tolerance: 1e-10,
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}

	sdpOK := sdpSol.Converged &&
		sdpSol.KKTVerified &&
		sdpSol.StrictlyPDVerified &&
		sdpSol.RelativeDualityGap < 1e-8 &&
		corrRep.ValidCorrelation &&
		corrRep.InputMinEigenvalue < -0.20 &&
		corrRep.OutputMinEigenvalue >= 0.02-1e-7 &&
		corrRep.MaxUnitDiagDefect < 1e-7 &&
		sosCert.Certified &&
		len(sosCert.SquareFactors) >= 3 &&
		sosCert.MaxCoeffDefect < 1e-7

	// =========================================================================
	// 5. Knight-Ruiz-Ucar l2 + Normalized-Gap Restarted PDHG (pdhg v0.2.0)
	// =========================================================================
	lpRPDHG := buildWave9MultiScaleCollateralLP()
	lpRPDHG.Config = pdhg.RestartedPDHGConfig{
		MaxIterations:    3000,
		Tolerance:        1e-10,
		DisableRestarts:  false,
		DisableRuiz:      false,
		AveragingMode:    "ergodic",
		RestartCheckFreq: 20,
	}
	resLPRest, err := pdhg.SolveLPRestartedPDHG(lpRPDHG)
	if err != nil {
		return FrontierV1120Report{}, err
	}

	lpBaseline := buildWave9MultiScaleCollateralLP()
	lpBaseline.Config = pdhg.RestartedPDHGConfig{
		MaxIterations:    3000,
		Tolerance:        1e-10,
		DisableRestarts:  true,
		DisableRuiz:      true,
		AveragingMode:    "ergodic",
		RestartCheckFreq: 20,
	}
	resLPBase, err := pdhg.SolveLPRestartedPDHG(lpBaseline)
	if err != nil {
		return FrontierV1120Report{}, err
	}

	lpSpeedup := resLPBase.KKTResidual / math.Max(1e-16, resLPRest.KKTResidual)

	// Markowitz Long-Only Box-Bounded Portfolio QP driven by SDP-Repaired PSD Correlation Matrix!
	vols := []float64{0.16, 0.11, 0.19, 0.24}
	cov4 := make([][]float64, 4)
	for i := 0; i < 4; i++ {
		cov4[i] = make([]float64, 4)
		for j := 0; j < 4; j++ {
			cov4[i][j] = vols[i] * vols[j] * corrRep.RepairedMatrix[i][j]
		}
	}
	qpRes, err := pdhg.SolveBoxQPRestartedPDHG(pdhg.BoxQPProblem{
		DenseQ:   cov4,
		C:        []float64{-0.055, -0.042, -0.068, -0.081},
		VarLower: []float64{0.0, 0.0, 0.0, 0.0},
		VarUpper: []float64{0.45, 0.45, 0.45, 0.45},
		DenseA:   [][]float64{{1.0, 1.0, 1.0, 1.0}},
		B:        []float64{1.0},
		Config: pdhg.RestartedPDHGConfig{
			MaxIterations:    1500,
			Tolerance:        1e-9,
			RestartCheckFreq: 20,
		},
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}
	var sumWeights float64
	for _, w := range qpRes.X {
		sumWeights += w
	}
	rpdhgOK := resLPRest.Restarts > 0 &&
		resLPRest.RuizEquilibrated &&
		resLPRest.KKTResidual < 1e-8 &&
		lpSpeedup > 1000.0 &&
		qpRes.Converged &&
		qpRes.KKTResidual < 1e-8 &&
		math.Abs(sumWeights-1.0) < 1e-7

	// =========================================================================
	// 6. 2D MUSCL-HLLC Cylindrical Blast & Audusse Shallow-Water (fvm v0.2.0)
	// =========================================================================
	eulerCfg, err := fvm.BuildCylindricalBlastEuler2D(gridN, gridN, 0.12)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	eulerRes, err := fvm.Solve2DEulerMUSCLHLLC(eulerCfg)
	if err != nil {
		return FrontierV1120Report{}, err
	}

	lakeCfg, err := fvm.BuildCircularDamBreakSWE2D(16, 16, 0.0, 0.05)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	lakeCfg.LengthX = 8.0
	lakeCfg.LengthY = 8.0
	lakeRes, err := fvm.Solve2DShallowWaterHLLC(lakeCfg)
	if err != nil {
		return FrontierV1120Report{}, err
	}

	damCfg, err := fvm.BuildCircularDamBreakSWE2D(gridN, gridN, 0.45, 0.12)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	damRes, err := fvm.Solve2DShallowWaterHLLC(damCfg)
	if err != nil {
		return FrontierV1120Report{}, err
	}

	fvm2dOK := eulerRes.PositivityVerified &&
		eulerRes.ConservationVerified &&
		eulerRes.MassConservationDefect < 1e-12 &&
		eulerRes.EnergyConservationDefect < 1e-12 &&
		eulerRes.D4TransposeSymmetryDefect < 1e-12 &&
		lakeRes.MaxRHSResidualInitial < 1e-14 &&
		lakeRes.LakeAtRestCPropertyOK &&
		damRes.VolumeConservationDefect < 1e-12 &&
		len(eulerRes.DensityField) == gridN*gridN &&
		len(damRes.SurfaceEtaField) == gridN*gridN

	// =========================================================================
	// 7. Stochastic Benders (benders v0.2.0) & Basel III IRB/LEV30/LEX + sese.023 DvP Hold (ledger v0.13.0)
	// =========================================================================
	bendersRes, err := benders.SolveTwoStageStochasticBenders(
		buildWave9StochasticLiquidityHubProblem(),
		benders.BendersConfig{
			CutMode:             benders.CutModeMulti,
			UseMagnantiWong:     true,
			GapTolerance:        1e-9,
			MaxIterations:       100,
			VerifyExtensiveForm: true,
		},
	)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	bendersOK := bendersRes.FeasibilityCutsGenerated > 0 &&
		bendersRes.OptimalityCutsGenerated > 0 &&
		bendersRes.OptimalityGap < 1e-8 &&
		bendersRes.MonotoneLowerBoundsVerified &&
		bendersRes.AllCutsValidAtOptimumVerified &&
		bendersRes.ExtensiveFormVerified

	scaleFactor := max(int64(1), notional/1_000_000)

	irbRep, err := ledger.ComputeBaselIRBCreditRWA(ledger.IRBPortfolioInput{
		PortfolioID:             "EQ-LAB-WAVE9-IRB-" + runID,
		ReportingCurrency:       ccy,
		EligibleProvisionsMinor: 180_000 * scaleFactor,
		Exposures: []ledger.IRBExposureInput{
			{
				ExposureID:    "CORP-FIRB-1",
				ObligorID:     "OBL-CORP-ALPHA",
				ExposureClass: ledger.IRBClassCorporate,
				Approach:      ledger.IRBApproachFIRB,
				EADMinor:      12_000_000 * scaleFactor,
				PD:            0.0085,
				MaturityYears: 3.0,
			},
			{
				ExposureID:          "SME-AIRB-2",
				ObligorID:           "OBL-SME-BETA",
				ExposureClass:       ledger.IRBClassCorporateSME,
				Approach:            ledger.IRBApproachAIRB,
				EADMinor:            6_000_000 * scaleFactor,
				PD:                  0.0140,
				LGD:                 0.32,
				MaturityYears:       2.5,
				AnnualSalesMillions: 18.0,
			},
			{
				ExposureID:         "BANK-GSIB-3",
				ObligorID:          "OBL-BANK-GAMMA",
				ExposureClass:      ledger.IRBClassBank,
				Approach:           ledger.IRBApproachFIRB,
				EADMinor:           8_000_000 * scaleFactor,
				PD:                 0.0035,
				MaturityYears:      2.0,
				IsLargeRegulatedFI: true,
			},
			{
				ExposureID:    "RRE-AIRB-4",
				ObligorID:     "POOL-RRE-PRIME",
				ExposureClass: ledger.IRBClassResidentialMortgage,
				Approach:      ledger.IRBApproachAIRB,
				EADMinor:      9_000_000 * scaleFactor,
				PD:            0.0045,
				LGD:           0.18,
			},
		},
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}

	tier1Minor := 20_000_000 * scaleFactor
	levLexRep, err := ledger.ComputeBaselLeverageAndLargeExposures(
		ledger.LeverageRatioInput{
			ReportingCurrency:              ccy,
			Tier1CapitalMinor:              tier1Minor,
			IsGSIB:                         true,
			GSIBBucket:                     2, // +75 bps -> 375 bps required leverage ratio
			OnBalanceSheetGrossAssetsMinor: 320_000_000 * scaleFactor,
			DerivativeExposureMinor:        45_000_000 * scaleFactor,
			SFTGrossAssetsMinor:            35_000_000 * scaleFactor,
			OBSCommitments40PctMinor:       50_000_000 * scaleFactor, // +20M post-CCF -> 420M TEM -> ~476 bps > 375 bps!
		},
		[]ledger.LargeExposureCounterparty{
			{
				CounterpartyID:      "CPTY-ALPHA-PARENT",
				Name:                "Alpha Clearing Corp",
				OnBalanceSheetMinor: 2_600_000 * scaleFactor,
				CRMProtections: []ledger.LEXCreditRiskMitigation{
					{
						ProtectionID:           "GUAR-GSIB-PEER",
						Kind:                   "GUARANTEE",
						ProtectedAmountMinor:   600_000 * scaleFactor,
						ProtectionProviderID:   "CPTY-GSIB-PEER",
						ProtectionProviderName: "Peer G-SIB Guarantor",
						ProviderIsGSIB:         true,
					},
				},
			},
			{
				CounterpartyID:      "CPTY-ALPHA-SUB",
				ControlParentID:     "CPTY-ALPHA-PARENT",
				ControlVotingBps:    6_500, // >50% control union
				OnBalanceSheetMinor: 1_200_000 * scaleFactor,
			},
			{
				CounterpartyID:      "CPTY-ALPHA-SUPPLIER",
				OnBalanceSheetMinor: 900_000 * scaleFactor,
			},
			{
				CounterpartyID:      "CPTY-GSIB-PEER",
				Name:                "Peer G-SIB Guarantor",
				IsGSIB:              true,
				OnBalanceSheetMinor: 1_800_000 * scaleFactor, // +600k substituted = 2.4M <= 3.0M (15% of 20M Tier 1)
			},
		},
		[]ledger.EconomicInterdependenceLink{
			{
				FromCounterpartyID: "CPTY-ALPHA-SUB",
				ToCounterpartyID:   "CPTY-ALPHA-SUPPLIER",
				DependencyTier1Bps: 550, // >= 500 bps (5% Tier 1) economic interdependence union
				LinkType:           "FUNDING",
			},
		},
	)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	levLexOK := levLexRep.MinimumLeverageCompliant &&
		levLexRep.LeverageBufferCompliant &&
		levLexRep.AllLargeExposuresCompliant &&
		levLexRep.LimitBreachCount == 0 &&
		levLexRep.TotalCRMSubstitutedMinor == 600_000*scaleFactor

	// Exact int64 minor-unit Wave IX capital hold: 100% integer arithmetic, ZERO float64 rounding!
	totalHoldMinor := irbRep.TotalPillar1CapitalMinor + irbRep.CET1ShortfallDeductionMinor
	if totalHoldMinor <= 0 {
		return FrontierV1120Report{}, errors.New("expected strictly positive Wave-9 IRB Pillar-1 + CET1 shortfall hold")
	}

	acctMode := strings.TrimSpace(mode)
	if acctMode == "" {
		acctMode = "standalone"
	}
	dvpAmountMinor := 900_000 * scaleFactor
	const dvpUnits int64 = 4_000
	seedCashMinor := max(int64(35_000_000), totalHoldMinor+dvpAmountMinor+15_000_000)

	cashAcct := fmt.Sprintf("lab:%s:v1120:%s:cash", acctMode, runID)
	holdAcct := fmt.Sprintf("lab:%s:v1120:%s:hold", acctMode, runID)
	sellerCashAcct := fmt.Sprintf("lab:%s:v1120:%s:dvp-seller-cash", acctMode, runID)
	equityAcct := fmt.Sprintf("lab:%s:v1120:%s:equity", acctMode, runID)
	sellerSecAcct := fmt.Sprintf("lab:%s:v1120:%s:dvp-seller-sec", acctMode, runID)
	buyerSecAcct := fmt.Sprintf("lab:%s:v1120:%s:dvp-buyer-sec", acctMode, runID)
	secEquityAcct := fmt.Sprintf("lab:%s:v1120:%s:dvp-sec-equity", acctMode, runID)

	for _, sp := range []ledger.AccountSpec{
		{ID: cashAcct, Name: "Wave IX Operating Nostro Cash", Type: ledger.AccountAsset, Currency: ccy},
		{ID: holdAcct, Name: "Wave IX Segregated Basel III IRB Capital Hold", Type: ledger.AccountAsset, Currency: ccy},
		{ID: sellerCashAcct, Name: "Wave IX Counterparty DvP Seller Cash", Type: ledger.AccountAsset, Currency: ccy},
		{ID: equityAcct, Name: "Wave IX Desk Treasury Reserve Equity", Type: ledger.AccountEquity, Currency: ccy},
		{ID: sellerSecAcct, Name: "Wave IX Seller Safekeeping Units", Type: ledger.AccountAsset, Currency: "JPY"},
		{ID: buyerSecAcct, Name: "Wave IX Desk Buyer Safekeeping Units", Type: ledger.AccountAsset, Currency: "JPY"},
		{ID: secEquityAcct, Name: "Wave IX CSD Custody Unit Reserve", Type: ledger.AccountEquity, Currency: "JPY"},
	} {
		if rErr := led.RegisterAccount(sp); rErr != nil && !errors.Is(rErr, ledger.ErrDuplicateAccount) {
			return FrontierV1120Report{}, rErr
		}
	}

	baseTime := time.Date(2026, time.November, 17, 9, 0, 0, 0, time.UTC)

	// 1. Seed operating Nostro cash & CSD seller securities inventory (idempotent)
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v1120-seed-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v1120-seed-" + acctMode + "-" + runID,
		Description:    "v1120-nostro-treasury-seed",
		Timestamp:      baseTime,
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: seedCashMinor, Currency: ccy},
			{AccountID: equityAcct, Type: ledger.EntryCredit, AmountCents: seedCashMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV1120Report{}, err
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v1120-sec-seed-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v1120-sec-seed-" + acctMode + "-" + runID,
		Description:    "v1120-csd-safekeeping-unit-seed",
		Timestamp:      baseTime.Add(5 * time.Minute),
		Postings: []ledger.Posting{
			{AccountID: sellerSecAcct, Type: ledger.EntryDebit, AmountCents: 10_000, Currency: "JPY"},
			{AccountID: secEquityAcct, Type: ledger.EntryCredit, AmountCents: 10_000, Currency: "JPY"},
		},
	}); err != nil {
		return FrontierV1120Report{}, err
	}

	// 2. Execute Atomic ISO 20022 sese.023.001.11 -> sese.025.001.11 Delivery-versus-Payment (DvP) settlement
	//    on a dedicated DvP sub-settlement cash pocket, while keeping cashAcct dedicated to exact seed - hold == postCash!
	dvpBuyerCashAcct := fmt.Sprintf("lab:%s:v1120:%s:dvp-buyer-cash", acctMode, runID)
	if rErr := led.RegisterAccount(ledger.AccountSpec{
		ID:       dvpBuyerCashAcct,
		Name:     "Wave IX Dedicated DvP Buyer Cash Pocket",
		Type:     ledger.AccountAsset,
		Currency: ccy,
	}); rErr != nil && !errors.Is(rErr, ledger.ErrDuplicateAccount) {
		return FrontierV1120Report{}, rErr
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v1120-dvp-fund-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v1120-dvp-fund-" + acctMode + "-" + runID,
		Description:    "v1120-dvp-buyer-prefund",
		Timestamp:      baseTime.Add(10 * time.Minute),
		Postings: []ledger.Posting{
			{AccountID: dvpBuyerCashAcct, Type: ledger.EntryDebit, AmountCents: dvpAmountMinor, Currency: ccy},
			{AccountID: equityAcct, Type: ledger.EntryCredit, AmountCents: dvpAmountMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV1120Report{}, err
	}

	// Mode-independent sese.023 XML document so sese.025 confirmation SHA-256 is bit-identical across standalone & MVC!
	sese023Doc := ledger.Sese023Document{
		TransactionID:                "SESE023-V1120-" + runID,
		CommonTradeID:                "TRD-WAVE9-" + runID,
		UETR:                         ledger.DeterministicUETR("rawgo:v1120:sese023:" + runID),
		SecuritiesMovementType:       "DELI",
		PaymentType:                  "APMT",
		SecuritiesTxTypeCode:         "TRAD",
		TradeDate:                    "2026-11-16",
		SettlementDate:               "2026-11-17",
		ISIN:                         "US0378331005",
		SecurityDescription:          "APPLE INC SENIOR COLLATERAL NOTE",
		QuantityType:                 "UNIT",
		QuantityUnits:                dvpUnits,
		AccountOwnerBIC:              "CHASUS33XXX",
		SafekeepingAccountID:         "SAFE-SELLER-001",
		CashAccountIBAN:              "DE89370400440532013000",
		DepositoryBIC:                "DTCYUS33XXX",
		DeliveringAgentBIC:           "CHASUS33XXX",
		DeliveringSafekeepingAccount: "SAFE-SELLER-001",
		ReceivingAgentBIC:            "CITIUS33XXX",
		ReceivingSafekeepingAccount:  "SAFE-BUYER-002",
		SettlementCurrency:           ccy,
		SettlementAmountMinor:        dvpAmountMinor,
		CreditDebitInd:               "CRDT",
	}
	dvpSettlementID := "DVP-V1120-" + acctMode + "-" + runID
	dvpRes, err := ledger.SettleSecuritiesDvPSese023(led, ledger.SecuritiesDvPSettlementRequest{
		SettlementID:              dvpSettlementID,
		MarketInfrastructureTxID:  "CSD-V1120-" + runID,
		BuyerCashAccountID:        dvpBuyerCashAcct,
		SellerCashAccountID:       sellerCashAcct,
		SellerSecuritiesAccountID: sellerSecAcct,
		BuyerSecuritiesAccountID:  buyerSecAcct,
		SecuritiesUnitCurrency:    "JPY",
		Instruction:               &sese023Doc,
		SettledAt:                 baseTime.Add(6 * time.Hour),
	})
	if err != nil {
		return FrontierV1120Report{}, err
	}
	// Canonicalize sese.025 confirmation with mode-independent AccountServicerTxID for bit-exact standalone <-> MVC hash parity
	canonicalConf := *dvpRes.Confirmation
	canonicalConf.AccountServicerTxID = "DVP-V1120-" + runID
	canonicalConfXML, err := ledger.EncodeISO20022Sese025(canonicalConf)
	if err != nil {
		return FrontierV1120Report{}, err
	}
	sese025Hash := sha256.Sum256(canonicalConfXML)
	dvpOK := dvpRes.AtomicDvPPrincipalSafeOK &&
		dvpRes.CashTrialBalanceOK &&
		led.Balance(dvpBuyerCashAcct) == 0 &&
		led.Balance(sellerCashAcct) == dvpAmountMinor &&
		led.Balance(buyerSecAcct) == dvpUnits &&
		led.Balance(sellerSecAcct) == 10_000-dvpUnits

	// 3. Post Wave IX Basel III IRB Capital + CET1 Shortfall Hold onto cashAcct -> holdAcct
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v1120-hold-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v1120-hold-" + acctMode + "-" + runID,
		ExternalRef:    ledger.DeterministicUETR("rawgo:v1120:irb-hold:" + runID),
		Description:    "v1120-basel3-irb-credit-capital-hold",
		Timestamp:      baseTime.Add(7 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: holdAcct, Type: ledger.EntryDebit, AmountCents: totalHoldMinor, Currency: ccy},
			{AccountID: cashAcct, Type: ledger.EntryCredit, AmountCents: totalHoldMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV1120Report{}, err
	}

	postCash := led.Balance(cashAcct)
	postHold := led.Balance(holdAcct)
	tbPost, tbErr := led.TrialBalance(ccy)
	conserved := tbErr == nil && tbPost != nil && tbPost.Balanced &&
		(seedCashMinor-totalHoldMinor == postCash) &&
		(postCash+postHold == seedCashMinor) &&
		(postHold == totalHoldMinor)

	allOK := gentzenOK &&
		kbOK &&
		pmOK &&
		sdpOK &&
		rpdhgOK &&
		fvm2dOK &&
		bendersOK &&
		irbRep.TotalCreditRWAMinor > 0 &&
		levLexOK &&
		dvpOK &&
		conserved

	holdStr := strconv.FormatInt(totalHoldMinor, 10)
	seedStr := strconv.FormatInt(seedCashMinor, 10)
	postCashStr := strconv.FormatInt(postCash, 10)

	return FrontierV1120Report{
		Mode:                          mode,
		RunID:                         runID,
		Currency:                      ccy,
		FreudenthalMaxSphereDim:       freudSuite.StableSphereMaxDim,
		PinSnIsomorphicZOK:            freudSuite.PinSnIsomorphicZVerified,
		Pi4S3ZMod2Label:               freudPi4S3.DomainHomotopyGroup.Label,
		Pi4S3ElementOrder:             freudPi4S3.DomainHomotopyGroup.ElementOrder,
		FreudenthalDegreeSample:       freudStableS3.DegreeSampleAfterSusp,
		FreudenthalDegreePreservedOK:  freudStableS3.DegreePreservationVerified,
		EMDeloopingAndBijectionOK:     freudSuite.EMDeloopingAndBijectionVerified,
		EMRP2H2ZCardinality:           freudSuite.EMRP2H2ZCardinality,
		CP2Betti:                      freudSuite.CP2Betti,
		WedgeS2S4Betti:                freudSuite.WedgeS2S4Betti,
		CP2CupSquareCoeff:             freudSuite.CP2CupSquareCoeff,
		WedgeS2S4CupSquareCoeff:       freudSuite.WedgeS2S4CupSquareCoeff,
		CP2VsWedgeS2S4SeparatedOK:     freudSuite.CP2VsWedgeS2S4SeparatedByCupRing,
		TorusExteriorAlgebraOK:        freudSuite.TorusExteriorAlgebraVerified,
		FreudenthalCupRingSuiteOK:     gentzenOK,
		KBGroupRuleCount:              len(kbGroup.Rules),
		KBGroupConvergentOK:           kbGroupConv,
		KBInvProductAntiHomOK:         decAntiHom.Equal,
		KBInvProductNormalForm:        decAntiHom.LHSNormal,
		KBRightInverseDerivedOK:       decRightInv.Equal,
		KBGroupNonAbelianPreservedOK:  !decNonAbelian.Equal,
		KBAbelianUnfailingMode:        kbAbelian.Mode,
		KBAbelianOrderedEqCount:       len(kbAbelian.OrderedEquations),
		KBAbelianWordDecidedOK:        decAbelianWord.Equal && decAbelianWord.UsedUnfailing,
		KnuthBendixCertifiedOK:        kbOK,
		ProcessTreeExpr:               procTree.String(),
		WorkflowNetPlaceCount:         len(wfNet.Places),
		WorkflowNetTransitionCount:    len(wfNet.Transitions),
		WorkflowNetSoundOK:            confSuite.Soundness.IsSound,
		ConformanceCaseCount:          confSuite.CaseCount,
		ConformanceConformantCases:    confSuite.ConformantCaseCount,
		ConformanceDeviantCases:       confSuite.DeviantCaseCount,
		ConformanceFitness:            confSuite.Fitness,
		ConformancePrecision:          confSuite.Precision,
		PrimarySLABottleneck:          confSuite.PrimarySLABottleneck,
		ProcessMiningCertifiedOK:      pmOK,
		SDPDirection:                  sdpDir,
		SDPPrimalDualIterations:       sdpSol.Iterations,
		SDPPrimalDualRelGap:           sdpSol.RelativeDualityGap,
		SDPPrimalDualKKTOK:            sdpSol.KKTVerified && sdpSol.StrictlyPDVerified,
		CorrInputMinEigenvalue:        corrRep.InputMinEigenvalue,
		CorrOutputMinEigenvalue:       corrRep.OutputMinEigenvalue,
		CorrFrobeniusDistance:         corrRep.FrobeniusDistance,
		CorrMaxUnitDiagDefect:         corrRep.MaxUnitDiagDefect,
		CorrRepairedMatrix:            corrRep.RepairedMatrix,
		CorrValidOK:                   corrRep.ValidCorrelation,
		SOSGramBasisSize:              len(sosCert.Basis),
		SOSSquareFactorCount:          len(sosCert.SquareFactors),
		SOSMinGramEigenvalue:          sosCert.MinGramEigenvalue,
		SOSMaxCoeffDefect:             sosCert.MaxCoeffDefect,
		SOSCertifiedOK:                sosCert.Certified,
		SDPCertifiedOK:                sdpOK,
		RPDHGLPIterations:             resLPRest.Iterations,
		RPDHGLPRestarts:               resLPRest.Restarts,
		RPDHGLPKKTResidual:            resLPRest.KKTResidual,
		BaselineLPKKTResidual:         resLPBase.KKTResidual,
		RPDHGLPKKTSpeedup:             lpSpeedup,
		RPDHGLPKKTHistory:             resLPRest.KKTHistory,
		BaselineLPKKTHistory:          resLPBase.KKTHistory,
		RPDHGBoxQPIterations:          qpRes.Iterations,
		RPDHGBoxQPRestarts:            qpRes.Restarts,
		RPDHGBoxQPKKTResidual:         qpRes.KKTResidual,
		RPDHGMarkowitzWeights:         qpRes.X,
		RPDHGCertifiedOK:              rpdhgOK,
		FVMGridN:                      gridN,
		Euler2DSteps:                  eulerRes.Steps,
		Euler2DMassDefect:             eulerRes.MassConservationDefect,
		Euler2DEnergyDefect:           eulerRes.EnergyConservationDefect,
		Euler2DD4SymmetryDefect:       eulerRes.D4TransposeSymmetryDefect,
		Euler2DPositivityOK:           eulerRes.PositivityVerified,
		Euler2DDensityField:           eulerRes.DensityField,
		SWELakeAtRestResidual:         lakeRes.MaxRHSResidualInitial,
		SWELakeAtRestCPropertyOK:      lakeRes.LakeAtRestCPropertyOK,
		SWEDamBreakSteps:              damRes.Steps,
		SWEDamBreakVolumeDefect:       damRes.VolumeConservationDefect,
		SWE2DSurfaceEtaField:          damRes.SurfaceEtaField,
		FVM2DCertifiedOK:              fvm2dOK,
		BendersIterations:             bendersRes.Iterations,
		BendersFeasibilityCuts:        bendersRes.FeasibilityCutsGenerated,
		BendersOptimalityCuts:         bendersRes.OptimalityCutsGenerated,
		BendersOptimalityGap:          bendersRes.OptimalityGap,
		BendersOptimalObjective:       bendersRes.FinalUpperBound,
		BendersExtensiveVerifiedOK:    bendersRes.ExtensiveFormVerified,
		IRBCreditRWAMinor:             irbRep.TotalCreditRWAMinor,
		IRBPillar1CapitalMinor:        irbRep.TotalPillar1CapitalMinor,
		IRBCET1ShortfallMinor:         irbRep.CET1ShortfallDeductionMinor,
		IRBAuditHashHex:               irbRep.AuditHashHex,
		LEV30RatioBps:                 levLexRep.LeverageRatioBps,
		LEV30AndLEXCompliantOK:        levLexOK,
		DvPSettledISIN:                dvpRes.ISIN,
		DvPSettledUnits:               dvpRes.SettledQuantityUnits,
		DvPSettledAmountMinor:         dvpRes.SettledAmountMinor,
		DvPSese025XMLSHA256Hex:        hex.EncodeToString(sese025Hash[:]),
		DvPAtomicPrincipalSafeOK:      dvpOK,
		TotalV1120CapitalHoldMinor:    totalHoldMinor,
		TotalV1120CapitalHoldMinorStr: holdStr,
		RequiredMarginMinor:           totalHoldMinor,
		RequiredMarginMinorStr:        holdStr,
		SeedCashMinor:                 seedCashMinor,
		SeedCashMinorStr:              seedStr,
		PostHoldCashMinor:             postCash,
		PostHoldCashMinorStr:          postCashStr,
		LedgerConservationVerifiedOK:  conserved,
		AllTracksCertifiedOK:          allOK,
	}, nil
}
