package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidIRRBBInput indicates malformed currency, Tier 1 capital, bucket, or cashflow parameters in ComputeIRRBBStandardized.
	ErrInvalidIRRBBInput = errors.New("ledger: invalid Basel III SRP31 IRRBB standardized input")
	// ErrInvalidBaselLCRInput indicates malformed HQLA tiers, haircuts, run-off/inflow rates, or negative balances in ComputeBaselLCR.
	ErrInvalidBaselLCRInput = errors.New("ledger: invalid Basel III BCP40/LCR30 Liquidity Coverage Ratio input")
	// ErrInvalidBaselNSFRInput indicates malformed ASF/RSF tiers, factor bps, or negative carrying amounts in ComputeBaselNSFR.
	ErrInvalidBaselNSFRInput = errors.New("ledger: invalid Basel III NSF30 Net Stable Funding Ratio input")
	// ErrInvalidPacs009V10 indicates a schema, namespace, BICFI, UETR, IBAN, currency-scale, or settlement validation failure on pacs.009.001.10.
	ErrInvalidPacs009V10 = errors.New("ledger: invalid ISO 20022 pacs.009.001.10 FI credit transfer")
)

// ============================================================================
// 1. Basel III SRP31 Standardized Interest Rate Risk in the Banking Book (IRRBB)
// ============================================================================

// IRRBBTimeBucket enumerates the 19 BCBS SRP31.48 standardized repricing maturity time-buckets.
type IRRBBTimeBucket string

const (
	IRRBBBucketOvernight IRRBBTimeBucket = "OVERNIGHT" // (0, 1D], midpoint 0.0028Y
	IRRBBBucket1M        IRRBBTimeBucket = "1M"        // (1D, 1M], midpoint 0.0417Y
	IRRBBBucket1MTo3M    IRRBBTimeBucket = "1M_3M"     // (1M, 3M], midpoint 0.1667Y
	IRRBBBucket3MTo6M    IRRBBTimeBucket = "3M_6M"     // (3M, 6M], midpoint 0.375Y
	IRRBBBucket6MTo9M    IRRBBTimeBucket = "6M_9M"     // (6M, 9M], midpoint 0.625Y
	IRRBBBucket9MTo1Y    IRRBBTimeBucket = "9M_1Y"     // (9M, 1Y], midpoint 0.875Y
	IRRBBBucket1YTo1_5Y  IRRBBTimeBucket = "1Y_1.5Y"   // (1Y, 1.5Y], midpoint 1.25Y
	IRRBBBucket1_5YTo2Y  IRRBBTimeBucket = "1.5Y_2Y"   // (1.5Y, 2Y], midpoint 1.75Y
	IRRBBBucket2YTo3Y    IRRBBTimeBucket = "2Y_3Y"     // (2Y, 3Y], midpoint 2.5Y
	IRRBBBucket3YTo4Y    IRRBBTimeBucket = "3Y_4Y"     // (3Y, 4Y], midpoint 3.5Y
	IRRBBBucket4YTo5Y    IRRBBTimeBucket = "4Y_5Y"     // (4Y, 5Y], midpoint 4.5Y
	IRRBBBucket5YTo6Y    IRRBBTimeBucket = "5Y_6Y"     // (5Y, 6Y], midpoint 5.5Y
	IRRBBBucket6YTo7Y    IRRBBTimeBucket = "6Y_7Y"     // (6Y, 7Y], midpoint 6.5Y
	IRRBBBucket7YTo8Y    IRRBBTimeBucket = "7Y_8Y"     // (7Y, 8Y], midpoint 7.5Y
	IRRBBBucket8YTo9Y    IRRBBTimeBucket = "8Y_9Y"     // (8Y, 9Y], midpoint 8.5Y
	IRRBBBucket9YTo10Y   IRRBBTimeBucket = "9Y_10Y"    // (9Y, 10Y], midpoint 9.5Y
	IRRBBBucket10YTo15Y  IRRBBTimeBucket = "10Y_15Y"   // (10Y, 15Y], midpoint 12.5Y
	IRRBBBucket15YTo20Y  IRRBBTimeBucket = "15Y_20Y"   // (15Y, 20Y], midpoint 17.5Y
	IRRBBBucketGT20Y     IRRBBTimeBucket = ">20Y"      // >20Y, midpoint 25.0Y
)

// IRRBBShockScenario enumerates the 6 BCBS SRP31.92 standardized interest-rate shock scenarios.
type IRRBBShockScenario string

const (
	IRRBBShockParallelUp     IRRBBShockScenario = "PARALLEL_UP"
	IRRBBShockParallelDown   IRRBBShockScenario = "PARALLEL_DOWN"
	IRRBBShockSteepener      IRRBBShockScenario = "STEEPENER"
	IRRBBShockFlattener      IRRBBShockScenario = "FLATTENER"
	IRRBBShockShortRatesUp   IRRBBShockScenario = "SHORT_RATES_UP"
	IRRBBShockShortRatesDown IRRBBShockScenario = "SHORT_RATES_DOWN"

	// IRRBBOutlierThresholdBps is the BCBS SRP31.108 supervisory outlier threshold: 15.00% (1,500 bps) of Tier 1 capital.
	IRRBBOutlierThresholdBps int64 = 1500
)

type srp31BucketSpec struct {
	bucket      IRRBBTimeBucket
	midpointNum int64
	midpointDen int64
	midpointStr string
	niiEligible bool // true iff midpoint <= 1.0Y (buckets 1..6)
}

var srp31CanonicalBuckets = [19]srp31BucketSpec{
	{IRRBBBucketOvernight, 28, 10_000, "0.0028", true},
	{IRRBBBucket1M, 417, 10_000, "0.0417", true},
	{IRRBBBucket1MTo3M, 1667, 10_000, "0.1667", true},
	{IRRBBBucket3MTo6M, 3, 8, "0.3750", true},
	{IRRBBBucket6MTo9M, 5, 8, "0.6250", true},
	{IRRBBBucket9MTo1Y, 7, 8, "0.8750", true},
	{IRRBBBucket1YTo1_5Y, 5, 4, "1.2500", false},
	{IRRBBBucket1_5YTo2Y, 7, 4, "1.7500", false},
	{IRRBBBucket2YTo3Y, 5, 2, "2.5000", false},
	{IRRBBBucket3YTo4Y, 7, 2, "3.5000", false},
	{IRRBBBucket4YTo5Y, 9, 2, "4.5000", false},
	{IRRBBBucket5YTo6Y, 11, 2, "5.5000", false},
	{IRRBBBucket6YTo7Y, 13, 2, "6.5000", false},
	{IRRBBBucket7YTo8Y, 15, 2, "7.5000", false},
	{IRRBBBucket8YTo9Y, 17, 2, "8.5000", false},
	{IRRBBBucket9YTo10Y, 19, 2, "9.5000", false},
	{IRRBBBucket10YTo15Y, 25, 2, "12.5000", false},
	{IRRBBBucket15YTo20Y, 35, 2, "17.5000", false},
	{IRRBBBucketGT20Y, 25, 1, "25.0000", false},
}

var srp31CanonicalScenarios = [6]IRRBBShockScenario{
	IRRBBShockParallelUp,
	IRRBBShockParallelDown,
	IRRBBShockSteepener,
	IRRBBShockFlattener,
	IRRBBShockShortRatesUp,
	IRRBBShockShortRatesDown,
}

// IRRBBAllTimeBuckets returns a copy of all 19 BCBS SRP31.48 maturity time-buckets in ascending tenor order.
func IRRBBAllTimeBuckets() []IRRBBTimeBucket {
	out := make([]IRRBBTimeBucket, len(srp31CanonicalBuckets))
	for i, sp := range srp31CanonicalBuckets {
		out[i] = sp.bucket
	}
	return out
}

// IRRBBAllShockScenarios returns all 6 BCBS SRP31.92 standardized interest-rate shock scenarios.
func IRRBBAllShockScenarios() []IRRBBShockScenario {
	out := make([]IRRBBShockScenario, len(srp31CanonicalScenarios))
	copy(out, srp31CanonicalScenarios[:])
	return out
}

// SlotMaturityDaysToIRRBBBucket maps an integer repricing maturity in days (> 0) into its BCBS SRP31 19-bucket slot.
func SlotMaturityDaysToIRRBBBucket(days int64) IRRBBTimeBucket {
	switch {
	case days <= 1:
		return IRRBBBucketOvernight
	case days <= 30:
		return IRRBBBucket1M
	case days <= 91:
		return IRRBBBucket1MTo3M
	case days <= 182:
		return IRRBBBucket3MTo6M
	case days <= 273:
		return IRRBBBucket6MTo9M
	case days <= 365:
		return IRRBBBucket9MTo1Y
	case days <= 548:
		return IRRBBBucket1YTo1_5Y
	case days <= 730:
		return IRRBBBucket1_5YTo2Y
	case days <= 1095:
		return IRRBBBucket2YTo3Y
	case days <= 1460:
		return IRRBBBucket3YTo4Y
	case days <= 1825:
		return IRRBBBucket4YTo5Y
	case days <= 2190:
		return IRRBBBucket5YTo6Y
	case days <= 2555:
		return IRRBBBucket6YTo7Y
	case days <= 2920:
		return IRRBBBucket7YTo8Y
	case days <= 3285:
		return IRRBBBucket8YTo9Y
	case days <= 3650:
		return IRRBBBucket9YTo10Y
	case days <= 5475:
		return IRRBBBucket10Y_15YAlias()
	case days <= 7300:
		return IRRBBBucket15YTo20Y
	default:
		return IRRBBBucketGT20Y
	}
}

func IRRBBBucket10Y_15YAlias() IRRBBTimeBucket {
	return IRRBBBucket10YTo15Y
}

func resolveSRP31BucketIndex(raw IRRBBTimeBucket, maturityDays int64) (int, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	if s == "" {
		if maturityDays <= 0 {
			return -1, fmt.Errorf("%w: either bucket or maturity_days > 0 must be specified", ErrInvalidIRRBBInput)
		}
		s = string(SlotMaturityDaysToIRRBBBucket(maturityDays))
	}
	switch s {
	case "OVERNIGHT", "O/N", "ON", "1D":
		return 0, nil
	case "1M", "GT_ON_TO_1M", "ON_1M":
		return 1, nil
	case "1M_3M", "1M_TO_3M", "3M":
		return 2, nil
	case "3M_6M", "3M_TO_6M", "6M":
		return 3, nil
	case "6M_9M", "6M_TO_9M", "9M":
		return 4, nil
	case "9M_1Y", "9M_TO_1Y", "1Y":
		return 5, nil
	case "1Y_1.5Y", "1Y_TO_1.5Y", "1Y_1_5Y", "1.5Y":
		return 6, nil
	case "1.5Y_2Y", "1.5Y_TO_2Y", "1_5Y_2Y", "2Y":
		return 7, nil
	case "2Y_3Y", "2Y_TO_3Y", "3Y":
		return 8, nil
	case "3Y_4Y", "3Y_TO_4Y", "4Y":
		return 9, nil
	case "4Y_5Y", "4Y_TO_5Y", "5Y":
		return 10, nil
	case "5Y_6Y", "5Y_TO_6Y", "6Y":
		return 11, nil
	case "6Y_7Y", "6Y_TO_7Y", "7Y":
		return 12, nil
	case "7Y_8Y", "7Y_TO_8Y", "8Y":
		return 13, nil
	case "8Y_9Y", "8Y_TO_9Y", "9Y":
		return 14, nil
	case "9Y_10Y", "9Y_TO_10Y", "10Y":
		return 15, nil
	case "10Y_15Y", "10Y_TO_15Y", "15Y":
		return 16, nil
	case "15Y_20Y", "15Y_TO_20Y", "20Y":
		return 17, nil
	case ">20Y", "GT_20Y", "OVER_20Y", "25Y":
		return 18, nil
	default:
		return -1, fmt.Errorf("%w: unsupported SRP31 time bucket %q", ErrInvalidIRRBBInput, raw)
	}
}

// IRRBBShockCalibration holds BCBS SRP31.90 Table 2 currency shock sizes in basis points.
type IRRBBShockCalibration struct {
	ParallelBps int64 `json:"parallel_bps"`
	ShortBps    int64 `json:"short_bps"`
	LongBps     int64 `json:"long_bps"`
}

// SRP31CurrencyShockCalibration returns the official BCBS SRP31.90 Table 2 shock calibration (in bps) for currency.
func SRP31CurrencyShockCalibration(currency string) (IRRBBShockCalibration, error) {
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return IRRBBShockCalibration{}, fmt.Errorf("%w: %w", ErrInvalidIRRBBInput, err)
	}
	switch ccy {
	case "USD", "CAD", "SGD", "HKD":
		return IRRBBShockCalibration{ParallelBps: 200, ShortBps: 300, LongBps: 150}, nil
	case "EUR", "DKK":
		return IRRBBShockCalibration{ParallelBps: 200, ShortBps: 250, LongBps: 100}, nil
	case "GBP":
		return IRRBBShockCalibration{ParallelBps: 250, ShortBps: 300, LongBps: 150}, nil
	case "JPY":
		return IRRBBShockCalibration{ParallelBps: 100, ShortBps: 100, LongBps: 100}, nil
	case "CHF":
		return IRRBBShockCalibration{ParallelBps: 100, ShortBps: 150, LongBps: 100}, nil
	case "AUD":
		return IRRBBShockCalibration{ParallelBps: 300, ShortBps: 450, LongBps: 200}, nil
	default:
		// Standard BCBS emerging/other G20 baseline calibration when no custom override is provided.
		return IRRBBShockCalibration{ParallelBps: 200, ShortBps: 300, LongBps: 150}, nil
	}
}

// irrbbExpSignedRatScaled24 evaluates exp(exponent) * 10^24 for any signed exact *big.Rat
// using pure math/big.Int binary range reduction and a 30-digit fixed-point Taylor series (zero float64).
func irrbbExpSignedRatScaled24(exponent *big.Rat) *big.Int {
	if exponent == nil || exponent.Sign() == 0 {
		return new(big.Int).Set(saccrBig1e24)
	}
	if exponent.Sign() < 0 {
		neg := new(big.Rat).Neg(exponent)
		return expNegRatScaled24(neg)
	}

	// Positive exponent > 0: clamp extreme runaway rates safely at +60, reduce u = exponent / 2^k into [0, 1/2].
	if exponent.Cmp(saccrMaxExpX) >= 0 {
		exponent = saccrMaxExpX
	}
	uNum := new(big.Int).Set(exponent.Num())
	uDen := new(big.Int).Set(exponent.Denom())
	halvings := 0
	twoUNum := new(big.Int).Lsh(uNum, 1)
	for twoUNum.Cmp(uDen) > 0 {
		uDen.Lsh(uDen, 1)
		halvings++
	}

	uScaled30 := RoundBigQuoRem(new(big.Int).Mul(uNum, saccrBig1e30), uDen, RoundHalfEven)
	sum30 := new(big.Int).Set(saccrBig1e30)
	term30 := new(big.Int).Set(saccrBig1e30)
	denom := new(big.Int)
	nBig := new(big.Int)
	for n := int64(1); n <= 36; n++ {
		term30.Mul(term30, uScaled30)
		nBig.SetInt64(n)
		denom.Mul(nBig, saccrBig1e30)
		term30.Quo(term30, denom)
		if term30.Sign() == 0 {
			break
		}
		sum30.Add(sum30, term30)
	}
	for i := 0; i < halvings; i++ {
		sum30.Mul(sum30, sum30)
		sum30.Quo(sum30, saccrBig1e30)
	}
	return RoundBigQuoRem(sum30, saccrBig1e6, RoundHalfEven)
}

