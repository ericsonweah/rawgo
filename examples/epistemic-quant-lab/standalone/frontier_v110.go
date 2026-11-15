package standalone

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/eikonal"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// FrontierV110Request configures an end-to-end standalone <-> MVC parity run across all 4
// RawGo v1.1.0 Frontier Wave II tracks (CCHM Cubical Homotopy, Categorical String Diagrams,
// Higher-Dimensional TDA H2/Bottleneck/Landscapes -> Exact Ledger Hold, and Viscosity HJB/Isaacs + H_infinity Game).
type FrontierV110Request struct {
	RunID                  string `json:"run_id"`
	Currency               string `json:"currency"`
	FunExtTestNat          int    `json:"funext_test_nat"`
	PortfolioNotionalMinor int64  `json:"portfolio_notional_minor"`
}

// FrontierV110Report captures bit-exact outputs across all four Frontier Wave II tracks.
type FrontierV110Report struct {
	Mode                            string  `json:"mode"`
	RunID                           string  `json:"run_id"`
	Currency                        string  `json:"currency"`
	// Track A: CCHM De Morgan Cubical Type Theory & Homotopy Path Algebra (gentzen v0.3.0)
	CubicalDeMorganNonBooleanOK     bool    `json:"cubical_de_morgan_non_boolean_ok"`
	CubicalFunExtCanonicOK          bool    `json:"cubical_funext_canonic_ok"`
	CubicalFunExtEvalNat            int     `json:"cubical_funext_eval_nat"`
	CubicalStrictSymInvolutiveOK    bool    `json:"cubical_strict_sym_involutive_ok"`
	CubicalSingletonContractibleOK  bool    `json:"cubical_singleton_contractible_ok"`
	CubicalKanCompPathBoundariesOK  bool    `json:"cubical_kan_comp_path_boundaries_ok"`
	// Track B: Categorical String Diagrams — SMC, Compact-Closed & Frobenius (egraph v0.2.0)
	CategoricalNormalizedExpr       string  `json:"categorical_normalized_expr"`
	CategoricalProofSteps           int     `json:"categorical_proof_steps"`
	CategoricalProofVerifiedOK      bool    `json:"categorical_proof_verified_ok"`
	CategoricalBoundaryPreservedOK  bool    `json:"categorical_boundary_preserved_ok"`
	// Track C: Higher-Dimensional TDA H2 + Bottleneck/Hungarian W2 + Landscapes -> Exact Ledger Hold (tda v0.2.0)
	TDAOctahedronH2Betti2           int     `json:"tda_octahedron_h2_betti2"`
	TDAOctahedronMaxH2Lifetime      float64 `json:"tda_octahedron_max_h2_lifetime"`
	TDAEulerPoincareVerifiedOK      bool    `json:"tda_euler_poincare_verified_ok"`
	TDABottleneckDistanceH1         float64 `json:"tda_bottleneck_distance_h1"`
	TDAWasserstein2DistanceH1       float64 `json:"tda_wasserstein2_distance_h1"`
	TDALandscapeL2ShiftH1           float64 `json:"tda_landscape_l2_shift_h1"`
	TDAStabilityBoundVerifiedOK     bool    `json:"tda_stability_bound_verified_ok"`
	TDATopologicalMarginRational    string  `json:"tda_topological_margin_rational"`
	TDATopologicalHoldMinor         int64   `json:"tda_topological_hold_minor"`
	TDATopologicalHoldMinorStr      string  `json:"tda_topological_hold_minor_str"`
	TDALedgerConservedOK            bool    `json:"tda_ledger_conserved_ok"`
	// Track D: Viscosity HJB & Zero-Sum Isaacs PDEs + H_infinity Differential Game GARE (eikonal & control v0.2.0)
	ViscosityHJBUpwindResidual      float64 `json:"viscosity_hjb_upwind_residual"`
	ViscosityHJBRolloutReachedOK    bool    `json:"viscosity_hjb_rollout_reached_ok"`
	IsaacsSaddleConditionVerifiedOK bool    `json:"isaacs_saddle_condition_verified_ok"`
	IsaacsRobustDominatesNominalOK  bool    `json:"isaacs_robust_dominates_nominal_ok"`
	HInfinityGAREResidualVerifiedOK bool    `json:"hinfinity_gare_residual_verified_ok"`
	HInfinitySaddleInequalityOK     bool    `json:"hinfinity_saddle_inequality_ok"`
	HInfinityBoundedRealGammaStar   float64 `json:"hinfinity_bounded_real_gamma_star"`
}

