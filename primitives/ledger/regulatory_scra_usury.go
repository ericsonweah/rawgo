package ledger

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
)

const (
	// SCRAMaxAnnualRateBps is the statutory 6.00% per annum (600 bps) interest and fee ceiling
	// mandated by the Servicemembers Civil Relief Act, 50 U.S.C. § 3937(a)(1).
	SCRAMaxAnnualRateBps int64 = 600

	// SCRANoticeWindowDays is the statutory 180-day post-service notice deadline under 50 U.S.C. § 3937(b)(1).
	SCRANoticeWindowDays int = 180
)

var (
	// ErrLoanNotFound indicates the requested LoanID is not registered in LoanServicer.
	ErrLoanNotFound = errors.New("ledger: loan account not found")
	// ErrSCRAIneligible indicates an obligation does not qualify for SCRA 50 U.S.C. § 3937 protection.
	ErrSCRAIneligible = errors.New("ledger: obligation ineligible for SCRA 50 U.S.C. § 3937 protection")
	// ErrRegulatoryViolation indicates one or more usury, APR, points/fees, or late-fee policy violations.
	ErrRegulatoryViolation = errors.New("ledger: loan violates regulatory cap policy")
)

// ============================================================================
// 1. Stateful LoanServicer & LoanAccount Subledger Integration
// ============================================================================

// LoanHistoricalPeriod records exact minor-unit billing and payment activity for one installment period.
type LoanHistoricalPeriod struct {
	PeriodNumber            int       `json:"period_number"`
	AccrualStartDate        time.Time `json:"accrual_start_date"`
	DueDate                 time.Time `json:"due_date"`
	AppliedRateBps          int64     `json:"applied_rate_bps"`
	BeginningPrincipalMinor int64     `json:"beginning_principal_minor"`
	InterestChargedMinor    int64     `json:"interest_charged_minor"`
	ServiceFeeChargedMinor  int64     `json:"service_fee_charged_minor"`
	PrincipalPaidMinor      int64     `json:"principal_paid_minor"`
	InterestPaidMinor       int64     `json:"interest_paid_minor"`
	ServiceFeePaidMinor     int64     `json:"service_fee_paid_minor"`
	EndingPrincipalMinor    int64     `json:"ending_principal_minor"`
	Paid                    bool      `json:"paid"`
	AccrualTxID             string    `json:"accrual_tx_id,omitempty"`
	CollectionTxID          string    `json:"collection_tx_id,omitempty"`
}

// LoanAccount represents a serviced loan obligation synchronized with GeneralLedger.
type LoanAccount struct {
	LoanID                       string                 `json:"loan_id"`
	Spec                         FixedLoanSpec          `json:"spec"`
	IsMortgage                   bool                   `json:"is_mortgage"`
	OriginatedDate               time.Time              `json:"originated_date"`
	ContractualRateBps           int64                  `json:"contractual_rate_bps"`
	CurrentRateBps               int64                  `json:"current_rate_bps"`
	ContractualServiceFeeMinor   int64                  `json:"contractual_service_fee_minor,omitempty"`
	ActiveServiceFeeMinor        int64                  `json:"active_service_fee_minor,omitempty"`
	RemainingPrincipalMinor      int64                  `json:"remaining_principal_minor"`
	AccruedUnpaidInterestMinor   int64                  `json:"accrued_unpaid_interest_minor"`
	UnpaidFeesMinor              int64                  `json:"unpaid_fees_minor"`
	PaidThroughPeriod            int                    `json:"paid_through_period"`
	CurrentScheduledPaymentMinor int64                  `json:"current_scheduled_payment_minor"`
	Schedule                     *AmortizationSchedule  `json:"schedule"`
	BilledPeriods                []LoanHistoricalPeriod `json:"billed_periods,omitempty"`
	LedgerAccounts               LoanLedgerAccounts     `json:"ledger_accounts"`
	SCRAActive                   bool                   `json:"scra_active,omitempty"`
	SCRACappedRateBps            int64                  `json:"scra_capped_rate_bps,omitempty"`
	SCRAProtectionStartDate      time.Time              `json:"scra_protection_start_date,omitempty"`
	SCRAProtectionEndDate        time.Time              `json:"scra_protection_end_date,omitempty"`
	TotalSCRAForgivenMinor       int64                  `json:"total_scra_forgiven_minor,omitempty"`
}

// LoanOriginationOptions configures optional disbursement posting, periodic service fees, and pre-origination regulatory caps.
type LoanOriginationOptions struct {
	IsMortgage                  bool                 `json:"is_mortgage,omitempty"`
	PeriodicServiceFeeMinor     int64                `json:"periodic_service_fee_minor,omitempty"`
	OriginationFeeWithheldMinor int64                `json:"origination_fee_withheld_minor,omitempty"`
	DisbursementTxID            string               `json:"disbursement_tx_id,omitempty"`
	PostedAt                    time.Time            `json:"posted_at,omitempty"`
	RegulatoryPolicy            *RegulatoryCapPolicy `json:"regulatory_policy,omitempty"`
	GracePeriodDays             int                  `json:"grace_period_days,omitempty"`
	LateFeeFlatMinor            int64                `json:"late_fee_flat_minor,omitempty"`
	LateFeeInstallmentBps       int64                `json:"late_fee_installment_bps,omitempty"`
}

// LoanServicer coordinates LoanAccount lifecycles, billing/payment waterfalls, returns, and SCRA recasts.
type LoanServicer struct {
	mu    sync.RWMutex
	loans map[string]*LoanAccount
}

// NewLoanServicer creates an empty thread-safe LoanServicer.
func NewLoanServicer() *LoanServicer {
	return &LoanServicer{
		loans: make(map[string]*LoanAccount),
	}
}

func cloneLoanAccount(src *LoanAccount) *LoanAccount {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Schedule != nil {
		schCp := *src.Schedule
		schCp.Installments = append([]AmortizationInstallment(nil), src.Schedule.Installments...)
		cp.Schedule = &schCp
	}
	if len(src.BilledPeriods) > 0 {
		cp.BilledPeriods = append([]LoanHistoricalPeriod(nil), src.BilledPeriods...)
	}
	return &cp
}

