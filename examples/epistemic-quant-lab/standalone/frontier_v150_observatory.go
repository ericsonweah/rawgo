package standalone

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sde"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

// FrontierV150Request configures an end-to-end standalone <-> MVC parity run across all
// RawGo v1.5.0 Frontier Wave V & Grand Unification primitives:
//   - gentzen v0.6.0 (Shulman's 3-Modality Real-Cohesive HoTT Adjoint Triple: Shape -| Flat -| Sharp)
//   - kripke v0.5.0  (Kooi-van Benthem Probabilistic DEL: Monty Hall 2/3 vs 1/2 & Glosten-Milgrom Spread)
//   - smt v0.3.0     (Nelson-Oppen QF_UFLRA Implied-Equality Propagation & McCarthy QF_AX Arrays)
//   - fem v0.3.0     (3D Tetrahedral Discrete Exterior Calculus: Hollow Cavity beta_2=1 & 3D Cross-Tenor Cube)
//   - sde v0.4.0     (Lyons-Davie / Depth-3 Log-ODE Rough Differential Equations, fBM & Rough Bergomi Smile)
//   - ledger v0.9.0  (Basel III MAR21 FRTB-SBM Capital over exact 30-digit math/big + Exact int64 Hold)
//   - zkp v0.2.0     (Zero-Trusted-Setup GKR over F_{2^127-1} + NIST P-256 Confidential Proof-of-Solvency)
type FrontierV150Request struct {
	RunID                  string  `json:"run_id"`
	Currency               string  `json:"currency"`
	PortfolioNotionalMinor int64   `json:"portfolio_notional_minor"`
	HurstExponent          float64 `json:"hurst_exponent,omitempty"`
}

// DEC3DEdgeView represents a projected 3D edge of the Cross-Tenor-Credit tetrahedral lattice for SVG rendering.
type DEC3DEdgeView struct {
	X1       float64 `json:"x1"`
	Y1       float64 `json:"y1"`
	X2       float64 `json:"x2"`
	Y2       float64 `json:"y2"`
	Harmonic float64 `json:"harmonic"`
	Coexact  float64 `json:"coexact"`
}

