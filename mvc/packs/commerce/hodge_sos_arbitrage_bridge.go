package commerce

import (
	"math"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/sde"
)

// HodgeSOSMarginRequest configures Simplicial DEC Hodge-Helmholtz FX arbitrage decomposition,
// Parrilo-Lasserre Sum-of-Squares (SOS) polynomial stress optimization, Lyons-Chen Rough-Path
// order-flow signature lead-lag area, and exact math/big.Rat -> int64 minor-unit ledger reserve holding.
type HodgeSOSMarginRequest struct {
	TxID                        string    `json:"tx_id"`
	IdempotencyKey              string    `json:"idempotency_key,omitempty"`
	Currency                    string    `json:"currency"`
	SourceAccountID             string    `json:"source_account_id"`
	MarginHoldAccountID         string    `json:"margin_hold_account_id,omitempty"`
	PortfolioNotionalMinor      int64     `json:"portfolio_notional_minor"`
	HarmonicCrossLogDiscrepancy float64   `json:"harmonic_cross_log_discrepancy,omitempty"`
	QuarticCoeffs               []float64 `json:"quartic_coeffs,omitempty"`
}

// HodgeSOSMarginResult reports the orthogonal Hodge decomposition of cross-currency log-rates,
// SOS Positivstellensatz polynomial lower bound certificate, rough-path Lévy area, and exact
// double-entry ledger collateral hold.
type HodgeSOSMarginResult struct {
	Currency                      string  `json:"currency"`
	PortfolioNotionalMinor        int64   `json:"portfolio_notional_minor"`
	FXBetti0                      int     `json:"fx_betti0"`
	FXBetti1                      int     `json:"fx_betti1"`
	LocalTriangularCurlL2         float64 `json:"local_triangular_curl_l2"`
	GlobalHarmonicArbitrageL2     float64 `json:"global_harmonic_arbitrage_l2"`
	HasLocalTriangularArbitrage   bool    `json:"has_local_triangular_arbitrage"`
	HasGlobalTopologicalArbitrage bool    `json:"has_global_topological_arbitrage"`
	HodgeOrthogonalCertified      bool    `json:"hodge_orthogonal_certified"`
	SOSGlobalLowerBound           float64 `json:"sos_global_lower_bound"`
	SOSMinimizerX                 float64 `json:"sos_minimizer_x"`
	SOSSquaredFactorCount         int     `json:"sos_squared_factor_count"`
	SOSMaxCoeffError              float64 `json:"sos_max_coeff_error"`
	SOSCertificateVerified        bool    `json:"sos_certificate_verified"`
	LevyOrderFlowArea             float64 `json:"levy_order_flow_area"`
	ChenIdentityVerified          bool    `json:"chen_identity_verified"`
	EffectiveRegimeRiskRate       float64 `json:"effective_regime_risk_rate"`
	RequiredMarginMinor           int64   `json:"required_margin_minor"`
	ExactMinorRational            string  `json:"exact_minor_rational"`
	TxID                          string  `json:"tx_id"`
	StateRoot                     string  `json:"state_root"`
	PostHoldSourceBalance         int64   `json:"post_hold_source_balance"`
	PostHoldMarginBalance         int64   `json:"post_hold_margin_balance"`
}