// IRRBBRepricingCashflow represents an asset or liability repricing notional/cashflow in the banking book.
//
// Callers may either:
//   - Set Side = "ASSET" or "LIABILITY" with positive AmountMinor, OR
//   - Pass a signed NetCashflowMinor (+ for asset repricing inflow, - for liability repricing outflow).
type IRRBBRepricingCashflow struct {
	PositionID       string          `json:"position_id,omitempty"`
	Side             string          `json:"side,omitempty"`              // "ASSET" or "LIABILITY" (optional if NetCashflowMinor != 0)
	Bucket           IRRBBTimeBucket `json:"bucket,omitempty"`            // one of the 19 SRP31 buckets (or auto-slotted via MaturityDays)
	MaturityDays     int64           `json:"maturity_days,omitempty"`     // used when Bucket == ""
	AmountMinor      int64           `json:"amount_minor,omitempty"`      // > 0 when Side is set
	NetCashflowMinor int64           `json:"net_cashflow_minor,omitempty"` // signed cashflow (+asset, -liability) when Side == ""
	BaseRateBps      *int64          `json:"base_rate_bps,omitempty"`     // optional bucket yield override in bps
}

// IRRBBPortfolioInput parameterizes a Basel III SRP31 standardized banking-book interest-rate risk evaluation.
type IRRBBPortfolioInput struct {
	PortfolioID            string                  `json:"portfolio_id,omitempty"`
	Currency               string                  `json:"currency"`                          // e.g. "USD", "EUR", "GBP", "JPY"
	Tier1CapitalMinor      int64                   `json:"tier1_capital_minor"`               // > 0 minor units for 15% outlier test
	BaseYieldCurveBps      int64                   `json:"base_yield_curve_bps,omitempty"`    // flat baseline rate in bps (defaults to 300 bps = 3.00% if 0)
	BucketBaseRatesBps     map[IRRBBTimeBucket]int64 `json:"bucket_base_rates_bps,omitempty"` // optional per-bucket baseline curve in bps
	CustomShockCalibration *IRRBBShockCalibration  `json:"custom_shock_calibration,omitempty"`
	Cashflows              []IRRBBRepricingCashflow `json:"cashflows"`
}

// IRRBBBucketSlotSummary reports aggregated repricing cashflows and baseline discounted PV for one of the 19 SRP31 buckets.
type IRRBBBucketSlotSummary struct {
	BucketIndex            int             `json:"bucket_index"`
	Bucket                 IRRBBTimeBucket `json:"bucket"`
	MidpointYearsDecimal   string          `json:"midpoint_years_decimal"`
	NIIHorizonEligible     bool            `json:"nii_horizon_eligible"`
	BaseRateBps            int64           `json:"base_rate_bps"`
	AssetCashflowMinor     int64           `json:"asset_cashflow_minor"`
	LiabilityCashflowMinor int64           `json:"liability_cashflow_minor"`
	NetRepricingGapMinor   int64           `json:"net_repricing_gap_minor"`
	BaselinePVMinor        int64           `json:"baseline_pv_minor"`
}

// IRRBBScenarioResult reports shocked Economic Value of Equity and EVE loss under one of the 6 BCBS SRP31 shock scenarios.
type IRRBBScenarioResult struct {
	Scenario        IRRBBShockScenario `json:"scenario"`
	BaselineEVEMinor int64             `json:"baseline_eve_minor"`
	ShockedEVEMinor  int64             `json:"shocked_eve_minor"`
	EVEChangeMinor   int64             `json:"eve_change_minor"` // ShockedEVE - BaselineEVE (negative = equity loss)
	EVELossMinor     int64             `json:"eve_loss_minor"`   // max(0, BaselineEVE - ShockedEVE) per SRP31.99
}

// IRRBBStandardizedReport captures full Basel III SRP31 19-bucket slotting, 6-scenario DeltaEVE,
// 12-month DeltaNII, worst-case EVE shock, and the BCBS 15%-of-Tier-1 supervisory outlier test.
type IRRBBStandardizedReport struct {
	PortfolioID               string                                      `json:"portfolio_id"`
	Currency                  string                                      `json:"currency"`
	ShockCalibration          IRRBBShockCalibration                       `json:"shock_calibration"`
	Tier1CapitalMinor         int64                                       `json:"tier1_capital_minor"`
	BaselineEVEMinor          int64                                       `json:"baseline_eve_minor"`
	Buckets                   [19]IRRBBBucketSlotSummary                  `json:"buckets"`
	Scenarios                 []IRRBBScenarioResult                       `json:"scenarios"`
	ByScenario                map[IRRBBShockScenario]IRRBBScenarioResult  `json:"by_scenario"`
	DeltaNIIParallelUpMinor   int64                                       `json:"delta_nii_parallel_up_minor"`
	DeltaNIIParallelDownMinor int64                                       `json:"delta_nii_parallel_down_minor"`
	MaxNIILossMinor           int64                                       `json:"max_nii_loss_minor"`
	MaxEVEShockScenario       IRRBBShockScenario                          `json:"max_eve_shock_scenario"`
	MaxEVELossMinor           int64                                       `json:"max_eve_loss_minor"`
	EVEToTier1Bps             int64                                       `json:"eve_to_tier1_bps"`
	OutlierThresholdBps       int64                                       `json:"outlier_threshold_bps"`
	OutlierThresholdMinor     int64                                       `json:"outlier_threshold_minor"`
	OutlierBreached           bool                                        `json:"outlier_breached"`
	AuditHashHex              string                                      `json:"audit_hash_hex"`
}

