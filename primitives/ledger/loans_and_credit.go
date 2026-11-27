package ledger

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
)

var (
	// ErrInvalidLoanSpec indicates invalid principal, term, rate, date, or day-count inputs.
	ErrInvalidLoanSpec = errors.New("ledger: invalid loan or credit specification")
	// ErrAPRNonConvergence indicates the actuarial APR solver could not bracket or converge.
	ErrAPRNonConvergence = errors.New("ledger: actuarial APR solver failed to converge")
)

// ============================================================================
// Product A — Fixed-Rate Amortizing Installment Loans, Payoff & Reg Z APR
// ============================================================================

// LoanProductProfile identifies standard consumer/commercial installment loan profiles.
type LoanProductProfile string

const (
	LoanProfileMortgage LoanProductProfile = "MORTGAGE"
	LoanProfileVehicle  LoanProductProfile = "VEHICLE"
	LoanProfilePersonal LoanProductProfile = "PERSONAL"
)

// DayCountConvention specifies an exact rational interest accrual day-count basis.
type DayCountConvention string

const (
	DayCount30_360US         DayCountConvention = "30/360_US"
	DayCount30E_360          DayCountConvention = "30E/360"
	DayCountActual365        DayCountConvention = "ACT/365"
	DayCountActual360        DayCountConvention = "ACT/360"
	DayCountActualActualISDA DayCountConvention = "ACT/ACT_ISDA"
)

func normalizeDateUTC(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func isLeapYear(year int) bool {
	return (year%4 == 0 && year%100 != 0) || (year%400 == 0)
}

func daysInMonth(year int, month time.Month) int {
	switch month {
	case time.January, time.March, time.May, time.July, time.August, time.October, time.December:
		return 31
	case time.April, time.June, time.September, time.November:
		return 30
	case time.February:
		if isLeapYear(year) {
			return 29
		}
		return 28
	default:
		return 30
	}
}

// AddMonthsClamped adds months to baseDate while clamping the day-of-month to anchorDay
// (or the last valid calendar day of the target month, e.g. Feb 29 -> Feb 28 in non-leap years).
func AddMonthsClamped(baseDate time.Time, anchorDay int, months int) time.Time {
	d := normalizeDateUTC(baseDate)
	if anchorDay <= 0 {
		anchorDay = d.Day()
	}
	totalMonths := d.Year()*12 + (int(d.Month()) - 1) + months
	targetYear := totalMonths / 12
	targetMonthIdx := totalMonths % 12
	if targetMonthIdx < 0 {
		targetMonthIdx += 12
		targetYear--
	}
	targetMonth := time.Month(targetMonthIdx + 1)
	maxDay := daysInMonth(targetYear, targetMonth)
	day := anchorDay
	if day > maxDay {
		day = maxDay
	}
	return time.Date(targetYear, targetMonth, day, 0, 0, 0, 0, time.UTC)
}

func calendarDaysBetween(start, end time.Time) int {
	s := normalizeDateUTC(start)
	e := normalizeDateUTC(end)
	return int(e.Sub(s) / (24 * time.Hour))
}

// YearFractionRat computes the exact rational year fraction and calendar day count over [start, end)
// under the specified DayCountConvention using pure math/big.Rat arithmetic.
func YearFractionRat(start, end time.Time, dc DayCountConvention) (*big.Rat, int, error) {
	s := normalizeDateUTC(start)
	e := normalizeDateUTC(end)
	if e.Before(s) {
		return nil, 0, fmt.Errorf("%w: end date %s precedes start date %s", ErrInvalidLoanSpec, e.Format("2006-01-02"), s.Format("2006-01-02"))
	}
	actDays := calendarDaysBetween(s, e)
	if actDays == 0 {
		return big.NewRat(0, 1), 0, nil
	}

	switch dc {
	case "", DayCount30_360US:
		y1, m1, d1 := s.Date()
		y2, m2, d2 := e.Date()
		endOfFeb1 := m1 == time.February && d1 == daysInMonth(y1, time.February)
		endOfFeb2 := m2 == time.February && d2 == daysInMonth(y2, time.February)
		if endOfFeb1 && endOfFeb2 {
			d2 = 30
		}
		if endOfFeb1 {
			d1 = 30
		}
		if d1 == 31 {
			d1 = 30
		}
		if d2 == 31 && d1 == 30 {
			d2 = 30
		}
		days360 := int64(360*(y2-y1) + 30*(int(m2)-int(m1)) + (d2 - d1))
		if days360 < 0 {
			days360 = 0
		}
		return big.NewRat(days360, 360), actDays, nil

	case DayCount30E_360:
		y1, m1, d1 := s.Date()
		y2, m2, d2 := e.Date()
		if d1 == 31 {
			d1 = 30
		}
		if d2 == 31 {
			d2 = 30
		}
		days360 := int64(360*(y2-y1) + 30*(int(m2)-int(m1)) + (d2 - d1))
		if days360 < 0 {
			days360 = 0
		}
		return big.NewRat(days360, 360), actDays, nil

	case DayCountActual365:
		return big.NewRat(int64(actDays), 365), actDays, nil

	case DayCountActual360:
		return big.NewRat(int64(actDays), 360), actDays, nil

	case DayCountActualActualISDA:
		total := big.NewRat(0, 1)
		cur := s
		for cur.Before(e) {
			yr := cur.Year()
			nextJan1 := time.Date(yr+1, time.January, 1, 0, 0, 0, 0, time.UTC)
			segEnd := e
			if nextJan1.Before(e) {
				segEnd = nextJan1
			}
			segDays := int64(calendarDaysBetween(cur, segEnd))
			denom := int64(365)
			if isLeapYear(yr) {
				denom = 366
			}
			total.Add(total, big.NewRat(segDays, denom))
			cur = segEnd
		}
		return total, actDays, nil

	default:
		return nil, 0, fmt.Errorf("%w: unsupported day-count convention %q", ErrInvalidLoanSpec, dc)
	}
}

// FixedLoanSpec configures a fixed-rate amortizing installment loan (Mortgage, Vehicle, Personal).
type FixedLoanSpec struct {
	LoanID                       string             `json:"loan_id"`
	Profile                      LoanProductProfile `json:"profile"`
	Currency                     string             `json:"currency"`
	PrincipalMinor               int64              `json:"principal_minor"`
	AnnualRateBps                int64              `json:"annual_rate_bps"`
	TermPeriods                  int                `json:"term_periods"`
	PeriodsPerYear               int                `json:"periods_per_year,omitempty"` // defaults to 12 (monthly)
	OriginationDate              time.Time          `json:"origination_date"`
	FirstPaymentDate             time.Time          `json:"first_payment_date,omitempty"`
	DayCount                     DayCountConvention `json:"day_count,omitempty"`
	Rounding                     RoundingMode       `json:"rounding,omitempty"`
	PrepaidFinanceChargesMinor   int64              `json:"prepaid_finance_charges_minor,omitempty"`
	RecurringExtraPrincipalMinor int64              `json:"recurring_extra_principal_minor,omitempty"`
	AdHocCurtailments            map[int]int64      `json:"ad_hoc_curtailments,omitempty"` // 1-based period -> extra minor units
}

// AmortizationInstallment records exact minor-unit cashflows and balances for one scheduled loan period.
type AmortizationInstallment struct {
	PeriodNumber              int       `json:"period_number"`
	AccrualStartDate          time.Time `json:"accrual_start_date"`
	DueDate                   time.Time `json:"due_date"`
	AccrualDays               int       `json:"accrual_days"`
	AppliedRateBps            int64     `json:"applied_rate_bps"`
	BeginningBalanceMinor     int64     `json:"beginning_balance_minor"`
	InterestMinor             int64     `json:"interest_minor"`
	ScheduledPrincipalMinor   int64     `json:"scheduled_principal_minor"`
	ExtraPrincipalMinor       int64     `json:"extra_principal_minor"`
	TotalPaymentMinor         int64     `json:"total_payment_minor"`
	EndingBalanceMinor        int64     `json:"ending_balance_minor"`
	FinalPennyAdjustmentMinor int64     `json:"final_penny_adjustment_minor,omitempty"`
}

// AmortizationSchedule summarizes an exact minor-unit loan schedule and conservation totals.
type AmortizationSchedule struct {
	LoanID                     string                    `json:"loan_id"`
	Currency                   string                    `json:"currency"`
	OriginalPrincipalMinor     int64                     `json:"original_principal_minor"`
	ContractualPaymentMinor    int64                     `json:"contractual_payment_minor"`
	Installments               []AmortizationInstallment `json:"installments"`
	TotalInterestMinor         int64                     `json:"total_interest_minor"`
	TotalScheduledPrinMinor    int64                     `json:"total_scheduled_principal_minor"`
	TotalExtraPrinMinor        int64                     `json:"total_extra_principal_minor"`
	TotalPrincipalPaidMinor    int64                     `json:"total_principal_paid_minor"`
	TotalPaymentsMinor         int64                     `json:"total_payments_minor"`
	FinalPennyAdjustmentMinor  int64                     `json:"final_penny_adjustment_minor"`
	PrincipalExactConserved    bool                      `json:"principal_exact_conserved"`
}

// computeLevelPaymentMinor computes the exact contractual annuity payment P * r*(1+r)^n / ((1+r)^n - 1)
// using arbitrary-precision big.Int exponentiation (or pure division when annualRateBps == 0).
func computeLevelPaymentMinor(principalMinor int64, annualRateBps int64, periodsPerYear int, termPeriods int, mode RoundingMode) (int64, error) {
	if principalMinor <= 0 || annualRateBps < 0 || periodsPerYear <= 0 || termPeriods <= 0 {
		return 0, ErrInvalidLoanSpec
	}
	if annualRateBps == 0 {
		q := RoundBigQuoRem(big.NewInt(principalMinor), big.NewInt(int64(termPeriods)), mode)
		return q.Int64(), nil
	}

	// r = p / q reduced by gcd
	p := big.NewInt(annualRateBps)
	q := big.NewInt(int64(10000) * int64(periodsPerYear))
	g := new(big.Int).GCD(nil, nil, p, q)
	p.Quo(p, g)
	q.Quo(q, g)

	// (1 + r)^n = (q + p)^n / q^n
	qPlusP := new(big.Int).Add(q, p)
	expN := big.NewInt(int64(termPeriods))
	powNum := new(big.Int).Exp(qPlusP, expN, nil)
	powDen := new(big.Int).Exp(q, expN, nil)

	// Payment = principal * p * (q+p)^n / (q * ((q+p)^n - q^n))
	num := new(big.Int).Mul(big.NewInt(principalMinor), p)
	num.Mul(num, powNum)

	denDiff := new(big.Int).Sub(powNum, powDen)
	den := new(big.Int).Mul(q, denDiff)

	payBig := RoundBigQuoRem(num, den, mode)
	if !payBig.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return payBig.Int64(), nil
}

func advancePeriodDate(anchorDate time.Time, anchorDay int, periodsPerYear int, stepIndex int) time.Time {
	if stepIndex == 0 {
		return normalizeDateUTC(anchorDate)
	}
	if periodsPerYear > 0 && 12%periodsPerYear == 0 {
		monthsPerPeriod := 12 / periodsPerYear
		return AddMonthsClamped(anchorDate, anchorDay, stepIndex*monthsPerPeriod)
	}
	switch periodsPerYear {
	case 26:
		return normalizeDateUTC(anchorDate).AddDate(0, 0, 14*stepIndex)
	case 52:
		return normalizeDateUTC(anchorDate).AddDate(0, 0, 7*stepIndex)
	default:
		days := (365 * stepIndex) / periodsPerYear
		return normalizeDateUTC(anchorDate).AddDate(0, 0, days)
	}
}

func computeAccruedInterestMinor(balanceMinor int64, annualRateBps int64, start, end time.Time, dc DayCountConvention, mode RoundingMode) (int64, int, error) {
	yf, actDays, err := YearFractionRat(start, end, dc)
	if err != nil {
		return 0, 0, err
	}
	if balanceMinor <= 0 || annualRateBps == 0 || yf.Sign() == 0 {
		return 0, actDays, nil
	}
	rateRat := big.NewRat(annualRateBps, 10000)
	prod := new(big.Rat).SetInt64(balanceMinor)
	prod.Mul(prod, rateRat)
	prod.Mul(prod, yf)
	amt, err := RoundRatToInt64(prod, mode)
	if err != nil {
		return 0, 0, err
	}
	return amt, actDays, nil
}

// GenerateAmortizationSchedule builds an exact minor-unit amortizing schedule for spec,
// handling 0% APR, odd short/long first-period stubs, Feb 29 date clamping, recurring/ad-hoc curtailments,
// and final-installment residual penny adjustment so total principal paid equals PrincipalMinor identically.
func GenerateAmortizationSchedule(spec FixedLoanSpec) (*AmortizationSchedule, error) {
	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	if cur == "" {
		cur = "USD"
	}
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}
	if spec.PrincipalMinor <= 0 || spec.AnnualRateBps < 0 || spec.TermPeriods < 1 ||
		spec.PrepaidFinanceChargesMinor < 0 || spec.RecurringExtraPrincipalMinor < 0 {
		return nil, ErrInvalidLoanSpec
	}
	for k, v := range spec.AdHocCurtailments {
		if k < 1 || v < 0 {
			return nil, ErrInvalidLoanSpec
		}
	}

	ppy := spec.PeriodsPerYear
	if ppy <= 0 {
		ppy = 12
	}
	dc := spec.DayCount
	if dc == "" {
		dc = DayCount30_360US
	}
	if _, _, err := YearFractionRat(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), dc); err != nil {
		return nil, err
	}
	mode := normalizeRoundingMode(spec.Rounding)

	origDate := normalizeDateUTC(spec.OriginationDate)
	if spec.OriginationDate.IsZero() {
		origDate = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	}

	customFirst := !spec.FirstPaymentDate.IsZero()
	var firstDue time.Time
	var scheduleBase time.Time
	var anchorDay int
	if customFirst {
		firstDue = normalizeDateUTC(spec.FirstPaymentDate)
		if !firstDue.After(origDate) {
			return nil, fmt.Errorf("%w: first_payment_date must be after origination_date", ErrInvalidLoanSpec)
		}
		scheduleBase = firstDue
		anchorDay = firstDue.Day()
	} else {
		anchorDay = origDate.Day()
		firstDue = advancePeriodDate(origDate, anchorDay, ppy, 1)
		scheduleBase = origDate
	}

	contractualPay, err := computeLevelPaymentMinor(spec.PrincipalMinor, spec.AnnualRateBps, ppy, spec.TermPeriods, mode)
	if err != nil {
		return nil, err
	}

	bal := spec.PrincipalMinor
	prevDate := origDate
	installments := make([]AmortizationInstallment, 0, spec.TermPeriods)

	var sumInterest, sumSchedPrin, sumExtraPrin, sumTotalPay, finalPennyAdj int64

	for period := 1; period <= spec.TermPeriods && bal > 0; period++ {
		var dueDate time.Time
		if period == 1 {
			dueDate = firstDue
		} else if customFirst {
			dueDate = advancePeriodDate(scheduleBase, anchorDay, ppy, period-1)
		} else {
			dueDate = advancePeriodDate(scheduleBase, anchorDay, ppy, period)
		}

		interestMinor, actDays, err := computeAccruedInterestMinor(bal, spec.AnnualRateBps, prevDate, dueDate, dc, mode)
		if err != nil {
			return nil, err
		}

		var schedPrin, extraPrin, pennyAdj int64
		if period == spec.TermPeriods {
			// Final contractual installment absorbs any residual rounding pennies
			rawSchedPrin := contractualPay - interestMinor
			schedPrin = bal
			pennyAdj = bal - rawSchedPrin
			finalPennyAdj = pennyAdj
			extraPrin = 0
		} else {
			payThisPeriod := contractualPay
			if interestMinor > payThisPeriod {
				// Prevent negative amortization on long first-period stubs
				payThisPeriod = interestMinor
			}
			schedPrin = payThisPeriod - interestMinor
			if schedPrin > bal {
				schedPrin = bal
			}
			remAfterSched := bal - schedPrin
			desiredExtra := spec.RecurringExtraPrincipalMinor + spec.AdHocCurtailments[period]
			if desiredExtra > remAfterSched {
				extraPrin = remAfterSched
			} else {
				extraPrin = desiredExtra
			}
		}

		endBal := bal - schedPrin - extraPrin
		totPay := interestMinor + schedPrin + extraPrin

		installments = append(installments, AmortizationInstallment{
			PeriodNumber:              period,
			AccrualStartDate:          prevDate,
			DueDate:                   dueDate,
			AccrualDays:               actDays,
			AppliedRateBps:            spec.AnnualRateBps,
			BeginningBalanceMinor:     bal,
			InterestMinor:             interestMinor,
			ScheduledPrincipalMinor:   schedPrin,
			ExtraPrincipalMinor:       extraPrin,
			TotalPaymentMinor:         totPay,
			EndingBalanceMinor:        endBal,
			FinalPennyAdjustmentMinor: pennyAdj,
		})

		sumInterest += interestMinor
		sumSchedPrin += schedPrin
		sumExtraPrin += extraPrin
		sumTotalPay += totPay
		bal = endBal
		prevDate = dueDate
	}

	totPrin := sumSchedPrin + sumExtraPrin
	return &AmortizationSchedule{
		LoanID:                    spec.LoanID,
		Currency:                  cur,
		OriginalPrincipalMinor:    spec.PrincipalMinor,
		ContractualPaymentMinor:   contractualPay,
		Installments:              installments,
		TotalInterestMinor:        sumInterest,
		TotalScheduledPrinMinor:   sumSchedPrin,
		TotalExtraPrinMinor:       sumExtraPrin,
		TotalPrincipalPaidMinor:   totPrin,
		TotalPaymentsMinor:        sumTotalPay,
		FinalPennyAdjustmentMinor: finalPennyAdj,
		PrincipalExactConserved:   totPrin == spec.PrincipalMinor && bal == 0,
	}, nil
}

