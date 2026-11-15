package standalone

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// FrontierV140Request configures an end-to-end standalone <-> MVC parity run across all 6
// RawGo v1.4.0 Frontier Wave IV primitives (gentzen v0.5.0 Cohesive Modal HoTT, kripke v0.4.0
// Dynamic Epistemic Logic & BMS Action Models, tda v0.3.0 Cellular Sheaf Cohomology,
// sinkhorn v0.3.0 JKO Wasserstein-2 Gradient Flows, control v0.3.0 Koopman EDMD & LQR,
// and mehrotra v0.4.0 Lasserre Moment-SOS Hierarchy -> Exact int64 Ledger Hold).
type FrontierV140Request struct {
	RunID                  string `json:"run_id"`
	Currency               string `json:"currency"`
	PortfolioNotionalMinor int64  `json:"portfolio_notional_minor"`
	MuddyAgents            int    `json:"muddy_agents,omitempty"`
	MuddyCount             int    `json:"muddy_count,omitempty"`
}

// FrontierV140Report captures bit-exact deterministic outputs across all Frontier Wave IV tracks.
type FrontierV140Report struct {
	Mode   string `json:"mode"`
	RunID  string `json:"run_id"`
	Currency string `json:"currency"`

	// Track A1: Pfenning-Davies / Shulman Crisp-Cohesive Modal HoTT (gentzen v0.5.0)
	CohesiveAxiomKAndComonadOK  bool `json:"cohesive_axiom_k_and_comonad_ok"`
	CohesiveDiaLaxMonadOK       bool `json:"cohesive_dia_lax_monad_ok"`
	CohesiveNonCollapseRefutedOK bool `json:"cohesive_non_collapse_refuted_ok"`
	CohesiveModalUnivalenceOK   bool `json:"cohesive_modal_univalence_ok"`
	CohesiveBoxPathEquivOK      bool `json:"cohesive_box_path_equiv_ok"`
	CohesiveAllChecksPassed     bool `json:"cohesive_all_checks_passed"`

	// Track A2: Plaza PAL, Muddy Children, BMS Action Models & Bisimulation (kripke v0.4.0)
	DELMooreParadoxUnsuccessfulOK bool  `json:"del_moore_paradox_unsuccessful_ok"`
	DELMuddyAgents                int   `json:"del_muddy_agents"`
	DELMuddyCount                 int   `json:"del_muddy_count"`
	DELMuddySurvivingWorlds       []int `json:"del_muddy_surviving_worlds"`
	DELPrivateAndWiretapBMSOK     bool  `json:"del_private_and_wiretap_bms_ok"`
	DELBisimulationOriginalWorlds int   `json:"del_bisimulation_original_worlds"`
	DELBisimulationQuotientWorlds int   `json:"del_bisimulation_quotient_worlds"`
	DELDynamicJustificationOK     bool  `json:"del_dynamic_justification_ok"`
	DELAllChecksPassed            bool  `json:"del_all_checks_passed"`

	// Track B: Hansen-Ghrist Cellular Sheaf Cohomology & Multi-Venue Obstruction (tda v0.3.0)
	SheafChainComplexExactOK    bool      `json:"sheaf_chain_complex_exact_ok"`
	SheafTwistedMobiusDimH0     int       `json:"sheaf_twisted_mobius_dim_h0"`
	SheafTwistedMobiusDimH1     int       `json:"sheaf_twisted_mobius_dim_h1"`
	SheafOracleVenues           []string  `json:"sheaf_oracle_venues"`
	SheafOracleDisagreement     float64   `json:"sheaf_oracle_disagreement"`
	SheafOracleEdgeFrustrations []float64 `json:"sheaf_oracle_edge_frustrations"`
	SheafOracleMaxPair          string    `json:"sheaf_oracle_max_pair"`
	SheafDiffusionMonotoneOK    bool      `json:"sheaf_diffusion_monotone_ok"`

	// Track C1: Jordan-Kinderlehrer-Otto (JKO) Variational Wasserstein-2 Flow (sinkhorn v0.3.0)
	JKOSupportGridX           []float64 `json:"jko_support_grid_x"`
	JKOInitialDensity         []float64 `json:"jko_initial_density"`
	JKOMidDensity             []float64 `json:"jko_mid_density"`
	JKOFinalDensity           []float64 `json:"jko_final_density"`
	JKOGibbsEquilibrium       []float64 `json:"jko_gibbs_equilibrium"`
	JKOFreeEnergyMonotoneOK   bool      `json:"jko_free_energy_monotone_ok"`
	JKOMassConservationMaxErr float64   `json:"jko_mass_conservation_max_err"`
	JKOStationaryGibbsL1Err   float64   `json:"jko_stationary_gibbs_l1_err"`

	// Track C2: Spectral Koopman EDMD & Lifted Koopman-LQR Stabilization (control v0.3.0)
	KoopmanLiftedDim           int         `json:"koopman_lifted_dim"`
	KoopmanSpectralRadius      float64     `json:"koopman_spectral_radius"`
	KoopmanSlowManifoldMaxErr  float64     `json:"koopman_slow_manifold_max_err"`
	KoopmanPredictedTrajectory [][]float64 `json:"koopman_predicted_trajectory"`
	KoopmanLQROpenLoopNorm     float64     `json:"koopman_lqr_open_loop_norm"`
	KoopmanLQRClosedLoopNorm   float64     `json:"koopman_lqr_closed_loop_norm"`
	KoopmanLQRStabilizedOK     bool        `json:"koopman_lqr_stabilized_ok"`

	// Track D: Lasserre Moment-SOS Dual Hierarchy & Exact int64 Ledger Hold (mehrotra v0.4.0 + ledger v0.8.0)
	LasserreMomentLowerBound         float64     `json:"lasserre_moment_lower_bound"`
	LasserreSOSLowerBound            float64     `json:"lasserre_sos_lower_bound"`
	LasserreHierarchyDualityGap      float64     `json:"lasserre_hierarchy_duality_gap"`
	LasserreMomentRank               int         `json:"lasserre_moment_rank"`
	LasserreFlatExtensionCertifiedOK bool        `json:"lasserre_flat_extension_certified_ok"`
	LasserreExtractedMinimizers      [][]float64 `json:"lasserre_extracted_minimizers"`
	SheafLasserreJKOMarginRational   string      `json:"sheaf_lasserre_jko_margin_rational"`
	RequiredMarginMinor              int64       `json:"required_margin_minor"`
	RequiredMarginMinorStr           string      `json:"required_margin_minor_str"`
	SeedCashMinor                    int64       `json:"seed_cash_minor"`
	SeedCashMinorStr                 string      `json:"seed_cash_minor_str"`
	PostHoldCashMinor                int64       `json:"post_hold_cash_minor"`
	PostHoldCashMinorStr             string      `json:"post_hold_cash_minor_str"`
	LedgerConservationVerifiedOK     bool        `json:"ledger_conservation_verified_ok"`
	AllTracksCertifiedOK             bool        `json:"all_tracks_certified_ok"`
}