// OriginateLoan validates regulatory caps (if configured), generates the exact minor-unit AmortizationSchedule,
// optionally posts the double-entry disbursement to gl, and registers the LoanAccount in s.
func (s *LoanServicer) OriginateLoan(
	gl *GeneralLedger,
	spec FixedLoanSpec,
	accts LoanLedgerAccounts,
	opts LoanOriginationOptions,
) (*LoanAccount, error) {
	loanID := strings.TrimSpace(spec.LoanID)
	if loanID == "" {
		return nil, fmt.Errorf("%w: loan_id is required", ErrInvalidLoanSpec)
	}
	if opts.PeriodicServiceFeeMinor < 0 || opts.OriginationFeeWithheldMinor < 0 {
		return nil, ErrInvalidLoanSpec
	}
	if opts.OriginationFeeWithheldMinor > 0 && spec.PrepaidFinanceChargesMinor == 0 {
		spec.PrepaidFinanceChargesMinor = opts.OriginationFeeWithheldMinor
	}

	if opts.RegulatoryPolicy != nil {
		comp, err := ValidateLoanRegulatoryCaps(*opts.RegulatoryPolicy, LoanRegulatoryRequest{
			Spec:                        spec,
			OriginationPointsFeesMinor:  spec.PrepaidFinanceChargesMinor,
			PeriodicServiceFeeMinor:     opts.PeriodicServiceFeeMinor,
			LateFeeFlatMinor:            opts.LateFeeFlatMinor,
			LateFeeInstallmentBps:       opts.LateFeeInstallmentBps,
			GracePeriodDays:             opts.GracePeriodDays,
		})
		if err != nil {
			return nil, err
		}
		if !comp.Compliant {
			return nil, comp.Err()
		}
	}

	sched, err := GenerateAmortizationSchedule(spec)
	if err != nil {
		return nil, err
	}

	origDate := normalizeDateUTC(spec.OriginationDate)
	if spec.OriginationDate.IsZero() && len(sched.Installments) > 0 {
		origDate = sched.Installments[0].AccrualStartDate
	}

	if gl != nil && strings.TrimSpace(opts.DisbursementTxID) != "" {
		postedAt := opts.PostedAt
		if postedAt.IsZero() {
			postedAt = origDate
		}
		if _, err := gl.PostLoanDisbursement(accts, LoanDisbursementRequest{
			TxID:                        opts.DisbursementTxID,
			IdempotencyKey:              opts.DisbursementTxID,
			LoanID:                      loanID,
			PrincipalMinor:              spec.PrincipalMinor,
			OriginationFeeWithheldMinor: opts.OriginationFeeWithheldMinor,
			PostedAt:                    postedAt,
		}); err != nil {
			return nil, err
		}
	}

	isMort := opts.IsMortgage || spec.Profile == LoanProfileMortgage
	acct := &LoanAccount{
		LoanID:                       loanID,
		Spec:                         spec,
		IsMortgage:                   isMort,
		OriginatedDate:               origDate,
		ContractualRateBps:           spec.AnnualRateBps,
		CurrentRateBps:               spec.AnnualRateBps,
		ContractualServiceFeeMinor:   opts.PeriodicServiceFeeMinor,
		ActiveServiceFeeMinor:        opts.PeriodicServiceFeeMinor,
		RemainingPrincipalMinor:      spec.PrincipalMinor,
		CurrentScheduledPaymentMinor: sched.ContractualPaymentMinor + opts.PeriodicServiceFeeMinor,
		Schedule:                     sched,
		LedgerAccounts:               accts,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.loans[loanID]; exists {
		return nil, fmt.Errorf("%w: duplicate loan_id %q", ErrInvalidLoanSpec, loanID)
	}
	s.loans[loanID] = acct
	return cloneLoanAccount(acct), nil
}

// RegisterLoan registers an existing LoanAccount directly in s.
func (s *LoanServicer) RegisterLoan(loan *LoanAccount) error {
	if loan == nil || strings.TrimSpace(loan.LoanID) == "" {
		return ErrInvalidLoanSpec
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := cloneLoanAccount(loan)
	cp.LoanID = strings.TrimSpace(cp.LoanID)
	if cp.ContractualRateBps == 0 {
		cp.ContractualRateBps = cp.CurrentRateBps
	}
	if cp.OriginatedDate.IsZero() {
		cp.OriginatedDate = normalizeDateUTC(cp.Spec.OriginationDate)
	}
	s.loans[cp.LoanID] = cp
	return nil
}

// GetLoan returns a snapshot copy of the LoanAccount for loanID.
func (s *LoanServicer) GetLoan(loanID string) (*LoanAccount, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acct, ok := s.loans[strings.TrimSpace(loanID)]
	if !ok {
		return nil, false
	}
	return cloneLoanAccount(acct), true
}

// BillAndCollectInstallment posts periodic interest accrual (and any active periodic service fee) to gl,
// optionally collects the scheduled borrower payment via PostLoanPaymentWaterfall, and records the period on LoanAccount.
func (s *LoanServicer) BillAndCollectInstallment(
	gl *GeneralLedger,
	loanID string,
	periodNumber int,
	collectPayment bool,
	txPrefix string,
	cashOverrideAccountID string,
) (*LoanHistoricalPeriod, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	acct, ok := s.loans[strings.TrimSpace(loanID)]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrLoanNotFound, loanID)
	}
	if acct.Schedule == nil || periodNumber < 1 || periodNumber > len(acct.Schedule.Installments) {
		return nil, ErrInvalidLoanSpec
	}
	inst := acct.Schedule.Installments[periodNumber-1]
	cur := strings.ToUpper(strings.TrimSpace(acct.LedgerAccounts.Currency))
	if cur == "" {
		cur = acct.Schedule.Currency
	}
	if txPrefix == "" {
		txPrefix = fmt.Sprintf("loan-%s-p%03d", acct.LoanID, periodNumber)
	}

	accrualTxID := txPrefix + "-accrue"
	if gl != nil && inst.InterestMinor > 0 {
		if _, err := gl.PostInterestAccrual(
			acct.LedgerAccounts,
			accrualTxID,
			accrualTxID,
			acct.LoanID,
			inst.InterestMinor,
			inst.DueDate,
		); err != nil {
			return nil, err
		}
	}
	acct.AccruedUnpaidInterestMinor += inst.InterestMinor

	svcFee := acct.ActiveServiceFeeMinor
	if gl != nil && svcFee > 0 {
		feeRec := strings.TrimSpace(acct.LedgerAccounts.FeeReceivableAccountID)
		feeInc := strings.TrimSpace(acct.LedgerAccounts.FeeIncomeAccountID)
		if feeRec != "" && feeInc != "" {
			feeTxID := txPrefix + "-svcfee"
			if _, err := gl.CommitTransaction(Transaction{
				TxID:           feeTxID,
				IdempotencyKey: feeTxID,
				Description:    "periodic loan service fee " + acct.LoanID,
				Timestamp:      inst.DueDate,
				Postings: []Posting{
					{AccountID: feeRec, Type: EntryDebit, AmountCents: svcFee, Currency: cur, Memo: "service fee " + acct.LoanID},
					{AccountID: feeInc, Type: EntryCredit, AmountCents: svcFee, Currency: cur, Memo: "service fee income " + acct.LoanID},
				},
			}); err != nil {
				return nil, err
			}
		}
	}
	acct.UnpaidFeesMinor += svcFee

	rec := LoanHistoricalPeriod{
		PeriodNumber:            periodNumber,
		AccrualStartDate:        inst.AccrualStartDate,
		DueDate:                 inst.DueDate,
		AppliedRateBps:          inst.AppliedRateBps,
		BeginningPrincipalMinor: inst.BeginningBalanceMinor,
		InterestChargedMinor:    inst.InterestMinor,
		ServiceFeeChargedMinor:  svcFee,
		EndingPrincipalMinor:    acct.RemainingPrincipalMinor,
		AccrualTxID:             accrualTxID,
	}

	if collectPayment {
		totalDue := inst.TotalPaymentMinor + svcFee
		colTxID := txPrefix + "-pmt"
		acctsForPmt := acct.LedgerAccounts
		if strings.TrimSpace(cashOverrideAccountID) != "" {
			acctsForPmt.CashAccountID = strings.TrimSpace(cashOverrideAccountID)
		}
		if gl != nil && totalDue > 0 {
			rcpt, err := gl.PostLoanPaymentWaterfall(acctsForPmt, LoanPaymentWaterfallRequest{
				TxID:                    colTxID,
				IdempotencyKey:          colTxID,
				LoanID:                  acct.LoanID,
				PaymentMinor:            totalDue,
				FeesDueMinor:            acct.UnpaidFeesMinor,
				AccruedInterestDueMinor: acct.AccruedUnpaidInterestMinor,
				PrincipalBalanceMinor:   acct.RemainingPrincipalMinor,
				PostedAt:                inst.DueDate,
			})
			if err != nil {
				return nil, err
			}
			acct.UnpaidFeesMinor -= rcpt.AppliedFeesMinor
			acct.AccruedUnpaidInterestMinor -= rcpt.AppliedInterestMinor
			acct.RemainingPrincipalMinor -= rcpt.AppliedPrincipalMinor
			rec.ServiceFeePaidMinor = rcpt.AppliedFeesMinor
			rec.InterestPaidMinor = rcpt.AppliedInterestMinor
			rec.PrincipalPaidMinor = rcpt.AppliedPrincipalMinor
		} else {
			prinPaid := inst.ScheduledPrincipalMinor + inst.ExtraPrincipalMinor
			acct.UnpaidFeesMinor -= svcFee
			acct.AccruedUnpaidInterestMinor -= inst.InterestMinor
			acct.RemainingPrincipalMinor -= prinPaid
			rec.ServiceFeePaidMinor = svcFee
			rec.InterestPaidMinor = inst.InterestMinor
			rec.PrincipalPaidMinor = prinPaid
		}
		rec.EndingPrincipalMinor = acct.RemainingPrincipalMinor
		rec.Paid = true
		rec.CollectionTxID = colTxID
		if periodNumber > acct.PaidThroughPeriod {
			acct.PaidThroughPeriod = periodNumber
		}
	}

	acct.BilledPeriods = append(acct.BilledPeriods, rec)
	cp := rec
	return &cp, nil
}