// PayoffQuote reports an exact early payoff amount as of PayoffDate, including stub interest,
// per-diem interest, unpaid fees, and prorated unamortized prepaid fees.
type PayoffQuote struct {
	LoanID                       string    `json:"loan_id"`
	Currency                     string    `json:"currency"`
	PayoffDate                   time.Time `json:"payoff_date"`
	LastPaidDate                 time.Time `json:"last_paid_date"`
	StubAccrualDays              int       `json:"stub_accrual_days"`
	RemainingPrincipalMinor      int64     `json:"remaining_principal_minor"`
	AccruedInterestMinor         int64     `json:"accrued_interest_minor"`
	PerDiemInterestMinor         int64     `json:"per_diem_interest_minor"`
	UnpaidFeesMinor              int64     `json:"unpaid_fees_minor"`
	UnamortizedPrepaidFeeMinor   int64     `json:"unamortized_prepaid_fee_minor"`
	GrossPayoffMinor             int64     `json:"gross_payoff_minor"`
	NetPayoffAfterFeeRebateMinor int64     `json:"net_payoff_after_fee_rebate_minor"`
}

// QuotePayoff computes an exact early payoff quote after paidThroughPeriod installments have been paid.
func QuotePayoff(spec FixedLoanSpec, sched *AmortizationSchedule, paidThroughPeriod int, payoffDate time.Time, unpaidFeesMinor int64) (*PayoffQuote, error) {
	if sched == nil || unpaidFeesMinor < 0 || paidThroughPeriod < 0 || paidThroughPeriod > len(sched.Installments) {
		return nil, ErrInvalidLoanSpec
	}
	dc := spec.DayCount
	if dc == "" {
		dc = DayCount30_360US
	}
	mode := normalizeRoundingMode(spec.Rounding)

	origDate := normalizeDateUTC(spec.OriginationDate)
	if spec.OriginationDate.IsZero() && len(sched.Installments) > 0 {
		origDate = sched.Installments[0].AccrualStartDate
	}
	pDate := normalizeDateUTC(payoffDate)

	remPrin := spec.PrincipalMinor
	lastDate := origDate
	if paidThroughPeriod > 0 {
		inst := sched.Installments[paidThroughPeriod-1]
		remPrin = inst.EndingBalanceMinor
		lastDate = inst.DueDate
	}
	if pDate.Before(lastDate) {
		return nil, fmt.Errorf("%w: payoff_date %s precedes last_paid_date %s", ErrInvalidLoanSpec, pDate.Format("2006-01-02"), lastDate.Format("2006-01-02"))
	}

	accruedInt, stubDays, err := computeAccruedInterestMinor(remPrin, spec.AnnualRateBps, lastDate, pDate, dc, mode)
	if err != nil {
		return nil, err
	}
	perDiem, _, err := computeAccruedInterestMinor(remPrin, spec.AnnualRateBps, pDate, pDate.AddDate(0, 0, 1), dc, mode)
	if err != nil {
		return nil, err
	}

	var unamortizedFee int64
	if spec.PrepaidFinanceChargesMinor > 0 && remPrin > 0 && len(sched.Installments) > 0 {
		matDate := sched.Installments[len(sched.Installments)-1].DueDate
		totalLoanDays := calendarDaysBetween(origDate, matDate)
		remDays := calendarDaysBetween(pDate, matDate)
		if totalLoanDays > 0 && remDays > 0 {
			rebateRat := big.NewRat(int64(remDays), int64(totalLoanDays))
			rebateRat.Mul(rebateRat, big.NewRat(spec.PrepaidFinanceChargesMinor, 1))
			unamortizedFee, err = RoundRatToInt64(rebateRat, mode)
			if err != nil {
				return nil, err
			}
		}
	}

	gross := remPrin + accruedInt + unpaidFeesMinor
	netAfterRebate := gross - unamortizedFee
	if netAfterRebate < 0 {
		netAfterRebate = 0
	}

	return &PayoffQuote{
		LoanID:                       sched.LoanID,
		Currency:                     sched.Currency,
		PayoffDate:                   pDate,
		LastPaidDate:                 lastDate,
		StubAccrualDays:              stubDays,
		RemainingPrincipalMinor:      remPrin,
		AccruedInterestMinor:         accruedInt,
		PerDiemInterestMinor:         perDiem,
		UnpaidFeesMinor:              unpaidFeesMinor,
		UnamortizedPrepaidFeeMinor:   unamortizedFee,
		GrossPayoffMinor:             gross,
		NetPayoffAfterFeeRebateMinor: netAfterRebate,
	}, nil
}

