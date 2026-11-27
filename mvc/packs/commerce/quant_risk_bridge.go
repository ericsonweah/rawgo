package commerce

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/evt"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/sde"
)

var (
	// ErrInvalidQuantBridgeInput indicates NaN/Inf/negative risk parameters or invalid parent order size.
	ErrInvalidQuantBridgeInput = errors.New("commerce/quant: invalid continuous risk metric or minor-unit notional")
)

func ceilingNonNegativeBigRat(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() < 0 {
		return 0, ErrInvalidQuantBridgeInput
	}
	if r.Sign() == 0 {
		return 0, nil
	}
	quo, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Sign() > 0 {
		quo.Add(quo, big.NewInt(1))
	}
	if !quo.IsInt64() {
		return 0, ledger.ErrArithmeticOverflow
	}
	return quo.Int64(), nil
}

func roundHalfToEvenNonNegativeBigRat(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() < 0 {
		return 0, ErrInvalidQuantBridgeInput
	}
	if r.Sign() == 0 {
		return 0, nil
	}
	den := r.Denom()
	quo, rem := new(big.Int).QuoRem(r.Num(), den, new(big.Int))
	twiceRem := new(big.Int).Lsh(rem, 1)
	cmp := twiceRem.Cmp(den)
	if cmp > 0 || (cmp == 0 && quo.Bit(0) == 1) {
		quo.Add(quo, big.NewInt(1))
	}
	if !quo.IsInt64() {
		return 0, ledger.ErrArithmeticOverflow
	}
	return quo.Int64(), nil
}

// ComputeConservativeMarginHoldMinor converts a continuous non-negative major-currency risk/margin
// requirement (e.g. $1,234.5600001) into exact int64 minor units using math/big.Rat directional
// ceiling rounding so collateral holds never under-reserve by even 1 minor unit.
func ComputeConservativeMarginHoldMinor(continuousMajor float64, currency string) (int64, string, error) {
	if math.IsNaN(continuousMajor) || math.IsInf(continuousMajor, 0) || continuousMajor < 0 {
		return 0, "", ErrInvalidQuantBridgeInput
	}
	factor, err := ledger.CurrencyMinorFactor(strings.ToUpper(strings.TrimSpace(currency)))
	if err != nil {
		return 0, "", err
	}
	if continuousMajor == 0 {
		return 0, "0/1", nil
	}
	rat := new(big.Rat).SetFloat64(continuousMajor)
	if rat == nil {
		return 0, "", ErrInvalidQuantBridgeInput
	}
	rat.Mul(rat, big.NewRat(factor, 1))
	minor, err := ceilingNonNegativeBigRat(rat)
	if err != nil {
		return 0, "", err
	}
	return minor, rat.RatString(), nil
}

// ComputeConservativeRiskRateHoldMinor multiplies an exact int64 minor-unit notional by a
// continuous non-negative risk rate (e.g. DRO-CVaR or EVT Expected Shortfall fraction) in
// arbitrary-precision math/big.Rat arithmetic and rounds toward +infinity.
func ComputeConservativeRiskRateHoldMinor(notionalMinor int64, riskFraction float64, currency string) (int64, string, error) {
	if notionalMinor < 0 || math.IsNaN(riskFraction) || math.IsInf(riskFraction, 0) || riskFraction < 0 {
		return 0, "", ErrInvalidQuantBridgeInput
	}
	if _, err := ledger.CurrencyScale(strings.ToUpper(strings.TrimSpace(currency))); err != nil {
		return 0, "", err
	}
	if notionalMinor == 0 || riskFraction == 0 {
		return 0, "0/1", nil
	}
	ratRate := new(big.Rat).SetFloat64(riskFraction)
	if ratRate == nil {
		return 0, "", ErrInvalidQuantBridgeInput
	}
	ratMinor := new(big.Rat).Mul(big.NewRat(notionalMinor, 1), ratRate)
	minor, err := ceilingNonNegativeBigRat(ratMinor)
	if err != nil {
		return 0, "", err
	}
	return minor, ratMinor.RatString(), nil
}