// BillAndCollectThrough bills and collects all scheduled installments on loanID with DueDate <= throughDate.
func (s *LoanServicer) BillAndCollectThrough(gl *GeneralLedger, loanID string, throughDate time.Time, txPrefix string) (int, error) {
	cutoff := normalizeDateUTC(throughDate)
	acctSnap, ok := s.GetLoan(loanID)
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrLoanNotFound, loanID)
	}
	if acctSnap.Schedule == nil {
		return 0, ErrInvalidLoanSpec
	}
	count := 0
	for _, inst := range acctSnap.Schedule.Installments {
		if inst.PeriodNumber <= acctSnap.PaidThroughPeriod {
			continue
		}
		if inst.DueDate.After(cutoff) {
			break
		}
		pfx := fmt.Sprintf("%s-p%03d", txPrefix, inst.PeriodNumber)
		if txPrefix == "" {
			pfx = ""
		}
		if _, err := s.BillAndCollectInstallment(gl, loanID, inst.PeriodNumber, true, pfx, ""); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

func (s *LoanServicer) applyReturnedSettlementToLoan(item PendingSettlementItem, nsfFeeMinor int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acct, ok := s.loans[strings.TrimSpace(item.LoanID)]
	if !ok {
		return
	}
	if item.Direction == SettlementInboundCollection {
		for i := len(acct.BilledPeriods) - 1; i >= 0; i-- {
			bp := &acct.BilledPeriods[i]
			if bp.Paid && (bp.CollectionTxID == item.OriginatingTxID || item.OriginatingTxID != "") {
				if bp.CollectionTxID != "" && bp.CollectionTxID != item.OriginatingTxID {
					continue
				}
				acct.RemainingPrincipalMinor += bp.PrincipalPaidMinor
				acct.AccruedUnpaidInterestMinor += bp.InterestPaidMinor
				acct.UnpaidFeesMinor += bp.ServiceFeePaidMinor
				bp.PrincipalPaidMinor = 0
				bp.InterestPaidMinor = 0
				bp.ServiceFeePaidMinor = 0
				bp.EndingPrincipalMinor = acct.RemainingPrincipalMinor
				bp.Paid = false
				if acct.PaidThroughPeriod >= bp.PeriodNumber {
					acct.PaidThroughPeriod = bp.PeriodNumber - 1
				}
				break
			}
		}
		if nsfFeeMinor > 0 {
			acct.UnpaidFeesMinor += nsfFeeMinor
		}
	}
}

// ============================================================================
// 2. SCRA (50 U.S.C. § 3937) Active-Duty 6.00% Cap, Forgiveness & Re-Amortization
// ============================================================================

// SCRAProtectionRequest configures active-duty SCRA rate-cap, retroactive excess forgiveness, and re-amortization.
type SCRAProtectionRequest struct {
	LoanID                         string    `json:"loan_id"`
	ActiveDutyStartDate            time.Time `json:"active_duty_start_date"`
	ActiveDutyEndDate              time.Time `json:"active_duty_end_date,omitempty"` // optional; zero means ongoing active duty
	NoticeReceivedDate             time.Time `json:"notice_received_date,omitempty"` // optional; checked against 180-day post-release limit
	AsOfDate                       time.Time `json:"as_of_date"`
	IsMortgage                     bool      `json:"is_mortgage,omitempty"`
	RefundExcessToBorrower         bool      `json:"refund_excess_to_borrower,omitempty"`
	InterestForgivenessAccountID   string    `json:"interest_forgiveness_account_id,omitempty"`   // Debit account (defaults to InterestIncomeAccountID)
	BorrowerRefundPayableAccountID string    `json:"borrower_refund_payable_account_id,omitempty"` // Liability account when refunding or overflowing principal
	ForgivenessTxID                string    `json:"forgiveness_tx_id,omitempty"`
}

// SCRAProtectionResult reports exact statutory forgiveness, GL transaction, rate reduction, and recast payment details.
type SCRAProtectionResult struct {
	LoanID                         string                `json:"loan_id"`
	IsMortgage                     bool                  `json:"is_mortgage"`
	ProtectionStartDate            time.Time             `json:"protection_start_date"`
	ProtectionEndDate              time.Time             `json:"protection_end_date,omitempty"`
	OpenEndedActiveDuty            bool                  `json:"open_ended_active_duty"`
	CurrentlyProtectedAsOf         bool                  `json:"currently_protected_as_of"`
	PriorRateBps                   int64                 `json:"prior_rate_bps"`
	ActiveRateBps                  int64                 `json:"active_rate_bps"`
	CappedRateBps                  int64                 `json:"capped_rate_bps"`
	RetroactiveExcessInterestMinor int64                 `json:"retroactive_excess_interest_minor"`
	RetroactiveExcessFeeMinor      int64                 `json:"retroactive_excess_fee_minor"`
	TotalForgivenMinor             int64                 `json:"total_forgiven_minor"`
	DeferredInterestMinor          int64                 `json:"deferred_interest_minor"` // strictly 0 per 50 U.S.C. § 3937(a)(2)
	CreditedToPrincipalMinor       int64                 `json:"credited_to_principal_minor"`
	CreditedToAccruedIntMinor      int64                 `json:"credited_to_accrued_interest_minor"`
	CreditedToUnpaidFeesMinor      int64                 `json:"credited_to_unpaid_fees_minor"`
	CreditedToBorrowerRefundMinor  int64                 `json:"credited_to_borrower_refund_minor"`
	ForgivenessTxID                string                `json:"forgiveness_tx_id,omitempty"`
	PriorPeriodicPaymentMinor      int64                 `json:"prior_periodic_payment_minor"`
	NewPeriodicPaymentMinor        int64                 `json:"new_periodic_payment_minor"`
	RemainingPrincipalAfterMinor   int64                 `json:"remaining_principal_after_minor"`
	ReamortizedSchedule            *AmortizationSchedule `json:"reamortized_schedule"`
}

// ApplySCRAProtection enforces 50 U.S.C. § 3937 on a pre-service loan obligation:
//  1. Verifies OriginatedDate < ActiveDutyStartDate (and 180-day post-release notice deadline when applicable);
//  2. Determines the statutory 6.00% (600 bps) protection window (extending +1 year post-service for mortgages per § 3937(a)(1)(A));
//  3. Computes exact retroactive excess interest + periodic service fees (§ 3937(d)(1)) over [ActiveDutyStartDate, AsOfDate];
//  4. Permanently forgives (never defers) all excess interest via a balanced GeneralLedger journal entry;
//  5. Lowers the active rate to min(currentRateBps, 600) (capping service fees within the 6.00% ceiling) and re-amortizes
//     remaining installments over the remaining term so the borrower's periodic payment strictly decreases.
func ApplySCRAProtection(
	gl *GeneralLedger,
	servicer *LoanServicer,
	req SCRAProtectionRequest,
) (*SCRAProtectionResult, error) {
	if gl == nil || servicer == nil {
		return nil, fmt.Errorf("%w: GeneralLedger and LoanServicer are required", ErrSCRAIneligible)
	}
	if req.ActiveDutyStartDate.IsZero() {
		return nil, fmt.Errorf("%w: active_duty_start_date is required", ErrSCRAIneligible)
	}

	servicer.mu.Lock()
	defer servicer.mu.Unlock()

	loan, ok := servicer.loans[strings.TrimSpace(req.LoanID)]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrLoanNotFound, req.LoanID)
	}

	origDate := normalizeDateUTC(loan.OriginatedDate)
	if origDate.IsZero() {
		origDate = normalizeDateUTC(loan.Spec.OriginationDate)
	}
	dutyStart := normalizeDateUTC(req.ActiveDutyStartDate)

	// 1. Pre-service obligation requirement (50 U.S.C. § 3937(a)(1)): OriginatedDate < ActiveDutyStartDate
	if !origDate.Before(dutyStart) {
		return nil, fmt.Errorf("%w: loan originated %s on or after active-duty start %s",
			ErrSCRAIneligible, origDate.Format("2006-01-02"), dutyStart.Format("2006-01-02"))
	}

	isMortgage := req.IsMortgage || loan.IsMortgage || loan.Spec.Profile == LoanProfileMortgage
	openEnded := req.ActiveDutyEndDate.IsZero()
	var protectionEnd time.Time
	if !openEnded {
		dutyEnd := normalizeDateUTC(req.ActiveDutyEndDate)
		if dutyEnd.Before(dutyStart) {
			return nil, fmt.Errorf("%w: active_duty_end_date %s precedes active_duty_start_date %s",
				ErrSCRAIneligible, dutyEnd.Format("2006-01-02"), dutyStart.Format("2006-01-02"))
		}
		if !req.NoticeReceivedDate.IsZero() {
			noticeDt := normalizeDateUTC(req.NoticeReceivedDate)
			if calendarDaysBetween(dutyEnd, noticeDt) > SCRANoticeWindowDays {
				return nil, fmt.Errorf("%w: notice received %s exceeds 180-day window after release %s (50 U.S.C. § 3937(b)(1))",
					ErrSCRAIneligible, noticeDt.Format("2006-01-02"), dutyEnd.Format("2006-01-02"))
			}
		}
		if isMortgage {
			// 50 U.S.C. § 3937(a)(1)(A): during military service AND one year thereafter for mortgages
			protectionEnd = AddMonthsClamped(dutyEnd, dutyEnd.Day(), 12)
		} else {
			// 50 U.S.C. § 3937(a)(1)(B): during military service for non-mortgage obligations
			protectionEnd = dutyEnd
		}
	}

	asOf := normalizeDateUTC(req.AsOfDate)
	if req.AsOfDate.IsZero() {
		asOf = dutyStart
	}
	if asOf.Before(dutyStart) {
		return nil, fmt.Errorf("%w: as_of_date %s precedes active_duty_start_date %s",
			ErrSCRAIneligible, asOf.Format("2006-01-02"), dutyStart.Format("2006-01-02"))
	}

	dc := loan.Spec.DayCount
	if dc == "" {
		dc = DayCount30_360US
	}
	mode := normalizeRoundingMode(loan.Spec.Rounding)
	ppy := loan.Spec.PeriodsPerYear
	if ppy <= 0 {
		ppy = 12
	}
	cur := strings.ToUpper(strings.TrimSpace(loan.LedgerAccounts.Currency))
	if cur == "" && loan.Schedule != nil {
		cur = loan.Schedule.Currency
	}
	if cur == "" {
		cur = "USD"
	}

	// 2. Build historical periods to inspect for retroactive excess interest/fees over [dutyStart, min(asOf, protectionEnd)]
	retroEnd := asOf
	if !openEnded && protectionEnd.Before(retroEnd) {
		retroEnd = protectionEnd
	}

	periods := loan.BilledPeriods
	if len(periods) == 0 && loan.Schedule != nil && loan.PaidThroughPeriod > 0 {
		periods = make([]LoanHistoricalPeriod, 0, loan.PaidThroughPeriod)
		for i := 0; i < loan.PaidThroughPeriod && i < len(loan.Schedule.Installments); i++ {
			inst := loan.Schedule.Installments[i]
			periods = append(periods, LoanHistoricalPeriod{
				PeriodNumber:            inst.PeriodNumber,
				AccrualStartDate:        inst.AccrualStartDate,
				DueDate:                 inst.DueDate,
				AppliedRateBps:          inst.AppliedRateBps,
				BeginningPrincipalMinor: inst.BeginningBalanceMinor,
				InterestChargedMinor:    inst.InterestMinor,
				ServiceFeeChargedMinor:  loan.ContractualServiceFeeMinor,
				PrincipalPaidMinor:      inst.ScheduledPrincipalMinor + inst.ExtraPrincipalMinor,
				InterestPaidMinor:       inst.InterestMinor,
				ServiceFeePaidMinor:     loan.ContractualServiceFeeMinor,
				EndingPrincipalMinor:    inst.EndingBalanceMinor,
				Paid:                    true,
			})
		}
	}

	var paidExcessIntMinor, unpaidExcessIntMinor int64
	var paidExcessFeeMinor, unpaidExcessFeeMinor int64

	for _, p := range periods {
		ovStart := normalizeDateUTC(p.AccrualStartDate)
		if dutyStart.After(ovStart) {
			ovStart = dutyStart
		}
		ovEnd := normalizeDateUTC(p.DueDate)
		if retroEnd.Before(ovEnd) {
			ovEnd = retroEnd
		}
		if !ovEnd.After(ovStart) {
			continue
		}

		// Compute prorated actual interest & service fees charged inside [ovStart, ovEnd]
		chargedIntInWindow := p.InterestChargedMinor
		chargedFeeInWindow := p.ServiceFeeChargedMinor
		pStart := normalizeDateUTC(p.AccrualStartDate)
		pEnd := normalizeDateUTC(p.DueDate)
		if !ovStart.Equal(pStart) || !ovEnd.Equal(pEnd) {
			fullYF, _, err := YearFractionRat(pStart, pEnd, dc)
			if err != nil {
				return nil, err
			}
			ovYF, _, err := YearFractionRat(ovStart, ovEnd, dc)
			if err != nil {
				return nil, err
			}
			if fullYF.Sign() > 0 {
				frac := new(big.Rat).Quo(ovYF, fullYF)
				chargedIntInWindow, err = RoundRatToInt64(new(big.Rat).Mul(big.NewRat(p.InterestChargedMinor, 1), frac), mode)
				if err != nil {
					return nil, err
				}
				chargedFeeInWindow, err = RoundRatToInt64(new(big.Rat).Mul(big.NewRat(p.ServiceFeeChargedMinor, 1), frac), mode)
				if err != nil {
					return nil, err
				}
			}
		}

		// Maximum combined charge (interest + service fees per 50 U.S.C. § 3937(d)(1)) at 6.00% p.a.
		maxAllowedMinor, _, err := computeAccruedInterestMinor(p.BeginningPrincipalMinor, SCRAMaxAnnualRateBps, ovStart, ovEnd, dc, mode)
		if err != nil {
			return nil, err
		}

		totalCharged := chargedIntInWindow + chargedFeeInWindow
		if totalCharged <= maxAllowedMinor {
			continue
		}
		excessTotal := totalCharged - maxAllowedMinor

		// Forgive periodic service fee first, then excess interest above 6.00%
		exFee := chargedFeeInWindow
		if exFee > excessTotal {
			exFee = excessTotal
		}
		exInt := excessTotal - exFee

		if p.Paid {
			paidExcessFeeMinor += exFee
			paidExcessIntMinor += exInt
		} else {
			unpaidExcessFeeMinor += exFee
			unpaidExcessIntMinor += exInt
		}
	}

	totalExcessInt := paidExcessIntMinor + unpaidExcessIntMinor
	totalExcessFee := paidExcessFeeMinor + unpaidExcessFeeMinor
	totalForgiven := totalExcessInt + totalExcessFee

	var credUnpaidFees, credAccruedInt, credPrincipal, credRefund int64
	var forgivenessTxID string

	// 3. Post balanced double-entry SCRA forgiveness journal entry (never deferring excess interest!)
	if totalForgiven > 0 {
		forgiveDebitAcc := strings.TrimSpace(req.InterestForgivenessAccountID)
		if forgiveDebitAcc == "" {
			forgiveDebitAcc = strings.TrimSpace(loan.LedgerAccounts.InterestIncomeAccountID)
		}
		if forgiveDebitAcc == "" {
			return nil, fmt.Errorf("%w: interest_forgiveness_account_id or LoanLedgerAccounts.InterestIncomeAccountID is required", ErrAccountNotFound)
		}

		forgivenessTxID = strings.TrimSpace(req.ForgivenessTxID)
		if forgivenessTxID == "" {
			forgivenessTxID = fmt.Sprintf("scra-forgive-%s-%s", loan.LoanID, asOf.Format("20060102"))
		}

		postings := []Posting{
			{
				AccountID:   forgiveDebitAcc,
				Type:        EntryDebit,
				AmountCents: totalForgiven,
				Currency:    cur,
				Memo:        "SCRA 50 U.S.C. 3937 retroactive interest/fee forgiveness " + loan.LoanID,
			},
		}

		// Credit unpaid fees receivable (if any)
		if unpaidExcessFeeMinor > 0 {
			credUnpaidFees = unpaidExcessFeeMinor
			if credUnpaidFees > loan.UnpaidFeesMinor {
				credUnpaidFees = loan.UnpaidFeesMinor
			}
			if credUnpaidFees > 0 {
				feeAcc := strings.TrimSpace(loan.LedgerAccounts.FeeReceivableAccountID)
				if feeAcc == "" {
					feeAcc = strings.TrimSpace(loan.LedgerAccounts.FeeIncomeAccountID)
				}
				postings = append(postings, Posting{
					AccountID:   feeAcc,
					Type:        EntryCredit,
					AmountCents: credUnpaidFees,
					Currency:    cur,
					Memo:        "SCRA unpaid fee forgiveness " + loan.LoanID,
				})
				loan.UnpaidFeesMinor -= credUnpaidFees
			}
		}

		// Credit unpaid accrued interest receivable (if any)
		if unpaidExcessIntMinor > 0 {
			credAccruedInt = unpaidExcessIntMinor
			if credAccruedInt > loan.AccruedUnpaidInterestMinor {
				credAccruedInt = loan.AccruedUnpaidInterestMinor
			}
			if credAccruedInt > 0 {
				postings = append(postings, Posting{
					AccountID:   loan.LedgerAccounts.AccruedInterestAccountID,
					Type:        EntryCredit,
					AmountCents: credAccruedInt,
					Currency:    cur,
					Memo:        "SCRA unpaid accrued interest forgiveness " + loan.LoanID,
				})
				loan.AccruedUnpaidInterestMinor -= credAccruedInt
			}
		}

		remCredit := totalForgiven - credUnpaidFees - credAccruedInt
		refundAcc := strings.TrimSpace(req.BorrowerRefundPayableAccountID)
		if refundAcc == "" {
			refundAcc = strings.TrimSpace(loan.LedgerAccounts.EscrowOverpaymentAccountID)
		}

		if remCredit > 0 {
			if req.RefundExcessToBorrower {
				if refundAcc == "" {
					return nil, fmt.Errorf("%w: borrower_refund_payable_account_id required when refund_excess_to_borrower=true", ErrAccountNotFound)
				}
				credRefund = remCredit
				postings = append(postings, Posting{
					AccountID:   refundAcc,
					Type:        EntryCredit,
					AmountCents: credRefund,
					Currency:    cur,
					Memo:        "SCRA excess interest borrower refund payable " + loan.LoanID,
				})
			} else {
				credPrincipal = remCredit
				if credPrincipal > loan.RemainingPrincipalMinor {
					credPrincipal = loan.RemainingPrincipalMinor
				}
				credRefund = remCredit - credPrincipal
				if credPrincipal > 0 {
					postings = append(postings, Posting{
						AccountID:   loan.LedgerAccounts.LoanPrincipalAccountID,
						Type:        EntryCredit,
						AmountCents: credPrincipal,
						Currency:    cur,
						Memo:        "SCRA excess interest principal reduction " + loan.LoanID,
					})
					loan.RemainingPrincipalMinor -= credPrincipal
				}
				if credRefund > 0 {
					if refundAcc == "" {
						return nil, fmt.Errorf("%w: borrower_refund_payable_account_id required for overflow above principal", ErrAccountNotFound)
					}
					postings = append(postings, Posting{
						AccountID:   refundAcc,
						Type:        EntryCredit,
						AmountCents: credRefund,
						Currency:    cur,
						Memo:        "SCRA excess interest overflow refund payable " + loan.LoanID,
					})
				}
			}
		}

		if _, err := gl.CommitTransaction(Transaction{
			TxID:           forgivenessTxID,
			IdempotencyKey: forgivenessTxID,
			Description:    "SCRA 50 U.S.C. 3937 excess interest forgiveness " + loan.LoanID,
			Postings:       postings,
			Timestamp:      asOf,
		}); err != nil {
			return nil, err
		}
	}

	// 4. Cap active rate at min(currentRateBps, 600) and re-amortize remaining installments
	priorRateBps := loan.CurrentRateBps
	priorPaymentMinor := loan.CurrentScheduledPaymentMinor
	if priorPaymentMinor == 0 && loan.Schedule != nil {
		priorPaymentMinor = loan.Schedule.ContractualPaymentMinor + loan.ActiveServiceFeeMinor
	}

	cappedRateBps := priorRateBps
	if cappedRateBps > SCRAMaxAnnualRateBps {
		cappedRateBps = SCRAMaxAnnualRateBps
	}
	currentlyProtected := openEnded || asOf.Before(protectionEnd)
	activeRateNow := cappedRateBps
	if !currentlyProtected {
		activeRateNow = loan.ContractualRateBps
	}

	// During SCRA protection, periodic service fees are waived whenever cappedRateBps == 600 so effective rate <= 6.00%
	scraServiceFeeMinor := int64(0)
	if currentlyProtected {
		loan.ActiveServiceFeeMinor = scraServiceFeeMinor
	} else {
		loan.ActiveServiceFeeMinor = loan.ContractualServiceFeeMinor
	}

	totalTerm := loan.Spec.TermPeriods
	if loan.Schedule != nil && len(loan.Schedule.Installments) > totalTerm {
		totalTerm = len(loan.Schedule.Installments)
	}
	paidCount := loan.PaidThroughPeriod
	remPeriods := totalTerm - paidCount

	var recastSched *AmortizationSchedule
	var newPaymentMinor int64

	if remPeriods > 0 && loan.RemainingPrincipalMinor > 0 {
		lastAnchorDate := origDate
		anchorDay := origDate.Day()
		if loan.Schedule != nil && len(loan.Schedule.Installments) > 0 {
			anchorDay = loan.Schedule.Installments[0].DueDate.Day()
			if paidCount > 0 && paidCount <= len(loan.Schedule.Installments) {
				lastAnchorDate = loan.Schedule.Installments[paidCount-1].DueDate
			}
		}

		var err error
		recastSched, newPaymentMinor, err = buildSCRAReamortizedSchedule(
			loan.LoanID,
			cur,
			loan.RemainingPrincipalMinor,
			cappedRateBps,
			loan.ContractualRateBps,
			dutyStart,
			protectionEnd,
			openEnded,
			currentlyProtected,
			lastAnchorDate,
			anchorDay,
			paidCount,
			remPeriods,
			ppy,
			dc,
			mode,
		)
		if err != nil {
			return nil, err
		}

		// Merge preserved paid installments + newly re-amortized remaining installments onto loan.Schedule
		var merged []AmortizationInstallment
		var sumInt, sumSchedPrin, sumExtraPrin, sumPay int64
		if loan.Schedule != nil && paidCount > 0 {
			for i := 0; i < paidCount && i < len(loan.Schedule.Installments); i++ {
				inst := loan.Schedule.Installments[i]
				merged = append(merged, inst)
				sumInt += inst.InterestMinor
				sumSchedPrin += inst.ScheduledPrincipalMinor
				sumExtraPrin += inst.ExtraPrincipalMinor
				sumPay += inst.TotalPaymentMinor
			}
		}
		merged = append(merged, recastSched.Installments...)
		sumInt += recastSched.TotalInterestMinor
		sumSchedPrin += recastSched.TotalScheduledPrinMinor
		sumExtraPrin += recastSched.TotalExtraPrinMinor
		sumPay += recastSched.TotalPaymentsMinor

		loan.Schedule = &AmortizationSchedule{
			LoanID:                    loan.LoanID,
			Currency:                  cur,
			OriginalPrincipalMinor:    loan.Spec.PrincipalMinor,
			ContractualPaymentMinor:   newPaymentMinor,
			Installments:              merged,
			TotalInterestMinor:        sumInt,
			TotalScheduledPrinMinor:   sumSchedPrin,
			TotalExtraPrinMinor:       sumExtraPrin,
			TotalPrincipalPaidMinor:   sumSchedPrin + sumExtraPrin,
			TotalPaymentsMinor:        sumPay,
			FinalPennyAdjustmentMinor: recastSched.FinalPennyAdjustmentMinor,
			PrincipalExactConserved:   recastSched.PrincipalExactConserved,
		}
		// Keep recastSched pointing to the remaining-installment schedule for SCRAProtectionResult
		_ = recastSched
	}

	loan.IsMortgage = isMortgage
	loan.CurrentRateBps = activeRateNow
	loan.CurrentScheduledPaymentMinor = newPaymentMinor + loan.ActiveServiceFeeMinor
	loan.SCRAActive = currentlyProtected
	loan.SCRACappedRateBps = cappedRateBps
	loan.SCRAProtectionStartDate = dutyStart
	loan.SCRAProtectionEndDate = protectionEnd
	loan.TotalSCRAForgivenMinor += totalForgiven

	var resSched *AmortizationSchedule
	if loan.Schedule != nil {
		cp := *loan.Schedule
		cp.Installments = append([]AmortizationInstallment(nil), loan.Schedule.Installments...)
		resSched = &cp
	}

	return &SCRAProtectionResult{
		LoanID:                         loan.LoanID,
		IsMortgage:                     isMortgage,
		ProtectionStartDate:            dutyStart,
		ProtectionEndDate:              protectionEnd,
		OpenEndedActiveDuty:            openEnded,
		CurrentlyProtectedAsOf:         currentlyProtected,
		PriorRateBps:                   priorRateBps,
		ActiveRateBps:                  activeRateNow,
		CappedRateBps:                  cappedRateBps,
		RetroactiveExcessInterestMinor: totalExcessInt,
		RetroactiveExcessFeeMinor:      totalExcessFee,
		TotalForgivenMinor:             totalForgiven,
		DeferredInterestMinor:          0,
		CreditedToPrincipalMinor:       credPrincipal,
		CreditedToAccruedIntMinor:      credAccruedInt,
		CreditedToUnpaidFeesMinor:      credUnpaidFees,
		CreditedToBorrowerRefundMinor:  credRefund,
		ForgivenessTxID:                forgivenessTxID,
		PriorPeriodicPaymentMinor:      priorPaymentMinor,
		NewPeriodicPaymentMinor:        loan.CurrentScheduledPaymentMinor,
		RemainingPrincipalAfterMinor:   loan.RemainingPrincipalMinor,
		ReamortizedSchedule:            resSched,
	}, nil
}