// ActuarialAPRResult reports the Truth-in-Lending (Reg Z / 12 CFR 1026.22 Appendix J) Actuarial APR
// to 0.01 bps (hundredths of a basis point) and evaluates Reg Z regular (12.5 bps) / irregular (25 bps) compliance.
type ActuarialAPRResult struct {
	NetAmountFinancedMinor       int64    `json:"net_amount_financed_minor"`
	TotalOfPaymentsMinor         int64    `json:"total_of_payments_minor"`
	TotalFinanceChargeMinor      int64    `json:"total_finance_charge_minor"`
	ActuarialAPRHundredthsBps    int64    `json:"actuarial_apr_hundredths_bps"` // 100 == 1.00 bps == 0.01%
	ActuarialAPRBps              int64    `json:"actuarial_apr_bps"`
	ExactAPRDecimal              string   `json:"exact_apr_decimal"` // e.g. "6.7245%"
	ExactAPRRat                  *big.Rat `json:"-"`
	DisclosedAPRHundredthsBps    int64    `json:"disclosed_apr_hundredths_bps"`
	IsIrregularTransaction       bool     `json:"is_irregular_transaction"`
	RegZToleranceHundredthsBps   int64    `json:"reg_z_tolerance_hundredths_bps"` // 1250 (12.50 bps) regular, 2500 (25.00 bps) irregular
	AbsoluteDiffHundredthsBps    int64    `json:"absolute_diff_hundredths_bps"`
	WithinRegZTolerance          bool     `json:"within_reg_z_tolerance"`
}

func computeRegZFirstUnitPeriodAndFraction(origDate, firstDue time.Time, periodsPerYear int) (wholePeriods int, oddNum int64, oddDen int64) {
	s := normalizeDateUTC(origDate)
	d1 := normalizeDateUTC(firstDue)
	if periodsPerYear > 0 && 12%periodsPerYear == 0 {
		monthsPerPeriod := 12 / periodsPerYear
		anchor := d1.Day()
		// Step backward from d1 in unit-periods until ref <= s
		for m := 1; m <= 1200; m++ {
			ref := AddMonthsClamped(d1, anchor, -m*monthsPerPeriod)
			if !ref.After(s) {
				// ref <= s < prevRef
				prevRef := AddMonthsClamped(d1, anchor, -(m-1)*monthsPerPeriod)
				whole := m - 1
				oddDays := calendarDaysBetween(s, prevRef)
				unitDays := int64(30 * monthsPerPeriod)
				if oddDays <= 0 {
					return whole, 0, 1
				}
				if int64(oddDays) >= unitDays {
					return whole + 1, 0, 1
				}
				return whole, int64(oddDays), unitDays
			}
		}
	}
	unitDays := int64(365 / periodsPerYear)
	if unitDays <= 0 {
		unitDays = 1
	}
	totalDays := int64(calendarDaysBetween(s, d1))
	return int(totalDays / unitDays), totalDays % unitDays, unitDays
}

