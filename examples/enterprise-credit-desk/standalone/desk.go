// Package standalone implements an institutional multi-product credit, double-entry
// accounting, scientific yield/risk modeling, and single-port multiprotocol desk
// using ONLY Go stdlib and standalone RawGo primitives (zero mvc dependency).
package standalone

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/gaussquad"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/tensor"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// DefaultMemoBladeTemplate is the canonical Blade source for resources/views/desk/memo.blade.html,
// kept identical so standalone in-memory callers and filesystem-backed engines render bit-exact HTML.
const DefaultMemoBladeTemplate = `<section class="credit-memo-card" data-desk-memo="1">
  <header class="credit-memo-header">
    <p class="eyebrow">Institutional Credit &amp; Treasury Desk</p>
    <h1>Counterparty: {{ $account->holder?->name ?? 'Unassigned Institutional Counterparty' }}</h1>
    <p class="desk-ref">Account Code: <code>{{ $account->code }}</code> · Jurisdiction: {{ $account->holder?->jurisdiction ?? 'N/A' }}</p>
  </header>

  <div class="credit-kpis">
    <div class="kpi">
      <span class="label">Total Assets</span>
      <strong class="value">{{ $totalAssets }}</strong>
    </div>
    <div class="kpi">
      <span class="label">Net Income</span>
      <strong class="value">{{ $netIncome }}</strong>
    </div>
    <div class="kpi">
      <span class="label">Mortgage Actuarial APR</span>
      <strong class="value">{{ $mortgageAPR }}</strong>
    </div>
    <div class="kpi">
      <span class="label">Implied Z-Spread</span>
      <strong class="value">{{ $impliedSpreadBps }} bps</strong>
    </div>
  </div>

  @if($balanced)
  <p class="status-banner balanced">Double-Entry Trial Balance &amp; Balance Sheet Verified (Debits == Credits).</p>
  @else
  <p class="status-banner unbalanced">Accounting Imbalance Detected.</p>
  @endif

  <h2>Active Credit Facilities</h2>
  <ul class="facility-list">
    @foreach($facilities as $f)
    <li class="facility-row">
      <strong>{{ $f->id }}</strong> — {{ $f->product }} ({{ $f->principal }} @ {{ $f->rate_label }})
    </li>
    @endforeach
  </ul>

  <div class="credit-committee-notes">
    @markdown($committeeNotes)
  </div>

  <script id="desk-portable-state" type="application/json">{!! $portableStateJSON !!}</script>
</section>
`

// CreditDeskBook aggregates all multi-product loan schedules, Reg Z APR & payoff quotes,
// CFPB ADB / CARD Act revolving statements, servicing receipts, and GAAP financial statements.
type CreditDeskBook struct {
	AsOfDate time.Time `json:"as_of_date"`

	FixedSpec     ledger.FixedLoanSpec        `json:"fixed_spec"`
	FixedSchedule *ledger.AmortizationSchedule `json:"fixed_schedule"`
	FixedAPR      *ledger.ActuarialAPRResult   `json:"fixed_apr"`
	FixedPayoff   *ledger.PayoffQuote          `json:"fixed_payoff"`

	RevolvingConfig         ledger.RevolvingCycleConfig     `json:"revolving_config"`
	DirectCARDActAllocation ledger.CARDActAllocation        `json:"direct_card_act_allocation"`
	RevolvingStatement      *ledger.RevolvingCycleStatement `json:"revolving_statement"`

	ARMSpec         ledger.ARMLoanSpec           `json:"arm_spec"`
	ARMSchedule     *ledger.AmortizationSchedule `json:"arm_schedule"`
	IOSpec          ledger.InterestOnlyLoanSpec  `json:"io_spec"`
	IOSchedule      *ledger.AmortizationSchedule `json:"io_schedule"`
	BalloonSpec     ledger.BalloonLoanSpec       `json:"balloon_spec"`
	BalloonSchedule *ledger.AmortizationSchedule `json:"balloon_schedule"`

	MortgageReceipt *ledger.LoanPaymentWaterfallReceipt `json:"mortgage_receipt"`
	ARMReceipt      *ledger.LoanPaymentWaterfallReceipt `json:"arm_receipt"`

	TrialBalance    *ledger.TrialBalanceReport    `json:"trial_balance"`
	BalanceSheet    *ledger.BalanceSheetReport    `json:"balance_sheet"`
	IncomeStatement *ledger.IncomeStatementReport `json:"income_statement"`
}

// CreditRiskReport summarizes scientific yield-curve interpolation, implied Z-spread root finding,
// SVD factor decomposition, dimensional unit checks, Levenberg-Marquardt hazard calibration,
// and bounded-concurrency stress sweep quantiles.
type CreditRiskReport struct {
	UnitsValidated        bool                            `json:"units_validated"`
	SevenYearSpotBps      float64                         `json:"seven_year_spot_bps"`
	SevenYearSlopeBpsPerY float64                         `json:"seven_year_slope_bps_per_y"`
	IntegratedCurveArea   float64                         `json:"integrated_curve_area"`
	ImpliedZSpreadBps     float64                         `json:"implied_z_spread_bps"`
	BrentIterations       int                             `json:"brent_iterations"`
	TensorShape           []int                           `json:"tensor_shape"`
	SingularValues        []float64                       `json:"singular_values"`
	FirstFactorShare      float64                         `json:"first_factor_share"`
	IllConditioned        bool                            `json:"ill_conditioned"`
	CalibratedHazardTheta []float64                       `json:"calibrated_hazard_theta"`
	CalibrationRMSE       float64                         `json:"calibration_rmse"`
	CalibrationConverged  bool                            `json:"calibration_converged"`
	SweepScenarioCount    int                             `json:"sweep_scenario_count"`
	SweepManifestHash     string                          `json:"sweep_manifest_hash"`
	LossDistributionBps   sim.ObjectiveDistribution       `json:"loss_distribution_bps"`
	Comparison            *sim.ScenarioComparisonSummary  `json:"comparison"`
}

// StressRequest configures a CPU-bounded portfolio stress workload over HTTP.
type StressRequest struct {
	Samples    int `json:"samples"`
	SVDRepeats int `json:"svd_repeats"`
	SleepMs    int `json:"sleep_ms,omitempty"`
}

