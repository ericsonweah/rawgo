package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Basel III MAR21 FRTB-SBM (Sensitivities-Based Method) Market Risk Capital
// & ISO 20022 pacs.004.001.09 Correspondent Payment Return Lifecycle (v0.9.0)
// ============================================================================

// FRTBRiskClass enumerates Basel III MAR21 market risk classes implemented by FRTB-SBM.
type FRTBRiskClass string

const (
	FRTBRiskClassFX   FRTBRiskClass = "FX"
	FRTBRiskClassGIRR FRTBRiskClass = "GIRR"
	FRTBRiskClassCSR  FRTBRiskClass = "CSR"
)

// FRTBRiskMeasure enumerates Basel III MAR21 risk measures within each risk class.
type FRTBRiskMeasure string

const (
	FRTBMeasureDelta     FRTBRiskMeasure = "DELTA"
	FRTBMeasureVega      FRTBRiskMeasure = "VEGA"
	FRTBMeasureCurvature FRTBRiskMeasure = "CURVATURE"
)

// FRTBCorrelationScenario enumerates the three Basel III MAR21.6 correlation stress scenarios.
type FRTBCorrelationScenario string

const (
	FRTBScenarioLow    FRTBCorrelationScenario = "LOW"
	FRTBScenarioMedium FRTBCorrelationScenario = "MEDIUM"
	FRTBScenarioHigh   FRTBCorrelationScenario = "HIGH"
)

// Fixed-point precision constant: 30 decimal digits (10^30) in pure math/big.Int.
const frtbFixedDigits = 30

var (
	// ErrInvalidFRTBPortfolio indicates malformed risk classes, measures, buckets, tenors, or sensitivities.
	ErrInvalidFRTBPortfolio = errors.New("ledger: invalid Basel III MAR21 FRTB-SBM portfolio specification")

	// ErrInvalidPaymentReturnRequest indicates missing or malformed fields in a pacs.004 correspondent return request.
	ErrInvalidPaymentReturnRequest = errors.New("ledger: invalid ISO 20022 pacs.004 payment return request")
	// ErrPaymentReturnTargetNotFound indicates the referenced pacs.009 settlement, PvP leg, or camt.056 recall does not exist.
	ErrPaymentReturnTargetNotFound = errors.New("ledger: target settled payment not found for pacs.004 return")
	// ErrPaymentReturnConflict indicates a ReturnID was reused with mutated return parameters.
	ErrPaymentReturnConflict = errors.New("ledger: pacs.004 return ID reused with conflicting parameters")
	// ErrPaymentReturnExceedsPrincipal indicates double-returning or returning principal + charges > original settled principal.
	ErrPaymentReturnExceedsPrincipal = errors.New("ledger: pacs.004 return amount plus charges exceeds remaining returnable principal")
)

var (
	frtbScale     = new(big.Int).Exp(big.NewInt(10), big.NewInt(frtbFixedDigits), nil)     // 10^30
	frtbHalfScale = new(big.Int).Div(frtbScale, big.NewInt(2))                             // 0.5 * 10^30
	frtbGuardExp  = new(big.Int).Exp(big.NewInt(10), big.NewInt(frtbFixedDigits+6), nil)   // 10^36 guard scale for Taylor series
	frtbGuardDiv  = big.NewInt(1_000_000)                                                  // 10^6
	frtbBigZero   = big.NewInt(0)
	frtbBigOne    = new(big.Int).Set(frtbScale)                                            // 1.0 * 10^30
	frtbBigNegOne = new(big.Int).Neg(frtbScale)                                            // -1.0 * 10^30
	frtbBpsDenom  = big.NewInt(10_000)
	frtbSqrt2     = mustFRTBSqrtRatio(2, 1)                                                // sqrt(2) * 10^30
	frtb1p25      = mustFRTBRatio(125, 100)                                                // 1.25 * 10^30
	frtb0p75      = mustFRTBRatio(75, 100)                                                 // 0.75 * 10^30
	frtbTwo       = mustFRTBRatio(2, 1)                                                    // 2.00 * 10^30
	frtb12p5RWA   = mustFRTBRatio(125, 10)                                                 // 12.5x Basel RWA multiplier
)

func mustFRTBRatio(num, den int64) *big.Int {
	n := new(big.Int).Mul(big.NewInt(num), frtbScale)
	return n.Quo(n, big.NewInt(den))
}

func mustFRTBSqrtRatio(num, den int64) *big.Int {
	// sqrt(num/den) * 10^30 = sqrt((num * 10^60) / den)
	scaleSq := new(big.Int).Mul(frtbScale, frtbScale)
	rad := new(big.Int).Mul(big.NewInt(num), scaleSq)
	rad.Quo(rad, big.NewInt(den))
	return new(big.Int).Sqrt(rad)
}

func frtbFromBps(bps int64) *big.Int {
	v := new(big.Int).Mul(big.NewInt(bps), frtbScale)
	return v.Quo(v, frtbBpsDenom)
}

func frtbFromInt64(v int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(v), frtbScale)
}

// frtbMul computes (a * b) / 10^30 with deterministic half-away-from-zero rounding at the 30th decimal place.
func frtbMul(a, b *big.Int) *big.Int {
	if a.Sign() == 0 || b.Sign() == 0 {
		return new(big.Int)
	}
	prod := new(big.Int).Mul(a, b)
	if prod.Sign() >= 0 {
		prod.Add(prod, frtbHalfScale)
	} else {
		prod.Sub(prod, frtbHalfScale)
	}
	return prod.Quo(prod, frtbScale)
}

// frtbDiv computes (a * 10^30) / b with deterministic half-away-from-zero rounding at the 30th decimal place.
func frtbDiv(a, b *big.Int) *big.Int {
	if a.Sign() == 0 {
		return new(big.Int)
	}
	num := new(big.Int).Mul(a, frtbScale)
	halfDen := new(big.Int).Abs(b)
	halfDen.Quo(halfDen, big.NewInt(2))
	if (a.Sign() > 0) == (b.Sign() > 0) {
		num.Add(num, halfDen)
	} else {
		num.Sub(num, halfDen)
	}
	return num.Quo(num, b)
}

// frtbSqrt computes sqrt(max(0, x)) in 30-digit fixed-point:
// for x = X * 10^30, sqrt(X) * 10^30 = sqrt(x * 10^30), rounded conservatively via ceiling on non-zero remainder.
func frtbSqrt(x *big.Int) *big.Int {
	if x.Sign() <= 0 {
		return new(big.Int)
	}
	rad := new(big.Int).Mul(x, frtbScale)
	root := new(big.Int).Sqrt(rad)
	sq := new(big.Int).Mul(root, root)
	if sq.Cmp(rad) < 0 {
		root.Add(root, big.NewInt(1))
	}
	return root
}

// frtbCeilToInt64 converts a non-negative 30-digit fixed-point minor-unit value to int64 via conservative ceiling.
func frtbCeilToInt64(x *big.Int) (int64, error) {
	if x.Sign() <= 0 {
		return 0, nil
	}
	q, r := new(big.Int).QuoRem(x, frtbScale, new(big.Int))
	if r.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return q.Int64(), nil
}

// frtbFormatDecimal formats a 30-digit fixed-point integer as an exact canonical decimal string.
func frtbFormatDecimal(x *big.Int, places int) string {
	neg := x.Sign() < 0
	abs := new(big.Int).Abs(x)
	if places < frtbFixedDigits {
		trimExp := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(frtbFixedDigits-places)), nil)
		half := new(big.Int).Quo(trimExp, big.NewInt(2))
		abs.Add(abs, half)
		abs.Quo(abs, trimExp)
		scaleOut := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)
		intPart, fracPart := new(big.Int).QuoRem(abs, scaleOut, new(big.Int))
		s := fracPart.String()
		if len(s) < places {
			s = strings.Repeat("0", places-len(s)) + s
		}
		prefix := ""
		if neg && (intPart.Sign() > 0 || fracPart.Sign() > 0) {
			prefix = "-"
		}
		if places == 0 {
			return prefix + intPart.String()
		}
		return prefix + intPart.String() + "." + s
	}
	intPart, fracPart := new(big.Int).QuoRem(abs, frtbScale, new(big.Int))
	s := fracPart.String()
	if len(s) < frtbFixedDigits {
		s = strings.Repeat("0", frtbFixedDigits-len(s)) + s
	}
	prefix := ""
	if neg && (intPart.Sign() > 0 || fracPart.Sign() > 0) {
		prefix = "-"
	}
	return prefix + intPart.String() + "." + s
}

// frtbExpNeg computes exp(-x) for x >= 0 (scaled by 10^30) using argument halving (x / 2^k <= 0.5)
// and a 42-term alternating Maclaurin series at 10^36 guard precision — zero floating-point operations!
func frtbExpNeg(x *big.Int) *big.Int {
	if x.Sign() <= 0 {
		return new(big.Int).Set(frtbBigOne)
	}
	// Cap extreme exponents: exp(-80) < 1.8e-35 < 10^-30.
	maxArg := new(big.Int).Mul(big.NewInt(80), frtbScale)
	if x.Cmp(maxArg) >= 0 {
		return new(big.Int)
	}

	// Convert x to 10^36 guard scale and halve until u <= 0.5 * 10^36.
	u := new(big.Int).Mul(x, frtbGuardDiv)
	halfGuard := new(big.Int).Quo(frtbGuardExp, big.NewInt(2))
	halvings := 0
	for u.Cmp(halfGuard) > 0 {
		u.Quo(u, big.NewInt(2))
		halvings++
	}

	// Evaluate sum_{n=0}^{42} (-u)^n / n! in 10^36 guard scale.
	sum := new(big.Int).Set(frtbGuardExp)
	term := new(big.Int).Set(frtbGuardExp)
	for n := int64(1); n <= 42; n++ {
		term.Mul(term, u)
		term.Neg(term)
		term.Quo(term, frtbGuardExp)
		term.Quo(term, big.NewInt(n))
		if term.Sign() == 0 {
			break
		}
		sum.Add(sum, term)
	}
	if sum.Sign() < 0 {
		return new(big.Int)
	}

	// Square `halvings` times to recover exp(-x) = (exp(-x / 2^k))^(2^k).
	halfRound := new(big.Int).Quo(frtbGuardExp, big.NewInt(2))
	for i := 0; i < halvings; i++ {
		sum.Mul(sum, sum)
		sum.Add(sum, halfRound)
		sum.Quo(sum, frtbGuardExp)
	}

	// Round from 10^36 guard scale back to 10^30 scale.
	sum.Add(sum, big.NewInt(500_000))
	sum.Quo(sum, frtbGuardDiv)
	if sum.Cmp(frtbBigOne) > 0 {
		return new(big.Int).Set(frtbBigOne)
	}
	return sum
}

func frtbClampCorrelation(c *big.Int) *big.Int {
	if c.Cmp(frtbBigOne) > 0 {
		return new(big.Int).Set(frtbBigOne)
	}
	if c.Cmp(frtbBigNegOne) < 0 {
		return new(big.Int).Set(frtbBigNegOne)
	}
	return new(big.Int).Set(c)
}

// frtbScenarioCorrelation applies Basel III MAR21.6 correlation stress transformations:
//   - MEDIUM: c
//   - HIGH:   min(1.25 * c, 1)
//   - LOW:    max(2 * c - 1, 0.75 * c)
func frtbScenarioCorrelation(base *big.Int, scenario FRTBCorrelationScenario) *big.Int {
	switch scenario {
	case FRTBScenarioHigh:
		scaled := frtbMul(base, frtb1p25)
		if scaled.Cmp(frtbBigOne) > 0 {
			return new(big.Int).Set(frtbBigOne)
		}
		return frtbClampCorrelation(scaled)
	case FRTBScenarioLow:
		twoMinusOne := new(big.Int).Sub(frtbMul(base, frtbTwo), frtbBigOne)
		threeQuarters := frtbMul(base, frtb0p75)
		if twoMinusOne.Cmp(threeQuarters) >= 0 {
			return frtbClampCorrelation(twoMinusOne)
		}
		return frtbClampCorrelation(threeQuarters)
	default:
		return frtbClampCorrelation(base)
	}
}

// ============================================================================
// Supervisory MAR21 Tables (GIRR Tenors, CSR Buckets 1..16, FX Rules)
// ============================================================================