// ComputeActuarialAPR solves the Regulation Z (12 CFR 1026.22 / Appendix J) actuarial equation
// NetAmountFinanced == sum_k Payment_k / ((1 + f_k*i) * (1 + i)^{t_k}) using 30-decimal fixed-point big.Int
// safeguarded bisection-secant arithmetic (resolved far beyond 0.01 bps = 1e-6).
func ComputeActuarialAPR(spec FixedLoanSpec, sched *AmortizationSchedule, disclosedAPRBps int64) (*ActuarialAPRResult, error) {
	if sched == nil || len(sched.Installments) == 0 {
		return nil, ErrInvalidLoanSpec
	}
	ppy := spec.PeriodsPerYear
	if ppy <= 0 {
		ppy = 12
	}
	netFinanced := spec.PrincipalMinor - spec.PrepaidFinanceChargesMinor
	if netFinanced <= 0 {
		return nil, fmt.Errorf("%w: net amount financed (%d) must be > 0", ErrInvalidLoanSpec, netFinanced)
	}

	origDate := normalizeDateUTC(spec.OriginationDate)
	if spec.OriginationDate.IsZero() {
		origDate = sched.Installments[0].AccrualStartDate
	}
	t1, fNum, fDen := computeRegZFirstUnitPeriodAndFraction(origDate, sched.Installments[0].DueDate, ppy)

	var totalPayments int64
	irregular := false
	if len(sched.Installments) >= 3 {
		refPay := sched.Installments[1].TotalPaymentMinor
		for idx := 2; idx < len(sched.Installments)-1; idx++ {
			if sched.Installments[idx].TotalPaymentMinor != refPay {
				irregular = true
				break
			}
		}
	}
	for _, inst := range sched.Installments {
		totalPayments += inst.TotalPaymentMinor
	}
	financeCharge := totalPayments - netFinanced

	// Fixed-point decimal scale S = 10^30
	scaleExp := big.NewInt(30)
	scaleS := new(big.Int).Exp(big.NewInt(10), scaleExp, nil)
	scaleS2 := new(big.Int).Mul(scaleS, scaleS)
	targetPV := new(big.Int).Mul(big.NewInt(netFinanced), scaleS)

	var solvedRateScaled *big.Int // periodic rate i * 10^30

	if totalPayments == netFinanced {
		solvedRateScaled = big.NewInt(0)
	} else if totalPayments < netFinanced {
		return nil, fmt.Errorf("%w: total payments (%d) < net amount financed (%d)", ErrInvalidLoanSpec, totalPayments, netFinanced)
	} else {
		payScaledS2 := make([]*big.Int, len(sched.Installments))
		for idx, inst := range sched.Installments {
			if inst.TotalPaymentMinor > 0 {
				payScaledS2[idx] = new(big.Int).Mul(big.NewInt(inst.TotalPaymentMinor), scaleS2)
			}
		}
		stopSpan := new(big.Int).Exp(big.NewInt(10), big.NewInt(10), nil) // 10^-20 periodic rate tolerance

		onePlusI := new(big.Int)
		onePlusFI := new(big.Int)
		fi := new(big.Int)
		powCur := new(big.Int)
		base := new(big.Int)
		denom := new(big.Int)
		term := new(big.Int)
		fNumBig := big.NewInt(fNum)
		fDenBig := big.NewInt(fDen)

		// Evaluate PV(i) scaled by S = 10^30 for periodic rate iScaled = i * 10^30
		evalPV := func(iScaled *big.Int) *big.Int {
			if iScaled.Sign() == 0 {
				return new(big.Int).Mul(big.NewInt(totalPayments), scaleS)
			}
			onePlusI.Add(scaleS, iScaled)

			// (1 + f * i) in scale S = S + (iScaled * fNum) / fDen
			onePlusFI.Set(scaleS)
			if fNum > 0 {
				fi.Mul(iScaled, fNumBig)
				fi.Quo(fi, fDenBig)
				onePlusFI.Add(onePlusFI, fi)
			}

			// Compute (1 + i)^{t1} via binary exponentiation in scale S
			powCur.Set(scaleS)
			base.Set(onePlusI)
			exp := t1
			for exp > 0 {
				if exp&1 == 1 {
					powCur.Mul(powCur, base)
					powCur.Quo(powCur, scaleS)
				}
				exp >>= 1
				if exp > 0 {
					base.Mul(base, base)
					base.Quo(base, scaleS)
				}
			}

			pvSum := big.NewInt(0)
			for idx, pS2 := range payScaledS2 {
				if idx > 0 {
					powCur.Mul(powCur, onePlusI)
					powCur.Quo(powCur, scaleS)
				}
				if pS2 == nil {
					continue
				}
				if fNum > 0 {
					denom.Mul(powCur, onePlusFI)
					denom.Quo(denom, scaleS)
				} else {
					denom.Set(powCur)
				}
				if denom.Sign() <= 0 {
					continue
				}
				term.Quo(pS2, denom)
				pvSum.Add(pvSum, term)
			}
			return pvSum
		}

		lo := big.NewInt(0)
		pvLo := evalPV(lo) // > targetPV
		hi := new(big.Int).Quo(scaleS, big.NewInt(int64(ppy))) // start at 100% APR
		if hi.Sign() <= 0 {
			hi = new(big.Int).Set(scaleS)
		}
		pvHi := evalPV(hi)
		for bracketIter := 0; bracketIter < 20 && pvHi.Cmp(targetPV) > 0; bracketIter++ {
			lo.Set(hi)
			pvLo.Set(pvHi)
			hi.Lsh(hi, 1)
			pvHi = evalPV(hi)
		}
		if pvHi.Cmp(targetPV) > 0 {
			return nil, ErrAPRNonConvergence
		}

		// Safeguarded secant + bisection (~20 decimal digits accuracy, far finer than 0.01 bps = 10^-6)
		mid := new(big.Int)
		span := new(big.Int)
		numSec := new(big.Int)
		denSec := new(big.Int)
		sec := new(big.Int)
		margin := new(big.Int)
		lowGuard := new(big.Int)
		highGuard := new(big.Int)
		for iter := 0; iter < 80; iter++ {
			span.Sub(hi, lo)
			if span.Cmp(stopSpan) <= 0 {
				break
			}
			// Try safeguarded secant step inside (lo + span/8, hi - span/8)
			useSecant := false
			denSec.Sub(pvLo, pvHi)
			if denSec.Sign() > 0 {
				numSec.Sub(pvLo, targetPV)
				numSec.Mul(numSec, span)
				numSec.Quo(numSec, denSec)
				sec.Add(lo, numSec)
				margin.Rsh(span, 3)
				lowGuard.Add(lo, margin)
				highGuard.Sub(hi, margin)
				if sec.Cmp(lowGuard) > 0 && sec.Cmp(highGuard) < 0 {
					mid.Set(sec)
					useSecant = true
				}
			}
			if !useSecant {
				mid.Add(lo, hi)
				mid.Rsh(mid, 1)
			}

			pvMid := evalPV(mid)
			cmp := pvMid.Cmp(targetPV)
			if cmp == 0 {
				lo.Set(mid)
				hi.Set(mid)
				break
			}
			if cmp > 0 {
				lo.Set(mid)
				pvLo.Set(pvMid)
			} else {
				hi.Set(mid)
				pvHi.Set(pvMid)
			}
		}
		solvedRateScaled = new(big.Int).Add(lo, hi)
		solvedRateScaled.Rsh(solvedRateScaled, 1)
	}

	// Nominal Actuarial APR = periodic_rate * PeriodsPerYear
	// Express as exact *big.Rat: (solvedRateScaled * ppy) / 10^30
	aprScaled := new(big.Int).Mul(solvedRateScaled, big.NewInt(int64(ppy)))
	aprRat := new(big.Rat).SetFrac(aprScaled, scaleS)

	// Convert APR to hundredths of a basis point (1 = 0.01 bps = 10^-6):
	// aprHundredthsBps = round(aprRat * 1,000,000)
	hundredthsRat := new(big.Rat).Mul(aprRat, big.NewRat(1_000_000, 1))
	aprHundredthsBps, err := RoundRatToInt64(hundredthsRat, RoundHalfEven)
	if err != nil {
		return nil, err
	}
	aprBps := RoundBigQuoRem(big.NewInt(aprHundredthsBps), big.NewInt(100), RoundHalfEven).Int64()

	pctWhole := aprHundredthsBps / 10000
	pctRem := aprHundredthsBps % 10000
	if pctRem < 0 {
		pctRem = -pctRem
	}
	aprStr := fmt.Sprintf("%d.%04d%%", pctWhole, pctRem)

	disclosedHundredths := disclosedAPRBps * 100
	diffHundredths := disclosedHundredths - aprHundredthsBps
	if diffHundredths < 0 {
		diffHundredths = -diffHundredths
	}
	tolHundredths := int64(1250) // 12.50 bps = 1/8 of 1 percentage point (12 CFR 1026.22(a)(2))
	if irregular {
		tolHundredths = 2500 // 25.00 bps = 1/4 of 1 percentage point (12 CFR 1026.22(a)(3))
	}

	return &ActuarialAPRResult{
		NetAmountFinancedMinor:     netFinanced,
		TotalOfPaymentsMinor:       totalPayments,
		TotalFinanceChargeMinor:    financeCharge,
		ActuarialAPRHundredthsBps:  aprHundredthsBps,
		ActuarialAPRBps:            aprBps,
		ExactAPRDecimal:            aprStr,
		ExactAPRRat:                aprRat,
		DisclosedAPRHundredthsBps:  disclosedHundredths,
		IsIrregularTransaction:     irregular,
		RegZToleranceHundredthsBps: tolHundredths,
		AbsoluteDiffHundredthsBps:  diffHundredths,
		WithinRegZTolerance:        diffHundredths <= tolHundredths,
	}, nil
}

// ============================================================================
// Product B — Revolving Credit Engine (CFPB ADB & CARD Act 12 CFR 1026.53)
// ============================================================================

// RevolvingBucketType identifies a balance bucket on a multi-APR revolving credit line.
type RevolvingBucketType string

const (
	BucketPromo       RevolvingBucketType = "PROMO"
	BucketPurchases   RevolvingBucketType = "PURCHASES"
	BucketCashAdvance RevolvingBucketType = "CASH_ADVANCE"
)

// RevolvingBucketSpec configures the opening minor-unit balance and contractual APR for one revolving bucket.
type RevolvingBucketSpec struct {
	Type                RevolvingBucketType `json:"type"`
	AnnualRateBps       int64               `json:"annual_rate_bps"`
	OpeningBalanceMinor int64               `json:"opening_balance_minor"`
}

// RevolvingEventKind classifies an intraday revolving credit transaction or payment.
type RevolvingEventKind string

const (
	EventPromoPurchase RevolvingEventKind = "PROMO_PURCHASE"
	EventPurchase      RevolvingEventKind = "PURCHASE"
	EventCashAdvance   RevolvingEventKind = "CASH_ADVANCE"
	EventPayment       RevolvingEventKind = "PAYMENT"
)

// RevolvingCycleEvent represents a dated transaction or payment on day 1..CycleDays of a billing cycle.
type RevolvingCycleEvent struct {
	Day         int                `json:"day"` // 1-based day in [1, CycleDays]
	Kind        RevolvingEventKind `json:"kind"`
	AmountMinor int64              `json:"amount_minor"`
}

// RevolvingCycleConfig configures a CFPB Average Daily Balance & CARD Act billing cycle simulation.
type RevolvingCycleConfig struct {
	Currency                          string                `json:"currency"`
	CycleDays                         int                   `json:"cycle_days"`
	DaysInYear                        int                   `json:"days_in_year,omitempty"` // 365 or 366
	CreditLimitMinor                  int64                 `json:"credit_limit_minor"`
	PriorStatementBalanceMinor        int64                 `json:"prior_statement_balance_minor"`
	PriorMinPaymentDueMinor           int64                 `json:"prior_min_payment_due_minor"`
	PaymentDueDay                     int                   `json:"payment_due_day,omitempty"`
	PriorStatementPaidInFullByDueDate bool                  `json:"prior_statement_paid_in_full_by_due_date"`
	Buckets                           []RevolvingBucketSpec `json:"buckets"`
	Events                            []RevolvingCycleEvent `json:"events"`
	MinPaymentFloorMinor              int64                 `json:"min_payment_floor_minor"`
	MinPaymentPrincipalBps            int64                 `json:"min_payment_principal_bps"` // e.g. 100 == 1.00%
	MinPaymentBucketOrder             []RevolvingBucketType `json:"min_payment_bucket_order,omitempty"`
	LateFeeMinor                      int64                 `json:"late_fee_minor,omitempty"`
	LateFeeCapMinor                   int64                 `json:"late_fee_cap_minor,omitempty"`
	OverLimitFeeMinor                 int64                 `json:"over_limit_fee_minor,omitempty"`
	OverLimitFeeCapMinor              int64                 `json:"over_limit_fee_cap_minor,omitempty"`
	OptedInOverLimitFee               bool                  `json:"opted_in_over_limit_fee,omitempty"`
	Rounding                          RoundingMode          `json:"rounding,omitempty"`
}

// CARDActAllocation records how a payment was split across minimum-due policy and highest-APR-first excess.
type CARDActAllocation struct {
	PaymentMinor        int64                         `json:"payment_minor"`
	AppliedToMinMinor   int64                         `json:"applied_to_min_minor"`
	AppliedExcessMinor  int64                         `json:"applied_excess_minor"`
	BucketAppliedMinor  map[RevolvingBucketType]int64 `json:"bucket_applied_minor"`
	UnappliedCreditMinor int64                        `json:"unapplied_credit_minor"`
}

// RevolvingBucketSummary reports ADB, interest, payments applied, and closing principal for one bucket.
type RevolvingBucketSummary struct {
	Type                     RevolvingBucketType `json:"type"`
	AnnualRateBps            int64               `json:"annual_rate_bps"`
	OpeningBalanceMinor      int64               `json:"opening_balance_minor"`
	NewChargesMinor          int64               `json:"new_charges_minor"`
	PaymentsAppliedMinor     int64               `json:"payments_applied_minor"`
	AverageDailyBalanceMinor int64               `json:"average_daily_balance_minor"`
	GraceApplied             bool                `json:"grace_applied"`
	InterestChargedMinor     int64               `json:"interest_charged_minor"`
	ClosingPrincipalMinor    int64               `json:"closing_principal_minor"`
	ClosingTotalMinor        int64               `json:"closing_total_minor"`
}