// AllocateAlmgrenChrissMinorSlices converts continuous Almgren-Chriss trade slices/weights into
// exact int64 minor-unit child legs via math/big.Rat banker's round-half-to-even on legs 1..N-1
// and exact remainder absorption on leg N, guaranteeing sum_k slices[k] == parentTotalMinor.
func AllocateAlmgrenChrissMinorSlices(parentTotalMinor int64, continuousSchedule []float64) ([]int64, error) {
	n := len(continuousSchedule)
	if parentTotalMinor <= 0 || n == 0 {
		return nil, ErrInvalidQuantBridgeInput
	}
	rats := make([]*big.Rat, n)
	sumRat := new(big.Rat)
	for i, v := range continuousSchedule {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, ErrInvalidQuantBridgeInput
		}
		r := new(big.Rat).SetFloat64(v)
		if r == nil {
			return nil, ErrInvalidQuantBridgeInput
		}
		rats[i] = r
		sumRat.Add(sumRat, r)
	}
	if sumRat.Sign() <= 0 {
		return nil, ErrInvalidQuantBridgeInput
	}

	parentRat := big.NewRat(parentTotalMinor, 1)
	out := make([]int64, n)
	var allocated int64
	for i := 0; i < n-1; i++ {
		legRat := new(big.Rat).Mul(parentRat, rats[i])
		legRat.Quo(legRat, sumRat)
		legMinor, err := roundHalfToEvenNonNegativeBigRat(legRat)
		if err != nil {
			return nil, err
		}
		if allocated > parentTotalMinor-legMinor {
			legMinor = parentTotalMinor - allocated
		}
		out[i] = legMinor
		allocated += legMinor
	}
	out[n-1] = parentTotalMinor - allocated
	return out, nil
}

// QuantMarginHoldRequest configures an end-to-end continuous-time + Wasserstein DRO-CVaR + EVT + Copula
// risk calculation and posts an exact ceiling-rounded collateral hold onto a ledger.Engine.
type QuantMarginHoldRequest struct {
	TxID                   string        `json:"tx_id"`
	IdempotencyKey         string        `json:"idempotency_key,omitempty"`
	Currency               string        `json:"currency"`
	SourceAccountID        string        `json:"source_account_id"`
	MarginHoldAccountID    string        `json:"margin_hold_account_id,omitempty"`
	PortfolioNotionalMinor int64         `json:"portfolio_notional_minor"`
	ScenarioReturns        [][]float64   `json:"scenario_returns"`
	ConfidenceAlpha        float64       `json:"confidence_alpha"`
	WassersteinEps         float64       `json:"wasserstein_eps"`
	ReturnTradeoff         float64       `json:"return_tradeoff"`
	HestonOptionHedge      *sde.HestonParams `json:"heston_option_hedge,omitempty"`
}

// QuantMarginHoldResult reports continuous risk estimates, exact rational ceiling conversion,
// BigInt-safe decimal strings, and the immutable double-entry ledger hold receipt.
type QuantMarginHoldResult struct {
	Currency                  string                            `json:"currency"`
	PortfolioNotionalMinor    int64                             `json:"portfolio_notional_minor"`
	PortfolioNotionalMinorStr string                            `json:"portfolio_notional_minor_str"`
	DROPortfolio              mehrotra.WassersteinDROCVaRResult `json:"dro_portfolio"`
	EVTTailModel              *evt.GPDModel                     `json:"evt_tail_model,omitempty"`
	VaRBacktest               *evt.VaRBacktestReport            `json:"var_backtest,omitempty"`
	StudentTCopula            *copula.StudentTCopulaFit         `json:"student_t_copula,omitempty"`
	HestonOptionPrice         float64                           `json:"heston_option_price,omitempty"`
	EffectiveRiskFraction     float64                           `json:"effective_risk_fraction"`
	ExactMinorRational        string                            `json:"exact_minor_rational"`
	RequiredMarginMinor       int64                             `json:"required_margin_minor"`
	RequiredMarginMinorStr    string                            `json:"required_margin_minor_str"`
	FormattedMargin           string                            `json:"formatted_margin"`
	LedgerTransaction         ledger.Transaction                `json:"ledger_transaction"`
	PostHoldSourceBalance     int64                             `json:"post_hold_source_balance"`
	PostHoldMarginBalance     int64                             `json:"post_hold_margin_balance"`
	StateRoot                 string                            `json:"state_root"`
}

