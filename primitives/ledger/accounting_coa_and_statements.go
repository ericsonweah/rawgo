package ledger

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math/big"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// 1. ISO 4217 Currency Scales & Exact Rational Rounding Policies
// ============================================================================

var iso4217CurrencyScales = map[string]int{
	// 0-decimal currencies
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0,
	"KMF": 0, "KRW": 0, "PYG": 0, "RWF": 0, "UGX": 0, "VND": 0,
	"VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	// 2-decimal currencies
	"AED": 2, "AUD": 2, "BDT": 2, "BRL": 2, "CAD": 2, "CHF": 2,
	"CNY": 2, "COP": 2, "CZK": 2, "DKK": 2, "EGP": 2, "EUR": 2,
	"GBP": 2, "HKD": 2, "HUF": 2, "IDR": 2, "ILS": 2, "INR": 2,
	"KES": 2, "MAD": 2, "MXN": 2, "MYR": 2, "NGN": 2, "NOK": 2,
	"NZD": 2, "PEN": 2, "PHP": 2, "PKR": 2, "PLN": 2, "QAR": 2,
	"RON": 2, "SAR": 2, "SEK": 2, "SGD": 2, "THB": 2, "TRY": 2,
	"TWD": 2, "UAH": 2, "USD": 2, "ZAR": 2,
	// 3-decimal currencies
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
}

// CurrencyScale returns the ISO 4217 decimal scale (0, 2, or 3) for currency.
func CurrencyScale(currency string) (int, error) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	scale, ok := iso4217CurrencyScales[code]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, currency)
	}
	return scale, nil
}

// CurrencyMinorFactor returns 10^scale (1, 100, or 1000) for an ISO 4217 currency code.
func CurrencyMinorFactor(currency string) (int64, error) {
	scale, err := CurrencyScale(currency)
	if err != nil {
		return 0, err
	}
	switch scale {
	case 0:
		return 1, nil
	case 2:
		return 100, nil
	case 3:
		return 1000, nil
	default:
		return 0, ErrUnsupportedCurrency
	}
}

// FormatMinorAmount formats exact integer minor units using the currency's ISO 4217 scale.
func FormatMinorAmount(minor int64, currency string) (string, error) {
	scale, err := CurrencyScale(currency)
	if err != nil {
		return "", err
	}
	sign := ""
	u := big.NewInt(minor)
	if u.Sign() < 0 {
		sign = "-"
		u.Neg(u)
	}
	if scale == 0 {
		return sign + u.String(), nil
	}
	div := big.NewInt(100)
	if scale == 3 {
		div = big.NewInt(1000)
	}
	quo, rem := new(big.Int).QuoRem(u, div, new(big.Int))
	return fmt.Sprintf("%s%s.%0*s", sign, quo.String(), scale, rem.String()), nil
}

// RoundingMode defines an exact rational-to-integer minor-unit rounding policy.
type RoundingMode string

const (
	// RoundHalfEven rounds ties (exact 1/2) to the nearest even integer (banker's rounding).
	RoundHalfEven RoundingMode = "HALF_EVEN"
	// RoundHalfUp rounds ties (exact 1/2) away from zero.
	RoundHalfUp RoundingMode = "HALF_UP"
	// RoundDown truncates fractional remainders toward zero.
	RoundDown RoundingMode = "DOWN"
	// RoundUp rounds any non-zero fractional remainder away from zero.
	RoundUp RoundingMode = "UP"
)

func normalizeRoundingMode(mode RoundingMode) RoundingMode {
	switch mode {
	case "", RoundHalfEven:
		return RoundHalfEven
	case RoundHalfUp:
		return RoundHalfUp
	case RoundDown:
		return RoundDown
	case RoundUp:
		return RoundUp
	default:
		return RoundHalfEven
	}
}

// RoundBigQuoRem computes round(num / den) using pure arbitrary-precision integer arithmetic.
func RoundBigQuoRem(num, den *big.Int, mode RoundingMode) *big.Int {
	if den == nil || den.Sign() == 0 {
		panic("ledger: zero denominator in RoundBigQuoRem")
	}
	if num == nil || num.Sign() == 0 {
		return big.NewInt(0)
	}
	neg := (num.Sign() < 0) != (den.Sign() < 0)
	absNum := new(big.Int).Abs(num)
	absDen := new(big.Int).Abs(den)

	quo, rem := new(big.Int).QuoRem(absNum, absDen, new(big.Int))
	if rem.Sign() == 0 {
		if neg {
			quo.Neg(quo)
		}
		return quo
	}

	m := normalizeRoundingMode(mode)
	increment := false
	switch m {
	case RoundDown:
		increment = false
	case RoundUp:
		increment = true
	case RoundHalfUp:
		twoRem := new(big.Int).Lsh(rem, 1)
		increment = twoRem.Cmp(absDen) >= 0
	case RoundHalfEven:
		twoRem := new(big.Int).Lsh(rem, 1)
		cmp := twoRem.Cmp(absDen)
		if cmp > 0 {
			increment = true
		} else if cmp == 0 {
			increment = quo.Bit(0) == 1
		}
	}

	if increment {
		quo.Add(quo, big.NewInt(1))
	}
	if neg {
		quo.Neg(quo)
	}
	return quo
}