// parseFRTBTenorMonths parses standard Basel MAR21 vertex tenors ("0.25Y"/"3M", "0.5Y"/"6M", "1Y", "2Y",
// "3Y", "5Y", "10Y", "15Y", "20Y", "30Y") into exact integer months so T_k ratios have zero float parsing!
func parseFRTBTenorMonths(raw string) (int64, string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	switch s {
	case "0.25Y", "3M", "0.25":
		return 3, "0.25Y", nil
	case "0.5Y", "6M", "0.5":
		return 6, "0.5Y", nil
	case "1Y", "12M", "1":
		return 12, "1Y", nil
	case "2Y", "24M", "2":
		return 24, "2Y", nil
	case "3Y", "36M", "3":
		return 36, "3Y", nil
	case "5Y", "60M", "5":
		return 60, "5Y", nil
	case "10Y", "120M", "10":
		return 120, "10Y", nil
	case "15Y", "180M", "15":
		return 180, "15Y", nil
	case "20Y", "240M", "20":
		return 240, "20Y", nil
	case "30Y", "360M", "30":
		return 360, "30Y", nil
	default:
		return 0, "", fmt.Errorf("%w: unsupported MAR21 tenor vertex %q (expected 0.25Y, 0.5Y, 1Y, 2Y, 3Y, 5Y, 10Y, 15Y, 20Y, or 30Y)",
			ErrInvalidFRTBPortfolio, raw)
	}
}

// supervisoryGIRRDeltaRWBps returns Basel III MAR21.42 GIRR Delta risk weights in basis points (10_000 bps = 100%):
// 0.25Y: 1.7% (170 bps), 0.5Y: 1.7% (170 bps), 1Y: 1.6% (160 bps), 2Y: 1.3% (130 bps),
// 3Y: 1.2% (120 bps), 5Y..30Y: 1.1% (110 bps).
func supervisoryGIRRDeltaRWBps(canonTenor string) int64 {
	switch canonTenor {
	case "0.25Y", "0.5Y":
		return 170
	case "1Y":
		return 160
	case "2Y":
		return 130
	case "3Y":
		return 120
	default:
		return 110
	}
}

type csrBucketSpec struct {
	Code       string
	CreditQual string // "IG", "HY", "OTHER"
	SectorGrp  string // sector key for MAR21.55 cross-bucket gamma_sector
	DeltaRWBps int64  // MAR21.51 risk weight in bps (e.g. 50 = 0.5%, 300 = 3.0%, 1200 = 12.0%)
}

// Basel III MAR21.51 Credit Spread Risk (non-securitisations) buckets 1..16 + canonical readable aliases.
var mar21CSRBuckets = map[string]csrBucketSpec{
	"1":  {Code: "1", CreditQual: "IG", SectorGrp: "SOV", DeltaRWBps: 50},
	"2":  {Code: "2", CreditQual: "IG", SectorGrp: "PSE", DeltaRWBps: 100},
	"3":  {Code: "3", CreditQual: "IG", SectorGrp: "FIN", DeltaRWBps: 500},
	"4":  {Code: "4", CreditQual: "IG", SectorGrp: "BASIC_IND", DeltaRWBps: 300},
	"5":  {Code: "5", CreditQual: "IG", SectorGrp: "CONSUMER", DeltaRWBps: 300},
	"6":  {Code: "6", CreditQual: "IG", SectorGrp: "TECH_TELECOM", DeltaRWBps: 200},
	"7":  {Code: "7", CreditQual: "IG", SectorGrp: "UTIL_HEALTH", DeltaRWBps: 150},
	"8":  {Code: "8", CreditQual: "IG", SectorGrp: "COVERED", DeltaRWBps: 250},
	"9":  {Code: "9", CreditQual: "HY", SectorGrp: "SOV", DeltaRWBps: 200},
	"10": {Code: "10", CreditQual: "HY", SectorGrp: "PSE", DeltaRWBps: 400},
	"11": {Code: "11", CreditQual: "HY", SectorGrp: "FIN", DeltaRWBps: 1200},
	"12": {Code: "12", CreditQual: "HY", SectorGrp: "BASIC_IND", DeltaRWBps: 700},
	"13": {Code: "13", CreditQual: "HY", SectorGrp: "CONSUMER", DeltaRWBps: 850},
	"14": {Code: "14", CreditQual: "HY", SectorGrp: "TECH_TELECOM", DeltaRWBps: 550},
	"15": {Code: "15", CreditQual: "HY", SectorGrp: "UTIL_HEALTH", DeltaRWBps: 500},
	"16": {Code: "16", CreditQual: "OTHER", SectorGrp: "OTHER", DeltaRWBps: 1200},
}

var mar21CSRAliases = map[string]string{
	"IG_SOV":       "1",
	"IG_PSE":       "2",
	"IG_FIN":       "3",
	"IG_CORP_FIN":  "3",
	"IG_IND":       "4",
	"IG_CORP":      "5",
	"IG_CONSUMER":  "5",
	"IG_TECH":      "6",
	"IG_UTIL":      "7",
	"IG_COVERED":   "8",
	"HY_SOV":       "9",
	"HY_PSE":       "10",
	"HY_FIN":       "11",
	"HY_CORP_FIN":  "11",
	"HY_IND":       "12",
	"HY_CORP":      "13",
	"HY_CONSUMER":  "13",
	"HY_TECH":      "14",
	"HY_UTIL":      "15",
	"OTHER":        "16",
}

func resolveCSRBucket(raw string) (csrBucketSpec, error) {
	key := strings.ToUpper(strings.TrimSpace(raw))
	key = strings.TrimPrefix(key, "CSR_")
	key = strings.TrimPrefix(key, "BUCKET_")
	if mapped, ok := mar21CSRAliases[key]; ok {
		key = mapped
	}
	sp, ok := mar21CSRBuckets[key]
	if !ok {
		return csrBucketSpec{}, fmt.Errorf("%w: unknown MAR21 CSR bucket %q (expected 1..16 or IG_SOV/IG_FIN/IG_CORP/HY_FIN/HY_CORP/OTHER)",
			ErrInvalidFRTBPortfolio, raw)
	}
	return sp, nil
}

// supervisoryCSRCrossBucketGamma returns Basel MAR21.55 gamma_{bc} = gamma_rating * gamma_sector:
//   - Bucket 16 ("OTHER") has 0% correlation with all other buckets.
//   - gamma_rating = 1.00 if same credit quality (IG/IG or HY/HY), 0.50 across IG vs HY.
//   - gamma_sector = 1.00 if same sector group (e.g. IG_FIN vs HY_FIN), else MAR21.55 cross-sector value (0.75 corporate/fin, 0.75/0.20/0.10 sovereign/covered).
func supervisoryCSRCrossBucketGamma(b1, b2 csrBucketSpec) *big.Int {
	if b1.Code == b2.Code {
		return new(big.Int).Set(frtbBigOne)
	}
	if b1.Code == "16" || b2.Code == "16" {
		return new(big.Int)
	}
	gammaRating := new(big.Int).Set(frtbBigOne)
	if b1.CreditQual != b2.CreditQual {
		gammaRating = frtbFromBps(5000) // 0.50
	}
	gammaSector := frtbFromBps(7500) // 0.75 default cross-sector corporate/financial correlation
	if b1.SectorGrp == b2.SectorGrp {
		gammaSector = new(big.Int).Set(frtbBigOne)
	} else if b1.SectorGrp == "COVERED" || b2.SectorGrp == "COVERED" {
		gammaSector = frtbFromBps(2000) // 0.20 covered bond cross-sector
	}
	return frtbMul(gammaRating, gammaSector)
}

// ============================================================================
// Public FRTB-SBM Input & Output Models
// ============================================================================

// FRTBSensitivity represents a linear Delta, linear Vega, or nonlinear Curvature sensitivity input
// in ReportingCurrency minor units.
//
// Units convention (matching SIMMSensitivity across primitives/ledger):
//   - For DELTA & VEGA:
//       Either supply `SensitivityMinor` (s_k in ReportingCurrency minor units per 1.00 unit move, so WS_k = (RW_bps / 10_000) * s_k),
//       OR supply `PerBpSensitivityMinor` (DV01 / CS01 in ReportingCurrency minor units per 1 bp move, so WS_k = RW_bps * PerBpSensitivityMinor).
//   - For CURVATURE (RiskMeasure == FRTBMeasureCurvature):
//       Supply `UpwardShockPnLMinor` (V(x_k + RW_k) - V(x_k)), `DownwardShockPnLMinor` (V(x_k - RW_k) - V(x_k)),
//       and `SensitivityMinor` (or `PerBpSensitivityMinor`) representing linear delta s_k:
//         CVR_k^+ = UpwardShockPnLMinor   - RW_k * s_k
//         CVR_k^- = DownwardShockPnLMinor + RW_k * s_k
//         CVR_k   = -min(CVR_k^+, CVR_k^-)
type FRTBSensitivity struct {
	InstrumentID          string          `json:"instrument_id,omitempty"`
	RiskClass             FRTBRiskClass   `json:"risk_class"`                         // "FX", "GIRR", or "CSR"
	RiskMeasure           FRTBRiskMeasure `json:"risk_measure"`                       // "DELTA", "VEGA", or "CURVATURE"
	Bucket                string          `json:"bucket"`                             // FX/GIRR currency (e.g. "EUR", "USD") or CSR bucket ("1".."16" / "IG_FIN")
	RiskFactor            string          `json:"risk_factor"`                        // e.g. "EURUSD", "USD_OIS", "ISSUER_ACME"
	Curve                 string          `json:"curve,omitempty"`                    // GIRR sub-curve or CSR basis ("OIS", "SOFR3M", "CDS", "BOND")
	Tenor                 string          `json:"tenor,omitempty"`                    // underlying vertex ("0.25Y", "0.5Y", "1Y", "2Y", "3Y", "5Y", "10Y", "15Y", "20Y", "30Y")
	OptionMaturity        string          `json:"option_maturity,omitempty"`          // Vega option expiry vertex ("0.5Y", "1Y", "3Y", "5Y", "10Y")
	SensitivityMinor      int64           `json:"sensitivity_minor,omitempty"`        // signed s_k in ReportingCurrency minor units
	PerBpSensitivityMinor int64           `json:"per_bp_sensitivity_minor,omitempty"` // optional DV01/CS01 per 1bp (s_k = 10_000 * PerBpSensitivityMinor)
	UpwardShockPnLMinor   int64           `json:"upward_shock_pnl_minor,omitempty"`   // Curvature: V(x_k + RW_k) - V(x_k) in minor units
	DownwardShockPnLMinor int64           `json:"downward_shock_pnl_minor,omitempty"` // Curvature: V(x_k - RW_k) - V(x_k) in minor units
	RiskWeightBpsOverride int64           `json:"risk_weight_bps_override,omitempty"` // optional explicit RW override in bps (> 0)
}

// FRTBSBMPortfolio specifies a multi-asset trading book portfolio for Basel III MAR21 FRTB-SBM capital evaluation.
type FRTBSBMPortfolio struct {
	PortfolioID          string            `json:"portfolio_id,omitempty"`
	ReportingCurrency    string            `json:"reporting_currency"`
	Sensitivities        []FRTBSensitivity `json:"sensitivities"`
	LiquidFXPairs        map[string]bool   `json:"liquid_fx_pairs,omitempty"`        // optional MAR21.88 /sqrt(2) flag (e.g. "EURUSD": true)
	LiquidGIRRCurrencies map[string]bool   `json:"liquid_girr_currencies,omitempty"` // optional MAR21.44 /sqrt(2) flag (e.g. "USD": true, "EUR": true)
}

// FRTBBucketCharge reports the exact 30-digit fixed-point and minor-unit bucket charge K_b and net S_b.
type FRTBBucketCharge struct {
	Bucket            string `json:"bucket"`
	ChargeMinor       int64  `json:"charge_minor"`
	ChargeDecimal     string `json:"charge_decimal"`
	NetWeightedMinor  int64  `json:"net_weighted_minor"`
	FactorCount       int    `json:"factor_count"`
	UsedAltClampedSum bool   `json:"used_alt_clamped_sum,omitempty"`
}

// FRTBRiskClassScenarioBreakdown reports Delta, Vega, Curvature, and total capital for one risk class under one scenario.
type FRTBRiskClassScenarioBreakdown struct {
	RiskClass      FRTBRiskClass      `json:"risk_class"`
	DeltaMinor     int64              `json:"delta_minor"`
	VegaMinor      int64              `json:"vega_minor"`
	CurvatureMinor int64              `json:"curvature_minor"`
	TotalMinor     int64              `json:"total_minor"`
	TotalDecimal   string             `json:"total_decimal"`
	DeltaBuckets   []FRTBBucketCharge `json:"delta_buckets,omitempty"`
	VegaBuckets    []FRTBBucketCharge `json:"vega_buckets,omitempty"`
	CurvBuckets    []FRTBBucketCharge `json:"curvature_buckets,omitempty"`
}