func buildSCRAReamortizedSchedule(
	loanID string,
	currency string,
	startPrincipalMinor int64,
	cappedRateBps int64,
	postProtectionRateBps int64,
	protectionStart time.Time,
	protectionEnd time.Time,
	openEnded bool,
	currentlyProtected bool,
	lastDate time.Time,
	anchorDay int,
	paidCount int,
	remPeriods int,
	ppy int,
	dc DayCountConvention,
	mode RoundingMode,
) (*AmortizationSchedule, int64, error) {
	initialAppliedRate := cappedRateBps
	if !currentlyProtected {
		initialAppliedRate = postProtectionRateBps
	}
	curPayment, err := computeLevelPaymentMinor(startPrincipalMinor, initialAppliedRate, ppy, remPeriods, mode)
	if err != nil {
		return nil, 0, err
	}
	activePeriodicPayment := curPayment

	bal := startPrincipalMinor
	prevDate := normalizeDateUTC(lastDate)
	installments := make([]AmortizationInstallment, 0, remPeriods)
	var sumInt, sumPrin, sumPay, finalPenny int64
	recastAfterExpiry := false

	for step := 1; step <= remPeriods && bal > 0; step++ {
		dueDate := advancePeriodDate(lastDate, anchorDay, ppy, step)
		periodNum := paidCount + step

		// Determine interest accrual across [prevDate, dueDate], accounting for SCRA window boundaries
		var intMinor int64
		var actDays int
		var appliedRate int64

		inWindowFull := openEnded || (!prevDate.Before(protectionStart) && !dueDate.After(protectionEnd))
		outWindowFull := !openEnded && (!prevDate.Before(protectionEnd) || !dueDate.After(protectionStart))

		if inWindowFull {
			appliedRate = cappedRateBps
			intMinor, actDays, err = computeAccruedInterestMinor(bal, cappedRateBps, prevDate, dueDate, dc, mode)
			if err != nil {
				return nil, 0, err
			}
		} else if outWindowFull {
			if !recastAfterExpiry && currentlyProtected && !prevDate.Before(protectionEnd) {
				remLeft := remPeriods - step + 1
				curPayment, err = computeLevelPaymentMinor(bal, postProtectionRateBps, ppy, remLeft, mode)
				if err != nil {
					return nil, 0, err
				}
				recastAfterExpiry = true
			}
			appliedRate = postProtectionRateBps
			intMinor, actDays, err = computeAccruedInterestMinor(bal, postProtectionRateBps, prevDate, dueDate, dc, mode)
			if err != nil {
				return nil, 0, err
			}
		} else {
			// Split period straddling protectionStart or protectionEnd
			actDays = calendarDaysBetween(prevDate, dueDate)
			seg1End := protectionEnd
			if prevDate.Before(protectionStart) {
				seg1End = protectionStart
			}
			var i1, i2 int64
			if prevDate.Before(protectionStart) {
				i1, _, err = computeAccruedInterestMinor(bal, postProtectionRateBps, prevDate, seg1End, dc, mode)
				if err != nil {
					return nil, 0, err
				}
				i2, _, err = computeAccruedInterestMinor(bal, cappedRateBps, seg1End, dueDate, dc, mode)
				if err != nil {
					return nil, 0, err
				}
				appliedRate = cappedRateBps
			} else {
				i1, _, err = computeAccruedInterestMinor(bal, cappedRateBps, prevDate, protectionEnd, dc, mode)
				if err != nil {
					return nil, 0, err
				}
				i2, _, err = computeAccruedInterestMinor(bal, postProtectionRateBps, protectionEnd, dueDate, dc, mode)
				if err != nil {
					return nil, 0, err
				}
				appliedRate = cappedRateBps
			}
			intMinor = i1 + i2
		}

		var schedPrin, pennyAdj int64
		if step == remPeriods {
			schedPrin = bal
			pennyAdj = bal - (curPayment - intMinor)
			finalPenny = pennyAdj
		} else {
			pay := curPayment
			if intMinor > pay {
				pay = intMinor
			}
			schedPrin = pay - intMinor
			if schedPrin > bal {
				schedPrin = bal
			}
		}

		endBal := bal - schedPrin
		totPay := intMinor + schedPrin
		installments = append(installments, AmortizationInstallment{
			PeriodNumber:              periodNum,
			AccrualStartDate:          prevDate,
			DueDate:                   dueDate,
			AccrualDays:               actDays,
			AppliedRateBps:            appliedRate,
			BeginningBalanceMinor:     bal,
			InterestMinor:             intMinor,
			ScheduledPrincipalMinor:   schedPrin,
			TotalPaymentMinor:         totPay,
			EndingBalanceMinor:        endBal,
			FinalPennyAdjustmentMinor: pennyAdj,
		})

		sumInt += intMinor
		sumPrin += schedPrin
		sumPay += totPay
		bal = endBal
		prevDate = dueDate
	}

	return &AmortizationSchedule{
		LoanID:                    loanID,
		Currency:                  currency,
		OriginalPrincipalMinor:    startPrincipalMinor,
		ContractualPaymentMinor:   activePeriodicPayment,
		Installments:              installments,
		TotalInterestMinor:        sumInt,
		TotalScheduledPrinMinor:   sumPrin,
		TotalPrincipalPaidMinor:   sumPrin,
		TotalPaymentsMinor:        sumPay,
		FinalPennyAdjustmentMinor: finalPenny,
		PrincipalExactConserved:   sumPrin == startPrincipalMinor && bal == 0,
	}, activePeriodicPayment, nil
}