// ExecuteFrontierV140Suite executes all 6 Wave IV standalone primitives and posts an exact
// rational-ceiling int64 minor-unit collateral hold onto ledger.Engine with ZERO mvc imports.
func ExecuteFrontierV140Suite(mode string, led *ledger.Engine, req FrontierV140Request) (FrontierV140Report, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v140-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 4_500_000 // $45,000.00
	}
	nAgents := req.MuddyAgents
	if nAgents < 2 || nAgents > 5 {
		nAgents = 4
	}
	kMuddy := req.MuddyCount
	if kMuddy < 1 || kMuddy > nAgents {
		kMuddy = min(3, nAgents)
	}

	// 1. Track A1: Crisp-Cohesive Modal HoTT (gentzen v0.5.0)
	cmRep, err := gentzen.VerifyCohesiveModalSuite()
	if err != nil {
		return FrontierV140Report{}, err
	}

	// 2. Track A2: Dynamic Epistemic Logic, Muddy Children, BMS Action Models & Bisimulation (kripke v0.4.0)
	delRep, err := kripke.VerifyDELAndActionModelSuite()
	if err != nil {
		return FrontierV140Report{}, err
	}
	mcRep, err := kripke.SolveMuddyChildrenPAL(nAgents, kMuddy)
	if err != nil {
		return FrontierV140Report{}, err
	}

	// 3. Track B: Hansen-Ghrist Cellular Sheaf Cohomology, Diffusion & Multi-Venue Obstruction (tda v0.3.0)
	constSheaf, err := tda.NewConstantSheaf(
		4,
		2,
		[][2]int{{0, 1}, {1, 2}, {0, 2}, {2, 3}, {0, 3}},
		[][3]int{{0, 1, 2}, {0, 2, 3}},
	)
	if err != nil {
		return FrontierV140Report{}, err
	}
	constCohom, err := tda.ComputeSheafCohomology(constSheaf, 1e-9)
	if err != nil {
		return FrontierV140Report{}, err
	}
	diffRes, err := tda.SimulateSheafDiffusion(
		constSheaf,
		[]float64{1.2, -0.8, -0.4, 0.9, 0.5, -0.3, -1.3, 0.2},
		0.12,
		40,
	)
	if err != nil {
		return FrontierV140Report{}, err
	}
	mobiusSheaf, err := tda.NewTwistedSignCycleSheaf(5, 4)
	if err != nil {
		return FrontierV140Report{}, err
	}
	mobiusSheaf.Edges = append(mobiusSheaf.Edges, tda.SheafEdge{
		U:            0,
		V:            2,
		StalkDim:     1,
		RestrictionU: [][]float64{{1.0}},
		RestrictionV: [][]float64{{1.0}},
	})
	mobiusCohom, err := tda.ComputeSheafCohomology(mobiusSheaf, 1e-9)
	if err != nil {
		return FrontierV140Report{}, err
	}
	venues := []string{"CME", "LSE", "EUREX", "SGX"}
	oracleRep, err := tda.AnalyzeMultiOracleConsensusSheaf(tda.MultiOracleSheafSpec{
		Venues: venues,
		Quotes: []tda.SheafQuoteEdge{
			{SourceVenue: "CME", TargetVenue: "LSE", LogBasis: 0.015, Weight: 1.0},
			{SourceVenue: "LSE", TargetVenue: "EUREX", LogBasis: -0.008, Weight: 1.0},
			{SourceVenue: "EUREX", TargetVenue: "SGX", LogBasis: 0.012, Weight: 1.0},
			{SourceVenue: "SGX", TargetVenue: "CME", LogBasis: 0.029, Weight: 1.0}, // non-zero cycle holonomy +0.048
		},
		ClampedOracles: map[string]float64{"CME": 1.0},
		Tolerance:      1e-9,
	})
	if err != nil {
		return FrontierV140Report{}, err
	}

	// 4. Track C1: JKO Variational Wasserstein-2 Fokker-Planck Gradient Flow (sinkhorn v0.3.0)
	const nGrid = 17
	gridX := make([]float64, nGrid)
	pts := make([][]float64, nGrid)
	pot := make([]float64, nGrid)
	rho0 := make([]float64, nGrid)
	var sumRho float64
	for i := 0; i < nGrid; i++ {
		x := -2.0 + 4.0*float64(i)/float64(nGrid-1)
		gridX[i] = x
		pts[i] = []float64{x}
		pot[i] = 0.5 * x * x
		w := math.Exp(-((x - 0.85) * (x - 0.85)) / 0.22)
		rho0[i] = w
		sumRho += w
	}
	for i := range rho0 {
		rho0[i] /= sumRho
	}
	jkoRes, err := sinkhorn.SolveJKOWassersteinFlow(sinkhorn.JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Potential:      pot,
		DiffusionD:     0.35,
		Tau:            0.25,
		NumSteps:       22,
		Epsilon:        0.06,
		Tolerance:      1e-10,
	})
	if err != nil {
		return FrontierV140Report{}, err
	}
	jkoMid := jkoRes.FinalDensity
	if len(jkoRes.Snapshots) > 3 {
		jkoMid = jkoRes.Snapshots[3]
	}

	// 5. Track C2: Spectral Koopman EDMD & Lifted Koopman-LQR Nonlinear Stabilization (control v0.3.0)
	dict, err := control.NewPolynomialDictionary(2, 2)
	if err != nil {
		return FrontierV140Report{}, err
	}
	const mu = 0.88
	const lam = 0.62
	stepSlow := func(x []float64) []float64 {
		return []float64{
			mu * x[0],
			lam*(x[1]-x[0]*x[0]) + (mu*mu)*x[0]*x[0],
		}
	}
	var edmdX, edmdY [][]float64
	for i := -3; i <= 3; i++ {
		for j := -3; j <= 3; j++ {
			x := []float64{0.3*float64(i) + 0.05, 0.3*float64(j) - 0.04}
			edmdX = append(edmdX, x)
			edmdY = append(edmdY, stepSlow(x))
		}
	}
	edmdModel, err := control.FitKoopmanEDMD(control.KoopmanEDMDRequest{
		SnapshotsX:  edmdX,
		SnapshotsY:  edmdY,
		Dictionary:  dict,
		RidgeLambda: 0.0,
	})
	if err != nil {
		return FrontierV140Report{}, err
	}
	xStart := []float64{0.85, -0.55}
	predTraj, err := edmdModel.PredictTrajectory(xStart, 24)
	if err != nil {
		return FrontierV140Report{}, err
	}
	maxSlowErr := 0.0
	curTrue := append([]float64(nil), xStart...)
	for t := 0; t <= 24; t++ {
		errNorm := math.Hypot(predTraj[t][0]-curTrue[0], predTraj[t][1]-curTrue[1])
		if errNorm > maxSlowErr {
			maxSlowErr = errNorm
		}
		curTrue = stepSlow(curTrue)
	}

	// Controlled unstable nonlinear plant stabilized via SynthesizeKoopmanLQR
	stepCtrlPlant := func(x []float64, u float64) []float64 {
		return []float64{
			0.75 * x[0],
			1.08*x[1] - 0.40*x[0]*x[0] + u,
		}
	}
	var cx, cu, cy [][]float64
	cIdx := 0
	for i := -4; i <= 4; i++ {
		for j := -4; j <= 4; j++ {
			for k := -2; k <= 2; k++ {
				x := []float64{0.6 * float64(i), 0.6 * float64(j)}
				u := 0.5*float64(k) + 0.03*math.Sin(float64(cIdx+1))
				cx = append(cx, x)
				cu = append(cu, []float64{u})
				cy = append(cy, stepCtrlPlant(x, u))
				cIdx++
			}
		}
	}
	ctrlModel, err := control.FitKoopmanWithControl(control.KoopmanControlRequest{
		SnapshotsX:  cx,
		SnapshotsU:  cu,
		SnapshotsY:  cy,
		Dictionary:  dict,
		RidgeLambda: 1e-10,
	})
	if err != nil {
		return FrontierV140Report{}, err
	}
	lqrCtrl, err := control.SynthesizeKoopmanLQR(
		ctrlModel,
		[][]float64{{1.0, 0.0}, {0.0, 20.0}},
		[][]float64{{0.20}},
		1e-6,
	)
	if err != nil {
		return FrontierV140Report{}, err
	}
	openSt := []float64{1.6, 1.2}
	closedSt := []float64{1.6, 1.2}
	for t := 0; t < 40; t++ {
		openSt = stepCtrlPlant(openSt, 0.0)
		uAct := lqrCtrl.ControlAction(closedSt)
		closedSt = stepCtrlPlant(closedSt, uAct[0])
	}
	openNorm := math.Hypot(openSt[0], openSt[1])
	closedNorm := math.Hypot(closedSt[0], closedSt[1])
	lqrOK := openNorm > 5.0 && closedNorm < 1e-3 && lqrCtrl.RiccatiResidual < 1e-8

	// 6. Track D: Lasserre Order-2 Moment-SOS Dual Hierarchy & Rank-2 Global Minimizer Extraction (mehrotra v0.4.0)
	//    p(x1, x2) = (x1^2 - 1)^2 + (x2 - 0.5*x1)^2 + 0.25 -> global minimum 0.25 at (-1, -0.5) and (+1, +0.5)
	lassRes, err := mehrotra.SolveLasserreMomentHierarchy(mehrotra.LasserreHierarchyRequest{
		Objective: mehrotra.MultivariatePoly{
			NumVars: 2,
			Terms: []mehrotra.MultiMonomialTerm{
				{Exponents: []int{0, 0}, Coeff: 1.25},
				{Exponents: []int{2, 0}, Coeff: -1.75},
				{Exponents: []int{1, 1}, Coeff: -1.0},
				{Exponents: []int{0, 2}, Coeff: 1.0},
				{Exponents: []int{4, 0}, Coeff: 1.0},
			},
		},
		Order:         2,
		RankTolerance: 1e-4,
		Tolerance:     1e-9,
	})
	if err != nil {
		return FrontierV140Report{}, err
	}

	// 7. Exact math/big.Rat -> int64 Minor-Unit Reserve Hold on ledger.Engine
	var tailSecondMoment float64
	for i, x := range gridX {
		tailSecondMoment += jkoRes.FinalDensity[i] * x * x
	}
	lassBuffer := 0.012 / (1.0 + math.Max(0.0, lassRes.SOSLowerBound))
	effectiveRisk := 0.042 +
		0.45*math.Sqrt(math.Max(0.0, oracleRep.TotalDisagreementEnergy)) +
		0.035*tailSecondMoment +
		lassBuffer

	ratMinor := new(big.Rat).Mul(big.NewRat(notional, 1), new(big.Rat).SetFloat64(effectiveRisk))
	holdMinor, err := CeilingMinorFromBigRat(ratMinor)
	if err != nil {
		return FrontierV140Report{}, err
	}
	if holdMinor <= 0 {
		holdMinor = 1
	}

	const seedCashMinor int64 = 10_000_000
	cashAcct := "acct_v140_cash_" + runID
	holdAcct := "acct_v140_hold_" + runID
	if led.Balance(cashAcct)+led.Balance(holdAcct) == 0 {
		if _, err := led.Mint("mint-v140-"+runID, cashAcct, seedCashMinor); err != nil {
			return FrontierV140Report{}, err
		}
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v140-hold-" + runID,
		IdempotencyKey: "idem-v140-hold-" + runID,
		Description:    "v140-sheaf-lasserre-jko-margin-hold",
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: holdMinor, Currency: ccy},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: holdMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV140Report{}, err
	}
	postCash := led.Balance(cashAcct)
	postHold := led.Balance(holdAcct)
	conserved := (postCash+postHold == seedCashMinor) && (postHold == holdMinor)

	lassCertOK := lassRes.FlatExtensionCertified &&
		lassRes.GlobalOptimalityCertified &&
		lassRes.RankMd == 2 &&
		len(lassRes.ExtractedMinimizers) == 2 &&
		math.Abs(lassRes.MomentLowerBound-0.25) < 1e-5 &&
		lassRes.HierarchyDualityGap < 1e-8

	allOK := cmRep.AllChecksPassed &&
		delRep.AllChecksPassed &&
		mcRep.Solved &&
		mcRep.CommonKnowledgeAchieved &&
		constCohom.ChainComplexExact &&
		constCohom.DimH0 == 2 &&
		constCohom.DimH1 == 0 &&
		mobiusCohom.DimH0 == 0 &&
		mobiusCohom.DimH1 == 1 &&
		!oracleRep.GloballyConsistent &&
		oracleRep.TotalDisagreementEnergy > 0 &&
		diffRes.MonotoneNonIncreasing &&
		jkoRes.FreeEnergyMonotone &&
		jkoRes.MassConservationMaxErr < 1e-11 &&
		jkoRes.StationaryGibbsL1Error < 0.08 &&
		maxSlowErr < 1e-10 &&
		lqrOK &&
		lassCertOK &&
		conserved

	return FrontierV140Report{
		Mode:                             mode,
		RunID:                            runID,
		Currency:                         ccy,
		CohesiveAxiomKAndComonadOK:       cmRep.AxiomKVerified && cmRep.ComonadLawsVerified,
		CohesiveDiaLaxMonadOK:            cmRep.DiaMonadVerified && cmRep.BoxToDiaVerified && cmRep.DiaElimNonModalRejected,
		CohesiveNonCollapseRefutedOK:     cmRep.NonCollapseRefuted,
		CohesiveModalUnivalenceOK:        cmRep.ModalUnivalenceVerified,
		CohesiveBoxPathEquivOK:           cmRep.BoxPathEquivVerified && cmRep.BoxPathRoundTripVerified,
		CohesiveAllChecksPassed:          cmRep.AllChecksPassed,
		DELMooreParadoxUnsuccessfulOK:    delRep.MooreParadox.UnsuccessfulUpdateVerified,
		DELMuddyAgents:                   nAgents,
		DELMuddyCount:                    kMuddy,
		DELMuddySurvivingWorlds:          mcRep.SurvivingWorldsPerRound,
		DELPrivateAndWiretapBMSOK:        delRep.PrivateAnnouncementVerified && delRep.WiretapAnnouncementVerified && delRep.BMSFactualPostconditionVerified,
		DELBisimulationOriginalWorlds:    delRep.BisimulationOriginalWorlds,
		DELBisimulationQuotientWorlds:    delRep.BisimulationQuotientWorlds,
		DELDynamicJustificationOK:        delRep.DynamicJustification.Verified,
		DELAllChecksPassed:               delRep.AllChecksPassed,
		SheafChainComplexExactOK:         constCohom.ChainComplexExact && constCohom.MaxDelta1Delta0Norm < 1e-12,
		SheafTwistedMobiusDimH0:          mobiusCohom.DimH0,
		SheafTwistedMobiusDimH1:          mobiusCohom.DimH1,
		SheafOracleVenues:                venues,
		SheafOracleDisagreement:          oracleRep.TotalDisagreementEnergy,
		SheafOracleEdgeFrustrations:      oracleRep.EdgeFrustrations,
		SheafOracleMaxPair:               oracleRep.MaxFrustratedSource + "->" + oracleRep.MaxFrustratedTarget,
		SheafDiffusionMonotoneOK:         diffRes.MonotoneNonIncreasing,
		JKOSupportGridX:                  gridX,
		JKOInitialDensity:                rho0,
		JKOMidDensity:                    jkoMid,
		JKOFinalDensity:                  jkoRes.FinalDensity,
		JKOGibbsEquilibrium:              jkoRes.StationaryGibbsDensity,
		JKOFreeEnergyMonotoneOK:          jkoRes.FreeEnergyMonotone,
		JKOMassConservationMaxErr:        jkoRes.MassConservationMaxErr,
		JKOStationaryGibbsL1Err:          jkoRes.StationaryGibbsL1Error,
		KoopmanLiftedDim:                 edmdModel.LiftedDim,
		KoopmanSpectralRadius:            edmdModel.SpectralRadius,
		KoopmanSlowManifoldMaxErr:        maxSlowErr,
		KoopmanPredictedTrajectory:       predTraj,
		KoopmanLQROpenLoopNorm:           openNorm,
		KoopmanLQRClosedLoopNorm:         closedNorm,
		KoopmanLQRStabilizedOK:           lqrOK,
		LasserreMomentLowerBound:         lassRes.MomentLowerBound,
		LasserreSOSLowerBound:            lassRes.SOSLowerBound,
		LasserreHierarchyDualityGap:      lassRes.HierarchyDualityGap,
		LasserreMomentRank:               lassRes.RankMd,
		LasserreFlatExtensionCertifiedOK: lassCertOK,
		LasserreExtractedMinimizers:      lassRes.ExtractedMinimizers,
		SheafLasserreJKOMarginRational:   ratMinor.RatString(),
		RequiredMarginMinor:              holdMinor,
		RequiredMarginMinorStr:           strconv.FormatInt(holdMinor, 10),
		SeedCashMinor:                    seedCashMinor,
		SeedCashMinorStr:                 strconv.FormatInt(seedCashMinor, 10),
		PostHoldCashMinor:                postCash,
		PostHoldCashMinorStr:             strconv.FormatInt(postCash, 10),
		LedgerConservationVerifiedOK:     conserved,
		AllTracksCertifiedOK:             allOK,
	}, nil
}
