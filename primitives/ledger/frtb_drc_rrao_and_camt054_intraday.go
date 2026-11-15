package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Version identifies the standalone release version of primitives/ledger.
const Version = "v0.11.0"

// ============================================================================
// 1. Basel III MAR22 FRTB Default Risk Charge (DRC), MAR23 Residual Risk Add-On
//    (RRAO), and Unified Pillar-1 Market Risk Capital (v0.10.0)
// ============================================================================

// FRTBDRCBucket enumerates Basel III MAR22.22 non-securitization default risk buckets.
type FRTBDRCBucket string

const (
	FRTBDRCBucketCorporate FRTBDRCBucket = "CORPORATE"
	FRTBDRCBucketSovereign FRTBDRCBucket = "SOVEREIGN"
	FRTBDRCBucketLocalGov  FRTBDRCBucket = "LOCAL_GOV"
)

// FRTBDRCCreditRating enumerates Basel III MAR22.24 credit quality categories.
type FRTBDRCCreditRating string

const (
	FRTBRatingAAA       FRTBDRCCreditRating = "AAA"
	FRTBRatingAA        FRTBDRCCreditRating = "AA"
	FRTBRatingA         FRTBDRCCreditRating = "A"
	FRTBRatingBBB       FRTBDRCCreditRating = "BBB"
	FRTBRatingBB        FRTBDRCCreditRating = "BB"
	FRTBRatingB         FRTBDRCCreditRating = "B"
	FRTBRatingCCC       FRTBDRCCreditRating = "CCC"
	FRTBRatingUnrated   FRTBDRCCreditRating = "UNRATED"
	FRTBRatingDefaulted FRTBDRCCreditRating = "DEFAULTED"
)

// FRTBDRCSeniority enumerates Basel III MAR22.11 / MAR22.19 instrument seniority classes.
type FRTBDRCSeniority string

const (
	FRTBDRCSeniorityEquity       FRTBDRCSeniority = "EQUITY"
	FRTBDRCSenioritySubordinated FRTBDRCSeniority = "SUBORDINATED"
	FRTBDRCSeniorityNonSenior    FRTBDRCSeniority = "NON_SENIOR"
	FRTBDRCSenioritySenior       FRTBDRCSeniority = "SENIOR"
	FRTBDRCSeniorityCoveredBond  FRTBDRCSeniority = "COVERED_BOND"
)

// FRTBDRCDirection enumerates credit/equity default exposure direction ("LONG" loses on default; "SHORT" gains on default).
type FRTBDRCDirection string

const (
	FRTBDRCLong  FRTBDRCDirection = "LONG"
	FRTBDRCShort FRTBDRCDirection = "SHORT"
)

// FRTBRRAOCategory enumerates Basel III MAR23.4 residual risk categories.
type FRTBRRAOCategory string

const (
	// FRTBRRAOExoticUnderlying applies a 1.0% (100 bps) gross notional charge to instruments with an exotic underlying
	// (e.g., weather, natural disasters, longevity, gap risk, correlation/variance swaps not captured in SBM).
	FRTBRRAOExoticUnderlying FRTBRRAOCategory = "EXOTIC_UNDERLYING"
	// FRTBRRAOOtherResidual applies a 0.1% (10 bps) gross notional charge to instruments bearing other residual risks
	// (e.g., barrier, Asian, digital, Bermudan/callable, behavioral/prepayment options).
	FRTBRRAOOtherResidual FRTBRRAOCategory = "OTHER_RESIDUAL"
)

var (
	// ErrInvalidFRTBDRC indicates malformed obligor, bucket, credit rating, seniority, direction, notional, or maturity on a MAR22 DRC input.
	ErrInvalidFRTBDRC = errors.New("ledger: invalid Basel III MAR22 FRTB Default Risk Charge specification")
	// ErrInvalidFRTBRRAO indicates malformed residual risk category or negative notional on a MAR23 RRAO input.
	ErrInvalidFRTBRRAO = errors.New("ledger: invalid Basel III MAR23 FRTB Residual Risk Add-On specification")
	// ErrInvalidBCBS248Ladder indicates malformed currency, timestamps, or amounts in a BCBS 248 intraday liquidity ladder calculation.
	ErrInvalidBCBS248Ladder = errors.New("ledger: invalid BCBS 248 intraday liquidity ladder input")
)

// FRTBDRCPosition represents a non-securitization credit or equity position evaluated under Basel III MAR22.
//
// Gross Jump-to-Default (MAR22.9 - MAR22.16) in exact math/big.Rat arithmetic:
//   - Seniority LGD: EQUITY = 100%, SUBORDINATED / NON_SENIOR = 75%, SENIOR = 75%, COVERED_BOND = 25%.
//   - Maturity factor M in [0.25, 1.0]: positions with 0 < MaturityYears < 1.0 are scaled by max(0.25, MaturityYears);
//     MaturityYears == 0 (omitted) or >= 1.0 carries M = 1.0.
//   - For EQUITY: cash value at risk V = |MarketValueMinor| (or |NotionalMinor| if MarketValueMinor == 0);
//     GrossJTD(long) = +M * V, GrossJTD(short) = -M * V.
//   - For Debt/Credit:
//     - If MtMPnLMinor != nil, PnL = *MtMPnLMinor.
//     - Else if IsDerivative, PnL = MarketValueMinor (signed derivative MtM).
//     - Else if MarketValueMinor == 0, PnL = 0 (par bond or par CDS).
//     - Else (funded cash bond with explicit MarketValueMinor price P = |MarketValueMinor| and face N = NotionalMinor):
//       PnL(long) = MarketValueMinor - N; PnL(short) = N - P.
//     GrossJTD(long)  = M * max(0, LGD * N + PnL)
//     GrossJTD(short) = M * min(0, -LGD * N + PnL)
type FRTBDRCPosition struct {
	PositionID                      string              `json:"position_id,omitempty"`
	ObligorID                       string              `json:"obligor_id"`
	Bucket                          FRTBDRCBucket       `json:"bucket"`          // "CORPORATE", "SOVEREIGN", "LOCAL_GOV"
	CreditRating                    FRTBDRCCreditRating `json:"credit_rating"`   // "AAA", "AA", "A", "BBB", "BB", "B", "CCC", "UNRATED", "DEFAULTED"
	Seniority                       FRTBDRCSeniority    `json:"seniority"`       // "EQUITY", "SUBORDINATED"/"NON_SENIOR", "SENIOR", "COVERED_BOND"
	Direction                       FRTBDRCDirection    `json:"direction"`       // "LONG" or "SHORT"
	Currency                        string              `json:"currency,omitempty"`
	NotionalMinor                   int64               `json:"notional_minor"`
	MarketValueMinor                int64               `json:"market_value_minor,omitempty"`
	MtMPnLMinor                     *int64              `json:"mtm_pnl_minor,omitempty"`
	IsDerivative                    bool                `json:"is_derivative,omitempty"`
	MaturityYears                   float64             `json:"maturity_years,omitempty"` // clamped to [0.25, 1.0] for <1Y scaling; 0 (omitted) or >=1.0 -> 1.0
	ZeroRiskWeightDomesticSovereign bool                `json:"zero_rw_domestic_sovereign,omitempty"`
	RiskWeightBpsOverride           int64               `json:"risk_weight_bps_override,omitempty"`
}

// FRTBDRCPortfolio specifies a multi-obligor trading book portfolio for Basel III MAR22 Default Risk Charge evaluation.
type FRTBDRCPortfolio struct {
	PortfolioID       string            `json:"portfolio_id,omitempty"`
	ReportingCurrency string            `json:"reporting_currency"`
	Positions         []FRTBDRCPosition `json:"positions"`
}

// FRTBDRCObligorBreakdown reports intra-obligor seniority-aware netted JTD exposures and risk weight for one obligor in a bucket.
type FRTBDRCObligorBreakdown struct {
	ObligorID            string              `json:"obligor_id"`
	Bucket               FRTBDRCBucket       `json:"bucket"`
	CreditRating         FRTBDRCCreditRating `json:"credit_rating"`
	RiskWeightBps        int64               `json:"risk_weight_bps"`
	GrossLongJTDMinor    int64               `json:"gross_long_jtd_minor"`
	GrossShortJTDMinor   int64               `json:"gross_short_jtd_minor"`   // <= 0
	NetLongJTDMinor      int64               `json:"net_long_jtd_minor"`      // >= 0 after seniority-aware netting
	NetShortJTDMinor     int64               `json:"net_short_jtd_minor"`     // <= 0 after seniority-aware netting
	NetLongJTDDecimal    string              `json:"net_long_jtd_decimal"`
	NetShortJTDDecimal   string              `json:"net_short_jtd_decimal"`
}

// FRTBDRCBucketResult reports the Hedge Benefit Ratio WtS and Default Risk Charge for one MAR22 bucket.
type FRTBDRCBucketResult struct {
	Bucket                     FRTBDRCBucket             `json:"bucket"`
	ObligorCount               int                       `json:"obligor_count"`
	SumNetLongJTDMinor         int64                     `json:"sum_net_long_jtd_minor"`
	SumAbsNetShortJTDMinor     int64                     `json:"sum_abs_net_short_jtd_minor"`
	HedgeBenefitRatioDecimal   string                    `json:"hedge_benefit_ratio_decimal"` // WtS in 6-decimal canonical string
	WeightedLongJTDMinor       int64                     `json:"weighted_long_jtd_minor"`
	WeightedShortJTDMinor      int64                     `json:"weighted_short_jtd_minor"`
	BucketDRCMinor             int64                     `json:"bucket_drc_minor"`
	BucketDRCDecimal           string                    `json:"bucket_drc_decimal"`
	Obligors                   []FRTBDRCObligorBreakdown `json:"obligors,omitempty"`
}

// FRTBDRCResult holds the complete Basel III MAR22 non-securitization Default Risk Charge calculation.
type FRTBDRCResult struct {
	PortfolioID       string                              `json:"portfolio_id"`
	ReportingCurrency string                              `json:"reporting_currency"`
	ByBucket          map[FRTBDRCBucket]FRTBDRCBucketResult `json:"by_bucket"`
	CorporateDRCMinor int64                               `json:"corporate_drc_minor"`
	SovereignDRCMinor int64                               `json:"sovereign_drc_minor"`
	LocalGovDRCMinor  int64                               `json:"local_gov_drc_minor"`
	TotalDRCMinor     int64                               `json:"total_drc_minor"`
	TotalDRCDecimal   string                              `json:"total_drc_decimal"`
	TotalRWAMinor     int64                               `json:"total_rwa_minor"` // 12.5 * TotalDRCMinor
	PositionCount     int                                 `json:"position_count"`
	PrecisionDigits   int                                 `json:"precision_digits"`
	AuditHashHex      string                              `json:"audit_hash_hex"`
}

func normalizeDRCBucket(raw FRTBDRCBucket) (FRTBDRCBucket, error) {
	switch strings.ToUpper(strings.TrimSpace(string(raw))) {
	case "CORPORATE", "CORP":
		return FRTBDRCBucketCorporate, nil
	case "SOVEREIGN", "SOV":
		return FRTBDRCBucketSovereign, nil
	case "LOCAL_GOV", "LOCAL_GOVERNMENT", "MUNICIPAL", "MUNI", "PSE":
		return FRTBDRCBucketLocalGov, nil
	default:
		return "", fmt.Errorf("%w: unsupported DRC bucket %q (expected CORPORATE, SOVEREIGN, or LOCAL_GOV)", ErrInvalidFRTBDRC, raw)
	}
}