// ComputeIRRBBStandardized slots banking-book repricing cashflows across the 19 BCBS SRP31 maturity time-buckets,
// evaluates all 6 standardized interest-rate shock scenarios (PARALLEL_UP, PARALLEL_DOWN, STEEPENER, FLATTENER,
// SHORT_RATES_UP, SHORT_RATES_DOWN) plus 12-month DeltaNII in exact math/big minor-unit arithmetic,
// and executes the BCBS 15%-of-Tier-1 capital supervisory outlier test.
func ComputeIRRBBStandardized(input IRRBBPortfolioInput) (*IRRBBStandardizedReport, error) {
	ccy := strings.ToUpper(strings.TrimSpace(input.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	calib, err := SRP31CurrencyShockCalibration(ccy)
	if err != nil {
		return nil, err
	}
	if input.CustomShockCalibration != nil {
		c := *input.CustomShockCalibration
		if c.ParallelBps <= 0 || c.ShortBps <= 0 || c.LongBps <= 0 {
			return nil, fmt.Errorf("%w: custom_shock_calibration bps must all be > 0", ErrInvalidIRRBBInput)
		}
		calib = c
	}
	if input.Tier1CapitalMinor <= 0 {
		return nil, fmt.Errorf("%w: tier1_capital_minor (%d) must be > 0", ErrInvalidIRRBBInput, input.Tier1CapitalMinor)
	}
	if len(input.Cashflows) == 0 {
		return nil, fmt.Errorf("%w: at least one repricing cashflow is required", ErrInvalidIRRBBInput)
	}

	defaultBaseRateBps := input.BaseYieldCurveBps
	if defaultBaseRateBps == 0 {
		defaultBaseRateBps = 300 // 3.00% baseline yield curve when omitted
	}

	var assetByBucket [19]int64
	var liabByBucket [19]int64
	var netByBucket [19]int64
	var rateOverrideByBucket [19]*int64

	for i, cf := range input.Cashflows {
		bIdx, err := resolveSRP31BucketIndex(cf.Bucket, cf.MaturityDays)
		if err != nil {
			return nil, fmt.Errorf("cashflows[%d]: %w", i, err)
		}

		side := strings.ToUpper(strings.TrimSpace(cf.Side))
		var signed int64
		switch side {
		case "ASSET", "LONG":
			if cf.AmountMinor <= 0 {
				return nil, fmt.Errorf("%w: cashflows[%d] ASSET amount_minor (%d) must be > 0", ErrInvalidIRRBBInput, i, cf.AmountMinor)
			}
			var ok bool
			assetByBucket[bIdx], ok = safeAddInt64(assetByBucket[bIdx], cf.AmountMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			signed = cf.AmountMinor
		case "LIABILITY", "LIAB", "SHORT":
			if cf.AmountMinor <= 0 {
				return nil, fmt.Errorf("%w: cashflows[%d] LIABILITY amount_minor (%d) must be > 0", ErrInvalidIRRBBInput, i, cf.AmountMinor)
			}
			var ok bool
			liabByBucket[bIdx], ok = safeAddInt64(liabByBucket[bIdx], cf.AmountMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			signed = -cf.AmountMinor
		case "":
			if cf.NetCashflowMinor == 0 {
				return nil, fmt.Errorf("%w: cashflows[%d] requires Side+AmountMinor or non-zero NetCashflowMinor", ErrInvalidIRRBBInput, i)
			}
			signed = cf.NetCashflowMinor
			if signed > 0 {
				var ok bool
				assetByBucket[bIdx], ok = safeAddInt64(assetByBucket[bIdx], signed)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
			} else {
				var ok bool
				liabByBucket[bIdx], ok = safeAddInt64(liabByBucket[bIdx], -signed)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
			}
		default:
			return nil, fmt.Errorf("%w: cashflows[%d] unsupported side %q (expected ASSET or LIABILITY)", ErrInvalidIRRBBInput, i, cf.Side)
		}

		var ok bool
		netByBucket[bIdx], ok = safeAddInt64(netByBucket[bIdx], signed)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if cf.BaseRateBps != nil {
			v := *cf.BaseRateBps
			rateOverrideByBucket[bIdx] = &v
		}
	}

	var bucketRatesBps [19]int64
	for k := 0; k < 19; k++ {
		r := defaultBaseRateBps
		if mapRate, ok := input.BucketBaseRatesBps[srp31CanonicalBuckets[k].bucket]; ok {
			r = mapRate
		}
		if rateOverrideByBucket[k] != nil {
			r = *rateOverrideByBucket[k]
		}
		bucketRatesBps[k] = r
	}

	// Precompute exact midpoint t_k (in years), S_short(t_k) = exp(-t_k / 4) * 10^24,
	// S_long(t_k) = 10^24 - S_short(t_k), and baseline PV across all 19 buckets.
	var tRats [19]*big.Rat
	var sShort24 [19]*big.Int
	var sLong24 [19]*big.Int
	var baseDF24 [19]*big.Int
	var bucketsSummary [19]IRRBBBucketSlotSummary

	baselineEVE24 := new(big.Int) // sum_k (netCF_k * baseDF24_k)

	for k, sp := range srp31CanonicalBuckets {
		tk := big.NewRat(sp.midpointNum, sp.midpointDen)
		tRats[k] = tk

		// t_k / 4 for SRP31.91 decay horizon x = 4 years.
		tkOver4 := new(big.Rat).Mul(tk, big.NewRat(1, 4))
		ss := expNegRatScaled24(tkOver4)
		sl := new(big.Int).Sub(saccrBig1e24, ss)
		sShort24[k] = ss
		sLong24[k] = sl

		// Baseline discount exponent: -(r_0_bps / 10000) * t_k
		r0Decimal := big.NewRat(bucketRatesBps[k], 10_000)
		negR0Tk := new(big.Rat).Neg(new(big.Rat).Mul(r0Decimal, tk))
		df0 := irrbbExpSignedRatScaled24(negR0Tk)
		baseDF24[k] = df0

		pv24 := new(big.Int).Mul(big.NewInt(netByBucket[k]), df0)
		baselineEVE24.Add(baselineEVE24, pv24)

		pvMinorBig := RoundBigQuoRem(pv24, saccrBig1e24, RoundHalfEven)
		if !pvMinorBig.IsInt64() {
			return nil, ErrArithmeticOverflow
		}
		bucketsSummary[k] = IRRBBBucketSlotSummary{
			BucketIndex:            k + 1,
			Bucket:                 sp.bucket,
			MidpointYearsDecimal:   sp.midpointStr,
			NIIHorizonEligible:     sp.niiEligible,
			BaseRateBps:            bucketRatesBps[k],
			AssetCashflowMinor:     assetByBucket[k],
			LiabilityCashflowMinor: liabByBucket[k],
			NetRepricingGapMinor:   netByBucket[k],
			BaselinePVMinor:        pvMinorBig.Int64(),
		}
	}

	baselineEVEMinorBig := RoundBigQuoRem(baselineEVE24, saccrBig1e24, RoundHalfEven)
	if !baselineEVEMinorBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	baselineEVEMinor := baselineEVEMinorBig.Int64()

	// Helper returning exact DeltaR(t_k) as a decimal rate rational (where 100 bps == 1/100 == 0.01) for scenario sc at bucket k.
	shockDecimalRateAt := func(sc IRRBBShockScenario, k int) *big.Rat {
		switch sc {
		case IRRBBShockParallelUp:
			return big.NewRat(calib.ParallelBps, 10_000)
		case IRRBBShockParallelDown:
			return big.NewRat(-calib.ParallelBps, 10_000)
		case IRRBBShockShortRatesUp:
			// +R_short * S_short(t_k) / (10000 * 10^24)
			num := new(big.Int).Mul(big.NewInt(calib.ShortBps), sShort24[k])
			den := new(big.Int).Mul(saccrBig1e4, saccrBig1e24)
			return new(big.Rat).SetFrac(num, den)
		case IRRBBShockShortRatesDown:
			num := new(big.Int).Mul(big.NewInt(-calib.ShortBps), sShort24[k])
			den := new(big.Int).Mul(saccrBig1e4, saccrBig1e24)
			return new(big.Rat).SetFrac(num, den)
		case IRRBBShockSteepener:
			// SRP31.92(4): -0.65 * R_short * S_short(t_k) + 0.90 * R_long * S_long(t_k)
			// = (-65 * R_short * sShort24 + 90 * R_long * sLong24) / (100 * 10000 * 10^24)
			termShort := new(big.Int).Mul(big.NewInt(-65*calib.ShortBps), sShort24[k])
			termLong := new(big.Int).Mul(big.NewInt(90*calib.LongBps), sLong24[k])
			num := new(big.Int).Add(termShort, termLong)
			den := new(big.Int).Mul(saccrBig1e6, saccrBig1e24)
			return new(big.Rat).SetFrac(num, den)
		case IRRBBShockFlattener:
			// SRP31.92(5): +0.80 * R_short * S_short(t_k) - 0.60 * R_long * S_long(t_k)
			termShort := new(big.Int).Mul(big.NewInt(80*calib.ShortBps), sShort24[k])
			termLong := new(big.Int).Mul(big.NewInt(-60*calib.LongBps), sLong24[k])
			num := new(big.Int).Add(termShort, termLong)
			den := new(big.Int).Mul(saccrBig1e6, saccrBig1e24)
			return new(big.Rat).SetFrac(num, den)
		default:
			return big.NewRat(0, 1)
		}
	}

	scenarios := make([]IRRBBScenarioResult, 0, len(srp31CanonicalScenarios))
	byScenario := make(map[IRRBBShockScenario]IRRBBScenarioResult, len(srp31CanonicalScenarios))

	var maxEVEScenario IRRBBShockScenario = IRRBBShockParallelUp
	var maxEVELossMinor int64 = -1

	for _, sc := range srp31CanonicalScenarios {
		shockedEVE24 := new(big.Int)
		for k := 0; k < 19; k++ {
			if netByBucket[k] == 0 {
				continue
			}
			r0Dec := big.NewRat(bucketRatesBps[k], 10_000)
			dRDec := shockDecimalRateAt(sc, k)
			rShocked := new(big.Rat).Add(r0Dec, dRDec)
			negExp := new(big.Rat).Neg(new(big.Rat).Mul(rShocked, tRats[k]))
			dfShock24 := irrbbExpSignedRatScaled24(negExp)

			shockedEVE24.Add(shockedEVE24, new(big.Int).Mul(big.NewInt(netByBucket[k]), dfShock24))
		}

		shockedMinorBig := RoundBigQuoRem(shockedEVE24, saccrBig1e24, RoundHalfEven)
		if !shockedMinorBig.IsInt64() {
			return nil, ErrArithmeticOverflow
		}
		shockedMinor := shockedMinorBig.Int64()

		// Exact DeltaEVE loss = max(0, ceil((baselineEVE24 - shockedEVE24) / 10^24)) per SRP31.99 conservative regulatory rounding.
		lossDiff24 := new(big.Int).Sub(baselineEVE24, shockedEVE24)
		var eveLossMinor int64
		if lossDiff24.Sign() > 0 {
			lossBig := RoundBigQuoRem(lossDiff24, saccrBig1e24, RoundUp)
			if !lossBig.IsInt64() {
				return nil, ErrArithmeticOverflow
			}
			eveLossMinor = lossBig.Int64()
		}
		eveChangeBig := RoundBigQuoRem(new(big.Int).Sub(shockedEVE24, baselineEVE24), saccrBig1e24, RoundHalfEven)
		if !eveChangeBig.IsInt64() {
			return nil, ErrArithmeticOverflow
		}

		res := IRRBBScenarioResult{
			Scenario:         sc,
			BaselineEVEMinor: baselineEVEMinor,
			ShockedEVEMinor:  shockedMinor,
			EVEChangeMinor:   eveChangeBig.Int64(),
			EVELossMinor:     eveLossMinor,
		}
		scenarios = append(scenarios, res)
		byScenario[sc] = res

		if eveLossMinor > maxEVELossMinor {
			maxEVELossMinor = eveLossMinor
			maxEVEScenario = sc
		}
	}
	if maxEVELossMinor < 0 {
		maxEVELossMinor = 0
	}

	// 12-Month Net Interest Income sensitivity (SRP31.104):
	// DeltaNII_i = sum_{k: t_k <= 1Y} CF_k * DeltaR_i * (1 - t_k)
	niiUpRat := new(big.Rat)
	niiDownRat := new(big.Rat)
	rParUp := big.NewRat(calib.ParallelBps, 10_000)
	rParDown := big.NewRat(-calib.ParallelBps, 10_000)
	oneRat := big.NewRat(1, 1)

	for k, sp := range srp31CanonicalBuckets {
		if !sp.niiEligible || netByBucket[k] == 0 {
			continue
		}
		remYear := new(big.Rat).Sub(oneRat, tRats[k])
		gapWeighted := new(big.Rat).Mul(big.NewRat(netByBucket[k], 1), remYear)
		niiUpRat.Add(niiUpRat, new(big.Rat).Mul(gapWeighted, rParUp))
		niiDownRat.Add(niiDownRat, new(big.Rat).Mul(gapWeighted, rParDown))
	}

	niiUpMinor, err := RoundRatToInt64(niiUpRat, RoundHalfEven)
	if err != nil {
		return nil, err
	}
	niiDownMinor, err := RoundRatToInt64(niiDownRat, RoundHalfEven)
	if err != nil {
		return nil, err
	}
	var maxNIILoss int64
	if -niiUpMinor > maxNIILoss {
		maxNIILoss = -niiUpMinor
	}
	if -niiDownMinor > maxNIILoss {
		maxNIILoss = -niiDownMinor
	}

	// BCBS SRP31.108 15%-of-Tier-1 Capital Supervisory Outlier Test:
	// Exact breach condition: MaxEVELossMinor / Tier1CapitalMinor > 15 / 100 <=> MaxEVELossMinor * 100 > Tier1CapitalMinor * 15.
	eveTimes100 := new(big.Int).Mul(big.NewInt(maxEVELossMinor), big.NewInt(100))
	t1Times15 := new(big.Int).Mul(big.NewInt(input.Tier1CapitalMinor), big.NewInt(15))
	outlierBreached := eveTimes100.Cmp(t1Times15) > 0

	outlierThresholdMinorBig := new(big.Int).Quo(t1Times15, big.NewInt(100))
	if !outlierThresholdMinorBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	eveToTier1BpsBig := RoundBigQuoRem(
		new(big.Int).Mul(big.NewInt(maxEVELossMinor), saccrBig1e4),
		big.NewInt(input.Tier1CapitalMinor),
		RoundHalfEven,
	)
	if !eveToTier1BpsBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}

	portID := strings.TrimSpace(input.PortfolioID)
	if portID == "" {
		portID = "IRRBB-BANKING-BOOK"
	}

	h := sha256.New()
	fmt.Fprintf(h, "SRP31|%s|%s|T1=%d|PAR=%d|SHORT=%d|LONG=%d|BASEEVE=%d|",
		portID, ccy, input.Tier1CapitalMinor, calib.ParallelBps, calib.ShortBps, calib.LongBps, baselineEVEMinor)
	for k := 0; k < 19; k++ {
		fmt.Fprintf(h, "B%d:%s:%d:%d;", k, bucketsSummary[k].Bucket, bucketsSummary[k].NetRepricingGapMinor, bucketsSummary[k].BaseRateBps)
	}
	for _, sr := range scenarios {
		fmt.Fprintf(h, "S:%s:%d:%d;", sr.Scenario, sr.ShockedEVEMinor, sr.EVELossMinor)
	}
	fmt.Fprintf(h, "NII:%d:%d|MAX:%s:%d|OUTLIER:%t", niiUpMinor, niiDownMinor, maxEVEScenario, maxEVELossMinor, outlierBreached)

	return &IRRBBStandardizedReport{
		PortfolioID:               portID,
		Currency:                  ccy,
		ShockCalibration:          calib,
		Tier1CapitalMinor:         input.Tier1CapitalMinor,
		BaselineEVEMinor:          baselineEVEMinor,
		Buckets:                   bucketsSummary,
		Scenarios:                 scenarios,
		ByScenario:                byScenario,
		DeltaNIIParallelUpMinor:   niiUpMinor,
		DeltaNIIParallelDownMinor: niiDownMinor,
		MaxNIILossMinor:           maxNIILoss,
		MaxEVEShockScenario:       maxEVEScenario,
		MaxEVELossMinor:           maxEVELossMinor,
		EVEToTier1Bps:             eveToTier1BpsBig.Int64(),
		OutlierThresholdBps:       IRRBBOutlierThresholdBps,
		OutlierThresholdMinor:     outlierThresholdMinorBig.Int64(),
		OutlierBreached:           outlierBreached,
		AuditHashHex:              hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 2. Basel III BCP40 / LCR30 Liquidity Coverage Ratio & NSF30 Net Stable Funding Ratio
// ============================================================================

// LCRHQLALevel enumerates Basel III High-Quality Liquid Asset regulatory tiers.
type LCRHQLALevel string

const (
	// LCRHQLALevel1 carries a 0% haircut (100% liquidity value): central-bank reserves, cash, 0%-RW sovereign debt.
	LCRHQLALevel1 LCRHQLALevel = "LEVEL_1"
	// LCRHQLALevel2A carries a 15% haircut (85% liquidity value): 20%-RW sovereign/PSE debt, AA- or higher corporate/covered bonds.
	LCRHQLALevel2A LCRHQLALevel = "LEVEL_2A"
	// LCRHQLALevel2BRMBS carries a 25% haircut (75% liquidity value): qualifying residential mortgage-backed securities.
	LCRHQLALevel2BRMBS LCRHQLALevel = "LEVEL_2B_RMBS"
	// LCRHQLALevel2B carries a 50% haircut by default (50% liquidity value; or 25% via HaircutBpsOverride): qualifying BBB-..A+ corporate bonds & equities.
	LCRHQLALevel2B LCRHQLALevel = "LEVEL_2B"

	// LCRMinimumComplianceBps is the Basel III 100.00% (10,000 bps) minimum Liquidity Coverage Ratio requirement.
	LCRMinimumComplianceBps int64 = 10_000
	// NSFRMinimumComplianceBps is the Basel III 100.00% (10,000 bps) minimum Net Stable Funding Ratio requirement.
	NSFRMinimumComplianceBps int64 = 10_000
)

// LCRHQLAAsset represents an unencumbered High-Quality Liquid Asset lot included in the LCR numerator.
type LCRHQLAAsset struct {
	AssetID            string       `json:"asset_id,omitempty"`
	Level              LCRHQLALevel `json:"level"`
	MarketValueMinor   int64        `json:"market_value_minor"`
	HaircutBpsOverride *int64       `json:"haircut_bps_override,omitempty"`
}

// LCRCashOutflow represents a 30-day stressed funding or contingent cash outflow category.
type LCRCashOutflow struct {
	CategoryID    string `json:"category_id,omitempty"`
	AmountMinor   int64  `json:"amount_minor"`
	RunOffRateBps int64  `json:"run_off_rate_bps"` // [0..10000] bps (e.g. 300=3% stable retail, 4000=40% corp wholesale, 10000=100% FI)
}

// LCRCashInflow represents a 30-day contractual performing cash inflow category (subject to the aggregate 75% inflow cap).
type LCRCashInflow struct {
	CategoryID    string `json:"category_id,omitempty"`
	AmountMinor   int64  `json:"amount_minor"`
	InflowRateBps int64  `json:"inflow_rate_bps"` // [0..10000] bps (e.g. 5000=50% retail/corp performing loans, 10000=100% FI)
}

// BaselLCRInput parameterizes a Basel III Liquidity Coverage Ratio calculation.
type BaselLCRInput struct {
	InstitutionID string           `json:"institution_id,omitempty"`
	Currency      string           `json:"currency"`
	HQLAAssets    []LCRHQLAAsset   `json:"hqla_assets"`
	CashOutflows  []LCRCashOutflow `json:"cash_outflows"`
	CashInflows   []LCRCashInflow  `json:"cash_inflows,omitempty"`
}

// BaselLCRReport captures post-haircut HQLA tiers, 40% Level-2 / 15% Level-2B cap deductions,
// 75%-capped stressed net cash outflows, LCRBps, and HQLASurplusDeficitMinor.
type BaselLCRReport struct {
	InstitutionID                 string `json:"institution_id"`
	Currency                      string `json:"currency"`
	Level1PostHaircutMinor        int64  `json:"level1_post_haircut_minor"`
	Level2APostHaircutMinor       int64  `json:"level2a_post_haircut_minor"`
	Level2BPostHaircutMinor       int64  `json:"level2b_post_haircut_minor"`
	UncappedHQLAMinor             int64  `json:"uncapped_hqla_minor"`
	Level2BCapAdjustmentMinor     int64  `json:"level2b_cap_adjustment_minor"`
	Level2TotalCapAdjustmentMinor int64  `json:"level2_total_cap_adjustment_minor"`
	EligibleHQLAMinor             int64  `json:"eligible_hqla_minor"`
	TotalGrossOutflowsMinor       int64  `json:"total_gross_outflows_minor"`
	TotalUncappedInflowsMinor     int64  `json:"total_uncapped_inflows_minor"`
	InflowCap75PctMinor           int64  `json:"inflow_cap_75pct_minor"`
	RecognizedInflowsMinor        int64  `json:"recognized_inflows_minor"`
	NetCashOutflowsMinor          int64  `json:"net_cash_outflows_minor"`
	LCRBps                        int64  `json:"lcr_bps"`
	HQLASurplusDeficitMinor       int64  `json:"hqla_surplus_deficit_minor"`
	Level2BCapBinding             bool   `json:"level2b_cap_binding"`
	Level2CapBinding              bool   `json:"level2_cap_binding"`
	InflowCapBinding              bool   `json:"inflow_cap_binding"`
	Compliant                     bool   `json:"compliant"`
	AuditHashHex                  string `json:"audit_hash_hex"`
}

func resolveLCRHQLATierAndHaircut(raw LCRHQLALevel, override *int64) (bucket string, haircutBps int64, err error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	switch s {
	case "LEVEL_1", "L1", "LEVEL1":
		bucket = "L1"
		haircutBps = 0
	case "LEVEL_2A", "L2A", "LEVEL2A":
		bucket = "L2A"
		haircutBps = 1500 // 15%
	case "LEVEL_2B_RMBS", "L2B_RMBS", "LEVEL_2B_25", "L2B_25":
		bucket = "L2B"
		haircutBps = 2500 // 25%
	case "LEVEL_2B", "L2B", "LEVEL2B", "LEVEL_2B_50", "L2B_50", "LEVEL_2B_CORP", "LEVEL_2B_EQUITY":
		bucket = "L2B"
		haircutBps = 5000 // 50%
	default:
		return "", 0, fmt.Errorf("%w: unsupported HQLA level %q", ErrInvalidBaselLCRInput, raw)
	}
	if override != nil {
		if *override < 0 || *override > 10_000 {
			return "", 0, fmt.Errorf("%w: haircut_bps_override (%d) out of [0, 10000]", ErrInvalidBaselLCRInput, *override)
		}
		haircutBps = *override
	}
	return bucket, haircutBps, nil
}

// ComputeBaselLCR evaluates the Basel III Liquidity Coverage Ratio in exact math/big rational and int64 minor-unit arithmetic:
//   - Applies Level 1 (0%), Level 2A (15%), and Level 2B (25% / 50%) haircuts.
//   - Enforces the 15% Level 2B cap and 40% total Level 2 cap after haircuts (BCBS LCR30.36 Annex 1).
//   - Computes 30-day stressed NetCashOutflows = GrossOutflows - min(GrossInflows, 0.75 * GrossOutflows).
func ComputeBaselLCR(input BaselLCRInput) (*BaselLCRReport, error) {
	ccy := strings.ToUpper(strings.TrimSpace(input.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBaselLCRInput, err)
	}
	if len(input.CashOutflows) == 0 {
		return nil, fmt.Errorf("%w: at least one 30-day stressed cash outflow is required", ErrInvalidBaselLCRInput)
	}

	l1Rat := new(big.Rat)
	l2aRat := new(big.Rat)
	l2bRat := new(big.Rat)

	for i, a := range input.HQLAAssets {
		if a.MarketValueMinor < 0 {
			return nil, fmt.Errorf("%w: hqla_assets[%d] negative market_value_minor (%d)", ErrInvalidBaselLCRInput, i, a.MarketValueMinor)
		}
		bucket, hcBps, err := resolveLCRHQLATierAndHaircut(a.Level, a.HaircutBpsOverride)
		if err != nil {
			return nil, fmt.Errorf("hqla_assets[%d]: %w", i, err)
		}
		if a.MarketValueMinor == 0 {
			continue
		}
		postVal := new(big.Rat).Mul(
			big.NewRat(a.MarketValueMinor, 1),
			big.NewRat(10_000-hcBps, 10_000),
		)
		switch bucket {
		case "L1":
			l1Rat.Add(l1Rat, postVal)
		case "L2A":
			l2aRat.Add(l2aRat, postVal)
		case "L2B":
			l2bRat.Add(l2bRat, postVal)
		}
	}

	// Exact BCBS LCR30.36 cap adjustments in *big.Rat:
	//   Adj_L2B = max(L2B - (15/85)*(L1 + L2A), L2B - (15/60)*L1, 0)
	//   Adj_L2  = max((L2A + L2B - Adj_L2B) - (2/3)*L1, 0)
	zeroRat := big.NewRat(0, 1)
	cap15Over85 := new(big.Rat).Mul(big.NewRat(15, 85), new(big.Rat).Add(l1Rat, l2aRat))
	cap15Over60 := new(big.Rat).Mul(big.NewRat(15, 60), l1Rat)

	cand1 := new(big.Rat).Sub(l2bRat, cap15Over85)
	cand2 := new(big.Rat).Sub(l2bRat, cap15Over60)
	adjL2BRat := new(big.Rat).Set(zeroRat)
	if cand1.Cmp(adjL2BRat) > 0 {
		adjL2BRat.Set(cand1)
	}
	if cand2.Cmp(adjL2BRat) > 0 {
		adjL2BRat.Set(cand2)
	}

	l2AfterL2BCap := new(big.Rat).Sub(new(big.Rat).Add(l2aRat, l2bRat), adjL2BRat)
	cap2Over3 := new(big.Rat).Mul(big.NewRat(2, 3), l1Rat)
	candL2 := new(big.Rat).Sub(l2AfterL2BCap, cap2Over3)
	adjL2Rat := new(big.Rat).Set(zeroRat)
	if candL2.Cmp(adjL2Rat) > 0 {
		adjL2Rat.Set(candL2)
	}

	uncappedHQLARat := new(big.Rat).Add(l1Rat, new(big.Rat).Add(l2aRat, l2bRat))
	eligibleHQLARat := new(big.Rat).Sub(new(big.Rat).Sub(uncappedHQLARat, adjL2BRat), adjL2Rat)
	if eligibleHQLARat.Sign() < 0 {
		eligibleHQLARat.SetInt64(0)
	}

	// Conservative regulatory rounding: floor HQLA stock and inflows; ceiling cap deductions and outflows.
	l1Minor, err := RoundRatToInt64(l1Rat, RoundDown)
	if err != nil {
		return nil, err
	}
	l2aMinor, err := RoundRatToInt64(l2aRat, RoundDown)
	if err != nil {
		return nil, err
	}
	l2bMinor, err := RoundRatToInt64(l2bRat, RoundDown)
	if err != nil {
		return nil, err
	}
	uncappedHQLAMinor, err := RoundRatToInt64(uncappedHQLARat, RoundDown)
	if err != nil {
		return nil, err
	}
	adjL2BMinor, err := ceilRatToInt64(adjL2BRat)
	if err != nil {
		return nil, err
	}
	adjL2Minor, err := ceilRatToInt64(adjL2Rat)
	if err != nil {
		return nil, err
	}
	eligibleHQLAMinor, err := RoundRatToInt64(eligibleHQLARat, RoundDown)
	if err != nil {
		return nil, err
	}

	outflowsRat := new(big.Rat)
	for i, o := range input.CashOutflows {
		if o.AmountMinor < 0 || o.RunOffRateBps < 0 || o.RunOffRateBps > 10_000 {
			return nil, fmt.Errorf("%w: cash_outflows[%d] invalid amount (%d) or run_off_rate_bps (%d)",
				ErrInvalidBaselLCRInput, i, o.AmountMinor, o.RunOffRateBps)
		}
		if o.AmountMinor == 0 || o.RunOffRateBps == 0 {
			continue
		}
		outflowsRat.Add(outflowsRat, new(big.Rat).Mul(big.NewRat(o.AmountMinor, 1), big.NewRat(o.RunOffRateBps, 10_000)))
	}
	if outflowsRat.Sign() <= 0 {
		return nil, fmt.Errorf("%w: stressed gross cash outflows must be > 0", ErrInvalidBaselLCRInput)
	}

	inflowsRat := new(big.Rat)
	for i, in := range input.CashInflows {
		if in.AmountMinor < 0 || in.InflowRateBps < 0 || in.InflowRateBps > 10_000 {
			return nil, fmt.Errorf("%w: cash_inflows[%d] invalid amount (%d) or inflow_rate_bps (%d)",
				ErrInvalidBaselLCRInput, i, in.AmountMinor, in.InflowRateBps)
		}
		if in.AmountMinor == 0 || in.InflowRateBps == 0 {
			continue
		}
		inflowsRat.Add(inflowsRat, new(big.Rat).Mul(big.NewRat(in.AmountMinor, 1), big.NewRat(in.InflowRateBps, 10_000)))
	}

	grossOutflowsMinor, err := ceilRatToInt64(outflowsRat)
	if err != nil {
		return nil, err
	}
	uncappedInflowsMinor, err := RoundRatToInt64(inflowsRat, RoundDown)
	if err != nil {
		return nil, err
	}

	// 75% Inflow Cap: NetCashOutflows = Outflows - min(Inflows, floor(0.75 * Outflows)).
	inflowCapBig := new(big.Int).Quo(new(big.Int).Mul(big.NewInt(grossOutflowsMinor), big.NewInt(3)), big.NewInt(4))
	inflowCapMinor := inflowCapBig.Int64()

	recognizedInflowsMinor := uncappedInflowsMinor
	inflowCapBinding := false
	if recognizedInflowsMinor > inflowCapMinor {
		recognizedInflowsMinor = inflowCapMinor
		inflowCapBinding = true
	}

	netCashOutflowsMinor := grossOutflowsMinor - recognizedInflowsMinor
	if netCashOutflowsMinor <= 0 {
		netCashOutflowsMinor = 1
	}

	lcrBpsBig := new(big.Int).Quo(
		new(big.Int).Mul(big.NewInt(eligibleHQLAMinor), saccrBig1e4),
		big.NewInt(netCashOutflowsMinor),
	)
	if !lcrBpsBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	lcrBps := lcrBpsBig.Int64()

	surplusDeficit, ok := safeAddInt64(eligibleHQLAMinor, -netCashOutflowsMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	instID := strings.TrimSpace(input.InstitutionID)
	if instID == "" {
		instID = "BASEL-LCR-INST"
	}

	h := sha256.New()
	fmt.Fprintf(h, "LCR30|%s|%s|L1=%d|L2A=%d|L2B=%d|ADJL2B=%d|ADJL2=%d|HQLA=%d|OUT=%d|IN=%d|NET=%d|BPS=%d",
		instID, ccy, l1Minor, l2aMinor, l2bMinor, adjL2BMinor, adjL2Minor,
		eligibleHQLAMinor, grossOutflowsMinor, recognizedInflowsMinor, netCashOutflowsMinor, lcrBps)

	return &BaselLCRReport{
		InstitutionID:                 instID,
		Currency:                      ccy,
		Level1PostHaircutMinor:        l1Minor,
		Level2APostHaircutMinor:       l2aMinor,
		Level2BPostHaircutMinor:       l2bMinor,
		UncappedHQLAMinor:             uncappedHQLAMinor,
		Level2BCapAdjustmentMinor:     adjL2BMinor,
		Level2TotalCapAdjustmentMinor: adjL2Minor,
		EligibleHQLAMinor:             eligibleHQLAMinor,
		TotalGrossOutflowsMinor:       grossOutflowsMinor,
		TotalUncappedInflowsMinor:     uncappedInflowsMinor,
		InflowCap75PctMinor:           inflowCapMinor,
		RecognizedInflowsMinor:        recognizedInflowsMinor,
		NetCashOutflowsMinor:          netCashOutflowsMinor,
		LCRBps:                        lcrBps,
		HQLASurplusDeficitMinor:       surplusDeficit,
		Level2BCapBinding:             adjL2BRat.Sign() > 0,
		Level2CapBinding:              adjL2Rat.Sign() > 0,
		InflowCapBinding:              inflowCapBinding,
		Compliant:                     eligibleHQLAMinor >= netCashOutflowsMinor,
		AuditHashHex:                  hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// NSFRASFTier enumerates Basel III NSF30.10–NSF30.24 Available Stable Funding regulatory tiers.
type NSFRASFTier string

const (
	NSFRASFCapitalAndLongTerm100 NSFRASFTier = "CAPITAL_AND_LT_DEBT_100"  // 100% ASF: Tier 1/2 capital & >=1Y liabilities
	NSFRASFStableRetail95        NSFRASFTier = "STABLE_RETAIL_95"         // 95% ASF: stable retail/SME deposits <1Y
	NSFRASFLessStableRetail90    NSFRASFTier = "LESS_STABLE_RETAIL_90"    // 90% ASF: less-stable retail/SME deposits <1Y
	NSFRASFWholesaleOperational50 NSFRASFTier = "WHOLESALE_OPERATIONAL_50" // 50% ASF: non-financial corp <1Y, operational deposits, 6M..1Y FI
	NSFRASFShortTermFinancial0   NSFRASFTier = "SHORT_TERM_FINANCIAL_0"   // 0% ASF: <6M financial wholesale & other short-term liabilities
)

// NSFRRSFTier enumerates Basel III NSF30.25–NSF30.34 Required Stable Funding regulatory tiers.
type NSFRRSFTier string

const (
	NSFRRSFCashAndCentralBank0   NSFRRSFTier = "CASH_AND_CB_RESERVES_0"     // 0% RSF: coins/notes, central bank reserves
	NSFRRSFUnencumberedLevel1_5  NSFRRSFTier = "UNENCUMBERED_L1_HQLA_5"     // 5% RSF: unencumbered Level 1 HQLA securities
	NSFRRSFOffBalanceCommitment5 NSFRRSFTier = "OBS_CREDIT_COMMITMENT_5"    // 5% RSF: undrawn committed credit/liquidity facilities
	NSFRRSFFinLoansLevel1_10     NSFRRSFTier = "FIN_LOANS_L1_SECURED_10"    // 10% RSF: <6M FI loans secured by Level 1 HQLA
	NSFRRSFLevel2AAndShortFin15  NSFRRSFTier = "L2A_HQLA_AND_SHORT_FIN_15"  // 15% RSF: unencumbered Level 2A HQLA & other <6M FI loans
	NSFRRSFLevel2BAndMidTerm50   NSFRRSFTier = "L2B_HQLA_AND_6M_1Y_50"      // 50% RSF: Level 2B HQLA, HQLA encumbered 6M..1Y, 6M..1Y loans
	NSFRRSFResidentialMortgage65 NSFRRSFTier = "RESIDENTIAL_MORTGAGE_65"    // 65% RSF: >=1Y unencumbered mortgages/loans with <=35% RW
	NSFRRSFPerformingLoans85     NSFRRSFTier = "PERFORMING_LOANS_EQUITY_85" // 85% RSF: >=1Y performing loans (>35% RW), equities, commodities
	NSFRRSFEncumberedAndOther100 NSFRRSFTier = "ENCUMBERED_NPL_OTHER_100"   // 100% RSF: >=1Y encumbered assets, NPLs, fixed/other assets
)

// NSFRFundingItem represents a capital or liability balance weighted by an ASF regulatory factor.
type NSFRFundingItem struct {
	ItemID              string      `json:"item_id,omitempty"`
	Tier                NSFRASFTier `json:"tier,omitempty"`
	CarryingAmountMinor int64       `json:"carrying_amount_minor"`
	ASFFactorBpsOverride *int64     `json:"asf_factor_bps_override,omitempty"`
}

// NSFRAssetItem represents an on-balance-sheet asset or off-balance-sheet exposure weighted by an RSF regulatory factor.
type NSFRAssetItem struct {
	ItemID               string      `json:"item_id,omitempty"`
	Tier                 NSFRRSFTier `json:"tier,omitempty"`
	CarryingAmountMinor  int64       `json:"carrying_amount_minor"`
	RSFFactorBpsOverride *int64      `json:"rsf_factor_bps_override,omitempty"`
}

// BaselNSFRInput parameterizes a Basel III NSF30 Net Stable Funding Ratio calculation.
type BaselNSFRInput struct {
	InstitutionID string            `json:"institution_id,omitempty"`
	Currency      string            `json:"currency"`
	FundingItems  []NSFRFundingItem `json:"funding_items"`
	AssetItems    []NSFRAssetItem   `json:"asset_items"`
}

// BaselNSFRReport captures AvailableStableFundingMinor (ASF), RequiredStableFundingMinor (RSF), NSFRBps, and compliance status.
type BaselNSFRReport struct {
	InstitutionID                    string `json:"institution_id"`
	Currency                         string `json:"currency"`
	TotalCarryingFundingMinor        int64  `json:"total_carrying_funding_minor"`
	TotalCarryingAssetsMinor         int64  `json:"total_carrying_assets_minor"`
	AvailableStableFundingMinor      int64  `json:"available_stable_funding_minor"`
	RequiredStableFundingMinor       int64  `json:"required_stable_funding_minor"`
	NSFRBps                          int64  `json:"nsfr_bps"`
	StableFundingSurplusDeficitMinor int64  `json:"stable_funding_surplus_deficit_minor"`
	Compliant                        bool   `json:"compliant"`
	AuditHashHex                     string `json:"audit_hash_hex"`
}

func resolveASFFactorBps(tier NSFRASFTier, override *int64) (int64, error) {
	if override != nil {
		if *override < 0 || *override > 10_000 {
			return 0, fmt.Errorf("%w: asf_factor_bps_override (%d) out of [0, 10000]", ErrInvalidBaselNSFRInput, *override)
		}
		return *override, nil
	}
	switch strings.ToUpper(strings.TrimSpace(string(tier))) {
	case "CAPITAL_AND_LT_DEBT_100", "CAPITAL_100", "TIER1_TIER2", "LT_DEBT_100":
		return 10_000, nil
	case "STABLE_RETAIL_95", "STABLE_RETAIL":
		return 9500, nil
	case "LESS_STABLE_RETAIL_90", "LESS_STABLE_RETAIL":
		return 9000, nil
	case "WHOLESALE_OPERATIONAL_50", "OPERATIONAL_50", "CORP_WHOLESALE_50":
		return 5000, nil
	case "SHORT_TERM_FINANCIAL_0", "OTHER_0", "ZERO":
		return 0, nil
	default:
		return 0, fmt.Errorf("%w: unsupported ASF tier %q", ErrInvalidBaselNSFRInput, tier)
	}
}

func resolveRSFFactorBps(tier NSFRRSFTier, override *int64) (int64, error) {
	if override != nil {
		if *override < 0 || *override > 10_000 {
			return 0, fmt.Errorf("%w: rsf_factor_bps_override (%d) out of [0, 10000]", ErrInvalidBaselNSFRInput, *override)
		}
		return *override, nil
	}
	switch strings.ToUpper(strings.TrimSpace(string(tier))) {
	case "CASH_AND_CB_RESERVES_0", "CASH_0", "CB_RESERVES_0":
		return 0, nil
	case "UNENCUMBERED_L1_HQLA_5", "L1_HQLA_5", "OBS_CREDIT_COMMITMENT_5", "OBS_5":
		return 500, nil
	case "FIN_LOANS_L1_SECURED_10", "FIN_L1_10":
		return 1000, nil
	case "L2A_HQLA_AND_SHORT_FIN_15", "L2A_HQLA_15":
		return 1500, nil
	case "L2B_HQLA_AND_6M_1Y_50", "L2B_HQLA_50", "LOANS_6M_1Y_50":
		return 5000, nil
	case "RESIDENTIAL_MORTGAGE_65", "MORTGAGE_65":
		return 6500, nil
	case "PERFORMING_LOANS_EQUITY_85", "PERFORMING_LOANS_85":
		return 8500, nil
	case "ENCUMBERED_NPL_OTHER_100", "OTHER_100", "NPL_100":
		return 10_000, nil
	default:
		return 0, fmt.Errorf("%w: unsupported RSF tier %q", ErrInvalidBaselNSFRInput, tier)
	}
}

// ComputeBaselNSFR evaluates the Basel III NSF30 Net Stable Funding Ratio (AvailableStableFundingMinor / RequiredStableFundingMinor)
// across regulatory ASF & RSF factor tiers in exact math/big rational and int64 minor-unit arithmetic.
func ComputeBaselNSFR(input BaselNSFRInput) (*BaselNSFRReport, error) {
	ccy := strings.ToUpper(strings.TrimSpace(input.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBaselNSFRInput, err)
	}
	if len(input.FundingItems) == 0 || len(input.AssetItems) == 0 {
		return nil, fmt.Errorf("%w: both funding_items and asset_items are required", ErrInvalidBaselNSFRInput)
	}

	asfRat := new(big.Rat)
	var totalFundingMinor int64
	for i, f := range input.FundingItems {
		if f.CarryingAmountMinor < 0 {
			return nil, fmt.Errorf("%w: funding_items[%d] negative carrying_amount_minor (%d)", ErrInvalidBaselNSFRInput, i, f.CarryingAmountMinor)
		}
		bps, err := resolveASFFactorBps(f.Tier, f.ASFFactorBpsOverride)
		if err != nil {
			return nil, fmt.Errorf("funding_items[%d]: %w", i, err)
		}
		var ok bool
		totalFundingMinor, ok = safeAddInt64(totalFundingMinor, f.CarryingAmountMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if f.CarryingAmountMinor > 0 && bps > 0 {
			asfRat.Add(asfRat, new(big.Rat).Mul(big.NewRat(f.CarryingAmountMinor, 1), big.NewRat(bps, 10_000)))
		}
	}

	rsfRat := new(big.Rat)
	var totalAssetsMinor int64
	for i, a := range input.AssetItems {
		if a.CarryingAmountMinor < 0 {
			return nil, fmt.Errorf("%w: asset_items[%d] negative carrying_amount_minor (%d)", ErrInvalidBaselNSFRInput, i, a.CarryingAmountMinor)
		}
		bps, err := resolveRSFFactorBps(a.Tier, a.RSFFactorBpsOverride)
		if err != nil {
			return nil, fmt.Errorf("asset_items[%d]: %w", i, err)
		}
		var ok bool
		totalAssetsMinor, ok = safeAddInt64(totalAssetsMinor, a.CarryingAmountMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if a.CarryingAmountMinor > 0 && bps > 0 {
			rsfRat.Add(rsfRat, new(big.Rat).Mul(big.NewRat(a.CarryingAmountMinor, 1), big.NewRat(bps, 10_000)))
		}
	}

	if rsfRat.Sign() <= 0 {
		return nil, fmt.Errorf("%w: required stable funding (RSF) must be > 0", ErrInvalidBaselNSFRInput)
	}

	asfMinor, err := RoundRatToInt64(asfRat, RoundDown)
	if err != nil {
		return nil, err
	}
	rsfMinor, err := ceilRatToInt64(rsfRat)
	if err != nil {
		return nil, err
	}

	nsfrBpsBig := new(big.Int).Quo(
		new(big.Int).Mul(big.NewInt(asfMinor), saccrBig1e4),
		big.NewInt(rsfMinor),
	)
	if !nsfrBpsBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	nsfrBps := nsfrBpsBig.Int64()

	surplusDeficit, ok := safeAddInt64(asfMinor, -rsfMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	instID := strings.TrimSpace(input.InstitutionID)
	if instID == "" {
		instID = "BASEL-NSFR-INST"
	}

	h := sha256.New()
	fmt.Fprintf(h, "NSF30|%s|%s|FUND=%d|ASSET=%d|ASF=%d|RSF=%d|BPS=%d",
		instID, ccy, totalFundingMinor, totalAssetsMinor, asfMinor, rsfMinor, nsfrBps)

	return &BaselNSFRReport{
		InstitutionID:                    instID,
		Currency:                         ccy,
		TotalCarryingFundingMinor:        totalFundingMinor,
		TotalCarryingAssetsMinor:         totalAssetsMinor,
		AvailableStableFundingMinor:      asfMinor,
		RequiredStableFundingMinor:       rsfMinor,
		NSFRBps:                          nsfrBps,
		StableFundingSurplusDeficitMinor: surplusDeficit,
		Compliant:                        asfMinor >= rsfMinor,
		AuditHashHex:                     hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 3. ISO 20022 pacs.009.001.10 Financial Institution Credit Transfer V10 Codec
//    (with SWIFT CBPR+ UndrlygCstmrCdtTrf Cover Payment & Nostro/Vostro Settlement)
// ============================================================================

// ISO20022Pacs009V10Namespace is the canonical ISO 20022 FinancialInstitutionCreditTransferV10 XML namespace.
const ISO20022Pacs009V10Namespace = "urn:iso:std:iso:20022:tech:xsd:pacs.009.001.10"

// Pacs009V10UnderlyingCustomerCreditTransfer models <UndrlygCstmrCdtTrf> (CreditTransferTransaction52)
// inside a SWIFT CBPR+ ISO 20022 pacs.009.001.10 cover payment (SttlmMtd = "COVE").
type Pacs009V10UnderlyingCustomerCreditTransfer struct {
	DebtorName            string `json:"debtor_name"`
	DebtorIBAN            string `json:"debtor_iban,omitempty"`
	DebtorAgentBIC        string `json:"debtor_agent_bic,omitempty"`
	CreditorAgentBIC      string `json:"creditor_agent_bic,omitempty"`
	CreditorName          string `json:"creditor_name"`
	CreditorIBAN          string `json:"creditor_iban,omitempty"`
	InstructedAmountMinor int64  `json:"instructed_amount_minor,omitempty"`
	InstructedCurrency    string `json:"instructed_currency,omitempty"`
	RemittanceInfo        string `json:"remittance_info,omitempty"`
}

// Pacs009V10Transaction models one <CdtTrfTxInf> (CreditTransferTransaction56) leg in Pacs009V10Document.
type Pacs009V10Transaction struct {
	InstructionID            string                                      `json:"instruction_id,omitempty"`
	EndToEndID               string                                      `json:"end_to_end_id"`
	TxID                     string                                      `json:"tx_id,omitempty"`
	UETR                     string                                      `json:"uetr"`
	ServiceLevelCode         string                                      `json:"service_level_code,omitempty"` // e.g. "G001", "G004" (SWIFT gpi / CBPR+ COV)
	SettlementPriority       string                                      `json:"settlement_priority,omitempty"` // "HIGH" or "NORM"
	AmountMinor              int64                                       `json:"amount_minor"`
	Currency                 string                                      `json:"currency"`
	SettlementDate           string                                      `json:"settlement_date,omitempty"`
	InstructingAgentBIC      string                                      `json:"instructing_agent_bic,omitempty"`
	InstructedAgentBIC       string                                      `json:"instructed_agent_bic,omitempty"`
	IntermediaryAgent1BIC    string                                      `json:"intermediary_agent1_bic,omitempty"`
	DebtorFIBIC              string                                      `json:"debtor_fi_bic"`
	DebtorFIName             string                                      `json:"debtor_fi_name,omitempty"`
	DebtorAccountIBAN        string                                      `json:"debtor_account_iban,omitempty"`
	DebtorAccountOtherID     string                                      `json:"debtor_account_other_id,omitempty"`
	CreditorFIBIC            string                                      `json:"creditor_fi_bic"`
	CreditorFIName           string                                      `json:"creditor_fi_name,omitempty"`
	CreditorAccountIBAN      string                                      `json:"creditor_account_iban,omitempty"`
	CreditorAccountOtherID   string                                      `json:"creditor_account_other_id,omitempty"`
	PurposeCode              string                                      `json:"purpose_code,omitempty"`
	RemittanceInfo           string                                      `json:"remittance_info,omitempty"`
	UnderlyingCustomerTransfer *Pacs009V10UnderlyingCustomerCreditTransfer `json:"underlying_customer_transfer,omitempty"`
}

// Pacs009V10Document represents an ISO 20022 pacs.009.001.10 FinancialInstitutionCreditTransferV10 document.
type Pacs009V10Document struct {
	Namespace                        string                  `json:"namespace"`
	MessageID                        string                  `json:"message_id"`
	CreationDateTime                 time.Time               `json:"creation_date_time"`
	SettlementDate                   string                  `json:"settlement_date"`
	SettlementMethod                 string                  `json:"settlement_method"` // "INDA", "INGA", "CLRG", "COVE"
	ClearingSystem                   string                  `json:"clearing_system,omitempty"`
	InstructingAgentBIC              string                  `json:"instructing_agent_bic"`
	InstructedAgentBIC               string                  `json:"instructed_agent_bic"`
	TotalInterbankSettlementMinor    int64                   `json:"total_interbank_settlement_minor,omitempty"`
	TotalInterbankSettlementCurrency string                  `json:"total_interbank_settlement_currency,omitempty"`
	Transactions                     []Pacs009V10Transaction `json:"transactions"`
}

// Pacs009V10TransferSpec parameterizes BuildPacs009V10FITransfer for direct FI-to-FI or COVE cover transfers.
type Pacs009V10TransferSpec struct {
	MessageID                  string                                      `json:"message_id"`
	CreationDateTime           time.Time                                   `json:"creation_date_time,omitempty"`
	SettlementDate             string                                      `json:"settlement_date,omitempty"`
	SettlementMethod           string                                      `json:"settlement_method,omitempty"` // defaults to "COVE" when UnderlyingCustomerTransfer != nil, else "INDA"
	ClearingSystem             string                                      `json:"clearing_system,omitempty"`
	InstructingAgentBIC        string                                      `json:"instructing_agent_bic"`
	InstructedAgentBIC         string                                      `json:"instructed_agent_bic"`
	IntermediaryAgent1BIC      string                                      `json:"intermediary_agent1_bic,omitempty"`
	InstructionID              string                                      `json:"instruction_id,omitempty"`
	EndToEndID                 string                                      `json:"end_to_end_id"`
	TxID                       string                                      `json:"tx_id,omitempty"`
	UETR                       string                                      `json:"uetr,omitempty"` // auto-derived deterministically if omitted
	ServiceLevelCode           string                                      `json:"service_level_code,omitempty"`
	SettlementPriority         string                                      `json:"settlement_priority,omitempty"`
	AmountMinor                int64                                       `json:"amount_minor"`
	Currency                   string                                      `json:"currency"`
	DebtorFIBIC                string                                      `json:"debtor_fi_bic"`
	DebtorFIName               string                                      `json:"debtor_fi_name,omitempty"`
	DebtorAccountIBAN          string                                      `json:"debtor_account_iban,omitempty"`
	DebtorAccountOtherID       string                                      `json:"debtor_account_other_id,omitempty"`
	CreditorFIBIC              string                                      `json:"creditor_fi_bic"`
	CreditorFIName             string                                      `json:"creditor_fi_name,omitempty"`
	CreditorAccountIBAN        string                                      `json:"creditor_account_iban,omitempty"`
	CreditorAccountOtherID     string                                      `json:"creditor_account_other_id,omitempty"`
	PurposeCode                string                                      `json:"purpose_code,omitempty"`
	RemittanceInfo             string                                      `json:"remittance_info,omitempty"`
	UnderlyingCustomerTransfer *Pacs009V10UnderlyingCustomerCreditTransfer `json:"underlying_customer_transfer,omitempty"`
}

// BuildPacs009V10FITransfer constructs and strictly validates a single-leg (or CBPR+ COVE cover-payment) Pacs009V10Document.
func BuildPacs009V10FITransfer(spec Pacs009V10TransferSpec) (*Pacs009V10Document, error) {
	cre := spec.CreationDateTime
	if cre.IsZero() {
		cre = time.Now().UTC()
	}
	sttlmDt := strings.TrimSpace(spec.SettlementDate)
	if sttlmDt == "" {
		sttlmDt = cre.UTC().Format("2006-01-02")
	}
	mtd := strings.ToUpper(strings.TrimSpace(spec.SettlementMethod))
	if mtd == "" {
		if spec.UnderlyingCustomerTransfer != nil {
			mtd = "COVE"
		} else if strings.TrimSpace(spec.ClearingSystem) != "" {
			mtd = "CLRG"
		} else {
			mtd = "INDA"
		}
	}
	uetr := strings.TrimSpace(spec.UETR)
	if uetr == "" {
		uetr = DeterministicUETR("pacs.009.001.10|" + strings.TrimSpace(spec.MessageID) + "|" + strings.TrimSpace(spec.EndToEndID))
	}
	svcLvl := strings.TrimSpace(spec.ServiceLevelCode)
	if svcLvl == "" && mtd == "COVE" {
		svcLvl = "G004"
	}

	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	doc := &Pacs009V10Document{
		Namespace:                        ISO20022Pacs009V10Namespace,
		MessageID:                        strings.TrimSpace(spec.MessageID),
		CreationDateTime:                 cre.UTC(),
		SettlementDate:                   sttlmDt,
		SettlementMethod:                 mtd,
		ClearingSystem:                   strings.ToUpper(strings.TrimSpace(spec.ClearingSystem)),
		InstructingAgentBIC:              strings.TrimSpace(spec.InstructingAgentBIC),
		InstructedAgentBIC:               strings.TrimSpace(spec.InstructedAgentBIC),
		TotalInterbankSettlementMinor:    spec.AmountMinor,
		TotalInterbankSettlementCurrency: cur,
		Transactions: []Pacs009V10Transaction{{
			InstructionID:              strings.TrimSpace(spec.InstructionID),
			EndToEndID:                 strings.TrimSpace(spec.EndToEndID),
			TxID:                       strings.TrimSpace(spec.TxID),
			UETR:                       uetr,
			ServiceLevelCode:           svcLvl,
			SettlementPriority:         strings.ToUpper(strings.TrimSpace(spec.SettlementPriority)),
			AmountMinor:                spec.AmountMinor,
			Currency:                   cur,
			SettlementDate:             sttlmDt,
			InstructingAgentBIC:        strings.TrimSpace(spec.InstructingAgentBIC),
			InstructedAgentBIC:         strings.TrimSpace(spec.InstructedAgentBIC),
			IntermediaryAgent1BIC:      strings.TrimSpace(spec.IntermediaryAgent1BIC),
			DebtorFIBIC:                strings.TrimSpace(spec.DebtorFIBIC),
			DebtorFIName:               strings.TrimSpace(spec.DebtorFIName),
			DebtorAccountIBAN:          strings.TrimSpace(spec.DebtorAccountIBAN),
			DebtorAccountOtherID:       strings.TrimSpace(spec.DebtorAccountOtherID),
			CreditorFIBIC:              strings.TrimSpace(spec.CreditorFIBIC),
			CreditorFIName:             strings.TrimSpace(spec.CreditorFIName),
			CreditorAccountIBAN:        strings.TrimSpace(spec.CreditorAccountIBAN),
			CreditorAccountOtherID:     strings.TrimSpace(spec.CreditorAccountOtherID),
			PurposeCode:                strings.ToUpper(strings.TrimSpace(spec.PurposeCode)),
			RemittanceInfo:             strings.TrimSpace(spec.RemittanceInfo),
			UnderlyingCustomerTransfer: spec.UnderlyingCustomerTransfer,
		}},
	}

	// Validate via round-trip XML marshaling check so returned Pacs009V10Document is guaranteed canonical.
	xmlBytes, err := MarshalPacs009V10XML(doc)
	if err != nil {
		return nil, err
	}
	return ParsePacs009V10XML(xmlBytes)
}

type xmlPacs009V10Envelope struct {
	XMLName  xml.Name          `xml:"Document"`
	Xmlns    string            `xml:"xmlns,attr"`
	FICdtTrf xmlPacs009V10Root `xml:"FICdtTrf"`
}

type xmlPacs009V10Root struct {
	GrpHdr      xmlPacs009GrpHdr        `xml:"GrpHdr"`
	CdtTrfTxInf []xmlPacs009V10CdtTrfTx `xml:"CdtTrfTxInf"`
}

type xmlPacs009V10SvcLvl struct {
	Cd string `xml:"Cd"`
}

type xmlPacs009V10PmtTpInf struct {
	SvcLvl *xmlPacs009V10SvcLvl `xml:"SvcLvl,omitempty"`
}

type xmlPacs009V10AcctChoice struct {
	Id xmlCamt053AcctID `xml:"Id"`
}

type xmlPacs009V10Purp struct {
	Cd string `xml:"Cd"`
}

type xmlPacs009V10UndrlygCstmr struct {
	Dbtr     *xmlPain001Party         `xml:"Dbtr,omitempty"`
	DbtrAcct *xmlPacs009V10AcctChoice `xml:"DbtrAcct,omitempty"`
	DbtrAgt  *xmlPacs009FIAgent       `xml:"DbtrAgt,omitempty"`
	CdtrAgt  *xmlPacs009FIAgent       `xml:"CdtrAgt,omitempty"`
	Cdtr     *xmlPain001Party         `xml:"Cdtr,omitempty"`
	CdtrAcct *xmlPacs009V10AcctChoice `xml:"CdtrAcct,omitempty"`
	RmtInf   *xmlPain001RmtInf        `xml:"RmtInf,omitempty"`
	InstdAmt *xmlActiveCurrencyAndAmt `xml:"InstdAmt,omitempty"`
}

type xmlPacs009V10CdtTrfTx struct {
	PmtId              xmlPacs009PmtID            `xml:"PmtId"`
	PmtTpInf           *xmlPacs009V10PmtTpInf     `xml:"PmtTpInf,omitempty"`
	IntrBkSttlmAmt     xmlActiveCurrencyAndAmt    `xml:"IntrBkSttlmAmt"`
	IntrBkSttlmDt      string                     `xml:"IntrBkSttlmDt,omitempty"`
	SttlmPrty          string                     `xml:"SttlmPrty,omitempty"`
	InstgAgt           *xmlPacs009FIAgent         `xml:"InstgAgt,omitempty"`
	InstdAgt           *xmlPacs009FIAgent         `xml:"InstdAgt,omitempty"`
	IntrmyAgt1         *xmlPacs009FIAgent         `xml:"IntrmyAgt1,omitempty"`
	Dbtr               xmlPacs009FIAgent          `xml:"Dbtr"`
	DbtrAcct           *xmlPacs009V10AcctChoice   `xml:"DbtrAcct,omitempty"`
	Cdtr               xmlPacs009FIAgent          `xml:"Cdtr"`
	CdtrAcct           *xmlPacs009V10AcctChoice   `xml:"CdtrAcct,omitempty"`
	Purp               *xmlPacs009V10Purp         `xml:"Purp,omitempty"`
	RmtInf             *xmlPain001RmtInf          `xml:"RmtInf,omitempty"`
	UndrlygCstmrCdtTrf *xmlPacs009V10UndrlygCstmr `xml:"UndrlygCstmrCdtTrf,omitempty"`
}

func buildPacs009V10AcctChoice(ibanRaw, otherRaw, fieldName string) (*xmlPacs009V10AcctChoice, error) {
	ib := strings.TrimSpace(ibanRaw)
	ot := strings.TrimSpace(otherRaw)
	if ib == "" && ot == "" {
		return nil, nil
	}
	if ib != "" && ot != "" {
		return nil, fmt.Errorf("%w: %s cannot specify both IBAN and OtherID", ErrInvalidPacs009V10, fieldName)
	}
	if ib != "" {
		norm, err := normalizeIBANElectronic(ib)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidPacs009V10, fieldName, err)
		}
		return &xmlPacs009V10AcctChoice{Id: xmlCamt053AcctID{IBAN: norm}}, nil
	}
	return &xmlPacs009V10AcctChoice{Id: xmlCamt053AcctID{Othr: &xmlPacsAcctOthr{Id: ot}}}, nil
}

// MarshalPacs009V10XML validates and encodes an ISO 20022 pacs.009.001.10 FinancialInstitutionCreditTransferV10 XML document.
func MarshalPacs009V10XML(doc *Pacs009V10Document) ([]byte, error) {
	if doc == nil {
		return nil, fmt.Errorf("%w: nil Pacs009V10Document", ErrInvalidPacs009V10)
	}
	msgID := strings.TrimSpace(doc.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: GrpHdr.MsgId is required", ErrInvalidPacs009V10)
	}
	if len(doc.Transactions) == 0 {
		return nil, fmt.Errorf("%w: at least one CdtTrfTxInf transaction is required", ErrInvalidPacs009V10)
	}

	instgBIC := strings.TrimSpace(doc.InstructingAgentBIC)
	if err := ValidateBICFI(instgBIC); err != nil {
		return nil, fmt.Errorf("%w: InstructingAgentBIC: %w", ErrInvalidPacs009V10, err)
	}
	instdBIC := strings.TrimSpace(doc.InstructedAgentBIC)
	if err := ValidateBICFI(instdBIC); err != nil {
		return nil, fmt.Errorf("%w: InstructedAgentBIC: %w", ErrInvalidPacs009V10, err)
	}

	creTime := doc.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}
	sttlmDt := strings.TrimSpace(doc.SettlementDate)
	if sttlmDt == "" {
		sttlmDt = creTime.UTC().Format("2006-01-02")
	} else {
		var err error
		sttlmDt, err = parseISODateStrict(sttlmDt, "IntrBkSttlmDt")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
		}
	}

	clrSys := strings.ToUpper(strings.TrimSpace(doc.ClearingSystem))
	sttlmMtd := strings.ToUpper(strings.TrimSpace(doc.SettlementMethod))
	if sttlmMtd == "" {
		if clrSys != "" {
			sttlmMtd = "CLRG"
		} else {
			sttlmMtd = "INDA"
		}
	}
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: unsupported SttlmMtd %q (expected CLRG, INDA, INGA, or COVE)", ErrInvalidPacs009V10, sttlmMtd)
	}

	seenE2E := make(map[string]struct{}, len(doc.Transactions))
	seenUETR := make(map[string]struct{}, len(doc.Transactions))
	xmlTxs := make([]xmlPacs009V10CdtTrfTx, 0, len(doc.Transactions))

	var firstCur string
	homogeneous := true
	var sumMinor int64

	for i, tx := range doc.Transactions {
		e2e := strings.TrimSpace(tx.EndToEndID)
		if e2e == "" {
			return nil, fmt.Errorf("%w: tx[%d] EndToEndId is required", ErrInvalidPacs009V10, i)
		}
		if _, dup := seenE2E[e2e]; dup {
			return nil, fmt.Errorf("%w: duplicate EndToEndId %q", ErrInvalidPacs009V10, e2e)
		}
		seenE2E[e2e] = struct{}{}

		uetr := strings.TrimSpace(tx.UETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: tx[%d]: %w", ErrInvalidPacs009V10, i, err)
		}
		if _, dup := seenUETR[uetr]; dup {
			return nil, fmt.Errorf("%w: duplicate UETR %s", ErrInvalidPacs009V10, uetr)
		}
		seenUETR[uetr] = struct{}{}

		if sttlmMtd == "COVE" && tx.UnderlyingCustomerTransfer == nil {
			return nil, fmt.Errorf("%w: tx[%d] SttlmMtd=COVE requires UndrlygCstmrCdtTrf", ErrInvalidPacs009V10, i)
		}

		cur := strings.ToUpper(strings.TrimSpace(tx.Currency))
		if _, err := CurrencyMinorDigits(cur); err != nil {
			return nil, fmt.Errorf("%w: tx[%d]: %w", ErrInvalidPacs009V10, i, err)
		}
		if tx.AmountMinor <= 0 {
			return nil, fmt.Errorf("%w: tx[%d] IntrBkSttlmAmt (%d) must be > 0", ErrInvalidPacs009V10, i, tx.AmountMinor)
		}
		amtStr, err := FormatMinorAmount(tx.AmountMinor, cur)
		if err != nil {
			return nil, err
		}

		if i == 0 {
			firstCur = cur
			sumMinor = tx.AmountMinor
		} else if cur != firstCur {
			homogeneous = false
		} else if homogeneous {
			nextSum, ok := safeAddInt64(sumMinor, tx.AmountMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			sumMinor = nextSum
		}

		dbtrBIC := strings.TrimSpace(tx.DebtorFIBIC)
		if err := ValidateBICFI(dbtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].DebtorFIBIC: %w", ErrInvalidPacs009V10, i, err)
		}
		cdtrBIC := strings.TrimSpace(tx.CreditorFIBIC)
		if err := ValidateBICFI(cdtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].CreditorFIBIC: %w", ErrInvalidPacs009V10, i, err)
		}

		txInstg := strings.TrimSpace(tx.InstructingAgentBIC)
		if txInstg == "" {
			txInstg = instgBIC
		} else if err := ValidateBICFI(txInstg); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].InstructingAgentBIC: %w", ErrInvalidPacs009V10, i, err)
		}
		txInstd := strings.TrimSpace(tx.InstructedAgentBIC)
		if txInstd == "" {
			txInstd = instdBIC
		} else if err := ValidateBICFI(txInstd); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].InstructedAgentBIC: %w", ErrInvalidPacs009V10, i, err)
		}

		var intrmy1 *xmlPacs009FIAgent
		if iBIC := strings.TrimSpace(tx.IntermediaryAgent1BIC); iBIC != "" {
			if err := ValidateBICFI(iBIC); err != nil {
				return nil, fmt.Errorf("%w: tx[%d].IntermediaryAgent1BIC: %w", ErrInvalidPacs009V10, i, err)
			}
			intrmy1 = &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: iBIC}}
		}

		dbtrAcct, err := buildPacs009V10AcctChoice(tx.DebtorAccountIBAN, tx.DebtorAccountOtherID, fmt.Sprintf("tx[%d].DbtrAcct", i))
		if err != nil {
			return nil, err
		}
		cdtrAcct, err := buildPacs009V10AcctChoice(tx.CreditorAccountIBAN, tx.CreditorAccountOtherID, fmt.Sprintf("tx[%d].CdtrAcct", i))
		if err != nil {
			return nil, err
		}

		var pmtTp *xmlPacs009V10PmtTpInf
		if svc := strings.TrimSpace(tx.ServiceLevelCode); svc != "" {
			pmtTp = &xmlPacs009V10PmtTpInf{SvcLvl: &xmlPacs009V10SvcLvl{Cd: svc}}
		}

		prty := strings.ToUpper(strings.TrimSpace(tx.SettlementPriority))
		if prty != "" && prty != "HIGH" && prty != "NORM" && prty != "URGT" {
			return nil, fmt.Errorf("%w: tx[%d] invalid SttlmPrty %q", ErrInvalidPacs009V10, i, prty)
		}

		txSttlmDt := strings.TrimSpace(tx.SettlementDate)
		if txSttlmDt == "" {
			txSttlmDt = sttlmDt
		} else {
			txSttlmDt, err = parseISODateStrict(txSttlmDt, fmt.Sprintf("tx[%d].IntrBkSttlmDt", i))
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
			}
		}

		var purp *xmlPacs009V10Purp
		if p := strings.ToUpper(strings.TrimSpace(tx.PurposeCode)); p != "" {
			purp = &xmlPacs009V10Purp{Cd: p}
		}

		var rmt *xmlPain001RmtInf
		if r := strings.TrimSpace(tx.RemittanceInfo); r != "" {
			rmt = &xmlPain001RmtInf{Ustrd: r}
		}

		var undrlyg *xmlPacs009V10UndrlygCstmr
		if u := tx.UnderlyingCustomerTransfer; u != nil {
			uDbtrNm := strings.TrimSpace(u.DebtorName)
			uCdtrNm := strings.TrimSpace(u.CreditorName)
			if uDbtrNm == "" || uCdtrNm == "" {
				return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf requires non-empty DebtorName and CreditorName", ErrInvalidPacs009V10, i)
			}
			undrlyg = &xmlPacs009V10UndrlygCstmr{
				Dbtr: &xmlPain001Party{Nm: uDbtrNm},
				Cdtr: &xmlPain001Party{Nm: uCdtrNm},
			}
			if u.DebtorIBAN != "" {
				norm, err := normalizeIBANElectronic(u.DebtorIBAN)
				if err != nil {
					return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf.DebtorIBAN: %w", ErrInvalidPacs009V10, i, err)
				}
				undrlyg.DbtrAcct = &xmlPacs009V10AcctChoice{Id: xmlCamt053AcctID{IBAN: norm}}
			}
			if u.CreditorIBAN != "" {
				norm, err := normalizeIBANElectronic(u.CreditorIBAN)
				if err != nil {
					return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf.CreditorIBAN: %w", ErrInvalidPacs009V10, i, err)
				}
				undrlyg.CdtrAcct = &xmlPacs009V10AcctChoice{Id: xmlCamt053AcctID{IBAN: norm}}
			}
			if b := strings.TrimSpace(u.DebtorAgentBIC); b != "" {
				if err := ValidateBICFI(b); err != nil {
					return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf.DebtorAgentBIC: %w", ErrInvalidPacs009V10, i, err)
				}
				undrlyg.DbtrAgt = &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: b}}
			}
			if b := strings.TrimSpace(u.CreditorAgentBIC); b != "" {
				if err := ValidateBICFI(b); err != nil {
					return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf.CreditorAgentBIC: %w", ErrInvalidPacs009V10, i, err)
				}
				undrlyg.CdtrAgt = &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: b}}
			}
			if u.InstructedAmountMinor > 0 {
				uCur := strings.ToUpper(strings.TrimSpace(u.InstructedCurrency))
				if uCur == "" {
					uCur = cur
				}
				uAmtStr, err := FormatMinorAmount(u.InstructedAmountMinor, uCur)
				if err != nil {
					return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf.InstructedCurrency: %w", ErrInvalidPacs009V10, i, err)
				}
				undrlyg.InstdAmt = &xmlActiveCurrencyAndAmt{Ccy: uCur, Value: uAmtStr}
			}
			if ur := strings.TrimSpace(u.RemittanceInfo); ur != "" {
				undrlyg.RmtInf = &xmlPain001RmtInf{Ustrd: ur}
			}
		}

		xmlTxs = append(xmlTxs, xmlPacs009V10CdtTrfTx{
			PmtId: xmlPacs009PmtID{
				InstrId:    strings.TrimSpace(tx.InstructionID),
				EndToEndId: e2e,
				TxId:       strings.TrimSpace(tx.TxID),
				UETR:       uetr,
			},
			PmtTpInf:       pmtTp,
			IntrBkSttlmAmt: xmlActiveCurrencyAndAmt{Ccy: cur, Value: amtStr},
			IntrBkSttlmDt:  txSttlmDt,
			SttlmPrty:      prty,
			InstgAgt:       &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: txInstg}},
			InstdAgt:       &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: txInstd}},
			IntrmyAgt1:     intrmy1,
			Dbtr: xmlPacs009FIAgent{
				FinInstnId: xmlPacs009FinInstnID{
					BICFI: dbtrBIC,
					Nm:    strings.TrimSpace(tx.DebtorFIName),
				},
			},
			DbtrAcct: dbtrAcct,
			Cdtr: xmlPacs009FIAgent{
				FinInstnId: xmlPacs009FinInstnID{
					BICFI: cdtrBIC,
					Nm:    strings.TrimSpace(tx.CreditorFIName),
				},
			},
			CdtrAcct:           cdtrAcct,
			Purp:               purp,
			RmtInf:             rmt,
			UndrlygCstmrCdtTrf: undrlyg,
		})
	}

	var hdrTotal *xmlActiveCurrencyAndAmt
	if homogeneous {
		totStr, err := FormatMinorAmount(sumMinor, firstCur)
		if err != nil {
			return nil, err
		}
		hdrTotal = &xmlActiveCurrencyAndAmt{Ccy: firstCur, Value: totStr}
	}

	var clrSysElem *xmlClrSysID
	if clrSys != "" {
		clrSysElem = &xmlClrSysID{Cd: clrSys}
	}

	env := xmlPacs009V10Envelope{
		Xmlns: ISO20022Pacs009V10Namespace,
		FICdtTrf: xmlPacs009V10Root{
			GrpHdr: xmlPacs009GrpHdr{
				MsgId:             msgID,
				CreDtTm:           formatRFC3339UTC(creTime),
				NbOfTxs:           strconv.Itoa(len(xmlTxs)),
				TtlIntrBkSttlmAmt: hdrTotal,
				IntrBkSttlmDt:     sttlmDt,
				SttlmInf: xmlPacsSttlmInf{
					SttlmMtd: sttlmMtd,
					ClrSys:   clrSysElem,
				},
				InstgAgt: &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instgBIC}},
				InstdAgt: &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instdBIC}},
			},
			CdtTrfTxInf: xmlTxs,
		},
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(env); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func parsePacs009V10AcctChoice(ac *xmlPacs009V10AcctChoice, fieldName string) (iban string, other string, err error) {
	if ac == nil {
		return "", "", nil
	}
	ib := strings.TrimSpace(ac.Id.IBAN)
	var ot string
	if ac.Id.Othr != nil {
		ot = strings.TrimSpace(ac.Id.Othr.Id)
	}
	if ib != "" && ot != "" {
		return "", "", fmt.Errorf("%w: %s cannot contain both IBAN and Othr/Id", ErrInvalidPacs009V10, fieldName)
	}
	if ib != "" {
		norm, err := normalizeIBANElectronic(ib)
		if err != nil {
			return "", "", fmt.Errorf("%w: %s: %w", ErrInvalidPacs009V10, fieldName, err)
		}
		return norm, "", nil
	}
	return "", ot, nil
}

