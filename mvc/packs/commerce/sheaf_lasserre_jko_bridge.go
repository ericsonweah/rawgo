package commerce

import (
	"math"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// SheafLasserreJKOMarginRequest configures Hansen-Ghrist Multi-Oracle Cellular Sheaf
// Consensus Obstruction diagnostics, Lasserre Moment-SOS Dual Hierarchy multi-minimizer
// global polynomial stress optimization, Jordan-Kinderlehrer-Otto (JKO) Wasserstein-2
// loss-density relaxation, and exact math/big.Rat -> int64 minor-unit ledger reserve holding.
type SheafLasserreJKOMarginRequest struct {
	TxID                   string  `json:"tx_id"`
	IdempotencyKey         string  `json:"idempotency_key,omitempty"`
	Currency               string  `json:"currency"`
	SourceAccountID        string  `json:"source_account_id"`
	MarginHoldAccountID    string  `json:"margin_hold_account_id,omitempty"`
	PortfolioNotionalMinor int64   `json:"portfolio_notional_minor"`
	OracleCycleDiscrepancy float64 `json:"oracle_cycle_discrepancy,omitempty"`
	JKODiffusionD          float64 `json:"jko_diffusion_d,omitempty"`
	JKOSteps               int     `json:"jko_steps,omitempty"`
}

// SheafLasserreJKOMarginResult reports cellular sheaf H^0/H^1 consensus obstructions,
// Lasserre Moment-SOS Rank-2 global minimizer extraction, JKO Wasserstein-2 free-energy
// dissipation, and the atomic double-entry ledger collateral hold.
type SheafLasserreJKOMarginResult struct {
	Currency                        string       `json:"currency"`
	PortfolioNotionalMinor          int64        `json:"portfolio_notional_minor"`
	OracleNumVenues                 int          `json:"oracle_num_venues"`
	OracleGloballyConsistent        bool         `json:"oracle_globally_consistent"`
	OracleDisagreementEnergy        float64      `json:"oracle_disagreement_energy"`
	OracleMaxEdgeFrustration        float64      `json:"oracle_max_edge_frustration"`
	OracleMaxFrustratedPair         string       `json:"oracle_max_frustrated_pair"`
	TwistedMobiusDimH0              int          `json:"twisted_mobius_dim_h0"`
	TwistedMobiusDimH1              int          `json:"twisted_mobius_dim_h1"`
	LasserreMomentLowerBound        float64      `json:"lasserre_moment_lower_bound"`
	LasserreSOSLowerBound           float64      `json:"lasserre_sos_lower_bound"`
	LasserreHierarchyDualityGap     float64      `json:"lasserre_hierarchy_duality_gap"`
	LasserreMomentRank              int          `json:"lasserre_moment_rank"`
	LasserreFlatExtensionCertified  bool         `json:"lasserre_flat_extension_certified"`
	LasserreExtractedMinimizers     [][]float64  `json:"lasserre_extracted_minimizers"`
	JKOFreeEnergyInitial            float64      `json:"jko_free_energy_initial"`
	JKOFreeEnergyFinal              float64      `json:"jko_free_energy_final"`
	JKOFreeEnergyMonotone           bool         `json:"jko_free_energy_monotone"`
	JKOMassConservationMaxErr       float64      `json:"jko_mass_conservation_max_err"`
	JKOStationaryGibbsL1Error       float64      `json:"jko_stationary_gibbs_l1_error"`
	EffectiveRegimeRiskRate         float64      `json:"effective_regime_risk_rate"`
	RequiredMarginMinor             int64        `json:"required_margin_minor"`
	ExactMinorRational              string       `json:"exact_minor_rational"`
	TxID                            string       `json:"tx_id"`
	StateRoot                       string       `json:"state_root"`
	PostHoldSourceBalance           int64        `json:"post_hold_source_balance"`
	PostHoldMarginBalance           int64        `json:"post_hold_margin_balance"`
}

// EvaluateSheafLasserreJKOMarginHold diagnoses cross-venue cellular sheaf obstructions,
// solves an Order-2 Lasserre Moment-SOS hierarchy extracting Rank-2 coupled global minimizers,
// evolves a discrete JKO Wasserstein-2 Fokker-Planck density flow, and posts an exact
// directional-ceiling (+Inf) int64 minor-unit collateral hold onto ledger.Engine.
func EvaluateSheafLasserreJKOMarginHold(eng *ledger.Engine, req SheafLasserreJKOMarginRequest) (SheafLasserreJKOMarginResult, error) {
	if eng == nil || req.PortfolioNotionalMinor <= 0 || strings.TrimSpace(req.SourceAccountID) == "" || strings.TrimSpace(req.TxID) == "" {
		return SheafLasserreJKOMarginResult{}, ErrInvalidQuantBridgeInput
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}

	disc := req.OracleCycleDiscrepancy
	if !(disc > 0) {
		disc = 0.048
	}
	diffD := req.JKODiffusionD
	if !(diffD > 0) {
		diffD = 0.30
	}
	jkoSteps := req.JKOSteps
	if jkoSteps < 4 || jkoSteps > 40 {
		jkoSteps = 12
	}

	// 1. Cross-venue Cellular Sheaf consensus obstruction across 4 derivatives venues
	venues := []string{"CME", "LSE", "EUREX", "SGX"}
	oracleRep, err := tda.AnalyzeMultiOracleConsensusSheaf(tda.MultiOracleSheafSpec{
		Venues: venues,
		Quotes: []tda.SheafQuoteEdge{
			{SourceVenue: "CME", TargetVenue: "LSE", LogBasis: 0.015, Weight: 1.0},
			{SourceVenue: "LSE", TargetVenue: "EUREX", LogBasis: -0.008, Weight: 1.0},
			{SourceVenue: "EUREX", TargetVenue: "SGX", LogBasis: 0.012, Weight: 1.0},
			{SourceVenue: "SGX", TargetVenue: "CME", LogBasis: -0.019 + disc, Weight: 1.0},
		},
		ClampedOracles: map[string]float64{"CME": 1.0},
		Tolerance:      1e-9,
	})
	if err != nil {
		return SheafLasserreJKOMarginResult{}, err
	}

	mobiusSheaf, err := tda.NewTwistedSignCycleSheaf(4, 3)
	if err != nil {
		return SheafLasserreJKOMarginResult{}, err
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
		return SheafLasserreJKOMarginResult{}, err
	}

	// 2. Order-2 Lasserre Moment-SOS Hierarchy on coupled 2-factor double-well stress polynomial:
	//    p(x1, x2) = (x1^2 - 1)^2 + (x2 - 0.5*x1)^2 + 0.25
	//              = 1.25 - 1.75*x1^2 - x1*x2 + x2^2 + x1^4
	//    Attains exact global minimum p* = 0.25 at TWO symmetric Rank-2 minimizers:
	//    (-1.0, -0.5) and (+1.0, +0.5).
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
		return SheafLasserreJKOMarginResult{}, err
	}

	// 3. JKO Variational Wasserstein-2 Fokker-Planck relaxation on a 15-point stress grid [-1.4, 1.4]
	const nGrid = 15
	pts := make([][]float64, nGrid)
	pot := make([]float64, nGrid)
	rho0 := make([]float64, nGrid)
	var sumRho0 float64
	for i := 0; i < nGrid; i++ {
		x := -1.4 + 2.8*float64(i)/float64(nGrid-1)
		pts[i] = []float64{x}
		pot[i] = 0.5 * x * x
		// Stressed initial density shifted toward tail loss x ~ +0.85
		w := math.Exp(-((x - 0.85) * (x - 0.85)) / 0.18)
		rho0[i] = w
		sumRho0 += w
	}
	for i := range rho0 {
		rho0[i] /= sumRho0
	}
	jkoRes, err := sinkhorn.SolveJKOWassersteinFlow(sinkhorn.JKOFlowRequest{
		Points:         pts,
		InitialDensity: rho0,
		Potential:      pot,
		DiffusionD:     diffD,
		Tau:            0.10,
		NumSteps:       jkoSteps,
		Epsilon:        0.05,
		Tolerance:      1e-10,
	})
	if err != nil {
		return SheafLasserreJKOMarginResult{}, err
	}

	// Compute JKO terminal second moment for risk scaling
	var tailSecondMoment float64
	for i, p := range pts {
		tailSecondMoment += jkoRes.FinalDensity[i] * p[0] * p[0]
	}
	lassBuffer := 0.012 / (1.0 + math.Max(0.0, lassRes.SOSLowerBound))
	effectiveRisk := 0.042 +
		0.45*math.Sqrt(math.Max(0.0, oracleRep.TotalDisagreementEnergy)) +
		0.035*tailSecondMoment +
		lassBuffer

	reqMarginMinor, exactRatStr, err := ComputeConservativeRiskRateHoldMinor(req.PortfolioNotionalMinor, effectiveRisk, ccy)
	if err != nil {
		return SheafLasserreJKOMarginResult{}, err
	}
	if reqMarginMinor <= 0 {
		reqMarginMinor = 1
	}

	holdAcct := strings.TrimSpace(req.MarginHoldAccountID)
	if holdAcct == "" {
		holdAcct = ledger.FXCSAMarginHeldAccountID(ccy)
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = req.TxID
	}

	tx, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           req.TxID,
		IdempotencyKey: idemKey,
		Description:    "quant-sheaf-lasserre-jko-margin-hold",
		Metadata: map[string]string{
			"exact_minor_rational": exactRatStr,
			"rounding_mode":        "ceiling_positive_infinity",
		},
		Postings: []ledger.Posting{
			{AccountID: req.SourceAccountID, Type: ledger.EntryDebit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "sheaf-lasserre-jko-reserve-debit"},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "sheaf-lasserre-jko-segregated-hold"},
		},
	})
	if err != nil {
		return SheafLasserreJKOMarginResult{}, err
	}

	feInit := 0.0
	feFinal := 0.0
	if len(jkoRes.FreeEnergyTrace) > 0 {
		feInit = jkoRes.FreeEnergyTrace[0]
		feFinal = jkoRes.FreeEnergyTrace[len(jkoRes.FreeEnergyTrace)-1]
	}

	return SheafLasserreJKOMarginResult{
		Currency:                       ccy,
		PortfolioNotionalMinor:         req.PortfolioNotionalMinor,
		OracleNumVenues:                oracleRep.NumVenues,
		OracleGloballyConsistent:       oracleRep.GloballyConsistent,
		OracleDisagreementEnergy:       oracleRep.TotalDisagreementEnergy,
		OracleMaxEdgeFrustration:       oracleRep.MaxEdgeFrustration,
		OracleMaxFrustratedPair:        oracleRep.MaxFrustratedSource + "->" + oracleRep.MaxFrustratedTarget,
		TwistedMobiusDimH0:             mobiusCohom.DimH0,
		TwistedMobiusDimH1:             mobiusCohom.DimH1,
		LasserreMomentLowerBound:       lassRes.MomentLowerBound,
		LasserreSOSLowerBound:          lassRes.SOSLowerBound,
		LasserreHierarchyDualityGap:    lassRes.HierarchyDualityGap,
		LasserreMomentRank:             lassRes.RankMd,
		LasserreFlatExtensionCertified: lassRes.FlatExtensionCertified && lassRes.GlobalOptimalityCertified,
		LasserreExtractedMinimizers:    lassRes.ExtractedMinimizers,
		JKOFreeEnergyInitial:           feInit,
		JKOFreeEnergyFinal:             feFinal,
		JKOFreeEnergyMonotone:          jkoRes.FreeEnergyMonotone,
		JKOMassConservationMaxErr:      jkoRes.MassConservationMaxErr,
		JKOStationaryGibbsL1Error:      jkoRes.StationaryGibbsL1Error,
		EffectiveRegimeRiskRate:        effectiveRisk,
		RequiredMarginMinor:            reqMarginMinor,
		ExactMinorRational:             exactRatStr,
		TxID:                           tx.TxID,
		StateRoot:                      tx.StateRoot,
		PostHoldSourceBalance:          eng.Balance(req.SourceAccountID),
		PostHoldMarginBalance:          eng.Balance(holdAcct),
	}, nil
}