// ExecuteFrontierV110Suite runs the deterministic v1.1.0 Frontier Wave II mathematical &
// constructive-homotopical verification suite using ZERO mvc imports.
func ExecuteFrontierV110Suite(mode string, led *ledger.Engine, req FrontierV110Request) (FrontierV110Report, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v110-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	testNat := req.FunExtTestNat
	if testNat <= 0 {
		testNat = 9
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 4_000_000
	}

	// =========================================================================
	// TRACK A: CCHM De Morgan Cubical Type Theory & Homotopy Path Algebra
	// =========================================================================
	cubRep, err := gentzen.VerifyCubicalHomotopySuite(testNat)
	if err != nil {
		return FrontierV110Report{}, err
	}

	// =========================================================================
	// TRACK B: Typed SMC, Compact-Closed Yank/Snake & Frobenius String Diagrams
	// =========================================================================
	const wire = "WireQ"
	aObj := egraph.ObjWire(wire)
	snake := egraph.DiagSeq(
		egraph.DiagTensor(egraph.DiagId(aObj), egraph.DiagCup(wire)),
		egraph.DiagTensor(egraph.DiagCap(wire), egraph.DiagId(aObj)),
	)
	frobSpecial := egraph.DiagSeq(egraph.DiagFrobComul(wire), egraph.DiagFrobMul(wire))
	fullDiag := egraph.DiagSeq(snake, frobSpecial)

	optExpr, _, _, cert, err := egraph.OptimizeAndProveStringDiagram(fullDiag, 16, 4000)
	if err != nil {
		return FrontierV110Report{}, err
	}

	// =========================================================================
	// TRACK C: Higher-Dim TDA H2 + Exact Bottleneck/Hungarian W2 + Landscapes -> Exact Ledger Hold
	// =========================================================================
	const nSeries = 28
	calm := make([]float64, nSeries)
	stressed := make([]float64, nSeries)
	for i := 0; i < nSeries; i++ {
		th := 2.0 * math.Pi * float64(i) / 12.0
		calm[i] = 0.15 * math.Sin(th)
		stressed[i] = 0.85*math.Sin(th) + 0.30*math.Cos(2.0*th)
	}
	calmCloud, err := tda.TakensDelayEmbedding(calm, 3, 2)
	if err != nil {
		return FrontierV110Report{}, err
	}
	stressCloud, err := tda.TakensDelayEmbedding(stressed, 3, 2)
	if err != nil {
		return FrontierV110Report{}, err
	}
	const maxEps = 2.2
	calmPH, err := tda.ComputePersistentHomologyUpToDim(calmCloud, 1, maxEps, maxEps*0.5)
	if err != nil {
		return FrontierV110Report{}, err
	}
	stressPH, err := tda.ComputePersistentHomologyUpToDim(stressCloud, 1, maxEps, maxEps*0.5)
	if err != nil {
		return FrontierV110Report{}, err
	}
	dB := tda.ExactBottleneckDistance(calmPH.Intervals, stressPH.Intervals, 1, maxEps)
	w2, err := tda.ExactDiagramWassersteinDistance(calmPH.Intervals, stressPH.Intervals, 1, 2.0, maxEps)
	if err != nil {
		return FrontierV110Report{}, err
	}
	lCalm := tda.ComputePersistenceLandscape(calmPH.Intervals, 1, 3, 64, 0.0, maxEps)
	lStress := tda.ComputePersistenceLandscape(stressPH.Intervals, 1, 3, 64, 0.0, maxEps)
	l2Shift, _ := tda.LandscapeL2DistanceAndInnerProduct(lCalm, lStress)

	pertCloud := make([][]float64, len(stressCloud))
	for i, pt := range stressCloud {
		pertCloud[i] = make([]float64, len(pt))
		for j, v := range pt {
			pertCloud[i][j] = v + 0.015*math.Sin(float64(i+j+1))
		}
	}
	stabRep, err := tda.VerifyBottleneckStability(stressCloud, pertCloud, 1, maxEps)
	if err != nil {
		return FrontierV110Report{}, err
	}

	octa := [][]float64{
		{1, 0, 0}, {-1, 0, 0},
		{0, 1, 0}, {0, -1, 0},
		{0, 0, 1}, {0, 0, -1},
	}
	octaPH, err := tda.ComputePersistentHomologyUpToDim(octa, 2, 2.1, 1.6)
	if err != nil {
		return FrontierV110Report{}, err
	}

	effFrac := 0.025 + 0.04*(dB+0.5*l2Shift)
	if effFrac > 0.95 {
		effFrac = 0.95
	}
	ratFrac := new(big.Rat).SetFloat64(effFrac)
	if ratFrac == nil {
		return FrontierV110Report{}, fmt.Errorf("standalone/v110: invalid topological risk fraction")
	}
	ratMinor := new(big.Rat).Mul(ratFrac, big.NewRat(notional, 1))
	holdMinor, err := CeilingMinorFromBigRat(ratMinor)
	if err != nil {
		return FrontierV110Report{}, err
	}

	cashAcct := "acct_v110_cash_" + runID
	holdAcct := "acct_v110_topo_hold_" + runID
	if led.Balance(cashAcct) == 0 && led.Balance(holdAcct) == 0 {
		if _, err := led.Mint("mint-v110-"+runID, cashAcct, DefaultCashSeedMinor); err != nil {
			return FrontierV110Report{}, err
		}
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v110-topo-" + runID,
		IdempotencyKey: "tx-v110-topo-" + runID,
		Description:    "v110-topological-persistence-regime-hold",
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: holdMinor, Currency: ccy},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: holdMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV110Report{}, err
	}
	conservedOK := led.Balance(cashAcct)+led.Balance(holdAcct) == DefaultCashSeedMinor

	// =========================================================================
	// TRACK D: Viscosity HJB & Zero-Sum Isaacs PDEs + H_infinity Differential Game GARE
	// =========================================================================
	const gridN = 19
	driftX := make([][]float64, gridN)
	driftY := make([][]float64, gridN)
	ctrlSpd := make([][]float64, gridN)
	distBnd := make([][]float64, gridN)
	obs := make([][]bool, gridN)
	mid := gridN / 2
	for y := 0; y < gridN; y++ {
		driftX[y] = make([]float64, gridN)
		driftY[y] = make([]float64, gridN)
		ctrlSpd[y] = make([]float64, gridN)
		distBnd[y] = make([]float64, gridN)
		obs[y] = make([]bool, gridN)
		for x := 0; x < gridN; x++ {
			driftX[y][x] = 0.15 * math.Sin(float64(y)/4.0)
			driftY[y][x] = 0.12 * math.Cos(float64(x)/4.0)
			ctrlSpd[y][x] = 1.20
			distBnd[y][x] = 0.30
		}
	}
	for y := gridN / 4; y <= (3*gridN)/4; y++ {
		obs[y][mid] = true
	}
	hjbRep, err := eikonal.SolveViscosityHJB2D(eikonal.ViscosityHJBSpec{
		Width:         gridN,
		Height:        gridN,
		H:             0.25,
		ControlSpeed:  ctrlSpd,
		DriftX:        driftX,
		DriftY:        driftY,
		Obstacles:     obs,
		TargetCells:   [][2]int{{gridN - 3, mid}},
		ControlAngles: 24,
		Start:         [2]float64{2, float64(mid)},
	})
	if err != nil {
		return FrontierV110Report{}, err
	}
	isaacsRep, err := eikonal.SolveIsaacsReachAvoid2D(eikonal.IsaacsReachAvoidSpec{
		Width:            gridN,
		Height:           gridN,
		H:                0.25,
		ControlSpeed:     ctrlSpd,
		DisturbanceBound: distBnd,
		DriftX:           driftX,
		DriftY:           driftY,
		Obstacles:        obs,
		TargetCells:      [][2]int{{gridN - 3, mid}},
		GameAngles:       24,
		Start:            [2]float64{2, float64(mid)},
	})
	if err != nil {
		return FrontierV110Report{}, err
	}

	aMat := [][]float64{{0.0, 1.0}, {1.5, -0.4}}
	b1Mat := [][]float64{{0.0}, {1.0}}
	b2Mat := [][]float64{{0.3}, {0.5}}
	qMat := [][]float64{{2.0, 0.0}, {0.0, 1.0}}
	rMat := [][]float64{{1.0}}
	gareRep, err := control.SolveHInfinityGameARE(aMat, b1Mat, b2Mat, qMat, rMat, 2.0)
	if err != nil {
		return FrontierV110Report{}, err
	}
	optGamma, err := control.SynthesizeOptimalHInfinityGamma(aMat, b1Mat, b2Mat, qMat, rMat, 0.1, 4.0, 28)
	if err != nil {
		return FrontierV110Report{}, err
	}

	return FrontierV110Report{
		Mode:                            mode,
		RunID:                           runID,
		Currency:                        ccy,
		CubicalDeMorganNonBooleanOK:     cubRep.DeMorganNonBooleanVerified && cubRep.DeMorganAlgebraDualityVerified,
		CubicalFunExtCanonicOK:          cubRep.FunExtTypecheckedAndCanonicVerified,
		CubicalFunExtEvalNat:            cubRep.FunExtEvaluatedValue,
		CubicalStrictSymInvolutiveOK:    cubRep.StrictInvolutiveSymmetryVerified,
		CubicalSingletonContractibleOK:  cubRep.SingletonContractibilityVerified,
		CubicalKanCompPathBoundariesOK:  cubRep.KanCompPathBoundariesVerified && cubRep.GirardParadoxBlocked,
		CategoricalNormalizedExpr:       optExpr.String(),
		CategoricalProofSteps:           len(cert.Steps),
		CategoricalProofVerifiedOK:      cert.Verified,
		CategoricalBoundaryPreservedOK:  cert.SignaturePreserved,
		TDAOctahedronH2Betti2:           octaPH.BettiAtProbeScale[2],
		TDAOctahedronMaxH2Lifetime:      octaPH.MaxH2Lifetime,
		TDAEulerPoincareVerifiedOK:      calmPH.EulerPoincareVerified && stressPH.EulerPoincareVerified && octaPH.EulerPoincareVerified,
		TDABottleneckDistanceH1:         dB,
		TDAWasserstein2DistanceH1:       w2,
		TDALandscapeL2ShiftH1:           l2Shift,
		TDAStabilityBoundVerifiedOK:     stabRep.StabilityBoundSatisfied,
		TDATopologicalMarginRational:    ratMinor.RatString(),
		TDATopologicalHoldMinor:         holdMinor,
		TDATopologicalHoldMinorStr:      strconv.FormatInt(holdMinor, 10),
		TDALedgerConservedOK:            conservedOK,
		ViscosityHJBUpwindResidual:      hjbRep.MaxUpwindResidual,
		ViscosityHJBRolloutReachedOK:    hjbRep.MonotoneResidualPassed && hjbRep.RolloutReachedTarget,
		IsaacsSaddleConditionVerifiedOK: isaacsRep.IsaacsConditionVerified,
		IsaacsRobustDominatesNominalOK:  isaacsRep.RobustDominatesNominal && isaacsRep.RobustRolloutReached,
		HInfinityGAREResidualVerifiedOK: gareRep.GAREResidualVerified && gareRep.WorstCaseHurwitzVerified,
		HInfinitySaddleInequalityOK:     gareRep.SaddlePointInequalityVerified,
		HInfinityBoundedRealGammaStar:   optGamma.GammaStar,
	}, nil
}