// PopulateCreditDeskBook registers the institutional Chart of Accounts on eng, builds all
// multi-product loan schedules (Fixed Mortgage + Reg Z APR + Payoff, CFPB ADB & CARD Act Revolving
// Credit, ARM, Interest-Only, and Balloon), posts balanced double-entry transactions, and computes
// Trial Balance, Balance Sheet, and Income Statement.
func PopulateCreditDeskBook(eng *ledger.Engine) (*CreditDeskBook, error) {
	if eng == nil {
		return nil, errors.New("standalone: nil ledger.Engine")
	}

	coa := []ledger.AccountSpec{
		{ID: "asset:cash", Name: "Treasury Operating Cash", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:loans_receivable", Name: "Term Loans Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:revolving_receivable", Name: "Revolving Card Principal Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:accrued_interest", Name: "Accrued Interest Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:fees_receivable", Name: "Loan Fees Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "contra_asset:unamortized_fees", Name: "Unamortized Loan Origination Fees", Type: ledger.AccountContraAsset, Currency: "USD"},
		{ID: "liab:escrow_payable", Name: "Borrower Escrow & Overpayment Payable", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "liab:unapplied_cash", Name: "Unapplied Borrower Suspense", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "equity:capital", Name: "Institutional Tier-1 Capital", Type: ledger.AccountEquity, Currency: "USD"},
		{ID: "rev:origination_fees", Name: "Origination & Servicing Fee Income", Type: ledger.AccountRevenue, Currency: "USD"},
		{ID: "rev:interest_income", Name: "Portfolio Interest Income", Type: ledger.AccountRevenue, Currency: "USD"},
		{ID: "exp:funding_cost", Name: "Wholesale Treasury Funding Expense", Type: ledger.AccountExpense, Currency: "USD"},
	}
	for _, spec := range coa {
		if err := eng.RegisterAccount(spec); err != nil && !errors.Is(err, ledger.ErrDuplicateAccount) {
			return nil, fmt.Errorf("register account %s: %w", spec.ID, err)
		}
	}

	origDate := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, time.March, 31, 23, 59, 59, 0, time.UTC)

	// 1. Capitalize institutional treasury ($2,500,000.00 = 250,000,000 cents) and record wholesale funding expense ($1,250.00).
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           "tx_desk_cap_2026",
		IdempotencyKey: "idem_desk_cap_2026",
		Description:    "Institutional Tier-1 treasury capitalization",
		Timestamp:      origDate.Add(8 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: "asset:cash", Type: ledger.EntryDebit, AmountCents: 250_000_000, Currency: "USD", Memo: "Tier-1 cash injection"},
			{AccountID: "equity:capital", Type: ledger.EntryCredit, AmountCents: 250_000_000, Currency: "USD", Memo: "Paid-in institutional capital"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commit capitalization: %w", err)
	}

	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           "tx_desk_funding_q1",
		IdempotencyKey: "idem_desk_funding_q1",
		Description:    "Wholesale warehouse line funding expense",
		Timestamp:      time.Date(2026, time.January, 31, 18, 0, 0, 0, time.UTC),
		Postings: []ledger.Posting{
			{AccountID: "exp:funding_cost", Type: ledger.EntryDebit, AmountCents: 125_000, Currency: "USD", Memo: "Warehouse funding coupon"},
			{AccountID: "asset:cash", Type: ledger.EntryCredit, AmountCents: 125_000, Currency: "USD", Memo: "Cash coupon settlement"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commit funding cost: %w", err)
	}

	// 2. Product A — Fixed-Rate Mortgage + Reg Z Actuarial APR + Early Payoff Quote.
	fixedSpec := ledger.FixedLoanSpec{
		LoanID:                       "MORT-2026-001",
		Profile:                      ledger.LoanProfileMortgage,
		Currency:                     "USD",
		PrincipalMinor:               36_000_000, // $360,000.00
		AnnualRateBps:                650,        // 6.50% contractual note rate
		TermPeriods:                  360,        // 30-year monthly schedule
		PeriodsPerYear:               12,
		OriginationDate:              origDate,
		DayCount:                     ledger.DayCount30_360US,
		Rounding:                     ledger.RoundHalfEven,
		PrepaidFinanceChargesMinor:   360_000, // $3,600.00 origination points (1.00%)
		RecurringExtraPrincipalMinor: 25_000,  // $250.00/mo scheduled curtailment
	}
	fixedSched, err := ledger.GenerateAmortizationSchedule(fixedSpec)
	if err != nil {
		return nil, fmt.Errorf("GenerateAmortizationSchedule: %w", err)
	}
	// First compute exact actuarial APR, then verify disclosed APR rounded to nearest bps satisfies 12 CFR 1026.22 tolerance.
	aprProbe, err := ledger.ComputeActuarialAPR(fixedSpec, fixedSched, fixedSpec.AnnualRateBps)
	if err != nil {
		return nil, fmt.Errorf("ComputeActuarialAPR probe: %w", err)
	}
	fixedAPR, err := ledger.ComputeActuarialAPR(fixedSpec, fixedSched, aprProbe.ActuarialAPRBps)
	if err != nil {
		return nil, fmt.Errorf("ComputeActuarialAPR: %w", err)
	}
	fixedPayoff, err := ledger.QuotePayoff(
		fixedSpec,
		fixedSched,
		12,
		time.Date(2027, time.January, 16, 0, 0, 0, 0, time.UTC),
		5_000, // $50.00 recording/statement fee
	)
	if err != nil {
		return nil, fmt.Errorf("QuotePayoff: %w", err)
	}

	// 3. Product B — CFPB Average Daily Balance (ADB) & CARD Act 12 CFR 1026.53 Revolving Credit Card.
	openingBuckets := []ledger.RevolvingBucketSpec{
		{Type: ledger.BucketPromo, AnnualRateBps: 0, OpeningBalanceMinor: 200_000},            // $2,000.00 @ 0.00% Promo
		{Type: ledger.BucketPurchases, AnnualRateBps: 1999, OpeningBalanceMinor: 350_000},     // $3,500.00 @ 19.99% Purchases
		{Type: ledger.BucketCashAdvance, AnnualRateBps: 2899, OpeningBalanceMinor: 150_000},   // $1,500.00 @ 28.99% Cash Advance
	}
	directAlloc, _ := ledger.AllocateCARDActPayment(
		openingBuckets,
		250_000, // $2,500.00 borrower payment
		20_000,  // $200.00 minimum due -> Promo first, remaining $2,300.00 strictly CashAdvance ($1,500) then Purchases ($800)!
		[]ledger.RevolvingBucketType{ledger.BucketPromo, ledger.BucketPurchases, ledger.BucketCashAdvance},
	)

	revCfg := ledger.RevolvingCycleConfig{
		Currency:                          "USD",
		CycleDays:                         30,
		DaysInYear:                        365,
		CreditLimitMinor:                  2_500_000, // $25,000.00 limit
		PriorStatementBalanceMinor:        700_000,   // $7,000.00 carried balance
		PriorMinPaymentDueMinor:           20_000,    // $200.00 minimum payment due
		PaymentDueDay:                     25,
		PriorStatementPaidInFullByDueDate: false,
		Buckets:                           openingBuckets,
		Events: []ledger.RevolvingCycleEvent{
			{Day: 5, Kind: ledger.EventPurchase, AmountMinor: 60_000},     // +$600.00 purchase
			{Day: 9, Kind: ledger.EventCashAdvance, AmountMinor: 40_000},  // +$400.00 cash advance
			{Day: 12, Kind: ledger.EventPayment, AmountMinor: 250_000},    // -$2,500.00 CARD Act payment
		},
		MinPaymentFloorMinor:   3_500, // $35.00 floor
		MinPaymentPrincipalBps: 100,   // 1.00% of principal + interest + fees
		MinPaymentBucketOrder:  []ledger.RevolvingBucketType{ledger.BucketPromo, ledger.BucketPurchases, ledger.BucketCashAdvance},
	}
	revStmt, err := ledger.SimulateRevolvingCycle(revCfg)
	if err != nil {
		return nil, fmt.Errorf("SimulateRevolvingCycle: %w", err)
	}

	// 4. Product C — ARM, Interest-Only, and Commercial Balloon Schedules.
	armSpec := ledger.ARMLoanSpec{
		LoanID:                "ARM-5-1-002",
		Currency:              "USD",
		PrincipalMinor:        25_000_000, // $250,000.00
		InitialRateBps:        525,        // 5.25% initial fixed rate
		MarginBps:             225,        // +2.25% over index
		IndexPathBps:          []int64{375, 450, 510},
		FixedPeriods:          12,
		ResetFrequencyPeriods: 12,
		TotalTermPeriods:      36,
		InitialCapBps:         200,
		PeriodicCapBps:        150,
		LifetimeCapBps:        500,
		FloorBps:              350,
		PeriodsPerYear:        12,
		OriginationDate:       origDate,
		DayCount:              ledger.DayCount30_360US,
	}
	armSched, err := ledger.GenerateARMSchedule(armSpec)
	if err != nil {
		return nil, fmt.Errorf("GenerateARMSchedule: %w", err)
	}

	ioSpec := ledger.InterestOnlyLoanSpec{
		LoanID:              "IO-BRIDGE-003",
		Currency:            "USD",
		PrincipalMinor:      18_000_000, // $180,000.00
		AnnualRateBps:       700,        // 7.00%
		InterestOnlyPeriods: 6,
		TotalTermPeriods:    24,
		PeriodsPerYear:      12,
		OriginationDate:     origDate,
		DayCount:            ledger.DayCount30_360US,
	}
	ioSched, err := ledger.GenerateInterestOnlySchedule(ioSpec)
	if err != nil {
		return nil, fmt.Errorf("GenerateInterestOnlySchedule: %w", err)
	}

	balloonSpec := ledger.BalloonLoanSpec{
		LoanID:              "BALLOON-CRE-004",
		Currency:            "USD",
		PrincipalMinor:      40_000_000, // $400,000.00
		AnnualRateBps:       625,        // 6.25%
		AmortizationPeriods: 120,        // 10-year amortization basis
		MaturityPeriods:     24,         // 2-year balloon maturity
		PeriodsPerYear:      12,
		OriginationDate:     origDate,
		DayCount:            ledger.DayCount30_360US,
	}
	balloonSched, err := ledger.GenerateBalloonSchedule(balloonSpec)
	if err != nil {
		return nil, fmt.Errorf("GenerateBalloonSchedule: %w", err)
	}

	// 5. Post Double-Entry Loan Servicing & Revolving Card Entries onto eng.
	loanAccts := ledger.LoanLedgerAccounts{
		Currency:                   "USD",
		CashAccountID:              "asset:cash",
		LoanPrincipalAccountID:     "asset:loans_receivable",
		AccruedInterestAccountID:   "asset:accrued_interest",
		FeeReceivableAccountID:     "asset:fees_receivable",
		InterestIncomeAccountID:    "rev:interest_income",
		FeeIncomeAccountID:         "rev:origination_fees",
		UnamortizedFeeAccountID:    "contra_asset:unamortized_fees",
		EscrowOverpaymentAccountID: "liab:escrow_payable",
	}

	// Disburse Fixed Mortgage (withheld points go to contra_asset:unamortized_fees; also recognize 1 month fee amortization).
	if _, err := eng.PostLoanDisbursement(loanAccts, ledger.LoanDisbursementRequest{
		TxID:                        "tx_mort_disb_1",
		IdempotencyKey:              "idem_mort_disb_1",
		LoanID:                      fixedSpec.LoanID,
		PrincipalMinor:              fixedSpec.PrincipalMinor,
		OriginationFeeWithheldMinor: fixedSpec.PrepaidFinanceChargesMinor,
		PostedAt:                    origDate.Add(9 * time.Hour),
	}); err != nil {
		return nil, fmt.Errorf("PostLoanDisbursement mortgage: %w", err)
	}

	m1Mort := fixedSched.Installments[0]
	if _, err := eng.PostInterestAccrual(
		loanAccts,
		"tx_mort_accrual_m1",
		"idem_mort_accrual_m1",
		fixedSpec.LoanID,
		m1Mort.InterestMinor,
		m1Mort.DueDate,
	); err != nil {
		return nil, fmt.Errorf("PostInterestAccrual mortgage: %w", err)
	}
	// Amortize 1/360th of deferred origination fee ($10.00 = 1,000 cents) into fee revenue.
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           "tx_mort_fee_amort_m1",
		IdempotencyKey: "idem_mort_fee_amort_m1",
		Description:    "Monthly origination fee amortization " + fixedSpec.LoanID,
		Timestamp:      m1Mort.DueDate,
		Postings: []ledger.Posting{
			{AccountID: "contra_asset:unamortized_fees", Type: ledger.EntryDebit, AmountCents: 1_000, Currency: "USD", Memo: "Amortize deferred points"},
			{AccountID: "rev:origination_fees", Type: ledger.EntryCredit, AmountCents: 1_000, Currency: "USD", Memo: "Earned origination fee"},
		},
	}); err != nil {
		return nil, fmt.Errorf("amortize origination fee: %w", err)
	}

	mortReceipt, err := eng.PostLoanPaymentWaterfall(loanAccts, ledger.LoanPaymentWaterfallRequest{
		TxID:                    "tx_mort_pay_m1",
		IdempotencyKey:          "idem_mort_pay_m1",
		ExternalRef:             "WIRE-MORT-20260201",
		LoanID:                  fixedSpec.LoanID,
		PaymentMinor:            m1Mort.TotalPaymentMinor + 15_000, // includes $150.00 tax/insurance escrow deposit
		FeesDueMinor:            0,
		AccruedInterestDueMinor: m1Mort.InterestMinor,
		PrincipalBalanceMinor:   m1Mort.ScheduledPrincipalMinor + m1Mort.ExtraPrincipalMinor,
		PostedAt:                m1Mort.DueDate.Add(2 * time.Hour),
	})
	if err != nil {
		return nil, fmt.Errorf("PostLoanPaymentWaterfall mortgage: %w", err)
	}

	// Disburse ARM facility ($250,000 with $2,500 direct origination fee revenue) + Month-1 accrual + payment waterfall.
	armAccts := loanAccts
	armAccts.UnamortizedFeeAccountID = "" // credit rev:origination_fees directly on commercial ARM
	if _, err := eng.PostLoanDisbursement(armAccts, ledger.LoanDisbursementRequest{
		TxID:                        "tx_arm_disb_1",
		IdempotencyKey:              "idem_arm_disb_1",
		LoanID:                      armSpec.LoanID,
		PrincipalMinor:              armSpec.PrincipalMinor,
		OriginationFeeWithheldMinor: 250_000,
		PostedAt:                    origDate.Add(10 * time.Hour),
	}); err != nil {
		return nil, fmt.Errorf("PostLoanDisbursement ARM: %w", err)
	}

	m1ARM := armSched.Installments[0]
	if _, err := eng.PostInterestAccrual(
		armAccts,
		"tx_arm_accrual_m1",
		"idem_arm_accrual_m1",
		armSpec.LoanID,
		m1ARM.InterestMinor,
		m1ARM.DueDate,
	); err != nil {
		return nil, fmt.Errorf("PostInterestAccrual ARM: %w", err)
	}
	armReceipt, err := eng.PostLoanPaymentWaterfall(armAccts, ledger.LoanPaymentWaterfallRequest{
		TxID:                    "tx_arm_pay_m1",
		IdempotencyKey:          "idem_arm_pay_m1",
		ExternalRef:             "WIRE-ARM-20260201",
		LoanID:                  armSpec.LoanID,
		PaymentMinor:            m1ARM.TotalPaymentMinor,
		FeesDueMinor:            0,
		AccruedInterestDueMinor: m1ARM.InterestMinor,
		PrincipalBalanceMinor:   armSpec.PrincipalMinor,
		PostedAt:                m1ARM.DueDate.Add(3 * time.Hour),
	})
	if err != nil {
		return nil, fmt.Errorf("PostLoanPaymentWaterfall ARM: %w", err)
	}

	// Post Revolving Card opening + cycle draws ($8,000.00), CARD Act payment ($2,500.00), and ADB interest accrual.
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           "tx_rev_draws_cycle1",
		IdempotencyKey: "idem_rev_draws_cycle1",
		Description:    "Corporate card CARD-CORP-77 merchant & cash-advance settlements",
		Timestamp:      time.Date(2026, time.February, 10, 12, 0, 0, 0, time.UTC),
		Postings: []ledger.Posting{
			{AccountID: "asset:revolving_receivable", Type: ledger.EntryDebit, AmountCents: 800_000, Currency: "USD", Memo: "Opening + cycle draws"},
			{AccountID: "asset:cash", Type: ledger.EntryCredit, AmountCents: 800_000, Currency: "USD", Memo: "Issuer interchange settlement"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commit revolving draws: %w", err)
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           "tx_rev_payment_cycle1",
		IdempotencyKey: "idem_rev_payment_cycle1",
		Description:    "CARD Act 12 CFR 1026.53 payment allocation CARD-CORP-77",
		Timestamp:      time.Date(2026, time.February, 12, 16, 0, 0, 0, time.UTC),
		Postings: []ledger.Posting{
			{AccountID: "asset:cash", Type: ledger.EntryDebit, AmountCents: revStmt.TotalPaymentsMinor, Currency: "USD", Memo: "Cardholder ACH payment"},
			{AccountID: "asset:revolving_receivable", Type: ledger.EntryCredit, AmountCents: revStmt.TotalPaymentsMinor, Currency: "USD", Memo: "Principal reduction across buckets"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commit revolving payment: %w", err)
	}
	if revStmt.TotalInterestMinor > 0 {
		if _, err := eng.CommitTransaction(ledger.Transaction{
			TxID:           "tx_rev_adb_interest_cycle1",
			IdempotencyKey: "idem_rev_adb_interest_cycle1",
			Description:    "CFPB Average Daily Balance finance charge accrual CARD-CORP-77",
			Timestamp:      time.Date(2026, time.February, 28, 23, 0, 0, 0, time.UTC),
			Postings: []ledger.Posting{
				{AccountID: "asset:accrued_interest", Type: ledger.EntryDebit, AmountCents: revStmt.TotalInterestMinor, Currency: "USD", Memo: "Revolving ADB finance charges"},
				{AccountID: "rev:interest_income", Type: ledger.EntryCredit, AmountCents: revStmt.TotalInterestMinor, Currency: "USD", Memo: "Revolving card interest revenue"},
			},
		}); err != nil {
			return nil, fmt.Errorf("commit revolving interest: %w", err)
		}
	}

	tb, err := eng.TrialBalance("USD")
	if err != nil {
		return nil, fmt.Errorf("TrialBalance: %w", err)
	}
	bs, err := eng.BalanceSheet("USD", asOf)
	if err != nil {
		return nil, fmt.Errorf("BalanceSheet: %w", err)
	}
	is, err := eng.IncomeStatement("USD", origDate, asOf)
	if err != nil {
		return nil, fmt.Errorf("IncomeStatement: %w", err)
	}

	return &CreditDeskBook{
		AsOfDate:                asOf,
		FixedSpec:               fixedSpec,
		FixedSchedule:           fixedSched,
		FixedAPR:                fixedAPR,
		FixedPayoff:             fixedPayoff,
		RevolvingConfig:         revCfg,
		DirectCARDActAllocation: directAlloc,
		RevolvingStatement:      revStmt,
		ARMSpec:                 armSpec,
		ARMSchedule:             armSched,
		IOSpec:                  ioSpec,
		IOSchedule:              ioSched,
		BalloonSpec:             balloonSpec,
		BalloonSchedule:         balloonSched,
		MortgageReceipt:         mortReceipt,
		ARMReceipt:              armReceipt,
		TrialBalance:            tb,
		BalanceSheet:            bs,
		IncomeStatement:         is,
	}, nil
}

// RunCreditRiskAnalysis executes dimensional unit validation (sim), natural cubic spline yield-curve
// interpolation + Brent implied Z-spread root solving (gaussquad), SVD factor decomposition (tensor),
// Levenberg-Marquardt hazard calibration (sim), and bounded-concurrency LHS stress sweeps (sim).
func RunCreditRiskAnalysis(ctx context.Context, stressSamples int, svdRepeats int) (*CreditRiskReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if stressSamples <= 0 {
		stressSamples = 24
	}
	if svdRepeats <= 0 {
		svdRepeats = 1
	}

	// 1. Validate physical/temporal parameters via sim's 7-base SI unit engine.
	if err := sim.ValidateParameterUnits(
		map[string]sim.ParameterQuantity{
			"horizon":     {Value: 365 * 86400, Unit: "s"},
			"hazard_rate": {Value: 0.0185, Unit: "Hz"},
			"lgd_ratio":   {Value: 0.42, Unit: "1"},
		},
		map[string]sim.Dimension{
			"horizon":     {T: 1},
			"hazard_rate": {T: -1},
			"lgd_ratio":   {},
		},
	); err != nil {
		return nil, fmt.Errorf("ValidateParameterUnits: %w", err)
	}

	// 2. Natural cubic spline Treasury spot curve + Brent implied Z-spread solver (5Y 6.25% risky note @ 98.40).
	tenors := []float64{0.5, 1.0, 2.0, 5.0, 10.0, 30.0}
	spotBps := []float64{415.0, 425.0, 438.0, 455.0, 472.0, 495.0}
	spline, err := gaussquad.NewNaturalCubicSpline(tenors, spotBps)
	if err != nil {
		return nil, fmt.Errorf("NewNaturalCubicSpline: %w", err)
	}
	sevenYearSpot := spline.Eval(7.0)
	sevenYearSlope := spline.Derivative(7.0)
	curveArea := spline.Integrate(0.5, 10.0)

	const marketPrice = 98.40
	const couponPct = 6.25
	priceResidual := func(spreadBps float64) float64 {
		pv := 0.0
		for yr := 1; yr <= 5; yr++ {
			t := float64(yr)
			r := (spline.Eval(t) + spreadBps) / 10000.0
			cf := couponPct
			if yr == 5 {
				cf += 100.0
			}
			pv += cf * math.Exp(-r*t)
		}
		return pv - marketPrice
	}
	brentRes, err := gaussquad.BrentRoot(priceResidual, 0.0, 1000.0, gaussquad.BrentOptions{
		XTol:          1e-12,
		FTol:          1e-12,
		MaxIterations: 100,
	})
	if err != nil {
		return nil, fmt.Errorf("BrentRoot implied spread: %w", err)
	}

	// 3. Tensor construction + Golub-Kahan SVD factor risk decomposition across 6 credit cohorts x 4 macro factors.
	rows, cols := 6, 4
	flatExposures := []float64{
		0.82, 0.34, 0.19, 0.11,
		0.76, 0.41, 0.22, 0.09,
		0.44, 0.79, 0.31, 0.14,
		0.39, 0.84, 0.28, 0.18,
		0.25, 0.33, 0.88, 0.27,
		0.61, 0.52, 0.47, 0.36,
	}
	exposureTensor, err := tensor.New([]int{rows, cols}, flatExposures, false)
	if err != nil {
		return nil, fmt.Errorf("tensor.New: %w", err)
	}
	denseExposures := make([][]float64, rows)
	for r := 0; r < rows; r++ {
		denseExposures[r] = make([]float64, cols)
		copy(denseExposures[r], exposureTensor.Data[r*cols:(r+1)*cols])
	}

	var svd *tensor.SVDDecomposition
	for rep := 0; rep < svdRepeats; rep++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		svd, err = tensor.DecomposeSVD(denseExposures)
		if err != nil {
			return nil, fmt.Errorf("DecomposeSVD: %w", err)
		}
	}
	var energySum float64
	for _, s := range svd.S {
		energySum += s * s
	}
	firstShare := 0.0
	if energySum > 0 && len(svd.S) > 0 {
		firstShare = (svd.S[0] * svd.S[0]) / energySum
	}

	// 4. Calibrate credit hazard curve h(u) = theta0 + theta1 * max(0, u - 4.0)^1.3 via Levenberg-Marquardt.
	unempGrid := []float64{3.8, 4.5, 5.2, 6.0, 7.0, 8.2}
	observedLossBps := []float64{42.0, 56.5, 79.8, 112.4, 159.0, 221.6}
	calRes, err := sim.CalibrateLevenbergMarquardt(ctx, sim.CalibrateConfig{
		InitialTheta:  []float64{30.0, 20.0},
		LowerBounds:   []float64{1.0, 0.0},
		UpperBounds:   []float64{300.0, 200.0},
		Observed:      observedLossBps,
		MaxIterations: 80,
		Model: func(cCtx context.Context, theta []float64) ([]float64, error) {
			if err := cCtx.Err(); err != nil {
				return nil, err
			}
			pred := make([]float64, len(unempGrid))
			for i, u := range unempGrid {
				excess := math.Max(0.0, u-4.0)
				pred[i] = theta[0] + theta[1]*math.Pow(excess, 1.3)
			}
			return pred, nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("CalibrateLevenbergMarquardt: %w", err)
	}

	// 5. Bounded-worker Latin Hypercube stress sweep + Pareto scenario comparison.
	sweepRep, err := sim.RunParameterSweep(ctx, sim.SweepConfig{
		Mode: sim.SweepLHS,
		Axes: []sim.SweepAxis{
			{Name: "unemployment_pct", Min: 4.0, Max: 9.0},
			{Name: "rate_shock_bps", Min: -50.0, Max: 275.0},
		},
		LHSSamples: stressSamples,
		Seed:       20261114,
		MaxWorkers: 2,
	}, func(sCtx context.Context, params []float64) ([]float64, error) {
		if err := sCtx.Err(); err != nil {
			return nil, err
		}
		u := params[0]
		shockBps := params[1]
		excess := math.Max(0.0, u-4.0)
		expectedLossBps := calRes.Theta[0] + calRes.Theta[1]*math.Pow(excess, 1.3) + 0.18*math.Max(0.0, shockBps) + 12.0*firstShare
		netMarginBps := (sevenYearSpot + brentRes.Root) - expectedLossBps - 210.0
		return []float64{expectedLossBps, netMarginBps}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("RunParameterSweep: %w", err)
	}

	comp, err := sim.CompareScenarios(sweepRep.Results, 0, []bool{true, false})
	if err != nil {
		return nil, fmt.Errorf("CompareScenarios: %w", err)
	}

	return &CreditRiskReport{
		UnitsValidated:        true,
		SevenYearSpotBps:      math.Round(sevenYearSpot*1e6) / 1e6,
		SevenYearSlopeBpsPerY: math.Round(sevenYearSlope*1e6) / 1e6,
		IntegratedCurveArea:   math.Round(curveArea*1e6) / 1e6,
		ImpliedZSpreadBps:     math.Round(brentRes.Root*1e6) / 1e6,
		BrentIterations:       brentRes.Iterations,
		TensorShape:           append([]int(nil), exposureTensor.Shape...),
		SingularValues:        append([]float64(nil), svd.S...),
		FirstFactorShare:      math.Round(firstShare*1e6) / 1e6,
		IllConditioned:        svd.IllConditioned,
		CalibratedHazardTheta: append([]float64(nil), calRes.Theta...),
		CalibrationRMSE:       math.Round(calRes.RMSE*1e6) / 1e6,
		CalibrationConverged:  calRes.Validity.NumericallyConverged,
		SweepScenarioCount:    len(sweepRep.Results),
		SweepManifestHash:     sweepRep.Manifest.OutputDigestSHA256,
		LossDistributionBps:   comp.Distributions[0],
		Comparison:            comp,
	}, nil
}

// BuildMemoTemplateData constructs the deterministic Blade template state and lossless
// PortableMoney / int64 JSON payload shared identically by standalone and mvc.App renders.
func BuildMemoTemplateData(book *CreditDeskBook, risk *CreditRiskReport, holderName string) (map[string]any, []byte, error) {
	if book == nil || risk == nil {
		return nil, nil, errors.New("standalone: nil book or risk report")
	}

	var holder any
	if strings.TrimSpace(holderName) != "" {
		holder = map[string]any{
			"name":         strings.TrimSpace(holderName),
			"jurisdiction": "US-NY Institutional",
		}
	}

	totalAssetsMoney := view.NewPortableMoney(book.BalanceSheet.TotalAssetsMinor, "USD", 2)
	netIncomeMoney := view.NewPortableMoney(book.IncomeStatement.NetIncomeMinor, "USD", 2)
	mortPayoffMoney := view.NewPortableMoney(book.FixedPayoff.NetPayoffAfterFeeRebateMinor, "USD", 2)

	portableRaw, err := view.EncodePortableState(map[string]any{
		"total_assets":             totalAssetsMoney,
		"net_income":               netIncomeMoney,
		"mortgage_net_payoff":      mortPayoffMoney,
		"trial_balance_debits_i64": book.TrialBalance.TotalDebitMinor,
		"settlement_snowflake_i64": int64(9_007_199_254_741_777),
		"revolving_closing_minor":  book.RevolvingStatement.StatementClosingMinor,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("EncodePortableState: %w", err)
	}

	facilities := []map[string]any{
		{
			"id":         book.FixedSpec.LoanID,
			"product":    "30Y Fixed Mortgage (Reg Z Verified)",
			"principal":  view.NewPortableMoney(book.FixedSpec.PrincipalMinor, "USD", 2),
			"rate_label": book.FixedAPR.ExactAPRDecimal,
		},
		{
			"id":         "CARD-CORP-77",
			"product":    "CFPB ADB & CARD Act Revolving Line",
			"principal":  view.NewPortableMoney(book.RevolvingStatement.StatementClosingMinor, "USD", 2),
			"rate_label": "0.00% / 19.99% / 28.99% Multi-Bucket",
		},
		{
			"id":         book.ARMSpec.LoanID,
			"product":    "Commercial SOFR ARM (Capped Recast)",
			"principal":  view.NewPortableMoney(book.ARMSpec.PrincipalMinor, "USD", 2),
			"rate_label": "5.25% Initial + 225 bps Margin",
		},
		{
			"id":         book.IOSpec.LoanID,
			"product":    "6M Interest-Only Bridge Facility",
			"principal":  view.NewPortableMoney(book.IOSpec.PrincipalMinor, "USD", 2),
			"rate_label": "7.00% IO -> Recast P&I",
		},
		{
			"id":         book.BalloonSpec.LoanID,
			"product":    "Commercial Real Estate Balloon",
			"principal":  view.NewPortableMoney(book.BalloonSpec.PrincipalMinor, "USD", 2),
			"rate_label": "6.25% (120m Amort / 24m Maturity)",
		},
	}

	data := map[string]any{
		"account": map[string]any{
			"code":   "INST-DESK-001",
			"holder": holder,
		},
		"totalAssets":       totalAssetsMoney,
		"netIncome":         netIncomeMoney,
		"mortgageAPR":       book.FixedAPR.ExactAPRDecimal,
		"impliedSpreadBps":  fmt.Sprintf("%.2f", risk.ImpliedZSpreadBps),
		"balanced":          book.TrialBalance.Balanced && book.BalanceSheet.Balanced,
		"facilities":        facilities,
		"committeeNotes":    "**Credit Committee Approved** — Reference [Reg Z Schedule](https://treasury.rawgo.example/regz) and block [Unsafe Action](javascript:alert(1)).",
		"portableStateJSON": string(portableRaw),
	}
	return data, portableRaw, nil
}

// RenderCreditMemo renders the institutional credit memo through viewEng using templateName
// (e.g. "desk.memo") when root views are configured, falling back to DefaultMemoBladeTemplate.
func RenderCreditMemo(viewEng *view.Engine, templateName string, book *CreditDeskBook, risk *CreditRiskReport, holderName string) (string, []byte, error) {
	if viewEng == nil {
		viewEng = view.NewEngine(view.NewAssetManager("/assets"), nil)
	}
	data, portableRaw, err := BuildMemoTemplateData(book, risk, holderName)
	if err != nil {
		return "", nil, err
	}
	if strings.TrimSpace(templateName) != "" {
		if rendered, rErr := viewEng.RenderBladeFragment(templateName, data); rErr == nil {
			return rendered, portableRaw, nil
		}
	}
	rendered, err := viewEng.RenderBladeString(DefaultMemoBladeTemplate, data)
	if err != nil {
		return "", nil, err
	}
	return rendered, portableRaw, nil
}

// StatementsPayload returns the canonical JSON-serializable accounting + risk summary served
// across HTTP, WebSocket, and custom TCP on the Credit Desk.
func StatementsPayload(book *CreditDeskBook, risk *CreditRiskReport) map[string]any {
	return map[string]any{
		"trial_balance":    book.TrialBalance,
		"balance_sheet":    book.BalanceSheet,
		"income_statement": book.IncomeStatement,
		"risk_summary": map[string]any{
			"seven_year_spot_bps":  risk.SevenYearSpotBps,
			"implied_z_spread_bps": risk.ImpliedZSpreadBps,
			"first_factor_share":   risk.FirstFactorShare,
			"loss_p95_bps":         risk.LossDistributionBps.P95,
			"sweep_manifest_hash":  risk.SweepManifestHash,
		},
	}
}

// LoansPayload returns the canonical JSON-serializable loan schedules, Reg Z APR, payoff quote,
// and CARD Act revolving statement served identically by standalone and mvc.App.
func LoansPayload(book *CreditDeskBook) map[string]any {
	return map[string]any{
		"fixed_mortgage": map[string]any{
			"spec":     book.FixedSpec,
			"schedule": book.FixedSchedule,
			"apr":      book.FixedAPR,
			"payoff":   book.FixedPayoff,
			"receipt":  book.MortgageReceipt,
		},
		"revolving_credit": map[string]any{
			"config":                book.RevolvingConfig,
			"direct_card_act_alloc": book.DirectCARDActAllocation,
			"statement":             book.RevolvingStatement,
		},
		"structured_products": map[string]any{
			"arm_schedule":     book.ARMSchedule,
			"arm_receipt":      book.ARMReceipt,
			"io_schedule":      book.IOSchedule,
			"balloon_schedule": book.BalloonSchedule,
		},
	}
}

// ExecuteBoundedStress runs a CPU-bounded SVD + LHS stress workload inside budget,
// supporting cooperative sleep/work steps so overload backpressure and cancellation are deterministic.
func ExecuteBoundedStress(ctx context.Context, budget *unified.CPUExecutionBudget, req StressRequest) (*CreditRiskReport, error) {
	samples := req.Samples
	if samples <= 0 {
		samples = 32
	}
	if samples > 2000 {
		samples = 2000
	}
	repeats := req.SVDRepeats
	if repeats <= 0 {
		repeats = 12
	}
	if repeats > 2000 {
		repeats = 2000
	}
	sleepDur := time.Duration(req.SleepMs) * time.Millisecond
	if sleepDur > 2*time.Second {
		sleepDur = 2 * time.Second
	}

	var out *CreditRiskReport
	runFn := func(runCtx context.Context) error {
		if sleepDur > 0 {
			timer := time.NewTimer(sleepDur)
			select {
			case <-runCtx.Done():
				timer.Stop()
				return runCtx.Err()
			case <-timer.C:
			}
		}
		rep, err := RunCreditRiskAnalysis(runCtx, samples, repeats)
		if err != nil {
			return err
		}
		out = rep
		return nil
	}

	if budget == nil {
		if err := runFn(ctx); err != nil {
			return nil, err
		}
		return out, nil
	}
	if err := budget.Execute(ctx, runFn); err != nil {
		return nil, err
	}
	return out, nil
}

// WriteStressHTTPResponse executes a StressRequest under budget and maps overload to 429 Too Many Requests
// and caller/deadline cancellation to 408 Request Timeout.
func WriteStressHTTPResponse(w http.ResponseWriter, r *http.Request, budget *unified.CPUExecutionBudget) (*CreditRiskReport, int) {
	var req StressRequest
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_json", "detail": err.Error()})
				return nil, http.StatusBadRequest
			}
		}
	}

	rep, err := ExecuteBoundedStress(r.Context(), budget, req)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case errors.Is(err, unified.ErrCPUExecutionOverloaded) || errors.Is(err, unified.ErrOverloaded):
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":  "cpu_budget_overloaded",
				"status": http.StatusTooManyRequests,
				"detail": err.Error(),
			})
			return nil, http.StatusTooManyRequests
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || r.Context().Err() != nil:
			w.WriteHeader(http.StatusRequestTimeout)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":  "request_cancelled",
				"status": http.StatusRequestTimeout,
				"detail": err.Error(),
			})
			return nil, http.StatusRequestTimeout
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "stress_failed", "detail": err.Error()})
			return nil, http.StatusInternalServerError
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(rep)
	return rep, http.StatusOK
}

