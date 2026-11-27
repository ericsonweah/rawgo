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

	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/grobner"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/multigrid"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/weno"
)

// FrontierV180Request configures an end-to-end standalone <-> MVC parity evaluation across all
// RawGo v1.8.0 Frontier Wave VIII & Grand Unification IV primitives:
//   - gentzen v0.9.0   (Synthetic Hopf Fibration S^1 -> S^3 -> S^2, James Reduced Product J(A) & Serre Spectral Sequence)
//   - petri v0.2.0     (Karp-Miller omega-Coverability, Farkas P/T-Invariants & Commoner Siphon-Trap PvP Settlement Proof)
//   - multigrid v0.2.0 (Ruge-Stuben Algebraic Multigrid AMGCG on 10^4x High-Contrast Elliptic PDE & Full Multigrid FMG2D)
//   - weno v0.2.0      (5th-Order WENO-Z + Toro HLLC Compressible Euler Sod Shock Tube vs Exact Riemann Solver)
//   - grobner v0.2.0   (Faugere F4 Grobner Basis, Quotient Algebra Companion Matrices & Rabinowitsch Radical Membership over *big.Rat)
//   - policy v0.2.0    (Cedar ABAC Symbolic ROBDD Equivalence & Privilege-Escalation Witness Synthesis)
//   - bdd v0.2.0       (Minato Zero-Suppressed BDD MinimalHittingSets Fault-Tree Cut-Set Enumeration)
//   - cdcl v0.2.0      (Two-Watched-Literals VSIDS + Luby CDCL SAT Solver & Machine-Checked DRAT Proof Verification)
//   - ledger v0.12.0   (Basel III MAR50 SA-CVA + OPE25 SMA OpRisk Capital, ISO 20022 camt.053.001.10 Reconciliation & Exact int64 Hold)
type FrontierV180Request struct {
	RunID                  string  `json:"run_id"`
	Currency               string  `json:"currency"`
	PortfolioNotionalMinor int64   `json:"portfolio_notional_minor"`
	ConductivityContrast   float64 `json:"conductivity_contrast,omitempty"`
	SodNumCells            int     `json:"sod_num_cells,omitempty"`
	SodCFL                 float64 `json:"sod_cfl,omitempty"`
}

