package ledger

import (
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurrencyScalesAndRationalRoundingPolicies(t *testing.T) {
	scaleChecks := []struct {
		cur   string
		scale int
		minor int64
		fmt   string
	}{
		{"JPY", 0, 15840, "15840"},
		{"KRW", 0, -900, "-900"},
		{"USD", 2, 123456, "1234.56"},
		{"EUR", 2, -5, "-0.05"},
		{"KWD", 3, 42005, "42.005"},
		{"BHD", 3, -7, "-0.007"},
	}
	for _, tc := range scaleChecks {
		sc, err := CurrencyScale(tc.cur)
		if err != nil || sc != tc.scale {
			t.Fatalf("CurrencyScale(%q) = (%d, %v), want %d", tc.cur, sc, err, tc.scale)
		}
		formatted, err := FormatMinorAmount(tc.minor, tc.cur)
		if err != nil || formatted != tc.fmt {
			t.Fatalf("FormatMinorAmount(%d, %q) = (%q, %v), want %q", tc.minor, tc.cur, formatted, err, tc.fmt)
		}
	}
	if _, err := CurrencyScale("XYZ"); !errors.Is(err, ErrUnsupportedCurrency) {
		t.Fatalf("expected ErrUnsupportedCurrency, got %v", err)
	}

	// Exact rational rounding tie-breaking
	// 5/2 = 2.5 -> HalfEven=2, HalfUp=3, Down=2, Up=3
	// 7/2 = 3.5 -> HalfEven=4, HalfUp=4, Down=3, Up=4
	// -5/2 = -2.5 -> HalfEven=-2, HalfUp=-3, Down=-2, Up=-3
	r25 := big.NewRat(5, 2)
	r35 := big.NewRat(7, 2)
	rn25 := big.NewRat(-5, 2)

	checkRound := func(r *big.Rat, m RoundingMode, want int64) {
		t.Helper()
		got, err := RoundRatToInt64(r, m)
		if err != nil || got != want {
			t.Fatalf("RoundRatToInt64(%s, %s) = (%d, %v), want %d", r.String(), m, got, err, want)
		}
	}
	checkRound(r25, RoundHalfEven, 2)
	checkRound(r35, RoundHalfEven, 4)
	checkRound(rn25, RoundHalfEven, -2)

	checkRound(r25, RoundHalfUp, 3)
	checkRound(r35, RoundHalfUp, 4)
	checkRound(rn25, RoundHalfUp, -3)

	checkRound(r25, RoundDown, 2)
	checkRound(rn25, RoundDown, -2)
	checkRound(r25, RoundUp, 3)
	checkRound(rn25, RoundUp, -3)
}

func TestMultiCurrencyChartOfAccountsIdempotencyReversalsStatementsAndJournal(t *testing.T) {
	tmpDir := t.TempDir()
	journalPath := filepath.Join(tmpDir, "ledger.rgj")

	fj, err := OpenFileJournal(journalPath)
	if err != nil {
		t.Fatalf("OpenFileJournal create failed: %v", err)
	}
	eng := NewEngine()
	eng.AttachJournal(fj)

	// Register USD and EUR Chart-of-Accounts across all 7 AccountTypes
	specs := []AccountSpec{
		{ID: "usd:cash", Name: "USD Operating Cash", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:ar", Name: "USD Accounts Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:allow_doubtful", Name: "Allowance for Doubtful Accounts", Type: AccountContraAsset, Currency: "USD"},
		{ID: "usd:ap", Name: "USD Accounts Payable", Type: AccountLiability, Currency: "USD"},
		{ID: "usd:debt_discount", Name: "Unamortized Debt Discount", Type: AccountContraLiability, Currency: "USD"},
		{ID: "usd:equity", Name: "Common Equity", Type: AccountEquity, Currency: "USD"},
		{ID: "usd:fx_clearing", Name: "USD FX Clearing", Type: AccountLiability, Currency: "USD"},
		{ID: "usd:rev", Name: "USD Service Revenue", Type: AccountRevenue, Currency: "USD"},
		{ID: "usd:exp", Name: "USD Cloud Hosting Expense", Type: AccountExpense, Currency: "USD"},
		{ID: "eur:cash", Name: "EUR Operating Cash", Type: AccountAsset, Currency: "EUR"},
		{ID: "eur:fx_clearing", Name: "EUR FX Clearing", Type: AccountLiability, Currency: "EUR"},
		{ID: "eur:rev", Name: "EUR Service Revenue", Type: AccountRevenue, Currency: "EUR"},
	}
	for _, sp := range specs {
		if err := eng.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount(%s) failed: %v", sp.ID, err)
		}
	}

	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 3, 15, 9, 0, 0, 0, time.UTC)

	// 1. Capital contribution: Dr Cash $50,000 / Cr Equity $50,000 (with ExternalRef & IdempotencyKey)
	capTx := Transaction{
		TxID:           "tx-cap-1",
		IdempotencyKey: "idem-cap-1",
		ExternalRef:    "WIRE-1001",
		Description:    "seed equity injection",
		Timestamp:      t0,
		Postings: []Posting{
			{AccountID: "usd:cash", Type: EntryDebit, AmountCents: 5_000_000},
			{AccountID: "usd:equity", Type: EntryCredit, AmountCents: 5_000_000},
		},
	}
	committedCap, err := eng.CommitTransaction(capTx)
	if err != nil {
		t.Fatalf("capital CommitTransaction failed: %v", err)
	}

	// Idempotent replay with identical IdempotencyKey + payload must NOT double-post!
	replayedCap, err := eng.CommitTransaction(capTx)
	if err != nil {
		t.Fatalf("idempotent replay failed: %v", err)
	}
	if replayedCap.StateRoot != committedCap.StateRoot || eng.Balance("usd:cash") != 5_000_000 {
		t.Fatalf("idempotent replay mutated balance or root: bal=%d", eng.Balance("usd:cash"))
	}

	// Reusing IdempotencyKey with different postings must fail with ErrIdempotencyConflict
	conflictTx := capTx
	conflictTx.TxID = "tx-cap-conflict"
	conflictTx.Postings = []Posting{
		{AccountID: "usd:cash", Type: EntryDebit, AmountCents: 9_999_999},
		{AccountID: "usd:equity", Type: EntryCredit, AmountCents: 9_999_999},
	}
	if _, err := eng.CommitTransaction(conflictTx); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	// Duplicate TxID without matching IdempotencyKey must fail with ErrDuplicateTxID
	dupTx := Transaction{
		TxID:        "tx-cap-1",
		Description: "duplicate id attempt",
		Postings: []Posting{
			{AccountID: "usd:cash", Type: EntryDebit, AmountCents: 1000},
			{AccountID: "usd:rev", Type: EntryCredit, AmountCents: 1000},
		},
	}
	if _, err := eng.CommitTransaction(dupTx); !errors.Is(err, ErrDuplicateTxID) {
		t.Fatalf("expected ErrDuplicateTxID, got %v", err)
	}

	// 2. Multi-currency conservation: directly netting USD against EUR without per-currency FX clearing MUST fail!
	badFX := Transaction{
		TxID:        "tx-bad-fx",
		Description: "unbalanced cross-currency netting",
		Postings: []Posting{
			{AccountID: "usd:cash", Type: EntryDebit, AmountCents: 108_000},
			{AccountID: "eur:rev", Type: EntryCredit, AmountCents: 108_000},
		},
	}
	if _, err := eng.CommitTransaction(badFX); !errors.Is(err, ErrUnbalancedPostings) {
		t.Fatalf("expected ErrUnbalancedPostings when netting USD vs EUR directly, got %v", err)
	}

	// Valid multi-currency FX settlement with balanced FX clearing legs per currency
	goodFX := Transaction{
		TxID:        "tx-good-fx",
		ExternalRef: "FX-2001",
		Description: "EUR invoice settled into USD via FX clearing",
		Timestamp:   t1,
		Postings: []Posting{
			{AccountID: "usd:cash", Type: EntryDebit, AmountCents: 108_000},
			{AccountID: "usd:fx_clearing", Type: EntryCredit, AmountCents: 108_000},
			{AccountID: "eur:fx_clearing", Type: EntryDebit, AmountCents: 100_000},
			{AccountID: "eur:rev", Type: EntryCredit, AmountCents: 100_000},
		},
	}
	if _, err := eng.CommitTransaction(goodFX); err != nil {
		t.Fatalf("balanced multi-currency FX CommitTransaction failed: %v", err)
	}

	// 3. Revenue, Expense, Contra-Asset/Contra-Liability, and Reversal
	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "tx-rev-1",
		ExternalRef: "ACH-3001",
		Description: "subscription revenue",
		Timestamp:   t1,
		Postings: []Posting{
			{AccountID: "usd:cash", Type: EntryDebit, AmountCents: 250_000},
			{AccountID: "usd:rev", Type: EntryCredit, AmountCents: 250_000},
		},
	}); err != nil {
		t.Fatalf("tx-rev-1 failed: %v", err)
	}

	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "tx-exp-1",
		ExternalRef: "ACH-3002",
		Description: "hosting invoice paid",
		Timestamp:   t2,
		Postings: []Posting{
			{AccountID: "usd:exp", Type: EntryDebit, AmountCents: 60_000},
			{AccountID: "usd:cash", Type: EntryCredit, AmountCents: 60_000},
		},
	}); err != nil {
		t.Fatalf("tx-exp-1 failed: %v", err)
	}

	// Accidental duplicate expense posted then reversed via ReverseTransaction
	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "tx-err-exp",
		Description: "erroneous duplicate charge",
		Timestamp:   t2,
		Postings: []Posting{
			{AccountID: "usd:exp", Type: EntryDebit, AmountCents: 15_000},
			{AccountID: "usd:cash", Type: EntryCredit, AmountCents: 15_000},
		},
	}); err != nil {
		t.Fatalf("tx-err-exp failed: %v", err)
	}

	revTx, err := eng.ReverseTransaction("tx-err-exp", "tx-err-exp-rev", "duplicate billing reversal", t3)
	if err != nil {
		t.Fatalf("ReverseTransaction failed: %v", err)
	}
	if revTx.ReversalOfTxID != "tx-err-exp" {
		t.Fatalf("expected ReversalOfTxID='tx-err-exp', got %q", revTx.ReversalOfTxID)
	}
	// Second reversal attempt must fail with ErrAlreadyReversed
	if _, err := eng.ReverseTransaction("tx-err-exp", "tx-err-exp-rev-2", "second attempt", t3); !errors.Is(err, ErrAlreadyReversed) {
		t.Fatalf("expected ErrAlreadyReversed, got %v", err)
	}

	// 4. Verify TrialBalance, IncomeStatement, BalanceSheet, and AccountStatement
	tbUSD, err := eng.TrialBalance("USD")
	if err != nil || !tbUSD.Balanced {
		t.Fatalf("USD TrialBalance failed or unbalanced: %+v, err=%v", tbUSD, err)
	}
	tbEUR, err := eng.TrialBalance("EUR")
	if err != nil || !tbEUR.Balanced {
		t.Fatalf("EUR TrialBalance failed or unbalanced: %+v, err=%v", tbEUR, err)
	}

	incUSD, err := eng.IncomeStatement("USD", t0, t3)
	if err != nil {
		t.Fatalf("IncomeStatement failed: %v", err)
	}
	// Revenue = 250,000; Expense = 60,000 + 15,000 - 15,000 = 60,000 => NetIncome = 190,000
	if incUSD.TotalRevenueMinor != 250_000 || incUSD.TotalExpenseMinor != 60_000 || incUSD.NetIncomeMinor != 190_000 {
		t.Fatalf("unexpected IncomeStatement: %+v", incUSD)
	}

	bsUSD, err := eng.BalanceSheet("USD", t3)
	if err != nil || !bsUSD.Balanced {
		t.Fatalf("USD BalanceSheet failed or unbalanced: %+v, err=%v", bsUSD, err)
	}
	// USD Cash = 5,000,000 + 108,000 + 250,000 - 60,000 = 5,298,000
	// USD Liabilities (fx_clearing) = 108,000; Paid-in Equity = 5,000,000; Net Income = 190,000 => L + E = 5,298,000!
	if bsUSD.TotalAssetsMinor != 5_298_000 || bsUSD.TotalLiabilitiesMinor != 108_000 || bsUSD.TotalEquityMinor != 5_190_000 {
		t.Fatalf("unexpected BalanceSheet totals: %+v", bsUSD)
	}

	acctStmt, err := eng.AccountStatement("usd:cash", t1, t3)
	if err != nil {
		t.Fatalf("AccountStatement failed: %v", err)
	}
	if acctStmt.OpeningBalanceMinor != 5_000_000 || acctStmt.ClosingBalanceMinor != 5_298_000 {
		t.Fatalf("unexpected AccountStatement opening=%d closing=%d", acctStmt.OpeningBalanceMinor, acctStmt.ClosingBalanceMinor)
	}

	// 5. External Statement Reconciliation (Matched, AmountMismatch, LedgerOnly, StatementOnly)
	recRep, err := eng.ReconcileExternalStatement("usd:cash", []ExternalStatementLine{
		{StatementLineID: "B-1", Reference: "WIRE-1001", SignedDeltaMinor: 5_000_000, PostedAt: t0},
		{StatementLineID: "B-2", Reference: "FX-2001", SignedDeltaMinor: 108_000, PostedAt: t1},
		{StatementLineID: "B-3", Reference: "ACH-3001", SignedDeltaMinor: 249_500, PostedAt: t1}, // $5.00 processor fee discrepancy -> AmountMismatch!
		{StatementLineID: "B-4", Reference: "BANK-FEE-99", SignedDeltaMinor: -2_500, PostedAt: t3}, // StatementOnly!
	})
	if err != nil {
		t.Fatalf("ReconcileExternalStatement failed: %v", err)
	}
	if recRep.IsReconciled {
		t.Fatalf("expected IsReconciled=false when discrepancies exist")
	}
	if len(recRep.Matched) != 2 || len(recRep.AmountMismatches) != 1 || len(recRep.StatementOnly) != 1 || len(recRep.LedgerOnly) != 3 {
		t.Fatalf("unexpected reconciliation counts: matched=%d mismatch=%d stmtOnly=%d ledgerOnly=%d",
			len(recRep.Matched), len(recRep.AmountMismatches), len(recRep.StatementOnly), len(recRep.LedgerOnly))
	}

	// 6. Close FileJournal, reopen, and verify exact crash-safe CRC32C replay!
	expectedRoot := eng.ProveAccount("usd:cash").RootHash
	if err := fj.Close(); err != nil {
		t.Fatalf("FileJournal.Close failed: %v", err)
	}

	fjReopen, err := OpenFileJournal(journalPath)
	if err != nil {
		t.Fatalf("OpenFileJournal reopen failed: %v", err)
	}
	replayedEng, err := fjReopen.Replay()
	if err != nil {
		t.Fatalf("FileJournal.Replay failed: %v", err)
	}
	_ = fjReopen.Close()

	if replayedEng.Balance("usd:cash") != 5_298_000 || replayedEng.ProveAccount("usd:cash").RootHash != expectedRoot {
		t.Fatalf("replayed engine state mismatch: bal=%d", replayedEng.Balance("usd:cash"))
	}
	// Reversal lock must also survive journal replay
	if _, err := replayedEng.ReverseTransaction("tx-err-exp", "tx-after-replay", "dup", t3); !errors.Is(err, ErrAlreadyReversed) {
		t.Fatalf("expected ErrAlreadyReversed after journal replay, got %v", err)
	}

	// Corrupt 1 byte inside the journal payload and confirm OpenFileJournal detects CRC32C corruption!
	rawBytes, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("ReadFile journal: %v", err)
	}
	rawBytes[len(rawBytes)-5] ^= 0xFF
	corruptPath := filepath.Join(tmpDir, "corrupt.rgj")
	if err := os.WriteFile(corruptPath, rawBytes, 0o600); err != nil {
		t.Fatalf("WriteFile corrupt journal: %v", err)
	}
	if _, err := OpenFileJournal(corruptPath); !errors.Is(err, ErrJournalCorrupted) {
		t.Fatalf("expected ErrJournalCorrupted on bit-flipped journal, got %v", err)
	}
}