// ============================================================================
// 3. Jurisdiction Usury, Reg Z APR & Pyramidal Late-Fee Guardrails
// ============================================================================

// RegulatoryViolationCode classifies a specific statutory or policy lending violation.
type RegulatoryViolationCode string

const (
	ViolationNominalRateUsury      RegulatoryViolationCode = "NOMINAL_RATE_EXCEEDS_CAP"
	ViolationEffectiveAPRUsury     RegulatoryViolationCode = "EFFECTIVE_REG_Z_APR_EXCEEDS_CAP"
	ViolationOriginationPointsCap  RegulatoryViolationCode = "ORIGINATION_POINTS_EXCEED_BPS_CAP"
	ViolationOriginationFeeFlatCap RegulatoryViolationCode = "ORIGINATION_FEE_EXCEEDS_FLAT_CAP"
	ViolationLateFeeBpsCap         RegulatoryViolationCode = "LATE_FEE_EXCEEDS_INSTALLMENT_BPS_CAP"
	ViolationLateFeeFlatCap        RegulatoryViolationCode = "LATE_FEE_EXCEEDS_FLAT_CAP"
	ViolationGracePeriodTooShort   RegulatoryViolationCode = "GRACE_PERIOD_BELOW_MINIMUM_DAYS"
	ViolationPyramidalLateFee      RegulatoryViolationCode = "PYRAMIDAL_LATE_FEE_PROHIBITED"
)