// EvaluateQuantPortfolioMarginAndPostHold synthesizes Wasserstein DRO-CVaR, Peaks-Over-Threshold EVT,
// Kupiec/Christoffersen VaR backtesting, Student-t tail dependence, and optional Heston COS pricing,
// then posts an exact ceiling-rounded int64 collateral hold onto the provided ledger.Engine.
func EvaluateQuantPortfolioMarginAndPostHold(eng *ledger.Engine, req QuantMarginHoldRequest) (QuantMarginHoldResult, error) {
	if eng == nil {
		return QuantMarginHoldResult{}, errors.New("commerce/quant: ledger engine is nil")
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	if req.PortfolioNotionalMinor <= 0 || strings.TrimSpace(req.SourceAccountID) == "" || strings.TrimSpace(req.TxID) == "" {
		return QuantMarginHoldResult{}, ErrInvalidQuantBridgeInput
	}
	alpha := req.ConfidenceAlpha
	if alpha <= 0 {
		alpha = 0.95
	}

	droRes, err := mehrotra.OptimizeWassersteinDROCVaR(mehrotra.WassersteinDROCVaRRequest{
		ScenarioReturns: req.ScenarioReturns,
		Alpha:           alpha,
		WassersteinEps:  req.WassersteinEps,
		ReturnTradeoff:  req.ReturnTradeoff,
		GroundNorm:      "l1",
	})
	if err != nil {
		return QuantMarginHoldResult{}, err
	}

	effectiveRisk := math.Max(droRes.WorstCaseDROCVaR, 0)

	// Compute portfolio scenario losses under optimal DRO weights for EVT & VaR backtesting
	numS := len(req.ScenarioReturns)
	losses := make([]float64, numS)
	for s := 0; s < numS; s++ {
		var ret float64
		for j, w := range droRes.Weights {
			ret += w * req.ScenarioReturns[s][j]
		}
		losses[s] = -ret
	}

	var evtModel *evt.GPDModel
	var backtest *evt.VaRBacktestReport
	if numS >= 20 {
		// Use median / 60th percentile loss threshold if enough exceedances exist
		sorted := make([]float64, numS)
		copy(sorted, losses)
		// simple insertion sort
		for i := 1; i < len(sorted); i++ {
			v := sorted[i]
			j := i - 1
			for j >= 0 && sorted[j] > v {
				sorted[j+1] = sorted[j]
				j--
			}
			sorted[j+1] = v
		}
		thresh := sorted[int(0.60*float64(numS))]
		if m, eErr := evt.FitPeaksOverThresholdGPD(losses, thresh, alpha); eErr == nil {
			evtModel = m
			if m.ExpectedShortfall > effectiveRisk {
				effectiveRisk = m.ExpectedShortfall
			}
		}
		if bt, bErr := evt.BacktestVaRExceedances(losses, []float64{droRes.VaRThreshold}, alpha, 0.05); bErr == nil {
			backtest = bt
		}
	}

	var tFit *copula.StudentTCopulaFit
	if numS >= 10 && len(req.ScenarioReturns[0]) >= 2 {
		col0 := make([]float64, numS)
		col1 := make([]float64, numS)
		for s := 0; s < numS; s++ {
			col0[s] = req.ScenarioReturns[s][0]
			col1[s] = req.ScenarioReturns[s][1]
		}
		if fit, cErr := copula.FitStudentTCopula(col0, col1); cErr == nil {
			tFit = &fit
			// Apply a conservative systemic tail-dependence stress add-on if Basel zone is non-green
			if backtest != nil && backtest.BaselTrafficLightZone != "green" && fit.SymmetricTailDepLambda > 0 {
				effectiveRisk *= (1.0 + 0.15*fit.SymmetricTailDepLambda)
			}
		}
	}

	var hestonPrice float64
	if req.HestonOptionHedge != nil {
		hRes, hErr := sde.PriceHestonCOS(*req.HestonOptionHedge, 256)
		if hErr != nil {
			return QuantMarginHoldResult{}, hErr
		}
		hestonPrice = hRes.PutPrice
	}

	reqMarginMinor, exactRatStr, err := ComputeConservativeRiskRateHoldMinor(req.PortfolioNotionalMinor, effectiveRisk, ccy)
	if err != nil {
		return QuantMarginHoldResult{}, err
	}
	if hestonPrice > 0 {
		hedgeMinor, _, hErr := ComputeConservativeMarginHoldMinor(hestonPrice, ccy)
		if hErr != nil {
			return QuantMarginHoldResult{}, hErr
		}
		reqMarginMinor += hedgeMinor
	}
	if reqMarginMinor <= 0 {
		reqMarginMinor = 1 // Minimum 1 minor-unit positive ledger hold posting
	}

	holdAcct := strings.TrimSpace(req.MarginHoldAccountID)
	if holdAcct == "" {
		holdAcct = ledger.FXCSAMarginHeldAccountID(ccy)
	}

	tx, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           req.TxID,
		IdempotencyKey: req.IdempotencyKey,
		Description:    "quant-dro-cvar-margin-hold",
		Metadata: map[string]string{
			"exact_minor_rational": exactRatStr,
			"rounding_mode":        "ceiling_positive_infinity",
		},
		Postings: []ledger.Posting{
			{AccountID: req.SourceAccountID, Type: ledger.EntryDebit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "margin-reserve-debit"},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "margin-reserve-segregated-hold"},
		},
	})
	if err != nil {
		return QuantMarginHoldResult{}, err
	}

	return QuantMarginHoldResult{
		Currency:                  ccy,
		PortfolioNotionalMinor:    req.PortfolioNotionalMinor,
		PortfolioNotionalMinorStr: strconv.FormatInt(req.PortfolioNotionalMinor, 10),
		DROPortfolio:              droRes,
		EVTTailModel:              evtModel,
		VaRBacktest:               backtest,
		StudentTCopula:            tFit,
		HestonOptionPrice:         hestonPrice,
		EffectiveRiskFraction:     effectiveRisk,
		ExactMinorRational:        exactRatStr,
		RequiredMarginMinor:       reqMarginMinor,
		RequiredMarginMinorStr:    strconv.FormatInt(reqMarginMinor, 10),
		FormattedMargin:           fmt.Sprintf("%s %d (minor)", ccy, reqMarginMinor),
		LedgerTransaction:         tx,
		PostHoldSourceBalance:     eng.Balance(req.SourceAccountID),
		PostHoldMarginBalance:     eng.Balance(holdAcct),
		StateRoot:                 tx.StateRoot,
	}, nil
}