// RoundRatToInt64 rounds an exact *big.Rat to int64 minor units under mode, checking int64 bounds.
func RoundRatToInt64(r *big.Rat, mode RoundingMode) (int64, error) {
	if r == nil || r.Sign() == 0 {
		return 0, nil
	}
	q := RoundBigQuoRem(r.Num(), r.Denom(), mode)
	if !q.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return q.Int64(), nil
}

// ============================================================================
// 2. Multi-Currency Chart-of-Accounts & Immutable Reversals
// ============================================================================

// AccountType classifies a Chart-of-Accounts ledger account and determines its normal balance side.
type AccountType string

const (
	AccountAsset           AccountType = "ASSET"
	AccountLiability       AccountType = "LIABILITY"
	AccountEquity          AccountType = "EQUITY"
	AccountRevenue         AccountType = "REVENUE"
	AccountExpense         AccountType = "EXPENSE"
	AccountContraAsset     AccountType = "CONTRA_ASSET"
	AccountContraLiability AccountType = "CONTRA_LIABILITY"
)

// IsValid reports whether t is one of the 7 canonical Chart-of-Accounts classifications.
func (t AccountType) IsValid() bool {
	switch t {
	case AccountAsset, AccountLiability, AccountEquity, AccountRevenue,
		AccountExpense, AccountContraAsset, AccountContraLiability:
		return true
	default:
		return false
	}
}

// IsDebitNormal reports whether DEBIT postings increase the account's normal balance
// (true for Asset, Expense, and Contra-Liability; false for Liability, Equity, Revenue, and Contra-Asset).
func (t AccountType) IsDebitNormal() bool {
	switch t {
	case AccountAsset, AccountExpense, AccountContraLiability:
		return true
	default:
		return false
	}
}

// AccountSpec defines a typed, single-currency Chart-of-Accounts general ledger account.
type AccountSpec struct {
	ID                 string      `json:"id"`
	Name               string      `json:"name"`
	Type               AccountType `json:"type"`
	Currency           string      `json:"currency"`
	EnforceNonNegative bool        `json:"enforce_non_negative,omitempty"`
}

// RegisterAccount registers an AccountSpec in the Engine's Chart-of-Accounts.
// Re-registering an identical AccountSpec is idempotent; conflicting specs return ErrDuplicateAccount.
func (e *Engine) RegisterAccount(spec AccountSpec) error {
	return e.registerAccountInternal(spec, true)
}