// RegulatoryCapPolicy defines configurable jurisdiction-specific usury, points/fees, and late-fee guardrails.
type RegulatoryCapPolicy struct {
	JurisdictionCode          string       `json:"jurisdiction_code"`
	Description               string       `json:"description,omitempty"`
	Currency                  string       `json:"currency,omitempty"`
	MaxNominalRateBps         int64        `json:"max_nominal_rate_bps,omitempty"`
	MaxEffectiveRegZAPRBps    int64        `json:"max_effective_reg_z_apr_bps,omitempty"`
	MaxOriginationPointsBps   int64        `json:"max_origination_points_bps,omitempty"`
	MaxOriginationFeeFlatMinor int64       `json:"max_origination_fee_flat_minor,omitempty"`
	MaxLateFeeInstallmentBps  int64        `json:"max_late_fee_installment_bps,omitempty"`
	MaxLateFeeFlatMinor       int64        `json:"max_late_fee_flat_minor,omitempty"`
	MinGracePeriodDays        int          `json:"min_grace_period_days,omitempty"`
	ForbidPyramidalLateFees   bool         `json:"forbid_pyramidal_late_fees"`
	Rounding                  RoundingMode `json:"rounding,omitempty"`
}

// LateFeeAssessmentCheck evaluates a concrete runtime late-fee assessment event for grace-period and pyramiding compliance.
type LateFeeAssessmentCheck struct {
	InstallmentDueDate          time.Time `json:"installment_due_date"`
	AssessmentDate              time.Time `json:"assessment_date"`
	ScheduledInstallmentMinor   int64     `json:"scheduled_installment_minor"`
	TimelyPaymentReceivedMinor  int64     `json:"timely_payment_received_minor"`
	UnpaidPriorLateFeesMinor    int64     `json:"unpaid_prior_late_fees_minor"`
	PriorLateFeeCountSamePeriod int       `json:"prior_late_fee_count_same_period"`
	ProposedLateFeeMinor        int64     `json:"proposed_late_fee_minor"`
}