// FrontierV180Report captures 100% deterministic outputs across all Frontier Wave VIII & v1.8.0 tracks
// so standalone <-> MVC reflect.DeepEqual JSON parity holds bit-for-bit with zero mvc imports.
type FrontierV180Report struct {
	Mode     string `json:"mode"`
	RunID    string `json:"run_id"`
	Currency string `json:"currency"`

	// 1. Synthetic Hopf Fibration, James Splitting & Serre Spectral Sequence (gentzen v0.9.0)
	HopfInvariant              int            `json:"hopf_invariant"`
	HopfDegree2Invariant       int            `json:"hopf_degree2_invariant"`
	HopfMeridianTransportOK    bool           `json:"hopf_meridian_transport_ok"`
	HopfJoinS1S1Betti          []int          `json:"hopf_join_s1s1_betti"`
	JamesStage3SplittingOK     bool           `json:"james_stage3_splitting_ok"`
	JamesOmegaS2Betti          []int          `json:"james_omega_s2_betti"`
	HopfSerreD2Rank            int            `json:"hopf_serre_d2_rank"`
	HopfSerreStabilizedPage    int            `json:"hopf_serre_stabilized_page"`
	HopfSerreE2BidegreeRanks   map[string]int `json:"hopf_serre_e2_bidegree_ranks"`
	HopfSerreEInfBidegreeRanks map[string]int `json:"hopf_serre_einf_bidegree_ranks"`
	HopfSerreTotalBetti        []int          `json:"hopf_serre_total_betti"`
	TrivialSerreD2Rank         int            `json:"trivial_serre_d2_rank"`
	TrivialSerreTotalBetti     []int          `json:"trivial_serre_total_betti"`
	HopfJamesSpectralSuiteOK   bool           `json:"hopf_james_spectral_suite_ok"`

	// 2. Karp-Miller omega-Coverability, Farkas P-Invariants & Commoner Siphon-Trap Settlement Proof (petri v0.2.0)
	PvPSettlementLive         bool     `json:"pvp_settlement_live"`
	PvPKarpMillerNodes        int      `json:"pvp_karp_miller_nodes"`
	PvPKBound                 int      `json:"pvp_k_bound"`
	PvPMinimalPInvariants     int      `json:"pvp_minimal_p_invariants"`
	PvPMinimalTInvariants     int      `json:"pvp_minimal_t_invariants"`
	PvPMinimalSiphons         int      `json:"pvp_minimal_siphons"`
	PvPCommonerSiphonTrapOK   bool     `json:"pvp_commoner_siphon_trap_ok"`
	SplitLockViolatingSiphon  []string `json:"split_lock_violating_siphon"`
	SplitLockDeadlockTrace    []string `json:"split_lock_deadlock_trace"`
	SplitLockDeadlockCaughtOK bool     `json:"split_lock_deadlock_caught_ok"`
	VASSOmegaAcceleratedOK    bool     `json:"vass_omega_accelerated_ok"`

	// 3. Ruge-Stuben Algebraic Multigrid & Full Multigrid (multigrid v0.2.0)
	AMGGridN                     int       `json:"amg_grid_n"`
	AMGConductivityContrast      float64   `json:"amg_conductivity_contrast"`
	AMGLevels                    int       `json:"amg_levels"`
	AMGOperatorComplexity        float64   `json:"amg_operator_complexity"`
	AMGIterations                int       `json:"amg_iterations"`
	UnpreconditionedCGIterations int       `json:"unpreconditioned_cg_iterations"`
	AMGRelativeResidual          float64   `json:"amg_relative_residual"`
	AMGResidualHistory           []float64 `json:"amg_residual_history"`
	FMGFinestGridSize            int       `json:"fmg_finest_grid_size"`
	FMGDiscretizationL2Err       float64   `json:"fmg_discretization_l2_err"`
	FMGScaledH2Ratio             float64   `json:"fmg_scaled_h2_ratio"`
	MultigridCertifiedOK         bool      `json:"multigrid_certified_ok"`

	// 4. 5th-Order WENO-Z + Toro HLLC Compressible Euler Sod Shock Tube (weno v0.2.0)
	SodNumCells              int       `json:"sod_num_cells"`
	SodCFL                   float64   `json:"sod_cfl"`
	SodSteps                 int       `json:"sod_steps"`
	SodL1Rho                 float64   `json:"sod_l1_rho"`
	SodL1Pressure            float64   `json:"sod_l1_pressure"`
	SodL1Velocity            float64   `json:"sod_l1_velocity"`
	SodMaxConservationDefect float64   `json:"sod_max_conservation_defect"`
	SodPositivityPreservedOK bool      `json:"sod_positivity_preserved_ok"`
	GridX                    []float64 `json:"grid_x"`
	DensityWENOZ             []float64 `json:"density_wenoz"`
	DensityExact             []float64 `json:"density_exact"`
	PressureWENOZ            []float64 `json:"pressure_wenoz"`
	PressureExact            []float64 `json:"pressure_exact"`
	VelocityWENOZ            []float64 `json:"velocity_wenoz"`

	// 5. Faugere F4 Grobner Basis over Exact *big.Rat (grobner v0.2.0)
	GrobnerReducedBasisSize int    `json:"grobner_reduced_basis_size"`
	GrobnerF4Batches        int    `json:"grobner_f4_batches"`
	GrobnerPairsPrunedGM    int    `json:"grobner_pairs_pruned_gm"`
	GrobnerQuotientDim      int    `json:"grobner_quotient_dim"`
	GrobnerState1TraceRat   string `json:"grobner_state1_trace_rat"`
	GrobnerCommutingOK      bool   `json:"grobner_commuting_ok"`
	GrobnerRadicalMemberOK  bool   `json:"grobner_radical_member_ok"`
	GrobnerCollarRadicalExp int    `json:"grobner_collar_radical_exp"`
	GrobnerNoArbitrageOK    bool   `json:"grobner_no_arbitrage_ok"`

	// 6. Symbolic Cedar ROBDD Diff, ZDD Minimal Cut-Sets & 2WL CDCL+DRAT Proof (policy/bdd/cdcl v0.2.0)
	CedarRefactorEquivalentOK bool     `json:"cedar_refactor_equivalent_ok"`
	CedarEscalationDetectedOK bool     `json:"cedar_escalation_detected_ok"`
	CedarNewlyPermittedCount  uint64   `json:"cedar_newly_permitted_count"`
	CedarROBDDNodeCount       int      `json:"cedar_robdd_node_count"`
	ZDDMinimalCutSetCount     uint64   `json:"zdd_minimal_cut_set_count"`
	ZDDMinimalCutSets         [][]int  `json:"zdd_minimal_cut_sets"`
	CDCLConflicts             int      `json:"cdcl_conflicts"`
	CDCLPropagations          int      `json:"cdcl_propagations"`
	DRATProofSteps            int      `json:"drat_proof_steps"`
	DRATVerified              bool     `json:"drat_verified"`

	// 7. Basel III MAR50 SA-CVA + OPE25 SMA Capital & camt.053.001.10 Exact Minor-Unit Ledger Hold (ledger v0.12.0)
	SACVARiskClassCount          int    `json:"sacva_risk_class_count"`
	SACVADeltaCapitalMinor       int64  `json:"sacva_delta_capital_minor"`
	SACVAVegaCapitalMinor        int64  `json:"sacva_vega_capital_minor"`
	SACVATotalCapitalMinor       int64  `json:"sacva_total_capital_minor"`
	SACVARWAMinor                int64  `json:"sacva_rwa_minor"`
	SACVAAuditHashHex            string `json:"sacva_audit_hash_hex"`
	SMABucket                    int    `json:"sma_bucket"`
	SMABusinessIndicatorMinor    int64  `json:"sma_business_indicator_minor"`
	SMABICMinor                  int64  `json:"sma_bic_minor"`
	SMALossComponentMinor        int64  `json:"sma_loss_component_minor"`
	SMAEffectiveILMDecimal       string `json:"sma_effective_ilm_decimal"`
	SMAOpRiskCapitalMinor        int64  `json:"sma_op_risk_capital_minor"`
	SMAOpRiskRWAMinor            int64  `json:"sma_op_risk_rwa_minor"`
	SMAAuditHashHex              string `json:"sma_audit_hash_hex"`
	Camt053StatementID           string `json:"camt053_statement_id"`
	Camt053OpeningMinor          int64  `json:"camt053_opening_minor"`
	Camt053ClosingMinor          int64  `json:"camt053_closing_minor"`
	Camt053MatchedCount          int    `json:"camt053_matched_count"`
	Camt053XMLSHA256Hex          string `json:"camt053_xml_sha256_hex"`
	Camt053Reconciled            bool   `json:"camt053_reconciled"`
	TotalV180CapitalHoldMinor    int64  `json:"total_v180_capital_hold_minor"`
	TotalV180CapitalHoldMinorStr string `json:"total_v180_capital_hold_minor_str"`
	RequiredMarginMinor          int64  `json:"required_margin_minor"`
	RequiredMarginMinorStr       string `json:"required_margin_minor_str"`
	SeedCashMinor                int64  `json:"seed_cash_minor"`
	SeedCashMinorStr             string `json:"seed_cash_minor_str"`
	PostHoldCashMinor            int64  `json:"post_hold_cash_minor"`
	PostHoldCashMinorStr         string `json:"post_hold_cash_minor_str"`
	LedgerConservationVerifiedOK bool   `json:"ledger_conservation_verified_ok"`
	AllTracksCertifiedOK         bool   `json:"all_tracks_certified_ok"`
}

// buildPigeonholePHPClauses builds the unsatisfiable Pigeonhole Principle PHP(pigeons, holes) CNF
// over pigeons * holes variables (encoding impossible assignment of `pigeons` unhedged settlement legs
// into `holes` mutually exclusive collateral buckets).
func buildPigeonholePHPClauses(pigeons, holes int) (int, [][]int) {
	varIdx := func(i, j int) int { return i*holes + j + 1 }
	var clauses [][]int
	for i := 0; i < pigeons; i++ {
		atLeastOne := make([]int, holes)
		for j := 0; j < holes; j++ {
			atLeastOne[j] = varIdx(i, j)
		}
		clauses = append(clauses, atLeastOne)
	}
	for j := 0; j < holes; j++ {
		for i1 := 0; i1 < pigeons; i1++ {
			for i2 := i1 + 1; i2 < pigeons; i2++ {
				clauses = append(clauses, []int{-varIdx(i1, j), -varIdx(i2, j)})
			}
		}
	}
	return pigeons * holes, clauses
}