// mar22DefaultRiskWeightBps maps CreditRating to Basel III MAR22.24 Table 2 default risk weights in basis points:
// AAA=50 (0.5%), AA=200 (2.0%), A=300 (3.0%), BBB=600 (6.0%), BB=1500 (15.0%),
// B=3000 (30.0%), CCC=5000 (50.0%), UNRATED=1500 (15.0%), DEFAULTED=10000 (100.0%).
func mar22DefaultRiskWeightBps(raw FRTBDRCCreditRating) (FRTBDRCCreditRating, int64, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	switch s {
	case "AAA":
		return FRTBRatingAAA, 50, nil
	case "AA", "AA+", "AA-":
		return FRTBRatingAA, 200, nil
	case "A", "A+", "A-":
		return FRTBRatingA, 300, nil
	case "BBB", "BBB+", "BBB-":
		return FRTBRatingBBB, 600, nil
	case "BB", "BB+", "BB-":
		return FRTBRatingBB, 1500, nil
	case "B", "B+", "B-":
		return FRTBRatingB, 3000, nil
	case "CCC", "CCC+", "CCC-", "CC", "C", "CCC_OR_BELOW":
		return FRTBRatingCCC, 5000, nil
	case "UNRATED", "NR", "":
		return FRTBRatingUnrated, 1500, nil
	case "DEFAULTED", "D":
		return FRTBRatingDefaulted, 10_000, nil
	default:
		return "", 0, fmt.Errorf("%w: unsupported MAR22 credit rating %q", ErrInvalidFRTBDRC, raw)
	}
}

// senioritySpec returns canonical seniority, seniority rank (0=lowest/equity .. 3=highest/covered_bond), and exact LGD in bps.
// Under MAR22.19, a short position may offset a long position of the same obligor iff rank(short) <= rank(long).
func resolveDRCSeniority(raw FRTBDRCSeniority) (canon FRTBDRCSeniority, rank int, lgdBps int64, err error) {
	switch strings.ToUpper(strings.TrimSpace(string(raw))) {
	case "EQUITY", "EQ":
		return FRTBDRCSeniorityEquity, 0, 10_000, nil // LGD = 100%
	case "SUBORDINATED", "SUB":
		return FRTBDRCSenioritySubordinated, 1, 7500, nil // LGD = 75%
	case "NON_SENIOR", "NONSENIOR", "JUNIOR", "MEZZANINE":
		return FRTBDRCSeniorityNonSenior, 1, 7500, nil // LGD = 75%
	case "SENIOR", "SEN", "SENIOR_UNSECURED":
		return FRTBDRCSenioritySenior, 2, 7500, nil // LGD = 75%
	case "COVERED_BOND", "COVERED":
		return FRTBDRCSeniorityCoveredBond, 3, 2500, nil // LGD = 25%
	default:
		return "", 0, 0, fmt.Errorf("%w: unsupported MAR22 seniority %q (expected EQUITY, SUBORDINATED, NON_SENIOR, SENIOR, or COVERED_BOND)",
			ErrInvalidFRTBDRC, raw)
	}
}

// resolveDRCMaturityFactor converts MaturityYears into an exact decimal rational clamped to [0.25, 1.0] per MAR22.10 / MAR22.16.
// Omitted maturity (MaturityYears == 0) or MaturityYears >= 1.0 yields exact 1/1; negative maturity or NaN/Inf is rejected.
func resolveDRCMaturityFactor(maturityYears float64) (*big.Rat, error) {
	if math.IsNaN(maturityYears) || math.IsInf(maturityYears, 0) || maturityYears < 0 {
		return nil, fmt.Errorf("%w: invalid maturity_years %v", ErrInvalidFRTBDRC, maturityYears)
	}
	if maturityYears == 0 || maturityYears >= 1.0 {
		return big.NewRat(1, 1), nil
	}
	if maturityYears <= 0.25 {
		return big.NewRat(1, 4), nil
	}
	// Format to 12 decimal places to recover exact decimal rationals (e.g. 0.3 -> "0.300000000000" -> 3/10)
	// with zero IEEE-754 binary mantissa drift.
	decStr := strconv.FormatFloat(maturityYears, 'f', 12, 64)
	r, ok := new(big.Rat).SetString(decStr)
	if !ok {
		return nil, fmt.Errorf("%w: failed to parse maturity_years %q", ErrInvalidFRTBDRC, decStr)
	}
	minRat := big.NewRat(1, 4)
	maxRat := big.NewRat(1, 1)
	if r.Cmp(minRat) < 0 {
		return minRat, nil
	}
	if r.Cmp(maxRat) > 0 {
		return maxRat, nil
	}
	return r, nil
}

// ratToFixed30 converts an exact *big.Rat into a 30-digit fixed-point *big.Int (scaled by 10^30)
// using deterministic half-away-from-zero rounding at the 30th decimal place.
func ratToFixed30(r *big.Rat) *big.Int {
	if r == nil || r.Sign() == 0 {
		return new(big.Int)
	}
	num := new(big.Int).Mul(r.Num(), frtbScale)
	den := r.Denom()
	halfDen := new(big.Int).Quo(den, big.NewInt(2))
	if num.Sign() >= 0 {
		num.Add(num, halfDen)
	} else {
		num.Sub(num, halfDen)
	}
	return num.Quo(num, den)
}

// ceilRatToInt64 converts a non-negative *big.Rat minor-unit value to int64 via conservative regulatory ceiling.
func ceilRatToInt64(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() <= 0 {
		return 0, nil
	}
	q, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return q.Int64(), nil
}

// signedCeilMagnitudeRatToInt64 converts a signed *big.Rat minor-unit exposure to int64 preserving sign.
func signedCeilMagnitudeRatToInt64(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() == 0 {
		return 0, nil
	}
	neg := r.Sign() < 0
	absRat := new(big.Rat).Abs(r)
	mag, err := ceilRatToInt64(absRat)
	if err != nil {
		return 0, err
	}
	if neg {
		return -mag, nil
	}
	return mag, nil
}

func computePositionGrossJTDRat(pos FRTBDRCPosition) (
	bucket FRTBDRCBucket,
	obligorID string,
	rating FRTBDRCCreditRating,
	rwBps int64,
	rank int,
	grossJTD *big.Rat,
	err error,
) {
	obligorID = strings.ToUpper(strings.TrimSpace(pos.ObligorID))
	if obligorID == "" {
		return "", "", "", 0, 0, nil, fmt.Errorf("%w: obligor_id is required", ErrInvalidFRTBDRC)
	}
	bucket, err = normalizeDRCBucket(pos.Bucket)
	if err != nil {
		return "", "", "", 0, 0, nil, err
	}
	rating, rwBps, err = mar22DefaultRiskWeightBps(pos.CreditRating)
	if err != nil {
		return "", "", "", 0, 0, nil, err
	}
	if pos.RiskWeightBpsOverride < 0 || pos.RiskWeightBpsOverride > 10_000 {
		return "", "", "", 0, 0, nil, fmt.Errorf("%w: risk_weight_bps_override (%d) outside [0, 10000]", ErrInvalidFRTBDRC, pos.RiskWeightBpsOverride)
	}
	if pos.ZeroRiskWeightDomesticSovereign && bucket == FRTBDRCBucketSovereign {
		rwBps = 0
	}
	if pos.RiskWeightBpsOverride > 0 {
		rwBps = pos.RiskWeightBpsOverride
	}

	sen, rank, lgdBps, err := resolveDRCSeniority(pos.Seniority)
	if err != nil {
		return "", "", "", 0, 0, nil, err
	}

	dir := FRTBDRCDirection(strings.ToUpper(strings.TrimSpace(string(pos.Direction))))
	if dir != FRTBDRCLong && dir != FRTBDRCShort {
		return "", "", "", 0, 0, nil, fmt.Errorf("%w: unsupported direction %q (expected LONG or SHORT)", ErrInvalidFRTBDRC, pos.Direction)
	}

	if pos.NotionalMinor < 0 {
		return "", "", "", 0, 0, nil, fmt.Errorf("%w: notional_minor (%d) must be >= 0 (use Direction=SHORT for short exposures)",
			ErrInvalidFRTBDRC, pos.NotionalMinor)
	}
	if pos.NotionalMinor == math.MinInt64 || pos.MarketValueMinor == math.MinInt64 {
		return "", "", "", 0, 0, nil, ErrArithmeticOverflow
	}

	matFactor, err := resolveDRCMaturityFactor(pos.MaturityYears)
	if err != nil {
		return "", "", "", 0, 0, nil, err
	}

	if sen == FRTBDRCSeniorityEquity {
		// MAR22.11 / MAR22.14: Equity LGD = 100%; Gross JTD equals cash market value at risk (falling back to NotionalMinor if MarketValueMinor == 0).
		baseMinor := pos.MarketValueMinor
		if baseMinor < 0 {
			baseMinor = -baseMinor
		}
		if baseMinor == 0 {
			baseMinor = pos.NotionalMinor
		}
		jtd := new(big.Rat).SetInt64(baseMinor)
		jtd.Mul(jtd, matFactor)
		if dir == FRTBDRCShort {
			jtd.Neg(jtd)
		}
		return bucket, obligorID, rating, rwBps, rank, jtd, nil
	}

	// Debt / credit instrument: LGD in {25%, 75%}
	lgdRat := big.NewRat(lgdBps, 10_000)
	notionalRat := new(big.Rat).SetInt64(pos.NotionalMinor)
	lgdTimesNotional := new(big.Rat).Mul(lgdRat, notionalRat)

	var pnlMinor int64
	switch {
	case pos.MtMPnLMinor != nil:
		pnlMinor = *pos.MtMPnLMinor
	case pos.IsDerivative:
		pnlMinor = pos.MarketValueMinor
	case pos.MarketValueMinor == 0:
		pnlMinor = 0
	default:
		if dir == FRTBDRCLong {
			var ok bool
			pnlMinor, ok = safeAddInt64(pos.MarketValueMinor, -pos.NotionalMinor)
			if !ok {
				return "", "", "", 0, 0, nil, ErrArithmeticOverflow
			}
		} else {
			absMV := pos.MarketValueMinor
			if absMV < 0 {
				absMV = -absMV
			}
			var ok bool
			pnlMinor, ok = safeAddInt64(pos.NotionalMinor, -absMV)
			if !ok {
				return "", "", "", 0, 0, nil, ErrArithmeticOverflow
			}
		}
	}

	pnlRat := new(big.Rat).SetInt64(pnlMinor)
	rawJTD := new(big.Rat)
	if dir == FRTBDRCLong {
		// MAR22.11: JTD(long) = max(0, LGD * Notional + P&L)
		rawJTD.Add(lgdTimesNotional, pnlRat)
		if rawJTD.Sign() < 0 {
			rawJTD.SetInt64(0)
		}
	} else {
		// MAR22.11: JTD(short) = min(0, -LGD * Notional + P&L)
		negLGDNotional := new(big.Rat).Neg(lgdTimesNotional)
		rawJTD.Add(negLGDNotional, pnlRat)
		if rawJTD.Sign() > 0 {
			rawJTD.SetInt64(0)
		}
	}
	rawJTD.Mul(rawJTD, matFactor)
	return bucket, obligorID, rating, rwBps, rank, rawJTD, nil
}