func TestFixedRateAmortizingLoansDayCountsEdgeCasesPayoffAndRegZAPR(t *testing.T) {
	// 1. Verify exact principal conservation across Mortgage/Vehicle/Personal, currencies, and all 5 day-count conventions
	conventions := []DayCountConvention{
		DayCount30_360US,
		DayCount30E_360,
		DayCountActual365,
		DayCountActual360,
		DayCountActualActualISDA,
	}
	for _, dc := range conventions {
		sched, err := GenerateAmortizationSchedule(FixedLoanSpec{
			LoanID:          "mort-" + string(dc),
			Profile:         LoanProfileMortgage,
			Currency:        "USD",
			PrincipalMinor:  35_000_000, // $350,000.00
			AnnualRateBps:   625,        // 6.25%
			TermPeriods:     360,
			PeriodsPerYear:  12,
			OriginationDate: time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC), // spans leap year 2024 & non-leap years
			DayCount:        dc,
			Rounding:        RoundHalfEven,
		})
		if err != nil {
			t.Fatalf("GenerateAmortizationSchedule(%s) failed: %v", dc, err)
		}
		if !sched.PrincipalExactConserved || sched.TotalPrincipalPaidMinor != 35_000_000 {
			t.Fatalf("%s principal not conserved: paid=%d want=35000000", dc, sched.TotalPrincipalPaidMinor)
		}
		last := sched.Installments[len(sched.Installments)-1]
		if last.EndingBalanceMinor != 0 {
			t.Fatalf("%s ending balance=%d, want 0", dc, last.EndingBalanceMinor)
		}
	}

	// 2. 0 bps (0% APR) promotional auto loan on indivisible principal ($10,000.00 = 1,000,000 cents over 36 months)
	zeroSched, err := GenerateAmortizationSchedule(FixedLoanSpec{
		LoanID:          "auto-zero-apr",
		Profile:         LoanProfileVehicle,
		Currency:        "USD",
		PrincipalMinor:  1_000_000,
		AnnualRateBps:   0,
		TermPeriods:     36,
		OriginationDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("0%% APR schedule failed: %v", err)
	}
	if zeroSched.TotalInterestMinor != 0 || !zeroSched.PrincipalExactConserved || zeroSched.TotalPaymentsMinor != 1_000_000 {
		t.Fatalf("0%% APR conservation failed: %+v", zeroSched)
	}
	// 1,000,000 / 36 = 27,777.77... -> 27,778 * 35 = 972,230; final installment = 27,770 (penny adjustment = -8 cents!)
	if zeroSched.FinalPennyAdjustmentMinor != -8 {
		t.Fatalf("expected 0%% APR final penny adjustment -8, got %d", zeroSched.FinalPennyAdjustmentMinor)
	}

	// 3. Leap-year Feb 29 origination date clamping + 3-decimal KWD currency
	leapSched, err := GenerateAmortizationSchedule(FixedLoanSpec{
		LoanID:          "personal-leap-kwd",
		Profile:         LoanProfilePersonal,
		Currency:        "KWD",
		PrincipalMinor:  15_000_000, // 15,000.000 KWD
		AnnualRateBps:   550,
		TermPeriods:     48,
		PeriodsPerYear:  12,
		OriginationDate: time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC),
		DayCount:        DayCountActualActualISDA,
	})
	if err != nil {
		t.Fatalf("Feb 29 KWD schedule failed: %v", err)
	}
	if !leapSched.PrincipalExactConserved {
		t.Fatalf("Feb 29 KWD principal conservation failed")
	}
	// Period 12 (1 year after 2024-02-29) must clamp to 2025-02-28; Period 48 (4 years) must land on 2028-02-29!
	if got12 := leapSched.Installments[11].DueDate.Format("2006-01-02"); got12 != "2025-02-28" {
		t.Fatalf("period 12 due date = %s, want 2025-02-28", got12)
	}
	if got48 := leapSched.Installments[47].DueDate.Format("2006-01-02"); got48 != "2028-02-29" {
		t.Fatalf("period 48 due date = %s, want 2028-02-29", got48)
	}

	// 4. Odd short (15-day) & long (45-day) first-period stubs + curtailments + QuotePayoff
	shortStubSpec := FixedLoanSpec{
		LoanID:                       "veh-short-stub",
		Profile:                      LoanProfileVehicle,
		Currency:                     "USD",
		PrincipalMinor:               2_400_000, // $24,000.00
		AnnualRateBps:                600,       // 6.00%
		TermPeriods:                  24,
		OriginationDate:              time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		FirstPaymentDate:             time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC), // 15-day short stub
		DayCount:                     DayCount30_360US,
		PrepaidFinanceChargesMinor:   48_000, // $480.00 origination fee
		RecurringExtraPrincipalMinor: 10_000, // $100.00 extra/month
		AdHocCurtailments:            map[int]int64{6: 200_000},
	}
	shortSched, err := GenerateAmortizationSchedule(shortStubSpec)
	if err != nil {
		t.Fatalf("short stub schedule failed: %v", err)
	}
	if !shortSched.PrincipalExactConserved || len(shortSched.Installments) >= 24 {
		t.Fatalf("expected early payoff with exact principal conservation, got len=%d conserved=%v",
			len(shortSched.Installments), shortSched.PrincipalExactConserved)
	}
	// Period 1 15-day 30/360 interest on $24,000 at 6% = 2,400,000 * 0.06 * (15/360) = 6,000 cents ($60.00)
	if shortSched.Installments[0].InterestMinor != 6_000 {
		t.Fatalf("15-day stub interest = %d, want 6000", shortSched.Installments[0].InterestMinor)
	}

	quote, err := QuotePayoff(shortStubSpec, shortSched, 3, time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), 2_500)
	if err != nil {
		t.Fatalf("QuotePayoff failed: %v", err)
	}
	if quote.StubAccrualDays != 16 || quote.AccruedInterestMinor <= 0 || quote.UnamortizedPrepaidFeeMinor <= 0 {
		t.Fatalf("unexpected PayoffQuote: %+v", quote)
	}
	if quote.GrossPayoffMinor != quote.RemainingPrincipalMinor+quote.AccruedInterestMinor+2_500 {
		t.Fatalf("PayoffQuote gross mismatch: %+v", quote)
	}

	// 5. Truth-in-Lending (Reg Z / 12 CFR 1026.22) Actuarial APR Solver verification
	regZSpec := FixedLoanSpec{
		LoanID:                     "regz-loan",
		Profile:                    LoanProfilePersonal,
		Currency:                   "USD",
		PrincipalMinor:             10_000_000, // $100,000.00
		AnnualRateBps:              600,        // 6.00% note rate
		TermPeriods:                60,
		PeriodsPerYear:             12,
		OriginationDate:            time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		DayCount:                   DayCount30_360US,
		PrepaidFinanceChargesMinor: 200_000, // $2,000.00 prepaid finance charge => Net Amount Financed = $98,000.00
	}
	regZSched, err := GenerateAmortizationSchedule(regZSpec)
	if err != nil {
		t.Fatalf("regZ schedule failed: %v", err)
	}
	// Disclose 684 bps (6.84%) — exact actuarial APR on $98,000 net financed with $1,933.28*60 payments is 684.33 bps (6.8433%)!
	aprRes, err := ComputeActuarialAPR(regZSpec, regZSched, 684)
	if err != nil {
		t.Fatalf("ComputeActuarialAPR failed: %v", err)
	}
	if aprRes.NetAmountFinancedMinor != 9_800_000 {
		t.Fatalf("NetAmountFinancedMinor=%d, want 9800000", aprRes.NetAmountFinancedMinor)
	}
	if aprRes.ActuarialAPRHundredthsBps != 68433 {
		t.Fatalf("ActuarialAPRHundredthsBps=%d (%s), want exact 68433 (6.8433%%)", aprRes.ActuarialAPRHundredthsBps, aprRes.ExactAPRDecimal)
	}
	if !aprRes.WithinRegZTolerance || aprRes.RegZToleranceHundredthsBps != 1250 {
		t.Fatalf("expected regular Reg Z compliance within 12.50 bps: %+v", aprRes)
	}

	// Irregular schedule (mid-stream ad-hoc curtailment at period 6) must use Reg Z 25.00 bps (2500 hundredths bps) tolerance!
	irregSpec := regZSpec
	irregSpec.AdHocCurtailments = map[int]int64{6: 500_000}
	irregSched, err := GenerateAmortizationSchedule(irregSpec)
	if err != nil {
		t.Fatalf("irreg schedule failed: %v", err)
	}
	irregAPR, err := ComputeActuarialAPR(irregSpec, irregSched, 700)
	if err != nil {
		t.Fatalf("ComputeActuarialAPR irregular failed: %v", err)
	}
	if !irregAPR.IsIrregularTransaction || irregAPR.RegZToleranceHundredthsBps != 2500 {
		t.Fatalf("expected irregular Reg Z tolerance 2500 (25.00 bps), got %+v", irregAPR)
	}

	// Verify exact rational PV identity at ExactAPRRat: sum_k C_k / (1 + APR/12)^k == 9,800,000 within < 1 minor unit!
	perRate := new(big.Rat).Quo(aprRes.ExactAPRRat, big.NewRat(12, 1))
	onePlus := new(big.Rat).Add(big.NewRat(1, 1), perRate)
	disc := big.NewRat(1, 1)
	pvCheck := big.NewRat(0, 1)
	for _, inst := range regZSched.Installments {
		disc.Mul(disc, onePlus)
		term := new(big.Rat).Quo(big.NewRat(inst.TotalPaymentMinor, 1), disc)
		pvCheck.Add(pvCheck, term)
	}
	pvRounded, err := RoundRatToInt64(pvCheck, RoundHalfEven)
	if err != nil || pvRounded != 9_800_000 {
		t.Fatalf("exact rational PV check rounded=%d, want 9800000", pvRounded)
	}

	// Understating disclosed APR at 600 bps (off by ~85.86 bps > 12.5 bps) must fail Reg Z tolerance!
	aprBadDisclose, err := ComputeActuarialAPR(regZSpec, regZSched, 600)
	if err != nil {
		t.Fatalf("ComputeActuarialAPR understated check failed: %v", err)
	}
	if aprBadDisclose.WithinRegZTolerance {
		t.Fatalf("expected understated 600 bps disclosure to violate Reg Z 12.5 bps tolerance: %+v", aprBadDisclose)
	}
}