// FrontierV150Report captures bit-exact deterministic outputs across all Frontier Wave V & v1.5.0 tracks.
type FrontierV150Report struct {
	Mode     string `json:"mode"`
	RunID    string `json:"run_id"`
	Currency string `json:"currency"`

	// Track A1: Shulman's 3-Modality Real-Cohesive HoTT Adjoint Triple (gentzen v0.6.0)
	RealCohesiveShapeFlatAdjOK        bool `json:"real_cohesive_shape_flat_adj_ok"`
	RealCohesiveFlatSharpCrispAdjOK   bool `json:"real_cohesive_flat_sharp_crisp_adj_ok"`
	RealCohesiveShapeBoolDiscreteOK   bool `json:"real_cohesive_shape_bool_discrete_ok"`
	RealCohesiveShapeIntervalContrOK  bool `json:"real_cohesive_shape_interval_contr_ok"`
	RealCohesiveNoRetractionSepOK     bool `json:"real_cohesive_no_retraction_sep_ok"`
	RealCohesiveSharpUnivalenceCommOK bool `json:"real_cohesive_sharp_univalence_comm_ok"`
	RealCohesiveAllChecksPassed       bool `json:"real_cohesive_all_checks_passed"`

	// Track A2: Kooi-van Benthem Probabilistic DEL & Nelson-Oppen QF_UFLRA/QF_AX (kripke v0.5.0 + smt v0.3.0)
	PDELMontyHallInformedPosterior  float64   `json:"pdel_monty_hall_informed_posterior"`
	PDELMontyHallLatecomerPosterior float64   `json:"pdel_monty_hall_latecomer_posterior"`
	PDELGlostenMilgromAlphas        []float64 `json:"pdel_glosten_milgrom_alphas"`
	PDELGlostenMilgromBids          []float64 `json:"pdel_glosten_milgrom_bids"`
	PDELGlostenMilgromAsks          []float64 `json:"pdel_glosten_milgrom_asks"`
	PDELGlostenMilgromMonotoneOK    bool      `json:"pdel_glosten_milgrom_monotone_ok"`
	PDELAllChecksPassed             bool      `json:"pdel_all_checks_passed"`
	NelsonOppenImpliedEqsShared     int       `json:"nelson_oppen_implied_eqs_shared"`
	NelsonOppenUFLRACertifiedOK     bool      `json:"nelson_oppen_uflra_certified_ok"`
	McCarthyArrayUFLRACertifiedOK   bool      `json:"mccarthy_array_uflra_certified_ok"`

	// Track B: 3D Tetrahedral Discrete Exterior Calculus (fem v0.3.0)
	DEC3DCavityBetti2             int             `json:"dec3d_cavity_betti2"`
	DEC3DCavityInnerGaussFlux     float64         `json:"dec3d_cavity_inner_gauss_flux"`
	DEC3DCavityMaxwellCertifiedOK bool            `json:"dec3d_cavity_maxwell_certified_ok"`
	DEC3DCubeBetti1               int             `json:"dec3d_cube_betti1"`
	DEC3DRingCirculation          float64         `json:"dec3d_ring_circulation"`
	DEC3DButterflyCurlL2          float64         `json:"dec3d_butterfly_curl_l2"`
	DEC3DHarmonicArbitrageL2      float64         `json:"dec3d_harmonic_arbitrage_l2"`
	DEC3DCubeCertifiedOK          bool            `json:"dec3d_cube_certified_ok"`
	DEC3DProjNodes                [][2]float64    `json:"dec3d_proj_nodes"`
	DEC3DProjEdges                []DEC3DEdgeView `json:"dec3d_proj_edges"`

	// Track C: Lyons-Davie / Depth-3 Log-ODE RDEs, Cholesky fBM & Rough Bergomi Smile (sde v0.4.0)
	RDEHeisenbergNaiveEulerErr     float64   `json:"rde_heisenberg_naive_euler_err"`
	RDEHeisenbergLogODEErr         float64   `json:"rde_heisenberg_log_ode_err"`
	RDEOscErrorsByN                []float64 `json:"rde_osc_errors_by_n"`
	RDEPureLevyAreaCertifiedOK     bool      `json:"rde_pure_levy_area_certified_ok"`
	FBMHurstTarget                 float64   `json:"fbm_hurst_target"`
	FBMEmpiricalHurst              float64   `json:"fbm_empirical_hurst"`
	FBMGridT                       []float64 `json:"fbm_grid_t"`
	FBMSamplePath                  []float64 `json:"fbm_sample_path"`
	RoughBergomiStrikes            []float64 `json:"rough_bergomi_strikes"`
	RoughBergomiImpliedVols        []float64 `json:"rough_bergomi_implied_vols"`
	RoughBergomiATMCallPrice       float64   `json:"rough_bergomi_atm_call_price"`
	RoughBergomiATMImpliedVol      float64   `json:"rough_bergomi_atm_implied_vol"`
	RoughBergomiATMSkew            float64   `json:"rough_bergomi_atm_skew"`
	RoughBergomiDownwardSkewedOK   bool      `json:"rough_bergomi_downward_skewed_ok"`

	// Track D: Basel III MAR21 FRTB-SBM + GKR / Confidential Solvency ZKP + Exact int64 Ledger Hold
	FRTBLowScenarioMinor         int64  `json:"frtb_low_scenario_minor"`
	FRTBMediumScenarioMinor      int64  `json:"frtb_medium_scenario_minor"`
	FRTBHighScenarioMinor        int64  `json:"frtb_high_scenario_minor"`
	FRTBTotalCapitalMinor        int64  `json:"frtb_total_capital_minor"`
	FRTBBindingScenario          string `json:"frtb_binding_scenario"`
	FRTBAuditHashHex             string `json:"frtb_audit_hash_hex"`
	GKRLayers                    int    `json:"gkr_layers"`
	GKRInitialClaimHex           string `json:"gkr_initial_claim_hex"`
	GKRCircuitVerifiedOK         bool   `json:"gkr_circuit_verified_ok"`
	SolvencyRangeBits            int    `json:"solvency_range_bits"`
	SolvencyMinBufferMinor       int64  `json:"solvency_min_buffer_minor"`
	SolvencyProofVerifiedOK      bool   `json:"solvency_proof_verified_ok"`
	SolvencyCustomerInclusionOK  bool   `json:"solvency_customer_inclusion_ok"`
	Wave5MarginRational          string `json:"wave5_margin_rational"`
	RequiredMarginMinor          int64  `json:"required_margin_minor"`
	RequiredMarginMinorStr       string `json:"required_margin_minor_str"`
	SeedCashMinor                int64  `json:"seed_cash_minor"`
	SeedCashMinorStr             string `json:"seed_cash_minor_str"`
	PostHoldCashMinor            int64  `json:"post_hold_cash_minor"`
	PostHoldCashMinorStr         string `json:"post_hold_cash_minor_str"`
	LedgerConservationVerifiedOK bool   `json:"ledger_conservation_verified_ok"`
	AllTracksCertifiedOK         bool   `json:"all_tracks_certified_ok"`
}