// ExecuteFrontierV180Suite delegates directly to RunFrontierV180Evaluation for uniform wave-runner ergonomics.
func ExecuteFrontierV180Suite(mode string, led *ledger.Engine, req FrontierV180Request) (FrontierV180Report, error) {
	return RunFrontierV180Evaluation(mode, led, req)
}

// RunFrontierV180Evaluation executes all Wave VIII + Grand Unification IV v1.8.0 standalone primitives,
// computes Basel III MAR50 SA-CVA + OPE25 SMA Operational Risk capital in exact integer minor units
// (zero float64 rounding), posts the capital hold onto ledger.Engine, and reconciles the EOD ISO 20022
// camt.053.001.10 statement with ZERO mvc imports.
func RunFrontierV180Evaluation(mode string, led *ledger.Engine, req FrontierV180Request) (FrontierV180Report, error) {
	if led == nil {
		led = ledger.NewEngine()
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v180-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 5_000_000 // $50,000.00 baseline unit scale
	}
	contrast := req.ConductivityContrast
	if contrast <= 0 {
		contrast = 1e4
	}
	if contrast < 10.0 {
		contrast = 10.0
	} else if contrast > 1e6 {
		contrast = 1e6
	}
	sodCells := req.SodNumCells
	if sodCells <= 0 {
		sodCells = 160
	}
	if sodCells < 80 {
		sodCells = 80
	} else if sodCells > 400 {
		sodCells = 400
	}
	sodCFL := req.SodCFL
	if sodCFL <= 0 {
		sodCFL = 0.45
	}
	if sodCFL < 0.15 {
		sodCFL = 0.15
	} else if sodCFL > 0.75 {
		sodCFL = 0.75
	}

	// =========================================================================
	// 1. Synthetic Hopf Fibration, James Splitting & Serre Spectral Sequence (gentzen v0.9.0)
	// =========================================================================
	hopfRep, err := gentzen.EvaluateHopfFibrationS3(gentzen.HopfFibrationSpec{
		BaseDegreeK:      1,
		InitialFiberWind: 1,
	})
	if err != nil {
		return FrontierV180Report{}, err
	}
	james3Rep, err := gentzen.VerifyJamesSuspensionSplitting(3)
	if err != nil {
		return FrontierV180Report{}, err
	}
	ssHopf, err := gentzen.ComputeSpectralSequence(gentzen.BuildHopfSerreSpectralModel())
	if err != nil {
		return FrontierV180Report{}, err
	}
	ssTriv, err := gentzen.ComputeSpectralSequence(gentzen.BuildTrivialProductS2xS1SpectralModel())
	if err != nil {
		return FrontierV180Report{}, err
	}
	hopfSuite, err := gentzen.VerifyHopfJamesSpectralSuite()
	if err != nil {
		return FrontierV180Report{}, err
	}

	hopfE2, okE2 := ssHopf.PageAt(2)
	trivE2, okTrivE2 := ssTriv.PageAt(2)
	if !okE2 || !okTrivE2 {
		return FrontierV180Report{}, errors.New("missing E_2 spectral sequence page")
	}
	hopfD2Rank := hopfE2.DiffRankAt(0, 1)
	trivD2Rank := trivE2.DiffRankAt(0, 1)
	james3OK := james3Rep.UnitCoherenceVerified &&
		james3Rep.AssociativityVerified &&
		james3Rep.CubicalOmegaSuspMapVerified &&
		james3Rep.AllFiltrationInclusionsOK &&
		james3Rep.AllSuspensionSplittingsOK &&
		james3Rep.PathLoopSpectralCrossVerified &&
		reflect.DeepEqual(james3Rep.OmegaS2BettiUpToMaxStage, []int{1, 1, 1, 1})
	hopfAllOK := hopfRep.HopfInvariant == 1 &&
		hopfRep.MeridianTransportVerified &&
		hopfRep.JoinEquivS3BettiVerified &&
		hopfRep.DistinguishesS3FromS2xS1 &&
		james3OK &&
		hopfD2Rank == 1 &&
		trivD2Rank == 0 &&
		ssHopf.StabilizedPage == 3 &&
		ssHopf.ConvergedVerified &&
		ssTriv.ConvergedVerified &&
		reflect.DeepEqual(ssHopf.TotalCohomologyBetti, []int{1, 0, 0, 1}) &&
		reflect.DeepEqual(ssTriv.TotalCohomologyBetti, []int{1, 1, 1, 1}) &&
		hopfSuite.AllChecksPassed

	// =========================================================================
	// 2. Karp-Miller omega-Coverability, Farkas P-Invariants & Commoner Siphon-Trap (petri v0.2.0)
	// =========================================================================
	atomicNet := petri.BuildAtomicPvPSettlementNet()
	kmAtomic, err := petri.BuildKarpMillerTree(atomicNet)
	if err != nil {
		return FrontierV180Report{}, err
	}
	pInvsAtomic, err := petri.ComputeMinimalPInvariants(atomicNet)
	if err != nil {
		return FrontierV180Report{}, err
	}
	stAtomic, err := petri.VerifyCommonerSiphonTrap(atomicNet)
	if err != nil {
		return FrontierV180Report{}, err
	}
	petriCert, err := petri.CertifyAtomicSettlementPetriNet()
	if err != nil {
		return FrontierV180Report{}, err
	}

	// Also exercise genuine unbounded VASS omega-acceleration on a Nostro quote stream buffer.
	vassNet := petri.NewNet("nostro-quote-stream-vass")
	vassNet.AddPlace("quote_feed_active", 1, 0, false)
	vassNet.AddPlace("unbounded_quote_queue", 0, 0, false)
	vassNet.AddTransition(
		"emit_fx_quote",
		map[string]int{"quote_feed_active": 1},
		map[string]int{"quote_feed_active": 1, "unbounded_quote_queue": 1},
		nil,
	)
	kmVASS, err := petri.BuildKarpMillerTree(vassNet)
	if err != nil {
		return FrontierV180Report{}, err
	}
	covVASS, err := petri.DecideCoverability(vassNet, petri.Marking{"unbounded_quote_queue": 4})
	if err != nil {
		return FrontierV180Report{}, err
	}
	vassOmegaOK := kmVASS.HasOmega && len(kmVASS.UnboundedPlaces) == 1 && covVASS.Coverable && covVASS.WitnessVerified

	var violatingSiphon []string
	if len(petriCert.BuggySiphonTrap.ViolatingSiphons) > 0 {
		violatingSiphon = append([]string(nil), petriCert.BuggySiphonTrap.ViolatingSiphons[0]...)
	}
	pvpLive := petriCert.AllCertificatesVerified &&
		!kmAtomic.HasOmega &&
		petriCert.AtomicBoundedness.IsBounded &&
		petriCert.AtomicBoundedness.KBound == 1 &&
		len(pInvsAtomic) > 0 &&
		stAtomic.CommonerPropertyHolds &&
		stAtomic.StructuralDeadlockFreeProven &&
		petriCert.AtomicVerification.DeadlockFree &&
		petriCert.AtomicVerification.QuasiLive &&
		vassOmegaOK

	// =========================================================================
	// 3. Ruge-Stuben Algebraic Multigrid & Full Multigrid (multigrid v0.2.0)
	// =========================================================================
	const amgN = 32
	kappaFn := func(x, y float64) float64 {
		if (x < 0.5 && y < 0.5) || (x >= 0.5 && y >= 0.5) || (y >= 0.2 && y <= 0.3) {
			return contrast
		}
		return 1.0
	}
	ellipticCSR := multigrid.BuildHighContrastElliptic2DCSR(amgN, amgN, kappaFn)
	amgRHS := make([]float64, amgN*amgN)
	hAMG := 1.0 / float64(amgN+1)
	for j := 0; j < amgN; j++ {
		y := float64(j+1) * hAMG
		for i := 0; i < amgN; i++ {
			x := float64(i+1) * hAMG
			amgRHS[j*amgN+i] = 1.0 + math.Sin(2.0*math.Pi*x)*math.Cos(3.0*math.Pi*y)
		}
	}
	amgHier, err := multigrid.BuildAMGHierarchy(ellipticCSR, multigrid.AMGConfig{
		Theta:         0.25,
		Cycle:         multigrid.CycleW,
		PreSmooth:     2,
		PostSmooth:    2,
		Tolerance:     1e-10,
		MaxIterations: 50,
	})
	if err != nil {
		return FrontierV180Report{}, err
	}
	amgRes, err := multigrid.SolveAMGCG(amgHier, amgRHS, nil)
	if err != nil {
		return FrontierV180Report{}, err
	}
	unprecCGRes, err := multigrid.SolveUnpreconditionedCG(ellipticCSR, amgRHS, 1e-10, 1000)
	if err != nil {
		return FrontierV180Report{}, err
	}
	fmgRes, err := multigrid.SolveFMG2D(multigrid.FMG2DRequest{
		Levels:           6,
		VCyclesPerLevel:  1,
		PreSmooth:        2,
		PostSmooth:       2,
		FMGInterpolation: "bicubic",
		HelmholtzKappa:   1.0,
		ModeX:            1,
		ModeY:            2,
	})
	if err != nil {
		return FrontierV180Report{}, err
	}
	mgOK := amgRes.Converged &&
		amgRes.Iterations <= 8 &&
		amgRes.RelativeResidual < 1e-10 &&
		amgRes.Iterations < unprecCGRes.Iterations &&
		fmgRes.FinestGridSize == 65 &&
		fmgRes.DiscretizationL2Error < 1e-3

	// =========================================================================
	// 4. 5th-Order WENO-Z + Toro HLLC Compressible Euler Sod Shock Tube (weno v0.2.0)
	// =========================================================================
	const sodGamma = 1.4
	const sodFinalT = 0.2
	sodRes, err := weno.SolveEuler1DWENOZ(weno.Euler1DConfig{
		NumCells:       sodCells,
		DomainMin:      0.0,
		DomainMax:      1.0,
		DiaphragmX:     0.5,
		Gamma:          sodGamma,
		CFL:            sodCFL,
		FinalTime:      sodFinalT,
		Boundary:       "outflow",
		Reconstruction: "characteristic",
	})
	if err != nil {
		return FrontierV180Report{}, err
	}
	exactSod, err := weno.ExactSodRiemannSolution(sodRes.CellCenters, sodFinalT)
	if err != nil {
		return FrontierV180Report{}, err
	}
	rhoExact := make([]float64, len(exactSod))
	presExact := make([]float64, len(exactSod))
	var sodL1Rho, sodL1Pres, sodL1Vel float64
	for i, ex := range exactSod {
		er := ex.Rho
		ep := ex.Pressure(sodGamma)
		ev := ex.Velocity()
		rhoExact[i] = er
		presExact[i] = ep
		sodL1Rho += math.Abs(sodRes.Density[i]-er) * sodRes.DX
		sodL1Pres += math.Abs(sodRes.Pressure[i]-ep) * sodRes.DX
		sodL1Vel += math.Abs(sodRes.Velocity[i]-ev) * sodRes.DX
	}
	sodOK := sodRes.PositivityPreserved &&
		sodL1Rho < 0.01 &&
		sodRes.MaxInteriorConservationDefect < 1e-11

	// =========================================================================
	// 5. Faugere F4 Grobner Basis over Exact *big.Rat (grobner v0.2.0)
	//    3-State Arrow-Debreu No-Arbitrage State-Price System over Q[psi1, psi2, psi3]:
	//      g1 = psi1 + psi2 + psi3 - 1
	//      g2 = 2*psi1 + psi2 - 5/4
	//      g3 = psi1^2 + psi2^2 + psi3^2 - 3/8
	//    Exact Arrow-Debreu state-price solutions: (1/2, 1/4, 1/4) and (5/12, 5/12, 1/6).
	// =========================================================================
	const gbVars = 3
	gbOrd := grobner.OrderGrevLex
	g1 := grobner.NewRatPoly(gbVars, gbOrd, []grobner.RatTerm{
		grobner.NewRatTerm(1, 1, 1, 0, 0),
		grobner.NewRatTerm(1, 1, 0, 1, 0),
		grobner.NewRatTerm(1, 1, 0, 0, 1),
		grobner.NewRatTerm(-1, 1, 0, 0, 0),
	})
	g2 := grobner.NewRatPoly(gbVars, gbOrd, []grobner.RatTerm{
		grobner.NewRatTerm(2, 1, 1, 0, 0),
		grobner.NewRatTerm(1, 1, 0, 1, 0),
		grobner.NewRatTerm(-5, 4, 0, 0, 0),
	})
	g3 := grobner.NewRatPoly(gbVars, gbOrd, []grobner.RatTerm{
		grobner.NewRatTerm(1, 1, 2, 0, 0),
		grobner.NewRatTerm(1, 1, 0, 2, 0),
		grobner.NewRatTerm(1, 1, 0, 0, 2),
		grobner.NewRatTerm(-3, 8, 0, 0, 0),
	})
	adGens := []grobner.RatPoly{g1, g2, g3}

	f4Res, err := grobner.ComputeGrobnerF4(grobner.F4Config{
		NumVars:    gbVars,
		Order:      gbOrd,
		Generators: adGens,
	})
	if err != nil {
		return FrontierV180Report{}, err
	}
	quotRep, err := grobner.AnalyzeQuotientAlgebra(adGens, gbVars, gbOrd)
	if err != nil {
		return FrontierV180Report{}, err
	}

	// Verify state-price minimal polynomial (12*psi1 - 5)*(2*psi1 - 1) = 24*psi1^2 - 22*psi1 + 5 in sqrt(I),
	// AND verify genuine exponent-2 radical membership on squared discount-bond collar <g1^2, g2, g3>!
	statePriceElim := grobner.NewRatPoly(gbVars, gbOrd, []grobner.RatTerm{
		grobner.NewRatTerm(24, 1, 2, 0, 0),
		grobner.NewRatTerm(-22, 1, 1, 0, 0),
		grobner.NewRatTerm(5, 1, 0, 0, 0),
	})
	radDirect, err := grobner.ProveRadicalIdealMembership(adGens, statePriceElim, gbVars, gbOrd)
	if err != nil {
		return FrontierV180Report{}, err
	}
	g1Squared := grobner.MulRatPoly(g1, g1, gbVars, gbOrd)
	radCollar, err := grobner.ProveRadicalIdealMembership([]grobner.RatPoly{g1Squared, g2, g3}, g1, gbVars, gbOrd)
	if err != nil {
		return FrontierV180Report{}, err
	}

	tracePsi1 := ""
	if len(quotRep.CompanionTraces) > 0 && quotRep.CompanionTraces[0] != nil {
		tracePsi1 = quotRep.CompanionTraces[0].RatString()
	}
	grobnerOK := !quotRep.IsUnitIdeal &&
		quotRep.IsZeroDimensional &&
		quotRep.VectorSpaceDimension == 2 &&
		quotRep.CommutingVerified &&
		tracePsi1 == "11/12" &&
		radDirect.InRadical &&
		radDirect.InIdealDirectly &&
		radCollar.InRadical &&
		!radCollar.InIdealDirectly &&
		radCollar.RadicalExponent == 2

	// =========================================================================
	// 6. Symbolic Cedar ROBDD Diff, ZDD Minimal Cut-Sets & 2WL CDCL+DRAT Proof
	// =========================================================================
	grpDealers := policy.NewCedarUID("Group", "quant-dealers")
	actSettle := policy.NewCedarUID("Action", "execute_pvp_swap")
	resVault := policy.NewCedarUID("Vault", "cls-usd-escrow")
	cedarEntities := []policy.CedarEntity{
		{UID: grpDealers},
		{UID: policy.NewCedarUID("User", "alice_dealer"), Parents: []policy.CedarEntityUID{grpDealers}, Attributes: map[string]any{"sanctioned": false}},
		{UID: policy.NewCedarUID("User", "restricted_trader"), Parents: []policy.CedarEntityUID{grpDealers}, Attributes: map[string]any{"sanctioned": true}},
		{UID: actSettle},
		{UID: resVault},
	}
	cedarV1 := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:          "permit-dealers-capped",
				Effect:      policy.CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actSettle,
				ResourceEq:  &resVault,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "notional_minor", Op: "<=", Value: 5_000_000},
				},
				Unless: []policy.CedarCondition{
					{Target: "principal", Attribute: "sanctioned", Op: "==", Value: true},
				},
			},
		},
	}
	cedarV1Refactored := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:          "permit-dealers-base",
				Effect:      policy.CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actSettle,
				ResourceEq:  &resVault,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "notional_minor", Op: "<=", Value: 5_000_000},
				},
			},
			{
				ID:          "forbid-sanctioned-override",
				Effect:      policy.CedarForbid,
				PrincipalIn: &grpDealers,
				When: []policy.CedarCondition{
					{Target: "principal", Attribute: "sanctioned", Op: "==", Value: true},
				},
			},
		},
	}
	cedarV2Loosened := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:          "permit-dealers-uncapped-10m",
				Effect:      policy.CedarPermit,
				PrincipalIn: &grpDealers,
				ActionEq:    &actSettle,
				ResourceEq:  &resVault,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "notional_minor", Op: "<=", Value: 10_000_000},
				},
				Unless: []policy.CedarCondition{
					{Target: "principal", Attribute: "sanctioned", Op: "==", Value: true},
				},
			},
		},
	}
	diffEq, err := policy.DiffCedarPoliciesSymbolic(cedarV1, cedarV1Refactored, cedarEntities)
	if err != nil {
		return FrontierV180Report{}, err
	}
	diffEsc, err := policy.DiffCedarPoliciesSymbolic(cedarV1, cedarV2Loosened, cedarEntities)
	if err != nil {
		return FrontierV180Report{}, err
	}
	cedarOK := diffEq.Equivalent &&
		diffEq.CrossVerified &&
		!diffEsc.Equivalent &&
		diffEsc.NewlyPermittedCount > 0 &&
		len(diffEsc.NewlyPermitted) > 0 &&
		diffEsc.CrossVerified

	// ZDD Minimal Cut-Sets over 6 settlement verification rails
	zddMgr := bdd.NewZDDManager()
	railPaths := zddMgr.FamilyFromSets([][]int{
		{0, 1},
		{0, 2, 3},
		{1, 3, 4},
		{2, 4, 5},
	})
	minCutZDD := zddMgr.MinimalHittingSets(railPaths)
	minCutCount := zddMgr.CountSets(minCutZDD)
	minCutSets := zddMgr.EnumerateSets(minCutZDD)
	zddOK := minCutCount > 0 && int(minCutCount) == len(minCutSets)

	// 2WL CDCL + Machine-Checked DRAT Proof on Pigeonhole PHP(4, 3) (12 vars, 22 clauses)
	phpVars, phpClauses := buildPigeonholePHPClauses(4, 3)
	cdclRes, err := cdcl.SolveCDCL2WL(phpVars, phpClauses)
	if err != nil {
		return FrontierV180Report{}, err
	}
	dratOK, err := cdcl.VerifyDRATProof(phpClauses, cdclRes.DRATProof)
	if err != nil {
		return FrontierV180Report{}, err
	}
	dratVerified := !cdclRes.Satisfiable && cdclRes.CertificateVerified && dratOK && len(cdclRes.DRATProof) > 0

	// =========================================================================
	// 7. Basel III MAR50 SA-CVA + OPE25 SMA Capital & camt.053.001.10 Exact Hold (ledger v0.12.0)
	// =========================================================================
	scaleFactor := max(int64(1), notional/1_000_000)

	sacvaRep, err := ledger.ComputeBaselSACVA(ledger.SACVAInput{
		PortfolioID:       "EQ-LAB-WAVE8-SACVA-" + runID,
		ReportingCurrency: ccy,
		Sensitivities: []ledger.SACVASensitivity{
			{SensitivityID: "IR-USD-5Y", RiskClass: ledger.SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 24_000_000 * scaleFactor},
			{SensitivityID: "IR-EUR-10Y", RiskClass: ledger.SACVARiskClassIR, BucketID: "EUR", RiskFactor: "EUR|10Y", Tenor: "10Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 16_000_000 * scaleFactor},
			{SensitivityID: "IR-USD-VEGA", RiskClass: ledger.SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD_VOL|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginVega, SensitivityMinor: 900_000 * scaleFactor},
			{SensitivityID: "FX-EURUSD-D", RiskClass: ledger.SACVARiskClassFX, BucketID: "EURUSD", RiskFactor: "EURUSD_SPOT", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 8_000_000 * scaleFactor},
			{SensitivityID: "CIG-FIN-A", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "FIN", CounterpartyID: "BANK_ALPHA", RiskFactor: "BANK_ALPHA|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 22_000_000 * scaleFactor},
			{SensitivityID: "CIG-TECH-B", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "TECH", CounterpartyID: "CORP_BETA", RiskFactor: "CORP_BETA|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 18_000_000 * scaleFactor},
			{SensitivityID: "CHY-CORP-C", RiskClass: ledger.SACVARiskClassCreditHY, BucketID: "CORP", CounterpartyID: "HY_GAMMA", RiskFactor: "HY_GAMMA|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 7_500_000 * scaleFactor},
			{SensitivityID: "EQ-SPX-V", RiskClass: ledger.SACVARiskClassEquity, BucketID: "LARGE_CAP", RiskFactor: "SPX_VOL", MarginType: ledger.SACVAMarginVega, SensitivityMinor: 650_000 * scaleFactor},
			{SensitivityID: "CMD-OIL-D", RiskClass: ledger.SACVARiskClassCommodity, BucketID: "OIL", RiskFactor: "BRENT", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 4_200_000 * scaleFactor},
		},
		Hedges: []ledger.SACVAHedgeInstrument{
			{HedgeID: "H-CDS-AFFIL", HedgeType: "SINGLE_NAME", ProxyRelation: "AFFILIATE", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "FIN", CounterpartyID: "BANK_ALPHA", RiskFactor: "BANK_ALPHA|5Y", Tenor: "5Y", SensitivityMinor: 14_000_000 * scaleFactor},
			{HedgeID: "H-CDX-IG", HedgeType: "INDEX", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "FIN", SensitivityMinor: 30_000_000 * scaleFactor},
		},
	})
	if err != nil {
		return FrontierV180Report{}, err
	}

	smaRep, err := ledger.ComputeBaselSMAOpRisk(ledger.SMAOpRiskInput{
		EntityID:                     "EQ-LAB-WAVE8-SMA-" + runID,
		ReportingCurrency:            ccy,
		InterestIncomeMinor:          9_000_000 * scaleFactor,
		InterestExpenseMinor:         3_000_000 * scaleFactor,
		InterestEarningAssetsMinor:   180_000_000 * scaleFactor, // 2.25% * IEA = 4,050,000 * scaleFactor (cap binds!)
		DividendIncomeMinor:          450_000 * scaleFactor,
		OtherOperatingIncomeMinor:    1_800_000 * scaleFactor,
		OtherOperatingExpenseMinor:   2_200_000 * scaleFactor,
		FeeIncomeMinor:               3_600_000 * scaleFactor,
		FeeExpenseMinor:              1_400_000 * scaleFactor,
		NetPnLTradingBookMinor:       2_100_000 * scaleFactor,
		NetPnLBankingBookMinor:       -900_000 * scaleFactor,
		AvgAnnualHistoricalLossMinor: 185_000 * scaleFactor,
		Tier1ThresholdMinorOverride:  8_000_000 * scaleFactor,
		Tier2ThresholdMinorOverride:  60_000_000 * scaleFactor,
	})
	if err != nil {
		return FrontierV180Report{}, err
	}

	// Exact int64 minor-unit capital hold: 100% integer/big.Int arithmetic, ZERO float64 rounding!
	totalHoldMinor := sacvaRep.TotalSACVACapitalMinor + smaRep.ORCMinor
	if totalHoldMinor <= 0 {
		return FrontierV180Report{}, errors.New("expected strictly positive Wave-8 SA-CVA + SMA capital hold")
	}

	seedCashMinor := max(int64(35_000_000), totalHoldMinor+12_500_000)
	acctMode := strings.TrimSpace(mode)
	if acctMode == "" {
		acctMode = "standalone"
	}
	cashAcct := fmt.Sprintf("lab:%s:v180:%s:cash", acctMode, runID)
	holdAcct := fmt.Sprintf("lab:%s:v180:%s:hold", acctMode, runID)
	equityAcct := fmt.Sprintf("lab:%s:v180:%s:equity", acctMode, runID)

	for _, sp := range []ledger.AccountSpec{
		{ID: cashAcct, Name: "Wave VIII Operating Nostro Cash", Type: ledger.AccountAsset, Currency: ccy},
		{ID: holdAcct, Name: "Wave VIII Segregated SA-CVA + SMA Capital Hold", Type: ledger.AccountAsset, Currency: ccy},
		{ID: equityAcct, Name: "Wave VIII Desk Treasury Reserve Equity", Type: ledger.AccountEquity, Currency: ccy},
	} {
		if rErr := led.RegisterAccount(sp); rErr != nil && !errors.Is(rErr, ledger.ErrDuplicateAccount) {
			return FrontierV180Report{}, rErr
		}
	}

	stmtFrom := time.Date(2026, time.November, 16, 0, 0, 0, 0, time.UTC)
	stmtTo := time.Date(2026, time.November, 16, 23, 59, 59, 0, time.UTC)
	stmtCreated := time.Date(2026, time.November, 17, 0, 5, 0, 0, time.UTC)
	uetrSeed := ledger.DeterministicUETR("rawgo:v180:camt053v10:seed:" + runID)
	uetrHold := ledger.DeterministicUETR("rawgo:v180:camt053v10:hold:" + runID)

	// 1. Intraday Nostro treasury funding credit (matched by UETR in camt.053.001.10)
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v180-seed-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v180-seed-" + acctMode + "-" + runID,
		ExternalRef:    uetrSeed,
		Description:    "v180-nostro-treasury-funding-seed",
		Timestamp:      stmtFrom.Add(2 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: seedCashMinor, Currency: ccy},
			{AccountID: equityAcct, Type: ledger.EntryCredit, AmountCents: seedCashMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV180Report{}, err
	}

	// 2. Intraday Wave-8 Basel III SA-CVA + SMA regulatory capital sweep (matched by UETR in camt.053.001.10)
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v180-hold-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v180-hold-" + acctMode + "-" + runID,
		ExternalRef:    uetrHold,
		Description:    "v180-sacva-sma-oprisk-capital-hold",
		Timestamp:      stmtFrom.Add(10 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: holdAcct, Type: ledger.EntryDebit, AmountCents: totalHoldMinor, Currency: ccy},
			{AccountID: cashAcct, Type: ledger.EntryCredit, AmountCents: totalHoldMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV180Report{}, err
	}

	postCash := led.Balance(cashAcct)
	postHold := led.Balance(holdAcct)
	conserved := (seedCashMinor-totalHoldMinor == postCash) &&
		(postCash+postHold == seedCashMinor) &&
		(postHold == totalHoldMinor)

	// 3. Build canonical ISO 20022 camt.053.001.10 BankToCustomerStatementV10 XML & reconcile against ledger.Engine
	camtStmt, err := ledger.BuildCamt053V10Statement(ledger.Camt053V10StatementSpec{
		MessageID:                 "MSG-V180-" + runID,
		CreationDateTime:          stmtCreated,
		StatementID:               "STMT-V180-" + runID,
		ElectronicSeqNumber:       1,
		AccountIBAN:               "DE89370400440532013000",
		AccountName:               "RawGo Quant Desk CLS Nostro",
		Currency:                  ccy,
		ServicerBIC:               "CHASUS33XXX",
		FromDateTime:              stmtFrom,
		ToDateTime:                stmtTo,
		StatementDate:             stmtTo,
		OpeningBalanceSignedMinor: 0,
		Entries: []ledger.Camt053V10Entry{
			{
				EntryRef:       "NTRY-V180-SEED-1",
				AmountMinor:    seedCashMinor,
				CreditDebitInd: "CRDT",
				Status:         "BOOK",
				BookingDate:    stmtFrom.Add(2 * time.Hour),
				ValueDate:      stmtFrom.Add(2 * time.Hour),
				BankTxCode:     "PMNT-RCDT-ESCT",
				EndToEndID:     "E2E-V180-SEED-" + runID,
				UETR:           uetrSeed,
				DebtorName:     "RawGo Treasury Central Reserve",
				CreditorName:   "RawGo Quant Desk",
				RemittanceInfo: "Intraday CLS Nostro Seed Funding",
			},
			{
				EntryRef:       "NTRY-V180-HOLD-2",
				AmountMinor:    totalHoldMinor,
				CreditDebitInd: "DBIT",
				Status:         "BOOK",
				BookingDate:    stmtFrom.Add(10 * time.Hour),
				ValueDate:      stmtFrom.Add(10 * time.Hour),
				BankTxCode:     "PMNT-ICDT-ESCT",
				EndToEndID:     "E2E-V180-HOLD-" + runID,
				UETR:           uetrHold,
				DebtorName:     "RawGo Quant Desk",
				CreditorName:   "CLS Regulatory Escrow Vault",
				RemittanceInfo: "Basel III MAR50 SA-CVA + OPE25 SMA Capital Hold",
			},
		},
	})
	if err != nil {
		return FrontierV180Report{}, err
	}
	camtXML, err := ledger.MarshalCamt053V10XML(camtStmt)
	if err != nil {
		return FrontierV180Report{}, err
	}
	camtXMLHash := sha256.Sum256(camtXML)

	reconRep, err := ledger.ReconcileCamt053V10Statement(ledger.Camt053V10ReconcileRequest{
		Engine:    led,
		AccountID: cashAcct,
		From:      stmtFrom,
		To:        stmtTo,
		RawXML:    camtXML,
	})
	if err != nil {
		return FrontierV180Report{}, err
	}
	camtReconciledOK := reconRep.ThreeWayReconciled &&
		reconRep.StatementConservationOK &&
		reconRep.ReconciliationBridgeZeroOK &&
		reconRep.ClosingBalanceParityOK &&
		len(reconRep.Matched) == 2 &&
		reconRep.StatementClosingMinor == postCash

	allOK := hopfAllOK &&
		pvpLive &&
		petriCert.BuggyDeadlockTraceVerified &&
		mgOK &&
		sodOK &&
		grobnerOK &&
		cedarOK &&
		zddOK &&
		dratVerified &&
		len(sacvaRep.ByRiskClass) == 6 &&
		sacvaRep.TotalSACVACapitalMinor > 0 &&
		smaRep.ORCMinor > 0 &&
		conserved &&
		camtReconciledOK

	holdStr := strconv.FormatInt(totalHoldMinor, 10)
	seedStr := strconv.FormatInt(seedCashMinor, 10)
	postCashStr := strconv.FormatInt(postCash, 10)

	return FrontierV180Report{
		Mode:                         mode,
		RunID:                        runID,
		Currency:                     ccy,
		HopfInvariant:                hopfRep.HopfInvariant,
		HopfDegree2Invariant:         hopfSuite.HopfDegree2Invariant,
		HopfMeridianTransportOK:      hopfRep.MeridianTransportVerified,
		HopfJoinS1S1Betti:            hopfRep.JoinS1S1Betti,
		JamesStage3SplittingOK:       james3OK,
		JamesOmegaS2Betti:            james3Rep.OmegaS2BettiUpToMaxStage,
		HopfSerreD2Rank:              hopfD2Rank,
		HopfSerreStabilizedPage:      ssHopf.StabilizedPage,
		HopfSerreE2BidegreeRanks:     hopfE2.BidegreeRanks,
		HopfSerreEInfBidegreeRanks:   ssHopf.EInfinityBidegreeRanks,
		HopfSerreTotalBetti:          ssHopf.TotalCohomologyBetti,
		TrivialSerreD2Rank:           trivD2Rank,
		TrivialSerreTotalBetti:       ssTriv.TotalCohomologyBetti,
		HopfJamesSpectralSuiteOK:     hopfAllOK,
		PvPSettlementLive:            pvpLive,
		PvPKarpMillerNodes:           len(kmAtomic.Nodes),
		PvPKBound:                    petriCert.AtomicBoundedness.KBound,
		PvPMinimalPInvariants:        len(pInvsAtomic),
		PvPMinimalTInvariants:        len(petriCert.AtomicStructuralInvariants.MinimalTInvariants),
		PvPMinimalSiphons:            len(stAtomic.MinimalSiphons),
		PvPCommonerSiphonTrapOK:      stAtomic.CommonerPropertyHolds && stAtomic.StructuralDeadlockFreeProven,
		SplitLockViolatingSiphon:     violatingSiphon,
		SplitLockDeadlockTrace:       petriCert.BuggyDeadlockTrace,
		SplitLockDeadlockCaughtOK:    petriCert.BuggyDeadlockTraceVerified,
		VASSOmegaAcceleratedOK:       vassOmegaOK,
		AMGGridN:                     amgN,
		AMGConductivityContrast:      contrast,
		AMGLevels:                    amgRes.Levels,
		AMGOperatorComplexity:        amgRes.OperatorComplexity,
		AMGIterations:                amgRes.Iterations,
		UnpreconditionedCGIterations: unprecCGRes.Iterations,
		AMGRelativeResidual:          amgRes.RelativeResidual,
		AMGResidualHistory:           amgRes.ResidualHistory,
		FMGFinestGridSize:            fmgRes.FinestGridSize,
		FMGDiscretizationL2Err:       fmgRes.DiscretizationL2Error,
		FMGScaledH2Ratio:             fmgRes.ScaledH2ErrorRatio,
		MultigridCertifiedOK:         mgOK,
		SodNumCells:                  sodRes.NumCells,
		SodCFL:                       sodCFL,
		SodSteps:                     sodRes.Steps,
		SodL1Rho:                     sodL1Rho,
		SodL1Pressure:                sodL1Pres,
		SodL1Velocity:                sodL1Vel,
		SodMaxConservationDefect:     sodRes.MaxInteriorConservationDefect,
		SodPositivityPreservedOK:     sodRes.PositivityPreserved,
		GridX:                        sodRes.CellCenters,
		DensityWENOZ:                 sodRes.Density,
		DensityExact:                 rhoExact,
		PressureWENOZ:                sodRes.Pressure,
		PressureExact:                presExact,
		VelocityWENOZ:                sodRes.Velocity,
		GrobnerReducedBasisSize:      len(f4Res.ReducedBasis),
		GrobnerF4Batches:             f4Res.Stats.BatchesProcessed,
		GrobnerPairsPrunedGM:         f4Res.Stats.PairsPrunedGM,
		GrobnerQuotientDim:           quotRep.VectorSpaceDimension,
		GrobnerState1TraceRat:        tracePsi1,
		GrobnerCommutingOK:           quotRep.CommutingVerified,
		GrobnerRadicalMemberOK:       radDirect.InRadical && radCollar.InRadical,
		GrobnerCollarRadicalExp:      radCollar.RadicalExponent,
		GrobnerNoArbitrageOK:         grobnerOK,
		CedarRefactorEquivalentOK:    diffEq.Equivalent && diffEq.CrossVerified,
		CedarEscalationDetectedOK:    !diffEsc.Equivalent && diffEsc.CrossVerified,
		CedarNewlyPermittedCount:     diffEsc.NewlyPermittedCount,
		CedarROBDDNodeCount:          diffEsc.ROBDDNodeCount,
		ZDDMinimalCutSetCount:        minCutCount,
		ZDDMinimalCutSets:            minCutSets,
		CDCLConflicts:                cdclRes.Stats.Conflicts,
		CDCLPropagations:             cdclRes.Stats.Propagations,
		DRATProofSteps:               len(cdclRes.DRATProof),
		DRATVerified:                 dratVerified,
		SACVARiskClassCount:          len(sacvaRep.ByRiskClass),
		SACVADeltaCapitalMinor:       sacvaRep.DeltaSACVACapitalMinor,
		SACVAVegaCapitalMinor:        sacvaRep.VegaSACVACapitalMinor,
		SACVATotalCapitalMinor:       sacvaRep.TotalSACVACapitalMinor,
		SACVARWAMinor:                sacvaRep.SACVARWAMinor,
		SACVAAuditHashHex:            sacvaRep.AuditHashHex,
		SMABucket:                    smaRep.BusinessIndicatorBucket,
		SMABusinessIndicatorMinor:    smaRep.BIMinor,
		SMABICMinor:                  smaRep.BICMinor,
		SMALossComponentMinor:        smaRep.LossComponentMinor,
		SMAEffectiveILMDecimal:       smaRep.EffectiveILMDecimal,
		SMAOpRiskCapitalMinor:        smaRep.ORCMinor,
		SMAOpRiskRWAMinor:            smaRep.OpRiskRWAMinor,
		SMAAuditHashHex:              smaRep.AuditHashHex,
		Camt053StatementID:           camtStmt.StatementID,
		Camt053OpeningMinor:          reconRep.StatementOpeningMinor,
		Camt053ClosingMinor:          reconRep.StatementClosingMinor,
		Camt053MatchedCount:          len(reconRep.Matched),
		Camt053XMLSHA256Hex:          hex.EncodeToString(camtXMLHash[:]),
		Camt053Reconciled:            camtReconciledOK,
		TotalV180CapitalHoldMinor:    totalHoldMinor,
		TotalV180CapitalHoldMinorStr: holdStr,
		RequiredMarginMinor:          totalHoldMinor,
		RequiredMarginMinorStr:       holdStr,
		SeedCashMinor:                seedCashMinor,
		SeedCashMinorStr:             seedStr,
		PostHoldCashMinor:            postCash,
		PostHoldCashMinorStr:         postCashStr,
		LedgerConservationVerifiedOK: conserved,
		AllTracksCertifiedOK:         allOK,
	}, nil
}