func TestRevolvingCreditEngineADBCARDActGraceAndCappedFees(t *testing.T) {
	// 1. Cycle 1: Prior statement paid in full -> Grace Period Active on Purchases, Cash Advance accrues daily,
	// and CARD Act allocates 100% of excess payment above minimum strictly from highest APR down to lowest APR!
	stmt1, err := SimulateRevolvingCycle(RevolvingCycleConfig{
		Currency:                          "USD",
		CycleDays:                         30,
		DaysInYear:                        365,
		CreditLimitMinor:                  500_000, // $5,000.00
		PriorStatementBalanceMinor:        0,
		PriorMinPaymentDueMinor:           5_000, // $50.00 minimum due
		PaymentDueDay:                     25,
		PriorStatementPaidInFullByDueDate: true,
		Buckets: []RevolvingBucketSpec{
			{Type: BucketPromo, AnnualRateBps: 0, OpeningBalanceMinor: 100_000},          // $1,000 @ 0%
			{Type: BucketPurchases, AnnualRateBps: 1999, OpeningBalanceMinor: 0},         // $0 carried @ 19.99%
			{Type: BucketCashAdvance, AnnualRateBps: 2899, OpeningBalanceMinor: 50_000},  // $500 @ 28.99%
		},
		Events: []RevolvingCycleEvent{
			{Day: 1, Kind: EventPurchase, AmountMinor: 80_000},   // $800 new purchase on day 1
			{Day: 10, Kind: EventPayment, AmountMinor: 70_000},   // $700 payment: $50 min -> Promo (0%), $650 excess -> $500 CashAdv (28.99%) + $150 Purchases (19.99%)!
		},
		MinPaymentFloorMinor:    2_500,
		MinPaymentPrincipalBps:  100,
		MinPaymentBucketOrder:   []RevolvingBucketType{BucketPromo, BucketPurchases, BucketCashAdvance},
	})
	if err != nil {
		t.Fatalf("SimulateRevolvingCycle cycle 1 failed: %v", err)
	}
	if !stmt1.PurchaseGracePeriodActive {
		t.Fatalf("expected PurchaseGracePeriodActive=true when prior statement paid in full")
	}
	if len(stmt1.PaymentAllocations) != 1 {
		t.Fatalf("expected 1 payment allocation, got %d", len(stmt1.PaymentAllocations))
	}
	alloc := stmt1.PaymentAllocations[0]
	// Verify CARD Act 12 CFR 1026.53 allocation:
	// $50 (5,000 cents) min goes to Promo; $650 (65,000 cents) excess wipes out all $500 (50,000) CashAdvance first, then $150 (15,000) Purchases!
	if alloc.BucketAppliedMinor[BucketPromo] != 5_000 ||
		alloc.BucketAppliedMinor[BucketCashAdvance] != 50_000 ||
		alloc.BucketAppliedMinor[BucketPurchases] != 15_000 {
		t.Fatalf("CARD Act allocation violated: %+v", alloc.BucketAppliedMinor)
	}
	// Purchases must have 0 interest due to active grace period; CashAdvance accrued for 9 days (days 1..9 at $500)
	for _, b := range stmt1.Buckets {
		if b.Type == BucketPurchases && b.InterestChargedMinor != 0 {
			t.Fatalf("expected 0 purchase interest under grace period, got %d", b.InterestChargedMinor)
		}
		if b.Type == BucketCashAdvance {
			// 9 days * 50,000 * 0.2899 / 365 = 130455 / 365 = 357.41 -> 357 cents!
			if b.InterestChargedMinor != 357 {
				t.Fatalf("expected CashAdvance interest 357 cents, got %d", b.InterestChargedMinor)
			}
		}
	}

	// 2. Cycle 2: Carried balance (PriorStatementPaidInFullByDueDate = false) forfeits grace period + late & over-limit fee caps!
	stmt2, err := SimulateRevolvingCycle(RevolvingCycleConfig{
		Currency:                          "USD",
		CycleDays:                         30,
		DaysInYear:                        365,
		CreditLimitMinor:                  100_000, // $1,000 limit
		PriorStatementBalanceMinor:        90_000,
		PriorMinPaymentDueMinor:           2_000, // $20 min due (not paid -> late fee capped at missed $20 = 2,000 cents even though fee is $39!)
		PaymentDueDay:                     20,
		PriorStatementPaidInFullByDueDate: false,
		Buckets: []RevolvingBucketSpec{
			{Type: BucketPurchases, AnnualRateBps: 2400, OpeningBalanceMinor: 90_000}, // $900 @ 24.00%
		},
		Events: []RevolvingCycleEvent{
			{Day: 16, Kind: EventPurchase, AmountMinor: 11_500}, // Day 16..30 (15 days) balance = $1,015 ($15 over $1,000 limit!)
		},
		MinPaymentFloorMinor:   3_500,
		MinPaymentPrincipalBps: 100,
		LateFeeMinor:           3_900,
		LateFeeCapMinor:        3_000,
		OverLimitFeeMinor:      3_500,
		OverLimitFeeCapMinor:   2_500,
		OptedInOverLimitFee:    true,
	})
	if err != nil {
		t.Fatalf("SimulateRevolvingCycle cycle 2 failed: %v", err)
	}
	if stmt2.PurchaseGracePeriodActive {
		t.Fatalf("expected PurchaseGracePeriodActive=false on carried balance")
	}
	// Days 1..15 (15 days) @ 90,000 + Days 16..30 (15 days) @ 101,500 => sumDaily = 2,872,500 => ADB = 95,750 cents ($957.50)
	// Interest = 2,872,500 * 0.24 / 365 = 689,400 / 365 = 1888.767 -> 1,889 cents!
	if stmt2.Buckets[0].AverageDailyBalanceMinor != 95_750 || stmt2.TotalInterestMinor != 1_889 {
		t.Fatalf("unexpected ADB or interest: adb=%d int=%d", stmt2.Buckets[0].AverageDailyBalanceMinor, stmt2.TotalInterestMinor)
	}
	// Late fee capped at missed minimum payment (2,000 cents < 3,000 cap < 3,900 fee)
	if stmt2.LateFeeAssessedMinor != 2_000 {
		t.Fatalf("expected capped late fee 2000, got %d", stmt2.LateFeeAssessedMinor)
	}
	// Over-limit fee capped at actual excess over limit (101,500 - 100,000 = 1,500 cents < 2,500 cap)
	if stmt2.OverLimitFeeAssessedMinor != 1_500 {
		t.Fatalf("expected capped over-limit fee 1500, got %d", stmt2.OverLimitFeeAssessedMinor)
	}
}