// LoanRegulatoryRequest supplies loan origination terms and/or a proposed late-fee assessment to ValidateLoanRegulatoryCaps.
type LoanRegulatoryRequest struct {
	Spec                            FixedLoanSpec           `json:"spec"`
	OriginationPointsFeesMinor      int64                   `json:"origination_points_fees_minor,omitempty"`
	PeriodicServiceFeeMinor         int64                   `json:"periodic_service_fee_minor,omitempty"`
	LateFeeInstallmentBps           int64                   `json:"late_fee_installment_bps,omitempty"`
	LateFeeFlatMinor                int64                   `json:"late_fee_flat_minor,omitempty"`
	GracePeriodDays                 int                     `json:"grace_period_days"`
	AllowLateFeeOnUnpaidLateFee     bool                    `json:"allow_late_fee_on_unpaid_late_fee,omitempty"`
	IncludePriorFeesInLateFeeBase   bool                    `json:"include_prior_fees_in_late_fee_base,omitempty"`
	AssessmentEvent                 *LateFeeAssessmentCheck `json:"assessment_event,omitempty"`
}

// RegulatoryViolation describes a single structured compliance failure against a RegulatoryCapPolicy.
type RegulatoryViolation struct {
	Code         RegulatoryViolationCode `json:"code"`
	Jurisdiction string                  `json:"jurisdiction"`
	LimitValue   int64                   `json:"limit_value"`
	ActualValue  int64                   `json:"actual_value"`
	Message      string                  `json:"message"`
}

// RegulatoryComplianceReport summarizes effective Reg Z APR, points/fees, late-fee limits, and any policy violations.
type RegulatoryComplianceReport struct {
	Jurisdiction               string                `json:"jurisdiction"`
	Compliant                  bool                  `json:"compliant"`
	ScheduledInstallmentMinor  int64                 `json:"scheduled_installment_minor"`
	EffectiveAPRHundredthsBps  int64                 `json:"effective_apr_hundredths_bps"`
	EffectiveAPRBps            int64                 `json:"effective_apr_bps"`
	ExactAPRDecimal            string                `json:"exact_apr_decimal"`
	OriginationFeeMinor        int64                 `json:"origination_fee_minor"`
	OriginationFeeBps          int64                 `json:"origination_fee_bps"`
	MaxPermittedLateFeeMinor   int64                 `json:"max_permitted_late_fee_minor"`
	Violations                 []RegulatoryViolation `json:"violations,omitempty"`
}

// Err returns nil when Compliant is true, or an error wrapping ErrRegulatoryViolation listing all violation codes.
func (r *RegulatoryComplianceReport) Err() error {
	if r == nil || r.Compliant {
		return nil
	}
	codes := make([]string, len(r.Violations))
	for i, v := range r.Violations {
		codes[i] = string(v.Code)
	}
	return fmt.Errorf("%w (%s): %s", ErrRegulatoryViolation, r.Jurisdiction, strings.Join(codes, ", "))
}