// RevolvingCycleStatement summarizes the simulated revolving credit statement cycle.
type RevolvingCycleStatement struct {
	Currency                   string                   `json:"currency"`
	CycleDays                  int                      `json:"cycle_days"`
	DaysInYear                 int                      `json:"days_in_year"`
	PurchaseGracePeriodActive  bool                     `json:"purchase_grace_period_active"`
	Buckets                    []RevolvingBucketSummary `json:"buckets"`
	PaymentAllocations         []CARDActAllocation      `json:"payment_allocations"`
	TotalPaymentsMinor         int64                    `json:"total_payments_minor"`
	TotalInterestMinor         int64                    `json:"total_interest_minor"`
	LateFeeAssessedMinor       int64                    `json:"late_fee_assessed_minor"`
	OverLimitFeeAssessedMinor  int64                    `json:"over_limit_fee_assessed_minor"`
	TotalFeesMinor             int64                    `json:"total_fees_minor"`
	UnappliedCreditMinor       int64                    `json:"unapplied_credit_minor"`
	StatementClosingMinor      int64                    `json:"statement_closing_minor"`
	MinimumPaymentDueMinor     int64                    `json:"minimum_payment_due_minor"`
	NextCycleGraceEligible     bool                     `json:"next_cycle_grace_eligible"`
}

// AllocateCARDActPayment allocates paymentMinor across buckets per 12 CFR 1026.53:
// up to remainingMinDueMinor follows minBucketOrder (defaulting to ascending APR), and 100% of any
// excess above remainingMinDueMinor is allocated strictly from highest AnnualRateBps down to lowest AnnualRateBps.
func AllocateCARDActPayment(
	buckets []RevolvingBucketSpec,
	paymentMinor int64,
	remainingMinDueMinor int64,
	minBucketOrder []RevolvingBucketType,
) (CARDActAllocation, []RevolvingBucketSpec) {
	updated := make([]RevolvingBucketSpec, len(buckets))
	copy(updated, buckets)
	appliedMap := make(map[RevolvingBucketType]int64, len(buckets))

	if paymentMinor <= 0 {
		return CARDActAllocation{BucketAppliedMinor: appliedMap}, updated
	}
	if remainingMinDueMinor < 0 {
		remainingMinDueMinor = 0
	}

	minPortion := paymentMinor
	if minPortion > remainingMinDueMinor {
		minPortion = remainingMinDueMinor
	}
	excessPortion := paymentMinor - minPortion

	// Build index order for minimum payment portion
	var minIndices []int
	usedIdx := make(map[int]bool)
	for _, bt := range minBucketOrder {
		for idx, b := range updated {
			if b.Type == bt && !usedIdx[idx] {
				minIndices = append(minIndices, idx)
				usedIdx[idx] = true
			}
		}
	}
	// Append any remaining buckets sorted by ascending APR (issuer-favorable order permitted ONLY for minimum portion)
	var remAsc []int
	for idx := range updated {
		if !usedIdx[idx] {
			remAsc = append(remAsc, idx)
		}
	}
	sort.SliceStable(remAsc, func(i, j int) bool {
		return updated[remAsc[i]].AnnualRateBps < updated[remAsc[j]].AnnualRateBps
	})
	minIndices = append(minIndices, remAsc...)

	var actualMinApplied int64
	remMin := minPortion
	for _, idx := range minIndices {
		if remMin <= 0 {
			break
		}
		avail := updated[idx].OpeningBalanceMinor
		if avail <= 0 {
			continue
		}
		take := remMin
		if take > avail {
			take = avail
		}
		updated[idx].OpeningBalanceMinor -= take
		appliedMap[updated[idx].Type] += take
		actualMinApplied += take
		remMin -= take
	}
	// Any unused minimum portion (if total balance < remainingMinDueMinor) rolls into excess
	excessPortion += remMin

	// CARD Act 12 CFR 1026.53: 100% of excess above minimum MUST go strictly highest APR -> lowest APR!
	descIndices := make([]int, len(updated))
	for i := range updated {
		descIndices[i] = i
	}
	sort.SliceStable(descIndices, func(i, j int) bool {
		return updated[descIndices[i]].AnnualRateBps > updated[descIndices[j]].AnnualRateBps
	})

	var actualExcessApplied int64
	remExcess := excessPortion
	for _, idx := range descIndices {
		if remExcess <= 0 {
			break
		}
		avail := updated[idx].OpeningBalanceMinor
		if avail <= 0 {
			continue
		}
		take := remExcess
		if take > avail {
			take = avail
		}
		updated[idx].OpeningBalanceMinor -= take
		appliedMap[updated[idx].Type] += take
		actualExcessApplied += take
		remExcess -= take
	}

	return CARDActAllocation{
		PaymentMinor:         paymentMinor,
		AppliedToMinMinor:    actualMinApplied,
		AppliedExcessMinor:   actualExcessApplied,
		BucketAppliedMinor:   appliedMap,
		UnappliedCreditMinor: remExcess,
	}, updated
}