// AlmgrenChrissLedgerScheduleRequest configures an Almgren-Chriss optimal execution trajectory
// mapped to exact conservation-verified int64 minor-unit slices on a ledger.Engine.
type AlmgrenChrissLedgerScheduleRequest struct {
	ExecutionIDPrefix   string                       `json:"execution_id_prefix"`
	Currency            string                       `json:"currency"`
	SourceInventoryAcct string                       `json:"source_inventory_acct"`
	ClearingEscrowAcct  string                       `json:"clearing_escrow_acct"`
	ParentNotionalMinor int64                        `json:"parent_notional_minor"`
	AlmgrenParams       mehrotra.AlmgrenChrissRequest `json:"almgren_params"`
	CommitLegsToLedger  bool                         `json:"commit_legs_to_ledger"`
}

// AlmgrenChrissLedgerScheduleResult reports both the continuous Almgren-Chriss trajectory and
// the exact int64 minor-unit child slices satisfying sum_k MinorSlices[k] == ParentNotionalMinor.
type AlmgrenChrissLedgerScheduleResult struct {
	ParentNotionalMinor    int64                         `json:"parent_notional_minor"`
	ParentNotionalMinorStr string                        `json:"parent_notional_minor_str"`
	MinorSlices            []int64                       `json:"minor_slices"`
	MinorSlicesStr         []string                      `json:"minor_slices_str"`
	SumMinorSlices         int64                         `json:"sum_minor_slices"`
	ExactConservationOK    bool                          `json:"exact_conservation_ok"`
	ContinuousSchedule     mehrotra.AlmgrenChrissResult  `json:"continuous_schedule"`
	CommittedTransactions  []ledger.Transaction          `json:"committed_transactions,omitempty"`
}