// ValidateLoanRegulatoryCaps evaluates effective Reg Z Actuarial APR (inclusive of prepaid origination points/fees
// and periodic service charges), origination fee bps/flat caps, minimum grace-period days, late-fee caps, and
// FTC/CFPB anti-pyramiding late-fee rules against policy.
func ValidateLoanRegulatoryCaps(policy RegulatoryCapPolicy, req LoanRegulatoryRequest) (*RegulatoryComplianceReport, error) {
	spec := req.Spec
	if spec.Currency == "" && policy.Currency != "" {
		spec.Currency = policy.Currency
	}
	if spec.Currency == "" {
		spec.Currency = "USD"
	}
	if _, err := CurrencyScale(spec.Currency); err != nil {
		return nil, err
	}
	if req.OriginationPointsFeesMinor < 0 || req.PeriodicServiceFeeMinor < 0 ||
		req.LateFeeInstallmentBps < 0 || req.LateFeeFlatMinor < 0 {
		return nil, ErrInvalidLoanSpec
	}

	origFee := spec.PrepaidFinanceChargesMinor
	if req.OriginationPointsFeesMinor > origFee {
		origFee = req.OriginationPointsFeesMinor
		spec.PrepaidFinanceChargesMinor = origFee
	}

	sched, err := GenerateAmortizationSchedule(spec)
	if err != nil {
		return nil, err
	}

	// Include mandatory periodic service fees in Reg Z finance charge cashflows when computing effective APR
	aprSched := sched
	if req.PeriodicServiceFeeMinor > 0 {
		cp := *sched
		cp.Installments = make([]AmortizationInstallment, len(sched.Installments))
		copy(cp.Installments, sched.Installments)
		for i := range cp.Installments {
			cp.Installments[i].TotalPaymentMinor += req.PeriodicServiceFeeMinor
			cp.TotalPaymentsMinor += req.PeriodicServiceFeeMinor
		}
		aprSched = &cp
	}

	aprRes, err := ComputeActuarialAPR(spec, aprSched, spec.AnnualRateBps)
	if err != nil {
		return nil, err
	}

	mode := normalizeRoundingMode(policy.Rounding)
	// Origination points in bps (rounded UP so e.g. 3.01% cannot slip under a 3.00% cap)
	origFeeBps := RoundBigQuoRem(
		new(big.Int).Mul(big.NewInt(origFee), big.NewInt(10000)),
		big.NewInt(spec.PrincipalMinor),
		RoundUp,
	).Int64()

	instAmt := sched.ContractualPaymentMinor
	if req.AssessmentEvent != nil && req.AssessmentEvent.ScheduledInstallmentMinor > 0 {
		instAmt = req.AssessmentEvent.ScheduledInstallmentMinor
	}

	// Compute max permitted late fee in minor units under policy
	var maxLateFeeMinor int64 = -1
	if policy.MaxLateFeeInstallmentBps > 0 {
		bpsCapMinor := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(instAmt), big.NewInt(policy.MaxLateFeeInstallmentBps)),
			big.NewInt(10000),
			mode,
		).Int64()
		maxLateFeeMinor = bpsCapMinor
	}
	if policy.MaxLateFeeFlatMinor > 0 {
		if maxLateFeeMinor < 0 || policy.MaxLateFeeFlatMinor < maxLateFeeMinor {
			maxLateFeeMinor = policy.MaxLateFeeFlatMinor
		}
	}
	if maxLateFeeMinor < 0 {
		maxLateFeeMinor = 0
	}

	jur := strings.TrimSpace(policy.JurisdictionCode)
	if jur == "" {
		jur = "DEFAULT"
	}
	var violations []RegulatoryViolation

	// 1. Nominal rate cap check
	if policy.MaxNominalRateBps > 0 && spec.AnnualRateBps > policy.MaxNominalRateBps {
		violations = append(violations, RegulatoryViolation{
			Code:         ViolationNominalRateUsury,
			Jurisdiction: jur,
			LimitValue:   policy.MaxNominalRateBps,
			ActualValue:  spec.AnnualRateBps,
			Message:      fmt.Sprintf("nominal rate %d bps exceeds cap %d bps", spec.AnnualRateBps, policy.MaxNominalRateBps),
		})
	}

	// 2. Effective Reg Z Actuarial APR cap check (evaluated at 0.01 bps precision!)
	if policy.MaxEffectiveRegZAPRBps > 0 {
		limitHundredths := policy.MaxEffectiveRegZAPRBps * 100
		if aprRes.ActuarialAPRHundredthsBps > limitHundredths {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationEffectiveAPRUsury,
				Jurisdiction: jur,
				LimitValue:   policy.MaxEffectiveRegZAPRBps,
				ActualValue:  aprRes.ActuarialAPRBps,
				Message: fmt.Sprintf("effective Reg Z APR %s (%d hundredths-bps) exceeds usury cap %d bps (%d hundredths-bps)",
					aprRes.ExactAPRDecimal, aprRes.ActuarialAPRHundredthsBps, policy.MaxEffectiveRegZAPRBps, limitHundredths),
			})
		}
	}

	// 3. Origination points / fees caps
	if policy.MaxOriginationPointsBps > 0 {
		// Exact cross-multiplication: origFee * 10000 > PrincipalMinor * MaxOriginationPointsBps
		lhs := new(big.Int).Mul(big.NewInt(origFee), big.NewInt(10000))
		rhs := new(big.Int).Mul(big.NewInt(spec.PrincipalMinor), big.NewInt(policy.MaxOriginationPointsBps))
		if lhs.Cmp(rhs) > 0 {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationOriginationPointsCap,
				Jurisdiction: jur,
				LimitValue:   policy.MaxOriginationPointsBps,
				ActualValue:  origFeeBps,
				Message:      fmt.Sprintf("origination fee %d minor (%d bps) exceeds %d bps cap", origFee, origFeeBps, policy.MaxOriginationPointsBps),
			})
		}
	}
	if policy.MaxOriginationFeeFlatMinor > 0 && origFee > policy.MaxOriginationFeeFlatMinor {
		violations = append(violations, RegulatoryViolation{
			Code:         ViolationOriginationFeeFlatCap,
			Jurisdiction: jur,
			LimitValue:   policy.MaxOriginationFeeFlatMinor,
			ActualValue:  origFee,
			Message:      fmt.Sprintf("origination fee %d minor exceeds flat cap %d minor", origFee, policy.MaxOriginationFeeFlatMinor),
		})
	}

	// 4. Late-fee bps cap & flat minor-unit cap checks (contractual & runtime event)
	if policy.MaxLateFeeInstallmentBps > 0 {
		bpsLimitMinor := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(instAmt), big.NewInt(policy.MaxLateFeeInstallmentBps)),
			big.NewInt(10000),
			mode,
		).Int64()
		if req.LateFeeInstallmentBps > policy.MaxLateFeeInstallmentBps {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationLateFeeBpsCap,
				Jurisdiction: jur,
				LimitValue:   policy.MaxLateFeeInstallmentBps,
				ActualValue:  req.LateFeeInstallmentBps,
				Message:      fmt.Sprintf("late fee %d bps exceeds max %d bps of installment", req.LateFeeInstallmentBps, policy.MaxLateFeeInstallmentBps),
			})
		} else if req.LateFeeFlatMinor > bpsLimitMinor {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationLateFeeBpsCap,
				Jurisdiction: jur,
				LimitValue:   bpsLimitMinor,
				ActualValue:  req.LateFeeFlatMinor,
				Message:      fmt.Sprintf("flat late fee %d minor exceeds %d bps of installment (%d minor)", req.LateFeeFlatMinor, policy.MaxLateFeeInstallmentBps, bpsLimitMinor),
			})
		}
		if req.AssessmentEvent != nil && req.AssessmentEvent.ProposedLateFeeMinor > bpsLimitMinor {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationLateFeeBpsCap,
				Jurisdiction: jur,
				LimitValue:   bpsLimitMinor,
				ActualValue:  req.AssessmentEvent.ProposedLateFeeMinor,
				Message:      fmt.Sprintf("proposed late fee %d minor exceeds %d bps of installment (%d minor)", req.AssessmentEvent.ProposedLateFeeMinor, policy.MaxLateFeeInstallmentBps, bpsLimitMinor),
			})
		}
	}

	if policy.MaxLateFeeFlatMinor > 0 {
		contractLateMinor := req.LateFeeFlatMinor
		if req.LateFeeInstallmentBps > 0 && contractLateMinor == 0 {
			contractLateMinor = RoundBigQuoRem(
				new(big.Int).Mul(big.NewInt(instAmt), big.NewInt(req.LateFeeInstallmentBps)),
				big.NewInt(10000),
				mode,
			).Int64()
		}
		if contractLateMinor > policy.MaxLateFeeFlatMinor {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationLateFeeFlatCap,
				Jurisdiction: jur,
				LimitValue:   policy.MaxLateFeeFlatMinor,
				ActualValue:  contractLateMinor,
				Message:      fmt.Sprintf("contractual late fee %d minor exceeds flat cap %d minor", contractLateMinor, policy.MaxLateFeeFlatMinor),
			})
		}
		if req.AssessmentEvent != nil && req.AssessmentEvent.ProposedLateFeeMinor > policy.MaxLateFeeFlatMinor {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationLateFeeFlatCap,
				Jurisdiction: jur,
				LimitValue:   policy.MaxLateFeeFlatMinor,
				ActualValue:  req.AssessmentEvent.ProposedLateFeeMinor,
				Message:      fmt.Sprintf("proposed late fee %d minor exceeds flat cap %d minor", req.AssessmentEvent.ProposedLateFeeMinor, policy.MaxLateFeeFlatMinor),
			})
		}
	}

	// 5. Minimum grace-period days check (contractual & runtime assessment date)
	if policy.MinGracePeriodDays > 0 {
		if req.AssessmentEvent == nil && req.GracePeriodDays < policy.MinGracePeriodDays {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationGracePeriodTooShort,
				Jurisdiction: jur,
				LimitValue:   int64(policy.MinGracePeriodDays),
				ActualValue:  int64(req.GracePeriodDays),
				Message:      fmt.Sprintf("contractual grace period %d days is shorter than statutory minimum %d days", req.GracePeriodDays, policy.MinGracePeriodDays),
			})
		}
		if req.AssessmentEvent != nil && !req.AssessmentEvent.InstallmentDueDate.IsZero() && !req.AssessmentEvent.AssessmentDate.IsZero() {
			elapsed := calendarDaysBetween(req.AssessmentEvent.InstallmentDueDate, req.AssessmentEvent.AssessmentDate)
			if elapsed < policy.MinGracePeriodDays {
				violations = append(violations, RegulatoryViolation{
					Code:         ViolationGracePeriodTooShort,
					Jurisdiction: jur,
					LimitValue:   int64(policy.MinGracePeriodDays),
					ActualValue:  int64(elapsed),
					Message:      fmt.Sprintf("late fee assessed %d days after due date before %d-day grace period expired", elapsed, policy.MinGracePeriodDays),
				})
			}
		}
	}

	// 6. Anti-pyramiding late-fee rule (FTC 16 CFR § 444.4 / CFPB)
	if policy.ForbidPyramidalLateFees {
		pyramidingDetected := false
		reason := ""
		if req.AllowLateFeeOnUnpaidLateFee || req.IncludePriorFeesInLateFeeBase {
			pyramidingDetected = true
			reason = "contractual fee terms permit assessing late fees on unpaid prior late fees"
		}
		if ev := req.AssessmentEvent; ev != nil && ev.ProposedLateFeeMinor > 0 {
			if ev.PriorLateFeeCountSamePeriod > 0 {
				pyramidingDetected = true
				reason = "multiple late fees assessed on the same installment period"
			} else if ev.ScheduledInstallmentMinor > 0 &&
				ev.TimelyPaymentReceivedMinor >= ev.ScheduledInstallmentMinor &&
				ev.UnpaidPriorLateFeesMinor > 0 {
				pyramidingDetected = true
				reason = "pyramidal late fee triggered solely by unpaid prior late fee despite full timely current installment"
			}
		}
		if pyramidingDetected {
			violations = append(violations, RegulatoryViolation{
				Code:         ViolationPyramidalLateFee,
				Jurisdiction: jur,
				LimitValue:   0,
				ActualValue:  1,
				Message:      reason,
			})
		}
	}

	return &RegulatoryComplianceReport{
		Jurisdiction:              jur,
		Compliant:                 len(violations) == 0,
		ScheduledInstallmentMinor: instAmt,
		EffectiveAPRHundredthsBps: aprRes.ActuarialAPRHundredthsBps,
		EffectiveAPRBps:           aprRes.ActuarialAPRBps,
		ExactAPRDecimal:           aprRes.ExactAPRDecimal,
		OriginationFeeMinor:       origFee,
		OriginationFeeBps:         origFeeBps,
		MaxPermittedLateFeeMinor:  maxLateFeeMinor,
		Violations:                violations,
	}, nil
}