// EvaluateHodgeArbitrageAndSOSMarginHold decomposes cross-currency FX quotes into exact potential,
// local triangular curl, and global harmonic cohomology (ker Delta_1), certifies global non-convex
// stress bounds via Parrilo-Lasserre SOS SDP, evaluates Lyons-Chen rough-path Lévy area, and posts
// an exact directional-ceiling int64 minor-unit collateral hold onto ledger.Engine.
func EvaluateHodgeArbitrageAndSOSMarginHold(eng *ledger.Engine, req HodgeSOSMarginRequest) (HodgeSOSMarginResult, error) {
	if eng == nil || req.PortfolioNotionalMinor <= 0 || strings.TrimSpace(req.SourceAccountID) == "" || strings.TrimSpace(req.TxID) == "" {
		return HodgeSOSMarginResult{}, ErrInvalidQuantBridgeInput
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}

	harmShift := req.HarmonicCrossLogDiscrepancy
	if !(harmShift > 0) {
		harmShift = 0.065
	}

	// 5-currency liquidity complex:
	//   - Liquid filled 2-simplex (0:USD, 1:EUR, 2:GBP) carrying local triangular curl (0.015)
	//   - Unfilled topological 1-cycle (0:USD -> 3:JPY -> 4:CHF -> 1:EUR -> 0:USD) with Betti_1 = 1
	//     carrying global non-local harmonic arbitrage in ker(Delta_1)!
	currencies := []string{"USD", "EUR", "GBP", "JPY", "CHF"}
	coords := [][2]float64{
		{0.0, 0.0},
		{1.0, 0.0},
		{0.5, 0.8660254037844386},
		{0.0, -1.0},
		{1.0, -1.0},
	}
	basePot := []float64{0.0, 0.08, -0.14, 4.98, -0.11}
	logRates := map[[2]int]float64{
		{0, 1}: (basePot[1] - basePot[0]) + 0.005,
		{1, 2}: (basePot[2] - basePot[1]) + 0.005,
		{2, 0}: (basePot[0] - basePot[2]) + 0.005, // non-zero circulation around liquid triangle (0,1,2)
		{0, 3}: (basePot[3] - basePot[0]) + 0.25*harmShift,
		{3, 4}: (basePot[4] - basePot[3]) + 0.25*harmShift,
		{4, 1}: (basePot[1] - basePot[4]) + 0.50*harmShift, // non-zero circulation around unquoted hole (0,3,4,1)
	}
	fxRep, err := fem.AnalyzeFXTopologicalArbitrage(currencies, coords, logRates, [][3]int{{0, 1, 2}})
	if err != nil {
		return HodgeSOSMarginResult{}, err
	}

	// Non-convex multi-well stress quartic p(x) = 5 + 2x - 3x^2 + x^4:
	// shallow local minimum at x = 1 (p(1)=5), true global minimum gamma* ~= 0.15192379 at x* ~= -1.3660254.
	coeffs := req.QuarticCoeffs
	if len(coeffs) == 0 {
		coeffs = []float64{5.0, 2.0, -3.0, 0.0, 1.0}
	}
	sosRes, err := mehrotra.MinimizeUnivariatePolynomialSOS(mehrotra.UnivariateSOSRequest{
		Coeffs:    coeffs,
		Tolerance: 1e-9,
	})
	if err != nil {
		return HodgeSOSMarginResult{}, err
	}

	// Lyons-Chen order-flow / mid-price 2D path signature & Chen concatenation identity
	leg1 := [][]float64{{0.0, 0.0}, {0.35, 0.05}, {0.75, 0.32}}
	leg2 := [][]float64{{0.75, 0.32}, {0.40, 0.68}, {0.10, 0.55}}
	fullPath, err := sde.ConcatenatePaths(leg1, leg2)
	if err != nil {
		return HodgeSOSMarginResult{}, err
	}
	sig, err := sde.ComputePathSignature(fullPath, 3)
	if err != nil {
		return HodgeSOSMarginResult{}, err
	}
	_, chenOK, err := sde.VerifyChenIdentity(leg1, leg2, 3)
	if err != nil {
		return HodgeSOSMarginResult{}, err
	}
	levyArea := 0.0
	if len(sig.LevyArea) >= 2 && len(sig.LevyArea[0]) >= 2 {
		levyArea = sig.LevyArea[0][1]
	}

	sosBuffer := 0.015 / (1.0 + math.Max(0.0, sosRes.GlobalLowerBound))
	effectiveRisk := 0.04 + 0.40*fxRep.GlobalHarmonicArbitrageL2 + 0.20*fxRep.LocalTriangularCurlL2 + 0.03*math.Abs(levyArea) + sosBuffer

	reqMarginMinor, exactRatStr, err := ComputeConservativeRiskRateHoldMinor(req.PortfolioNotionalMinor, effectiveRisk, ccy)
	if err != nil {
		return HodgeSOSMarginResult{}, err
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
		Description:    "quant-dec-hodge-sos-margin-hold",
		Metadata: map[string]string{
			"exact_minor_rational": exactRatStr,
			"rounding_mode":        "ceiling_positive_infinity",
		},
		Postings: []ledger.Posting{
			{AccountID: req.SourceAccountID, Type: ledger.EntryDebit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "hodge-sos-reserve-debit"},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "hodge-sos-reserve-segregated-hold"},
		},
	})
	if err != nil {
		return HodgeSOSMarginResult{}, err
	}

	return HodgeSOSMarginResult{
		Currency:                      ccy,
		PortfolioNotionalMinor:        req.PortfolioNotionalMinor,
		FXBetti0:                      fxRep.Betti0,
		FXBetti1:                      fxRep.Betti1,
		LocalTriangularCurlL2:         fxRep.LocalTriangularCurlL2,
		GlobalHarmonicArbitrageL2:     fxRep.GlobalHarmonicArbitrageL2,
		HasLocalTriangularArbitrage:   fxRep.HasLocalTriangularArbitrage,
		HasGlobalTopologicalArbitrage: fxRep.HasGlobalTopologicalArbitrage,
		HodgeOrthogonalCertified:      fxRep.Decomposition.CertifiedOrthogonal,
		SOSGlobalLowerBound:           sosRes.GlobalLowerBound,
		SOSMinimizerX:                 sosRes.ExtractedMinimizerX,
		SOSSquaredFactorCount:         len(sosRes.SquaredPolynomials),
		SOSMaxCoeffError:              sosRes.MaxCoeffReconstructionError,
		SOSCertificateVerified:        sosRes.SOSCertificateVerified,
		LevyOrderFlowArea:             levyArea,
		ChenIdentityVerified:          chenOK,
		EffectiveRegimeRiskRate:       effectiveRisk,
		RequiredMarginMinor:           reqMarginMinor,
		ExactMinorRational:            exactRatStr,
		TxID:                          tx.TxID,
		StateRoot:                     tx.StateRoot,
		PostHoldSourceBalance:         eng.Balance(req.SourceAccountID),
		PostHoldMarginBalance:         eng.Balance(holdAcct),
	}, nil
}