// ComputeFRTBDefaultRiskCharge evaluates the Basel III MAR22 non-securitization Default Risk Charge (DRC)
// across CORPORATE, SOVEREIGN, and LOCAL_GOV buckets using exact math/big.Rat / 30-digit fixed-point arithmetic,
// enforcing seniority-hierarchy intra-obligor netting (senior shorts cannot offset equity/subordinated longs;
// equity/subordinated shorts DO offset senior/covered-bond longs) and per-bucket Hedge Benefit Ratio WtS.
func ComputeFRTBDefaultRiskCharge(portfolio FRTBDRCPortfolio) (*FRTBDRCResult, error) {
	repCur := strings.ToUpper(strings.TrimSpace(portfolio.ReportingCurrency))
	if repCur == "" {
		repCur = "USD"
	}
	if _, err := CurrencyMinorDigits(repCur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %w", ErrInvalidFRTBDRC, err)
	}
	portID := strings.TrimSpace(portfolio.PortfolioID)
	if portID == "" {
		portID = "FRTB-DRC-PORTFOLIO-01"
	}

	const numSeniorityRanks = 4
	type obligorAccum struct {
		obligorID    string
		bucket       FRTBDRCBucket
		rating       FRTBDRCCreditRating
		rwBps        int64
		longByRank   [numSeniorityRanks]*big.Rat // >= 0
		shortByRank  [numSeniorityRanks]*big.Rat // >= 0 magnitude of short JTD
		grossLong    *big.Rat
		grossShort   *big.Rat // <= 0
	}

	byBucketObligor := map[FRTBDRCBucket]map[string]*obligorAccum{
		FRTBDRCBucketCorporate: {},
		FRTBDRCBucketSovereign: {},
		FRTBDRCBucketLocalGov:  {},
	}

	for idx, pos := range portfolio.Positions {
		if c := strings.ToUpper(strings.TrimSpace(pos.Currency)); c != "" && c != repCur {
			return nil, fmt.Errorf("%w: positions[%d] currency %s != reporting_currency %s (convert via FXTreasuryDesk or ConvertMinorUnitsBankers first)",
				ErrInvalidFRTBDRC, idx, c, repCur)
		}
		bkt, obID, rating, rwBps, rank, grossJTD, err := computePositionGrossJTDRat(pos)
		if err != nil {
			return nil, fmt.Errorf("positions[%d]: %w", idx, err)
		}

		acc, exists := byBucketObligor[bkt][obID]
		if !exists {
			acc = &obligorAccum{
				obligorID:  obID,
				bucket:     bkt,
				rating:     rating,
				rwBps:      rwBps,
				grossLong:  new(big.Rat),
				grossShort: new(big.Rat),
			}
			for r := 0; r < numSeniorityRanks; r++ {
				acc.longByRank[r] = new(big.Rat)
				acc.shortByRank[r] = new(big.Rat)
			}
			byBucketObligor[bkt][obID] = acc
		} else if rwBps > acc.rwBps {
			// Conservative MAR22 obligor RW selection if multiple positions carry different ratings for the same obligor.
			acc.rwBps = rwBps
			acc.rating = rating
		}

		if grossJTD.Sign() > 0 {
			acc.longByRank[rank].Add(acc.longByRank[rank], grossJTD)
			acc.grossLong.Add(acc.grossLong, grossJTD)
		} else if grossJTD.Sign() < 0 {
			absShort := new(big.Rat).Neg(grossJTD)
			acc.shortByRank[rank].Add(acc.shortByRank[rank], absShort)
			acc.grossShort.Add(acc.grossShort, grossJTD)
		}
	}

	orderedBuckets := []FRTBDRCBucket{
		FRTBDRCBucketCorporate,
		FRTBDRCBucketSovereign,
		FRTBDRCBucketLocalGov,
	}

	bucketResults := make(map[FRTBDRCBucket]FRTBDRCBucketResult, len(orderedBuckets))
	totalDRCExactFixed := new(big.Int)
	var totalDRCMinor int64

	for _, bkt := range orderedBuckets {
		obMap := byBucketObligor[bkt]
		obIDs := make([]string, 0, len(obMap))
		for id := range obMap {
			obIDs = append(obIDs, id)
		}
		sort.Strings(obIDs)

		sumNetLong := new(big.Rat)
		sumAbsNetShort := new(big.Rat)
		weightedLongSum := new(big.Rat)
		weightedShortAbsSum := new(big.Rat)
		obligorBreakdowns := make([]FRTBDRCObligorBreakdown, 0, len(obIDs))

		for _, obID := range obIDs {
			acc := obMap[obID]

			// Step 1: Same-rank intra-obligor netting (rank r short offsets rank r long).
			var remLong [numSeniorityRanks]*big.Rat
			var remShort [numSeniorityRanks]*big.Rat
			for r := 0; r < numSeniorityRanks; r++ {
				l := new(big.Rat).Set(acc.longByRank[r])
				s := new(big.Rat).Set(acc.shortByRank[r])
				if l.Cmp(s) >= 0 {
					remLong[r] = new(big.Rat).Sub(l, s)
					remShort[r] = new(big.Rat)
				} else {
					remLong[r] = new(big.Rat)
					remShort[r] = new(big.Rat).Sub(s, l)
				}
			}

			// Step 2: Cross-rank MAR22.19 seniority netting:
			// A short exposure at rank r_s may offset a long exposure at rank r_l ONLY IF r_s < r_l
			// (e.g., EQUITY [0] or SUBORDINATED [1] short offsets SENIOR [2] or COVERED_BOND [3] long;
			// SENIOR [2] short NEVER offsets EQUITY [0] or SUBORDINATED [1] long!).
			for rs := 0; rs < numSeniorityRanks; rs++ {
				if remShort[rs].Sign() == 0 {
					continue
				}
				for rl := rs + 1; rl < numSeniorityRanks; rl++ {
					if remLong[rl].Sign() == 0 {
						continue
					}
					if remShort[rs].Cmp(remLong[rl]) >= 0 {
						remShort[rs].Sub(remShort[rs], remLong[rl])
						remLong[rl].SetInt64(0)
					} else {
						remLong[rl].Sub(remLong[rl], remShort[rs])
						remShort[rs].SetInt64(0)
						break
					}
				}
			}

			netLong := new(big.Rat)
			absNetShort := new(big.Rat)
			for r := 0; r < numSeniorityRanks; r++ {
				netLong.Add(netLong, remLong[r])
				absNetShort.Add(absNetShort, remShort[r])
			}
			negNetShort := new(big.Rat).Neg(absNetShort)

			rwRat := big.NewRat(acc.rwBps, 10_000)
			if netLong.Sign() > 0 {
				sumNetLong.Add(sumNetLong, netLong)
				weightedLongSum.Add(weightedLongSum, new(big.Rat).Mul(rwRat, netLong))
			}
			if absNetShort.Sign() > 0 {
				sumAbsNetShort.Add(sumAbsNetShort, absNetShort)
				weightedShortAbsSum.Add(weightedShortAbsSum, new(big.Rat).Mul(rwRat, absNetShort))
			}

			glMinor, err := ceilRatToInt64(acc.grossLong)
			if err != nil {
				return nil, err
			}
			gsMinor, err := signedCeilMagnitudeRatToInt64(acc.grossShort)
			if err != nil {
				return nil, err
			}
			nlMinor, err := ceilRatToInt64(netLong)
			if err != nil {
				return nil, err
			}
			nsMinor, err := signedCeilMagnitudeRatToInt64(negNetShort)
			if err != nil {
				return nil, err
			}

			obligorBreakdowns = append(obligorBreakdowns, FRTBDRCObligorBreakdown{
				ObligorID:          obID,
				Bucket:             bkt,
				CreditRating:       acc.rating,
				RiskWeightBps:      acc.rwBps,
				GrossLongJTDMinor:  glMinor,
				GrossShortJTDMinor: gsMinor,
				NetLongJTDMinor:    nlMinor,
				NetShortJTDMinor:   nsMinor,
				NetLongJTDDecimal:  frtbFormatDecimal(ratToFixed30(netLong), 6),
				NetShortJTDDecimal: frtbFormatDecimal(ratToFixed30(negNetShort), 6),
			})
		}

		// MAR22.25 Hedge Benefit Ratio: WtS = sum(NetLongJTD) / (sum(NetLongJTD) + sum(|NetShortJTD|))
		wtsRat := new(big.Rat)
		denom := new(big.Rat).Add(sumNetLong, sumAbsNetShort)
		if denom.Sign() > 0 && sumNetLong.Sign() > 0 {
			wtsRat.Quo(sumNetLong, denom)
		}

		// MAR22.26 Bucket DRC = max(0, sum(RW_i * NetLongJTD_i) - WtS * sum(RW_j * |NetShortJTD_j|))
		hedgeCredit := new(big.Rat).Mul(wtsRat, weightedShortAbsSum)
		bucketDRCRat := new(big.Rat).Sub(weightedLongSum, hedgeCredit)
		if bucketDRCRat.Sign() < 0 {
			bucketDRCRat.SetInt64(0)
		}

		bDRCMinor, err := ceilRatToInt64(bucketDRCRat)
		if err != nil {
			return nil, err
		}
		sumNLMinor, err := ceilRatToInt64(sumNetLong)
		if err != nil {
			return nil, err
		}
		sumAbsNSMinor, err := ceilRatToInt64(sumAbsNetShort)
		if err != nil {
			return nil, err
		}
		wLongMinor, err := ceilRatToInt64(weightedLongSum)
		if err != nil {
			return nil, err
		}
		wShortMinor, err := ceilRatToInt64(weightedShortAbsSum)
		if err != nil {
			return nil, err
		}

		bFixed := ratToFixed30(bucketDRCRat)
		totalDRCExactFixed.Add(totalDRCExactFixed, bFixed)
		var addOK bool
		totalDRCMinor, addOK = safeAddInt64(totalDRCMinor, bDRCMinor)
		if !addOK {
			return nil, ErrArithmeticOverflow
		}

		bucketResults[bkt] = FRTBDRCBucketResult{
			Bucket:                   bkt,
			ObligorCount:             len(obligorBreakdowns),
			SumNetLongJTDMinor:       sumNLMinor,
			SumAbsNetShortJTDMinor:   sumAbsNSMinor,
			HedgeBenefitRatioDecimal: frtbFormatDecimal(ratToFixed30(wtsRat), 6),
			WeightedLongJTDMinor:     wLongMinor,
			WeightedShortJTDMinor:    wShortMinor,
			BucketDRCMinor:           bDRCMinor,
			BucketDRCDecimal:         frtbFormatDecimal(bFixed, 6),
			Obligors:                 obligorBreakdowns,
		}
	}

	rwaExact := frtbMul(frtbFromInt64(totalDRCMinor), frtb12p5RWA)
	totalRWAMinor, err := frtbCeilToInt64(rwaExact)
	if err != nil {
		return nil, err
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "FRTB-DRC|%s|%s|CORP=%d|SOV=%d|LGOV=%d|TOT=%d|RWA=%d",
		portID,
		repCur,
		bucketResults[FRTBDRCBucketCorporate].BucketDRCMinor,
		bucketResults[FRTBDRCBucketSovereign].BucketDRCMinor,
		bucketResults[FRTBDRCBucketLocalGov].BucketDRCMinor,
		totalDRCMinor,
		totalRWAMinor,
	)

	return &FRTBDRCResult{
		PortfolioID:       portID,
		ReportingCurrency: repCur,
		ByBucket:          bucketResults,
		CorporateDRCMinor: bucketResults[FRTBDRCBucketCorporate].BucketDRCMinor,
		SovereignDRCMinor: bucketResults[FRTBDRCBucketSovereign].BucketDRCMinor,
		LocalGovDRCMinor:  bucketResults[FRTBDRCBucketLocalGov].BucketDRCMinor,
		TotalDRCMinor:     totalDRCMinor,
		TotalDRCDecimal:   frtbFormatDecimal(totalDRCExactFixed, 6),
		TotalRWAMinor:     totalRWAMinor,
		PositionCount:     len(portfolio.Positions),
		PrecisionDigits:   frtbFixedDigits,
		AuditHashHex:      hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 2. Basel III MAR23 Residual Risk Add-On (RRAO)
// ============================================================================

// FRTBRRAOPosition represents an instrument subject to the Basel III MAR23 Residual Risk Add-On.
type FRTBRRAOPosition struct {
	PositionID            string           `json:"position_id,omitempty"`
	Category              FRTBRRAOCategory `json:"category"` // "EXOTIC_UNDERLYING" (1.0% = 100 bps) or "OTHER_RESIDUAL" (0.1% = 10 bps)
	Description           string           `json:"description,omitempty"`
	Currency              string           `json:"currency,omitempty"`
	NotionalMinor         int64            `json:"notional_minor"`
	ExemptBackToBackHedge bool             `json:"exempt_back_to_back_hedge,omitempty"`
}

// FRTBRRAOPortfolio specifies a collection of residual-risk positions for Basel III MAR23 evaluation.
type FRTBRRAOPortfolio struct {
	PortfolioID       string             `json:"portfolio_id,omitempty"`
	ReportingCurrency string             `json:"reporting_currency"`
	Positions         []FRTBRRAOPosition `json:"positions"`
}

// FRTBRRAOResult reports the Basel III MAR23 Residual Risk Add-On capital requirement.
type FRTBRRAOResult struct {
	PortfolioID                string `json:"portfolio_id"`
	ReportingCurrency          string `json:"reporting_currency"`
	ExoticNotionalMinor        int64  `json:"exotic_notional_minor"`
	OtherResidualNotionalMinor int64  `json:"other_residual_notional_minor"`
	ExoticChargeMinor          int64  `json:"exotic_charge_minor"`         // 1.0% (100 bps)
	OtherResidualChargeMinor   int64  `json:"other_residual_charge_minor"` // 0.1% (10 bps)
	TotalRRAOMinor             int64  `json:"total_rrao_minor"`
	TotalRRAODecimal           string `json:"total_rrao_decimal"`
	TotalRWAMinor              int64  `json:"total_rwa_minor"` // 12.5 * TotalRRAOMinor
	PositionCount              int    `json:"position_count"`
	ExemptPositionCount        int    `json:"exempt_position_count"`
	AuditHashHex               string `json:"audit_hash_hex"`
}

func normalizeRRAOCategory(raw FRTBRRAOCategory) (FRTBRRAOCategory, int64, error) {
	switch strings.ToUpper(strings.TrimSpace(string(raw))) {
	case "EXOTIC_UNDERLYING", "EXOTIC":
		return FRTBRRAOExoticUnderlying, 100, nil // 1.0% (100 bps)
	case "OTHER_RESIDUAL", "OTHER":
		return FRTBRRAOOtherResidual, 10, nil // 0.1% (10 bps)
	default:
		return "", 0, fmt.Errorf("%w: unsupported MAR23 category %q (expected EXOTIC_UNDERLYING or OTHER_RESIDUAL)",
			ErrInvalidFRTBRRAO, raw)
	}
}

// ComputeFRTBResidualRiskAddOn evaluates the Basel III MAR23 Residual Risk Add-On (1.0% on EXOTIC_UNDERLYING
// gross notional and 0.1% on OTHER_RESIDUAL gross notional) in exact math/big rational arithmetic.
func ComputeFRTBResidualRiskAddOn(portfolio FRTBRRAOPortfolio) (*FRTBRRAOResult, error) {
	repCur := strings.ToUpper(strings.TrimSpace(portfolio.ReportingCurrency))
	if repCur == "" {
		repCur = "USD"
	}
	if _, err := CurrencyMinorDigits(repCur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %w", ErrInvalidFRTBRRAO, err)
	}
	portID := strings.TrimSpace(portfolio.PortfolioID)
	if portID == "" {
		portID = "FRTB-RRAO-PORTFOLIO-01"
	}

	var exoticNotional, otherNotional int64
	exemptCount := 0

	for idx, pos := range portfolio.Positions {
		if c := strings.ToUpper(strings.TrimSpace(pos.Currency)); c != "" && c != repCur {
			return nil, fmt.Errorf("%w: positions[%d] currency %s != reporting_currency %s",
				ErrInvalidFRTBRRAO, idx, c, repCur)
		}
		cat, _, err := normalizeRRAOCategory(pos.Category)
		if err != nil {
			return nil, fmt.Errorf("positions[%d]: %w", idx, err)
		}
		if pos.NotionalMinor < 0 {
			return nil, fmt.Errorf("%w: positions[%d] notional_minor (%d) must be >= 0",
				ErrInvalidFRTBRRAO, idx, pos.NotionalMinor)
		}
		if pos.ExemptBackToBackHedge {
			exemptCount++
			continue
		}
		var ok bool
		if cat == FRTBRRAOExoticUnderlying {
			exoticNotional, ok = safeAddInt64(exoticNotional, pos.NotionalMinor)
		} else {
			otherNotional, ok = safeAddInt64(otherNotional, pos.NotionalMinor)
		}
		if !ok {
			return nil, ErrArithmeticOverflow
		}
	}

	// MAR23.4: 100 bps (1/100) on EXOTIC_UNDERLYING + 10 bps (1/1000) on OTHER_RESIDUAL
	exoticChargeRat := new(big.Rat).Mul(new(big.Rat).SetInt64(exoticNotional), big.NewRat(1, 100))
	otherChargeRat := new(big.Rat).Mul(new(big.Rat).SetInt64(otherNotional), big.NewRat(1, 1000))
	totalExactRat := new(big.Rat).Add(exoticChargeRat, otherChargeRat)

	exoticChargeMinor, err := ceilRatToInt64(exoticChargeRat)
	if err != nil {
		return nil, err
	}
	otherChargeMinor, err := ceilRatToInt64(otherChargeRat)
	if err != nil {
		return nil, err
	}
	totalRRAOMinor, ok := safeAddInt64(exoticChargeMinor, otherChargeMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	rwaExact := frtbMul(frtbFromInt64(totalRRAOMinor), frtb12p5RWA)
	totalRWAMinor, err := frtbCeilToInt64(rwaExact)
	if err != nil {
		return nil, err
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "FRTB-RRAO|%s|%s|EXOTIC=%d|OTHER=%d|TOT=%d|RWA=%d",
		portID, repCur, exoticChargeMinor, otherChargeMinor, totalRRAOMinor, totalRWAMinor)

	return &FRTBRRAOResult{
		PortfolioID:                portID,
		ReportingCurrency:          repCur,
		ExoticNotionalMinor:        exoticNotional,
		OtherResidualNotionalMinor: otherNotional,
		ExoticChargeMinor:          exoticChargeMinor,
		OtherResidualChargeMinor:   otherChargeMinor,
		TotalRRAOMinor:             totalRRAOMinor,
		TotalRRAODecimal:           frtbFormatDecimal(ratToFixed30(totalExactRat), 6),
		TotalRWAMinor:              totalRWAMinor,
		PositionCount:              len(portfolio.Positions),
		ExemptPositionCount:        exemptCount,
		AuditHashHex:               hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 3. Unified Basel III FRTB Pillar-1 Market Risk Capital (SBM + DRC + RRAO)
// ============================================================================

// FRTBPillar1Portfolio combines MAR21 Sensitivities-Based Method (SBM), MAR22 Default Risk Charge (DRC),
// and MAR23 Residual Risk Add-On (RRAO) inputs into a single deterministic trading-book evaluation request.
type FRTBPillar1Portfolio struct {
	PortfolioID          string            `json:"portfolio_id,omitempty"`
	ReportingCurrency    string            `json:"reporting_currency"`
	SBM                  *FRTBSBMPortfolio `json:"sbm,omitempty"`
	Sensitivities        []FRTBSensitivity `json:"sensitivities,omitempty"`
	LiquidFXPairs        map[string]bool   `json:"liquid_fx_pairs,omitempty"`
	LiquidGIRRCurrencies map[string]bool   `json:"liquid_girr_currencies,omitempty"`
	DRCPositions         []FRTBDRCPosition `json:"drc_positions,omitempty"`
	RRAOPositions        []FRTBRRAOPosition `json:"rrao_positions,omitempty"`
}

// FRTBPillar1Report aggregates FRTB-SBM (MAR21) + FRTB-DRC (MAR22) + FRTB-RRAO (MAR23) into exact int64 minor-unit
// Pillar-1 Market Risk capital and 12.5x Risk-Weighted Assets with zero IEEE-754 money rounding drift.
type FRTBPillar1Report struct {
	PortfolioID              string                  `json:"portfolio_id"`
	ReportingCurrency        string                  `json:"reporting_currency"`
	SBM                      *FRTBSBMCapitalResult   `json:"sbm"`
	DRC                      *FRTBDRCResult          `json:"drc"`
	RRAO                     *FRTBRRAOResult         `json:"rrao"`
	SBMCapitalMinor          int64                   `json:"sbm_capital_minor"`
	DRCCapitalMinor          int64                   `json:"drc_capital_minor"`
	RRAOCapitalMinor         int64                   `json:"rrao_capital_minor"`
	TotalPillar1CapitalMinor int64                   `json:"total_pillar1_capital_minor"`
	TotalPillar1RWAMinor     int64                   `json:"total_pillar1_rwa_minor"` // ceil(12.5 * TotalPillar1CapitalMinor)
	BindingSBMScenario       FRTBCorrelationScenario `json:"binding_sbm_scenario"`
	PrecisionDigits          int                     `json:"precision_digits"`
	AuditHashHex             string                  `json:"audit_hash_hex"`
}

// ComputeFRTBPillar1Capital evaluates unified Basel III MAR20.4 Standardized Approach Pillar-1 Market Risk
// (K_Market = K_SBM + K_DRC + K_RRAO) across MAR21 SBM, MAR22 DRC, and MAR23 RRAO.
func ComputeFRTBPillar1Capital(portfolio FRTBPillar1Portfolio) (*FRTBPillar1Report, error) {
	repCur := strings.ToUpper(strings.TrimSpace(portfolio.ReportingCurrency))
	if repCur == "" && portfolio.SBM != nil {
		repCur = strings.ToUpper(strings.TrimSpace(portfolio.SBM.ReportingCurrency))
	}
	if repCur == "" {
		repCur = "USD"
	}
	if _, err := CurrencyMinorDigits(repCur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %w", ErrInvalidFRTBPortfolio, err)
	}

	portID := strings.TrimSpace(portfolio.PortfolioID)
	if portID == "" && portfolio.SBM != nil {
		portID = strings.TrimSpace(portfolio.SBM.PortfolioID)
	}
	if portID == "" {
		portID = "FRTB-PILLAR1-01"
	}

	sbmIn := FRTBSBMPortfolio{
		PortfolioID:          portID + "-SBM",
		ReportingCurrency:    repCur,
		LiquidFXPairs:        portfolio.LiquidFXPairs,
		LiquidGIRRCurrencies: portfolio.LiquidGIRRCurrencies,
	}
	if portfolio.SBM != nil {
		if sbmCur := strings.ToUpper(strings.TrimSpace(portfolio.SBM.ReportingCurrency)); sbmCur != "" && sbmCur != repCur {
			return nil, fmt.Errorf("%w: SBM reporting_currency %s != portfolio reporting_currency %s",
				ErrInvalidFRTBPortfolio, sbmCur, repCur)
		}
		sbmIn.Sensitivities = append(sbmIn.Sensitivities, portfolio.SBM.Sensitivities...)
		if len(sbmIn.LiquidFXPairs) == 0 && len(portfolio.SBM.LiquidFXPairs) > 0 {
			sbmIn.LiquidFXPairs = portfolio.SBM.LiquidFXPairs
		}
		if len(sbmIn.LiquidGIRRCurrencies) == 0 && len(portfolio.SBM.LiquidGIRRCurrencies) > 0 {
			sbmIn.LiquidGIRRCurrencies = portfolio.SBM.LiquidGIRRCurrencies
		}
	}
	sbmIn.Sensitivities = append(sbmIn.Sensitivities, portfolio.Sensitivities...)

	sbmRes, err := ComputeFRTBSBMCapital(sbmIn)
	if err != nil {
		return nil, err
	}
	drcRes, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
		PortfolioID:       portID + "-DRC",
		ReportingCurrency: repCur,
		Positions:         portfolio.DRCPositions,
	})
	if err != nil {
		return nil, err
	}
	rraoRes, err := ComputeFRTBResidualRiskAddOn(FRTBRRAOPortfolio{
		PortfolioID:       portID + "-RRAO",
		ReportingCurrency: repCur,
		Positions:         portfolio.RRAOPositions,
	})
	if err != nil {
		return nil, err
	}

	sumSBMDRC, ok := safeAddInt64(sbmRes.TotalCapitalMinor, drcRes.TotalDRCMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	totalPillar1Cap, ok := safeAddInt64(sumSBMDRC, rraoRes.TotalRRAOMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	rwaExact := frtbMul(frtbFromInt64(totalPillar1Cap), frtb12p5RWA)
	totalPillar1RWA, err := frtbCeilToInt64(rwaExact)
	if err != nil {
		return nil, err
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "FRTB-PILLAR1|%s|%s|SBM=%s(%d)|DRC=%s(%d)|RRAO=%s(%d)|CAP=%d|RWA=%d",
		portID,
		repCur,
		sbmRes.AuditHashHex, sbmRes.TotalCapitalMinor,
		drcRes.AuditHashHex, drcRes.TotalDRCMinor,
		rraoRes.AuditHashHex, rraoRes.TotalRRAOMinor,
		totalPillar1Cap,
		totalPillar1RWA,
	)

	return &FRTBPillar1Report{
		PortfolioID:              portID,
		ReportingCurrency:        repCur,
		SBM:                      sbmRes,
		DRC:                      drcRes,
		RRAO:                     rraoRes,
		SBMCapitalMinor:          sbmRes.TotalCapitalMinor,
		DRCCapitalMinor:          drcRes.TotalDRCMinor,
		RRAOCapitalMinor:         rraoRes.TotalRRAOMinor,
		TotalPillar1CapitalMinor: totalPillar1Cap,
		TotalPillar1RWAMinor:     totalPillar1RWA,
		BindingSBMScenario:       sbmRes.BindingScenario,
		PrecisionDigits:          frtbFixedDigits,
		AuditHashHex:             hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// DeskFRTBPillar1Request evaluates unified Pillar-1 Market Risk (SBM + DRC + RRAO) directly on a live FXTreasuryDesk.
type DeskFRTBPillar1Request struct {
	PortfolioID             string             `json:"portfolio_id,omitempty"`
	RatesToReporting        map[string]int64   `json:"rates_to_reporting"`
	IncludeNostroReserves   bool               `json:"include_nostro_reserves,omitempty"`
	LiquidFXPairs           map[string]bool    `json:"liquid_fx_pairs,omitempty"`
	LiquidGIRRCurrencies    map[string]bool    `json:"liquid_girr_currencies,omitempty"`
	AdditionalSensitivities []FRTBSensitivity  `json:"additional_sensitivities,omitempty"`
	DRCPositions            []FRTBDRCPosition  `json:"drc_positions,omitempty"`
	RRAOPositions           []FRTBRRAOPosition `json:"rrao_positions,omitempty"`
}

// DeskFRTBPillar1Result pairs live FXTreasuryDesk FX exposures with the unified FRTBPillar1Report.
type DeskFRTBPillar1Result struct {
	DeskID                          string             `json:"desk_id"`
	ReportingCurrency               string             `json:"reporting_currency"`
	LiveFXExposureNativeMinor       map[string]int64   `json:"live_fx_exposure_native_minor"`
	LiveFXSensitivityReportingMinor map[string]int64   `json:"live_fx_sensitivity_reporting_minor"`
	Pillar1                         *FRTBPillar1Report `json:"pillar1"`
}

// EvaluateDeskFRTBPillar1Capital bridges live FXTreasuryDesk foreign-currency exposures with MAR21 SBM sensitivities,
// MAR22 DRC positions, and MAR23 RRAO positions (automatically converting any foreign-currency DRC/RRAO amounts into
// d's ReportingCurrency via ConvertMinorUnitsBankers with zero float64 drift).
func (d *FXTreasuryDesk) EvaluateDeskFRTBPillar1Capital(req DeskFRTBPillar1Request) (*DeskFRTBPillar1Result, error) {
	sbmDeskRes, err := d.EvaluateDeskFRTBCapital(DeskFRTBEvaluationRequest{
		PortfolioID:             req.PortfolioID,
		RatesToReporting:        req.RatesToReporting,
		IncludeNostroReserves:   req.IncludeNostroReserves,
		LiquidFXPairs:           req.LiquidFXPairs,
		LiquidGIRRCurrencies:    req.LiquidGIRRCurrencies,
		AdditionalSensitivities: req.AdditionalSensitivities,
	})
	if err != nil {
		return nil, err
	}

	repCur := sbmDeskRes.ReportingCurrency
	normRates := make(map[string]int64, len(req.RatesToReporting)+1)
	for rawCur, rate := range req.RatesToReporting {
		normRates[strings.ToUpper(strings.TrimSpace(rawCur))] = rate
	}
	normRates[repCur] = FXRateScale

	resolveRate := func(ccy string) (int64, error) {
		if r, ok := normRates[ccy]; ok && r > 0 {
			return r, nil
		}
		d.mu.RLock()
		defer d.mu.RUnlock()
		for _, q := range d.quotes {
			if q.BaseCurrency == ccy && q.QuoteCurrency == repCur && q.MidScaled > 0 {
				return q.MidScaled, nil
			}
		}
		return 0, fmt.Errorf("%w: missing FX rate for %s -> %s", ErrInvalidFXRate, ccy, repCur)
	}

	convDRC := make([]FRTBDRCPosition, len(req.DRCPositions))
	for i, p := range req.DRCPositions {
		cp := p
		c := strings.ToUpper(strings.TrimSpace(cp.Currency))
		if c == "" || c == repCur {
			cp.Currency = repCur
			convDRC[i] = cp
			continue
		}
		rate, err := resolveRate(c)
		if err != nil {
			return nil, err
		}
		cp.NotionalMinor, err = ConvertMinorUnitsBankers(cp.NotionalMinor, c, repCur, rate)
		if err != nil {
			return nil, err
		}
		if cp.MarketValueMinor != 0 {
			cp.MarketValueMinor, err = ConvertMinorUnitsBankers(cp.MarketValueMinor, c, repCur, rate)
			if err != nil {
				return nil, err
			}
		}
		if cp.MtMPnLMinor != nil {
			convPnL, err := ConvertMinorUnitsBankers(*cp.MtMPnLMinor, c, repCur, rate)
			if err != nil {
				return nil, err
			}
			cp.MtMPnLMinor = &convPnL
		}
		cp.Currency = repCur
		convDRC[i] = cp
	}

	convRRAO := make([]FRTBRRAOPosition, len(req.RRAOPositions))
	for i, p := range req.RRAOPositions {
		cp := p
		c := strings.ToUpper(strings.TrimSpace(cp.Currency))
		if c == "" || c == repCur {
			cp.Currency = repCur
			convRRAO[i] = cp
			continue
		}
		rate, err := resolveRate(c)
		if err != nil {
			return nil, err
		}
		cp.NotionalMinor, err = ConvertMinorUnitsBankers(cp.NotionalMinor, c, repCur, rate)
		if err != nil {
			return nil, err
		}
		cp.Currency = repCur
		convRRAO[i] = cp
	}

	portID := strings.TrimSpace(req.PortfolioID)
	if portID == "" {
		portID = sbmDeskRes.DeskID + "-FRTB-PILLAR1"
	}

	drcRes, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
		PortfolioID:       portID + "-DRC",
		ReportingCurrency: repCur,
		Positions:         convDRC,
	})
	if err != nil {
		return nil, err
	}
	rraoRes, err := ComputeFRTBResidualRiskAddOn(FRTBRRAOPortfolio{
		PortfolioID:       portID + "-RRAO",
		ReportingCurrency: repCur,
		Positions:         convRRAO,
	})
	if err != nil {
		return nil, err
	}

	sumSBMDRC, ok := safeAddInt64(sbmDeskRes.Capital.TotalCapitalMinor, drcRes.TotalDRCMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	totalCap, ok := safeAddInt64(sumSBMDRC, rraoRes.TotalRRAOMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	rwaExact := frtbMul(frtbFromInt64(totalCap), frtb12p5RWA)
	totalRWA, err := frtbCeilToInt64(rwaExact)
	if err != nil {
		return nil, err
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "FRTB-PILLAR1|%s|%s|SBM=%s(%d)|DRC=%s(%d)|RRAO=%s(%d)|CAP=%d|RWA=%d",
		portID,
		repCur,
		sbmDeskRes.Capital.AuditHashHex, sbmDeskRes.Capital.TotalCapitalMinor,
		drcRes.AuditHashHex, drcRes.TotalDRCMinor,
		rraoRes.AuditHashHex, rraoRes.TotalRRAOMinor,
		totalCap,
		totalRWA,
	)

	return &DeskFRTBPillar1Result{
		DeskID:                          sbmDeskRes.DeskID,
		ReportingCurrency:               repCur,
		LiveFXExposureNativeMinor:       sbmDeskRes.LiveFXExposureNativeMinor,
		LiveFXSensitivityReportingMinor: sbmDeskRes.LiveFXSensitivityReportingMinor,
		Pillar1: &FRTBPillar1Report{
			PortfolioID:              portID,
			ReportingCurrency:        repCur,
			SBM:                      sbmDeskRes.Capital,
			DRC:                      drcRes,
			RRAO:                     rraoRes,
			SBMCapitalMinor:          sbmDeskRes.Capital.TotalCapitalMinor,
			DRCCapitalMinor:          drcRes.TotalDRCMinor,
			RRAOCapitalMinor:         rraoRes.TotalRRAOMinor,
			TotalPillar1CapitalMinor: totalCap,
			TotalPillar1RWAMinor:     totalRWA,
			BindingSBMScenario:       sbmDeskRes.Capital.BindingScenario,
			PrecisionDigits:          frtbFixedDigits,
			AuditHashHex:             hex.EncodeToString(h.Sum(nil)),
		},
	}, nil
}

// ============================================================================
// 4. ISO 20022 camt.054.001.08 (BankToCustomerDebitCreditNotificationV08)
//    & BCBS 248 Time-Bucketed Intraday Liquidity Ladder (08:00..17:00)
// ============================================================================

// Camt054IntradayEntry represents a single intraday settlement entry extracted from or serialized into
// an ISO 20022 camt.054.001.08 BankToCustomerDebitCreditNotificationV08 notification.
type Camt054IntradayEntry struct {
	EntryRef               string    `json:"entry_ref"`
	NotificationID         string    `json:"notification_id,omitempty"`
	Currency               string    `json:"currency"`
	AmountMinor            int64     `json:"amount_minor"`
	CreditDebitInd         string    `json:"credit_debit_ind"` // "CRDT" (inflow) or "DBIT" (outflow)
	Status                 string    `json:"status,omitempty"` // "BOOK" (default) or "PDNG"
	BookingDate            time.Time `json:"booking_date,omitempty"`
	ValueDate              time.Time `json:"value_date,omitempty"`
	AcctSvcrRef            string    `json:"acct_svcr_ref,omitempty"`
	InstructionID          string    `json:"instruction_id,omitempty"`
	EndToEndID             string    `json:"end_to_end_id,omitempty"`
	TxID                   string    `json:"tx_id,omitempty"`
	UETR                   string    `json:"uetr,omitempty"`
	DebtorAgentBIC         string    `json:"debtor_agent_bic,omitempty"`
	CreditorAgentBIC       string    `json:"creditor_agent_bic,omitempty"`
	TimeSpecificObligation bool      `json:"time_specific_obligation,omitempty"`
	RemittanceInfo         string    `json:"remittance_info,omitempty"`
}

// Camt054V08NotificationBlock represents one <Ntfctn> block inside BankToCustomerDebitCreditNotificationV08.
type Camt054V08NotificationBlock struct {
	NotificationID   string                 `json:"notification_id"`
	CreationDateTime time.Time              `json:"creation_date_time,omitempty"`
	AccountIBAN      string                 `json:"account_iban,omitempty"`
	AccountOtherID   string                 `json:"account_other_id,omitempty"`
	Currency         string                 `json:"currency"`
	ServicerBIC      string                 `json:"servicer_bic,omitempty"`
	Entries          []Camt054IntradayEntry `json:"entries"`
}

// BankToCustomerDebitCreditNotificationV08 models a full ISO 20022 camt.054.001.08 document
// (urn:iso:std:iso:20022:tech:xsd:camt.054.001.08) supporting one or more <Ntfctn> blocks.
type BankToCustomerDebitCreditNotificationV08 struct {
	MessageID        string                        `json:"message_id"`
	CreationDateTime time.Time                     `json:"creation_date_time"`
	Notifications    []Camt054V08NotificationBlock `json:"notifications"`
}

// MarshalCamt054V08XML validates and marshals a canonical ISO 20022 camt.054.001.08 XML document
// (urn:iso:std:iso:20022:tech:xsd:camt.054.001.08) with GrpHdr, Ntfctn, Ntry, CdtDbtInd, Amt Ccy,
// BookgDt, ValDt, and NtryDtls/TxDtls/Refs (EndToEndId, UETR).
func MarshalCamt054V08XML(doc *BankToCustomerDebitCreditNotificationV08) ([]byte, error) {
	if doc == nil {
		return nil, fmt.Errorf("%w: nil BankToCustomerDebitCreditNotificationV08", ErrInvalidISO20022)
	}
	msgID := strings.TrimSpace(doc.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: camt.054 GrpHdr.MsgId is required", ErrInvalidISO20022)
	}
	if len(doc.Notifications) == 0 {
		return nil, fmt.Errorf("%w: camt.054 requires at least one Ntfctn", ErrInvalidISO20022)
	}
	creTime := doc.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	xmlNtfctns := make([]xmlCamt054Ntfctn, 0, len(doc.Notifications))
	for nIdx, ntf := range doc.Notifications {
		ntfID := strings.TrimSpace(ntf.NotificationID)
		if ntfID == "" {
			return nil, fmt.Errorf("%w: Ntfctn[%d].Id is required", ErrInvalidISO20022, nIdx)
		}
		if len(ntf.Entries) == 0 {
			return nil, fmt.Errorf("%w: Ntfctn[%d] requires at least one Ntry", ErrInvalidISO20022, nIdx)
		}
		cur := strings.ToUpper(strings.TrimSpace(ntf.Currency))
		if cur == "" {
			cur = strings.ToUpper(strings.TrimSpace(ntf.Entries[0].Currency))
		}
		if _, err := CurrencyMinorDigits(cur); err != nil {
			return nil, fmt.Errorf("%w: Ntfctn[%d].Acct.Ccy: %w", ErrInvalidISO20022, nIdx, err)
		}

		iban, otherID, err := validateAccountChoice(ntf.AccountIBAN, ntf.AccountOtherID, fmt.Sprintf("Ntfctn[%d].Acct", nIdx))
		if err != nil {
			return nil, err
		}
		var acctID xmlCamt053AcctID
		if iban != "" {
			acctID = xmlCamt053AcctID{IBAN: iban}
		} else {
			acctID = xmlCamt053AcctID{Othr: &xmlPacsAcctOthr{Id: otherID}}
		}

		var svcr *xmlPain001Agent
		if svcrBIC := strings.TrimSpace(ntf.ServicerBIC); svcrBIC != "" {
			if err := ValidateBICFI(svcrBIC); err != nil {
				return nil, fmt.Errorf("%w: Ntfctn[%d].ServicerBIC: %w", ErrInvalidISO20022, nIdx, err)
			}
			svcr = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: svcrBIC}}
		}

		ntfCre := ntf.CreationDateTime
		if ntfCre.IsZero() {
			ntfCre = creTime
		}

		xmlEntries := make([]xmlCamt053Ntry, 0, len(ntf.Entries))
		for eIdx, e := range ntf.Entries {
			fieldPrefix := fmt.Sprintf("Ntfctn[%d].Ntry[%d]", nIdx, eIdx)
			ref := strings.TrimSpace(e.EntryRef)
			if ref == "" {
				return nil, fmt.Errorf("%w: %s NtryRef is required", ErrInvalidISO20022, fieldPrefix)
			}
			eCur := strings.ToUpper(strings.TrimSpace(e.Currency))
			if eCur == "" {
				eCur = cur
			}
			if eCur != cur {
				return nil, fmt.Errorf("%w: %s currency %s != notification currency %s",
					ErrInvalidISO20022, fieldPrefix, eCur, cur)
			}

			absMinor, ind, _, err := normalizeEntryAmountAndDirection(e.AmountMinor, e.CreditDebitInd, 0, fieldPrefix)
			if err != nil {
				return nil, err
			}
			amtStr, err := FormatMinorAmount(absMinor, cur)
			if err != nil {
				return nil, err
			}

			sts := strings.ToUpper(strings.TrimSpace(e.Status))
			if sts == "" {
				sts = "BOOK"
			}
			if sts != "BOOK" && sts != "PDNG" {
				return nil, fmt.Errorf("%w: %s invalid status %q (expected BOOK or PDNG)", ErrInvalidISO20022, fieldPrefix, sts)
			}

			uetr := strings.TrimSpace(e.UETR)
			if uetr != "" {
				if err := ValidateUETR(uetr); err != nil {
					return nil, fmt.Errorf("%w: %s.UETR: %w", ErrInvalidISO20022, fieldPrefix, err)
				}
			}

			var rltdAgts *xmlCamt053RltdAgts
			dbtrBIC := strings.TrimSpace(e.DebtorAgentBIC)
			cdtrBIC := strings.TrimSpace(e.CreditorAgentBIC)
			if dbtrBIC != "" || cdtrBIC != "" {
				rltdAgts = &xmlCamt053RltdAgts{}
				if dbtrBIC != "" {
					if err := ValidateBICFI(dbtrBIC); err != nil {
						return nil, fmt.Errorf("%w: %s.DebtorAgentBIC: %w", ErrInvalidISO20022, fieldPrefix, err)
					}
					rltdAgts.DbtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: dbtrBIC}}
				}
				if cdtrBIC != "" {
					if err := ValidateBICFI(cdtrBIC); err != nil {
						return nil, fmt.Errorf("%w: %s.CreditorAgentBIC: %w", ErrInvalidISO20022, fieldPrefix, err)
					}
					rltdAgts.CdtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: cdtrBIC}}
				}
			}

			ustrd := strings.TrimSpace(e.RemittanceInfo)
			var addtlInfo string
			if e.TimeSpecificObligation {
				addtlInfo = "BCBS248:TIME_SPECIFIC_OBLIGATION"
			}
			var rmt *xmlPain001RmtInf
			if ustrd != "" {
				rmt = &xmlPain001RmtInf{Ustrd: ustrd}
			}

			refs := xmlCamt053Refs{
				AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
				InstrId:     strings.TrimSpace(e.InstructionID),
				EndToEndId:  strings.TrimSpace(e.EndToEndID),
				TxId:        strings.TrimSpace(e.TxID),
				UETR:        uetr,
			}
			var ntryDtls []xmlCamt053NtryDtls
			if refs != (xmlCamt053Refs{}) || rltdAgts != nil || rmt != nil {
				ntryDtls = []xmlCamt053NtryDtls{{
					TxDtls: []xmlCamt053TxDtls{{
						Refs:     refs,
						RltdAgts: rltdAgts,
						RmtInf:   rmt,
					}},
				}}
			}

			xmlEntries = append(xmlEntries, xmlCamt053Ntry{
				NtryRef:      ref,
				Amt:          xmlPain001InstdAmt{Ccy: cur, Value: amtStr},
				CdtDbtInd:    ind,
				Sts:          xmlCamt053Status{Cd: sts},
				BookgDt:      formatDateChoice(e.BookingDate, ntfCre),
				ValDt:        formatDateChoice(e.ValueDate, ntfCre),
				AcctSvcrRef:  strings.TrimSpace(e.AcctSvcrRef),
				AddtlNtryInf: addtlInfo,
				NtryDtls:     ntryDtls,
			})
		}

		xmlNtfctns = append(xmlNtfctns, xmlCamt054Ntfctn{
			Id:      ntfID,
			CreDtTm: formatRFC3339UTC(ntfCre),
			Acct: xmlCamt053Acct{
				Id:   acctID,
				Ccy:  cur,
				Svcr: svcr,
			},
			Ntry: xmlEntries,
		})
	}

	wire := xmlCamt054Document{
		Xmlns: ISO20022Camt054Namespace,
		BkToCstmrDbtCdtNtfctn: xmlCamt054Root{
			GrpHdr: xmlCamt053GrpHdr{
				MsgId:   msgID,
				CreDtTm: formatRFC3339UTC(creTime),
			},
			Ntfctn: xmlNtfctns,
		},
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(wire); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParseCamt054V08XML parses and validates a canonical ISO 20022 camt.054.001.08 XML document
// (urn:iso:std:iso:20022:tech:xsd:camt.054.001.08) across all <Ntfctn> and <Ntry> elements.
func ParseCamt054V08XML(xmlBytes []byte) (*BankToCustomerDebitCreditNotificationV08, error) {
	var rawDoc xmlCamt054Document
	if err := xml.Unmarshal(xmlBytes, &rawDoc); err != nil {
		return nil, fmt.Errorf("%w: camt.054.001.08 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if rawDoc.XMLName.Local != "Document" || rawDoc.XMLName.Space != ISO20022Camt054Namespace {
		return nil, fmt.Errorf("%w: unexpected camt.054 namespace %q (expected %q)",
			ErrInvalidISO20022, rawDoc.XMLName.Space, ISO20022Camt054Namespace)
	}
	msgID := strings.TrimSpace(rawDoc.BkToCstmrDbtCdtNtfctn.GrpHdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing camt.054 GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(rawDoc.BkToCstmrDbtCdtNtfctn.GrpHdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	if len(rawDoc.BkToCstmrDbtCdtNtfctn.Ntfctn) == 0 {
		return nil, fmt.Errorf("%w: missing camt.054 Ntfctn", ErrInvalidISO20022)
	}

	ntfctns := make([]Camt054V08NotificationBlock, 0, len(rawDoc.BkToCstmrDbtCdtNtfctn.Ntfctn))
	for nIdx, rawNtf := range rawDoc.BkToCstmrDbtCdtNtfctn.Ntfctn {
		ntfID := strings.TrimSpace(rawNtf.Id)
		if ntfID == "" {
			return nil, fmt.Errorf("%w: Ntfctn[%d] missing Id", ErrInvalidISO20022, nIdx)
		}
		var ntfCre time.Time
		if strings.TrimSpace(rawNtf.CreDtTm) != "" {
			ntfCre, err = parseRFC3339Strict(rawNtf.CreDtTm, fmt.Sprintf("Ntfctn[%d].CreDtTm", nIdx))
			if err != nil {
				return nil, err
			}
		} else {
			ntfCre = creDt
		}

		var rawOther string
		if rawNtf.Acct.Id.Othr != nil {
			rawOther = rawNtf.Acct.Id.Othr.Id
		}
		iban, otherID, err := validateAccountChoice(rawNtf.Acct.Id.IBAN, rawOther, fmt.Sprintf("Ntfctn[%d].Acct", nIdx))
		if err != nil {
			return nil, err
		}

		cur := strings.ToUpper(strings.TrimSpace(rawNtf.Acct.Ccy))
		if _, err := CurrencyMinorDigits(cur); err != nil {
			return nil, fmt.Errorf("%w: Ntfctn[%d].Acct.Ccy: %w", ErrInvalidISO20022, nIdx, err)
		}

		var svcrBIC string
		if rawNtf.Acct.Svcr != nil {
			svcrBIC = strings.TrimSpace(rawNtf.Acct.Svcr.FinInstnId.BICFI)
			if svcrBIC != "" {
				if err := ValidateBICFI(svcrBIC); err != nil {
					return nil, fmt.Errorf("%w: Ntfctn[%d].Acct.Svcr.BICFI: %w", ErrInvalidISO20022, nIdx, err)
				}
			}
		}

		if len(rawNtf.Ntry) == 0 {
			return nil, fmt.Errorf("%w: Ntfctn[%d] requires at least one Ntry", ErrInvalidISO20022, nIdx)
		}

		entries := make([]Camt054IntradayEntry, 0, len(rawNtf.Ntry))
		for eIdx, n := range rawNtf.Ntry {
			ref := strings.TrimSpace(n.NtryRef)
			if ref == "" {
				return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d] missing NtryRef", ErrInvalidISO20022, nIdx, eIdx)
			}
			eCur := strings.ToUpper(strings.TrimSpace(n.Amt.Ccy))
			if eCur != cur {
				return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d] currency %s != notification currency %s",
					ErrInvalidISO20022, nIdx, eIdx, eCur, cur)
			}
			amtMinor, err := parseStrictMinorAmountExactScale(n.Amt.Value, cur, fmt.Sprintf("Ntfctn[%d].Ntry[%d].Amt", nIdx, eIdx))
			if err != nil {
				return nil, err
			}
			ind := strings.ToUpper(strings.TrimSpace(n.CdtDbtInd))
			if ind != "CRDT" && ind != "DBIT" {
				return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d] invalid CdtDbtInd %q", ErrInvalidISO20022, nIdx, eIdx, n.CdtDbtInd)
			}
			sts := strings.ToUpper(n.Sts.code())
			if sts == "" {
				sts = "BOOK"
			}
			if sts != "BOOK" && sts != "PDNG" {
				return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d] invalid status %q", ErrInvalidISO20022, nIdx, eIdx, sts)
			}

			bookDt, err := parseISO20022DateOrTime(n.BookgDt)
			if err != nil {
				return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d] BookgDt: %v", ErrInvalidISO20022, nIdx, eIdx, err)
			}
			valDt, err := parseISO20022DateOrTime(n.ValDt)
			if err != nil {
				return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d] ValDt: %v", ErrInvalidISO20022, nIdx, eIdx, err)
			}

			var instrID, e2e, txID, uetr, svcrRef, dbtrBIC, cdtrBIC, ustrd string
			svcrRef = strings.TrimSpace(n.AcctSvcrRef)
			addtl := strings.TrimSpace(n.AddtlNtryInf)
			timeSpec := strings.Contains(strings.ToUpper(addtl), "TIME_SPECIFIC") || strings.Contains(strings.ToUpper(addtl), "CLS")

			for _, nd := range n.NtryDtls {
				for _, td := range nd.TxDtls {
					if instrID == "" && strings.TrimSpace(td.Refs.InstrId) != "" {
						instrID = strings.TrimSpace(td.Refs.InstrId)
					}
					if e2e == "" && strings.TrimSpace(td.Refs.EndToEndId) != "" {
						e2e = strings.TrimSpace(td.Refs.EndToEndId)
					}
					if txID == "" && strings.TrimSpace(td.Refs.TxId) != "" {
						txID = strings.TrimSpace(td.Refs.TxId)
					}
					if rawUETR := strings.TrimSpace(td.Refs.UETR); rawUETR != "" && uetr == "" {
						if err := ValidateUETR(rawUETR); err != nil {
							return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d].UETR: %w", ErrInvalidISO20022, nIdx, eIdx, err)
						}
						uetr = rawUETR
					}
					if svcrRef == "" && strings.TrimSpace(td.Refs.AcctSvcrRef) != "" {
						svcrRef = strings.TrimSpace(td.Refs.AcctSvcrRef)
					}
					if td.RltdAgts != nil {
						if td.RltdAgts.DbtrAgt != nil {
							if b := strings.TrimSpace(td.RltdAgts.DbtrAgt.FinInstnId.BICFI); b != "" && dbtrBIC == "" {
								if err := ValidateBICFI(b); err != nil {
									return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d].DbtrAgt: %w", ErrInvalidISO20022, nIdx, eIdx, err)
								}
								dbtrBIC = b
							}
						}
						if td.RltdAgts.CdtrAgt != nil {
							if b := strings.TrimSpace(td.RltdAgts.CdtrAgt.FinInstnId.BICFI); b != "" && cdtrBIC == "" {
								if err := ValidateBICFI(b); err != nil {
									return nil, fmt.Errorf("%w: Ntfctn[%d].Ntry[%d].CdtrAgt: %w", ErrInvalidISO20022, nIdx, eIdx, err)
								}
								cdtrBIC = b
							}
						}
					}
					if ustrd == "" && td.RmtInf != nil && strings.TrimSpace(td.RmtInf.Ustrd) != "" {
						ustrd = strings.TrimSpace(td.RmtInf.Ustrd)
					}
				}
			}
			if ustrd == "" && addtl != "" && addtl != "BCBS248:TIME_SPECIFIC_OBLIGATION" {
				ustrd = addtl
			}
			if !timeSpec && (strings.Contains(strings.ToUpper(ustrd), "CLS") || strings.Contains(strings.ToUpper(ustrd), "TIME_SPECIFIC")) {
				timeSpec = true
			}

			entries = append(entries, Camt054IntradayEntry{
				EntryRef:               ref,
				NotificationID:         ntfID,
				Currency:               cur,
				AmountMinor:            amtMinor,
				CreditDebitInd:         ind,
				Status:                 sts,
				BookingDate:            bookDt,
				ValueDate:              valDt,
				AcctSvcrRef:            svcrRef,
				InstructionID:          instrID,
				EndToEndID:             e2e,
				TxID:                   txID,
				UETR:                   uetr,
				DebtorAgentBIC:         dbtrBIC,
				CreditorAgentBIC:       cdtrBIC,
				TimeSpecificObligation: timeSpec,
				RemittanceInfo:         ustrd,
			})
		}

		ntfctns = append(ntfctns, Camt054V08NotificationBlock{
			NotificationID:   ntfID,
			CreationDateTime: ntfCre,
			AccountIBAN:      iban,
			AccountOtherID:   otherID,
			Currency:         cur,
			ServicerBIC:      svcrBIC,
			Entries:          entries,
		})
	}

	return &BankToCustomerDebitCreditNotificationV08{
		MessageID:        msgID,
		CreationDateTime: creDt,
		Notifications:    ntfctns,
	}, nil
}