// SimulateRevolvingCycle runs a daily revolving credit cycle with exact rational Average Daily Balance,
// grace-period state transitions, CARD Act (12 CFR 1026.53) multi-bucket payment allocation,
// capped late/over-limit fee assessment, and minimum-payment calculation.
func SimulateRevolvingCycle(cfg RevolvingCycleConfig) (*RevolvingCycleStatement, error) {
	cur := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if cur == "" {
		cur = "USD"
	}
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}
	if cfg.CycleDays < 1 || cfg.CycleDays > 366 || cfg.CreditLimitMinor < 0 ||
		cfg.PriorMinPaymentDueMinor < 0 || cfg.MinPaymentFloorMinor < 0 || cfg.MinPaymentPrincipalBps < 0 {
		return nil, ErrInvalidLoanSpec
	}
	daysInYear := cfg.DaysInYear
	if daysInYear == 0 {
		daysInYear = 365
	}
	if daysInYear != 365 && daysInYear != 366 {
		return nil, fmt.Errorf("%w: days_in_year must be 365 or 366", ErrInvalidLoanSpec)
	}
	mode := normalizeRoundingMode(cfg.Rounding)

	// Ensure canonical bucket list (preserving caller order and validating non-negative balances/rates)
	liveBuckets := make([]RevolvingBucketSpec, len(cfg.Buckets))
	bucketPos := make(map[RevolvingBucketType]int, len(cfg.Buckets))
	for i, b := range cfg.Buckets {
		if b.AnnualRateBps < 0 || b.OpeningBalanceMinor < 0 {
			return nil, ErrInvalidLoanSpec
		}
		if _, dup := bucketPos[b.Type]; dup {
			return nil, fmt.Errorf("%w: duplicate revolving bucket %q", ErrInvalidLoanSpec, b.Type)
		}
		liveBuckets[i] = b
		bucketPos[b.Type] = i
	}
	ensureBucket := func(bt RevolvingBucketType) int {
		if idx, ok := bucketPos[bt]; ok {
			return idx
		}
		idx := len(liveBuckets)
		liveBuckets = append(liveBuckets, RevolvingBucketSpec{Type: bt})
		bucketPos[bt] = idx
		return idx
	}

	// Pre-validate events and group by day 1..CycleDays
	eventsByDay := make(map[int][]RevolvingCycleEvent)
	for _, ev := range cfg.Events {
		if ev.Day < 1 || ev.Day > cfg.CycleDays || ev.AmountMinor <= 0 {
			return nil, ErrInvalidLoanSpec
		}
		switch ev.Kind {
		case EventPromoPurchase:
			ensureBucket(BucketPromo)
		case EventPurchase:
			ensureBucket(BucketPurchases)
		case EventCashAdvance:
			ensureBucket(BucketCashAdvance)
		case EventPayment:
		default:
			return nil, ErrInvalidLoanSpec
		}
		eventsByDay[ev.Day] = append(eventsByDay[ev.Day], ev)
	}

	nBuckets := len(liveBuckets)
	initialBalances := make([]int64, nBuckets)
	for i, b := range liveBuckets {
		initialBalances[i] = b.OpeningBalanceMinor
	}
	newCharges := make([]int64, nBuckets)
	paymentsApplied := make([]int64, nBuckets)
	sumDaily := make([]*big.Int, nBuckets)
	for i := range sumDaily {
		sumDaily[i] = big.NewInt(0)
	}

	dueDay := cfg.PaymentDueDay
	if dueDay <= 0 || dueDay > cfg.CycleDays {
		dueDay = cfg.CycleDays
	}

	remainingMinDue := cfg.PriorMinPaymentDueMinor
	var paidByDueDate, totalPayments, totalUnappliedCredit, peakTotalBalance int64
	var allocations []CARDActAllocation

	for day := 1; day <= cfg.CycleDays; day++ {
		for _, ev := range eventsByDay[day] {
			switch ev.Kind {
			case EventPromoPurchase:
				idx := bucketPos[BucketPromo]
				liveBuckets[idx].OpeningBalanceMinor += ev.AmountMinor
				newCharges[idx] += ev.AmountMinor
			case EventPurchase:
				idx := bucketPos[BucketPurchases]
				liveBuckets[idx].OpeningBalanceMinor += ev.AmountMinor
				newCharges[idx] += ev.AmountMinor
			case EventCashAdvance:
				idx := bucketPos[BucketCashAdvance]
				liveBuckets[idx].OpeningBalanceMinor += ev.AmountMinor
				newCharges[idx] += ev.AmountMinor
			case EventPayment:
				totalPayments += ev.AmountMinor
				if day <= dueDay {
					paidByDueDate += ev.AmountMinor
				}
				alloc, nextState := AllocateCARDActPayment(liveBuckets, ev.AmountMinor, remainingMinDue, cfg.MinPaymentBucketOrder)
				liveBuckets = nextState
				if alloc.AppliedToMinMinor >= remainingMinDue {
					remainingMinDue = 0
				} else {
					remainingMinDue -= alloc.AppliedToMinMinor
				}
				for bt, amt := range alloc.BucketAppliedMinor {
					paymentsApplied[bucketPos[bt]] += amt
				}
				totalUnappliedCredit += alloc.UnappliedCreditMinor
				allocations = append(allocations, alloc)
			}
		}

		var eodTotal int64
		for i, b := range liveBuckets {
			sumDaily[i].Add(sumDaily[i], big.NewInt(b.OpeningBalanceMinor))
			eodTotal += b.OpeningBalanceMinor
		}
		if eodTotal > peakTotalBalance {
			peakTotalBalance = eodTotal
		}
	}

	// Grace-period state machine:
	// Purchases enjoy a 0-interest grace period IFF the prior statement was paid in full by the due date
	// AND any prior statement balance reported in PriorStatementBalanceMinor was satisfied by dueDay!
	purchaseGraceActive := cfg.PriorStatementPaidInFullByDueDate &&
		(cfg.PriorStatementBalanceMinor == 0 || paidByDueDate >= cfg.PriorStatementBalanceMinor || initialBalancesSum(initialBalances) == 0)
	// More specifically: if caller set PriorStatementPaidInFullByDueDate == true and no unpaid carried purchase balance remained after due date:
	if cfg.PriorStatementPaidInFullByDueDate {
		if pIdx, ok := bucketPos[BucketPurchases]; ok {
			// Either opening purchase balance was 0 (already paid prior to cycle start) or payments by dueDay covered PriorStatementBalanceMinor
			if initialBalances[pIdx] == 0 || paidByDueDate >= cfg.PriorStatementBalanceMinor {
				purchaseGraceActive = true
			} else {
				purchaseGraceActive = false
			}
		} else {
			purchaseGraceActive = true
		}
	} else {
		purchaseGraceActive = false
	}

	summaries := make([]RevolvingBucketSummary, nBuckets)
	var totalInterest, closingPrincipalSum int64
	cycleDaysBig := big.NewInt(int64(cfg.CycleDays))

	for i, b := range liveBuckets {
		adbRat := new(big.Rat).SetFrac(sumDaily[i], cycleDaysBig)
		adbMinor, err := RoundRatToInt64(adbRat, mode)
		if err != nil {
			return nil, err
		}

		graceHere := false
		if b.Type == BucketPurchases && purchaseGraceActive {
			graceHere = true
		}

		var interestMinor int64
		if !graceHere && b.AnnualRateBps > 0 && sumDaily[i].Sign() > 0 {
			// Exact ADB * (APR / (10000 * DaysInYear)) * CycleDays
			dprRat := big.NewRat(b.AnnualRateBps, int64(10000)*int64(daysInYear))
			intRat := new(big.Rat).Mul(adbRat, dprRat)
			intRat.Mul(intRat, new(big.Rat).SetInt(cycleDaysBig))
			interestMinor, err = RoundRatToInt64(intRat, mode)
			if err != nil {
				return nil, err
			}
		}

		totalInterest += interestMinor
		closingPrincipalSum += b.OpeningBalanceMinor

		summaries[i] = RevolvingBucketSummary{
			Type:                     b.Type,
			AnnualRateBps:            b.AnnualRateBps,
			OpeningBalanceMinor:      initialBalances[i],
			NewChargesMinor:          newCharges[i],
			PaymentsAppliedMinor:     paymentsApplied[i],
			AverageDailyBalanceMinor: adbMinor,
			GraceApplied:             graceHere,
			InterestChargedMinor:     interestMinor,
			ClosingPrincipalMinor:    b.OpeningBalanceMinor,
			ClosingTotalMinor:        b.OpeningBalanceMinor + interestMinor,
		}
	}

	// Capped Late Fee (12 CFR 1026.52(b): capped at LateFeeCapMinor and never exceeding missed minimum payment)
	var lateFee int64
	if cfg.PriorMinPaymentDueMinor > 0 && paidByDueDate < cfg.PriorMinPaymentDueMinor && cfg.LateFeeMinor > 0 {
		lateFee = cfg.LateFeeMinor
		if cfg.LateFeeCapMinor > 0 && lateFee > cfg.LateFeeCapMinor {
			lateFee = cfg.LateFeeCapMinor
		}
		missedMin := cfg.PriorMinPaymentDueMinor - paidByDueDate
		if lateFee > missedMin {
			lateFee = missedMin
		}
	}

	// Capped Over-Limit Fee (requires consumer opt-in per CARD Act 12 CFR 1026.56 and capped by excess over limit)
	var overLimitFee int64
	if cfg.OptedInOverLimitFee && cfg.CreditLimitMinor > 0 && peakTotalBalance > cfg.CreditLimitMinor && cfg.OverLimitFeeMinor > 0 {
		overLimitFee = cfg.OverLimitFeeMinor
		if cfg.OverLimitFeeCapMinor > 0 && overLimitFee > cfg.OverLimitFeeCapMinor {
			overLimitFee = cfg.OverLimitFeeCapMinor
		}
		overExcess := peakTotalBalance - cfg.CreditLimitMinor
		if overLimitFee > overExcess {
			overLimitFee = overExcess
		}
	}

	totalFees := lateFee + overLimitFee
	closingBalance := closingPrincipalSum + totalInterest + totalFees - totalUnappliedCredit
	if closingBalance < 0 {
		closingBalance = 0
	}

	// Minimum payment rule: min(closingBalance, max(floor, pctPrincipal + interest + fees))
	var minDue int64
	if closingBalance > 0 {
		pctRat := new(big.Rat).SetFrac(
			new(big.Int).Mul(big.NewInt(closingPrincipalSum), big.NewInt(cfg.MinPaymentPrincipalBps)),
			big.NewInt(10000),
		)
		pctMinor, err := RoundRatToInt64(pctRat, mode)
		if err != nil {
			return nil, err
		}
		formulaMin := pctMinor + totalInterest + totalFees
		if cfg.MinPaymentFloorMinor > formulaMin {
			formulaMin = cfg.MinPaymentFloorMinor
		}
		if formulaMin > closingBalance {
			minDue = closingBalance
		} else {
			minDue = formulaMin
		}
	}

	return &RevolvingCycleStatement{
		Currency:                  cur,
		CycleDays:                 cfg.CycleDays,
		DaysInYear:                daysInYear,
		PurchaseGracePeriodActive: purchaseGraceActive,
		Buckets:                   summaries,
		PaymentAllocations:        allocations,
		TotalPaymentsMinor:        totalPayments,
		TotalInterestMinor:        totalInterest,
		LateFeeAssessedMinor:      lateFee,
		OverLimitFeeAssessedMinor: overLimitFee,
		TotalFeesMinor:            totalFees,
		UnappliedCreditMinor:      totalUnappliedCredit,
		StatementClosingMinor:     closingBalance,
		MinimumPaymentDueMinor:    minDue,
		NextCycleGraceEligible:    closingBalance == 0,
	}, nil
}

func initialBalancesSum(vals []int64) int64 {
	var s int64
	for _, v := range vals {
		s += v
	}
	return s
}

// ============================================================================
// Product C — Interest-Only, Balloon & ARM Schedules + Double-Entry Postings
// ============================================================================

// InterestOnlyLoanSpec configures an initial Interest-Only (IO) period followed by recast P&I amortization.
type InterestOnlyLoanSpec struct {
	LoanID              string             `json:"loan_id"`
	Currency            string             `json:"currency"`
	PrincipalMinor      int64              `json:"principal_minor"`
	AnnualRateBps       int64              `json:"annual_rate_bps"`
	InterestOnlyPeriods int                `json:"interest_only_periods"`
	TotalTermPeriods    int                `json:"total_term_periods"`
	PeriodsPerYear      int                `json:"periods_per_year,omitempty"`
	OriginationDate     time.Time          `json:"origination_date"`
	DayCount            DayCountConvention `json:"day_count,omitempty"`
	Rounding            RoundingMode       `json:"rounding,omitempty"`
}