// ParsePacs009V10XML parses and strictly validates an ISO 20022 pacs.009.001.10 XML document
// (urn:iso:std:iso:20022:tech:xsd:pacs.009.001.10), verifying namespace, BICFIs, RFC 4122 UUIDv4 UETRs,
// exact ISO 4217 minor-unit decimal scales, header TtlIntrBkSttlmAmt conservation, and COVE UndrlygCstmrCdtTrf details.
func ParsePacs009V10XML(xmlBytes []byte) (*Pacs009V10Document, error) {
	var env xmlPacs009V10Envelope
	if err := xml.Unmarshal(xmlBytes, &env); err != nil {
		return nil, fmt.Errorf("%w: xml decode error: %v", ErrInvalidPacs009V10, err)
	}
	if env.XMLName.Local != "Document" || env.XMLName.Space != ISO20022Pacs009V10Namespace {
		return nil, fmt.Errorf("%w: unexpected XML namespace %q (expected %q)",
			ErrInvalidPacs009V10, env.XMLName.Space, ISO20022Pacs009V10Namespace)
	}

	hdr := env.FICdtTrf.GrpHdr
	msgID := strings.TrimSpace(hdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing GrpHdr.MsgId", ErrInvalidPacs009V10)
	}
	creDt, err := parseRFC3339Strict(hdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
	}
	hdrCount, err := parseStrictPositiveCount(hdr.NbOfTxs, "GrpHdr.NbOfTxs")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
	}
	rawTxs := env.FICdtTrf.CdtTrfTxInf
	if len(rawTxs) != hdrCount {
		return nil, fmt.Errorf("%w: GrpHdr.NbOfTxs (%d) != CdtTrfTxInf count (%d)", ErrInvalidPacs009V10, hdrCount, len(rawTxs))
	}

	sttlmDtRaw := strings.TrimSpace(hdr.IntrBkSttlmDt)
	if sttlmDtRaw == "" {
		sttlmDtRaw = strings.TrimSpace(rawTxs[0].IntrBkSttlmDt)
	}
	sttlmDt, err := parseISODateStrict(sttlmDtRaw, "IntrBkSttlmDt")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
	}

	sttlmMtd := strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.SttlmMtd))
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: invalid SttlmMtd %q", ErrInvalidPacs009V10, hdr.SttlmInf.SttlmMtd)
	}
	var clrSys string
	if hdr.SttlmInf.ClrSys != nil {
		clrSys = strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.ClrSys.Cd))
	}

	var instgBIC, instdBIC string
	if hdr.InstgAgt != nil {
		instgBIC = strings.TrimSpace(hdr.InstgAgt.FinInstnId.BICFI)
	}
	if instgBIC == "" && rawTxs[0].InstgAgt != nil {
		instgBIC = strings.TrimSpace(rawTxs[0].InstgAgt.FinInstnId.BICFI)
	}
	if err := ValidateBICFI(instgBIC); err != nil {
		return nil, fmt.Errorf("%w: InstgAgt.BICFI: %w", ErrInvalidPacs009V10, err)
	}

	if hdr.InstdAgt != nil {
		instdBIC = strings.TrimSpace(hdr.InstdAgt.FinInstnId.BICFI)
	}
	if instdBIC == "" && rawTxs[0].InstdAgt != nil {
		instdBIC = strings.TrimSpace(rawTxs[0].InstdAgt.FinInstnId.BICFI)
	}
	if err := ValidateBICFI(instdBIC); err != nil {
		return nil, fmt.Errorf("%w: InstdAgt.BICFI: %w", ErrInvalidPacs009V10, err)
	}

	seenE2E := make(map[string]struct{}, len(rawTxs))
	seenUETR := make(map[string]struct{}, len(rawTxs))
	parsedTxs := make([]Pacs009V10Transaction, 0, len(rawTxs))

	var firstCur string
	homogeneous := true
	var sumMinor int64

	for i, xtx := range rawTxs {
		e2e := strings.TrimSpace(xtx.PmtId.EndToEndId)
		if e2e == "" {
			return nil, fmt.Errorf("%w: tx[%d] missing EndToEndId", ErrInvalidPacs009V10, i)
		}
		if _, dup := seenE2E[e2e]; dup {
			return nil, fmt.Errorf("%w: duplicate EndToEndId %q", ErrInvalidPacs009V10, e2e)
		}
		seenE2E[e2e] = struct{}{}

		uetr := strings.TrimSpace(xtx.PmtId.UETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: tx[%d]: %w", ErrInvalidPacs009V10, i, err)
		}
		if _, dup := seenUETR[uetr]; dup {
			return nil, fmt.Errorf("%w: duplicate UETR %s", ErrInvalidPacs009V10, uetr)
		}
		seenUETR[uetr] = struct{}{}

		if sttlmMtd == "COVE" && xtx.UndrlygCstmrCdtTrf == nil {
			return nil, fmt.Errorf("%w: tx[%d] SttlmMtd=COVE requires UndrlygCstmrCdtTrf", ErrInvalidPacs009V10, i)
		}

		cur := strings.ToUpper(strings.TrimSpace(xtx.IntrBkSttlmAmt.Ccy))
		amtMinor, err := parseStrictMinorAmountExactScale(xtx.IntrBkSttlmAmt.Value, cur, fmt.Sprintf("tx[%d].IntrBkSttlmAmt", i))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
		}

		if i == 0 {
			firstCur = cur
			sumMinor = amtMinor
		} else if cur != firstCur {
			homogeneous = false
		} else if homogeneous {
			nextSum, ok := safeAddInt64(sumMinor, amtMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			sumMinor = nextSum
		}

		dbtrBIC := strings.TrimSpace(xtx.Dbtr.FinInstnId.BICFI)
		if err := ValidateBICFI(dbtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].Dbtr.BICFI: %w", ErrInvalidPacs009V10, i, err)
		}
		cdtrBIC := strings.TrimSpace(xtx.Cdtr.FinInstnId.BICFI)
		if err := ValidateBICFI(cdtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].Cdtr.BICFI: %w", ErrInvalidPacs009V10, i, err)
		}

		txInstg := instgBIC
		if xtx.InstgAgt != nil && strings.TrimSpace(xtx.InstgAgt.FinInstnId.BICFI) != "" {
			txInstg = strings.TrimSpace(xtx.InstgAgt.FinInstnId.BICFI)
			if err := ValidateBICFI(txInstg); err != nil {
				return nil, fmt.Errorf("%w: tx[%d].InstgAgt.BICFI: %w", ErrInvalidPacs009V10, i, err)
			}
		}
		txInstd := instdBIC
		if xtx.InstdAgt != nil && strings.TrimSpace(xtx.InstdAgt.FinInstnId.BICFI) != "" {
			txInstd = strings.TrimSpace(xtx.InstdAgt.FinInstnId.BICFI)
			if err := ValidateBICFI(txInstd); err != nil {
				return nil, fmt.Errorf("%w: tx[%d].InstdAgt.BICFI: %w", ErrInvalidPacs009V10, i, err)
			}
		}

		var intrmy1BIC string
		if xtx.IntrmyAgt1 != nil && strings.TrimSpace(xtx.IntrmyAgt1.FinInstnId.BICFI) != "" {
			intrmy1BIC = strings.TrimSpace(xtx.IntrmyAgt1.FinInstnId.BICFI)
			if err := ValidateBICFI(intrmy1BIC); err != nil {
				return nil, fmt.Errorf("%w: tx[%d].IntrmyAgt1.BICFI: %w", ErrInvalidPacs009V10, i, err)
			}
		}

		dbtrIBAN, dbtrOther, err := parsePacs009V10AcctChoice(xtx.DbtrAcct, fmt.Sprintf("tx[%d].DbtrAcct", i))
		if err != nil {
			return nil, err
		}
		cdtrIBAN, cdtrOther, err := parsePacs009V10AcctChoice(xtx.CdtrAcct, fmt.Sprintf("tx[%d].CdtrAcct", i))
		if err != nil {
			return nil, err
		}

		txDt := sttlmDt
		if rawDt := strings.TrimSpace(xtx.IntrBkSttlmDt); rawDt != "" {
			txDt, err = parseISODateStrict(rawDt, fmt.Sprintf("tx[%d].IntrBkSttlmDt", i))
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
			}
		}

		var svcLvl, purpCd, rmt string
		if xtx.PmtTpInf != nil && xtx.PmtTpInf.SvcLvl != nil {
			svcLvl = strings.TrimSpace(xtx.PmtTpInf.SvcLvl.Cd)
		}
		if xtx.Purp != nil {
			purpCd = strings.ToUpper(strings.TrimSpace(xtx.Purp.Cd))
		}
		if xtx.RmtInf != nil {
			rmt = strings.TrimSpace(xtx.RmtInf.Ustrd)
		}

		var undrlyg *Pacs009V10UnderlyingCustomerCreditTransfer
		if xu := xtx.UndrlygCstmrCdtTrf; xu != nil {
			u := &Pacs009V10UnderlyingCustomerCreditTransfer{}
			if xu.Dbtr != nil {
				u.DebtorName = strings.TrimSpace(xu.Dbtr.Nm)
			}
			if xu.Cdtr != nil {
				u.CreditorName = strings.TrimSpace(xu.Cdtr.Nm)
			}
			if u.DebtorName == "" || u.CreditorName == "" {
				return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf missing Dbtr/Cdtr name", ErrInvalidPacs009V10, i)
			}
			if xu.DbtrAcct != nil {
				uIBAN, _, err := parsePacs009V10AcctChoice(xu.DbtrAcct, fmt.Sprintf("tx[%d].UndrlygCstmrCdtTrf.DbtrAcct", i))
				if err != nil {
					return nil, err
				}
				u.DebtorIBAN = uIBAN
			}
			if xu.CdtrAcct != nil {
				uIBAN, _, err := parsePacs009V10AcctChoice(xu.CdtrAcct, fmt.Sprintf("tx[%d].UndrlygCstmrCdtTrf.CdtrAcct", i))
				if err != nil {
					return nil, err
				}
				u.CreditorIBAN = uIBAN
			}
			if xu.DbtrAgt != nil && strings.TrimSpace(xu.DbtrAgt.FinInstnId.BICFI) != "" {
				b := strings.TrimSpace(xu.DbtrAgt.FinInstnId.BICFI)
				if err := ValidateBICFI(b); err != nil {
					return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf.DbtrAgt: %w", ErrInvalidPacs009V10, i, err)
				}
				u.DebtorAgentBIC = b
			}
			if xu.CdtrAgt != nil && strings.TrimSpace(xu.CdtrAgt.FinInstnId.BICFI) != "" {
				b := strings.TrimSpace(xu.CdtrAgt.FinInstnId.BICFI)
				if err := ValidateBICFI(b); err != nil {
					return nil, fmt.Errorf("%w: tx[%d].UndrlygCstmrCdtTrf.CdtrAgt: %w", ErrInvalidPacs009V10, i, err)
				}
				u.CreditorAgentBIC = b
			}
			if xu.InstdAmt != nil {
				uCur := strings.ToUpper(strings.TrimSpace(xu.InstdAmt.Ccy))
				uMinor, err := parseStrictMinorAmountExactScale(xu.InstdAmt.Value, uCur, fmt.Sprintf("tx[%d].UndrlygCstmrCdtTrf.InstdAmt", i))
				if err != nil {
					return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
				}
				u.InstructedCurrency = uCur
				u.InstructedAmountMinor = uMinor
			}
			if xu.RmtInf != nil {
				u.RemittanceInfo = strings.TrimSpace(xu.RmtInf.Ustrd)
			}
			undrlyg = u
		}

		parsedTxs = append(parsedTxs, Pacs009V10Transaction{
			InstructionID:              strings.TrimSpace(xtx.PmtId.InstrId),
			EndToEndID:                 e2e,
			TxID:                       strings.TrimSpace(xtx.PmtId.TxId),
			UETR:                       uetr,
			ServiceLevelCode:           svcLvl,
			SettlementPriority:         strings.ToUpper(strings.TrimSpace(xtx.SttlmPrty)),
			AmountMinor:                amtMinor,
			Currency:                   cur,
			SettlementDate:             txDt,
			InstructingAgentBIC:        txInstg,
			InstructedAgentBIC:         txInstd,
			IntermediaryAgent1BIC:      intrmy1BIC,
			DebtorFIBIC:                dbtrBIC,
			DebtorFIName:               strings.TrimSpace(xtx.Dbtr.FinInstnId.Nm),
			DebtorAccountIBAN:          dbtrIBAN,
			DebtorAccountOtherID:       dbtrOther,
			CreditorFIBIC:              cdtrBIC,
			CreditorFIName:             strings.TrimSpace(xtx.Cdtr.FinInstnId.Nm),
			CreditorAccountIBAN:        cdtrIBAN,
			CreditorAccountOtherID:     cdtrOther,
			PurposeCode:                purpCd,
			RemittanceInfo:             rmt,
			UnderlyingCustomerTransfer: undrlyg,
		})
	}

	var hdrTotalMinor int64
	var hdrTotalCur string
	if hdr.TtlIntrBkSttlmAmt != nil {
		if !homogeneous {
			return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt cannot be set on multi-currency pacs.009.001.10 batch", ErrInvalidPacs009V10)
		}
		hdrTotalCur = strings.ToUpper(strings.TrimSpace(hdr.TtlIntrBkSttlmAmt.Ccy))
		if hdrTotalCur != firstCur {
			return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt currency %s != transaction currency %s",
				ErrInvalidPacs009V10, hdrTotalCur, firstCur)
		}
		hdrTotalMinor, err = parseStrictMinorAmountExactScale(hdr.TtlIntrBkSttlmAmt.Value, hdrTotalCur, "GrpHdr.TtlIntrBkSttlmAmt")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPacs009V10, err)
		}
		if hdrTotalMinor != sumMinor {
			return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt (%d) != sum of CdtTrfTxInf amounts (%d)",
				ErrInvalidPacs009V10, hdrTotalMinor, sumMinor)
		}
	} else if homogeneous {
		hdrTotalMinor = sumMinor
		hdrTotalCur = firstCur
	}

	return &Pacs009V10Document{
		Namespace:                        ISO20022Pacs009V10Namespace,
		MessageID:                        msgID,
		CreationDateTime:                 creDt,
		SettlementDate:                   sttlmDt,
		SettlementMethod:                 sttlmMtd,
		ClearingSystem:                   clrSys,
		InstructingAgentBIC:              instgBIC,
		InstructedAgentBIC:               instdBIC,
		TotalInterbankSettlementMinor:    hdrTotalMinor,
		TotalInterbankSettlementCurrency: hdrTotalCur,
		Transactions:                     parsedTxs,
	}, nil
}