// FRTBScenarioResult reports the complete capital charge under one MAR21.6 correlation scenario (LOW, MEDIUM, or HIGH).
type FRTBScenarioResult struct {
	Scenario         FRTBCorrelationScenario                    `json:"scenario"`
	DeltaTotalMinor  int64                                      `json:"delta_total_minor"`
	VegaTotalMinor   int64                                      `json:"vega_total_minor"`
	CurvatureMinor   int64                                      `json:"curvature_total_minor"`
	TotalChargeMinor int64                                      `json:"total_charge_minor"`
	TotalDecimal     string                                     `json:"total_decimal"`
	ByRiskClass      map[FRTBRiskClass]FRTBRiskClassScenarioBreakdown `json:"by_risk_class"`
}

// FRTBSBMCapitalResult holds all three Basel III MAR21.6 scenario charges and the binding conservative capital charge.
type FRTBSBMCapitalResult struct {
	PortfolioID         string                                     `json:"portfolio_id"`
	ReportingCurrency   string                                     `json:"reporting_currency"`
	LowScenarioMinor    int64                                      `json:"low_scenario_minor"`
	MediumScenarioMinor int64                                      `json:"medium_scenario_minor"`
	HighScenarioMinor   int64                                      `json:"high_scenario_minor"`
	TotalCapitalMinor   int64                                      `json:"total_capital_minor"` // max(K_low, K_med, K_high) via conservative ceiling
	TotalRWAMinor       int64                                      `json:"total_rwa_minor"`     // 12.5 * TotalCapitalMinor
	BindingScenario     FRTBCorrelationScenario                    `json:"binding_scenario"`
	Scenarios           map[FRTBCorrelationScenario]FRTBScenarioResult `json:"scenarios"`
	PrecisionDigits     int                                        `json:"precision_digits"`
	AuditHashHex        string                                     `json:"audit_hash_hex"`
}

// normalizedFRTBFactor represents one netted risk factor k inside a (RiskClass, RiskMeasure, Bucket).
type normalizedFRTBFactor struct {
	key            string
	riskClass      FRTBRiskClass
	measure        FRTBRiskMeasure
	bucket         string
	csrSpec        csrBucketSpec
	factorName     string
	curve          string
	tenorMonths    int64
	tenorCanon     string
	optMatMonths   int64
	optMatCanon    string
	rwFixed        *big.Int // dimensionless RW in 10^30 scale (e.g. 0.15 * 10^30)
	sFixed         *big.Int // netted linear sensitivity s_k in minor units * 10^30
	upPnLFixed     *big.Int // netted upward shock PnL in minor units * 10^30 (Curvature)
	downPnLFixed   *big.Int // netted downward shock PnL in minor units * 10^30 (Curvature)
	wsOrCVR        *big.Int // WS_k (Delta/Vega) or CVR_k = -min(CVR_k^+, CVR_k^-) (Curvature) in minor units * 10^30
}

func resolveSensitivityFixed(s FRTBSensitivity) (*big.Int, error) {
	if s.SensitivityMinor != 0 && s.PerBpSensitivityMinor != 0 {
		return nil, fmt.Errorf("%w: specify either SensitivityMinor or PerBpSensitivityMinor, not both", ErrInvalidFRTBPortfolio)
	}
	if s.PerBpSensitivityMinor != 0 {
		v := new(big.Int).Mul(big.NewInt(s.PerBpSensitivityMinor), frtbBpsDenom)
		return v.Mul(v, frtbScale), nil
	}
	return frtbFromInt64(s.SensitivityMinor), nil
}

// computeBaseWithinBucketCorrelation returns the base MAR21 within-bucket correlation rho_{kl} in 10^30 fixed-point
// BEFORE MAR21.6 Low/Medium/High scenario scaling (and squared for Curvature per MAR21.5).
func computeBaseWithinBucketCorrelation(a, b *normalizedFRTBFactor) *big.Int {
	if a.key == b.key {
		return new(big.Int).Set(frtbBigOne)
	}

	var rhoDelta *big.Int

	switch a.riskClass {
	case FRTBRiskClassFX:
		if a.measure == FRTBMeasureVega {
			// MAR21.94 Vega correlation: exp(-0.01 * |T_k - T_l| / min(T_k, T_l))
			rhoDelta = computeTenorDecayCorrelation(a.optMatMonths, b.optMatMonths, 100, 0)
		} else {
			// Single FX spot pair per currency bucket against reporting currency; if sub-factors exist (e.g. onshore/offshore), MAR21 = 0.60.
			rhoDelta = frtbFromBps(6000)
		}

	case FRTBRiskClassGIRR:
		if a.measure == FRTBMeasureVega {
			// MAR21.94 GIRR Vega correlation: min(rho_option_maturity * rho_underlying_tenor, 1)
			rhoOpt := computeTenorDecayCorrelation(a.optMatMonths, b.optMatMonths, 100, 0)
			rhoUnd := computeTenorDecayCorrelation(a.tenorMonths, b.tenorMonths, 300, 4000)
			rhoDelta = frtbMul(rhoOpt, rhoUnd)
		} else {
			// MAR21.45 GIRR Delta tenor correlation decay: max(exp(-0.03 * |T_k - T_l| / min(T_k, T_l)), 0.40)
			// multiplied by 0.999 across distinct yield curves (e.g. OIS vs 3M IBOR/SOFR).
			rhoTenor := computeTenorDecayCorrelation(a.tenorMonths, b.tenorMonths, 300, 4000)
			if a.curve != b.curve {
				rhoTenor = frtbMul(rhoTenor, frtbFromBps(9990)) // 0.999 sub-curve basis factor
			}
			rhoDelta = rhoTenor
		}

	case FRTBRiskClassCSR:
		// MAR21.54 CSR Delta correlation: rho_{kl} = rho^(name) * rho^(tenor) * rho^(basis)
		//   - rho^(name)  = 1.00 if same issuer name, else 0.35
		//   - rho^(tenor) = 1.00 if same vertex tenor, else 0.65
		//   - rho^(basis) = 1.00 if same curve (bond vs CDS), else 0.999
		rhoName := frtbFromBps(3500)
		if a.factorName == b.factorName {
			rhoName = new(big.Int).Set(frtbBigOne)
		}
		rhoTenor := frtbFromBps(6500)
		if a.tenorCanon == b.tenorCanon {
			rhoTenor = new(big.Int).Set(frtbBigOne)
		}
		rhoBasis := frtbFromBps(9990)
		if a.curve == b.curve {
			rhoBasis = new(big.Int).Set(frtbBigOne)
		}
		rhoDelta = frtbMul(frtbMul(rhoName, rhoTenor), rhoBasis)
		if a.measure == FRTBMeasureVega && a.optMatMonths > 0 && b.optMatMonths > 0 {
			rhoOpt := computeTenorDecayCorrelation(a.optMatMonths, b.optMatMonths, 100, 0)
			rhoDelta = frtbMul(rhoDelta, rhoOpt)
			if rhoDelta.Cmp(frtbBigOne) > 0 {
				rhoDelta = new(big.Int).Set(frtbBigOne)
			}
		}
	}

	if a.measure == FRTBMeasureCurvature {
		// MAR21.5(2)(c) / MAR21.100: curvature correlation is the square of the corresponding delta correlation.
		return frtbMul(rhoDelta, rhoDelta)
	}
	return rhoDelta
}

// computeTenorDecayCorrelation computes max(exp(-alphaBps/10000 * |T1 - T2| / min(T1, T2)), floorBps/10000)
// in exact 30-digit fixed-point arithmetic using integer month vertices T1, T2.
func computeTenorDecayCorrelation(t1Months, t2Months, alphaBps, floorBps int64) *big.Int {
	if t1Months <= 0 || t2Months <= 0 || t1Months == t2Months {
		return new(big.Int).Set(frtbBigOne)
	}
	diff := t1Months - t2Months
	if diff < 0 {
		diff = -diff
	}
	minT := t1Months
	if t2Months < minT {
		minT = t2Months
	}
	// exponent = (alphaBps * diff) / (10_000 * minT) in 10^30 scale
	num := new(big.Int).Mul(big.NewInt(alphaBps*diff), frtbScale)
	den := big.NewInt(10_000 * minT)
	arg := num.Quo(num, den)
	decayed := frtbExpNeg(arg)
	if floorBps > 0 {
		floorVal := frtbFromBps(floorBps)
		if decayed.Cmp(floorVal) < 0 {
			return floorVal
		}
	}
	return decayed
}

// computeBaseCrossBucketGamma returns the base MAR21 cross-bucket correlation gamma_{bc} in 10^30 fixed-point
// BEFORE MAR21.6 Low/Medium/High scenario scaling (and squared for Curvature per MAR21.5).
func computeBaseCrossBucketGamma(rc FRTBRiskClass, measure FRTBRiskMeasure, b1, b2 string, csr1, csr2 csrBucketSpec) *big.Int {
	var gamma *big.Int
	switch rc {
	case FRTBRiskClassFX:
		gamma = frtbFromBps(6000) // MAR21.89 FX gamma_{bc} = 0.60
	case FRTBRiskClassGIRR:
		gamma = frtbFromBps(5000) // MAR21.48 GIRR gamma_{bc} = 0.50
	case FRTBRiskClassCSR:
		gamma = supervisoryCSRCrossBucketGamma(csr1, csr2)
	}
	if measure == FRTBMeasureCurvature {
		return frtbMul(gamma, gamma)
	}
	return gamma
}