// GenerateInterestOnlySchedule builds an IO schedule over InterestOnlyPeriods and recasts P&I over remaining periods.
func GenerateInterestOnlySchedule(spec InterestOnlyLoanSpec) (*AmortizationSchedule, error) {
	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	if cur == "" {
		cur = "USD"
	}
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}
	if spec.PrincipalMinor <= 0 || spec.AnnualRateBps < 0 || spec.InterestOnlyPeriods < 1 ||
		spec.TotalTermPeriods <= spec.InterestOnlyPeriods {
		return nil, ErrInvalidLoanSpec
	}
	ppy := spec.PeriodsPerYear
	if ppy <= 0 {
		ppy = 12
	}
	dc := spec.DayCount
	if dc == "" {
		dc = DayCount30_360US
	}
	mode := normalizeRoundingMode(spec.Rounding)
	origDate := normalizeDateUTC(spec.OriginationDate)
	if spec.OriginationDate.IsZero() {
		origDate = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	anchorDay := origDate.Day()

	amortPeriods := spec.TotalTermPeriods - spec.InterestOnlyPeriods
	recastPayment, err := computeLevelPaymentMinor(spec.PrincipalMinor, spec.AnnualRateBps, ppy, amortPeriods, mode)
	if err != nil {
		return nil, err
	}

	bal := spec.PrincipalMinor
	prevDate := origDate
	installments := make([]AmortizationInstallment, 0, spec.TotalTermPeriods)
	var sumInt, sumPrin, sumPay, finalPenny int64

	for period := 1; period <= spec.TotalTermPeriods; period++ {
		dueDate := advancePeriodDate(origDate, anchorDay, ppy, period)
		intMinor, actDays, err := computeAccruedInterestMinor(bal, spec.AnnualRateBps, prevDate, dueDate, dc, mode)
		if err != nil {
			return nil, err
		}

		var schedPrin, pennyAdj int64
		if period <= spec.InterestOnlyPeriods {
			schedPrin = 0
		} else if period == spec.TotalTermPeriods {
			schedPrin = bal
			pennyAdj = bal - (recastPayment - intMinor)
			finalPenny = pennyAdj
		} else {
			pay := recastPayment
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
			PeriodNumber:              period,
			AccrualStartDate:          prevDate,
			DueDate:                   dueDate,
			AccrualDays:               actDays,
			AppliedRateBps:            spec.AnnualRateBps,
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
		LoanID:                    spec.LoanID,
		Currency:                  cur,
		OriginalPrincipalMinor:    spec.PrincipalMinor,
		ContractualPaymentMinor:   recastPayment,
		Installments:              installments,
		TotalInterestMinor:        sumInt,
		TotalScheduledPrinMinor:   sumPrin,
		TotalPrincipalPaidMinor:   sumPrin,
		TotalPaymentsMinor:        sumPay,
		FinalPennyAdjustmentMinor: finalPenny,
		PrincipalExactConserved:   sumPrin == spec.PrincipalMinor && bal == 0,
	}, nil
}

// BalloonLoanSpec configures a loan amortized over AmortizationPeriods with a balloon due at MaturityPeriods.
type BalloonLoanSpec struct {
	LoanID              string             `json:"loan_id"`
	Currency            string             `json:"currency"`
	PrincipalMinor      int64              `json:"principal_minor"`
	AnnualRateBps       int64              `json:"annual_rate_bps"`
	AmortizationPeriods int                `json:"amortization_periods"`
	MaturityPeriods     int                `json:"maturity_periods"`
	PeriodsPerYear      int                `json:"periods_per_year,omitempty"`
	OriginationDate     time.Time          `json:"origination_date"`
	DayCount            DayCountConvention `json:"day_count,omitempty"`
	Rounding            RoundingMode       `json:"rounding,omitempty"`
}

// GenerateBalloonSchedule generates an N_amort-based periodic schedule with full balloon principal payoff at N_maturity.
func GenerateBalloonSchedule(spec BalloonLoanSpec) (*AmortizationSchedule, error) {
	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	if cur == "" {
		cur = "USD"
	}
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}
	if spec.PrincipalMinor <= 0 || spec.AnnualRateBps < 0 || spec.MaturityPeriods < 1 ||
		spec.AmortizationPeriods <= spec.MaturityPeriods {
		return nil, ErrInvalidLoanSpec
	}
	ppy := spec.PeriodsPerYear
	if ppy <= 0 {
		ppy = 12
	}
	dc := spec.DayCount
	if dc == "" {
		dc = DayCount30_360US
	}
	mode := normalizeRoundingMode(spec.Rounding)
	origDate := normalizeDateUTC(spec.OriginationDate)
	if spec.OriginationDate.IsZero() {
		origDate = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	anchorDay := origDate.Day()

	periodicPay, err := computeLevelPaymentMinor(spec.PrincipalMinor, spec.AnnualRateBps, ppy, spec.AmortizationPeriods, mode)
	if err != nil {
		return nil, err
	}

	bal := spec.PrincipalMinor
	prevDate := origDate
	installments := make([]AmortizationInstallment, 0, spec.MaturityPeriods)
	var sumInt, sumPrin, sumPay int64

	for period := 1; period <= spec.MaturityPeriods; period++ {
		dueDate := advancePeriodDate(origDate, anchorDay, ppy, period)
		intMinor, actDays, err := computeAccruedInterestMinor(bal, spec.AnnualRateBps, prevDate, dueDate, dc, mode)
		if err != nil {
			return nil, err
		}
		var schedPrin int64
		if period == spec.MaturityPeriods {
			schedPrin = bal
		} else {
			pay := periodicPay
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
			PeriodNumber:            period,
			AccrualStartDate:        prevDate,
			DueDate:                 dueDate,
			AccrualDays:             actDays,
			AppliedRateBps:          spec.AnnualRateBps,
			BeginningBalanceMinor:   bal,
			InterestMinor:           intMinor,
			ScheduledPrincipalMinor: schedPrin,
			TotalPaymentMinor:       totPay,
			EndingBalanceMinor:      endBal,
		})
		sumInt += intMinor
		sumPrin += schedPrin
		sumPay += totPay
		bal = endBal
		prevDate = dueDate
	}

	return &AmortizationSchedule{
		LoanID:                  spec.LoanID,
		Currency:                cur,
		OriginalPrincipalMinor:  spec.PrincipalMinor,
		ContractualPaymentMinor: periodicPay,
		Installments:            installments,
		TotalInterestMinor:      sumInt,
		TotalScheduledPrinMinor: sumPrin,
		TotalPrincipalPaidMinor: sumPrin,
		TotalPaymentsMinor:      sumPay,
		PrincipalExactConserved: sumPrin == spec.PrincipalMinor && bal == 0,
	}, nil
}

// ARMLoanSpec configures an Adjustable-Rate Mortgage (ARM) with index path, margin, caps/floor, and payment recasting.
// LifetimeCapBps specifies the maximum increase above InitialRateBps (ceiling == InitialRateBps + LifetimeCapBps).
type ARMLoanSpec struct {
	LoanID                string             `json:"loan_id"`
	Currency              string             `json:"currency"`
	PrincipalMinor        int64              `json:"principal_minor"`
	InitialRateBps        int64              `json:"initial_rate_bps"`
	MarginBps             int64              `json:"margin_bps"`
	IndexPathBps          []int64            `json:"index_path_bps"`
	FixedPeriods          int                `json:"fixed_periods"`
	ResetFrequencyPeriods int                `json:"reset_frequency_periods"`
	TotalTermPeriods      int                `json:"total_term_periods"`
	InitialCapBps         int64              `json:"initial_cap_bps"`
	PeriodicCapBps        int64              `json:"periodic_cap_bps"`
	LifetimeCapBps        int64              `json:"lifetime_cap_bps"`
	FloorBps              int64              `json:"floor_bps"`
	PeriodsPerYear        int                `json:"periods_per_year,omitempty"`
	OriginationDate       time.Time          `json:"origination_date"`
	DayCount              DayCountConvention `json:"day_count,omitempty"`
	Rounding              RoundingMode       `json:"rounding,omitempty"`
}

// GenerateARMSchedule generates an adjustable-rate loan schedule, applying InitialCapBps, PeriodicCapBps,
// LifetimeCapBps, and FloorBps and recasting level P&I at every rate-reset boundary.
func GenerateARMSchedule(spec ARMLoanSpec) (*AmortizationSchedule, error) {
	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	if cur == "" {
		cur = "USD"
	}
	if _, err := CurrencyScale(cur); err != nil {
		return nil, err
	}
	if spec.PrincipalMinor <= 0 || spec.InitialRateBps < 0 || spec.MarginBps < 0 ||
		spec.FixedPeriods < 1 || spec.ResetFrequencyPeriods < 1 || spec.TotalTermPeriods < spec.FixedPeriods ||
		spec.InitialCapBps < 0 || spec.PeriodicCapBps < 0 || spec.LifetimeCapBps < 0 || spec.FloorBps < 0 {
		return nil, ErrInvalidLoanSpec
	}
	ppy := spec.PeriodsPerYear
	if ppy <= 0 {
		ppy = 12
	}
	dc := spec.DayCount
	if dc == "" {
		dc = DayCount30_360US
	}
	mode := normalizeRoundingMode(spec.Rounding)
	origDate := normalizeDateUTC(spec.OriginationDate)
	if spec.OriginationDate.IsZero() {
		origDate = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	anchorDay := origDate.Day()

	curRateBps := spec.InitialRateBps
	curPayment, err := computeLevelPaymentMinor(spec.PrincipalMinor, curRateBps, ppy, spec.TotalTermPeriods, mode)
	if err != nil {
		return nil, err
	}
	initPayment := curPayment

	lifetimeCeiling := int64(-1)
	if spec.LifetimeCapBps > 0 {
		lifetimeCeiling = spec.InitialRateBps + spec.LifetimeCapBps
	}

	bal := spec.PrincipalMinor
	prevDate := origDate
	installments := make([]AmortizationInstallment, 0, spec.TotalTermPeriods)
	var sumInt, sumPrin, sumPay, finalPenny int64
	resetCount := 0

	for period := 1; period <= spec.TotalTermPeriods && bal > 0; period++ {
		if period > spec.FixedPeriods && (period-spec.FixedPeriods-1)%spec.ResetFrequencyPeriods == 0 {
			idxVal := int64(0)
			if len(spec.IndexPathBps) > 0 {
				if resetCount < len(spec.IndexPathBps) {
					idxVal = spec.IndexPathBps[resetCount]
				} else {
					idxVal = spec.IndexPathBps[len(spec.IndexPathBps)-1]
				}
			}
			targetRate := idxVal + spec.MarginBps

			capDelta := spec.PeriodicCapBps
			if resetCount == 0 && spec.InitialCapBps > 0 {
				capDelta = spec.InitialCapBps
			}
			if capDelta > 0 {
				if targetRate > curRateBps+capDelta {
					targetRate = curRateBps + capDelta
				}
				if targetRate < curRateBps-capDelta {
					targetRate = curRateBps - capDelta
				}
			}
			if lifetimeCeiling >= 0 && targetRate > lifetimeCeiling {
				targetRate = lifetimeCeiling
			}
			if targetRate < spec.FloorBps {
				targetRate = spec.FloorBps
			}
			if targetRate < 0 {
				targetRate = 0
			}
			curRateBps = targetRate
			remPeriods := spec.TotalTermPeriods - period + 1
			curPayment, err = computeLevelPaymentMinor(bal, curRateBps, ppy, remPeriods, mode)
			if err != nil {
				return nil, err
			}
			resetCount++
		}

		dueDate := advancePeriodDate(origDate, anchorDay, ppy, period)
		intMinor, actDays, err := computeAccruedInterestMinor(bal, curRateBps, prevDate, dueDate, dc, mode)
		if err != nil {
			return nil, err
		}

		var schedPrin, pennyAdj int64
		if period == spec.TotalTermPeriods {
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
			PeriodNumber:              period,
			AccrualStartDate:          prevDate,
			DueDate:                   dueDate,
			AccrualDays:               actDays,
			AppliedRateBps:            curRateBps,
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
		LoanID:                    spec.LoanID,
		Currency:                  cur,
		OriginalPrincipalMinor:    spec.PrincipalMinor,
		ContractualPaymentMinor:   initPayment,
		Installments:              installments,
		TotalInterestMinor:        sumInt,
		TotalScheduledPrinMinor:   sumPrin,
		TotalPrincipalPaidMinor:   sumPrin,
		TotalPaymentsMinor:        sumPay,
		FinalPennyAdjustmentMinor: finalPenny,
		PrincipalExactConserved:   sumPrin == spec.PrincipalMinor && bal == 0,
	}, nil
}

// ============================================================================
// Double-Entry Loan Servicing Ledger Postings
// ============================================================================

// LoanLedgerAccounts maps loan-servicing subledger roles onto Chart-of-Accounts IDs.
type LoanLedgerAccounts struct {
	Currency                  string `json:"currency"`
	CashAccountID             string `json:"cash_account_id"`               // Asset
	LoanPrincipalAccountID    string `json:"loan_principal_account_id"`     // Asset
	AccruedInterestAccountID  string `json:"accrued_interest_account_id"`   // Asset
	FeeReceivableAccountID    string `json:"fee_receivable_account_id"`     // Asset (or leave empty to credit FeeIncomeAccountID directly)
	InterestIncomeAccountID   string `json:"interest_income_account_id"`    // Revenue
	FeeIncomeAccountID        string `json:"fee_income_account_id"`         // Revenue
	UnamortizedFeeAccountID   string `json:"unamortized_fee_account_id"`    // ContraAsset or Liability (optional)
	EscrowOverpaymentAccountID string `json:"escrow_overpayment_account_id"` // Liability
}

// LoanDisbursementRequest configures a loan origination double-entry journal posting.
type LoanDisbursementRequest struct {
	TxID                        string    `json:"tx_id"`
	IdempotencyKey              string    `json:"idempotency_key,omitempty"`
	LoanID                      string    `json:"loan_id"`
	PrincipalMinor              int64     `json:"principal_minor"`
	OriginationFeeWithheldMinor int64     `json:"origination_fee_withheld_minor,omitempty"`
	PostedAt                    time.Time `json:"posted_at,omitempty"`
}

// PostLoanDisbursement records loan origination (`Dr LoanPrincipal` / `Cr Cash` + optional `Cr UnamortizedFee` or `FeeIncome`).
func (e *Engine) PostLoanDisbursement(accts LoanLedgerAccounts, req LoanDisbursementRequest) (Transaction, error) {
	if req.PrincipalMinor <= 0 || req.OriginationFeeWithheldMinor < 0 || req.OriginationFeeWithheldMinor >= req.PrincipalMinor {
		return Transaction{}, ErrInvalidLoanSpec
	}
	cur := strings.ToUpper(strings.TrimSpace(accts.Currency))
	if cur == "" {
		cur = "USD"
	}
	netCash := req.PrincipalMinor - req.OriginationFeeWithheldMinor
	postings := []Posting{
		{
			AccountID:   accts.LoanPrincipalAccountID,
			Type:        EntryDebit,
			AmountCents: req.PrincipalMinor,
			Currency:    cur,
			Memo:        "loan principal originated " + req.LoanID,
		},
		{
			AccountID:   accts.CashAccountID,
			Type:        EntryCredit,
			AmountCents: netCash,
			Currency:    cur,
			Memo:        "net cash disbursed " + req.LoanID,
		},
	}
	if req.OriginationFeeWithheldMinor > 0 {
		feeTarget := strings.TrimSpace(accts.UnamortizedFeeAccountID)
		if feeTarget == "" {
			feeTarget = accts.FeeIncomeAccountID
		}
		postings = append(postings, Posting{
			AccountID:   feeTarget,
			Type:        EntryCredit,
			AmountCents: req.OriginationFeeWithheldMinor,
			Currency:    cur,
			Memo:        "withheld origination fee " + req.LoanID,
		})
	}
	return e.CommitTransaction(Transaction{
		TxID:           req.TxID,
		IdempotencyKey: req.IdempotencyKey,
		Description:    "loan disbursement " + req.LoanID,
		Postings:       postings,
		Timestamp:      req.PostedAt,
	})
}

// PostInterestAccrual posts periodic accrued interest (`Dr AccruedInterest` / `Cr InterestIncome`).
func (e *Engine) PostInterestAccrual(accts LoanLedgerAccounts, txID, idempotencyKey, loanID string, interestMinor int64, postedAt time.Time) (Transaction, error) {
	if interestMinor <= 0 {
		return Transaction{}, ErrInvalidLoanSpec
	}
	cur := strings.ToUpper(strings.TrimSpace(accts.Currency))
	if cur == "" {
		cur = "USD"
	}
	return e.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: idempotencyKey,
		Description:    "loan interest accrual " + loanID,
		Timestamp:      postedAt,
		Postings: []Posting{
			{
				AccountID:   accts.AccruedInterestAccountID,
				Type:        EntryDebit,
				AmountCents: interestMinor,
				Currency:    cur,
				Memo:        "accrued interest receivable " + loanID,
			},
			{
				AccountID:   accts.InterestIncomeAccountID,
				Type:        EntryCredit,
				AmountCents: interestMinor,
				Currency:    cur,
				Memo:        "interest income earned " + loanID,
			},
		},
	})
}