func TestProductCIOBalloonARMAndDoubleEntryWaterfallPostings(t *testing.T) {
	// 1. Interest-Only (12m IO + 48m recast P&I = 60m)
	ioSched, err := GenerateInterestOnlySchedule(InterestOnlyLoanSpec{
		LoanID:              "io-60",
		Currency:            "USD",
		PrincipalMinor:      12_000_000, // $120,000.00
		AnnualRateBps:       600,
		InterestOnlyPeriods: 12,
		TotalTermPeriods:    60,
		OriginationDate:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil || !ioSched.PrincipalExactConserved {
		t.Fatalf("GenerateInterestOnlySchedule failed: conserved=%v err=%v", ioSched != nil && ioSched.PrincipalExactConserved, err)
	}
	for i := 0; i < 12; i++ {
		if ioSched.Installments[i].ScheduledPrincipalMinor != 0 || ioSched.Installments[i].EndingBalanceMinor != 12_000_000 {
			t.Fatalf("IO period %d modified principal: %+v", i+1, ioSched.Installments[i])
		}
	}
	if ioSched.Installments[12].ScheduledPrincipalMinor <= 0 {
		t.Fatalf("expected recast P&I principal > 0 in period 13")
	}

	// 2. Balloon (360m amortization, 60m balloon maturity)
	balSched, err := GenerateBalloonSchedule(BalloonLoanSpec{
		LoanID:              "balloon-60-360",
		Currency:            "USD",
		PrincipalMinor:      25_000_000, // $250,000.00
		AnnualRateBps:       650,
		AmortizationPeriods: 360,
		MaturityPeriods:     60,
		OriginationDate:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil || !balSched.PrincipalExactConserved {
		t.Fatalf("GenerateBalloonSchedule failed: err=%v", err)
	}
	if balSched.Installments[59].ScheduledPrincipalMinor < 20_000_000 {
		t.Fatalf("expected large balloon payoff at period 60, got %d", balSched.Installments[59].ScheduledPrincipalMinor)
	}

	// 3. 5/1 ARM with 2/2/5 caps (InitialRate=500, Margin=225, InitialCap=200, PeriodicCap=200, LifetimeCap=500 -> ceiling 1000, Floor=350)
	armSched, err := GenerateARMSchedule(ARMLoanSpec{
		LoanID:                "arm-5-1",
		Currency:              "USD",
		PrincipalMinor:        30_000_000,
		InitialRateBps:        500,
		MarginBps:             225,
		IndexPathBps:          []int64{600, 900, 50, 400}, // raw targets: 825 (capped to 700), 1125 (capped to 900), 275 (capped by -200 to 700), 625
		FixedPeriods:          60,
		ResetFrequencyPeriods: 12,
		TotalTermPeriods:      120,
		InitialCapBps:         200,
		PeriodicCapBps:        200,
		LifetimeCapBps:        500,
		FloorBps:              350,
		OriginationDate:       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil || !armSched.PrincipalExactConserved {
		t.Fatalf("GenerateARMSchedule failed: err=%v", err)
	}
	if armSched.Installments[59].AppliedRateBps != 500 ||
		armSched.Installments[60].AppliedRateBps != 700 ||
		armSched.Installments[72].AppliedRateBps != 900 ||
		armSched.Installments[84].AppliedRateBps != 700 ||
		armSched.Installments[96].AppliedRateBps != 625 {
		t.Fatalf("ARM cap/floor path mismatch: p60=%d p61=%d p73=%d p85=%d p97=%d",
			armSched.Installments[59].AppliedRateBps,
			armSched.Installments[60].AppliedRateBps,
			armSched.Installments[72].AppliedRateBps,
			armSched.Installments[84].AppliedRateBps,
			armSched.Installments[96].AppliedRateBps)
	}

	// 4. Double-Entry Loan Servicing Postings (Disbursement -> Accrual -> Waterfall -> Reversal)
	eng := NewEngine()
	coa := []AccountSpec{
		{ID: "loan:cash", Name: "Lender Cash", Type: AccountAsset, Currency: "USD"},
		{ID: "loan:principal", Name: "Loan Principal Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "loan:accrued_int", Name: "Accrued Interest Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "loan:fee_rec", Name: "Assessed Fee Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "loan:unamort_fee", Name: "Unamortized Origination Fee", Type: AccountContraAsset, Currency: "USD"},
		{ID: "loan:escrow_overpay", Name: "Borrower Escrow / Overpayment Liability", Type: AccountLiability, Currency: "USD"},
		{ID: "loan:equity", Name: "Warehouse Capital", Type: AccountEquity, Currency: "USD"},
		{ID: "loan:int_inc", Name: "Loan Interest Income", Type: AccountRevenue, Currency: "USD"},
		{ID: "loan:fee_inc", Name: "Loan Fee Income", Type: AccountRevenue, Currency: "USD"},
	}
	for _, sp := range coa {
		if err := eng.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount(%s): %v", sp.ID, err)
		}
	}
	accts := LoanLedgerAccounts{
		Currency:                   "USD",
		CashAccountID:              "loan:cash",
		LoanPrincipalAccountID:     "loan:principal",
		AccruedInterestAccountID:   "loan:accrued_int",
		FeeReceivableAccountID:     "loan:fee_rec",
		InterestIncomeAccountID:    "loan:int_inc",
		FeeIncomeAccountID:         "loan:fee_inc",
		UnamortizedFeeAccountID:    "loan:unamort_fee",
		EscrowOverpaymentAccountID: "loan:escrow_overpay",
	}

	tBase := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	// Fund lender cash with $200,000.00
	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "tx-warehouse-fund",
		Description: "fund lender cash",
		Timestamp:   tBase,
		Postings: []Posting{
			{AccountID: "loan:cash", Type: EntryDebit, AmountCents: 20_000_000},
			{AccountID: "loan:equity", Type: EntryCredit, AmountCents: 20_000_000},
		},
	}); err != nil {
		t.Fatalf("fund cash: %v", err)
	}

	// Originate $100,000.00 loan with $1,000.00 withheld origination fee
	if _, err := eng.PostLoanDisbursement(accts, LoanDisbursementRequest{
		TxID:                        "tx-disb-1",
		IdempotencyKey:              "idem-disb-1",
		LoanID:                      "LN-100",
		PrincipalMinor:              10_000_000,
		OriginationFeeWithheldMinor: 100_000,
		PostedAt:                    tBase,
	}); err != nil {
		t.Fatalf("PostLoanDisbursement failed: %v", err)
	}

	// Accrue $500.00 interest and assess $35.00 late fee
	if _, err := eng.PostInterestAccrual(accts, "tx-accr-1", "idem-accr-1", "LN-100", 50_000, tBase.AddDate(0, 1, 0)); err != nil {
		t.Fatalf("PostInterestAccrual failed: %v", err)
	}
	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "tx-late-fee-1",
		Description: "assess late fee LN-100",
		Timestamp:   tBase.AddDate(0, 1, 5),
		Postings: []Posting{
			{AccountID: "loan:fee_rec", Type: EntryDebit, AmountCents: 3_500},
			{AccountID: "loan:fee_inc", Type: EntryCredit, AmountCents: 3_500},
		},
	}); err != nil {
		t.Fatalf("assess late fee: %v", err)
	}

	// Payoff + $200.00 overpayment via Waterfall: $100,735.00 payment covers $35 fee + $500 interest + $100,000 principal + $200 escrow credit!
	wfRcpt, err := eng.PostLoanPaymentWaterfall(accts, LoanPaymentWaterfallRequest{
		TxID:                    "tx-wf-pay-1",
		IdempotencyKey:          "idem-wf-pay-1",
		LoanID:                  "LN-100",
		PaymentMinor:            10_073_500,
		FeesDueMinor:            3_500,
		AccruedInterestDueMinor: 50_000,
		PrincipalBalanceMinor:   10_000_000,
		PostedAt:                tBase.AddDate(0, 1, 10),
	})
	if err != nil {
		t.Fatalf("PostLoanPaymentWaterfall failed: %v", err)
	}
	if wfRcpt.AppliedFeesMinor != 3_500 ||
		wfRcpt.AppliedInterestMinor != 50_000 ||
		wfRcpt.AppliedPrincipalMinor != 10_000_000 ||
		wfRcpt.AppliedEscrowOverpayMinor != 20_000 {
		t.Fatalf("unexpected waterfall split: %+v", wfRcpt)
	}
	if eng.Balance("loan:principal") != 0 || eng.Balance("loan:accrued_int") != 0 ||
		eng.Balance("loan:fee_rec") != 0 || eng.Balance("loan:escrow_overpay") != 20_000 {
		t.Fatalf("unexpected post-waterfall balances: prin=%d int=%d fee=%d overpay=%d",
			eng.Balance("loan:principal"), eng.Balance("loan:accrued_int"),
			eng.Balance("loan:fee_rec"), eng.Balance("loan:escrow_overpay"))
	}

	// Reverse returned check via PostLoanReversal and verify full restoration + accounting balance
	if _, err := eng.PostLoanReversal("tx-wf-pay-1", "tx-wf-pay-1-nsf", "NSF returned ACH", tBase.AddDate(0, 1, 12)); err != nil {
		t.Fatalf("PostLoanReversal failed: %v", err)
	}
	if eng.Balance("loan:principal") != 10_000_000 || eng.Balance("loan:accrued_int") != 50_000 ||
		eng.Balance("loan:fee_rec") != 3_500 || eng.Balance("loan:escrow_overpay") != 0 {
		t.Fatalf("post-reversal balances not restored: prin=%d int=%d fee=%d overpay=%d",
			eng.Balance("loan:principal"), eng.Balance("loan:accrued_int"),
			eng.Balance("loan:fee_rec"), eng.Balance("loan:escrow_overpay"))
	}
	if _, err := eng.PostLoanReversal("tx-wf-pay-1", "tx-wf-pay-1-nsf-dup", "dup", tBase.AddDate(0, 1, 13)); !errors.Is(err, ErrAlreadyReversed) {
		t.Fatalf("expected ErrAlreadyReversed on double loan reversal, got %v", err)
	}

	bs, err := eng.BalanceSheet("USD", tBase.AddDate(0, 2, 0))
	if err != nil || !bs.Balanced {
		t.Fatalf("loan servicing BalanceSheet unbalanced: %+v, err=%v", bs, err)
	}
}

func BenchmarkGenerateMortgage360Schedule(b *testing.B) {
	spec := FixedLoanSpec{
		LoanID:          "bench-mort-360",
		Profile:         LoanProfileMortgage,
		Currency:        "USD",
		PrincipalMinor:  45_000_000,
		AnnualRateBps:   650,
		TermPeriods:     360,
		PeriodsPerYear:  12,
		OriginationDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		DayCount:        DayCount30_360US,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := GenerateAmortizationSchedule(spec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeActuarialAPR360(b *testing.B) {
	spec := FixedLoanSpec{
		LoanID:                     "bench-apr-360",
		Profile:                    LoanProfileMortgage,
		Currency:                   "USD",
		PrincipalMinor:             45_000_000,
		AnnualRateBps:              650,
		TermPeriods:                360,
		PeriodsPerYear:             12,
		OriginationDate:            time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		DayCount:                   DayCount30_360US,
		PrepaidFinanceChargesMinor: 900_000,
	}
	sched, err := GenerateAmortizationSchedule(spec)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeActuarialAPR(spec, sched, 668); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSimulateRevolvingCycle(b *testing.B) {
	cfg := RevolvingCycleConfig{
		Currency:                          "USD",
		CycleDays:                         30,
		DaysInYear:                        365,
		CreditLimitMinor:                  1_000_000,
		PriorMinPaymentDueMinor:           5_000,
		PriorStatementPaidInFullByDueDate: false,
		Buckets: []RevolvingBucketSpec{
			{Type: BucketPromo, AnnualRateBps: 0, OpeningBalanceMinor: 100_000},
			{Type: BucketPurchases, AnnualRateBps: 1999, OpeningBalanceMinor: 250_000},
			{Type: BucketCashAdvance, AnnualRateBps: 2899, OpeningBalanceMinor: 50_000},
		},
		Events: []RevolvingCycleEvent{
			{Day: 3, Kind: EventPurchase, AmountMinor: 15_000},
			{Day: 12, Kind: EventPayment, AmountMinor: 80_000},
			{Day: 20, Kind: EventPurchase, AmountMinor: 22_000},
		},
		MinPaymentFloorMinor:   3_500,
		MinPaymentPrincipalBps: 100,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SimulateRevolvingCycle(cfg); err != nil {
			b.Fatal(err)
		}
	}
}