// FlattenIntradayEntries returns all Camt054IntradayEntry items across all <Ntfctn> blocks of doc in document order.
func (doc *BankToCustomerDebitCreditNotificationV08) FlattenIntradayEntries() []Camt054IntradayEntry {
	if doc == nil {
		return nil
	}
	total := 0
	for _, n := range doc.Notifications {
		total += len(n.Entries)
	}
	out := make([]Camt054IntradayEntry, 0, total)
	for _, n := range doc.Notifications {
		for _, e := range n.Entries {
			cp := e
			if cp.NotificationID == "" {
				cp.NotificationID = n.NotificationID
			}
			if cp.Currency == "" {
				cp.Currency = n.Currency
			}
			out = append(out, cp)
		}
	}
	return out
}

// BCBS248HourlyWindowBucket represents one hourly RTGS/CLS settlement window ("08:00" .. "17:00")
// on the BCBS 248 intraday liquidity monitoring ladder.
type BCBS248HourlyWindowBucket struct {
	WindowLabel                string `json:"window_label"` // "08:00", "09:00", ..., "17:00"
	Hour                       int    `json:"hour"`         // 8..17
	WindowInflowsMinor         int64  `json:"window_inflows_minor"`
	WindowOutflowsMinor        int64  `json:"window_outflows_minor"`
	WindowNetFlowMinor         int64  `json:"window_net_flow_minor"`
	CumulativeInflowsMinor     int64  `json:"cumulative_inflows_minor"`
	CumulativeOutflowsMinor    int64  `json:"cumulative_outflows_minor"`
	CumulativeNetPositionMinor int64  `json:"cumulative_net_position_minor"`
	ClosingAvailableMinor      int64  `json:"closing_available_minor"` // openingAvailableMinor + CumulativeNetPositionMinor
	TimeSpecificOutflowsMinor  int64  `json:"time_specific_outflows_minor"`
	SettledEntryCount          int    `json:"settled_entry_count"`
}