// Pacs009V10SettlementDirection specifies correspondent Nostro/Vostro double-entry polarity for SettlePacs009V10FITransfer.
type Pacs009V10SettlementDirection string

const (
	// Pacs009V10OutboundNostro settles an outbound FI wire by debiting Vostro/Clearing liability (or source account) and crediting Nostro Reserve asset.
	Pacs009V10OutboundNostro Pacs009V10SettlementDirection = "OUTBOUND_NOSTRO"
	// Pacs009V10InboundNostro settles an inbound FI wire by debiting Nostro Reserve asset and crediting Vostro/Clearing liability.
	Pacs009V10InboundNostro Pacs009V10SettlementDirection = "INBOUND_NOSTRO"
	// Pacs009V10VostroBookTransfer settles an on-us settlement-bank FI transfer by debiting Debtor FI Vostro liability and crediting Creditor FI Vostro liability.
	Pacs009V10VostroBookTransfer Pacs009V10SettlementDirection = "VOSTRO_BOOK_TRANSFER"
)

// Pacs009V10SettlementRequest parameterizes balanced double-entry Nostro/Vostro settlement of a pacs.009.001.10 document.
type Pacs009V10SettlementRequest struct {
	SettlementID      string                        `json:"settlement_id,omitempty"`
	Direction         Pacs009V10SettlementDirection `json:"direction,omitempty"`
	NostroAccountID   string                        `json:"nostro_account_id,omitempty"`
	VostroAccountID   string                        `json:"vostro_account_id,omitempty"`
	DebitAccountID    string                        `json:"debit_account_id,omitempty"`  // explicit override (e.g. Debtor Vostro)
	CreditAccountID   string                        `json:"credit_account_id,omitempty"` // explicit override (e.g. Creditor Vostro or Nostro)
	Document          *Pacs009V10Document           `json:"document,omitempty"`
	RawXML            []byte                        `json:"raw_xml,omitempty"`
	SettledAt         time.Time                     `json:"settled_at,omitempty"`
}