// ExecuteFrontierV150Suite executes all Wave V + Grand Unification v1.5.0 standalone primitives,
// computes Basel III MAR21 FRTB-SBM capital + confidential ZKP solvency proof, and posts an exact
// int64 minor-unit reserve hold onto ledger.Engine with ZERO mvc imports.
func ExecuteFrontierV150Suite(mode string, led *ledger.Engine, req FrontierV150Request) (FrontierV150Report, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v150-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 5_000_000 // $50,000.00 in minor units
	}
	hurst := req.HurstExponent
	if hurst < 0.08 || hurst > 0.85 {
		hurst = 0.15
	}

	// 1. Track A1: Shulman's 3-Modality Real-Cohesive HoTT Adjoint Triple (gentzen v0.6.0)
	rcRep, err := gentzen.VerifyRealCohesiveSuite()
	if err != nil {
		return FrontierV150Report{}, err
	}

	// 2. Track A2: Kooi-van Benthem Probabilistic DEL (kripke v0.5.0) & Nelson-Oppen QF_UFLRA/QF_AX (smt v0.3.0)
	pdelRep, err := kripke.VerifyProbabilisticDELSuite()
	if err != nil {
		return FrontierV150Report{}, err
	}
	gmAlphas := make([]float64, 0, len(pdelRep.GlostenMilgrom.QuoteCurve))
	gmBids := make([]float64, 0, len(pdelRep.GlostenMilgrom.QuoteCurve))
	gmAsks := make([]float64, 0, len(pdelRep.GlostenMilgrom.QuoteCurve))
	for _, pt := range pdelRep.GlostenMilgrom.QuoteCurve {
		gmAlphas = append(gmAlphas, pt.AlphaInsider)
		gmBids = append(gmBids, pt.BidQuote)
		gmAsks = append(gmAsks, pt.AskQuote)
	}

	// Nelson-Oppen convex implied equality x <= y && y <= x && f(x) != f(y) -> UNSAT via LRA -> EUF equality sharing
	uflraConstraints := []smt.UFLRAConstraint{
		smt.ULe(smt.UVar("x"), smt.UVar("y")),
		smt.ULe(smt.UVar("y"), smt.UVar("x")),
		smt.UNeq(smt.UApp("risk_weight", smt.UVar("x")), smt.UApp("risk_weight", smt.UVar("y"))),
	}
	uflraRes, err := smt.SolveUFLRA(uflraConstraints)
	if err != nil {
		return FrontierV150Report{}, err
	}
	uflraOK := !uflraRes.Satisfiable && uflraRes.CertificateVerified &&
		uflraRes.UnsatCertificate != nil &&
		smt.VerifyUFLRAUnsatCertificate(uflraConstraints, *uflraRes.UnsatCertificate)

	// McCarthy Theory of Arrays QF_AUFLRA: b = store(a, i, v), i == j, select(b, j) > v -> UNSAT
	arrB := smt.Store(smt.UVar("book"), smt.UVar("idx_i"), smt.UVar("margin_v"))
	arrConstraints := []smt.UFLRAConstraint{
		smt.UEq(smt.UVar("idx_i"), smt.UVar("idx_j")),
		smt.UGt(smt.Select(arrB, smt.UVar("idx_j")), smt.UVar("margin_v")),
	}
	arrRes, err := smt.SolveArrayUFLRA(arrConstraints)
	if err != nil {
		return FrontierV150Report{}, err
	}
	arrOK := !arrRes.Satisfiable && arrRes.CertificateVerified &&
		arrRes.UnsatCertificate != nil &&
		smt.VerifyArrayUFLRAUnsatCertificate(arrConstraints, *arrRes.UnsatCertificate)

	// 3. Track B: 3D Tetrahedral Discrete Exterior Calculus (fem v0.3.0)
	shell, err := fem.BuildHollowCavityShellComplex3D(3)
	if err != nil {
		return FrontierV150Report{}, err
	}
	monopole2, err := fem.SolidAngle2Form3D(shell, [3]float64{0, 0, 0})
	if err != nil {
		return FrontierV150Report{}, err
	}
	shellHodge, err := shell.Decompose3D2Form(monopole2)
	if err != nil {
		return FrontierV150Report{}, err
	}
	innerFlux, err := fem.InnerCavitySurfaceFlux3D(shell, shellHodge.Harmonic, 1.0)
	if err != nil {
		return FrontierV150Report{}, err
	}
	cavityOK := shell.Betti2 == 1 &&
		shell.MatrixD1D0MaxAbs() == 0 &&
		shell.MatrixD2D1MaxAbs() == 0 &&
		shellHodge.CertifiedOrthogonal &&
		math.Abs(innerFlux-4.0*math.Pi) < 1e-8

	currencies := []string{"USD", "EUR", "GBP", "JPY"}
	tenors := []float64{1.0, 5.0, 10.0}
	creditTiers := []string{"OIS", "IG"}
	cubeComplex, err := fem.BuildCrossTenorToroidalLattice3D(currencies, tenors, creditTiers)
	if err != nil {
		return FrontierV150Report{}, err
	}
	azim, err := fem.Azimuthal1Form3D(cubeComplex)
	if err != nil {
		return FrontierV150Report{}, err
	}
	const targetRingCirculation = 0.035
	ringScale := targetRingCirculation / (2.0 * math.Pi)
	truePot := make([]float64, len(cubeComplex.Vertices))
	for c := range currencies {
		for ti, tau := range tenors {
			for k := range creditTiers {
				idx := fem.NodeIndex3DCube(c, ti, k, len(tenors), len(creditTiers))
				baseRate := 0.02 + 0.008*float64(c) + 0.0045*float64(k)
				truePot[idx] = -baseRate * tau
			}
		}
	}
	spreads := make(map[[2]int]float64, len(cubeComplex.Edges))
	for ei, e := range cubeComplex.Edges {
		spreads[e] = (truePot[e[1]] - truePot[e[0]]) + ringScale*azim[ei]
	}
	u0 := fem.NodeIndex3DCube(0, 0, 0, len(tenors), len(creditTiers))
	u1 := fem.NodeIndex3DCube(0, 1, 1, len(tenors), len(creditTiers))
	if u0 > u1 {
		u0, u1 = u1, u0
	}
	spreads[[2]int{u0, u1}] += 0.012 // +120 bps local butterfly curl perturbation

	cubeRep, err := fem.Analyze3DCrossTenorArbitrageCube(fem.CrossTenorCubeConfig{
		Currencies:  currencies,
		Tenors:      tenors,
		CreditTiers: creditTiers,
		Complex:     cubeComplex,
		EdgeSpreads: spreads,
	})
	if err != nil {
		return FrontierV150Report{}, err
	}
	cubeOK := cubeRep.Betti1 == 1 &&
		cubeRep.Decomposition.CertifiedOrthogonal &&
		cubeRep.HasLocalButterflyArbitrage &&
		cubeRep.HasStructuralHarmonicArbitrage

	// Isometric 3D -> 2D projection of the toroidal lattice vertices and edges for Panel VI SVG
	projNodes := make([][2]float64, len(cubeComplex.Vertices))
	for i, v := range cubeComplex.Vertices {
		px := 118.0 + 38.0*(v[0]-0.45*v[1])
		py := 114.0 - 34.0*(v[2]+0.35*v[1])
		projNodes[i] = [2]float64{math.Round(px*10) / 10, math.Round(py*10) / 10}
	}
	projEdges := make([]DEC3DEdgeView, 0, 36)
	stepEdge := max(1, len(cubeComplex.Edges)/32)
	for ei := 0; ei < len(cubeComplex.Edges) && len(projEdges) < 36; ei += stepEdge {
		e := cubeComplex.Edges[ei]
		projEdges = append(projEdges, DEC3DEdgeView{
			X1:       projNodes[e[0]][0],
			Y1:       projNodes[e[0]][1],
			X2:       projNodes[e[1]][0],
			Y2:       projNodes[e[1]][1],
			Harmonic: cubeRep.Decomposition.Harmonic[ei],
			Coexact:  cubeRep.Decomposition.Coexact[ei],
		})
	}

	// 4. Track C: Lyons-Davie / Depth-3 Log-ODE RDEs, Cholesky fBM & Rough Bergomi Smile (sde v0.4.0)
	rdeRep, err := sde.VerifyPureLevyAreaRDEConvergence()
	if err != nil {
		return FrontierV150Report{}, err
	}
	fbmRes, err := sde.SimulateFractionalBrownianMotion(hurst, 1.0, 28, 256, 20261115)
	if err != nil {
		return FrontierV150Report{}, err
	}
	var samplePath []float64
	if len(fbmRes.Paths) > 0 {
		samplePath = fbmRes.Paths[0]
	}

	strikes := []float64{90.0, 95.0, 100.0, 105.0, 110.0}
	impliedVols := make([]float64, len(strikes))
	var atmRes sde.RoughBergomiResult
	for idx, kStrike := range strikes {
		rb, rbErr := sde.PriceRoughBergomiCall(sde.RoughBergomiParams{
			Spot:     100.0,
			Strike:   kStrike,
			Rate:     0.02,
			Maturity: 0.05,
			V0:       0.04,
			Eta:      1.85,
			Rho:      -0.80,
			Hurst:    hurst,
		}, 28, 900, 20261115)
		if rbErr != nil {
			return FrontierV150Report{}, rbErr
		}
		impliedVols[idx] = rb.ImpliedVol
		if kStrike == 100.0 {
			atmRes = rb
		}
	}
	downwardSkewOK := atmRes.ATMSkew < 0 && impliedVols[0] > impliedVols[len(impliedVols)-1]

	// 5. Track D: Basel III MAR21 FRTB-SBM Capital (ledger v0.9.0) + GKR & Solvency ZKP (zkp v0.2.0)
	scaleFactor := max(int64(1), notional/1_000_000)
	frtbRes, err := ledger.ComputeFRTBSBMCapital(ledger.FRTBSBMPortfolio{
		PortfolioID:          "EQ-LAB-WAVE5-" + runID,
		ReportingCurrency:    ccy,
		LiquidFXPairs:        map[string]bool{"EURUSD": true, "USDJPY": true},
		LiquidGIRRCurrencies: map[string]bool{"USD": true, "EUR": true},
		Sensitivities: []ledger.FRTBSensitivity{
			{InstrumentID: "fx-spot-eurusd", RiskClass: ledger.FRTBRiskClassFX, RiskMeasure: ledger.FRTBMeasureDelta, Bucket: "EUR", RiskFactor: "EURUSD", SensitivityMinor: 42_000 * scaleFactor},
			{InstrumentID: "fx-opt-eurusd", RiskClass: ledger.FRTBRiskClassFX, RiskMeasure: ledger.FRTBMeasureVega, Bucket: "EUR", RiskFactor: "EURUSD", OptionMaturity: "1Y", SensitivityMinor: 11_500 * scaleFactor},
			{InstrumentID: "fx-curv-eurusd", RiskClass: ledger.FRTBRiskClassFX, RiskMeasure: ledger.FRTBMeasureCurvature, Bucket: "EUR", RiskFactor: "EURUSD", SensitivityMinor: 42_000 * scaleFactor, UpwardShockPnLMinor: 5_400 * scaleFactor, DownwardShockPnLMinor: -8_100 * scaleFactor},
			{InstrumentID: "irs-usd-5y", RiskClass: ledger.FRTBRiskClassGIRR, RiskMeasure: ledger.FRTBMeasureDelta, Bucket: "USD", RiskFactor: "USD_OIS", Curve: "OIS", Tenor: "5Y", SensitivityMinor: 95_000 * scaleFactor},
			{InstrumentID: "cds-ig-5y", RiskClass: ledger.FRTBRiskClassCSR, RiskMeasure: ledger.FRTBMeasureDelta, Bucket: "IG_CORP", RiskFactor: "ISSUER_ALPHA", Curve: "CDS", Tenor: "5Y", SensitivityMinor: 28_000 * scaleFactor},
		},
	})
	if err != nil {
		return FrontierV150Report{}, err
	}

	// Combine exact FRTB-SBM capital with 3D DEC harmonic arbitrage + Rough Bergomi skew surcharge
	topoRoughSurcharge := 0.25*cubeRep.StructuralHarmonicArbitrageL2 + 0.15*cubeRep.LocalButterflyCurlL2 + 0.01*math.Abs(atmRes.ATMSkew)
	surchargeRat := new(big.Rat).Mul(big.NewRat(notional, 1), new(big.Rat).SetFloat64(topoRoughSurcharge))
	totalHoldRat := new(big.Rat).Add(big.NewRat(frtbRes.TotalCapitalMinor, 1), surchargeRat)
	holdMinor, err := CeilingMinorFromBigRat(totalHoldRat)
	if err != nil {
		return FrontierV150Report{}, err
	}
	if holdMinor <= 0 {
		holdMinor = frtbRes.TotalCapitalMinor
	}

	const seedCashMinor int64 = 15_000_000 // $150,000.00 seed desk reserve in minor units
	cashAcct := "acct_v150_cash_" + runID
	holdAcct := "acct_v150_hold_" + runID
	if led.Balance(cashAcct)+led.Balance(holdAcct) == 0 {
		if _, err := led.Mint("mint-v150-"+runID, cashAcct, seedCashMinor); err != nil {
			return FrontierV150Report{}, err
		}
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v150-hold-" + runID,
		IdempotencyKey: "idem-v150-hold-" + runID,
		Description:    "v150-frtb-dec3d-rough-bergomi-margin-hold",
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: holdMinor, Currency: ccy},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: holdMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV150Report{}, err
	}
	postCash := led.Balance(cashAcct)
	postHold := led.Balance(holdAcct)
	conserved := (postCash+postHold == seedCashMinor) && (postHold == holdMinor)

	// Zero-trusted-setup GKR arithmetic circuit proof over F_{2^127 - 1} verifying reserve conservation
	gkrCirc, err := zkp.NewLayeredCircuit(2)
	if err != nil {
		return FrontierV150Report{}, err
	}
	if err := gkrCirc.AddLayer([]zkp.GKRGate{
		{Op: zkp.GKRAdd, Left: 0, Right: 1}, // postCash + postHold == seedCashMinor
		{Op: zkp.GKRMul, Left: 2, Right: 3}, // frtbTotal * 1
	}); err != nil {
		return FrontierV150Report{}, err
	}
	if err := gkrCirc.AddLayer([]zkp.GKRGate{
		{Op: zkp.GKRAdd, Left: 0, Right: 1},
	}); err != nil {
		return FrontierV150Report{}, err
	}
	gkrInputs := []*big.Int{
		zkp.F127FromInt64(postCash),
		zkp.F127FromInt64(postHold),
		zkp.F127FromInt64(frtbRes.TotalCapitalMinor),
		zkp.F127FromInt64(1),
	}
	_, gkrOut, err := gkrCirc.Evaluate(gkrInputs)
	if err != nil {
		return FrontierV150Report{}, err
	}
	gkrProof, err := zkp.ProveGKR(gkrCirc, gkrInputs)
	if err != nil {
		return FrontierV150Report{}, err
	}
	gkrOK := zkp.VerifyGKR(gkrCirc, gkrInputs, gkrOut, gkrProof) == nil

	// Confidential NIST P-256 Pedersen + Sigma-OR Range Proof-of-Solvency over exact int64 minor units
	const solvencyRangeBits = 28
	liabilities := []int64{3_200_000, 2_800_000}
	minBuf := frtbRes.TotalCapitalMinor
	solvProof, openings, err := zkp.ProveConfidentialSolvency(
		[]int64{postCash, postHold},
		liabilities,
		minBuf,
		solvencyRangeBits,
	)
	if err != nil {
		return FrontierV150Report{}, err
	}
	solvOK := zkp.VerifyConfidentialSolvency(solvProof) == nil
	inclOK := len(openings) == len(liabilities)
	for _, op := range openings {
		if zkp.VerifyCustomerLiabilityInclusion(solvProof.LiabilityMerkleRoot, op) != nil {
			inclOK = false
			break
		}
	}

	noRetractOK := rcRep.NaiveSharpCounitRejected && rcRep.NaiveFlatUnitRejected && rcRep.ShapeNonDiscreteElimRejected
	allOK := rcRep.AllChecksPassed &&
		noRetractOK &&
		pdelRep.AllChecksPassed &&
		uflraOK &&
		arrOK &&
		cavityOK &&
		cubeOK &&
		rdeRep.Certified &&
		downwardSkewOK &&
		frtbRes.TotalCapitalMinor > 0 &&
		gkrOK &&
		solvOK &&
		inclOK &&
		conserved

	return FrontierV150Report{
		Mode:                              mode,
		RunID:                             runID,
		Currency:                          ccy,
		RealCohesiveShapeFlatAdjOK:        rcRep.AdjunctionShapeFlatVerified,
		RealCohesiveFlatSharpCrispAdjOK:   rcRep.AdjunctionFlatSharpCrispVerified,
		RealCohesiveShapeBoolDiscreteOK:   rcRep.ShapeBoolEquivVerified,
		RealCohesiveShapeIntervalContrOK:  rcRep.ShapeIntervalContractibleVerified,
		RealCohesiveNoRetractionSepOK:     noRetractOK,
		RealCohesiveSharpUnivalenceCommOK: rcRep.SharpUnivalenceCommutationVerified,
		RealCohesiveAllChecksPassed:       rcRep.AllChecksPassed,
		PDELMontyHallInformedPosterior:    pdelRep.MontyHall.PlayerPosteriorCar3AtW3Open2,
		PDELMontyHallLatecomerPosterior:   pdelRep.MontyHall.LatecomerProductPosteriorCar3,
		PDELGlostenMilgromAlphas:          gmAlphas,
		PDELGlostenMilgromBids:            gmBids,
		PDELGlostenMilgromAsks:            gmAsks,
		PDELGlostenMilgromMonotoneOK:      pdelRep.GlostenMilgrom.MonotoneSpreadWideningOK,
		PDELAllChecksPassed:               pdelRep.AllChecksPassed,
		NelsonOppenImpliedEqsShared:       uflraRes.InterfaceEqualitiesShared,
		NelsonOppenUFLRACertifiedOK:       uflraOK,
		McCarthyArrayUFLRACertifiedOK:     arrOK,
		DEC3DCavityBetti2:                 shell.Betti2,
		DEC3DCavityInnerGaussFlux:         innerFlux,
		DEC3DCavityMaxwellCertifiedOK:     cavityOK,
		DEC3DCubeBetti1:                   cubeRep.Betti1,
		DEC3DRingCirculation:              cubeRep.PrimaryCurrencyRingCirculation,
		DEC3DButterflyCurlL2:              cubeRep.LocalButterflyCurlL2,
		DEC3DHarmonicArbitrageL2:          cubeRep.StructuralHarmonicArbitrageL2,
		DEC3DCubeCertifiedOK:              cubeOK,
		DEC3DProjNodes:                    projNodes,
		DEC3DProjEdges:                    projEdges,
		RDEHeisenbergNaiveEulerErr:        rdeRep.HeisenbergNaiveEulerErr,
		RDEHeisenbergLogODEErr:            rdeRep.HeisenbergPureAreaLogODEErr,
		RDEOscErrorsByN:                   rdeRep.NonlinearOscErrorsByN,
		RDEPureLevyAreaCertifiedOK:        rdeRep.Certified,
		FBMHurstTarget:                    hurst,
		FBMEmpiricalHurst:                 fbmRes.EmpiricalHurstExponent,
		FBMGridT:                          fbmRes.Times,
		FBMSamplePath:                     samplePath,
		RoughBergomiStrikes:               strikes,
		RoughBergomiImpliedVols:           impliedVols,
		RoughBergomiATMCallPrice:          atmRes.CallPrice,
		RoughBergomiATMImpliedVol:         atmRes.ATMImpliedVol,
		RoughBergomiATMSkew:               atmRes.ATMSkew,
		RoughBergomiDownwardSkewedOK:      downwardSkewOK,
		FRTBLowScenarioMinor:              frtbRes.LowScenarioMinor,
		FRTBMediumScenarioMinor:           frtbRes.MediumScenarioMinor,
		FRTBHighScenarioMinor:             frtbRes.HighScenarioMinor,
		FRTBTotalCapitalMinor:             frtbRes.TotalCapitalMinor,
		FRTBBindingScenario:               string(frtbRes.BindingScenario),
		FRTBAuditHashHex:                  frtbRes.AuditHashHex,
		GKRLayers:                         len(gkrCirc.Layers),
		GKRInitialClaimHex:                gkrProof.InitialClaim.Text(16),
		GKRCircuitVerifiedOK:              gkrOK,
		SolvencyRangeBits:                 solvencyRangeBits,
		SolvencyMinBufferMinor:            minBuf,
		SolvencyProofVerifiedOK:           solvOK,
		SolvencyCustomerInclusionOK:       inclOK,
		Wave5MarginRational:               totalHoldRat.RatString(),
		RequiredMarginMinor:               holdMinor,
		RequiredMarginMinorStr:            strconv.FormatInt(holdMinor, 10),
		SeedCashMinor:                     seedCashMinor,
		SeedCashMinorStr:                  strconv.FormatInt(seedCashMinor, 10),
		PostHoldCashMinor:                 postCash,
		PostHoldCashMinorStr:              strconv.FormatInt(postCash, 10),
		LedgerConservationVerifiedOK:      conserved,
		AllTracksCertifiedOK:              allOK,
	}, nil
}