func (e *Engine) registerAccountInternal(spec AccountSpec, persistJournal bool) error {
	spec.ID = strings.TrimSpace(spec.ID)
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Currency = strings.ToUpper(strings.TrimSpace(spec.Currency))
	if spec.ID == "" {
		return ErrAccountNotFound
	}
	if !spec.Type.IsValid() {
		return fmt.Errorf("ledger: invalid account type %q", spec.Type)
	}
	if _, err := CurrencyScale(spec.Currency); err != nil {
		return err
	}
	if spec.Name == "" {
		spec.Name = spec.ID
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if existing, exists := e.accounts[spec.ID]; exists {
		if existing == spec {
			return nil
		}
		return fmt.Errorf("%w: %q", ErrDuplicateAccount, spec.ID)
	}
	if persistJournal && e.journal != nil {
		if err := e.journal.appendAccountSpec(spec); err != nil {
			return err
		}
	}
	e.accounts[spec.ID] = spec
	return nil
}

// Account retrieves the registered AccountSpec for accountID.
func (e *Engine) Account(accountID string) (AccountSpec, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	sp, ok := e.accounts[strings.TrimSpace(accountID)]
	return sp, ok
}

// TransactionByID returns a copy of a committed transaction by TxID.
func (e *Engine) TransactionByID(txID string) (Transaction, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	idx, ok := e.txIndexByID[strings.TrimSpace(txID)]
	if !ok {
		return Transaction{}, false
	}
	return cloneTransaction(e.committedTxs[idx]), true
}

// ReverseTransaction appends an immutable contra-entry inverting every posting of txID
// and marks txID as reversed so any second reversal attempt fails with ErrAlreadyReversed.
func (e *Engine) ReverseTransaction(txID, reversalTxID, reason string, postedAt time.Time) (Transaction, error) {
	origID := strings.TrimSpace(txID)
	revID := strings.TrimSpace(reversalTxID)
	if origID == "" || revID == "" {
		return Transaction{}, ErrInvalidTxID
	}

	e.mu.RLock()
	origIdx, exists := e.txIndexByID[origID]
	if !exists {
		e.mu.RUnlock()
		return Transaction{}, fmt.Errorf("%w: %q", ErrTxNotFound, origID)
	}
	if _, already := e.reversedBy[origID]; already {
		e.mu.RUnlock()
		return Transaction{}, fmt.Errorf("%w: %q", ErrAlreadyReversed, origID)
	}
	origTx := cloneTransaction(e.committedTxs[origIdx])
	e.mu.RUnlock()

	contraPostings := make([]Posting, len(origTx.Postings))
	for i, p := range origTx.Postings {
		invType := EntryCredit
		if p.Type == EntryCredit {
			invType = EntryDebit
		}
		contraPostings[i] = Posting{
			AccountID:   p.AccountID,
			Type:        invType,
			AmountCents: p.AmountCents,
			AmountMinor: p.AmountCents,
			Currency:    p.Currency,
			Memo:        "reversal of " + origID,
		}
	}

	if postedAt.IsZero() {
		postedAt = time.Now().UTC()
	}
	desc := strings.TrimSpace(reason)
	if desc == "" {
		desc = "reversal of " + origID
	}

	// Re-check reversal guard atomically right before committing contra-entry
	e.mu.Lock()
	if _, already := e.reversedBy[origID]; already {
		e.mu.Unlock()
		return Transaction{}, fmt.Errorf("%w: %q", ErrAlreadyReversed, origID)
	}
	e.mu.Unlock()

	revTx, err := e.CommitTransaction(Transaction{
		TxID:           revID,
		Description:    desc,
		Postings:       contraPostings,
		ReversalOfTxID: origID,
		ReversalReason: strings.TrimSpace(reason),
		Timestamp:      postedAt,
	})
	if err != nil {
		return Transaction{}, err
	}

	e.mu.Lock()
	e.reversedBy[origID] = revTx.TxID
	e.committedTxs[origIdx].ReversedByTxID = revTx.TxID
	if e.journal != nil {
		_ = e.journal.appendReversalLink(reversalLinkRecord{
			OriginalTxID: origID,
			ReversalTxID: revTx.TxID,
			Reason:       strings.TrimSpace(reason),
		})
	}
	e.mu.Unlock()

	return revTx, nil
}

// ============================================================================
// 3. Financial Statements (Trial Balance, Balance Sheet, Income, Account)
// ============================================================================

// TrialBalanceLine summarizes one Chart-of-Accounts line in a currency-specific Trial Balance.
type TrialBalanceLine struct {
	AccountID        string      `json:"account_id"`
	AccountName      string      `json:"account_name"`
	AccountType      AccountType `json:"account_type"`
	GrossDebitMinor  int64       `json:"gross_debit_minor"`
	GrossCreditMinor int64       `json:"gross_credit_minor"`
	DebitColumnMinor int64       `json:"debit_column_minor"`
	CreditColumnMinor int64      `json:"credit_column_minor"`
}

// TrialBalanceReport contains the currency-scoped Trial Balance and debit==credit invariant status.
type TrialBalanceReport struct {
	Currency              string             `json:"currency"`
	Lines                 []TrialBalanceLine `json:"lines"`
	TotalGrossDebitMinor  int64              `json:"total_gross_debit_minor"`
	TotalGrossCreditMinor int64              `json:"total_gross_credit_minor"`
	TotalDebitMinor       int64              `json:"total_debit_minor"`
	TotalCreditMinor      int64              `json:"total_credit_minor"`
	Balanced              bool               `json:"balanced"`
}

// TrialBalance computes the Trial Balance across all registered Chart-of-Accounts accounts for currency.
func (e *Engine) TrialBalance(currency string) (*TrialBalanceReport, error) {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	ids := make([]string, 0, len(e.accounts))
	for id, sp := range e.accounts {
		if sp.Currency == cur {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	lines := make([]TrialBalanceLine, 0, len(ids))
	var totGrossD, totGrossC, totColD, totColC int64
	for _, id := range ids {
		sp := e.accounts[id]
		gd := e.debitTotals[id]
		gc := e.creditTotals[id]
		netDebitMinusCredit := gd - gc
		var colD, colC int64
		if netDebitMinusCredit > 0 {
			colD = netDebitMinusCredit
		} else if netDebitMinusCredit < 0 {
			colC = -netDebitMinusCredit
		}
		totGrossD += gd
		totGrossC += gc
		totColD += colD
		totColC += colC
		lines = append(lines, TrialBalanceLine{
			AccountID:         sp.ID,
			AccountName:       sp.Name,
			AccountType:       sp.Type,
			GrossDebitMinor:   gd,
			GrossCreditMinor:  gc,
			DebitColumnMinor:  colD,
			CreditColumnMinor: colC,
		})
	}

	return &TrialBalanceReport{
		Currency:              cur,
		Lines:                 lines,
		TotalGrossDebitMinor:  totGrossD,
		TotalGrossCreditMinor: totGrossC,
		TotalDebitMinor:       totColD,
		TotalCreditMinor:      totColC,
		Balanced:              totGrossD == totGrossC && totColD == totColC,
	}, nil
}

// StatementAccountLine reports an account's normal balance in a Balance Sheet or Income Statement.
type StatementAccountLine struct {
	AccountID          string      `json:"account_id"`
	AccountName        string      `json:"account_name"`
	AccountType        AccountType `json:"account_type"`
	NormalBalanceMinor int64       `json:"normal_balance_minor"`
}

// BalanceSheetReport presents Assets, Liabilities, and Equity (including period-to-date Retained Net Income) as of asOf.
type BalanceSheetReport struct {
	Currency               string                 `json:"currency"`
	AsOf                   time.Time              `json:"as_of"`
	Assets                 []StatementAccountLine `json:"assets"`
	ContraAssets           []StatementAccountLine `json:"contra_assets,omitempty"`
	Liabilities            []StatementAccountLine `json:"liabilities"`
	ContraLiabilities      []StatementAccountLine `json:"contra_liabilities,omitempty"`
	Equity                 []StatementAccountLine `json:"equity"`
	GrossAssetsMinor       int64                  `json:"gross_assets_minor"`
	ContraAssetsMinor      int64                  `json:"contra_assets_minor"`
	TotalAssetsMinor       int64                  `json:"total_assets_minor"`
	GrossLiabilitiesMinor  int64                  `json:"gross_liabilities_minor"`
	ContraLiabilitiesMinor int64                  `json:"contra_liabilities_minor"`
	TotalLiabilitiesMinor  int64                  `json:"total_liabilities_minor"`
	PaidInEquityMinor      int64                  `json:"paid_in_equity_minor"`
	RetainedNetIncomeMinor int64                  `json:"retained_net_income_minor"`
	TotalEquityMinor       int64                  `json:"total_equity_minor"`
	Balanced               bool                   `json:"balanced"`
}

func normalPostingDelta(sp AccountSpec, entryType EntryType, amt int64) int64 {
	if sp.Type.IsDebitNormal() {
		if entryType == EntryDebit {
			return amt
		}
		return -amt
	}
	if entryType == EntryCredit {
		return amt
	}
	return -amt
}

// BalanceSheet computes the point-in-time Balance Sheet for currency across all transactions with Timestamp <= asOf.
func (e *Engine) BalanceSheet(currency string, asOf time.Time) (*BalanceSheetReport, error) {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	balAsOf := make(map[string]int64, len(e.accounts))
	for _, tx := range e.committedTxs {
		if !asOf.IsZero() && tx.Timestamp.After(asOf) {
			continue
		}
		for _, p := range tx.Postings {
			if p.Currency != cur {
				continue
			}
			sp, ok := e.accounts[p.AccountID]
			if !ok || sp.Currency != cur {
				continue
			}
			balAsOf[sp.ID] += normalPostingDelta(sp, p.Type, p.AmountCents)
		}
	}

	ids := make([]string, 0, len(e.accounts))
	for id, sp := range e.accounts {
		if sp.Currency == cur {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	rep := &BalanceSheetReport{
		Currency: cur,
		AsOf:     asOf,
	}
	var totalRev, totalExp int64
	for _, id := range ids {
		sp := e.accounts[id]
		nb := balAsOf[id]
		line := StatementAccountLine{
			AccountID:          sp.ID,
			AccountName:        sp.Name,
			AccountType:        sp.Type,
			NormalBalanceMinor: nb,
		}
		switch sp.Type {
		case AccountAsset:
			rep.Assets = append(rep.Assets, line)
			rep.GrossAssetsMinor += nb
		case AccountContraAsset:
			rep.ContraAssets = append(rep.ContraAssets, line)
			rep.ContraAssetsMinor += nb
		case AccountLiability:
			rep.Liabilities = append(rep.Liabilities, line)
			rep.GrossLiabilitiesMinor += nb
		case AccountContraLiability:
			rep.ContraLiabilities = append(rep.ContraLiabilities, line)
			rep.ContraLiabilitiesMinor += nb
		case AccountEquity:
			rep.Equity = append(rep.Equity, line)
			rep.PaidInEquityMinor += nb
		case AccountRevenue:
			totalRev += nb
		case AccountExpense:
			totalExp += nb
		}
	}

	rep.TotalAssetsMinor = rep.GrossAssetsMinor - rep.ContraAssetsMinor
	rep.TotalLiabilitiesMinor = rep.GrossLiabilitiesMinor - rep.ContraLiabilitiesMinor
	rep.RetainedNetIncomeMinor = totalRev - totalExp
	rep.TotalEquityMinor = rep.PaidInEquityMinor + rep.RetainedNetIncomeMinor
	rep.Balanced = rep.TotalAssetsMinor == (rep.TotalLiabilitiesMinor + rep.TotalEquityMinor)
	return rep, nil
}

// IncomeStatementReport summarizes Revenue, Expense, and Net Income over [from, to].
type IncomeStatementReport struct {
	Currency          string                 `json:"currency"`
	From              time.Time              `json:"from"`
	To                time.Time              `json:"to"`
	Revenues          []StatementAccountLine `json:"revenues"`
	Expenses          []StatementAccountLine `json:"expenses"`
	TotalRevenueMinor int64                  `json:"total_revenue_minor"`
	TotalExpenseMinor int64                  `json:"total_expense_minor"`
	NetIncomeMinor    int64                  `json:"net_income_minor"`
}

// IncomeStatement computes Revenue, Expense, and Net Income for currency over [from, to] (inclusive).
func (e *Engine) IncomeStatement(currency string, from, to time.Time) (*IncomeStatementReport, error) {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	periodBal := make(map[string]int64)
	for _, tx := range e.committedTxs {
		if !from.IsZero() && tx.Timestamp.Before(from) {
			continue
		}
		if !to.IsZero() && tx.Timestamp.After(to) {
			continue
		}
		for _, p := range tx.Postings {
			if p.Currency != cur {
				continue
			}
			sp, ok := e.accounts[p.AccountID]
			if !ok || sp.Currency != cur {
				continue
			}
			if sp.Type == AccountRevenue || sp.Type == AccountExpense {
				periodBal[sp.ID] += normalPostingDelta(sp, p.Type, p.AmountCents)
			}
		}
	}

	ids := make([]string, 0, len(e.accounts))
	for id, sp := range e.accounts {
		if sp.Currency == cur && (sp.Type == AccountRevenue || sp.Type == AccountExpense) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	rep := &IncomeStatementReport{
		Currency: cur,
		From:     from,
		To:       to,
	}
	for _, id := range ids {
		sp := e.accounts[id]
		nb := periodBal[id]
		line := StatementAccountLine{
			AccountID:          sp.ID,
			AccountName:        sp.Name,
			AccountType:        sp.Type,
			NormalBalanceMinor: nb,
		}
		if sp.Type == AccountRevenue {
			rep.Revenues = append(rep.Revenues, line)
			rep.TotalRevenueMinor += nb
		} else {
			rep.Expenses = append(rep.Expenses, line)
			rep.TotalExpenseMinor += nb
		}
	}
	rep.NetIncomeMinor = rep.TotalRevenueMinor - rep.TotalExpenseMinor
	return rep, nil
}

// AccountStatementLine represents one posting on an AccountStatement with running normal balance.
type AccountStatementLine struct {
	TxID                string    `json:"tx_id"`
	ExternalRef         string    `json:"external_ref,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
	Description         string    `json:"description"`
	Memo                string    `json:"memo,omitempty"`
	EntryType           EntryType `json:"entry_type"`
	AmountMinor         int64     `json:"amount_minor"`
	SignedDeltaMinor    int64     `json:"signed_delta_minor"`
	RunningBalanceMinor int64     `json:"running_balance_minor"`
}

// AccountStatementReport reports opening, chronological running-balance lines, and closing normal balance for one account.
type AccountStatementReport struct {
	AccountID           string                 `json:"account_id"`
	AccountName         string                 `json:"account_name"`
	AccountType         AccountType            `json:"account_type,omitempty"`
	Currency            string                 `json:"currency"`
	From                time.Time              `json:"from"`
	To                  time.Time              `json:"to"`
	OpeningBalanceMinor int64                  `json:"opening_balance_minor"`
	Lines               []AccountStatementLine `json:"lines"`
	ClosingBalanceMinor int64                  `json:"closing_balance_minor"`
}

func (e *Engine) signedPostingDeltaLocked(accID string, p Posting) int64 {
	if sp, ok := e.accounts[accID]; ok {
		return normalPostingDelta(sp, p.Type, p.AmountCents)
	}
	if p.Type == EntryCredit {
		return p.AmountCents
	}
	return -p.AmountCents
}

// AccountStatement produces a running-balance statement for accountID over [from, to].
func (e *Engine) AccountStatement(accountID string, from, to time.Time) (*AccountStatementReport, error) {
	accID := strings.TrimSpace(accountID)
	if accID == "" {
		return nil, ErrAccountNotFound
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	sp, registered := e.accounts[accID]
	_, hasBal := e.balances[accID]
	if !registered && !hasBal {
		return nil, fmt.Errorf("%w: %q", ErrAccountNotFound, accID)
	}

	cur := "USD"
	name := accID
	var accType AccountType
	if registered {
		cur = sp.Currency
		name = sp.Name
		accType = sp.Type
	}

	var opening int64
	var lines []AccountStatementLine
	running := int64(0)
	initializedRunning := false

	for _, tx := range e.committedTxs {
		if !from.IsZero() && tx.Timestamp.Before(from) {
			for _, p := range tx.Postings {
				if p.AccountID == accID {
					opening += e.signedPostingDeltaLocked(accID, p)
				}
			}
			continue
		}
		if !initializedRunning {
			running = opening
			initializedRunning = true
		}
		if !to.IsZero() && tx.Timestamp.After(to) {
			continue
		}
		for _, p := range tx.Postings {
			if p.AccountID != accID {
				continue
			}
			delta := e.signedPostingDeltaLocked(accID, p)
			running += delta
			lines = append(lines, AccountStatementLine{
				TxID:                tx.TxID,
				ExternalRef:         tx.ExternalRef,
				Timestamp:           tx.Timestamp,
				Description:         tx.Description,
				Memo:                p.Memo,
				EntryType:           p.Type,
				AmountMinor:         p.AmountCents,
				SignedDeltaMinor:    delta,
				RunningBalanceMinor: running,
			})
		}
	}
	if !initializedRunning {
		running = opening
	}

	return &AccountStatementReport{
		AccountID:           accID,
		AccountName:         name,
		AccountType:         accType,
		Currency:            cur,
		From:                from,
		To:                  to,
		OpeningBalanceMinor: opening,
		Lines:               lines,
		ClosingBalanceMinor: running,
	}, nil
}

// ============================================================================
// 4. External Statement Reconciliation
// ============================================================================

// ExternalStatementLine represents a line item from an external bank, processor, or custodian statement.
// SignedDeltaMinor expresses the change in the account's normal balance (e.g., +deposit / -withdrawal on a Cash Asset account).
type ExternalStatementLine struct {
	StatementLineID  string    `json:"statement_line_id"`
	Reference        string    `json:"reference,omitempty"`
	PostedAt         time.Time `json:"posted_at,omitempty"`
	SignedDeltaMinor int64     `json:"signed_delta_minor"`
	Description      string    `json:"description,omitempty"`
}

// ReconciledPair links a matched ledger posting and external statement line.
type ReconciledPair struct {
	TxID             string    `json:"tx_id"`
	StatementLineID  string    `json:"statement_line_id"`
	Reference        string    `json:"reference,omitempty"`
	SignedDeltaMinor int64     `json:"signed_delta_minor"`
	LedgerTimestamp  time.Time `json:"ledger_timestamp"`
	ExternalPostedAt time.Time `json:"external_posted_at,omitempty"`
}

// ReconciliationAmountMismatch reports a reference-matched item whose ledger and external amounts disagree.
type ReconciliationAmountMismatch struct {
	TxID                string `json:"tx_id"`
	StatementLineID     string `json:"statement_line_id"`
	Reference           string `json:"reference"`
	LedgerSignedMinor   int64  `json:"ledger_signed_minor"`
	ExternalSignedMinor int64  `json:"external_signed_minor"`
	DifferenceMinor     int64  `json:"difference_minor"`
}

// ReconciliationReport categorizes every ledger entry and external statement line into
// Matched, LedgerOnly, StatementOnly, or AmountMismatches.
type ReconciliationReport struct {
	AccountID        string                         `json:"account_id"`
	Matched          []ReconciledPair               `json:"matched"`
	LedgerOnly       []AccountStatementLine         `json:"ledger_only"`
	StatementOnly    []ExternalStatementLine        `json:"statement_only"`
	AmountMismatches []ReconciliationAmountMismatch `json:"amount_mismatches"`
	IsReconciled     bool                           `json:"is_reconciled"`
}

// ReconcileExternalStatement reconciles all ledger postings on accountID against externalLines.
func (e *Engine) ReconcileExternalStatement(accountID string, externalLines []ExternalStatementLine) (*ReconciliationReport, error) {
	stmt, err := e.AccountStatement(accountID, time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}

	ledgerLines := stmt.Lines
	ledgerUsed := make([]bool, len(ledgerLines))
	extUsed := make([]bool, len(externalLines))

	rep := &ReconciliationReport{AccountID: stmt.AccountID}

	// Pass 1: Match by explicit Reference against ledger ExternalRef or TxID
	for ei, ext := range externalLines {
		ref := strings.TrimSpace(ext.Reference)
		if ref == "" {
			continue
		}
		for li, ll := range ledgerLines {
			if ledgerUsed[li] {
				continue
			}
			if ll.ExternalRef == ref || ll.TxID == ref {
				ledgerUsed[li] = true
				extUsed[ei] = true
				if ll.SignedDeltaMinor == ext.SignedDeltaMinor {
					rep.Matched = append(rep.Matched, ReconciledPair{
						TxID:             ll.TxID,
						StatementLineID:  ext.StatementLineID,
						Reference:        ref,
						SignedDeltaMinor: ll.SignedDeltaMinor,
						LedgerTimestamp:  ll.Timestamp,
						ExternalPostedAt: ext.PostedAt,
					})
				} else {
					rep.AmountMismatches = append(rep.AmountMismatches, ReconciliationAmountMismatch{
						TxID:                ll.TxID,
						StatementLineID:     ext.StatementLineID,
						Reference:           ref,
						LedgerSignedMinor:   ll.SignedDeltaMinor,
						ExternalSignedMinor: ext.SignedDeltaMinor,
						DifferenceMinor:     ll.SignedDeltaMinor - ext.SignedDeltaMinor,
					})
				}
				break
			}
		}
	}

	// Pass 2: Deterministic FIFO match for unreferenced lines with identical SignedDeltaMinor within 5 days
	const maxDateSkew = 5 * 24 * time.Hour
	for ei, ext := range externalLines {
		if extUsed[ei] || strings.TrimSpace(ext.Reference) != "" {
			continue
		}
		for li, ll := range ledgerLines {
			if ledgerUsed[li] || ll.SignedDeltaMinor != ext.SignedDeltaMinor {
				continue
			}
			if !ext.PostedAt.IsZero() && !ll.Timestamp.IsZero() {
				diff := ext.PostedAt.Sub(ll.Timestamp)
				if diff < 0 {
					diff = -diff
				}
				if diff > maxDateSkew {
					continue
				}
			}
			ledgerUsed[li] = true
			extUsed[ei] = true
			rep.Matched = append(rep.Matched, ReconciledPair{
				TxID:             ll.TxID,
				StatementLineID:  ext.StatementLineID,
				SignedDeltaMinor: ll.SignedDeltaMinor,
				LedgerTimestamp:  ll.Timestamp,
				ExternalPostedAt: ext.PostedAt,
			})
			break
		}
	}

	for li, ll := range ledgerLines {
		if !ledgerUsed[li] {
			rep.LedgerOnly = append(rep.LedgerOnly, ll)
		}
	}
	for ei, ext := range externalLines {
		if !extUsed[ei] {
			rep.StatementOnly = append(rep.StatementOnly, ext)
		}
	}
	rep.IsReconciled = len(rep.LedgerOnly) == 0 && len(rep.StatementOnly) == 0 && len(rep.AmountMismatches) == 0
	return rep, nil
}

// ============================================================================
// 5. Crash-Safe CRC32C Framed FileJournal & Replay
// ============================================================================

var (
	journalMagicBytes = [4]byte{'R', 'G', 'J', '1'}
	crc32cTable       = crc32.MakeTable(crc32.Castagnoli)
)

const (
	journalRecordAccount  byte = 'A'
	journalRecordTx       byte = 'T'
	journalRecordReversal byte = 'R'
	maxJournalFrameBytes       = 16 * 1024 * 1024
)

type reversalLinkRecord struct {
	OriginalTxID string `json:"original_tx_id"`
	ReversalTxID string `json:"reversal_tx_id"`
	Reason       string `json:"reason,omitempty"`
}

type journalFrame struct {
	kind    byte
	payload []byte
}

// FileJournal is an append-only, fsync-backed durable ledger log protected by CRC32C (Castagnoli) frame checksums.
type FileJournal struct {
	mu     sync.Mutex
	path   string
	file   *os.File
	frames []journalFrame
	closed bool
}

// OpenFileJournal opens or creates a durable FileJournal at path and verifies the CRC32C checksum
// of every stored frame before returning. Any corrupted or truncated frame fails with ErrJournalCorrupted.
func OpenFileJournal(path string) (*FileJournal, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	frames, err := readAndVerifyAllJournalFrames(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &FileJournal{
		path:   path,
		file:   f,
		frames: frames,
	}, nil
}

func readAndVerifyAllJournalFrames(r io.ReadSeeker) ([]journalFrame, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	var frames []journalFrame
	var header [13]byte // 4 magic + 1 kind + 4 len + 4 crc32c
	for {
		n, err := io.ReadFull(r, header[:])
		if err == io.EOF && n == 0 {
			break
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, fmt.Errorf("%w: truncated frame header", ErrJournalCorrupted)
		}
		if err != nil {
			return nil, err
		}
		if header[0] != journalMagicBytes[0] || header[1] != journalMagicBytes[1] ||
			header[2] != journalMagicBytes[2] || header[3] != journalMagicBytes[3] {
			return nil, fmt.Errorf("%w: invalid frame magic", ErrJournalCorrupted)
		}
		kind := header[4]
		payloadLen := binary.BigEndian.Uint32(header[5:9])
		storedCRC := binary.BigEndian.Uint32(header[9:13])
		if payloadLen == 0 || payloadLen > maxJournalFrameBytes {
			return nil, fmt.Errorf("%w: invalid payload length %d", ErrJournalCorrupted, payloadLen)
		}

		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil, fmt.Errorf("%w: truncated frame payload", ErrJournalCorrupted)
			}
			return nil, err
		}

		crc := crc32.Update(0, crc32cTable, header[4:9])
		crc = crc32.Update(crc, crc32cTable, payload)
		if crc != storedCRC {
			return nil, fmt.Errorf("%w: CRC32C mismatch (got 0x%08x, expected 0x%08x)", ErrJournalCorrupted, crc, storedCRC)
		}
		frames = append(frames, journalFrame{kind: kind, payload: payload})
	}
	return frames, nil
}

func (j *FileJournal) appendRawFrame(kind byte, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > maxJournalFrameBytes {
		return ErrJournalCorrupted
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.file == nil {
		return ErrJournalClosed
	}

	var header [13]byte
	copy(header[0:4], journalMagicBytes[:])
	header[4] = kind
	binary.BigEndian.PutUint32(header[5:9], uint32(len(payload)))
	crc := crc32.Update(0, crc32cTable, header[4:9])
	crc = crc32.Update(crc, crc32cTable, payload)
	binary.BigEndian.PutUint32(header[9:13], crc)

	frameBuf := make([]byte, 13+len(payload))
	copy(frameBuf[:13], header[:])
	copy(frameBuf[13:], payload)

	if _, err := j.file.Write(frameBuf); err != nil {
		return err
	}
	if err := j.file.Sync(); err != nil {
		return err
	}
	j.frames = append(j.frames, journalFrame{kind: kind, payload: payload})
	return nil
}

// ErrJournalClosed indicates an operation was attempted on a closed FileJournal.
var ErrJournalClosed = errors.New("ledger: file journal is closed")

func (j *FileJournal) appendAccountSpec(spec AccountSpec) error {
	return j.appendRawFrame(journalRecordAccount, spec)
}

func (j *FileJournal) appendTransaction(tx Transaction) error {
	return j.appendRawFrame(journalRecordTx, tx)
}

func (j *FileJournal) appendReversalLink(link reversalLinkRecord) error {
	return j.appendRawFrame(journalRecordReversal, link)
}

// FrameCount returns the number of verified frames recorded in the journal.
func (j *FileJournal) FrameCount() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.frames)
}

// Close syncs and closes the underlying journal file.
func (j *FileJournal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	if j.file != nil {
		_ = j.file.Sync()
		return j.file.Close()
	}
	return nil
}

// AttachJournal binds FileJournal j to Engine e so subsequent RegisterAccount, CommitTransaction,
// and ReverseTransaction calls persist CRC32C-checked frames to disk.
func (e *Engine) AttachJournal(j *FileJournal) {
	e.mu.Lock()
	e.journal = j
	e.mu.Unlock()
}

// Replay reconstructs a deterministic Engine from all verified CRC32C frames in j and attaches j for future writes.
func (j *FileJournal) Replay() (*Engine, error) {
	j.mu.Lock()
	snapshot := make([]journalFrame, len(j.frames))
	copy(snapshot, j.frames)
	j.mu.Unlock()

	eng := NewEngine()
	for idx, fr := range snapshot {
		switch fr.kind {
		case journalRecordAccount:
			var sp AccountSpec
			if err := json.Unmarshal(fr.payload, &sp); err != nil {
				return nil, fmt.Errorf("%w: frame %d account decode: %v", ErrJournalCorrupted, idx, err)
			}
			if err := eng.registerAccountInternal(sp, false); err != nil {
				return nil, err
			}
		case journalRecordTx:
			var tx Transaction
			if err := json.Unmarshal(fr.payload, &tx); err != nil {
				return nil, fmt.Errorf("%w: frame %d tx decode: %v", ErrJournalCorrupted, idx, err)
			}
			expectedRoot := tx.StateRoot
			replayed, err := eng.commitTransactionInternal(tx, false)
			if err != nil {
				return nil, err
			}
			if expectedRoot != "" && replayed.StateRoot != expectedRoot {
				return nil, fmt.Errorf("%w: state root mismatch on replay of %q", ErrJournalCorrupted, tx.TxID)
			}
		case journalRecordReversal:
			var link reversalLinkRecord
			if err := json.Unmarshal(fr.payload, &link); err != nil {
				return nil, fmt.Errorf("%w: frame %d reversal decode: %v", ErrJournalCorrupted, idx, err)
			}
			eng.mu.Lock()
			eng.reversedBy[link.OriginalTxID] = link.ReversalTxID
			if origIdx, ok := eng.txIndexByID[link.OriginalTxID]; ok {
				eng.committedTxs[origIdx].ReversedByTxID = link.ReversalTxID
			}
			eng.mu.Unlock()
		default:
			return nil, fmt.Errorf("%w: unknown frame kind %q", ErrJournalCorrupted, fr.kind)
		}
	}
	eng.AttachJournal(j)
	return eng, nil
}