// ExecuteAlmgrenChrissLedgerSchedule solves the KKT-certified Almgren-Chriss execution problem,
// converts continuous child trades into exact int64 minor-unit slices with banker's rounding +
// final-leg remainder absorption, and optionally commits each child leg to the ledger.
func ExecuteAlmgrenChrissLedgerSchedule(eng *ledger.Engine, req AlmgrenChrissLedgerScheduleRequest) (AlmgrenChrissLedgerScheduleResult, error) {
	if req.ParentNotionalMinor <= 0 {
		return AlmgrenChrissLedgerScheduleResult{}, ErrInvalidQuantBridgeInput
	}
	acParams := req.AlmgrenParams
	if acParams.ParentShares <= 0 {
		acParams.ParentShares = float64(req.ParentNotionalMinor)
	}
	acRes, err := mehrotra.SolveAlmgrenChrissExecution(acParams)
	if err != nil {
		return AlmgrenChrissLedgerScheduleResult{}, err
	}
	slices, err := AllocateAlmgrenChrissMinorSlices(req.ParentNotionalMinor, acRes.TradeSchedule)
	if err != nil {
		return AlmgrenChrissLedgerScheduleResult{}, err
	}
	var sum int64
	slicesStr := make([]string, len(slices))
	for i, s := range slices {
		sum += s
		slicesStr[i] = strconv.FormatInt(s, 10)
	}

	var txs []ledger.Transaction
	if req.CommitLegsToLedger {
		if eng == nil || strings.TrimSpace(req.SourceInventoryAcct) == "" || strings.TrimSpace(req.ClearingEscrowAcct) == "" {
			return AlmgrenChrissLedgerScheduleResult{}, ErrInvalidQuantBridgeInput
		}
		ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
		if ccy == "" {
			ccy = "USD"
		}
		prefix := strings.TrimSpace(req.ExecutionIDPrefix)
		if prefix == "" {
			prefix = "ac-leg"
		}
		for i, legAmt := range slices {
			if legAmt == 0 {
				continue
			}
			txID := fmt.Sprintf("%s-%03d", prefix, i+1)
			tx, cErr := eng.CommitTransaction(ledger.Transaction{
				TxID:           txID,
				IdempotencyKey: txID,
				Description:    fmt.Sprintf("almgren-chriss-slice-%d-of-%d", i+1, len(slices)),
				Postings: []ledger.Posting{
					{AccountID: req.SourceInventoryAcct, Type: ledger.EntryDebit, AmountCents: legAmt, Currency: ccy},
					{AccountID: req.ClearingEscrowAcct, Type: ledger.EntryCredit, AmountCents: legAmt, Currency: ccy},
				},
			})
			if cErr != nil {
				return AlmgrenChrissLedgerScheduleResult{}, cErr
			}
			txs = append(txs, tx)
		}
	}

	return AlmgrenChrissLedgerScheduleResult{
		ParentNotionalMinor:    req.ParentNotionalMinor,
		ParentNotionalMinorStr: strconv.FormatInt(req.ParentNotionalMinor, 10),
		MinorSlices:            slices,
		MinorSlicesStr:         slicesStr,
		SumMinorSlices:         sum,
		ExactConservationOK:    sum == req.ParentNotionalMinor,
		ContinuousSchedule:     acRes,
		CommittedTransactions:  txs,
	}, nil
}