// LoanPaymentWaterfallRequest configures borrower payment allocation across Fees -> Accrued Interest -> Principal -> Escrow/Overpayment.
type LoanPaymentWaterfallRequest struct {
	TxID                    string    `json:"tx_id"`
	IdempotencyKey          string    `json:"idempotency_key,omitempty"`
	ExternalRef             string    `json:"external_ref,omitempty"`
	LoanID                  string    `json:"loan_id"`
	PaymentMinor            int64     `json:"payment_minor"`
	FeesDueMinor            int64     `json:"fees_due_minor"`
	AccruedInterestDueMinor int64     `json:"accrued_interest_due_minor"`
	PrincipalBalanceMinor   int64     `json:"principal_balance_minor"`
	PostedAt                time.Time `json:"posted_at,omitempty"`
}

// LoanPaymentWaterfallReceipt reports the exact minor-unit waterfall split and committed double-entry Transaction.
type LoanPaymentWaterfallReceipt struct {
	LoanID                       string      `json:"loan_id"`
	PaymentMinor                 int64       `json:"payment_minor"`
	AppliedFeesMinor             int64       `json:"applied_fees_minor"`
	AppliedInterestMinor         int64       `json:"applied_interest_minor"`
	AppliedPrincipalMinor        int64       `json:"applied_principal_minor"`
	AppliedEscrowOverpayMinor    int64       `json:"applied_escrow_overpayment_minor"`
	Transaction                  Transaction `json:"transaction"`
}

// PostLoanPaymentWaterfall allocates req.PaymentMinor strictly across Fees -> Accrued Interest -> Principal -> Escrow/Overpayment
// and commits a single atomic balanced double-entry Transaction.
func (e *Engine) PostLoanPaymentWaterfall(accts LoanLedgerAccounts, req LoanPaymentWaterfallRequest) (*LoanPaymentWaterfallReceipt, error) {
	if req.PaymentMinor <= 0 || req.FeesDueMinor < 0 || req.AccruedInterestDueMinor < 0 || req.PrincipalBalanceMinor < 0 {
		return nil, ErrInvalidLoanSpec
	}
	cur := strings.ToUpper(strings.TrimSpace(accts.Currency))
	if cur == "" {
		cur = "USD"
	}

	rem := req.PaymentMinor

	allocFees := rem
	if allocFees > req.FeesDueMinor {
		allocFees = req.FeesDueMinor
	}
	rem -= allocFees

	allocInt := rem
	if allocInt > req.AccruedInterestDueMinor {
		allocInt = req.AccruedInterestDueMinor
	}
	rem -= allocInt

	allocPrin := rem
	if allocPrin > req.PrincipalBalanceMinor {
		allocPrin = req.PrincipalBalanceMinor
	}
	rem -= allocPrin

	allocOverpay := rem

	postings := []Posting{
		{
			AccountID:   accts.CashAccountID,
			Type:        EntryDebit,
			AmountCents: req.PaymentMinor,
			Currency:    cur,
			Memo:        "borrower payment received " + req.LoanID,
		},
	}
	if allocFees > 0 {
		feeCreditAcc := strings.TrimSpace(accts.FeeReceivableAccountID)
		if feeCreditAcc == "" {
			feeCreditAcc = accts.FeeIncomeAccountID
		}
		postings = append(postings, Posting{
			AccountID:   feeCreditAcc,
			Type:        EntryCredit,
			AmountCents: allocFees,
			Currency:    cur,
			Memo:        "waterfall fee allocation " + req.LoanID,
		})
	}
	if allocInt > 0 {
		postings = append(postings, Posting{
			AccountID:   accts.AccruedInterestAccountID,
			Type:        EntryCredit,
			AmountCents: allocInt,
			Currency:    cur,
			Memo:        "waterfall accrued interest allocation " + req.LoanID,
		})
	}
	if allocPrin > 0 {
		postings = append(postings, Posting{
			AccountID:   accts.LoanPrincipalAccountID,
			Type:        EntryCredit,
			AmountCents: allocPrin,
			Currency:    cur,
			Memo:        "waterfall principal reduction " + req.LoanID,
		})
	}
	if allocOverpay > 0 {
		postings = append(postings, Posting{
			AccountID:   accts.EscrowOverpaymentAccountID,
			Type:        EntryCredit,
			AmountCents: allocOverpay,
			Currency:    cur,
			Memo:        "waterfall escrow/overpayment credit " + req.LoanID,
		})
	}

	tx, err := e.CommitTransaction(Transaction{
		TxID:           req.TxID,
		IdempotencyKey: req.IdempotencyKey,
		ExternalRef:    req.ExternalRef,
		Description:    "loan payment waterfall " + req.LoanID,
		Postings:       postings,
		Timestamp:      req.PostedAt,
	})
	if err != nil {
		return nil, err
	}

	return &LoanPaymentWaterfallReceipt{
		LoanID:                    req.LoanID,
		PaymentMinor:              req.PaymentMinor,
		AppliedFeesMinor:          allocFees,
		AppliedInterestMinor:      allocInt,
		AppliedPrincipalMinor:     allocPrin,
		AppliedEscrowOverpayMinor: allocOverpay,
		Transaction:               tx,
	}, nil
}

// PostLoanReversal reverses a previously committed loan-servicing transaction (such as an NSF/returned payment)
// via an immutable contra-entry and prevents double-reversal.
func (e *Engine) PostLoanReversal(originalTxID, reversalTxID, reason string, postedAt time.Time) (Transaction, error) {
	return e.ReverseTransaction(originalTxID, reversalTxID, reason, postedAt)
}