// Pacs009V10SettledLeg records the committed Ledger Transaction for one <CdtTrfTxInf> leg of Pacs009V10Document.
type Pacs009V10SettledLeg struct {
	LedgerTxID      string `json:"ledger_tx_id"`
	EndToEndID      string `json:"end_to_end_id"`
	UETR            string `json:"uetr"`
	Currency        string `json:"currency"`
	AmountMinor     int64  `json:"amount_minor"`
	DebitAccountID  string `json:"debit_account_id"`
	CreditAccountID string `json:"credit_account_id"`
	IsCoverPayment  bool   `json:"is_cover_payment"`
	StateRoot       string `json:"state_root"`
}

// Pacs009V10SettlementResult reports the canonical XML, settled double-entry legs, and TrialBalance conservation.
type Pacs009V10SettlementResult struct {
	SettlementID     string                 `json:"settlement_id"`
	MessageID        string                 `json:"message_id"`
	SettlementMethod string                 `json:"settlement_method"`
	Direction        Pacs009V10SettlementDirection `json:"direction"`
	TotalSettledMinor int64                 `json:"total_settled_minor"`
	Currency         string                 `json:"currency"`
	Legs             []Pacs009V10SettledLeg `json:"legs"`
	CanonicalXML     []byte                 `json:"canonical_xml"`
	TrialBalanceOK   bool                   `json:"trial_balance_ok"`
}