// Desk is the standalone Enterprise Credit Desk composed directly from RawGo primitives
// without importing or bootstrapping mvc.
type Desk struct {
	Ledger       *ledger.Engine
	Book         *CreditDeskBook
	BaselineRisk *CreditRiskReport
	Settlement   *SettlementAndSCRASummary
	InstantRails *InstantClearingShowcaseSummary
	Views        *view.Engine
	Router       *router.Router
	Server       *unified.Server
	ViewsDir     string
}

// NewDesk constructs a standalone single-port Enterprise Credit Desk on addr ("127.0.0.1:0" supported)
// serving HTTP, WebSocket, custom TCP ("DESK ..."), and custom UDP ("DUDP:...") guarded by cpuCfg.
func NewDesk(addr string, viewsDir string, cpuCfg unified.CPUExecutionConfig) (*Desk, error) {
	if strings.TrimSpace(addr) == "" {
		addr = "127.0.0.1:0"
	}

	eng := ledger.NewEngine()
	book, err := PopulateCreditDeskBook(eng)
	if err != nil {
		return nil, err
	}
	risk, err := RunCreditRiskAnalysis(context.Background(), 24, 2)
	if err != nil {
		return nil, err
	}
	settlement, err := RunSettlementAndSCRASuite()
	if err != nil {
		return nil, err
	}
	instantRails, err := RunInstantClearingSuite()
	if err != nil {
		return nil, err
	}

	viewEng := view.NewEngine(view.NewAssetManager("/assets"), nil)
	if strings.TrimSpace(viewsDir) != "" {
		if absDir, absErr := filepath.Abs(viewsDir); absErr == nil {
			if st, stErr := os.Stat(absDir); stErr == nil && st.IsDir() {
				viewEng.SetRoot(absDir)
				viewsDir = absDir
			}
		}
	}

	srvCfg := unified.DefaultServerConfig()
	srvCfg.Addr = addr
	srvCfg.CPUBudgetConfig = cpuCfg
	srvCfg.ShutdownTimeout = 5 * time.Second

	srv, err := unified.NewServer(srvCfg)
	if err != nil {
		return nil, fmt.Errorf("unified.NewServer: %w", err)
	}

	rt := router.New()
	desk := &Desk{
		Ledger:       eng,
		Book:         book,
		BaselineRisk: risk,
		Settlement:   settlement,
		InstantRails: instantRails,
		Views:        viewEng,
		Router:       rt,
		Server:       srv,
		ViewsDir:     viewsDir,
	}

	// Register HTTP routes on standalone router.Router.
	rt.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"mode":     "standalone",
			"port":     srv.Port(),
			"balanced": book.TrialBalance.Balanced && book.BalanceSheet.Balanced,
		})
	}).Name("desk.healthz")

	rt.Get("/_view/manifest", viewEng.ViewManifestHandler().ServeHTTP).Name("desk.view.manifest")

	deskGroup := rt.Group("/desk")
	deskGroup.Get("/statements", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(StatementsPayload(book, risk))
	}).Name("desk.statements")

	deskGroup.Get("/loans", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(LoansPayload(book))
	}).Name("desk.loans")

	deskGroup.Get("/settlement", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(settlement)
	}).Name("desk.settlement")

	deskGroup.Get("/instant-rails", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(instantRails)
	}).Name("desk.instant_rails")

	deskGroup.Get("/memo", func(w http.ResponseWriter, r *http.Request) {
		holderName := "Meridian Sovereign Holdings LLC"
		if r.URL.Query().Get("anonymous") == "1" {
			holderName = ""
		} else if custom := strings.TrimSpace(r.URL.Query().Get("holder")); custom != "" {
			holderName = custom
		}
		htmlOut, _, rErr := RenderCreditMemo(viewEng, "desk.memo", book, risk, holderName)
		if rErr != nil {
			http.Error(w, rErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, htmlOut)
	}).Name("desk.memo")

	stressHandler := func(w http.ResponseWriter, r *http.Request) {
		WriteStressHTTPResponse(w, r, srv.CPUBudget())
	}
	deskGroup.Post("/risk/stress", stressHandler).Name("desk.risk.stress")
	rt.Post("/api/desk/risk/stress", stressHandler).Name("api.desk.risk.stress")

	if err := srv.SetHTTPHandler(rt); err != nil {
		return nil, fmt.Errorf("SetHTTPHandler: %w", err)
	}

	// Register WebSocket RPC routes on the same unified port (/ws).
	srv.WS().On("desk.health", func(c *unified.WSContext) error {
		return c.Reply(200, map[string]any{
			"status": "ok",
			"port":   srv.Port(),
			"mode":   "standalone",
		})
	})
	srv.WS().On("desk.statements", func(c *unified.WSContext) error {
		return c.Reply(200, StatementsPayload(book, risk))
	})
	srv.WS().On("desk.instant_rails", func(c *unified.WSContext) error {
		return c.Reply(200, instantRails)
	})

	// Register custom line-oriented TCP wire service ("DESK HEALTH\n", "DESK STATEMENTS\n", "DESK INSTANT\n") on the same port.
	if err := srv.RegisterTCPService(unified.TCPService{
		Name:        "credit-wire",
		Prefix:      []byte("DESK "),
		IdleTimeout: 5 * time.Second,
		ConnHandler: func(ctx context.Context, conn net.Conn) error {
			defer conn.Close()
			scanner := bufio.NewScanner(conn)
			scanner.Buffer(make([]byte, 4096), 64*1024)
			for scanner.Scan() {
				if err := ctx.Err(); err != nil {
					return err
				}
				line := strings.TrimSpace(scanner.Text())
				var resp map[string]any
				switch line {
				case "DESK HEALTH":
					resp = map[string]any{"status": "ok", "protocol": "credit-wire", "port": srv.Port()}
				case "DESK STATEMENTS":
					resp = map[string]any{
						"balanced":           book.TrialBalance.Balanced && book.BalanceSheet.Balanced,
						"total_assets_minor": book.BalanceSheet.TotalAssetsMinor,
						"net_income_minor":   book.IncomeStatement.NetIncomeMinor,
						"mortgage_apr":       book.FixedAPR.ExactAPRDecimal,
						"implied_spread_bps": risk.ImpliedZSpreadBps,
					}
				case "DESK INSTANT":
					resp = map[string]any{
						"network":                  instantRails.RailSnapshot.Network,
						"prefunded_reserve_minor":  instantRails.RailSnapshot.PrefundedReserveMinor,
						"in_flight_minor":          instantRails.RailSnapshot.InFlightHoldMinor,
						"settled_count":            instantRails.RailSnapshot.SettledCount,
						"partially_returned_count": instantRails.RailSnapshot.PartiallyReturnedCount,
						"rejected_count":           instantRails.RailSnapshot.RejectedCount,
						"returned_volume_minor":    instantRails.RailSnapshot.ReturnedVolumeMinor,
						"balanced":                 instantRails.TrialBalance.Balanced,
					}
				default:
					resp = map[string]any{"error": "unknown_command", "line": line}
				}
				raw, _ := json.Marshal(resp)
				raw = append(raw, '\n')
				if _, wErr := conn.Write(raw); wErr != nil {
					return wErr
				}
			}
			return scanner.Err()
		},
	}); err != nil {
		return nil, fmt.Errorf("RegisterTCPService: %w", err)
	}

	// Register custom UDP datagram service ("DUDP:HEALTH", "DUDP:SUMMARY") on the exact same numeric port.
	if err := srv.RegisterUDPService(unified.UDPService{
		Name:                   "credit-udp",
		Prefix:                 []byte("DUDP:"),
		MaxAmplificationFactor: 16,
		Handler: func(_ context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
			cmd := strings.TrimSpace(string(packet[len("DUDP:"):]))
			var reply string
			switch cmd {
			case "HEALTH":
				reply = fmt.Sprintf("DUDP:OK port=%d balanced=%t", srv.Port(), book.TrialBalance.Balanced)
			default:
				reply = fmt.Sprintf(
					"DUDP:ASSETS=%d NETINC=%d APR=%s",
					book.BalanceSheet.TotalAssetsMinor,
					book.IncomeStatement.NetIncomeMinor,
					book.FixedAPR.ExactAPRDecimal,
				)
			}
			_, wErr := pc.WriteTo([]byte(reply), remoteAddr)
			return wErr
		},
	}); err != nil {
		return nil, fmt.Errorf("RegisterUDPService: %w", err)
	}

	return desk, nil
}

// Start binds the coordinated single-port TCP + UDP listeners and begins serving HTTP, WS, TCP, and UDP.
func (d *Desk) Start(ctx context.Context) error {
	return d.Server.Start(ctx)
}

// Addr returns the bound host:port address of the unified server.
func (d *Desk) Addr() string {
	return d.Server.Addr()
}

// Port returns the bound numeric port shared by TCP and UDP.
func (d *Desk) Port() int {
	return d.Server.Port()
}

// Shutdown gracefully drains HTTP, WebSocket, custom TCP, and custom UDP traffic.
func (d *Desk) Shutdown(ctx context.Context) error {
	return d.Server.Shutdown(ctx)
}