// ComputeFRTBSBMCapital evaluates Basel III MAR21 Fundamental Review of the Trading Book — Sensitivities-Based Method
// market risk capital across FX, GIRR, and CSR for Delta, Vega, and nonlinear Curvature over exact deterministic
// 30-digit math/big fixed-point arithmetic across all three MAR21.6 correlation stress scenarios (LOW, MEDIUM, HIGH).
func ComputeFRTBSBMCapital(portfolio FRTBSBMPortfolio) (*FRTBSBMCapitalResult, error) {
	repCur := strings.ToUpper(strings.TrimSpace(portfolio.ReportingCurrency))
	if repCur == "" {
		repCur = "USD"
	}
	if _, err := CurrencyMinorDigits(repCur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %w", ErrInvalidFRTBPortfolio, err)
	}
	portID := strings.TrimSpace(portfolio.PortfolioID)
	if portID == "" {
		portID = "FRTB-PORTFOLIO-01"
	}

	liquidFX := make(map[string]bool, len(portfolio.LiquidFXPairs))
	for pair, v := range portfolio.LiquidFXPairs {
		if v {
			norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(pair), "/", ""))
			liquidFX[norm] = true
			if len(norm) == 6 {
				liquidFX[norm[3:6]+norm[0:3]] = true
			}
		}
	}
	liquidGIRR := make(map[string]bool, len(portfolio.LiquidGIRRCurrencies))
	for ccy, v := range portfolio.LiquidGIRRCurrencies {
		if v {
			liquidGIRR[strings.ToUpper(strings.TrimSpace(ccy))] = true
		}
	}

	// Net inputs into canonical risk factors grouped by (RiskClass, RiskMeasure, Bucket).
	factorMap := make(map[string]*normalizedFRTBFactor, len(portfolio.Sensitivities))

	for idx, raw := range portfolio.Sensitivities {
		rc := FRTBRiskClass(strings.ToUpper(strings.TrimSpace(string(raw.RiskClass))))
		switch rc {
		case FRTBRiskClassFX, FRTBRiskClassGIRR, FRTBRiskClassCSR:
		default:
			return nil, fmt.Errorf("%w: sensitivities[%d] unsupported risk_class %q (expected FX, GIRR, or CSR)",
				ErrInvalidFRTBPortfolio, idx, raw.RiskClass)
		}

		rm := FRTBRiskMeasure(strings.ToUpper(strings.TrimSpace(string(raw.RiskMeasure))))
		if rm == "" {
			rm = FRTBMeasureDelta
		}
		switch rm {
		case FRTBMeasureDelta, FRTBMeasureVega, FRTBMeasureCurvature:
		default:
			return nil, fmt.Errorf("%w: sensitivities[%d] unsupported risk_measure %q (expected DELTA, VEGA, or CURVATURE)",
				ErrInvalidFRTBPortfolio, idx, raw.RiskMeasure)
		}

		sFixed, err := resolveSensitivityFixed(raw)
		if err != nil {
			return nil, fmt.Errorf("sensitivities[%d]: %w", idx, err)
		}
		if raw.RiskWeightBpsOverride < 0 {
			return nil, fmt.Errorf("%w: sensitivities[%d] negative RiskWeightBpsOverride %d",
				ErrInvalidFRTBPortfolio, idx, raw.RiskWeightBpsOverride)
		}

		var (
			bucket     string
			csrSpec    csrBucketSpec
			factorName string
			curve      string
			tMonths    int64
			tCanon     string
			optMonths  int64
			optCanon   string
			rwFixed    *big.Int
		)

		switch rc {
		case FRTBRiskClassFX:
			bucket = strings.ToUpper(strings.TrimSpace(raw.Bucket))
			if len(bucket) == 6 && strings.HasSuffix(bucket, repCur) {
				bucket = bucket[:3]
			}
			if bucket == "" && len(strings.TrimSpace(raw.RiskFactor)) >= 3 {
				rf := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw.RiskFactor), "/", ""))
				if len(rf) == 6 && rf[3:6] == repCur {
					bucket = rf[:3]
				} else if len(rf) == 6 && rf[0:3] == repCur {
					bucket = rf[3:6]
				} else if len(rf) == 3 {
					bucket = rf
				}
			}
			if _, err := CurrencyMinorDigits(bucket); err != nil {
				return nil, fmt.Errorf("%w: sensitivities[%d] FX bucket %q must be a valid ISO 4217 currency",
					ErrInvalidFRTBPortfolio, idx, raw.Bucket)
			}
			if bucket == repCur {
				// FX risk of reporting currency against itself is identically zero per MAR21.14.
				continue
			}
			factorName = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw.RiskFactor), "/", ""))
			if factorName == "" {
				factorName = bucket + repCur
			}
			if rm == FRTBMeasureVega {
				optRaw := raw.OptionMaturity
				if strings.TrimSpace(optRaw) == "" {
					optRaw = raw.Tenor
				}
				if strings.TrimSpace(optRaw) == "" {
					optRaw = "1Y"
				}
				optMonths, optCanon, err = parseFRTBTenorMonths(optRaw)
				if err != nil {
					return nil, fmt.Errorf("sensitivities[%d] FX Vega option_maturity: %w", idx, err)
				}
			}
			if raw.RiskWeightBpsOverride > 0 {
				rwFixed = frtbFromBps(raw.RiskWeightBpsOverride)
			} else if rm == FRTBMeasureVega {
				rwFixed = frtbFromBps(10_000) // MAR21.93 FX Vega RW = 100%
			} else {
				// MAR21.88 FX Delta & Curvature RW = 15% (divided by sqrt(2) for specified liquid currency pairs).
				rwFixed = frtbFromBps(1500)
				if liquidFX[bucket+repCur] || liquidFX[factorName] {
					rwFixed = frtbDiv(rwFixed, frtbSqrt2)
				}
			}

		case FRTBRiskClassGIRR:
			bucket = strings.ToUpper(strings.TrimSpace(raw.Bucket))
			if _, err := CurrencyMinorDigits(bucket); err != nil {
				return nil, fmt.Errorf("%w: sensitivities[%d] GIRR bucket %q must be a valid ISO 4217 currency",
					ErrInvalidFRTBPortfolio, idx, raw.Bucket)
			}
			curve = strings.ToUpper(strings.TrimSpace(raw.Curve))
			if curve == "" {
				curve = "OIS"
			}
			factorName = strings.ToUpper(strings.TrimSpace(raw.RiskFactor))
			if factorName == "" {
				factorName = bucket + "_" + curve
			}
			switch rm {
			case FRTBMeasureDelta:
				tenorRaw := raw.Tenor
				if strings.TrimSpace(tenorRaw) == "" {
					return nil, fmt.Errorf("%w: sensitivities[%d] GIRR DELTA requires a MAR21 tenor vertex", ErrInvalidFRTBPortfolio, idx)
				}
				tMonths, tCanon, err = parseFRTBTenorMonths(tenorRaw)
				if err != nil {
					return nil, fmt.Errorf("sensitivities[%d] GIRR tenor: %w", idx, err)
				}
				if raw.RiskWeightBpsOverride > 0 {
					rwFixed = frtbFromBps(raw.RiskWeightBpsOverride)
				} else {
					rwFixed = frtbFromBps(supervisoryGIRRDeltaRWBps(tCanon))
					if liquidGIRR[bucket] {
						rwFixed = frtbDiv(rwFixed, frtbSqrt2)
					}
				}
			case FRTBMeasureVega:
				tenorRaw := raw.Tenor
				if strings.TrimSpace(tenorRaw) == "" {
					tenorRaw = "5Y"
				}
				tMonths, tCanon, err = parseFRTBTenorMonths(tenorRaw)
				if err != nil {
					return nil, fmt.Errorf("sensitivities[%d] GIRR Vega underlying tenor: %w", idx, err)
				}
				optRaw := raw.OptionMaturity
				if strings.TrimSpace(optRaw) == "" {
					optRaw = "1Y"
				}
				optMonths, optCanon, err = parseFRTBTenorMonths(optRaw)
				if err != nil {
					return nil, fmt.Errorf("sensitivities[%d] GIRR Vega option_maturity: %w", idx, err)
				}
				if raw.RiskWeightBpsOverride > 0 {
					rwFixed = frtbFromBps(raw.RiskWeightBpsOverride)
				} else {
					rwFixed = frtbFromBps(10_000) // MAR21.93 GIRR Vega RW = 100%
				}
			case FRTBMeasureCurvature:
				// MAR21.99 GIRR Curvature parallel curve shift uses the highest Delta RW (1.7% = 170 bps) per currency!
				factorName = bucket
				curve = "CURVE"
				if raw.RiskWeightBpsOverride > 0 {
					rwFixed = frtbFromBps(raw.RiskWeightBpsOverride)
				} else {
					rwFixed = frtbFromBps(170)
					if liquidGIRR[bucket] {
						rwFixed = frtbDiv(rwFixed, frtbSqrt2)
					}
				}
			}

		case FRTBRiskClassCSR:
			csrSpec, err = resolveCSRBucket(raw.Bucket)
			if err != nil {
				return nil, fmt.Errorf("sensitivities[%d]: %w", idx, err)
			}
			bucket = csrSpec.Code
			factorName = strings.ToUpper(strings.TrimSpace(raw.RiskFactor))
			if factorName == "" {
				return nil, fmt.Errorf("%w: sensitivities[%d] CSR requires issuer/name RiskFactor", ErrInvalidFRTBPortfolio, idx)
			}
			curve = strings.ToUpper(strings.TrimSpace(raw.Curve))
			if curve == "" {
				curve = "CDS"
			}
			switch rm {
			case FRTBMeasureDelta:
				tenorRaw := raw.Tenor
				if strings.TrimSpace(tenorRaw) == "" {
					tenorRaw = "5Y"
				}
				tMonths, tCanon, err = parseFRTBTenorMonths(tenorRaw)
				if err != nil {
					return nil, fmt.Errorf("sensitivities[%d] CSR tenor: %w", idx, err)
				}
				if raw.RiskWeightBpsOverride > 0 {
					rwFixed = frtbFromBps(raw.RiskWeightBpsOverride)
				} else {
					rwFixed = frtbFromBps(csrSpec.DeltaRWBps)
				}
			case FRTBMeasureVega:
				tenorRaw := raw.Tenor
				if strings.TrimSpace(tenorRaw) == "" {
					tenorRaw = "5Y"
				}
				tMonths, tCanon, err = parseFRTBTenorMonths(tenorRaw)
				if err != nil {
					return nil, fmt.Errorf("sensitivities[%d] CSR Vega tenor: %w", idx, err)
				}
				optRaw := raw.OptionMaturity
				if strings.TrimSpace(optRaw) == "" {
					optRaw = "1Y"
				}
				optMonths, optCanon, err = parseFRTBTenorMonths(optRaw)
				if err != nil {
					return nil, fmt.Errorf("sensitivities[%d] CSR Vega option_maturity: %w", idx, err)
				}
				if raw.RiskWeightBpsOverride > 0 {
					rwFixed = frtbFromBps(raw.RiskWeightBpsOverride)
				} else {
					rwFixed = frtbFromBps(10_000) // MAR21.93 CSR Vega RW = 100%
				}
			case FRTBMeasureCurvature:
				curve = "ISSUER"
				if raw.RiskWeightBpsOverride > 0 {
					rwFixed = frtbFromBps(raw.RiskWeightBpsOverride)
				} else {
					rwFixed = frtbFromBps(csrSpec.DeltaRWBps)
				}
			}
		}

		fKey := strings.Join([]string{
			string(rc),
			string(rm),
			bucket,
			factorName,
			curve,
			tCanon,
			optCanon,
		}, "|")

		existing, ok := factorMap[fKey]
		if !ok {
			existing = &normalizedFRTBFactor{
				key:          fKey,
				riskClass:    rc,
				measure:      rm,
				bucket:       bucket,
				csrSpec:      csrSpec,
				factorName:   factorName,
				curve:        curve,
				tenorMonths:  tMonths,
				tenorCanon:   tCanon,
				optMatMonths: optMonths,
				optMatCanon:  optCanon,
				rwFixed:      rwFixed,
				sFixed:       new(big.Int),
				upPnLFixed:   new(big.Int),
				downPnLFixed: new(big.Int),
			}
			factorMap[fKey] = existing
		}
		existing.sFixed.Add(existing.sFixed, sFixed)
		if rm == FRTBMeasureCurvature {
			existing.upPnLFixed.Add(existing.upPnLFixed, frtbFromInt64(raw.UpwardShockPnLMinor))
			existing.downPnLFixed.Add(existing.downPnLFixed, frtbFromInt64(raw.DownwardShockPnLMinor))
		}
	}

	// Finalize weighted sensitivities WS_k (for Delta & Vega) and nonlinear Curvature CVR_k = -min(CVR_k^+, CVR_k^-).
	type groupKey struct {
		rc FRTBRiskClass
		rm FRTBRiskMeasure
	}
	byClassMeasureBucket := make(map[groupKey]map[string][]*normalizedFRTBFactor)
	allRiskClasses := []FRTBRiskClass{FRTBRiskClassFX, FRTBRiskClassGIRR, FRTBRiskClassCSR}
	allMeasures := []FRTBRiskMeasure{FRTBMeasureDelta, FRTBMeasureVega, FRTBMeasureCurvature}

	sortedKeys := make([]string, 0, len(factorMap))
	for k := range factorMap {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, k := range sortedKeys {
		f := factorMap[k]
		if f.measure == FRTBMeasureCurvature {
			// Basel III MAR21.5(2)(a):
			//   CVR_k^+ = UpwardShockPnL   - RW_k * s_k
			//   CVR_k^- = DownwardShockPnL + RW_k * s_k
			//   CVR_k   = -min(CVR_k^+, CVR_k^-)
			linearShock := frtbMul(f.rwFixed, f.sFixed)
			cvrPlus := new(big.Int).Sub(f.upPnLFixed, linearShock)
			cvrMinus := new(big.Int).Add(f.downPnLFixed, linearShock)
			minCVR := cvrPlus
			if cvrMinus.Cmp(minCVR) < 0 {
				minCVR = cvrMinus
			}
			f.wsOrCVR = new(big.Int).Neg(minCVR)
		} else {
			f.wsOrCVR = frtbMul(f.rwFixed, f.sFixed)
		}
		if f.wsOrCVR.Sign() == 0 {
			continue
		}
		gk := groupKey{rc: f.riskClass, rm: f.measure}
		if byClassMeasureBucket[gk] == nil {
			byClassMeasureBucket[gk] = make(map[string][]*normalizedFRTBFactor)
		}
		byClassMeasureBucket[gk][f.bucket] = append(byClassMeasureBucket[gk][f.bucket], f)
	}

	// Evaluate all three Basel III MAR21.6 correlation scenarios deterministically.
	scenarios := []FRTBCorrelationScenario{FRTBScenarioLow, FRTBScenarioMedium, FRTBScenarioHigh}
	scenarioResults := make(map[FRTBCorrelationScenario]FRTBScenarioResult, 3)
	scenarioExactTotals := make(map[FRTBCorrelationScenario]*big.Int, 3)

	for _, scen := range scenarios {
		classBreakdowns := make(map[FRTBRiskClass]FRTBRiskClassScenarioBreakdown, 3)
		scenDeltaExact := new(big.Int)
		scenVegaExact := new(big.Int)
		scenCurvExact := new(big.Int)
		scenTotalExact := new(big.Int)

		for _, rc := range allRiskClasses {
			rcExact := new(big.Int)
			var deltaMinor, vegaMinor, curvMinor int64
			var deltaBuckets, vegaBuckets, curvBuckets []FRTBBucketCharge

			for _, rm := range allMeasures {
				bucketMap := byClassMeasureBucket[groupKey{rc: rc, rm: rm}]
				measureExact, bCharges, err := aggregateFRTBClassMeasure(rc, rm, bucketMap, scen)
				if err != nil {
					return nil, err
				}
				mMinor, err := frtbCeilToInt64(measureExact)
				if err != nil {
					return nil, err
				}
				rcExact.Add(rcExact, measureExact)
				switch rm {
				case FRTBMeasureDelta:
					deltaMinor = mMinor
					deltaBuckets = bCharges
					scenDeltaExact.Add(scenDeltaExact, measureExact)
				case FRTBMeasureVega:
					vegaMinor = mMinor
					vegaBuckets = bCharges
					scenVegaExact.Add(scenVegaExact, measureExact)
				case FRTBMeasureCurvature:
					curvMinor = mMinor
					curvBuckets = bCharges
					scenCurvExact.Add(scenCurvExact, measureExact)
				}
			}

			rcMinor, err := frtbCeilToInt64(rcExact)
			if err != nil {
				return nil, err
			}
			scenTotalExact.Add(scenTotalExact, rcExact)
			classBreakdowns[rc] = FRTBRiskClassScenarioBreakdown{
				RiskClass:      rc,
				DeltaMinor:     deltaMinor,
				VegaMinor:      vegaMinor,
				CurvatureMinor: curvMinor,
				TotalMinor:     rcMinor,
				TotalDecimal:   frtbFormatDecimal(rcExact, 6),
				DeltaBuckets:   deltaBuckets,
				VegaBuckets:    vegaBuckets,
				CurvBuckets:    curvBuckets,
			}
		}

		totMinor, err := frtbCeilToInt64(scenTotalExact)
		if err != nil {
			return nil, err
		}
		dMinor, err := frtbCeilToInt64(scenDeltaExact)
		if err != nil {
			return nil, err
		}
		vMinor, err := frtbCeilToInt64(scenVegaExact)
		if err != nil {
			return nil, err
		}
		cMinor, err := frtbCeilToInt64(scenCurvExact)
		if err != nil {
			return nil, err
		}

		scenarioExactTotals[scen] = scenTotalExact
		scenarioResults[scen] = FRTBScenarioResult{
			Scenario:         scen,
			DeltaTotalMinor:  dMinor,
			VegaTotalMinor:   vMinor,
			CurvatureMinor:   cMinor,
			TotalChargeMinor: totMinor,
			TotalDecimal:     frtbFormatDecimal(scenTotalExact, 6),
			ByRiskClass:      classBreakdowns,
		}
	}

	// Binding capital is max(K_low, K_med, K_high) rounded conservatively via ceiling!
	bindingScenario := FRTBScenarioMedium
	bindingExact := scenarioExactTotals[FRTBScenarioMedium]
	if scenarioExactTotals[FRTBScenarioHigh].Cmp(bindingExact) > 0 {
		bindingScenario = FRTBScenarioHigh
		bindingExact = scenarioExactTotals[FRTBScenarioHigh]
	}
	if scenarioExactTotals[FRTBScenarioLow].Cmp(bindingExact) > 0 {
		bindingScenario = FRTBScenarioLow
		bindingExact = scenarioExactTotals[FRTBScenarioLow]
	}

	lowMinor := scenarioResults[FRTBScenarioLow].TotalChargeMinor
	medMinor := scenarioResults[FRTBScenarioMedium].TotalChargeMinor
	highMinor := scenarioResults[FRTBScenarioHigh].TotalChargeMinor

	totalCapitalMinor, err := frtbCeilToInt64(bindingExact)
	if err != nil {
		return nil, err
	}
	if lowMinor > totalCapitalMinor {
		totalCapitalMinor = lowMinor
		bindingScenario = FRTBScenarioLow
	}
	if highMinor > totalCapitalMinor {
		totalCapitalMinor = highMinor
		bindingScenario = FRTBScenarioHigh
	}
	if medMinor > totalCapitalMinor {
		totalCapitalMinor = medMinor
		bindingScenario = FRTBScenarioMedium
	}

	rwaExact := frtbMul(frtbFromInt64(totalCapitalMinor), frtb12p5RWA)
	totalRWAMinor, err := frtbCeilToInt64(rwaExact)
	if err != nil {
		return nil, err
	}

	// Deterministic SHA-256 audit digest across portfolio ID, currency, and exact 30-digit scenario results.
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|LOW=%s|MED=%s|HIGH=%s|CAP=%d|RWA=%d",
		portID,
		repCur,
		frtbFormatDecimal(scenarioExactTotals[FRTBScenarioLow], frtbFixedDigits),
		frtbFormatDecimal(scenarioExactTotals[FRTBScenarioMedium], frtbFixedDigits),
		frtbFormatDecimal(scenarioExactTotals[FRTBScenarioHigh], frtbFixedDigits),
		totalCapitalMinor,
		totalRWAMinor,
	)

	return &FRTBSBMCapitalResult{
		PortfolioID:         portID,
		ReportingCurrency:   repCur,
		LowScenarioMinor:    lowMinor,
		MediumScenarioMinor: medMinor,
		HighScenarioMinor:   highMinor,
		TotalCapitalMinor:   totalCapitalMinor,
		TotalRWAMinor:       totalRWAMinor,
		BindingScenario:     bindingScenario,
		Scenarios:           scenarioResults,
		PrecisionDigits:     frtbFixedDigits,
		AuditHashHex:        hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// aggregateFRTBClassMeasure computes within-bucket K_b and cross-bucket K for one (RiskClass, RiskMeasure)
// under a specific MAR21.6 correlation scenario in exact 30-digit fixed-point arithmetic.
func aggregateFRTBClassMeasure(
	rc FRTBRiskClass,
	rm FRTBRiskMeasure,
	bucketMap map[string][]*normalizedFRTBFactor,
	scenario FRTBCorrelationScenario,
) (*big.Int, []FRTBBucketCharge, error) {
	if len(bucketMap) == 0 {
		return new(big.Int), nil, nil
	}

	buckets := make([]string, 0, len(bucketMap))
	for b := range bucketMap {
		buckets = append(buckets, b)
	}
	sort.Strings(buckets)

	type bucketAgg struct {
		name    string
		csrSpec csrBucketSpec
		kb      *big.Int // K_b in minor units * 10^30
		kbSq    *big.Int // K_b^2 in minor^2 * 10^30
		sb      *big.Int // S_b = sum_k WS_k (or sum_k CVR_k) in minor units * 10^30
		count   int
	}

	aggs := make([]bucketAgg, 0, len(buckets))
	for _, bName := range buckets {
		factors := bucketMap[bName]
		radicand := new(big.Int)
		sb := new(big.Int)

		for i, fk := range factors {
			sb.Add(sb, fk.wsOrCVR)

			if rm == FRTBMeasureCurvature {
				// MAR21.5(2)(e): diagonal uses max(0, CVR_k)^2.
				if fk.wsOrCVR.Sign() > 0 {
					diag := frtbMul(fk.wsOrCVR, fk.wsOrCVR)
					radicand.Add(radicand, diag)
				}
			} else {
				diag := frtbMul(fk.wsOrCVR, fk.wsOrCVR)
				radicand.Add(radicand, diag)
			}

			for j := i + 1; j < len(factors); j++ {
				fl := factors[j]
				if rm == FRTBMeasureCurvature && fk.wsOrCVR.Sign() < 0 && fl.wsOrCVR.Sign() < 0 {
					// MAR21.5 psi(CVR_k, CVR_l) = 0 when both CVR_k < 0 and CVR_l < 0.
					continue
				}
				baseRho := computeBaseWithinBucketCorrelation(fk, fl)
				scenRho := frtbScenarioCorrelation(baseRho, scenario)
				pairProd := frtbMul(fk.wsOrCVR, fl.wsOrCVR)
				pairWeighted := frtbMul(scenRho, pairProd)
				// Both (k, l) and (l, k) contribute symmetrically: 2 * rho_{kl} * WS_k * WS_l.
				pairWeighted.Mul(pairWeighted, big.NewInt(2))
				radicand.Add(radicand, pairWeighted)
			}
		}

		if radicand.Sign() < 0 {
			radicand = new(big.Int)
		}
		kb := frtbSqrt(radicand)
		aggs = append(aggs, bucketAgg{
			name:    bName,
			csrSpec: factors[0].csrSpec,
			kb:      kb,
			kbSq:    radicand,
			sb:      sb,
			count:   len(factors),
		})
	}

	// Cross-bucket aggregation: sqrt(sum_b K_b^2 + sum_{b != c} gamma_{bc} S_b S_c)
	// ForCSR bucket "16" ("OTHER"), MAR21.56 adds K_other linearly outside cross-bucket correlation (which equals gamma_{16,c} = 0 when S_16 doesn't reduce radical, or MAR21.51 standalone K_16; let's check: for CSR bucket 16, MAR21.56 sets K_other = sum_k |WS_k| or K_16 with gamma=0, and with gamma=0 sqrt(sum_{b!=16} + K_16^2) vs standalone: MAR21.55 specifies gamma=0% between bucket 16 and buckets 1..15 inside the same cross-bucket formula!).
	sumKbSq := new(big.Int)
	for _, a := range aggs {
		sumKbSq.Add(sumKbSq, a.kbSq)
	}

	crossRadicand := new(big.Int).Set(sumKbSq)
	for i := 0; i < len(aggs); i++ {
		for j := i + 1; j < len(aggs); j++ {
			if rm == FRTBMeasureCurvature && aggs[i].sb.Sign() < 0 && aggs[j].sb.Sign() < 0 {
				continue
			}
			baseGamma := computeBaseCrossBucketGamma(rc, rm, aggs[i].name, aggs[j].name, aggs[i].csrSpec, aggs[j].csrSpec)
			if baseGamma.Sign() == 0 {
				continue
			}
			scenGamma := frtbScenarioCorrelation(baseGamma, scenario)
			crossProd := frtbMul(aggs[i].sb, aggs[j].sb)
			crossTerm := frtbMul(scenGamma, crossProd)
			crossTerm.Mul(crossTerm, big.NewInt(2))
			crossRadicand.Add(crossRadicand, crossTerm)
		}
	}

	usedAlt := false
	if rm != FRTBMeasureCurvature && crossRadicand.Sign() < 0 {
		// Basel III MAR21.4(5) fallback when radicand < 0: clamp S_b_alt = max(min(S_b, K_b), -K_b).
		usedAlt = true
		crossRadicand = new(big.Int).Set(sumKbSq)
		clampedSb := make([]*big.Int, len(aggs))
		for i, a := range aggs {
			s := new(big.Int).Set(a.sb)
			if s.Cmp(a.kb) > 0 {
				s = new(big.Int).Set(a.kb)
			}
			negKb := new(big.Int).Neg(a.kb)
			if s.Cmp(negKb) < 0 {
				s = negKb
			}
			clampedSb[i] = s
		}
		for i := 0; i < len(aggs); i++ {
			for j := i + 1; j < len(aggs); j++ {
				baseGamma := computeBaseCrossBucketGamma(rc, rm, aggs[i].name, aggs[j].name, aggs[i].csrSpec, aggs[j].csrSpec)
				if baseGamma.Sign() == 0 {
					continue
				}
				scenGamma := frtbScenarioCorrelation(baseGamma, scenario)
				crossProd := frtbMul(clampedSb[i], clampedSb[j])
				crossTerm := frtbMul(scenGamma, crossProd)
				crossTerm.Mul(crossTerm, big.NewInt(2))
				crossRadicand.Add(crossRadicand, crossTerm)
			}
		}
	}
	if crossRadicand.Sign() < 0 {
		crossRadicand = new(big.Int)
	}

	outBuckets := make([]FRTBBucketCharge, 0, len(aggs))
	for _, a := range aggs {
		kbMinor, err := frtbCeilToInt64(a.kb)
		if err != nil {
			return nil, nil, err
		}
		sbNeg := a.sb.Sign() < 0
		sbAbs, err := frtbCeilToInt64(new(big.Int).Abs(a.sb))
		if err != nil {
			return nil, nil, err
		}
		if sbNeg {
			sbAbs = -sbAbs
		}
		outBuckets = append(outBuckets, FRTBBucketCharge{
			Bucket:            a.name,
			ChargeMinor:       kbMinor,
			ChargeDecimal:     frtbFormatDecimal(a.kb, 6),
			NetWeightedMinor:  sbAbs,
			FactorCount:       a.count,
			UsedAltClampedSum: usedAlt,
		})
	}

	return frtbSqrt(crossRadicand), outBuckets, nil
}

// ============================================================================
// FXTreasuryDesk -> FRTB-SBM Live Exposure Bridge
// ============================================================================

// DeskFRTBEvaluationRequest evaluates Basel III MAR21 FRTB-SBM market risk capital for live FXTreasuryDesk
// foreign-currency positions combined with optional GIRR, CSR, Vega, and Curvature desk sensitivities.
type DeskFRTBEvaluationRequest struct {
	PortfolioID             string            `json:"portfolio_id,omitempty"`
	RatesToReporting        map[string]int64  `json:"rates_to_reporting"`                   // 1 unit of ccy == rate / FXRateScale ReportingCurrency
	IncludeNostroReserves   bool              `json:"include_nostro_reserves,omitempty"`    // include Nostro + CB Facility - Intraday Repo alongside FXPosition
	LiquidFXPairs           map[string]bool   `json:"liquid_fx_pairs,omitempty"`            // optional MAR21.88 /sqrt(2) flag
	LiquidGIRRCurrencies    map[string]bool   `json:"liquid_girr_currencies,omitempty"`     // optional MAR21.44 /sqrt(2) flag
	AdditionalSensitivities []FRTBSensitivity `json:"additional_sensitivities,omitempty"`   // desk GIRR, CSR, FX Vega, and Curvature risks
}

// DeskFRTBEvaluationResult pairs live per-currency FX exposures extracted from FXTreasuryDesk with FRTBSBMCapitalResult.
type DeskFRTBEvaluationResult struct {
	DeskID                            string                `json:"desk_id"`
	ReportingCurrency                 string                `json:"reporting_currency"`
	LiveFXExposureNativeMinor         map[string]int64      `json:"live_fx_exposure_native_minor"`
	LiveFXSensitivityReportingMinor   map[string]int64      `json:"live_fx_sensitivity_reporting_minor"`
	Capital                           *FRTBSBMCapitalResult `json:"capital"`
}

// EvaluateDeskFRTBCapital bridges live FXTreasuryDesk foreign-currency trading positions (and optional Nostro liquidity)
// into Basel III MAR21 FRTB-SBM, combining them with supplied GIRR, CSR, Vega, and Curvature sensitivities.
func (d *FXTreasuryDesk) EvaluateDeskFRTBCapital(req DeskFRTBEvaluationRequest) (*DeskFRTBEvaluationResult, error) {
	normRates := make(map[string]int64, len(req.RatesToReporting)+1)
	for rawCur, rate := range req.RatesToReporting {
		c := strings.ToUpper(strings.TrimSpace(rawCur))
		if _, err := CurrencyMinorDigits(c); err != nil {
			return nil, err
		}
		if rate <= 0 {
			return nil, fmt.Errorf("%w: %s -> %s got %d", ErrInvalidFXRate, c, d.cfg.ReportingCurrency, rate)
		}
		normRates[c] = rate
	}

	d.mu.RLock()
	repCur := d.cfg.ReportingCurrency
	deskID := d.cfg.DeskID
	normRates[repCur] = FXRateScale

	sortedCurrencies := append([]string(nil), d.currencies...)
	sort.Strings(sortedCurrencies)

	nativeExp := make(map[string]int64, len(sortedCurrencies))
	repSens := make(map[string]int64, len(sortedCurrencies))
	combinedSens := make([]FRTBSensitivity, 0, len(sortedCurrencies)+len(req.AdditionalSensitivities))

	for _, ccy := range sortedCurrencies {
		if ccy == repCur {
			continue
		}
		sub := d.subLedgers[ccy]
		// FXPositionAccountID(ccy) holds the net cumulative PvP foreign-currency trading position (+long / -short).
		expMinor := sub.Balance(FXPositionAccountID(ccy))
		if req.IncludeNostroReserves {
			nostroNet := sub.Balance(FXNostroReserveAccountID(ccy)) +
				sub.Balance(FXNostroPvPHoldAccountID(ccy)) +
				sub.Balance(FXCentralBankFacilityAccountID(ccy)) -
				sub.Balance(FXIntradayRepoLiabilityAccountID(ccy))
			var ok bool
			expMinor, ok = safeAddInt64(expMinor, nostroNet)
			if !ok {
				d.mu.RUnlock()
				return nil, ErrArithmeticOverflow
			}
		}
		nativeExp[ccy] = expMinor
		if expMinor == 0 {
			continue
		}

		rate, hasRate := normRates[ccy]
		if !hasRate {
			// Fall back to latest unconsumed quote on desk if available.
			for _, q := range d.quotes {
				if q.BaseCurrency == ccy && q.QuoteCurrency == repCur && q.MidScaled > 0 {
					rate = q.MidScaled
					hasRate = true
					break
				}
			}
		}
		if !hasRate {
			d.mu.RUnlock()
			return nil, fmt.Errorf("%w: missing FX spot rate for live %s exposure -> %s", ErrInvalidFXRate, ccy, repCur)
		}

		convMinor, err := ConvertMinorUnitsBankers(expMinor, ccy, repCur, rate)
		if err != nil {
			d.mu.RUnlock()
			return nil, err
		}
		repSens[ccy] = convMinor
		if convMinor != 0 {
			combinedSens = append(combinedSens, FRTBSensitivity{
				InstrumentID:     "LIVE-FX-POS-" + ccy,
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureDelta,
				Bucket:           ccy,
				RiskFactor:       ccy + repCur,
				SensitivityMinor: convMinor,
			})
		}
	}
	d.mu.RUnlock()

	combinedSens = append(combinedSens, req.AdditionalSensitivities...)
	portID := strings.TrimSpace(req.PortfolioID)
	if portID == "" {
		portID = deskID + "-FRTB-SBM"
	}

	capRes, err := ComputeFRTBSBMCapital(FRTBSBMPortfolio{
		PortfolioID:          portID,
		ReportingCurrency:    repCur,
		Sensitivities:        combinedSens,
		LiquidFXPairs:        req.LiquidFXPairs,
		LiquidGIRRCurrencies: req.LiquidGIRRCurrencies,
	})
	if err != nil {
		return nil, err
	}

	return &DeskFRTBEvaluationResult{
		DeskID:                          deskID,
		ReportingCurrency:               repCur,
		LiveFXExposureNativeMinor:       nativeExp,
		LiveFXSensitivityReportingMinor: repSens,
		Capital:                         capRes,
	}, nil
}

// ============================================================================
// ISO 20022 pacs.004.001.09 Stateful Correspondent Payment Return & Compensation
// ============================================================================

// CorrespondentPaymentReturnRequest executes an atomic ISO 20022 pacs.004.001.09 correspondent payment return
// against an existing settled pacs.009 wire, settled PvP leg, or open camt.056 recall on FXTreasuryDesk.
type CorrespondentPaymentReturnRequest struct {
	ReturnID             string    `json:"return_id"`
	MessageID            string    `json:"message_id,omitempty"`
	OriginalSettlementID string    `json:"original_settlement_id,omitempty"`
	OriginalUETR         string    `json:"original_uetr,omitempty"`
	RecallID             string    `json:"recall_id,omitempty"`
	ReturnedAmountMinor  int64     `json:"returned_amount_minor,omitempty"` // RtrdIntrBkSttlmAmt; if 0, defaults to remaining principal minus ReturnChargeMinor
	ReturnChargeMinor    int64     `json:"return_charge_minor,omitempty"`   // optional ChrgsInf deduction / compensation charge (>= 0)
	ChargeAgentBIC       string    `json:"charge_agent_bic,omitempty"`
	ChargeBearer         string    `json:"charge_bearer,omitempty"`         // e.g. "SLEV", "SHAR", "DEBT", "CRED"
	ReturnReasonCode     string    `json:"return_reason_code,omitempty"`    // e.g. "AC04", "AM04", "RR04", "FOCR"
	AdditionalInfo       string    `json:"additional_info,omitempty"`
	SettlementMethod     string    `json:"settlement_method,omitempty"`     // "INDA", "CLRG", "INGA", "COVE"
	ClearingSystem       string    `json:"clearing_system,omitempty"`       // optional e.g. "TGT", "CLS", "FDW", ""
	ReturnedAt           time.Time `json:"returned_at,omitempty"`
	Pacs004XML           []byte    `json:"pacs004_xml,omitempty"`           // optional raw inbound pacs.004.001.09 XML to validate & apply
}

// CorrespondentPaymentReturnResult reports a settled ISO 20022 pacs.004.001.09 correspondent return on FXTreasuryDesk.
type CorrespondentPaymentReturnResult struct {
	ReturnID                    string    `json:"return_id"`
	MessageID                   string    `json:"message_id"`
	OriginalSettlementID        string    `json:"original_settlement_id"`
	OriginalUETR                string    `json:"original_uetr"`
	OriginalMessageID           string    `json:"original_message_id"`
	OriginalMessageName         string    `json:"original_message_name"`
	OriginalEndToEndID          string    `json:"original_end_to_end_id"`
	LinkedRecallID              string    `json:"linked_recall_id,omitempty"`
	Direction                   string    `json:"direction"` // "INBOUND_RETURN" (returning our outbound wire) or "OUTBOUND_RETURN" (returning their inbound wire)
	Currency                    string    `json:"currency"`
	OriginalPrincipalMinor      int64     `json:"original_principal_minor"`
	ReturnedInterbankAmtMinor   int64     `json:"returned_interbank_amt_minor"`
	ReturnChargeMinor           int64     `json:"return_charge_minor"`
	CumulativeReturnedPrincipal int64     `json:"cumulative_returned_principal"`
	RemainingReturnableMinor    int64     `json:"remaining_returnable_minor"`
	ReturnReasonCode            string    `json:"return_reason_code"`
	SettlementDate              string    `json:"settlement_date"`
	LedgerTxID                  string    `json:"ledger_tx_id"`
	Pacs004XML                  []byte    `json:"pacs004_xml"`
	ReturnedAt                  time.Time `json:"returned_at"`
	TrialBalanceOK              bool      `json:"trial_balance_ok"`
	IdempotentReplay            bool      `json:"idempotent_replay"`
}

type correspondentPacs004ReturnEntry struct {
	fingerprint string
	result      *CorrespondentPaymentReturnResult
}

func cloneCorrespondentPacs004ReturnResult(r *CorrespondentPaymentReturnResult, replay bool) *CorrespondentPaymentReturnResult {
	cp := *r
	if len(r.Pacs004XML) > 0 {
		cp.Pacs004XML = append([]byte(nil), r.Pacs004XML...)
	}
	cp.IdempotentReplay = replay
	return &cp
}

func isSupportedPacs004CorrespondentReason(code string) bool {
	switch code {
	case ReasonClosedAccount,                 // "AC04"
		ReasonInsufficientPrefundedLiquidity, // "AM04"
		ReasonRegulatoryBlocked,              // "RR04"
		ReasonFollowingCancellationRequest,   // "FOCR"
		ReasonIncorrectAccount,               // "AC01"
		ReasonTransactionForbidden,           // "AG01"
		ReasonCustomerReturnRequest,          // "MD06"
		ReasonFraudulentOrigin,               // "FRAD"
		ReasonDuplicatePayment,               // "DUPL"
		RecallReasonTech,                     // "TECH"
		RecallReasonWrongAmount,              // "AM09"
		RecallReasonRequestedByCustomer:      // "CUST"
		return true
	default:
		return false
	}
}

// ExecutePaymentReturnPacs004 executes an atomic ISO 20022 pacs.004.001.09 PaymentReturnV09 workflow on FXTreasuryDesk:
//   - Validates linkage to an existing settled outbound/inbound correspondent pacs.009 wire, settled PvP leg, or open camt.056 recall.
//   - Enforces ReturnID idempotency (IdempotentReplay: true on identical retry; ErrPaymentReturnConflict on parameter mismatch).
//   - Prevents double-returning or returning principal + charges > original settled principal across both pacs.004 and camt.029.
//   - Posts atomic int64 double-entry reversal + return-charge compensation postings preserving TrialBalance parity.
//   - Emits canonical pacs.004.001.09 XML verified via ParseISO20022Pacs004.
func (d *FXTreasuryDesk) ExecutePaymentReturnPacs004(req CorrespondentPaymentReturnRequest) (*CorrespondentPaymentReturnResult, error) {
	var parsedInbound *Pacs004PaymentReturn
	if len(req.Pacs004XML) > 0 {
		var err error
		parsedInbound, err = ParseISO20022Pacs004(req.Pacs004XML)
		if err != nil {
			return nil, err
		}
		if len(parsedInbound.Transactions) != 1 {
			return nil, fmt.Errorf("%w: ExecutePaymentReturnPacs004 expects 1 TxInf in Pacs004XML, got %d",
				ErrInvalidPaymentReturnRequest, len(parsedInbound.Transactions))
		}
	}

	returnID := strings.TrimSpace(req.ReturnID)
	msgID := strings.TrimSpace(req.MessageID)
	settleID := strings.TrimSpace(req.OriginalSettlementID)
	uetr := strings.TrimSpace(req.OriginalUETR)
	recallID := strings.TrimSpace(req.RecallID)
	retAmt := req.ReturnedAmountMinor
	chgAmt := req.ReturnChargeMinor
	chgBIC := strings.TrimSpace(req.ChargeAgentBIC)
	chgBr := strings.ToUpper(strings.TrimSpace(req.ChargeBearer))
	rsnCd := strings.ToUpper(strings.TrimSpace(req.ReturnReasonCode))
	addtlInf := strings.TrimSpace(req.AdditionalInfo)
	sttlmMtd := strings.ToUpper(strings.TrimSpace(req.SettlementMethod))
	clrSys := strings.ToUpper(strings.TrimSpace(req.ClearingSystem))
	returnedAt := req.ReturnedAt

	if parsedInbound != nil {
		tx0 := parsedInbound.Transactions[0]
		if returnID == "" {
			returnID = tx0.ReturnID
		} else if returnID != tx0.ReturnID {
			return nil, fmt.Errorf("%w: ReturnID %q != Pacs004XML RtrId %q", ErrPaymentReturnConflict, returnID, tx0.ReturnID)
		}
		if msgID == "" {
			msgID = parsedInbound.MessageID
		}
		if uetr == "" {
			uetr = tx0.OriginalUETR
		} else if uetr != tx0.OriginalUETR {
			return nil, fmt.Errorf("%w: OriginalUETR %q != Pacs004XML OrgnlUETR %q", ErrPaymentReturnConflict, uetr, tx0.OriginalUETR)
		}
		if retAmt == 0 {
			retAmt = tx0.ReturnedInterbankAmtMinor
		} else if retAmt != tx0.ReturnedInterbankAmtMinor {
			return nil, fmt.Errorf("%w: ReturnedAmountMinor %d != Pacs004XML RtrdIntrBkSttlmAmt %d",
				ErrPaymentReturnConflict, retAmt, tx0.ReturnedInterbankAmtMinor)
		}
		var xmlChargesSum int64
		for _, ch := range tx0.ChargesInfo {
			var ok bool
			xmlChargesSum, ok = safeAddInt64(xmlChargesSum, ch.AmountMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			if chgBIC == "" && ch.Agent.BICFI != "" {
				chgBIC = ch.Agent.BICFI
			}
		}
		if chgAmt == 0 {
			chgAmt = xmlChargesSum
		} else if xmlChargesSum > 0 && chgAmt != xmlChargesSum {
			return nil, fmt.Errorf("%w: ReturnChargeMinor %d != Pacs004XML ChrgsInf sum %d",
				ErrPaymentReturnConflict, chgAmt, xmlChargesSum)
		}
		if chgBr == "" {
			chgBr = tx0.ChargeBearer
		}
		if rsnCd == "" {
			rsnCd = tx0.ReturnReasonCode
		}
		if addtlInf == "" {
			addtlInf = tx0.AdditionalInfo
		}
		if sttlmMtd == "" {
			sttlmMtd = parsedInbound.SettlementMethod
		}
		if clrSys == "" {
			clrSys = string(parsedInbound.ClearingSystem)
		}
		if returnedAt.IsZero() {
			returnedAt = parsedInbound.CreationDateTime
		}
	}

	if returnID == "" {
		return nil, fmt.Errorf("%w: return_id is required", ErrInvalidPaymentReturnRequest)
	}
	if retAmt < 0 || chgAmt < 0 {
		return nil, fmt.Errorf("%w: returned_amount_minor (%d) and return_charge_minor (%d) must be >= 0",
			ErrInvalidPaymentReturnRequest, retAmt, chgAmt)
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	// Locate target settled payment or open camt.056 recall.
	var (
		linkedRecall *paymentRecallEntry
		matchedWire  *CorrespondentWireResult
		matchedPvP   *PvPSettlementResult
	)

	if recallID != "" {
		linkedRecall = d.recallsByID[recallID]
		if linkedRecall == nil {
			return nil, fmt.Errorf("%w: recall_id=%q", ErrPaymentReturnTargetNotFound, recallID)
		}
		if uetr == "" {
			uetr = linkedRecall.record.OriginalUETR
		} else if uetr != linkedRecall.record.OriginalUETR {
			return nil, fmt.Errorf("%w: recall_id=%q belongs to UETR %s, not %s",
				ErrInvalidPaymentReturnRequest, recallID, linkedRecall.record.OriginalUETR, uetr)
		}
		if settleID == "" {
			settleID = linkedRecall.record.OriginalSettlementID
		}
	}

	if settleID != "" {
		if w, ok := d.wiresBySettlementID[settleID]; ok {
			matchedWire = w.result
		} else if p, ok := d.bySettlementID[settleID]; ok {
			matchedPvP = p.result
		}
	}
	if matchedWire == nil && matchedPvP == nil && uetr != "" {
		if w, ok := d.wiresByUETR[uetr]; ok {
			matchedWire = w.result
		} else if p, ok := d.byUETR[uetr]; ok {
			matchedPvP = p.result
		}
	}

	// Auto-link an open camt.056 recall on this UETR if present!
	if linkedRecall == nil && uetr != "" {
		if openRecallID, hasOpen := d.activeRecallByUETR[uetr]; hasOpen {
			linkedRecall = d.recallsByID[openRecallID]
			recallID = openRecallID
		}
	} else if linkedRecall == nil && matchedWire != nil {
		if openRecallID, hasOpen := d.activeRecallByUETR[matchedWire.UETR]; hasOpen {
			linkedRecall = d.recallsByID[openRecallID]
			recallID = openRecallID
		}
	} else if linkedRecall == nil && matchedPvP != nil {
		if openRecallID, hasOpen := d.activeRecallByUETR[matchedPvP.UETR]; hasOpen {
			linkedRecall = d.recallsByID[openRecallID]
			recallID = openRecallID
		}
	}

	if matchedWire == nil && matchedPvP == nil && linkedRecall == nil {
		return nil, fmt.Errorf("%w: settlement_id=%q uetr=%q", ErrPaymentReturnTargetNotFound, settleID, uetr)
	}

	var (
		ccy               string
		origPrincipal     int64
		origMsgID         string
		origMsgNm         string
		origCreDt         time.Time
		origInstrID       string
		origE2E           string
		origTxID          string
		origSttlmDt       string
		cptyBIC           string
		returnDir         string // "INBOUND_RETURN" or "OUTBOUND_RETURN"
		directOffsetAcct  string
	)

	switch {
	case matchedWire != nil:
		if settleID != "" && settleID != matchedWire.SettlementID {
			return nil, fmt.Errorf("%w: OriginalSettlementID %q != settled wire %q",
				ErrInvalidPaymentReturnRequest, settleID, matchedWire.SettlementID)
		}
		if uetr != "" && uetr != matchedWire.UETR {
			return nil, fmt.Errorf("%w: OriginalUETR %q != settled wire %q",
				ErrInvalidPaymentReturnRequest, uetr, matchedWire.UETR)
		}
		settleID = matchedWire.SettlementID
		uetr = matchedWire.UETR
		ccy = matchedWire.Currency
		origPrincipal = matchedWire.AmountMinor
		origMsgID = matchedWire.MsgID
		origMsgNm = "pacs.009.001.08"
		origCreDt = matchedWire.SettledAt
		origInstrID = matchedWire.InstructionID
		origE2E = matchedWire.EndToEndID
		origTxID = matchedWire.TxID
		origSttlmDt = matchedWire.SettlementDate
		cptyBIC = matchedWire.CounterpartyBIC
		directOffsetAcct = FXCounterpartyClearingAccountID(ccy)
		if matchedWire.Direction == "OUTBOUND" {
			returnDir = "INBOUND_RETURN"
		} else {
			returnDir = "OUTBOUND_RETURN"
		}

	case matchedPvP != nil:
		if matchedPvP.Status != PvPStatusSettled {
			return nil, fmt.Errorf("%w: PvP settlement %s (%s) is %s, not SETTLED",
				ErrInvalidPaymentReturnRequest, matchedPvP.SettlementID, matchedPvP.UETR, matchedPvP.Status)
		}
		settleID = matchedPvP.SettlementID
		uetr = matchedPvP.UETR
		ccy = matchedPvP.SellCurrency
		origPrincipal = matchedPvP.SellAmountMinor
		origMsgID = "PACS009-OUT-" + settleID
		origMsgNm = "pacs.009.001.08"
		origInstrID = "INSTR-OUT-" + settleID
		origE2E = "E2E-SELL-" + settleID
		origTxID = "TX-SELL-" + settleID
		if len(matchedPvP.OutboundPacs009XML) > 0 {
			if p009, err := ParseISO20022Pacs009(matchedPvP.OutboundPacs009XML); err == nil {
				origCreDt = p009.CreationDateTime
				origSttlmDt = p009.SettlementDate
				cptyBIC = p009.InstructedAgentBIC
			}
		}
		directOffsetAcct = FXPositionAccountID(ccy)
		returnDir = "INBOUND_RETURN"

	case linkedRecall != nil:
		rec := linkedRecall.record
		settleID = rec.OriginalSettlementID
		uetr = rec.OriginalUETR
		ccy = rec.Currency
		origPrincipal = rec.OriginalAmountMinor
		origMsgID = rec.OriginalMsgID
		origMsgNm = rec.OriginalMsgNameID
		origInstrID = rec.OriginalInstructionID
		origE2E = rec.OriginalEndToEndID
		origTxID = rec.OriginalTxID
		origSttlmDt = rec.OriginalSettlementDate
		cptyBIC = rec.AssigneeBIC
		directOffsetAcct = linkedRecall.offsetAccountID
		returnDir = "INBOUND_RETURN"
	}

	if rsnCd == "" {
		if linkedRecall != nil {
			rsnCd = ReasonFollowingCancellationRequest // "FOCR"
		} else {
			rsnCd = ReasonClosedAccount // "AC04"
		}
	}
	if !isSupportedPacs004CorrespondentReason(rsnCd) {
		return nil, fmt.Errorf("%w: unsupported pacs.004 ReturnReasonCode %q (expected AC04, AM04, RR04, FOCR, DUPL, FRAD, MD06, AC01, AG01, TECH, or AM09)",
			ErrInvalidPaymentReturnRequest, rsnCd)
	}

	alreadyReturned := d.returnedPrincipalByUETR[uetr]
	remainingBefore := origPrincipal - alreadyReturned

	// Default ReturnedAmountMinor to remaining returnable principal minus ReturnChargeMinor when omitted (0)
	// ONLY if this ReturnID hasn't been seen yet; if it HAS been seen, compute fingerprint against normalized values!
	resolvedRetAmt := retAmt
	if resolvedRetAmt == 0 {
		if ex, exists := d.pacs004ReturnsByID[returnID]; exists {
			resolvedRetAmt = ex.result.ReturnedInterbankAmtMinor
		} else if remainingBefore > chgAmt {
			resolvedRetAmt = remainingBefore - chgAmt
		}
	}

	fp := strings.Join([]string{
		returnID,
		uetr,
		settleID,
		recallID,
		strconv.FormatInt(resolvedRetAmt, 10),
		strconv.FormatInt(chgAmt, 10),
		rsnCd,
		chgBr,
		sttlmMtd,
		clrSys,
	}, "|")

	// 1. Check ReturnID idempotency FIRST so identical retries return IdempotentReplay: true cleanly!
	if existing, exists := d.pacs004ReturnsByID[returnID]; exists {
		if existing.fingerprint != fp {
			return nil, fmt.Errorf("%w: return_id=%q reused with mutated parameters", ErrPaymentReturnConflict, returnID)
		}
		return cloneCorrespondentPacs004ReturnResult(existing.result, true), nil
	}

	// 2. Validate linked recall state & remaining principal cap (prevent double-returns or > original principal!).
	if linkedRecall != nil && linkedRecall.record.Status != RecallStatusOpen {
		return nil, fmt.Errorf("%w: linked camt.056 recall %q is already %s",
			ErrRecallStateConflict, linkedRecall.record.RecallID, linkedRecall.record.Status)
	}
	if remainingBefore <= 0 {
		return nil, fmt.Errorf("%w: UETR %s original principal %d %s has already been 100%% returned",
			ErrPaymentReturnExceedsPrincipal, uetr, origPrincipal, ccy)
	}
	if resolvedRetAmt <= 0 {
		return nil, fmt.Errorf("%w: returned_amount_minor (%d) must be > 0", ErrInvalidPaymentReturnRequest, resolvedRetAmt)
	}
	principalConsumed, ok := safeAddInt64(resolvedRetAmt, chgAmt)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if principalConsumed > remainingBefore {
		return nil, fmt.Errorf("%w: returned (%d) + charges (%d) = %d exceeds remaining returnable principal %d (original %d, already returned %d)",
			ErrPaymentReturnExceedsPrincipal, resolvedRetAmt, chgAmt, principalConsumed, remainingBefore, origPrincipal, alreadyReturned)
	}

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, fmt.Errorf("%w: currency %s is not configured on desk %s", ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}

	nostroID := FXNostroReserveAccountID(ccy)
	if returnDir == "OUTBOUND_RETURN" {
		avail := sub.Balance(nostroID)
		if avail < resolvedRetAmt {
			return nil, fmt.Errorf("%w: %s available Nostro %d < required outbound pacs.004 return %d",
				ErrInsufficientNostroLiquidity, ccy, avail, resolvedRetAmt)
		}
	}

	if returnedAt.IsZero() {
		returnedAt = time.Now().UTC()
	}
	sttlmDt := returnedAt.UTC().Format("2006-01-02")
	if msgID == "" {
		msgID = "PACS004-" + returnID
	}

	var instgBIC, instdBIC string
	if returnDir == "INBOUND_RETURN" {
		instgBIC = cptyBIC
		instdBIC = d.cfg.InstitutionBIC
	} else {
		instgBIC = d.cfg.InstitutionBIC
		instdBIC = cptyBIC
	}
	if chgAmt > 0 && chgBIC == "" {
		chgBIC = instgBIC
	}
	if chgAmt > 0 && chgBr == "" {
		chgBr = "SLEV"
	}

	// 3. Build or verify canonical ISO 20022 pacs.004.001.09 XML BEFORE mutating ledger balances.
	var pacs004Bytes []byte
	if parsedInbound != nil {
		tx0 := parsedInbound.Transactions[0]
		if tx0.Currency != ccy {
			return nil, fmt.Errorf("%w: Pacs004XML currency %s != wire currency %s", ErrCurrencyMismatch, tx0.Currency, ccy)
		}
		pacs004Bytes = append([]byte(nil), req.Pacs004XML...)
	} else {
		var charges []Pacs004ChargeInfo
		if chgAmt > 0 {
			charges = []Pacs004ChargeInfo{{
				AmountMinor: chgAmt,
				Currency:    ccy,
				Agent:       PacsAgent{BICFI: chgBIC},
			}}
		}
		var err error
		pacs004Bytes, err = EncodeISO20022Pacs004(Pacs004PaymentReturn{
			MessageID:               msgID,
			CreationDateTime:        returnedAt,
			NumberOfTransactions:    1,
			Currency:                ccy,
			InterbankSettlementDate: sttlmDt,
			SettlementMethod:        sttlmMtd,
			ClearingSystem:          InstantClearingNetwork(clrSys),
			OriginalGroupInfo: &Pacs004OriginalGroupInfo{
				OriginalMessageID:        origMsgID,
				OriginalMessageName:      origMsgNm,
				OriginalCreationDateTime: origCreDt,
			},
			Transactions: []Pacs004ReturnTx{{
				ReturnID:                  returnID,
				OriginalMessageID:         origMsgID,
				OriginalMessageName:       origMsgNm,
				OriginalCreationDateTime:  origCreDt,
				OriginalInstructionID:     origInstrID,
				OriginalEndToEndID:        origE2E,
				OriginalTxID:              origTxID,
				OriginalUETR:              uetr,
				Currency:                  ccy,
				OriginalInterbankAmtMinor: origPrincipal,
				OriginalSettlementDate:    origSttlmDt,
				ReturnedInterbankAmtMinor: resolvedRetAmt,
				ChargeBearer:              chgBr,
				ChargesInfo:               charges,
				ReturnReasonCode:          rsnCd,
				AdditionalInfo:            addtlInf,
				InstructingAgent:          PacsAgent{BICFI: instgBIC},
				InstructedAgent:           PacsAgent{BICFI: instdBIC},
			}},
		})
		if err != nil {
			return nil, err
		}
		// Self-verify emitted XML round-trips cleanly through ParseISO20022Pacs004!
		if _, err := ParseISO20022Pacs004(pacs004Bytes); err != nil {
			return nil, err
		}
	}

	// 4. Post atomic int64 double-entry reversal + return-charge compensation postings.
	ledgerTxID := "pacs004-return-" + returnID
	var postings []Posting
	var desc string

	switch {
	case linkedRecall != nil:
		// Settling an open camt.056 recall via pacs.004 (FOCR):
		// Clear pending recall suspense (`Credit rec.OriginalAmountMinor`), restore returned cash to Nostro,
		// book return charge to `fx:<ccy>:expense:recall_return_fee`, and unwind any unreturned remainder.
		rec := linkedRecall.record
		suspenseID := FXRecallClaimPendingAccountID(ccy)
		feeAcctID := FXRecallReturnFeeAccountID(ccy)
		unreturned := rec.OriginalAmountMinor - principalConsumed
		desc = fmt.Sprintf("Settle pacs.004 %s recall return %s (%s)", ccy, returnID, rsnCd)
		postings = append(postings, Posting{
			AccountID:   nostroID,
			Type:        EntryDebit,
			AmountCents: resolvedRetAmt,
			AmountMinor: resolvedRetAmt,
			Currency:    ccy,
			Memo:        "pacs.004 returned interbank settlement " + returnID,
		})
		if chgAmt > 0 {
			postings = append(postings, Posting{
				AccountID:   feeAcctID,
				Type:        EntryDebit,
				AmountCents: chgAmt,
				AmountMinor: chgAmt,
				Currency:    ccy,
				Memo:        "pacs.004 correspondent return charge " + returnID,
			})
		}
		if unreturned > 0 {
			postings = append(postings, Posting{
				AccountID:   linkedRecall.offsetAccountID,
				Type:        EntryDebit,
				AmountCents: unreturned,
				AmountMinor: unreturned,
				Currency:    ccy,
				Memo:        "unwind unreturned camt.056 recall remainder " + returnID,
			})
		}
		postings = append(postings, Posting{
			AccountID:   suspenseID,
			Type:        EntryCredit,
			AmountCents: rec.OriginalAmountMinor,
			AmountMinor: rec.OriginalAmountMinor,
			Currency:    ccy,
			Memo:        "clear camt.056 recall suspense via pacs.004 " + returnID,
		})

	case returnDir == "INBOUND_RETURN":
		// Correspondent returns our settled outbound wire directly (e.g. AC04 / AM04 / RR04):
		// Debit Nostro (returned cash) + Debit Return Fee Expense (charges), Credit Clearing/FXPosition (principalConsumed).
		feeAcctID := FXRecallReturnFeeAccountID(ccy)
		desc = fmt.Sprintf("Receive inbound pacs.004 %s return %s (%s)", ccy, returnID, rsnCd)
		postings = append(postings, Posting{
			AccountID:   nostroID,
			Type:        EntryDebit,
			AmountCents: resolvedRetAmt,
			AmountMinor: resolvedRetAmt,
			Currency:    ccy,
			Memo:        "inbound pacs.004 nostro return receipt " + returnID,
		})
		if chgAmt > 0 {
			postings = append(postings, Posting{
				AccountID:   feeAcctID,
				Type:        EntryDebit,
				AmountCents: chgAmt,
				AmountMinor: chgAmt,
				Currency:    ccy,
				Memo:        "inbound pacs.004 deducted correspondent charge " + returnID,
			})
		}
		postings = append(postings, Posting{
			AccountID:   directOffsetAcct,
			Type:        EntryCredit,
			AmountCents: principalConsumed,
			AmountMinor: principalConsumed,
			Currency:    ccy,
			Memo:        "reverse outbound wire clearing via pacs.004 " + returnID,
		})

	default:
		// OUTBOUND_RETURN: Desk returns a settled inbound correspondent wire back to sender:
		// Debit Clearing (principalConsumed), Credit Nostro (resolvedRetAmt), Credit Fee Recovery (chgAmt if > 0).
		feeRecoveryID := FXCorrespondentFeeAccountID(ccy)
		desc = fmt.Sprintf("Execute outbound pacs.004 %s return %s (%s)", ccy, returnID, rsnCd)
		postings = append(postings,
			Posting{
				AccountID:   directOffsetAcct,
				Type:        EntryDebit,
				AmountCents: principalConsumed,
				AmountMinor: principalConsumed,
				Currency:    ccy,
				Memo:        "debit inbound wire clearing for pacs.004 return " + returnID,
			},
			Posting{
				AccountID:   nostroID,
				Type:        EntryCredit,
				AmountCents: resolvedRetAmt,
				AmountMinor: resolvedRetAmt,
				Currency:    ccy,
				Memo:        "outbound pacs.004 nostro return outflow " + returnID,
			},
		)
		if chgAmt > 0 {
			postings = append(postings, Posting{
				AccountID:   feeRecoveryID,
				Type:        EntryCredit,
				AmountCents: chgAmt,
				AmountMinor: chgAmt,
				Currency:    ccy,
				Memo:        "retained pacs.004 return handling charge " + returnID,
			})
		}
	}

	committed, err := sub.CommitTransaction(Transaction{
		TxID:           ledgerTxID,
		IdempotencyKey: ledgerTxID,
		ExternalRef:    uetr,
		Description:    desc,
		Timestamp:      returnedAt,
		Metadata: map[string]string{
			"return_id":     returnID,
			"message_id":    msgID,
			"original_uetr": uetr,
			"reason_code":   rsnCd,
			"direction":     returnDir,
		},
		Postings: postings,
	})
	if err != nil {
		return nil, err
	}

	cumReturned := alreadyReturned + principalConsumed
	d.returnedPrincipalByUETR[uetr] = cumReturned
	if cumReturned >= origPrincipal {
		d.returnedWireUETRs[uetr] = returnID
	}

	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor

	// Transition linked camt.056 recall to RESOLVED_RETURNED atomically!
	if linkedRecall != nil {
		rec := linkedRecall.record
		delete(d.activeRecallByUETR, uetr)
		d.returnedWireUETRs[uetr] = rec.RecallID
		confStatus := Camt029StatusCancelled
		if principalConsumed < rec.OriginalAmountMinor {
			confStatus = Camt029StatusPartialReturn
		}
		rec.Status = RecallStatusResolvedReturned
		rec.LastConfirmationStatus = confStatus
		rec.ResolutionReasonCode = rsnCd
		rec.ResolutionAdditionalInfo = addtlInf
		rec.ReturnedAmountMinor = resolvedRetAmt
		rec.ReturnFeeMinor = chgAmt
		rec.UnreturnedAmountMinor = rec.OriginalAmountMinor - principalConsumed
		rec.ResolutionLedgerTxID = committed.TxID
		rec.TrialBalanceOK = tbOK
		rec.ResolvedAt = returnedAt
	}

	res := &CorrespondentPaymentReturnResult{
		ReturnID:                    returnID,
		MessageID:                   msgID,
		OriginalSettlementID:        settleID,
		OriginalUETR:                uetr,
		OriginalMessageID:           origMsgID,
		OriginalMessageName:         origMsgNm,
		OriginalEndToEndID:          origE2E,
		LinkedRecallID:              recallID,
		Direction:                   returnDir,
		Currency:                    ccy,
		OriginalPrincipalMinor:      origPrincipal,
		ReturnedInterbankAmtMinor:   resolvedRetAmt,
		ReturnChargeMinor:           chgAmt,
		CumulativeReturnedPrincipal: cumReturned,
		RemainingReturnableMinor:    origPrincipal - cumReturned,
		ReturnReasonCode:            rsnCd,
		SettlementDate:              sttlmDt,
		LedgerTxID:                  committed.TxID,
		Pacs004XML:                  bytes.Clone(pacs004Bytes),
		ReturnedAt:                  returnedAt,
		TrialBalanceOK:              tbOK,
		IdempotentReplay:            false,
	}

	d.pacs004ReturnsByID[returnID] = &correspondentPacs004ReturnEntry{
		fingerprint: fp,
		result:      res,
	}
	d.pacs004ReturnOrder = append(d.pacs004ReturnOrder, returnID)

	return cloneCorrespondentPacs004ReturnResult(res, false), nil
}

// GetPaymentReturnPacs004 retrieves a copy of a settled CorrespondentPaymentReturnResult by returnID.
func (d *FXTreasuryDesk) GetPaymentReturnPacs004(returnID string) (*CorrespondentPaymentReturnResult, bool) {
	id := strings.TrimSpace(returnID)
	d.mu.RLock()
	defer d.mu.RUnlock()
	e, ok := d.pacs004ReturnsByID[id]
	if !ok {
		return nil, false
	}
	return cloneCorrespondentPacs004ReturnResult(e.result, false), true
}

// ListPaymentReturnsPacs004 returns chronological copies of all settled CorrespondentPaymentReturnResults on FXTreasuryDesk.
func (d *FXTreasuryDesk) ListPaymentReturnsPacs004() []CorrespondentPaymentReturnResult {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]CorrespondentPaymentReturnResult, 0, len(d.pacs004ReturnOrder))
	for _, id := range d.pacs004ReturnOrder {
		if e := d.pacs004ReturnsByID[id]; e != nil {
			out = append(out, *cloneCorrespondentPacs004ReturnResult(e.result, false))
		}
	}
	return out
}
