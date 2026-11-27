package commerce

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/ot"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
)

// RegimeBarycenterMarginRequest aggregates K desk/macro stress loss distributions into a single
// geometric Wasserstein barycenter stress distribution (cross-checked via pure log-domain Sinkhorn
// Iterative Bregman Projections + exact 1D W_2 quantile Frechet barycenter + exact Network Simplex
// Kantorovich duality), then posts a directional ceiling-rounded int64 reserve hold to ledger.Engine.
type RegimeBarycenterMarginRequest struct {
	TxID                   string      `json:"tx_id"`
	IdempotencyKey         string      `json:"idempotency_key,omitempty"`
	Currency               string      `json:"currency"`
	SourceAccountID        string      `json:"source_account_id"`
	MarginHoldAccountID    string      `json:"margin_hold_account_id,omitempty"`
	PortfolioNotionalMinor int64       `json:"portfolio_notional_minor"`
	LossGridFractions      []float64   `json:"loss_grid_fractions"`
	DeskRegimeHistograms   [][]float64 `json:"desk_regime_histograms"`
	RegimeWeights          []float64   `json:"regime_weights,omitempty"`
	ConfidenceAlpha        float64     `json:"confidence_alpha,omitempty"`
	SinkhornEpsilon        float64     `json:"sinkhorn_epsilon,omitempty"`
}

// RegimeBarycenterMarginResult reports geometric Wasserstein barycenter stress diagnostics,
// Feydy-Sejourne debiased Sinkhorn divergence, exact Kantorovich Network Simplex primal-dual
// optimality, and the exact math/big.Rat ceiling-rounded ledger collateral hold.
type RegimeBarycenterMarginResult struct {
	Currency                        string                     `json:"currency"`
	PortfolioNotionalMinor          int64                      `json:"portfolio_notional_minor"`
	PortfolioNotionalMinorStr       string                     `json:"portfolio_notional_minor_str"`
	LogStabilizedBarycenter         sinkhorn.LogBarycenterResult `json:"log_stabilized_barycenter"`
	Exact1DW2FrechetObjective       float64                    `json:"exact_1d_w2_frechet_objective"`
	DebiasedRegimeDivergenceDesk0   float64                    `json:"debiased_regime_divergence_desk0"`
	DebiasedSelfDivergenceZeroOK    bool                       `json:"debiased_self_divergence_zero_ok"`
	ExactSimplexZeroDualityGapOK    bool                       `json:"exact_simplex_zero_duality_gap_ok"`
	LogBarycenterCVaRFraction       float64                    `json:"log_barycenter_cvar_fraction"`
	Exact1DBarycenterCVaRFraction   float64                    `json:"exact_1d_barycenter_cvar_fraction"`
	EffectiveBarycenterRiskFraction float64                    `json:"effective_barycenter_risk_fraction"`
	ExactMinorRational              string                     `json:"exact_minor_rational"`
	RequiredMarginMinor             int64                      `json:"required_margin_minor"`
	RequiredMarginMinorStr          string                     `json:"required_margin_minor_str"`
	LedgerTransaction               ledger.Transaction         `json:"ledger_transaction"`
	PostHoldSourceBalance           int64                      `json:"post_hold_source_balance"`
	PostHoldMarginBalance           int64                      `json:"post_hold_margin_balance"`
	StateRoot                       string                     `json:"state_root"`
}

// discreteTailCVaR computes exact discrete Conditional Value-at-Risk (Expected Shortfall) at level
// alpha in (0, 1) over sorted non-negative support points x_0 <= ... <= x_{m-1} with probability mass p.
func discreteTailCVaR(support, probs []float64, alpha float64) float64 {
	tailProb := 1.0 - alpha
	if tailProb <= 1e-12 {
		return support[len(support)-1]
	}
	rem := tailProb
	tailExp := 0.0
	for i := len(support) - 1; i >= 0 && rem > 0; i-- {
		take := math.Min(probs[i], rem)
		tailExp += take * support[i]
		rem -= take
	}
	return tailExp / tailProb
}