// BCBS248IntradayLadderReport captures Basel III BCBS 248 intraday liquidity monitoring metrics across
// hourly settlement windows (08:00..17:00), including Metric #1 (Daily Maximum Intraday Liquidity Usage),
// Metric #2 (Available Intraday Liquidity at Start of Day), Metric #3 (Total Payments), Metric #4 (Time-Specific
// Obligations), and Metric #7 (Intraday Throughput % settled by 12:00 vs 17:00).
type BCBS248IntradayLadderReport struct {
	Currency                         string                      `json:"currency"`
	OpeningAvailableMinor            int64                       `json:"opening_available_minor"`
	ClosingAvailableMinor            int64                       `json:"closing_available_minor"`
	TotalGrossInflowsMinor           int64                       `json:"total_gross_inflows_minor"`
	TotalGrossOutflowsMinor          int64                       `json:"total_gross_outflows_minor"`
	NetCumulativePositionMinor       int64                       `json:"net_cumulative_position_minor"`
	MaxIntradayLiquidityUsageMinor   int64                       `json:"max_intraday_liquidity_usage_minor"`   // BCBS 248 Metric #1: max(0, -min_t(CumulativeNetPosition(t)))
	MaxPositiveNetCumulativeMinor    int64                       `json:"max_positive_net_cumulative_minor"`    // BCBS 248 largest positive net cumulative position
	MinAvailableLiquidityMinor       int64                       `json:"min_available_liquidity_minor"`        // openingAvailableMinor - MaxIntradayLiquidityUsageMinor
	PeakUsageTimestamp               time.Time                   `json:"peak_usage_timestamp,omitempty"`
	TimeSpecificObligationsMinor     int64                       `json:"time_specific_obligations_minor"`      // BCBS 248 Metric #4: gross time-specific DBIT obligations
	TimeSpecificObligationCount      int                         `json:"time_specific_obligation_count"`
	SettledOutflowsBy1200Minor       int64                       `json:"settled_outflows_by_1200_minor"`
	SettledOutflowsBy1700Minor       int64                       `json:"settled_outflows_by_1700_minor"`
	ThroughputBy1200Bps              int64                       `json:"throughput_by_1200_bps"`               // [0..10000] basis points
	ThroughputBy1700Bps              int64                       `json:"throughput_by_1700_bps"`               // [0..10000] basis points
	ThroughputBy1200Pct              float64                     `json:"throughput_by_1200_pct"`               // [0.0..100.0] percentage
	ThroughputBy1700Pct              float64                     `json:"throughput_by_1700_pct"`               // [0.0..100.0] percentage
	ThroughputBy1200Decimal          string                      `json:"throughput_by_1200_decimal"`
	ThroughputBy1700Decimal          string                      `json:"throughput_by_1700_decimal"`
	IgnoredPendingCount              int                         `json:"ignored_pending_count"`
	HourlyWindows                    []BCBS248HourlyWindowBucket `json:"hourly_windows"` // 10 settlement windows: 08:00..17:00
}