// SettlePacs009V10FITransfer validates a Pacs009V10Document (or parses RawXML), resolves Nostro/Vostro double-entry accounts,
// enforces UETR-scoped idempotency, commits balanced minor-unit double-entry postings to eng, and verifies TrialBalance parity.
func SettlePacs009V10FITransfer(eng *Engine, req Pacs009V10SettlementRequest) (*Pacs009V10SettlementResult, error) {
	if eng == nil {
		return nil, fmt.Errorf("%w: nil Ledger Engine", ErrInvalidPacs009V10)
	}

	var canonicalXML []byte
	var parsedDoc *Pacs009V10Document
	var err error
	if len(req.RawXML) > 0 {
		parsedDoc, err = ParsePacs009V10XML(req.RawXML)
		if err != nil {
			return nil, err
		}
		canonicalXML, err = MarshalPacs009V10XML(parsedDoc)
		if err != nil {
			return nil, err
		}
	} else if req.Document != nil {
		canonicalXML, err = MarshalPacs009V10XML(req.Document)
		if err != nil {
			return nil, err
		}
		parsedDoc, err = ParsePacs009V10XML(canonicalXML)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, fmt.Errorf("%w: either Document or RawXML must be provided", ErrInvalidPacs009V10)
	}

	dir := Pacs009V10SettlementDirection(strings.ToUpper(strings.TrimSpace(string(req.Direction))))
	if dir == "" {
		dir = Pacs009V10OutboundNostro
	}

	debitAcc := strings.TrimSpace(req.DebitAccountID)
	creditAcc := strings.TrimSpace(req.CreditAccountID)
	if debitAcc == "" || creditAcc == "" {
		nostro := strings.TrimSpace(req.NostroAccountID)
		vostro := strings.TrimSpace(req.VostroAccountID)
		switch dir {
		case Pacs009V10OutboundNostro:
			if debitAcc == "" {
				debitAcc = vostro
			}
			if creditAcc == "" {
				creditAcc = nostro
			}
		case Pacs009V10InboundNostro:
			if debitAcc == "" {
				debitAcc = nostro
			}
			if creditAcc == "" {
				creditAcc = vostro
			}
		case Pacs009V10VostroBookTransfer:
			// Require explicit DebitAccountID (Debtor Vostro) and CreditAccountID (Creditor Vostro)
		default:
			return nil, fmt.Errorf("%w: unsupported settlement direction %q", ErrInvalidPacs009V10, req.Direction)
		}
	}
	if debitAcc == "" || creditAcc == "" || debitAcc == creditAcc {
		return nil, fmt.Errorf("%w: distinct non-empty debit (%q) and credit (%q) Nostro/Vostro accounts required",
			ErrInvalidPacs009V10, debitAcc, creditAcc)
	}

	settlementID := strings.TrimSpace(req.SettlementID)
	if settlementID == "" {
		settlementID = "pacs009v10-" + parsedDoc.MessageID
	}
	settledAt := req.SettledAt
	if settledAt.IsZero() {
		settledAt = parsedDoc.CreationDateTime
	}

	legs := make([]Pacs009V10SettledLeg, 0, len(parsedDoc.Transactions))
	var totalMinor int64
	var primaryCur string

	for i, leg := range parsedDoc.Transactions {
		if i == 0 {
			primaryCur = leg.Currency
		}
		txID := fmt.Sprintf("%s-leg-%d", settlementID, i+1)
		idemKey := fmt.Sprintf("pacs009v10:%s:%s", settlementID, leg.UETR)
		memo := fmt.Sprintf("ISO 20022 pacs.009.001.10 %s %s->%s E2E=%s UETR=%s",
			parsedDoc.SettlementMethod, leg.DebtorFIBIC, leg.CreditorFIBIC, leg.EndToEndID, leg.UETR)
		if leg.UnderlyingCustomerTransfer != nil {
			memo += fmt.Sprintf(" COV(%s->%s)", leg.UnderlyingCustomerTransfer.DebtorName, leg.UnderlyingCustomerTransfer.CreditorName)
		}

		committed, err := eng.CommitTransaction(Transaction{
			TxID:           txID,
			IdempotencyKey: idemKey,
			ExternalRef:    leg.UETR,
			Description:    memo,
			Timestamp:      settledAt,
			Postings: []Posting{
				{
					AccountID:   debitAcc,
					Type:        EntryDebit,
					AmountCents: leg.AmountMinor,
					AmountMinor: leg.AmountMinor,
					Currency:    leg.Currency,
					Memo:        memo,
				},
				{
					AccountID:   creditAcc,
					Type:        EntryCredit,
					AmountCents: leg.AmountMinor,
					AmountMinor: leg.AmountMinor,
					Currency:    leg.Currency,
					Memo:        memo,
				},
			},
		})
		if err != nil {
			return nil, err
		}

		var ok bool
		totalMinor, ok = safeAddInt64(totalMinor, leg.AmountMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		legs = append(legs, Pacs009V10SettledLeg{
			LedgerTxID:      committed.TxID,
			EndToEndID:      leg.EndToEndID,
			UETR:            leg.UETR,
			Currency:        leg.Currency,
			AmountMinor:     leg.AmountMinor,
			DebitAccountID:  debitAcc,
			CreditAccountID: creditAcc,
			IsCoverPayment:  leg.UnderlyingCustomerTransfer != nil,
			StateRoot:       committed.StateRoot,
		})
	}

	tb, tbErr := eng.TrialBalance(primaryCur)
	tbOK := tbErr == nil && tb != nil && tb.Balanced

	return &Pacs009V10SettlementResult{
		SettlementID:      settlementID,
		MessageID:         parsedDoc.MessageID,
		SettlementMethod:  parsedDoc.SettlementMethod,
		Direction:         dir,
		TotalSettledMinor: totalMinor,
		Currency:          primaryCur,
		Legs:              legs,
		CanonicalXML:      canonicalXML,
		TrialBalanceOK:    tbOK,
	}, nil
}