// EvaluateRegimeWassersteinBarycenterMarginHold computes multi-desk Wasserstein regime barycenters,
// verifies Feydy-Sejourne debiased Sinkhorn zero self-bias and exact Network Simplex strong duality,
// and commits an exact ceiling-rounded int64 collateral hold to eng.
func EvaluateRegimeWassersteinBarycenterMarginHold(eng *ledger.Engine, req RegimeBarycenterMarginRequest) (RegimeBarycenterMarginResult, error) {
	if eng == nil {
		return RegimeBarycenterMarginResult{}, errors.New("commerce/ot: ledger engine is nil")
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	m := len(req.LossGridFractions)
	kDesks := len(req.DeskRegimeHistograms)
	if req.PortfolioNotionalMinor <= 0 || strings.TrimSpace(req.SourceAccountID) == "" || strings.TrimSpace(req.TxID) == "" || m < 3 || kDesks < 2 {
		return RegimeBarycenterMarginResult{}, ErrInvalidQuantBridgeInput
	}
	for i, loss := range req.LossGridFractions {
		if math.IsNaN(loss) || math.IsInf(loss, 0) || loss < 0 || (i > 0 && loss < req.LossGridFractions[i-1]) {
			return RegimeBarycenterMarginResult{}, fmt.Errorf("%w: loss_grid_fractions must be sorted non-negative", ErrInvalidQuantBridgeInput)
		}
	}

	alpha := req.ConfidenceAlpha
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.90
	}
	eps := req.SinkhornEpsilon
	if eps <= 0 {
		eps = 0.002
	}

	// Build quadratic ground cost C_{ij} = (x_i - x_j)^2 on LossGridFractions
	cost := make([][]float64, m)
	for i := 0; i < m; i++ {
		cost[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			d := req.LossGridFractions[i] - req.LossGridFractions[j]
			cost[i][j] = d * d
		}
	}

	// 1. Pure log-domain stabilized Sinkhorn Wasserstein barycenter (underflow-free at small eps)
	logBary, err := sinkhorn.ComputeLogStabilizedBarycenter(req.DeskRegimeHistograms, req.RegimeWeights, cost, eps, 450, 1e-10)
	if err != nil {
		return RegimeBarycenterMarginResult{}, err
	}

	// 2. Exact unregularized 1D W_2 quantile Frechet barycenter across all K desk distributions
	supports := make([][]float64, kDesks)
	for k := 0; k < kDesks; k++ {
		supports[k] = req.LossGridFractions
	}
	baryCoords1D, baryMass1D, frechetObj, err := ot.ExactWasserstein2Barycenter1D(supports, req.DeskRegimeHistograms, req.RegimeWeights, 64)
	if err != nil {
		return RegimeBarycenterMarginResult{}, err
	}

	// 3. Feydy-Sejourne debiased Sinkhorn divergence S_eps(desk_0, b*) and self-bias check S_eps(b*, b*) == 0
	divDesk0, err := sinkhorn.ComputeSinkhornDivergence(req.DeskRegimeHistograms[0], logBary.Barycenter, cost, eps, 500, 1e-10)
	if err != nil {
		return RegimeBarycenterMarginResult{}, err
	}
	divSelf, err := sinkhorn.ComputeSinkhornDivergence(logBary.Barycenter, logBary.Barycenter, cost, eps, 500, 1e-10)
	if err != nil {
		return RegimeBarycenterMarginResult{}, err
	}

	// 4. Exact unregularized Kantorovich Network Simplex primal-dual check between Desk 0 and b*
	desk0Norm := make([]float64, m)
	var sum0 float64
	for _, v := range req.DeskRegimeHistograms[0] {
		sum0 += v
	}
	if sum0 <= 0 {
		return RegimeBarycenterMarginResult{}, ErrInvalidQuantBridgeInput
	}
	for i, v := range req.DeskRegimeHistograms[0] {
		desk0Norm[i] = v / sum0
	}
	exactKant, err := ot.SolveExactKantorovichOT(desk0Norm, logBary.Barycenter, cost)
	if err != nil {
		return RegimeBarycenterMarginResult{}, err
	}

	logCVaR := discreteTailCVaR(req.LossGridFractions, logBary.Barycenter, alpha)
	exact1DCVaR := discreteTailCVaR(baryCoords1D, baryMass1D, alpha)
	effectiveRisk := math.Max(logCVaR, exact1DCVaR)

	reqMarginMinor, exactRatStr, err := ComputeConservativeRiskRateHoldMinor(req.PortfolioNotionalMinor, effectiveRisk, ccy)
	if err != nil {
		return RegimeBarycenterMarginResult{}, err
	}
	if reqMarginMinor <= 0 {
		reqMarginMinor = 1
	}

	holdAcct := strings.TrimSpace(req.MarginHoldAccountID)
	if holdAcct == "" {
		holdAcct = ledger.FXCSAMarginHeldAccountID(ccy)
	}

	tx, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           req.TxID,
		IdempotencyKey: req.IdempotencyKey,
		Description:    "wasserstein-regime-barycenter-margin-hold",
		Metadata: map[string]string{
			"exact_minor_rational": exactRatStr,
			"rounding_mode":        "ceiling_positive_infinity",
			"barycenter_solver":    "log_sinkhorn_plus_exact_1d_w2",
		},
		Postings: []ledger.Posting{
			{AccountID: req.SourceAccountID, Type: ledger.EntryDebit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "regime-barycenter-margin-debit"},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "regime-barycenter-margin-segregated-hold"},
		},
	})
	if err != nil {
		return RegimeBarycenterMarginResult{}, err
	}

	return RegimeBarycenterMarginResult{
		Currency:                        ccy,
		PortfolioNotionalMinor:          req.PortfolioNotionalMinor,
		PortfolioNotionalMinorStr:       strconv.FormatInt(req.PortfolioNotionalMinor, 10),
		LogStabilizedBarycenter:         logBary,
		Exact1DW2FrechetObjective:       frechetObj,
		DebiasedRegimeDivergenceDesk0:   divDesk0.SinkhornDivergence,
		DebiasedSelfDivergenceZeroOK:    math.Abs(divSelf.SinkhornDivergence) <= 1e-9,
		ExactSimplexZeroDualityGapOK:    exactKant.ZeroDualityGapVerified && exactKant.DualFeasibleVerified,
		LogBarycenterCVaRFraction:       logCVaR,
		Exact1DBarycenterCVaRFraction:   exact1DCVaR,
		EffectiveBarycenterRiskFraction: effectiveRisk,
		ExactMinorRational:              exactRatStr,
		RequiredMarginMinor:             reqMarginMinor,
		RequiredMarginMinorStr:          strconv.FormatInt(reqMarginMinor, 10),
		LedgerTransaction:               tx,
		PostHoldSourceBalance:           eng.Balance(req.SourceAccountID),
		PostHoldMarginBalance:           eng.Balance(holdAcct),
		StateRoot:                       tx.StateRoot,
	}, nil
}