// ComputeBCBS248IntradayLadder evaluates the Basel III BCBS 248 hourly settlement-window (08:00..17:00)
// intraday liquidity ladder from openingAvailableMinor and camt.054 intraday settlement notifications.
func ComputeBCBS248IntradayLadder(openingAvailableMinor int64, events []Camt054IntradayEntry) (*BCBS248IntradayLadderReport, error) {
	if openingAvailableMinor < 0 {
		return nil, fmt.Errorf("%w: openingAvailableMinor (%d) must be >= 0", ErrInvalidBCBS248Ladder, openingAvailableMinor)
	}

	type resolvedEvent struct {
		idx       int
		ts        time.Time
		signed    int64
		absMinor  int64
		isOutflow bool
		timeSpec  bool
	}

	var ccy string
	resolved := make([]resolvedEvent, 0, len(events))
	ignoredPending := 0

	for i, ev := range events {
		eCur := strings.ToUpper(strings.TrimSpace(ev.Currency))
		if eCur != "" {
			if _, err := CurrencyMinorDigits(eCur); err != nil {
				return nil, fmt.Errorf("%w: events[%d].Currency: %w", ErrInvalidBCBS248Ladder, i, err)
			}
			if ccy == "" {
				ccy = eCur
			} else if eCur != ccy {
				return nil, fmt.Errorf("%w: events[%d] currency %s != ladder currency %s", ErrInvalidBCBS248Ladder, i, eCur, ccy)
			}
		}
		if ev.UETR != "" {
			if err := ValidateUETR(strings.TrimSpace(ev.UETR)); err != nil {
				return nil, fmt.Errorf("%w: events[%d].UETR: %w", ErrInvalidBCBS248Ladder, i, err)
			}
		}
		if ev.AmountMinor <= 0 {
			return nil, fmt.Errorf("%w: events[%d] amount_minor (%d) must be > 0", ErrInvalidBCBS248Ladder, i, ev.AmountMinor)
		}
		ind := strings.ToUpper(strings.TrimSpace(ev.CreditDebitInd))
		if ind != "CRDT" && ind != "DBIT" {
			return nil, fmt.Errorf("%w: events[%d] invalid credit_debit_ind %q (expected CRDT or DBIT)",
				ErrInvalidBCBS248Ladder, i, ev.CreditDebitInd)
		}
		sts := strings.ToUpper(strings.TrimSpace(ev.Status))
		if sts == "" {
			sts = "BOOK"
		}
		if sts == "PDNG" {
			ignoredPending++
			continue
		}
		if sts != "BOOK" {
			return nil, fmt.Errorf("%w: events[%d] unsupported status %q (expected BOOK or PDNG)", ErrInvalidBCBS248Ladder, i, ev.Status)
		}

		ts := ev.BookingDate
		if !ev.ValueDate.IsZero() && (ts.IsZero() || (ev.ValueDate.Hour() != 0 || ev.ValueDate.Minute() != 0 || ev.ValueDate.Second() != 0)) {
			ts = ev.ValueDate
		}
		if ts.IsZero() {
			return nil, fmt.Errorf("%w: events[%d] requires BookingDate or ValueDate timestamp", ErrInvalidBCBS248Ladder, i)
		}
		ts = ts.UTC()

		signed := ev.AmountMinor
		isOut := false
		if ind == "DBIT" {
			signed = -ev.AmountMinor
			isOut = true
		}

		resolved = append(resolved, resolvedEvent{
			idx:       i,
			ts:        ts,
			signed:    signed,
			absMinor:  ev.AmountMinor,
			isOutflow: isOut,
			timeSpec:  ev.TimeSpecificObligation,
		})
	}

	if ccy == "" {
		ccy = "USD"
	}

	// Sort chronologically by UTC timestamp, preserving input order on identical timestamps.
	sort.SliceStable(resolved, func(i, j int) bool {
		return resolved[i].ts.Before(resolved[j].ts)
	})

	// Build 10 canonical hourly settlement windows: 08:00, 09:00, ..., 17:00.
	const startHour = 8
	const endHour = 17
	const windowCount = endHour - startHour + 1 // 10 windows (8..17)

	windows := make([]BCBS248HourlyWindowBucket, windowCount)
	for idx := 0; idx < windowCount; idx++ {
		hr := startHour + idx
		windows[idx] = BCBS248HourlyWindowBucket{
			WindowLabel: fmt.Sprintf("%02d:00", hr),
			Hour:        hr,
		}
	}

	var (
		totalInflows            int64
		totalOutflows           int64
		timeSpecMinor           int64
		timeSpecCount           int
		settledOutBy1200        int64
		settledOutBy1700        int64
		settledGrossVolBy1200   int64
		settledGrossVolBy1700   int64
		totalGrossVolume        int64
		maxUsageMinor           int64
		maxPositiveCumNetMinor  int64
		peakUsageTS             time.Time
		runningChronologicalNet int64
	)

	// Evaluate exact timestamp-level cumulative net position for BCBS 248 Metric #1 (coalescing identical-instant settlements)
	// while simultaneously populating hourly settlement windows 08:00..17:00 and throughput cutoffs (<= 12:00:00 vs <= 17:00:00).
	i := 0
	for i < len(resolved) {
		instantTS := resolved[i].ts
		var instantDelta int64

		for i < len(resolved) && resolved[i].ts.Equal(instantTS) {
			ev := resolved[i]
			var ok bool
			instantDelta, ok = safeAddInt64(instantDelta, ev.signed)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			totalGrossVolume, ok = safeAddInt64(totalGrossVolume, ev.absMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}

			// Map event to hourly settlement window in [08:00..17:00]
			hr := ev.ts.Hour()
			winIdx := hr - startHour
			if winIdx < 0 {
				winIdx = 0 // pre-08:00 early settlement settles into opening 08:00 window
			} else if winIdx >= windowCount {
				winIdx = windowCount - 1 // post-17:00 late settlement captured in closing 17:00 window
			}
			w := &windows[winIdx]
			w.SettledEntryCount++

			// Cutoff checks: settled on or before 12:00:00 vs on or before 17:00:00 of the event's UTC day.
			y, m, d := ev.ts.Date()
			noonCutoff := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
			eodCutoff := time.Date(y, m, d, 17, 0, 0, 0, time.UTC)
			by1200 := !ev.ts.After(noonCutoff)
			by1700 := !ev.ts.After(eodCutoff)

			if by1200 {
				settledGrossVolBy1200, ok = safeAddInt64(settledGrossVolBy1200, ev.absMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
			}
			if by1700 {
				settledGrossVolBy1700, ok = safeAddInt64(settledGrossVolBy1700, ev.absMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
			}

			if ev.isOutflow {
				w.WindowOutflowsMinor, ok = safeAddInt64(w.WindowOutflowsMinor, ev.absMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
				totalOutflows, ok = safeAddInt64(totalOutflows, ev.absMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
				if ev.timeSpec {
					w.TimeSpecificOutflowsMinor, ok = safeAddInt64(w.TimeSpecificOutflowsMinor, ev.absMinor)
					if !ok {
						return nil, ErrArithmeticOverflow
					}
					timeSpecMinor, ok = safeAddInt64(timeSpecMinor, ev.absMinor)
					if !ok {
						return nil, ErrArithmeticOverflow
					}
					timeSpecCount++
				}
				if by1200 {
					settledOutBy1200, ok = safeAddInt64(settledOutBy1200, ev.absMinor)
					if !ok {
						return nil, ErrArithmeticOverflow
					}
				}
				if by1700 {
					settledOutBy1700, ok = safeAddInt64(settledOutBy1700, ev.absMinor)
					if !ok {
						return nil, ErrArithmeticOverflow
					}
				}
			} else {
				w.WindowInflowsMinor, ok = safeAddInt64(w.WindowInflowsMinor, ev.absMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
				totalInflows, ok = safeAddInt64(totalInflows, ev.absMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
			}
			i++
		}

		var ok bool
		runningChronologicalNet, ok = safeAddInt64(runningChronologicalNet, instantDelta)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if runningChronologicalNet < 0 {
			usage := -runningChronologicalNet
			if usage > maxUsageMinor {
				maxUsageMinor = usage
				peakUsageTS = instantTS
			}
		} else if runningChronologicalNet > maxPositiveCumNetMinor {
			maxPositiveCumNetMinor = runningChronologicalNet
		}
	}

	// Roll up cumulative inflows, outflows, net position, and closing available liquidity across 08:00..17:00 windows.
	var cumIn, cumOut int64
	for idx := range windows {
		w := &windows[idx]
		var ok bool
		w.WindowNetFlowMinor, ok = safeAddInt64(w.WindowInflowsMinor, -w.WindowOutflowsMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		cumIn, ok = safeAddInt64(cumIn, w.WindowInflowsMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		cumOut, ok = safeAddInt64(cumOut, w.WindowOutflowsMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		w.CumulativeInflowsMinor = cumIn
		w.CumulativeOutflowsMinor = cumOut
		w.CumulativeNetPositionMinor, ok = safeAddInt64(cumIn, -cumOut)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		w.ClosingAvailableMinor, ok = safeAddInt64(openingAvailableMinor, w.CumulativeNetPositionMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
	}

	closingAvail, ok := safeAddInt64(openingAvailableMinor, runningChronologicalNet)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	minAvail, ok := safeAddInt64(openingAvailableMinor, -maxUsageMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	// BCBS 248 Metric #7 Intraday Throughput: proportion of daily outgoing payments settled by 12:00 vs 17:00
	// (falling back to gross volume if TotalGrossOutflowsMinor == 0 so inflow-only schedules still yield well-defined ratios).
	throughputNum1200 := settledOutBy1200
	throughputNum1700 := settledOutBy1700
	throughputDen := totalOutflows
	if throughputDen == 0 {
		throughputNum1200 = settledGrossVolBy1200
		throughputNum1700 = settledGrossVolBy1700
		throughputDen = totalGrossVolume
	}

	var bps1200, bps1700 int64
	pct1200Dec := "0.00"
	pct1700Dec := "0.00"
	var pct1200Float, pct1700Float float64

	if throughputDen > 0 {
		bps1200 = RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(throughputNum1200), big.NewInt(10_000)),
			big.NewInt(throughputDen),
			RoundHalfEven,
		).Int64()
		bps1700 = RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(throughputNum1700), big.NewInt(10_000)),
			big.NewInt(throughputDen),
			RoundHalfEven,
		).Int64()

		rat1200Pct := new(big.Rat).Mul(big.NewRat(throughputNum1200, throughputDen), big.NewRat(100, 1))
		rat1700Pct := new(big.Rat).Mul(big.NewRat(throughputNum1700, throughputDen), big.NewRat(100, 1))
		pct1200Dec = frtbFormatDecimal(ratToFixed30(rat1200Pct), 2)
		pct1700Dec = frtbFormatDecimal(ratToFixed30(rat1700Pct), 2)
		pct1200Float, _ = rat1200Pct.Float64()
		pct1700Float, _ = rat1700Pct.Float64()
	}

	return &BCBS248IntradayLadderReport{
		Currency:                       ccy,
		OpeningAvailableMinor:          openingAvailableMinor,
		ClosingAvailableMinor:          closingAvail,
		TotalGrossInflowsMinor:         totalInflows,
		TotalGrossOutflowsMinor:        totalOutflows,
		NetCumulativePositionMinor:     runningChronologicalNet,
		MaxIntradayLiquidityUsageMinor: maxUsageMinor,
		MaxPositiveNetCumulativeMinor:  maxPositiveCumNetMinor,
		MinAvailableLiquidityMinor:     minAvail,
		PeakUsageTimestamp:             peakUsageTS,
		TimeSpecificObligationsMinor:   timeSpecMinor,
		TimeSpecificObligationCount:    timeSpecCount,
		SettledOutflowsBy1200Minor:     settledOutBy1200,
		SettledOutflowsBy1700Minor:     settledOutBy1700,
		ThroughputBy1200Bps:            bps1200,
		ThroughputBy1700Bps:            bps1700,
		ThroughputBy1200Pct:            pct1200Float,
		ThroughputBy1700Pct:            pct1700Float,
		ThroughputBy1200Decimal:        pct1200Dec,
		ThroughputBy1700Decimal:        pct1700Dec,
		IgnoredPendingCount:            ignoredPending,
		HourlyWindows:                  windows,
	}, nil
}
