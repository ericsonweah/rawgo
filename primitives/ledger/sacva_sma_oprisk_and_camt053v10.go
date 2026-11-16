package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

const (
	// ISO20022Camt053V10Namespace is the canonical ISO 20022 BankToCustomerStatementV10 XML namespace.
	ISO20022Camt053V10Namespace = "urn:iso:std:iso:20022:tech:xsd:camt.053.001.10"

	// SACVADefaultMultiplierBps is the Basel III MAR50.51 default supervisory multiplier m_CVA = 1.25 (12,500 bps).
	SACVADefaultMultiplierBps int64 = 12_500
	// SACVADefaultDiscountScalarBps is the Basel III MAR50 supervisory CVA discount scalar DS_CVA = 0.65 (6,500 bps).
	SACVADefaultDiscountScalarBps int64 = 6_500
)

var (
	// ErrInvalidSACVAInput indicates malformed risk classes, buckets, sensitivities, hedges, correlations, or multipliers in ComputeBaselSACVA.
	ErrInvalidSACVAInput = errors.New("ledger: invalid Basel III MAR50 SA-CVA capital input")
	// ErrInvalidSMAOpRiskInput indicates malformed financial components, currency, thresholds, or historical losses in ComputeBaselSMAOpRisk.
	ErrInvalidSMAOpRiskInput = errors.New("ledger: invalid Basel III OPE25 SMA operational risk input")
	// ErrInvalidCamt053V10 indicates a schema, namespace, balance conservation, currency-scale, IBAN/BICFI/UETR, or reconciliation error on camt.053.001.10.
	ErrInvalidCamt053V10 = errors.New("ledger: invalid ISO 20022 camt.053.001.10 bank-to-customer statement")
)

// ============================================================================
// 1. Basel III MAR50 Standardized Approach for CVA Risk (SA-CVA)
// ============================================================================

// SACVARiskClass enumerates the six Basel III MAR50 SA-CVA risk classes.
type SACVARiskClass string

const (
	SACVARiskClassIR        SACVARiskClass = "IR"
	SACVARiskClassFX        SACVARiskClass = "FX"
	SACVARiskClassCreditIG  SACVARiskClass = "CreditIG"
	SACVARiskClassCreditHY  SACVARiskClass = "CreditHY"
	SACVARiskClassEquity    SACVARiskClass = "Equity"
	SACVARiskClassCommodity SACVARiskClass = "Commodity"

	// Shorthand aliases for ergonomic caller construction.
	SACVARiskIR        = SACVARiskClassIR
	SACVARiskFX        = SACVARiskClassFX
	SACVARiskCreditIG  = SACVARiskClassCreditIG
	SACVARiskCreditHY  = SACVARiskClassCreditHY
	SACVARiskEquity    = SACVARiskClassEquity
	SACVARiskCommodity = SACVARiskClassCommodity

	SACVAMarginDelta = "DELTA"
	SACVAMarginVega  = "VEGA"
)

var canonicalSACVARiskClasses = [6]SACVARiskClass{
	SACVARiskClassIR,
	SACVARiskClassFX,
	SACVARiskClassCreditIG,
	SACVARiskClassCreditHY,
	SACVARiskClassEquity,
	SACVARiskClassCommodity,
}

func normalizeSACVARiskClass(raw SACVARiskClass) (SACVARiskClass, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	s = strings.ReplaceAll(s, "-", "_")
	switch s {
	case "IR", "GIRR", "INTEREST_RATE":
		return SACVARiskClassIR, nil
	case "FX", "FOREIGN_EXCHANGE":
		return SACVARiskClassFX, nil
	case "CREDITIG", "CREDIT_IG", "CSR_IG", "CPTY_CREDIT_IG":
		return SACVARiskClassCreditIG, nil
	case "CREDITHY", "CREDIT_HY", "CREDIT_SG", "CSR_HY", "CPTY_CREDIT_HY":
		return SACVARiskClassCreditHY, nil
	case "EQUITY", "EQ":
		return SACVARiskClassEquity, nil
	case "COMMODITY", "COMM", "CMDTY":
		return SACVARiskClassCommodity, nil
	default:
		return "", fmt.Errorf("%w: unsupported SA-CVA risk class %q", ErrInvalidSACVAInput, raw)
	}
}

func normalizeSACVAMarginType(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" || s == SACVAMarginDelta {
		return SACVAMarginDelta, nil
	}
	if s == SACVAMarginVega {
		return SACVAMarginVega, nil
	}
	return "", fmt.Errorf("%w: unsupported margin_type %q (expected DELTA or VEGA)", ErrInvalidSACVAInput, raw)
}

// SACVASensitivity represents a signed CVA delta or vega sensitivity (in reporting-currency minor units)
// to a specific risk factor within a MAR50 risk class and bucket.
type SACVASensitivity struct {
	SensitivityID    string         `json:"sensitivity_id,omitempty"`
	CounterpartyID   string         `json:"counterparty_id,omitempty"`
	RiskClass        SACVARiskClass `json:"risk_class,omitempty"`
	BucketID         string         `json:"bucket_id,omitempty"`
	RiskFactor       string         `json:"risk_factor"`           // e.g. "USD_5Y", "EUR", "CPTY_ALPHA_5Y", "SPX", "BRENT"
	Tenor            string         `json:"tenor,omitempty"`       // optional vertex qualifier ("1Y", "2Y", "5Y", "10Y", "30Y")
	MarginType       string         `json:"margin_type,omitempty"` // "DELTA" (default) or "VEGA"
	SensitivityMinor int64          `json:"sensitivity_minor"`     // signed CVA sensitivity s_k^CVA in minor units
	RiskWeightBps    int64          `json:"risk_weight_bps,omitempty"`
}

// SACVAHedgeInstrument represents an eligible single-name or index CVA hedge sensitivity under Basel III MAR50.48-50.
// SensitivityMinor is the market-value sensitivity of the hedge instrument to the risk factor (so positive SensitivityMinor
// offsets positive CVA sensitivity via WS_net = WS_CVA - r_hc * S_hedge, with misalignment variance (1 - r_hc^2) * S_hedge^2).
type SACVAHedgeInstrument struct {
	HedgeID          string         `json:"hedge_id"`
	HedgeType        string         `json:"hedge_type,omitempty"` // "SINGLE_NAME" (default) or "INDEX"
	ProxyRelation    string         `json:"proxy_relation,omitempty"` // "DIRECT" (r_hc=1.0), "AFFILIATE" (0.80), "SECTOR_REGION" (0.50)
	CounterpartyID   string         `json:"counterparty_id,omitempty"`
	RiskClass        SACVARiskClass `json:"risk_class,omitempty"`
	BucketID         string         `json:"bucket_id,omitempty"`
	RiskFactor       string         `json:"risk_factor,omitempty"`
	Tenor            string         `json:"tenor,omitempty"`
	MarginType       string         `json:"margin_type,omitempty"`     // "DELTA" (default) or "VEGA"
	SensitivityMinor int64          `json:"sensitivity_minor"`         // hedge value sensitivity in minor units
	RiskWeightBps    int64          `json:"risk_weight_bps,omitempty"` // optional override; defaults to MAR50 supervisory RW
	CorrelationBps   int64          `json:"correlation_bps,omitempty"` // supervisory r_hc in bps in (0, 10000]
}

// SACVACounterpartyBucket groups CVA sensitivities and eligible hedges within a MAR50 bucket.
type SACVACounterpartyBucket struct {
	BucketID                  string                 `json:"bucket_id"`
	RiskClass                 SACVARiskClass         `json:"risk_class"`
	Sector                    string                 `json:"sector,omitempty"`
	IntraBucketCorrelationBps int64                  `json:"intra_bucket_correlation_bps,omitempty"` // optional rho_kl override in [-10000, 10000]
	Sensitivities             []SACVASensitivity     `json:"sensitivities,omitempty"`
	Hedges                    []SACVAHedgeInstrument `json:"hedges,omitempty"`
}

// SACVAInput configures a Basel III MAR50 SA-CVA capital calculation.
// Callers may supply grouped Buckets, flat Sensitivities + Hedges, or both.
type SACVAInput struct {
	PortfolioID       string                    `json:"portfolio_id,omitempty"`
	ReportingCurrency string                    `json:"reporting_currency"`
	Buckets           []SACVACounterpartyBucket `json:"buckets,omitempty"`
	Sensitivities     []SACVASensitivity        `json:"sensitivities,omitempty"`
	Hedges            []SACVAHedgeInstrument    `json:"hedges,omitempty"`
	MultiplierMCVABps int64                     `json:"multiplier_mcva_bps,omitempty"` // default 12500 (1.25x); must be >= 10000 when set
	DiscountScalarBps int64                     `json:"discount_scalar_bps,omitempty"` // default 6500 (0.65); must be in (0, 10000] when set
	RoundingMode      RoundingMode              `json:"rounding_mode,omitempty"`
}

// SACVABucketSummary reports within-bucket weighted CVA/hedge totals, misalignment, and K_b for one bucket & margin type.
type SACVABucketSummary struct {
	RiskClass                SACVARiskClass `json:"risk_class"`
	MarginType               string         `json:"margin_type"`
	BucketID                 string         `json:"bucket_id"`
	RiskFactorCount          int            `json:"risk_factor_count"`
	WeightedCVASumMinor      int64          `json:"weighted_cva_sum_minor"`
	WeightedHedgeOffsetMinor int64          `json:"weighted_hedge_offset_minor"`
	NetBucketSumSMinor       int64          `json:"net_bucket_sum_s_minor"`
	HedgeMisalignmentMinorSq string         `json:"hedge_misalignment_minor_sq"`
	BucketCapitalKbMinor     int64          `json:"bucket_capital_kb_minor"`
}

// SACVARiskClassSummary reports Delta, Vega, and combined SA-CVA capital for one MAR50 risk class.
type SACVARiskClassSummary struct {
	RiskClass             SACVARiskClass `json:"risk_class"`
	DeltaRawKMinor        int64          `json:"delta_raw_k_minor"`
	VegaRawKMinor         int64          `json:"vega_raw_k_minor"`
	DiscountedChargeMinor int64          `json:"discounted_charge_minor"`
}

// SACVAReport contains the deterministic Basel III MAR50 SA-CVA regulatory capital result and RWA.
type SACVAReport struct {
	PortfolioID            string                                  `json:"portfolio_id"`
	ReportingCurrency      string                                  `json:"reporting_currency"`
	MultiplierMCVABps      int64                                   `json:"multiplier_mcva_bps"`
	DiscountScalarBps      int64                                   `json:"discount_scalar_bps"`
	UnscaledRawKMinor      int64                                   `json:"unscaled_raw_k_minor"`
	MultipliedKMinor       int64                                   `json:"multiplied_k_minor"`
	DeltaSACVACapitalMinor int64                                   `json:"delta_sacva_capital_minor"`
	VegaSACVACapitalMinor  int64                                   `json:"vega_sacva_capital_minor"`
	TotalSACVACapitalMinor int64                                   `json:"total_sacva_capital_minor"`
	SACVARWAMinor          int64                                   `json:"sacva_rwa_minor"`
	ByRiskClass            map[SACVARiskClass]SACVARiskClassSummary `json:"by_risk_class"`
	BucketSummaries        []SACVABucketSummary                    `json:"bucket_summaries"`
	AuditHashHex           string                                  `json:"audit_hash_hex"`
}

var (
	sacvaScale30 = new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil)
	sacvaScale60 = new(big.Int).Exp(big.NewInt(10), big.NewInt(60), nil)
)

// roundSqrtBigIntNearest computes floor(sqrt(rad) + 0.5) deterministically using exact integer arithmetic:
// since (s + 0.5)^2 = s^2 + s + 0.25, sqrt(rad) >= s + 0.5 never holds with equality for integer rad,
// and sqrt(rad) > s + 0.5 iff rad - s^2 > s.
func roundSqrtBigIntNearest(rad *big.Int) *big.Int {
	if rad == nil || rad.Sign() <= 0 {
		return big.NewInt(0)
	}
	s := new(big.Int).Sqrt(rad)
	rem := new(big.Int).Mul(s, s)
	rem.Sub(rad, rem)
	if rem.Cmp(s) > 0 {
		s.Add(s, big.NewInt(1))
	}
	return s
}

func sqrtNonNegativeRatScaled30(r *big.Rat) *big.Int {
	if r == nil || r.Sign() <= 0 {
		return big.NewInt(0)
	}
	numScaled := new(big.Int).Mul(r.Num(), sacvaScale60)
	rad := RoundBigQuoRem(numScaled, r.Denom(), RoundHalfEven)
	return roundSqrtBigIntNearest(rad)
}

func isMAR50MajorIRCurrency(ccy string) bool {
	switch strings.ToUpper(strings.TrimSpace(ccy)) {
	case "USD", "EUR", "GBP", "AUD", "CAD", "SEK", "JPY":
		return true
	default:
		return false
	}
}

// resolveSACVASupervisoryRiskWeightBps returns the Basel III MAR50.54-76 supervisory risk weight in basis points
// (where 10,000 bps == 100% == 1.00).
func resolveSACVASupervisoryRiskWeightBps(rc SACVARiskClass, marginType, bucketID, sector, tenor string, isIndex bool) int64 {
	if marginType == SACVAMarginVega {
		if rc == SACVARiskClassEquity {
			b := strings.ToUpper(strings.TrimSpace(bucketID))
			if strings.Contains(b, "SMALL") {
				return 10_000 // MAR50.71 small-cap vega RW = 100%
			}
			return 7_800 // MAR50.71 large-cap / index vega RW = 78%
		}
		return 10_000 // MAR50.56 / 59 / 65 / 76 vega RW = 100%
	}

	b := strings.ToUpper(strings.TrimSpace(bucketID))
	sec := strings.ToUpper(strings.TrimSpace(sector))
	if sec == "" {
		sec = b
	}
	ten := strings.ToUpper(strings.TrimSpace(tenor))

	switch rc {
	case SACVARiskClassIR:
		if isMAR50MajorIRCurrency(b) {
			switch ten {
			case "1Y":
				return 111 // 1.11% (MAR50.55)
			case "2Y":
				return 93 // 0.93%
			case "5Y", "10Y", "30Y":
				return 78 // 0.78%
			default:
				return 100 // 1.00% blended major-currency IR CVA delta RW
			}
		}
		return 158 // 1.58% non-major currency (MAR50.55)

	case SACVARiskClassFX:
		return 1_100 // 11.0% (MAR50.58)

	case SACVARiskClassCreditIG:
		if isIndex || strings.Contains(sec, "INDEX") {
			return 150 // 1.5% IG index (MAR50.62)
		}
		switch {
		case strings.Contains(sec, "SOV"):
			return 50 // 0.5%
		case strings.Contains(sec, "LOCAL") || strings.Contains(sec, "MUNI") || strings.Contains(sec, "PSE"):
			return 100 // 1.0%
		case strings.Contains(sec, "FIN") || strings.Contains(sec, "BANK"):
			return 500 // 5.0%
		case strings.Contains(sec, "TECH") || strings.Contains(sec, "TELECOM"):
			return 200 // 2.0%
		case strings.Contains(sec, "HEALTH") || strings.Contains(sec, "UTIL") || strings.Contains(sec, "COVERED"):
			return 150 // 1.5%
		default:
			return 300 // 3.0% corporate/industrials/consumer IG
		}

	case SACVARiskClassCreditHY:
		if isIndex || strings.Contains(sec, "INDEX") {
			return 500 // 5.0% HY index
		}
		switch {
		case strings.Contains(sec, "SOV"):
			return 300 // 3.0% HY sovereign (MAR50.62)
		case strings.Contains(sec, "LOCAL") || strings.Contains(sec, "MUNI"):
			return 400 // 4.0%
		case strings.Contains(sec, "FIN") || strings.Contains(sec, "BANK"):
			return 1_200 // 12.0%
		case strings.Contains(sec, "CONS"):
			return 850 // 8.5%
		case strings.Contains(sec, "TECH") || strings.Contains(sec, "TELECOM"):
			return 550 // 5.5%
		case strings.Contains(sec, "HEALTH") || strings.Contains(sec, "UTIL"):
			return 500 // 5.0%
		default:
			return 700 // 7.0% HY corporate/industrials
		}

	case SACVARiskClassEquity:
		if isIndex || strings.Contains(sec, "INDEX") {
			if strings.Contains(sec, "EM") {
				return 2_500 // 25%
			}
			return 1_500 // 15%
		}
		if strings.Contains(sec, "SMALL") {
			if strings.Contains(sec, "EM") {
				return 7_000 // 70%
			}
			return 5_000 // 50%
		}
		if strings.Contains(sec, "EM") {
			return 5_500 // 55%
		}
		return 3_500 // 35% large-cap advanced economy

	case SACVARiskClassCommodity:
		switch {
		case strings.Contains(sec, "ELEC") || strings.Contains(sec, "POWER"):
			return 4_000 // 40%
		case strings.Contains(sec, "OIL") || strings.Contains(sec, "PETROL"):
			return 2_500 // 25%
		case strings.Contains(sec, "PRECIOUS") || strings.Contains(sec, "GOLD"):
			return 2_000 // 20%
		default:
			return 3_000 // 30% gas/metals/agriculture/default
		}
	}
	return 300
}

// resolveSACVAIntraBucketCorrBps returns MAR50 supervisory within-bucket correlation rho_kl in basis points (k != l).
func resolveSACVAIntraBucketCorrBps(rc SACVARiskClass, marginType string, overrideBps int64, cptyA, cptyB, tenorA, tenorB string) int64 {
	if overrideBps != 0 {
		return overrideBps
	}
	if marginType == SACVAMarginVega {
		switch rc {
		case SACVARiskClassEquity:
			return 2_500
		case SACVARiskClassCommodity:
			return 5_500
		default:
			return 7_000
		}
	}
	switch rc {
	case SACVARiskClassIR:
		// MAR50.55 major-tenor correlation matrix approximation across 1Y/2Y/5Y/10Y/30Y
		tOrder := map[string]int{"1Y": 0, "2Y": 1, "5Y": 2, "10Y": 3, "30Y": 4}
		ia, oka := tOrder[strings.ToUpper(strings.TrimSpace(tenorA))]
		ib, okb := tOrder[strings.ToUpper(strings.TrimSpace(tenorB))]
		if oka && okb {
			diff := ia - ib
			if diff < 0 {
				diff = -diff
			}
			switch diff {
			case 0:
				return 10_000
			case 1:
				return 9_100
			case 2:
				return 7_600
			case 3:
				return 6_400
			default:
				return 5_000
			}
		}
		return 7_500
	case SACVARiskClassFX:
		return 6_000
	case SACVARiskClassCreditIG, SACVARiskClassCreditHY:
		sameCpty := cptyA != "" && strings.EqualFold(cptyA, cptyB)
		base := int64(5_000) // 0.50 cross-obligor within sector (MAR50.63)
		if sameCpty {
			base = 10_000 // 1.00 same obligor
		}
		if tenorA != "" && tenorB != "" && !strings.EqualFold(tenorA, tenorB) {
			base = (base * 9_000) / 10_000 // 0.90 tenor basis factor (MAR50.63)
		}
		return base
	case SACVARiskClassEquity:
		return 2_000 // 0.20
	case SACVARiskClassCommodity:
		return 5_500 // 0.55
	default:
		return 5_000
	}
}

// resolveSACVACrossBucketGammaBps returns MAR50 supervisory cross-bucket correlation gamma_bc (b != c) in basis points.
func resolveSACVACrossBucketGammaBps(rc SACVARiskClass, bucketB, bucketC string) int64 {
	bOther := strings.Contains(strings.ToUpper(bucketB), "OTHER") || strings.Contains(strings.ToUpper(bucketC), "OTHER")
	switch rc {
	case SACVARiskClassIR:
		return 5_000 // 0.50 across currencies (MAR50.54)
	case SACVARiskClassFX:
		return 6_000 // 0.60 across currency pairs (MAR50.58)
	case SACVARiskClassCreditIG, SACVARiskClassCreditHY:
		if bOther {
			return 2_000 // 0.20 with Other sector
		}
		return 5_000 // 0.50 across credit sectors (MAR50.64)
	case SACVARiskClassEquity:
		if strings.Contains(strings.ToUpper(bucketB), "INDEX") && strings.Contains(strings.ToUpper(bucketC), "INDEX") {
			return 7_500
		}
		return 1_500 // 0.15 across equity buckets (MAR50.72)
	case SACVARiskClassCommodity:
		return 2_000 // 0.20 across commodity buckets (MAR50.76)
	default:
		return 5_000
	}
}

func resolveSACVAHedgeCorrBps(h SACVAHedgeInstrument) (string, int64, error) {
	hType := strings.ToUpper(strings.TrimSpace(h.HedgeType))
	if hType == "" {
		hType = CVAHedgeSingleName
	}
	if hType != CVAHedgeSingleName && hType != CVAHedgeIndex {
		return "", 0, fmt.Errorf("%w: hedge %q unsupported hedge_type %q (expected SINGLE_NAME or INDEX)",
			ErrInvalidSACVAInput, h.HedgeID, h.HedgeType)
	}
	if h.CorrelationBps < 0 || h.CorrelationBps > 10_000 {
		return "", 0, fmt.Errorf("%w: hedge %q correlation_bps (%d) must be in (0, 10000]",
			ErrInvalidSACVAInput, h.HedgeID, h.CorrelationBps)
	}
	if h.CorrelationBps > 0 {
		return hType, h.CorrelationBps, nil
	}
	if hType == CVAHedgeIndex {
		return hType, 8_000, nil // MAR50.63 / MAR50.50 supervisory 0.80 index hedge correlation
	}
	switch strings.ToUpper(strings.TrimSpace(h.ProxyRelation)) {
	case "", "DIRECT", "EXACT", "LEGAL_ENTITY":
		return hType, 10_000, nil // 1.00 exact legal entity / direct risk factor match
	case "AFFILIATE", "RELATED":
		return hType, 8_000, nil // 0.80 legally related affiliate (MAR50.63)
	case "SECTOR_REGION", "PROXY":
		return hType, 5_000, nil // 0.50 same sector & region proxy (MAR50.63)
	default:
		return "", 0, fmt.Errorf("%w: hedge %q unsupported proxy_relation %q", ErrInvalidSACVAInput, h.HedgeID, h.ProxyRelation)
	}
}

// ComputeBaselSACVA evaluates Basel III MAR50 Standardized Approach for CVA Risk (SA-CVA):
//   - Risk-weights delta and vega CVA sensitivities across IR, FX, CreditIG, CreditHY, Equity, and Commodity.
//   - Recognizes single-name and index CVA hedges via supervisory correlation r_hc and misalignment variance
//     (1 - r_hc^2) * (S_k^hedge)^2.
//   - Aggregates within each bucket into K_b^2 and across buckets via K = sqrt(sum_b K_b^2 + sum_{b!=c} gamma_bc S_b S_c)
//     (with MAR50.51 positive-definite S_b clamping fallback if needed).
//   - Applies configurable m_CVA (default 1.25 = 12,500 bps) and discount scalar DS_CVA (default 0.65 = 6,500 bps),
//     producing deterministic int64 TotalSACVACapitalMinor and SACVARWAMinor (12.5x) via exact math/big arithmetic.
func ComputeBaselSACVA(in SACVAInput) (*SACVAReport, error) {
	repCur := strings.ToUpper(strings.TrimSpace(in.ReportingCurrency))
	if _, err := CurrencyMinorDigits(repCur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %w", ErrInvalidSACVAInput, err)
	}
	mode := normalizeRoundingMode(in.RoundingMode)

	mCVABps := in.MultiplierMCVABps
	if mCVABps == 0 {
		mCVABps = SACVADefaultMultiplierBps
	}
	if mCVABps < 10_000 || mCVABps > 50_000 {
		return nil, fmt.Errorf("%w: multiplier_mcva_bps (%d) must be in [10000, 50000]", ErrInvalidSACVAInput, mCVABps)
	}

	dsBps := in.DiscountScalarBps
	if dsBps == 0 {
		dsBps = SACVADefaultDiscountScalarBps
	}
	if dsBps <= 0 || dsBps > 10_000 {
		return nil, fmt.Errorf("%w: discount_scalar_bps (%d) must be in (0, 10000]", ErrInvalidSACVAInput, dsBps)
	}

	type factorState struct {
		key          string
		cptyID       string
		tenor        string
		isBucketIdx  bool
		wsCVARat     *big.Rat
		hedgeOffRat  *big.Rat // sum(r_hc * S_hedge)
		misalignRat  *big.Rat // sum((1 - r_hc^2) * S_hedge^2)
	}

	type bucketKey struct {
		rc         SACVARiskClass
		marginType string
		bucketID   string
	}

	type bucketState struct {
		key           bucketKey
		sector        string
		intraCorrBps  int64
		factorOrder   []string
		factors       map[string]*factorState
	}

	bucketMap := make(map[bucketKey]*bucketState)
	getOrCreateBucket := func(rc SACVARiskClass, marginType, bucketID, sector string, intraBps int64) (*bucketState, error) {
		bID := strings.ToUpper(strings.TrimSpace(bucketID))
		if bID == "" {
			bID = "DEFAULT"
		}
		if intraBps < -10_000 || intraBps > 10_000 {
			return nil, fmt.Errorf("%w: bucket %q intra_bucket_correlation_bps (%d) outside [-10000, 10000]",
				ErrInvalidSACVAInput, bID, intraBps)
		}
		bk := bucketKey{rc: rc, marginType: marginType, bucketID: bID}
		bs, ok := bucketMap[bk]
		if !ok {
			bs = &bucketState{
				key:          bk,
				sector:       sector,
				intraCorrBps: intraBps,
				factors:      make(map[string]*factorState),
			}
			bucketMap[bk] = bs
		} else {
			if bs.sector == "" && sector != "" {
				bs.sector = sector
			}
			if bs.intraCorrBps == 0 && intraBps != 0 {
				bs.intraCorrBps = intraBps
			}
		}
		return bs, nil
	}

	getOrCreateFactor := func(bs *bucketState, rfKey, cptyID, tenor string, isBucketIdx bool) *factorState {
		fs, ok := bs.factors[rfKey]
		if !ok {
			fs = &factorState{
				key:         rfKey,
				cptyID:      cptyID,
				tenor:       tenor,
				isBucketIdx: isBucketIdx,
				wsCVARat:    new(big.Rat),
				hedgeOffRat: new(big.Rat),
				misalignRat: new(big.Rat),
			}
			bs.factors[rfKey] = fs
			bs.factorOrder = append(bs.factorOrder, rfKey)
		}
		return fs
	}

	totalSensCount := 0
	addSensitivity := func(s SACVASensitivity, defaultRC SACVARiskClass, defaultBucket, sector string, intraBps int64) error {
		rawRC := s.RiskClass
		if rawRC == "" {
			rawRC = defaultRC
		}
		rc, err := normalizeSACVARiskClass(rawRC)
		if err != nil {
			return err
		}
		mt, err := normalizeSACVAMarginType(s.MarginType)
		if err != nil {
			return err
		}
		bID := strings.TrimSpace(s.BucketID)
		if bID == "" {
			bID = defaultBucket
		}
		if bID == "" {
			return fmt.Errorf("%w: sensitivity %q requires bucket_id", ErrInvalidSACVAInput, s.SensitivityID)
		}
		rf := strings.TrimSpace(s.RiskFactor)
		cpty := strings.TrimSpace(s.CounterpartyID)
		ten := strings.TrimSpace(s.Tenor)
		if rf == "" {
			if cpty != "" {
				rf = cpty
				if ten != "" {
					rf += "|" + strings.ToUpper(ten)
				}
			} else if ten != "" {
				rf = strings.ToUpper(bID) + "|" + strings.ToUpper(ten)
			} else {
				return fmt.Errorf("%w: sensitivity %q requires risk_factor, counterparty_id, or tenor", ErrInvalidSACVAInput, s.SensitivityID)
			}
		}
		if s.RiskWeightBps < 0 {
			return fmt.Errorf("%w: sensitivity %q risk_weight_bps (%d) must be >= 0", ErrInvalidSACVAInput, s.SensitivityID, s.RiskWeightBps)
		}
		rwBps := s.RiskWeightBps
		if rwBps == 0 {
			rwBps = resolveSACVASupervisoryRiskWeightBps(rc, mt, bID, sector, ten, false)
		}

		bs, err := getOrCreateBucket(rc, mt, bID, sector, intraBps)
		if err != nil {
			return err
		}
		fs := getOrCreateFactor(bs, rf, cpty, ten, false)
		ws := new(big.Rat).SetFrac(
			new(big.Int).Mul(big.NewInt(rwBps), big.NewInt(s.SensitivityMinor)),
			big.NewInt(10_000),
		)
		fs.wsCVARat.Add(fs.wsCVARat, ws)
		totalSensCount++
		return nil
	}

	seenHedgeIDs := make(map[string]struct{})
	addHedge := func(h SACVAHedgeInstrument, defaultRC SACVARiskClass, defaultBucket, sector string, intraBps int64) error {
		hID := strings.TrimSpace(h.HedgeID)
		if hID == "" {
			return fmt.Errorf("%w: hedge_id is required on SACVAHedgeInstrument", ErrInvalidSACVAInput)
		}
		if _, dup := seenHedgeIDs[hID]; dup {
			return fmt.Errorf("%w: duplicate hedge_id %q", ErrInvalidSACVAInput, hID)
		}
		seenHedgeIDs[hID] = struct{}{}

		rawRC := h.RiskClass
		if rawRC == "" {
			rawRC = defaultRC
		}
		rc, err := normalizeSACVARiskClass(rawRC)
		if err != nil {
			return err
		}
		mt, err := normalizeSACVAMarginType(h.MarginType)
		if err != nil {
			return err
		}
		bID := strings.TrimSpace(h.BucketID)
		if bID == "" {
			bID = defaultBucket
		}
		if bID == "" {
			return fmt.Errorf("%w: hedge %q requires bucket_id", ErrInvalidSACVAInput, hID)
		}
		hType, corrBps, err := resolveSACVAHedgeCorrBps(h)
		if err != nil {
			return err
		}
		if h.RiskWeightBps < 0 {
			return fmt.Errorf("%w: hedge %q risk_weight_bps (%d) must be >= 0", ErrInvalidSACVAInput, hID, h.RiskWeightBps)
		}
		rwBps := h.RiskWeightBps
		if rwBps == 0 {
			rwBps = resolveSACVASupervisoryRiskWeightBps(rc, mt, bID, sector, h.Tenor, hType == CVAHedgeIndex)
		}

		bs, err := getOrCreateBucket(rc, mt, bID, sector, intraBps)
		if err != nil {
			return err
		}

		rf := strings.TrimSpace(h.RiskFactor)
		cpty := strings.TrimSpace(h.CounterpartyID)
		ten := strings.TrimSpace(h.Tenor)
		isBucketWideIdx := false
		if rf == "" {
			if cpty != "" {
				rf = cpty
				if ten != "" {
					rf += "|" + strings.ToUpper(ten)
				}
			} else if hType == CVAHedgeIndex {
				rf = "__INDEX_HEDGE__:" + hID
				isBucketWideIdx = true
			} else if ten != "" {
				rf = strings.ToUpper(bID) + "|" + strings.ToUpper(ten)
			} else {
				return fmt.Errorf("%w: single-name hedge %q requires risk_factor, counterparty_id, or tenor", ErrInvalidSACVAInput, hID)
			}
		}

		fs := getOrCreateFactor(bs, rf, cpty, ten, isBucketWideIdx)
		sHedgeRat := new(big.Rat).SetFrac(
			new(big.Int).Mul(big.NewInt(rwBps), big.NewInt(h.SensitivityMinor)),
			big.NewInt(10_000),
		)
		rRat := new(big.Rat).SetFrac(big.NewInt(corrBps), big.NewInt(10_000))
		fs.hedgeOffRat.Add(fs.hedgeOffRat, new(big.Rat).Mul(rRat, sHedgeRat))

		if corrBps < 10_000 {
			oneMinusRSq := new(big.Rat).SetFrac(big.NewInt(100_000_000-corrBps*corrBps), big.NewInt(100_000_000))
			sSq := new(big.Rat).Mul(sHedgeRat, sHedgeRat)
			fs.misalignRat.Add(fs.misalignRat, new(big.Rat).Mul(oneMinusRSq, sSq))
		}
		return nil
	}

	for _, b := range in.Buckets {
		if strings.TrimSpace(b.BucketID) == "" {
			return nil, fmt.Errorf("%w: bucket_id is required on SACVACounterpartyBucket", ErrInvalidSACVAInput)
		}
		rc, err := normalizeSACVARiskClass(b.RiskClass)
		if err != nil {
			return nil, err
		}
		for _, s := range b.Sensitivities {
			if err := addSensitivity(s, rc, b.BucketID, b.Sector, b.IntraBucketCorrelationBps); err != nil {
				return nil, err
			}
		}
		for _, h := range b.Hedges {
			if err := addHedge(h, rc, b.BucketID, b.Sector, b.IntraBucketCorrelationBps); err != nil {
				return nil, err
			}
		}
	}
	for _, s := range in.Sensitivities {
		if err := addSensitivity(s, "", "", "", 0); err != nil {
			return nil, err
		}
	}
	for _, h := range in.Hedges {
		if err := addHedge(h, "", "", "", 0); err != nil {
			return nil, err
		}
	}
	if totalSensCount == 0 && len(seenHedgeIDs) == 0 {
		return nil, fmt.Errorf("%w: at least one CVA sensitivity or hedge is required", ErrInvalidSACVAInput)
	}

	byRiskClass := make(map[SACVARiskClass]SACVARiskClassSummary, len(canonicalSACVARiskClasses))
	var bucketSummaries []SACVABucketSummary

	totalDeltaRaw30 := big.NewInt(0)
	totalVegaRaw30 := big.NewInt(0)

	marginTypes := [2]string{SACVAMarginDelta, SACVAMarginVega}
	for _, rc := range canonicalSACVARiskClasses {
		rcDelta30 := big.NewInt(0)
		rcVega30 := big.NewInt(0)

		for _, mt := range marginTypes {
			// Gather all buckets for (rc, mt) in deterministic sorted order.
			var bKeys []string
			for bk := range bucketMap {
				if bk.rc == rc && bk.marginType == mt {
					bKeys = append(bKeys, bk.bucketID)
				}
			}
			if len(bKeys) == 0 {
				continue
			}
			sort.Strings(bKeys)

			type evalBucket struct {
				id    string
				kbSq  *big.Rat
				kb30  *big.Int
				sbRat *big.Rat
			}
			evals := make([]evalBucket, 0, len(bKeys))

			for _, bID := range bKeys {
				bs := bucketMap[bucketKey{rc: rc, marginType: mt, bucketID: bID}]
				sort.Strings(bs.factorOrder)

				kCount := len(bs.factorOrder)
				wSlice := make([]*big.Rat, kCount)
				fMeta := make([]*factorState, kCount)
				sumCVA := new(big.Rat)
				sumHedgeOff := new(big.Rat)
				sumNetS := new(big.Rat)
				sumMisalign := new(big.Rat)

				for idx, fKey := range bs.factorOrder {
					fs := bs.factors[fKey]
					fMeta[idx] = fs
					wk := new(big.Rat).Sub(fs.wsCVARat, fs.hedgeOffRat)
					wSlice[idx] = wk
					sumCVA.Add(sumCVA, fs.wsCVARat)
					sumHedgeOff.Add(sumHedgeOff, fs.hedgeOffRat)
					sumNetS.Add(sumNetS, wk)
					sumMisalign.Add(sumMisalign, fs.misalignRat)
				}

				kbSq := new(big.Rat).Set(sumMisalign)
				for i := 0; i < kCount; i++ {
					kbSq.Add(kbSq, new(big.Rat).Mul(wSlice[i], wSlice[i]))
					for j := i + 1; j < kCount; j++ {
						var rhoBps int64
						if fMeta[i].isBucketIdx != fMeta[j].isBucketIdx {
							// Bucket-wide index hedge factor already scaled by r_hc; unit systematic link reproduces
							// (sum X - r_hc S_idx)^2 + (1 - r_hc^2) S_idx^2 cleanly.
							rhoBps = 10_000
						} else {
							rhoBps = resolveSACVAIntraBucketCorrBps(
								rc, mt, bs.intraCorrBps,
								fMeta[i].cptyID, fMeta[j].cptyID,
								fMeta[i].tenor, fMeta[j].tenor,
							)
						}
						if rhoBps != 0 {
							twoRho := new(big.Rat).SetFrac(big.NewInt(2*rhoBps), big.NewInt(10_000))
							cross := new(big.Rat).Mul(wSlice[i], wSlice[j])
							cross.Mul(cross, twoRho)
							kbSq.Add(kbSq, cross)
						}
					}
				}
				if kbSq.Sign() < 0 {
					kbSq.SetInt64(0)
				}
				kb30 := sqrtNonNegativeRatScaled30(kbSq)
				kbMinor := RoundBigQuoRem(kb30, sacvaScale30, mode).Int64()
				cvaMinor, _ := RoundRatToInt64(sumCVA, mode)
				hedgeMinor, _ := RoundRatToInt64(sumHedgeOff, mode)
				netSMinor, _ := RoundRatToInt64(sumNetS, mode)

				bucketSummaries = append(bucketSummaries, SACVABucketSummary{
					RiskClass:                rc,
					MarginType:               mt,
					BucketID:                 bID,
					RiskFactorCount:          kCount,
					WeightedCVASumMinor:      cvaMinor,
					WeightedHedgeOffsetMinor: hedgeMinor,
					NetBucketSumSMinor:       netSMinor,
					HedgeMisalignmentMinorSq: sumMisalign.FloatString(6),
					BucketCapitalKbMinor:     kbMinor,
				})

				evals = append(evals, evalBucket{
					id:    bID,
					kbSq:  kbSq,
					kb30:  kb30,
					sbRat: sumNetS,
				})
			}

			// Cross-bucket aggregation: K^2 = sum_b K_b^2 + sum_{b != c} gamma_bc S_b S_c
			crossSq := new(big.Rat)
			for i := range evals {
				crossSq.Add(crossSq, evals[i].kbSq)
				for j := i + 1; j < len(evals); j++ {
					gammaBps := resolveSACVACrossBucketGammaBps(rc, evals[i].id, evals[j].id)
					if gammaBps != 0 {
						twoGamma := new(big.Rat).SetFrac(big.NewInt(2*gammaBps), big.NewInt(10_000))
						term := new(big.Rat).Mul(evals[i].sbRat, evals[j].sbRat)
						term.Mul(term, twoGamma)
						crossSq.Add(crossSq, term)
					}
				}
			}

			// MAR50.51 positive-definite fallback: clamp S_b to [-K_b, +K_b] if crossSq < 0.
			if crossSq.Sign() < 0 {
				crossSq.SetInt64(0)
				altS := make([]*big.Rat, len(evals))
				for i, ev := range evals {
					kbRat := new(big.Rat).SetFrac(ev.kb30, sacvaScale30)
					negKbRat := new(big.Rat).Neg(kbRat)
					s := new(big.Rat).Set(ev.sbRat)
					if s.Cmp(kbRat) > 0 {
						s.Set(kbRat)
					} else if s.Cmp(negKbRat) < 0 {
						s.Set(negKbRat)
					}
					altS[i] = s
				}
				for i := range evals {
					crossSq.Add(crossSq, evals[i].kbSq)
					for j := i + 1; j < len(evals); j++ {
						gammaBps := resolveSACVACrossBucketGammaBps(rc, evals[i].id, evals[j].id)
						if gammaBps != 0 {
							twoGamma := new(big.Rat).SetFrac(big.NewInt(2*gammaBps), big.NewInt(10_000))
							term := new(big.Rat).Mul(altS[i], altS[j])
							term.Mul(term, twoGamma)
							crossSq.Add(crossSq, term)
						}
					}
				}
				if crossSq.Sign() < 0 {
					crossSq.SetInt64(0)
				}
			}

			kRaw30 := sqrtNonNegativeRatScaled30(crossSq)
			if mt == SACVAMarginDelta {
				rcDelta30.Add(rcDelta30, kRaw30)
				totalDeltaRaw30.Add(totalDeltaRaw30, kRaw30)
			} else {
				rcVega30.Add(rcVega30, kRaw30)
				totalVegaRaw30.Add(totalVegaRaw30, kRaw30)
			}
		}

		if rcDelta30.Sign() > 0 || rcVega30.Sign() > 0 {
			rcSum30 := new(big.Int).Add(rcDelta30, rcVega30)
			// Apply m_CVA and DS_CVA: rcSum30 * mCVABps * dsBps / (10000 * 10000 * 10^30)
			rcScaledNum := new(big.Int).Mul(rcSum30, big.NewInt(mCVABps*dsBps))
			rcScaledDen := new(big.Int).Mul(big.NewInt(100_000_000), sacvaScale30)
			byRiskClass[rc] = SACVARiskClassSummary{
				RiskClass:             rc,
				DeltaRawKMinor:        RoundBigQuoRem(rcDelta30, sacvaScale30, mode).Int64(),
				VegaRawKMinor:         RoundBigQuoRem(rcVega30, sacvaScale30, mode).Int64(),
				DiscountedChargeMinor: RoundBigQuoRem(rcScaledNum, rcScaledDen, mode).Int64(),
			}
		}
	}

	totalRaw30 := new(big.Int).Add(totalDeltaRaw30, totalVegaRaw30)
	unscaledDen := sacvaScale30
	multDen := new(big.Int).Mul(big.NewInt(10_000), sacvaScale30)
	capDen := new(big.Int).Mul(big.NewInt(100_000_000), sacvaScale30)

	unscaledBig := RoundBigQuoRem(totalRaw30, unscaledDen, mode)
	multBig := RoundBigQuoRem(new(big.Int).Mul(totalRaw30, big.NewInt(mCVABps)), multDen, mode)
	deltaCapBig := RoundBigQuoRem(new(big.Int).Mul(totalDeltaRaw30, big.NewInt(mCVABps*dsBps)), capDen, mode)
	vegaCapBig := RoundBigQuoRem(new(big.Int).Mul(totalVegaRaw30, big.NewInt(mCVABps*dsBps)), capDen, mode)
	totalCapBig := RoundBigQuoRem(new(big.Int).Mul(totalRaw30, big.NewInt(mCVABps*dsBps)), capDen, mode)
	rwaBig := RoundBigQuoRem(new(big.Int).Mul(totalCapBig, big.NewInt(25)), big.NewInt(2), mode)

	if !unscaledBig.IsInt64() || !multBig.IsInt64() || !totalCapBig.IsInt64() || !rwaBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}

	portID := strings.TrimSpace(in.PortfolioID)
	if portID == "" {
		portID = "SACVA-DEFAULT"
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "MAR50-SACVA|%s|%s|m=%d|ds=%d|raw=%s|cap=%d|rwa=%d",
		portID, repCur, mCVABps, dsBps, totalRaw30.String(), totalCapBig.Int64(), rwaBig.Int64())

	return &SACVAReport{
		PortfolioID:            portID,
		ReportingCurrency:      repCur,
		MultiplierMCVABps:      mCVABps,
		DiscountScalarBps:      dsBps,
		UnscaledRawKMinor:      unscaledBig.Int64(),
		MultipliedKMinor:       multBig.Int64(),
		DeltaSACVACapitalMinor: deltaCapBig.Int64(),
		VegaSACVACapitalMinor:  vegaCapBig.Int64(),
		TotalSACVACapitalMinor: totalCapBig.Int64(),
		SACVARWAMinor:          rwaBig.Int64(),
		ByRiskClass:            byRiskClass,
		BucketSummaries:        bucketSummaries,
		AuditHashHex:           hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 2. Basel III OPE25 Operational Risk Standardized Measurement Approach (SMA)
// ============================================================================

// SMAAnnualBIFinancials optionally provides one year of P&L/asset items for 3-year OPE25 averaging.
type SMAAnnualBIFinancials struct {
	Year                       int   `json:"year,omitempty"`
	InterestIncomeMinor        int64 `json:"interest_income_minor"`
	InterestExpenseMinor       int64 `json:"interest_expense_minor"`
	InterestEarningAssetsMinor int64 `json:"interest_earning_assets_minor"`
	DividendIncomeMinor        int64 `json:"dividend_income_minor"`
	OtherOperatingIncomeMinor  int64 `json:"other_operating_income_minor"`
	OtherOperatingExpenseMinor int64 `json:"other_operating_expense_minor"`
	FeeIncomeMinor             int64 `json:"fee_income_minor"`
	FeeExpenseMinor            int64 `json:"fee_expense_minor"`
	NetPnLTradingBookMinor     int64 `json:"net_pnl_trading_book_minor"`
	NetPnLBankingBookMinor     int64 `json:"net_pnl_banking_book_minor"`
}

// SMAOpRiskInput parameterizes Basel III OPE25 Standardized Measurement Approach (SMA) Operational Risk capital.
type SMAOpRiskInput struct {
	EntityID                     string                  `json:"entity_id,omitempty"`
	ReportingCurrency            string                  `json:"reporting_currency"`
	InterestIncomeMinor          int64                   `json:"interest_income_minor"`          // II >= 0
	InterestExpenseMinor         int64                   `json:"interest_expense_minor"`         // IE >= 0
	InterestEarningAssetsMinor   int64                   `json:"interest_earning_assets_minor"`  // IEA >= 0
	DividendIncomeMinor          int64                   `json:"dividend_income_minor"`          // DI >= 0
	OtherOperatingIncomeMinor    int64                   `json:"other_operating_income_minor"`   // OOI >= 0
	OtherOperatingExpenseMinor   int64                   `json:"other_operating_expense_minor"`  // OOE >= 0
	FeeIncomeMinor               int64                   `json:"fee_income_minor"`               // FI >= 0
	FeeExpenseMinor              int64                   `json:"fee_expense_minor"`              // FE >= 0
	NetPnLTradingBookMinor       int64                   `json:"net_pnl_trading_book_minor"`     // NI_PF (signed)
	NetPnLBankingBookMinor       int64                   `json:"net_pnl_banking_book_minor"`     // NI_BB (signed)
	ThreeYearFinancials          []SMAAnnualBIFinancials `json:"three_year_financials,omitempty"`
	AvgAnnualHistoricalLossMinor int64                   `json:"avg_annual_historical_loss_minor"`
	AnnualHistoricalLossesMinor  []int64                 `json:"annual_historical_losses_minor,omitempty"`
	// In Bucket 1 (BI <= 1B), Basel III OPE25.10 fixes ILM = 1 unless UseLossDataInBucket1 is true.
	// NationalDiscretionILMOne sets ILM = 1 across all buckets (OPE25.11 national discretion).
	UseLossDataInBucket1        bool         `json:"use_loss_data_in_bucket1,omitempty"`
	NationalDiscretionILMOne    bool         `json:"national_discretion_ilm_one,omitempty"`
	Tier1ThresholdMinorOverride int64        `json:"tier1_threshold_minor_override,omitempty"` // default 1B in ReportingCurrency
	Tier2ThresholdMinorOverride int64        `json:"tier2_threshold_minor_override,omitempty"` // default 30B in ReportingCurrency
	RoundingMode                RoundingMode `json:"rounding_mode,omitempty"`
}

// SMAOpRiskReport contains the Basel III OPE25 Business Indicator (BI), Business Indicator Component (BIC),
// Loss Component (LC), Internal Loss Multiplier (ILM), Operational Risk Capital (ORC), and 12.5x RWA.
type SMAOpRiskReport struct {
	EntityID                string `json:"entity_id"`
	ReportingCurrency       string `json:"reporting_currency"`
	BusinessIndicatorBucket int    `json:"business_indicator_bucket"` // 1 (<=1B), 2 (1B..30B), or 3 (>30B)
	ILDCMinor               int64  `json:"ildc_minor"`
	SCMinor                 int64  `json:"sc_minor"`
	FCMinor                 int64  `json:"fc_minor"`
	BIMinor                 int64  `json:"bi_minor"`
	BICMinor                int64  `json:"bic_minor"`
	LossComponentMinor      int64  `json:"loss_component_minor"`
	FormulaILMDecimal       string `json:"formula_ilm_decimal"`
	EffectiveILMDecimal     string `json:"effective_ilm_decimal"`
	Bucket1ILMOneApplied    bool   `json:"bucket1_ilm_one_applied"`
	ORCMinor                int64  `json:"orc_minor"`
	OpRiskRWAMinor          int64  `json:"op_risk_rwa_minor"`
	AuditHashHex            string `json:"audit_hash_hex"`
}

var (
	ope25Scale30          = new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil)
	ope25Scale36          = new(big.Int).Exp(big.NewInt(10), big.NewInt(36), nil)
	ope25Scale40          = new(big.Int).Exp(big.NewInt(10), big.NewInt(40), nil)
	ope25Scale44          = new(big.Int).Exp(big.NewInt(10), big.NewInt(44), nil)
	ope25Scale180         = new(big.Int).Exp(big.NewInt(10), big.NewInt(180), nil) // (10^36)^5
	ope25Exp1Minus1Sc36   *big.Int
	ope25Ln2Sc40          *big.Int
)

func init() {
	// Precompute (exp(1) - 1) * 10^36 via sum_{n=1..42} 1/n! at 10^44 guard precision.
	sumE := big.NewInt(0)
	fact := big.NewInt(1)
	for n := int64(1); n <= 42; n++ {
		fact.Mul(fact, big.NewInt(n))
		term := new(big.Int).Quo(ope25Scale44, fact)
		if term.Sign() == 0 {
			break
		}
		sumE.Add(sumE, term)
	}
	ope25Exp1Minus1Sc36 = RoundBigQuoRem(sumE, big.NewInt(100_000_000), RoundHalfEven)

	// Precompute ln(2) * 10^40 via 2 * atanh(1/3) = 2 * sum_{k=0..55} 1 / ((2k+1) * 3^(2k+1)) at 10^44 guard precision.
	sumLn2 := big.NewInt(0)
	pow3 := big.NewInt(3)
	nine := big.NewInt(9)
	for k := int64(0); k <= 55; k++ {
		den := new(big.Int).Mul(big.NewInt(2*k+1), pow3)
		term := new(big.Int).Quo(ope25Scale44, den)
		if term.Sign() == 0 {
			break
		}
		sumLn2.Add(sumLn2, term)
		pow3.Mul(pow3, nine)
	}
	sumLn2.Mul(sumLn2, big.NewInt(2))
	ope25Ln2Sc40 = RoundBigQuoRem(sumLn2, big.NewInt(10_000), RoundHalfEven)
}

// fifthRootBigIntNearest computes round(N^(1/5)) deterministically via exact integer Newton iteration.
func fifthRootBigIntNearest(n *big.Int) *big.Int {
	if n == nil || n.Sign() <= 0 {
		return big.NewInt(0)
	}
	bitEst := (n.BitLen() + 4) / 5
	y := new(big.Int).Lsh(big.NewInt(1), uint(bitEst))
	four := big.NewInt(4)
	five := big.NewInt(5)
	one := big.NewInt(1)
	y4 := new(big.Int)
	q := new(big.Int)
	next := new(big.Int)

	for {
		y4.Mul(y, y)
		y4.Mul(y4, y4)
		q.Quo(n, y4)
		next.Mul(four, y)
		next.Add(next, q)
		next.Quo(next, five)
		if next.Cmp(y) >= 0 {
			break
		}
		y.Set(next)
	}

	// Ensure y is exact floor(N^(1/5)).
	pow5 := func(v *big.Int) *big.Int {
		v2 := new(big.Int).Mul(v, v)
		v4 := new(big.Int).Mul(v2, v2)
		return v4.Mul(v4, v)
	}
	for pow5(y).Cmp(n) > 0 {
		y.Sub(y, one)
	}
	yPlus := new(big.Int).Add(y, one)
	for pow5(yPlus).Cmp(n) <= 0 {
		y.Set(yPlus)
		yPlus.Add(yPlus, one)
	}
	// Nearest-integer check: compare n - y^5 against (y+1)^5 - n.
	lowDiff := new(big.Int).Sub(n, pow5(y))
	highDiff := new(big.Int).Sub(pow5(yPlus), n)
	if lowDiff.Cmp(highDiff) > 0 {
		return yPlus
	}
	return y
}

// computeOPE25ILMScaled30 evaluates ILM = ln(exp(1) - 1 + (LC / BIC)^0.8) * 10^30
// using 100% deterministic math/big.Int arithmetic (4/5 rational root + 8x sqrt range-reduced atanh series).
func computeOPE25ILMScaled30(lcRat, bicRat *big.Rat) *big.Int {
	if bicRat == nil || bicRat.Sign() <= 0 {
		return new(big.Int).Set(ope25Scale30)
	}
	ratio := new(big.Rat).Quo(lcRat, bicRat)
	if ratio.Cmp(big.NewRat(1, 1)) == 0 {
		// Exact analytical fixed point: ln(exp(1) - 1 + 1^0.8) = ln(exp(1)) = 1.
		return new(big.Int).Set(ope25Scale30)
	}

	var rPow08Sc36 *big.Int
	if ratio.Sign() <= 0 {
		rPow08Sc36 = big.NewInt(0)
	} else {
		// (P / Q)^(4/5) * 10^36 = ((P^4 * (10^36)^5) / Q^4)^(1/5)
		p := ratio.Num()
		q := ratio.Denom()
		p2 := new(big.Int).Mul(p, p)
		p4 := new(big.Int).Mul(p2, p2)
		q2 := new(big.Int).Mul(q, q)
		q4 := new(big.Int).Mul(q2, q2)
		rad5 := RoundBigQuoRem(new(big.Int).Mul(p4, ope25Scale180), q4, RoundHalfEven)
		rPow08Sc36 = fifthRootBigIntNearest(rad5)
	}

	// z = (exp(1) - 1) + r^0.8 > 1.71828 in 10^36 scale; promote to 10^40 scale for ln(z).
	zSc36 := new(big.Int).Add(ope25Exp1Minus1Sc36, rPow08Sc36)
	u40 := new(big.Int).Mul(zSc36, big.NewInt(10_000))
	twoSc40 := new(big.Int).Mul(big.NewInt(2), ope25Scale40)

	halvings := int64(0)
	for u40.Cmp(twoSc40) >= 0 {
		u40 = RoundBigQuoRem(u40, big.NewInt(2), RoundHalfEven)
		halvings++
	}

	// 8 square-root reductions map u in [1, 2) into [1, 2^(1/256)) < 1.00272.
	for s := 0; s < 8; s++ {
		u40 = roundSqrtBigIntNearest(new(big.Int).Mul(u40, ope25Scale40))
	}

	// ln(u) = 2 * sum_{j=0..7} w^(2j+1) / (2j+1), where w = (u - 1) / (u + 1) < 0.00136.
	numW := new(big.Int).Sub(u40, ope25Scale40)
	denW := new(big.Int).Add(u40, ope25Scale40)
	w40 := RoundBigQuoRem(new(big.Int).Mul(numW, ope25Scale40), denW, RoundHalfEven)
	wSq40 := RoundBigQuoRem(new(big.Int).Mul(w40, w40), ope25Scale40, RoundHalfEven)

	powW := new(big.Int).Set(w40)
	sumAtanh40 := new(big.Int).Set(w40)
	for j := int64(1); j <= 7; j++ {
		powW = RoundBigQuoRem(new(big.Int).Mul(powW, wSq40), ope25Scale40, RoundHalfEven)
		if powW.Sign() == 0 {
			break
		}
		term := RoundBigQuoRem(powW, big.NewInt(2*j+1), RoundHalfEven)
		sumAtanh40.Add(sumAtanh40, term)
	}

	// ln(z) = halvings * ln(2) + 2^8 * (2 * sumAtanh40) = halvings * ln(2) + 512 * sumAtanh40.
	lnZ40 := new(big.Int).Mul(sumAtanh40, big.NewInt(512))
	if halvings > 0 {
		lnZ40.Add(lnZ40, new(big.Int).Mul(big.NewInt(halvings), ope25Ln2Sc40))
	}
	return RoundBigQuoRem(lnZ40, big.NewInt(10_000_000_000), RoundHalfEven)
}

func formatScaled30SixDecimals(x *big.Int) string {
	div := new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil)
	scaled6 := RoundBigQuoRem(x, div, RoundHalfEven)
	neg := scaled6.Sign() < 0
	abs6 := new(big.Int).Abs(scaled6)
	q, r := new(big.Int).QuoRem(abs6, big.NewInt(1_000_000), new(big.Int))
	prefix := ""
	if neg && (q.Sign() > 0 || r.Sign() > 0) {
		prefix = "-"
	}
	return fmt.Sprintf("%s%s.%06d", prefix, q.String(), r.Int64())
}

// ComputeBaselSMAOpRisk computes Basel III OPE25 Standardized Measurement Approach (SMA) Operational Risk capital:
//   - Business Indicator BI = ILDC + SC + FC:
//     ILDC = min(|II - IE|, 2.25% * IEA) + DI
//     SC   = max(OOI, OOE) + max(FI, FE)
//     FC   = |NI_PF| + |NI_BB|
//   - Business Indicator Component BIC via marginal tiers: 12% up to 1B, 15% on (1B..30B], 18% above 30B.
//   - Loss Component LC = 15 * AvgAnnualHistoricalLossMinor.
//   - Internal Loss Multiplier ILM = ln(exp(1) - 1 + (LC / BIC)^0.8) (with Bucket 1 BI <= 1B option ILM = 1).
//   - ORCMinor = Round(BIC * ILM) and OpRiskRWAMinor = Round(12.5 * ORCMinor).
func ComputeBaselSMAOpRisk(in SMAOpRiskInput) (*SMAOpRiskReport, error) {
	repCur := strings.ToUpper(strings.TrimSpace(in.ReportingCurrency))
	minorFactor, err := CurrencyMinorFactor(repCur)
	if err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %w", ErrInvalidSMAOpRiskInput, err)
	}
	mode := normalizeRoundingMode(in.RoundingMode)

	absRatInt64 := func(v int64) (*big.Rat, error) {
		if v == math.MinInt64 {
			return nil, ErrArithmeticOverflow
		}
		if v < 0 {
			return big.NewRat(-v, 1), nil
		}
		return big.NewRat(v, 1), nil
	}

	var ildcRat, scRat, fcRat *big.Rat
	if len(in.ThreeYearFinancials) > 0 {
		nYears := int64(len(in.ThreeYearFinancials))
		sumAbsNII := new(big.Rat)
		sumIEA := new(big.Rat)
		sumDI := new(big.Rat)
		sumOOI := new(big.Rat)
		sumOOE := new(big.Rat)
		sumFI := new(big.Rat)
		sumFE := new(big.Rat)
		sumAbsPF := new(big.Rat)
		sumAbsBB := new(big.Rat)

		for idx, yr := range in.ThreeYearFinancials {
			if yr.InterestIncomeMinor < 0 || yr.InterestExpenseMinor < 0 || yr.InterestEarningAssetsMinor < 0 ||
				yr.DividendIncomeMinor < 0 || yr.OtherOperatingIncomeMinor < 0 || yr.OtherOperatingExpenseMinor < 0 ||
				yr.FeeIncomeMinor < 0 || yr.FeeExpenseMinor < 0 {
				return nil, fmt.Errorf("%w: three_year_financials[%d] income/expense/asset magnitudes must be >= 0", ErrInvalidSMAOpRiskInput, idx)
			}
			diffII := new(big.Int).Sub(big.NewInt(yr.InterestIncomeMinor), big.NewInt(yr.InterestExpenseMinor))
			diffII.Abs(diffII)
			sumAbsNII.Add(sumAbsNII, new(big.Rat).SetInt(diffII))
			sumIEA.Add(sumIEA, big.NewRat(yr.InterestEarningAssetsMinor, 1))
			sumDI.Add(sumDI, big.NewRat(yr.DividendIncomeMinor, 1))
			sumOOI.Add(sumOOI, big.NewRat(yr.OtherOperatingIncomeMinor, 1))
			sumOOE.Add(sumOOE, big.NewRat(yr.OtherOperatingExpenseMinor, 1))
			sumFI.Add(sumFI, big.NewRat(yr.FeeIncomeMinor, 1))
			sumFE.Add(sumFE, big.NewRat(yr.FeeExpenseMinor, 1))
			pf, err := absRatInt64(yr.NetPnLTradingBookMinor)
			if err != nil {
				return nil, err
			}
			bb, err := absRatInt64(yr.NetPnLBankingBookMinor)
			if err != nil {
				return nil, err
			}
			sumAbsPF.Add(sumAbsPF, pf)
			sumAbsBB.Add(sumAbsBB, bb)
		}

		invN := big.NewRat(1, nYears)
		avgAbsNII := new(big.Rat).Mul(sumAbsNII, invN)
		capIEA := new(big.Rat).Mul(new(big.Rat).Mul(sumIEA, invN), big.NewRat(225, 10_000)) // 2.25% * Avg(IEA)
		minNII := avgAbsNII
		if capIEA.Cmp(minNII) < 0 {
			minNII = capIEA
		}
		ildcRat = new(big.Rat).Add(minNII, new(big.Rat).Mul(sumDI, invN))

		avgOOI := new(big.Rat).Mul(sumOOI, invN)
		avgOOE := new(big.Rat).Mul(sumOOE, invN)
		maxOO := avgOOI
		if avgOOE.Cmp(maxOO) > 0 {
			maxOO = avgOOE
		}
		avgFI := new(big.Rat).Mul(sumFI, invN)
		avgFE := new(big.Rat).Mul(sumFE, invN)
		maxFee := avgFI
		if avgFE.Cmp(maxFee) > 0 {
			maxFee = avgFE
		}
		scRat = new(big.Rat).Add(maxOO, maxFee)
		fcRat = new(big.Rat).Add(new(big.Rat).Mul(sumAbsPF, invN), new(big.Rat).Mul(sumAbsBB, invN))
	} else {
		if in.InterestIncomeMinor < 0 || in.InterestExpenseMinor < 0 || in.InterestEarningAssetsMinor < 0 ||
			in.DividendIncomeMinor < 0 || in.OtherOperatingIncomeMinor < 0 || in.OtherOperatingExpenseMinor < 0 ||
			in.FeeIncomeMinor < 0 || in.FeeExpenseMinor < 0 {
			return nil, fmt.Errorf("%w: non-PnL financial input magnitudes must be >= 0", ErrInvalidSMAOpRiskInput)
		}
		diffII := new(big.Int).Sub(big.NewInt(in.InterestIncomeMinor), big.NewInt(in.InterestExpenseMinor))
		diffII.Abs(diffII)
		absNII := new(big.Rat).SetInt(diffII)
		capIEA := new(big.Rat).Mul(big.NewRat(in.InterestEarningAssetsMinor, 1), big.NewRat(225, 10_000))
		minNII := absNII
		if capIEA.Cmp(minNII) < 0 {
			minNII = capIEA
		}
		ildcRat = new(big.Rat).Add(minNII, big.NewRat(in.DividendIncomeMinor, 1))

		maxOO := in.OtherOperatingIncomeMinor
		if in.OtherOperatingExpenseMinor > maxOO {
			maxOO = in.OtherOperatingExpenseMinor
		}
		maxFee := in.FeeIncomeMinor
		if in.FeeExpenseMinor > maxFee {
			maxFee = in.FeeExpenseMinor
		}
		scRat = new(big.Rat).Add(big.NewRat(maxOO, 1), big.NewRat(maxFee, 1))

		pf, err := absRatInt64(in.NetPnLTradingBookMinor)
		if err != nil {
			return nil, err
		}
		bb, err := absRatInt64(in.NetPnLBankingBookMinor)
		if err != nil {
			return nil, err
		}
		fcRat = new(big.Rat).Add(pf, bb)
	}

	avgLossRat := new(big.Rat)
	if len(in.AnnualHistoricalLossesMinor) > 0 {
		for idx, l := range in.AnnualHistoricalLossesMinor {
			if l < 0 {
				return nil, fmt.Errorf("%w: annual_historical_losses_minor[%d] (%d) must be >= 0", ErrInvalidSMAOpRiskInput, idx, l)
			}
			avgLossRat.Add(avgLossRat, big.NewRat(l, 1))
		}
		avgLossRat.Mul(avgLossRat, big.NewRat(1, int64(len(in.AnnualHistoricalLossesMinor))))
	} else {
		if in.AvgAnnualHistoricalLossMinor < 0 {
			return nil, fmt.Errorf("%w: avg_annual_historical_loss_minor (%d) must be >= 0", ErrInvalidSMAOpRiskInput, in.AvgAnnualHistoricalLossMinor)
		}
		avgLossRat.SetInt64(in.AvgAnnualHistoricalLossMinor)
	}

	lcRat := new(big.Rat).Mul(big.NewRat(15, 1), avgLossRat)
	biRat := new(big.Rat).Add(new(big.Rat).Add(ildcRat, scRat), fcRat)

	t1Minor := in.Tier1ThresholdMinorOverride
	if t1Minor == 0 {
		t1Minor = 1_000_000_000 * minorFactor
	}
	t2Minor := in.Tier2ThresholdMinorOverride
	if t2Minor == 0 {
		t2Minor = 30_000_000_000 * minorFactor
	}
	if t1Minor <= 0 || t2Minor <= t1Minor {
		return nil, fmt.Errorf("%w: invalid tier thresholds t1=%d t2=%d", ErrInvalidSMAOpRiskInput, t1Minor, t2Minor)
	}
	t1Rat := big.NewRat(t1Minor, 1)
	t2Rat := big.NewRat(t2Minor, 1)

	var bucket int
	bicRat := new(big.Rat)
	switch {
	case biRat.Cmp(t1Rat) <= 0:
		bucket = 1
		bicRat.Mul(biRat, big.NewRat(12, 100))
	case biRat.Cmp(t2Rat) <= 0:
		bucket = 2
		tier1Part := new(big.Rat).Mul(t1Rat, big.NewRat(12, 100))
		tier2Part := new(big.Rat).Mul(new(big.Rat).Sub(biRat, t1Rat), big.NewRat(15, 100))
		bicRat.Add(tier1Part, tier2Part)
	default:
		bucket = 3
		tier1Part := new(big.Rat).Mul(t1Rat, big.NewRat(12, 100))
		tier2Part := new(big.Rat).Mul(new(big.Rat).Sub(t2Rat, t1Rat), big.NewRat(15, 100))
		tier3Part := new(big.Rat).Mul(new(big.Rat).Sub(biRat, t2Rat), big.NewRat(18, 100))
		bicRat.Add(new(big.Rat).Add(tier1Part, tier2Part), tier3Part)
	}

	formulaILM30 := computeOPE25ILMScaled30(lcRat, bicRat)
	effectiveILM30 := new(big.Int).Set(formulaILM30)
	bucket1OneApplied := false
	if (bucket == 1 && !in.UseLossDataInBucket1) || in.NationalDiscretionILMOne {
		effectiveILM30.Set(ope25Scale30)
		if bucket == 1 && !in.UseLossDataInBucket1 {
			bucket1OneApplied = true
		}
	}

	ildcMinor, err := RoundRatToInt64(ildcRat, mode)
	if err != nil {
		return nil, err
	}
	scMinor, err := RoundRatToInt64(scRat, mode)
	if err != nil {
		return nil, err
	}
	fcMinor, err := RoundRatToInt64(fcRat, mode)
	if err != nil {
		return nil, err
	}
	biMinor, err := RoundRatToInt64(biRat, mode)
	if err != nil {
		return nil, err
	}
	bicMinor, err := RoundRatToInt64(bicRat, mode)
	if err != nil {
		return nil, err
	}
	lcMinor, err := RoundRatToInt64(lcRat, mode)
	if err != nil {
		return nil, err
	}

	// ORCMinor = Round(BIC * EffectiveILM)
	orcNum := new(big.Int).Mul(bicRat.Num(), effectiveILM30)
	orcDen := new(big.Int).Mul(bicRat.Denom(), ope25Scale30)
	orcBig := RoundBigQuoRem(orcNum, orcDen, mode)
	if !orcBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	orcMinor := orcBig.Int64()

	rwaBig := RoundBigQuoRem(new(big.Int).Mul(orcBig, big.NewInt(25)), big.NewInt(2), mode)
	if !rwaBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	rwaMinor := rwaBig.Int64()

	entID := strings.TrimSpace(in.EntityID)
	if entID == "" {
		entID = "SMA-ENTITY-DEFAULT"
	}
	formulaStr := formatScaled30SixDecimals(formulaILM30)
	effStr := formatScaled30SixDecimals(effectiveILM30)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "OPE25-SMA|%s|%s|b=%d|BI=%d|BIC=%d|LC=%d|ILM=%s|ORC=%d|RWA=%d",
		entID, repCur, bucket, biMinor, bicMinor, lcMinor, effStr, orcMinor, rwaMinor)

	return &SMAOpRiskReport{
		EntityID:                entID,
		ReportingCurrency:       repCur,
		BusinessIndicatorBucket: bucket,
		ILDCMinor:               ildcMinor,
		SCMinor:                 scMinor,
		FCMinor:                 fcMinor,
		BIMinor:                 biMinor,
		BICMinor:                bicMinor,
		LossComponentMinor:      lcMinor,
		FormulaILMDecimal:       formulaStr,
		EffectiveILMDecimal:     effStr,
		Bucket1ILMOneApplied:    bucket1OneApplied,
		ORCMinor:                orcMinor,
		OpRiskRWAMinor:          rwaMinor,
		AuditHashHex:            hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 3. ISO 20022 camt.053.001.10 End-of-Day Statement & 3-Way Reconciliation
// ============================================================================

// Camt053V10Balance represents a <Bal> balance block (e.g. OPBD, CLBD, ITAV) in camt.053.001.10.
type Camt053V10Balance struct {
	TypeCode          string    `json:"type_code"` // "OPBD", "CLBD", "ITAV", etc.
	Currency          string    `json:"currency"`
	AmountMinor       int64     `json:"amount_minor"`        // unsigned magnitude >= 0
	CreditDebitInd    string    `json:"credit_debit_ind"`    // "CRDT" or "DBIT"
	SignedAmountMinor int64     `json:"signed_amount_minor"` // +AmountMinor for CRDT, -AmountMinor for DBIT
	Date              time.Time `json:"date,omitempty"`
}

// Camt053V10Entry represents a single <Ntry> statement line in camt.053.001.10.
type Camt053V10Entry struct {
	EntryRef              string    `json:"entry_ref"`
	Currency              string    `json:"currency"`
	AmountMinor           int64     `json:"amount_minor"`
	CreditDebitInd        string    `json:"credit_debit_ind"` // "CRDT" or "DBIT"
	SignedAmountMinor     int64     `json:"signed_amount_minor"`
	Status                string    `json:"status,omitempty"` // "BOOK" (default), "PDNG", "INFO"
	BookingDate           time.Time `json:"booking_date,omitempty"`
	ValueDate             time.Time `json:"value_date,omitempty"`
	AcctSvcrRef           string    `json:"acct_svcr_ref,omitempty"`
	BankTxCode            string    `json:"bank_tx_code,omitempty"` // e.g. "PMNT-ICDT-ESCT" or "PMNT-RCDT-ESCT"
	DomainCode            string    `json:"domain_code,omitempty"`
	FamilyCode            string    `json:"family_code,omitempty"`
	SubFamilyCode         string    `json:"sub_family_code,omitempty"`
	ProprietaryBankTxCode string    `json:"proprietary_bank_tx_code,omitempty"`
	InstructionID         string    `json:"instruction_id,omitempty"`
	EndToEndID            string    `json:"end_to_end_id,omitempty"`
	TxID                  string    `json:"tx_id,omitempty"`
	UETR                  string    `json:"uetr,omitempty"`
	DebtorName            string    `json:"debtor_name,omitempty"`
	CreditorName          string    `json:"creditor_name,omitempty"`
	DebtorAgentBIC        string    `json:"debtor_agent_bic,omitempty"`
	CreditorAgentBIC      string    `json:"creditor_agent_bic,omitempty"`
	RemittanceInfo        string    `json:"remittance_info,omitempty"`
}

// Camt053V10Statement models an ISO 20022 camt.053.001.10 BankToCustomerStatementV10 document (BkToCstmrStmt/Stmt).
type Camt053V10Statement struct {
	Namespace               string              `json:"namespace"`
	MessageID               string              `json:"message_id"`
	CreationDateTime        time.Time           `json:"creation_date_time"`
	StatementID             string              `json:"statement_id"`
	ElectronicSeqNumber     int64               `json:"electronic_seq_number,omitempty"`
	AccountIBAN             string              `json:"account_iban,omitempty"`
	AccountOtherID          string              `json:"account_other_id,omitempty"`
	AccountName             string              `json:"account_name,omitempty"`
	Currency                string              `json:"currency"`
	ServicerBIC             string              `json:"servicer_bic,omitempty"`
	FromDateTime            time.Time           `json:"from_date_time,omitempty"`
	ToDateTime              time.Time           `json:"to_date_time,omitempty"`
	Balances                []Camt053V10Balance `json:"balances"`
	OpeningBalance          Camt053V10Balance   `json:"opening_balance"`
	ClosingBalance          Camt053V10Balance   `json:"closing_balance"`
	InterimAvailableBalance *Camt053V10Balance  `json:"interim_available_balance,omitempty"`
	TotalCreditsMinor       int64               `json:"total_credits_minor"`
	TotalDebitsMinor        int64               `json:"total_debits_minor"`
	NetBookedMinor          int64               `json:"net_booked_minor"`
	ConservationVerified    bool                `json:"conservation_verified"`
	Entries                 []Camt053V10Entry   `json:"entries"`
}

// Camt053V10StatementSpec configures BuildCamt053V10Statement.
type Camt053V10StatementSpec struct {
	MessageID                   string            `json:"message_id"`
	CreationDateTime            time.Time         `json:"creation_date_time,omitempty"`
	StatementID                 string            `json:"statement_id"`
	ElectronicSeqNumber         int64             `json:"electronic_seq_number,omitempty"`
	AccountIBAN                 string            `json:"account_iban,omitempty"`
	AccountOtherID              string            `json:"account_other_id,omitempty"`
	AccountName                 string            `json:"account_name,omitempty"`
	Currency                    string            `json:"currency"`
	ServicerBIC                 string            `json:"servicer_bic,omitempty"`
	FromDateTime                time.Time         `json:"from_date_time,omitempty"`
	ToDateTime                  time.Time         `json:"to_date_time,omitempty"`
	StatementDate               time.Time         `json:"statement_date,omitempty"`
	OpeningBalanceSignedMinor   int64             `json:"opening_balance_signed_minor"`
	ClosingBalanceSignedMinor   *int64            `json:"closing_balance_signed_minor,omitempty"`
	InterimAvailableSignedMinor *int64            `json:"interim_available_signed_minor,omitempty"`
	Entries                     []Camt053V10Entry `json:"entries,omitempty"`
}

type xmlCamt053V10Document struct {
	XMLName       xml.Name          `xml:"Document"`
	Xmlns         string            `xml:"xmlns,attr"`
	BkToCstmrStmt xmlCamt053V10Root `xml:"BkToCstmrStmt"`
}

type xmlCamt053V10Root struct {
	GrpHdr xmlCamt053GrpHdr    `xml:"GrpHdr"`
	Stmt   []xmlCamt053V10Stmt `xml:"Stmt"`
}

type xmlCamt053V10FrToDt struct {
	FrDtTm string `xml:"FrDtTm"`
	ToDtTm string `xml:"ToDtTm"`
}

type xmlCamt053V10Acct struct {
	Id   xmlCamt053AcctID `xml:"Id"`
	Ccy  string           `xml:"Ccy"`
	Nm   string           `xml:"Nm,omitempty"`
	Svcr *xmlPain001Agent `xml:"Svcr,omitempty"`
}

type xmlCamt053V10DomnFmly struct {
	Cd        string `xml:"Cd"`
	SubFmlyCd string `xml:"SubFmlyCd"`
}

type xmlCamt053V10Domn struct {
	Cd   string                `xml:"Cd"`
	Fmly xmlCamt053V10DomnFmly `xml:"Fmly"`
}

type xmlCamt053V10Prtry struct {
	Cd   string `xml:"Cd"`
	Issr string `xml:"Issr,omitempty"`
}

type xmlCamt053V10BkTxCd struct {
	Domn  *xmlCamt053V10Domn  `xml:"Domn,omitempty"`
	Prtry *xmlCamt053V10Prtry `xml:"Prtry,omitempty"`
}

type xmlCamt053V10RltdPties struct {
	Dbtr *xmlPain001Party `xml:"Dbtr,omitempty"`
	Cdtr *xmlPain001Party `xml:"Cdtr,omitempty"`
}

type xmlCamt053V10TxDtls struct {
	Refs      xmlCamt053Refs          `xml:"Refs"`
	RltdPties *xmlCamt053V10RltdPties `xml:"RltdPties,omitempty"`
	RltdAgts  *xmlCamt053RltdAgts     `xml:"RltdAgts,omitempty"`
	RmtInf    *xmlPain001RmtInf       `xml:"RmtInf,omitempty"`
}

type xmlCamt053V10NtryDtls struct {
	TxDtls []xmlCamt053V10TxDtls `xml:"TxDtls,omitempty"`
}

type xmlCamt053V10Ntry struct {
	NtryRef     string                  `xml:"NtryRef,omitempty"`
	Amt         xmlPain001InstdAmt      `xml:"Amt"`
	CdtDbtInd   string                  `xml:"CdtDbtInd"`
	Sts         xmlCamt053Status        `xml:"Sts"`
	BookgDt     xmlCamt053DateChoice    `xml:"BookgDt"`
	ValDt       xmlCamt053DateChoice    `xml:"ValDt"`
	AcctSvcrRef string                  `xml:"AcctSvcrRef,omitempty"`
	BkTxCd      xmlCamt053V10BkTxCd     `xml:"BkTxCd"`
	NtryDtls    []xmlCamt053V10NtryDtls `xml:"NtryDtls,omitempty"`
}

type xmlCamt053V10Stmt struct {
	Id           string               `xml:"Id"`
	ElctrncSeqNb string               `xml:"ElctrncSeqNb,omitempty"`
	CreDtTm      string               `xml:"CreDtTm,omitempty"`
	FrToDt       *xmlCamt053V10FrToDt `xml:"FrToDt,omitempty"`
	Acct         xmlCamt053V10Acct    `xml:"Acct"`
	Bal          []xmlCamt053Bal      `xml:"Bal"`
	Ntry         []xmlCamt053V10Ntry  `xml:"Ntry,omitempty"`
}

func makeSignedCamt053V10Balance(typeCode, cur string, signedMinor int64, dt time.Time) (Camt053V10Balance, error) {
	if signedMinor == math.MinInt64 {
		return Camt053V10Balance{}, ErrArithmeticOverflow
	}
	ind := "CRDT"
	absMinor := signedMinor
	if signedMinor < 0 {
		ind = "DBIT"
		absMinor = -signedMinor
	}
	return Camt053V10Balance{
		TypeCode:          strings.ToUpper(strings.TrimSpace(typeCode)),
		Currency:          cur,
		AmountMinor:       absMinor,
		CreditDebitInd:    ind,
		SignedAmountMinor: signedMinor,
		Date:              dt,
	}, nil
}

func resolveCamt053V10BkTxCd(e Camt053V10Entry, ind string) xmlCamt053V10BkTxCd {
	dom := strings.ToUpper(strings.TrimSpace(e.DomainCode))
	fam := strings.ToUpper(strings.TrimSpace(e.FamilyCode))
	sub := strings.ToUpper(strings.TrimSpace(e.SubFamilyCode))
	prtry := strings.TrimSpace(e.ProprietaryBankTxCode)
	raw := strings.TrimSpace(e.BankTxCode)

	if dom == "" && raw != "" {
		parts := strings.Split(raw, "-")
		if len(parts) == 3 {
			dom = strings.ToUpper(strings.TrimSpace(parts[0]))
			fam = strings.ToUpper(strings.TrimSpace(parts[1]))
			sub = strings.ToUpper(strings.TrimSpace(parts[2]))
		} else if prtry == "" {
			prtry = raw
		}
	}
	if dom == "" && prtry == "" {
		dom = "PMNT"
		if ind == "CRDT" {
			fam = "RCDT"
		} else {
			fam = "ICDT"
		}
		sub = "ESCT"
	}

	var out xmlCamt053V10BkTxCd
	if dom != "" && fam != "" && sub != "" {
		out.Domn = &xmlCamt053V10Domn{
			Cd: dom,
			Fmly: xmlCamt053V10DomnFmly{
				Cd:        fam,
				SubFmlyCd: sub,
			},
		}
	}
	if prtry != "" {
		out.Prtry = &xmlCamt053V10Prtry{Cd: prtry}
	}
	return out
}

// BuildCamt053V10Statement constructs, conserves (OPBD + Credits - Debits == CLBD), and round-trip validates
// a canonical ISO 20022 camt.053.001.10 BankToCustomerStatementV10.
func BuildCamt053V10Statement(spec Camt053V10StatementSpec) (*Camt053V10Statement, error) {
	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	if _, err := CurrencyMinorDigits(cur); err != nil {
		return nil, fmt.Errorf("%w: currency: %w", ErrInvalidCamt053V10, err)
	}
	cre := spec.CreationDateTime
	if cre.IsZero() {
		cre = time.Now().UTC()
	}
	stmtDt := spec.StatementDate
	if stmtDt.IsZero() {
		stmtDt = cre
	}

	entries := make([]Camt053V10Entry, len(spec.Entries))
	var totCredits, totDebits int64
	for i, e := range spec.Entries {
		cp := e
		if strings.TrimSpace(cp.EntryRef) == "" {
			cp.EntryRef = fmt.Sprintf("NTRY-%d", i+1)
		}
		if strings.TrimSpace(cp.Currency) == "" {
			cp.Currency = cur
		}
		absMinor, ind, signedMinor, err := normalizeEntryAmountAndDirection(
			cp.AmountMinor,
			cp.CreditDebitInd,
			cp.SignedAmountMinor,
			fmt.Sprintf("Entries[%d]", i),
		)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
		}
		cp.AmountMinor = absMinor
		cp.CreditDebitInd = ind
		cp.SignedAmountMinor = signedMinor
		sts := strings.ToUpper(strings.TrimSpace(cp.Status))
		if sts == "" {
			sts = "BOOK"
		}
		cp.Status = sts
		if cp.UETR == "" && cp.EndToEndID != "" {
			cp.UETR = DeterministicUETR("camt.053.001.10|" + strings.TrimSpace(spec.StatementID) + "|" + cp.EntryRef + "|" + cp.EndToEndID)
		}
		if sts == "BOOK" {
			var ok bool
			if ind == "CRDT" {
				totCredits, ok = safeAddInt64(totCredits, absMinor)
			} else {
				totDebits, ok = safeAddInt64(totDebits, absMinor)
			}
			if !ok {
				return nil, ErrArithmeticOverflow
			}
		}
		entries[i] = cp
	}

	netBooked, ok := safeAddInt64(totCredits, -totDebits)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	computedClosing, ok := safeAddInt64(spec.OpeningBalanceSignedMinor, netBooked)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if spec.ClosingBalanceSignedMinor != nil && *spec.ClosingBalanceSignedMinor != computedClosing {
		return nil, fmt.Errorf("%w: OPBD(%d) + Credits(%d) - Debits(%d) = %d != specified CLBD(%d)",
			ErrInvalidCamt053V10, spec.OpeningBalanceSignedMinor, totCredits, totDebits, computedClosing, *spec.ClosingBalanceSignedMinor)
	}

	opBal, err := makeSignedCamt053V10Balance("OPBD", cur, spec.OpeningBalanceSignedMinor, stmtDt)
	if err != nil {
		return nil, err
	}
	clBal, err := makeSignedCamt053V10Balance("CLBD", cur, computedClosing, stmtDt)
	if err != nil {
		return nil, err
	}
	balances := []Camt053V10Balance{opBal, clBal}
	var itavPtr *Camt053V10Balance
	if spec.InterimAvailableSignedMinor != nil {
		itavBal, err := makeSignedCamt053V10Balance("ITAV", cur, *spec.InterimAvailableSignedMinor, stmtDt)
		if err != nil {
			return nil, err
		}
		balances = append(balances, itavBal)
		itavPtr = &itavBal
	}

	seq := spec.ElectronicSeqNumber
	if seq == 0 {
		seq = 1
	}

	stmt := &Camt053V10Statement{
		Namespace:               ISO20022Camt053V10Namespace,
		MessageID:               strings.TrimSpace(spec.MessageID),
		CreationDateTime:        cre.UTC(),
		StatementID:             strings.TrimSpace(spec.StatementID),
		ElectronicSeqNumber:     seq,
		AccountIBAN:             strings.TrimSpace(spec.AccountIBAN),
		AccountOtherID:          strings.TrimSpace(spec.AccountOtherID),
		AccountName:             strings.TrimSpace(spec.AccountName),
		Currency:                cur,
		ServicerBIC:             strings.TrimSpace(spec.ServicerBIC),
		FromDateTime:            spec.FromDateTime,
		ToDateTime:              spec.ToDateTime,
		Balances:                balances,
		OpeningBalance:          opBal,
		ClosingBalance:          clBal,
		InterimAvailableBalance: itavPtr,
		TotalCreditsMinor:       totCredits,
		TotalDebitsMinor:        totDebits,
		NetBookedMinor:          netBooked,
		ConservationVerified:    true,
		Entries:                 entries,
	}

	xmlBytes, err := MarshalCamt053V10XML(stmt)
	if err != nil {
		return nil, err
	}
	return ParseCamt053V10XML(xmlBytes)
}

// MarshalCamt053V10XML validates OPBD + Credits - Debits == CLBD conservation, ISO 4217 decimal scales,
// IBAN / Othr account choice, BICFIs, UETRs, and BkTxCd, and serializes canonical camt.053.001.10 XML.
func MarshalCamt053V10XML(stmt *Camt053V10Statement) ([]byte, error) {
	if stmt == nil {
		return nil, fmt.Errorf("%w: nil Camt053V10Statement", ErrInvalidCamt053V10)
	}
	msgID := strings.TrimSpace(stmt.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: GrpHdr.MsgId is required", ErrInvalidCamt053V10)
	}
	stmtID := strings.TrimSpace(stmt.StatementID)
	if stmtID == "" {
		return nil, fmt.Errorf("%w: Stmt.Id is required", ErrInvalidCamt053V10)
	}
	cur := strings.ToUpper(strings.TrimSpace(stmt.Currency))
	if _, err := CurrencyMinorDigits(cur); err != nil {
		return nil, fmt.Errorf("%w: Stmt.Acct.Ccy: %w", ErrInvalidCamt053V10, err)
	}
	iban, otherID, err := validateAccountChoice(stmt.AccountIBAN, stmt.AccountOtherID, "Stmt.Acct")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
	}

	var svcr *xmlPain001Agent
	if svcrBIC := strings.TrimSpace(stmt.ServicerBIC); svcrBIC != "" {
		if err := ValidateBICFI(svcrBIC); err != nil {
			return nil, fmt.Errorf("%w: Stmt.Acct.Svcr.BICFI: %w", ErrInvalidCamt053V10, err)
		}
		svcr = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: svcrBIC}}
	}

	creTime := stmt.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	// Resolve balances (either from stmt.Balances or stmt.OpeningBalance/ClosingBalance/InterimAvailableBalance).
	balInput := stmt.Balances
	if len(balInput) == 0 {
		if stmt.OpeningBalance.TypeCode != "" || stmt.ClosingBalance.TypeCode != "" {
			op := stmt.OpeningBalance
			if op.TypeCode == "" {
				op.TypeCode = "OPBD"
			}
			cl := stmt.ClosingBalance
			if cl.TypeCode == "" {
				cl.TypeCode = "CLBD"
			}
			balInput = []Camt053V10Balance{op, cl}
			if stmt.InterimAvailableBalance != nil {
				itav := *stmt.InterimAvailableBalance
				if itav.TypeCode == "" {
					itav.TypeCode = "ITAV"
				}
				balInput = append(balInput, itav)
			}
		}
	}
	if len(balInput) < 2 {
		return nil, fmt.Errorf("%w: Stmt requires at least OPBD and CLBD balances", ErrInvalidCamt053V10)
	}

	var hasOPBD, hasCLBD bool
	var opbdSigned, clbdSigned int64
	xmlBals := make([]xmlCamt053Bal, 0, len(balInput))

	for bIdx, b := range balInput {
		code := strings.ToUpper(strings.TrimSpace(b.TypeCode))
		if code == "" {
			return nil, fmt.Errorf("%w: Bal[%d] missing TypeCode", ErrInvalidCamt053V10, bIdx)
		}
		bCur := strings.ToUpper(strings.TrimSpace(b.Currency))
		if bCur == "" {
			bCur = cur
		}
		if bCur != cur {
			return nil, fmt.Errorf("%w: Bal[%d] currency %s != statement currency %s", ErrInvalidCamt053V10, bIdx, bCur, cur)
		}

		ind := strings.ToUpper(strings.TrimSpace(b.CreditDebitInd))
		absAmt := b.AmountMinor
		var signedAmt int64
		if ind == "" {
			var fErr error
			_, ind, fErr = formatSignedBalanceToAmtInd(b.SignedAmountMinor, cur)
			if fErr != nil {
				return nil, fErr
			}
			signedAmt = b.SignedAmountMinor
			if signedAmt < 0 {
				absAmt = -signedAmt
			} else {
				absAmt = signedAmt
			}
		} else {
			if ind != "CRDT" && ind != "DBIT" {
				return nil, fmt.Errorf("%w: Bal[%d] invalid CdtDbtInd %q", ErrInvalidCamt053V10, bIdx, b.CreditDebitInd)
			}
			if absAmt < 0 {
				return nil, fmt.Errorf("%w: Bal[%d] AmountMinor (%d) must be >= 0", ErrInvalidCamt053V10, bIdx, absAmt)
			}
			if ind == "DBIT" && absAmt > 0 {
				signedAmt = -absAmt
			} else {
				signedAmt = absAmt
			}
			if b.SignedAmountMinor != 0 && b.SignedAmountMinor != signedAmt {
				return nil, fmt.Errorf("%w: Bal[%d] SignedAmountMinor (%d) contradicts AmountMinor (%d) %s",
					ErrInvalidCamt053V10, bIdx, b.SignedAmountMinor, absAmt, ind)
			}
		}

		amtStr, err := FormatMinorAmount(absAmt, cur)
		if err != nil {
			return nil, err
		}
		if code == "OPBD" {
			hasOPBD = true
			opbdSigned = signedAmt
		} else if code == "CLBD" {
			hasCLBD = true
			clbdSigned = signedAmt
		}

		xmlBals = append(xmlBals, xmlCamt053Bal{
			Tp:        xmlCamt053BalTp{CdOrPrtry: xmlCamt053CdOrPrtry{Cd: code}},
			Amt:       xmlPain001InstdAmt{Ccy: cur, Value: amtStr},
			CdtDbtInd: ind,
			Dt:        formatDateChoice(b.Date, creTime),
		})
	}
	if !hasOPBD || !hasCLBD {
		return nil, fmt.Errorf("%w: both OPBD and CLBD balances are required", ErrInvalidCamt053V10)
	}

	xmlEntries := make([]xmlCamt053V10Ntry, 0, len(stmt.Entries))
	var totCredits, totDebits int64
	for eIdx, e := range stmt.Entries {
		fieldPrefix := fmt.Sprintf("Ntry[%d]", eIdx)
		eCur := strings.ToUpper(strings.TrimSpace(e.Currency))
		if eCur == "" {
			eCur = cur
		}
		if eCur != cur {
			return nil, fmt.Errorf("%w: %s currency %s != statement currency %s", ErrInvalidCamt053V10, fieldPrefix, eCur, cur)
		}
		absMinor, ind, _, err := normalizeEntryAmountAndDirection(e.AmountMinor, e.CreditDebitInd, e.SignedAmountMinor, fieldPrefix)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
		}
		amtStr, err := FormatMinorAmount(absMinor, cur)
		if err != nil {
			return nil, err
		}

		sts := strings.ToUpper(strings.TrimSpace(e.Status))
		if sts == "" {
			sts = "BOOK"
		}
		if sts != "BOOK" && sts != "PDNG" && sts != "INFO" {
			return nil, fmt.Errorf("%w: %s invalid status %q", ErrInvalidCamt053V10, fieldPrefix, sts)
		}
		if sts == "BOOK" {
			var ok bool
			if ind == "CRDT" {
				totCredits, ok = safeAddInt64(totCredits, absMinor)
			} else {
				totDebits, ok = safeAddInt64(totDebits, absMinor)
			}
			if !ok {
				return nil, ErrArithmeticOverflow
			}
		}

		uetr := strings.TrimSpace(e.UETR)
		if uetr != "" {
			if err := ValidateUETR(uetr); err != nil {
				return nil, fmt.Errorf("%w: %s.UETR: %w", ErrInvalidCamt053V10, fieldPrefix, err)
			}
		}

		var rltdAgts *xmlCamt053RltdAgts
		dbtrBIC := strings.TrimSpace(e.DebtorAgentBIC)
		cdtrBIC := strings.TrimSpace(e.CreditorAgentBIC)
		if dbtrBIC != "" || cdtrBIC != "" {
			rltdAgts = &xmlCamt053RltdAgts{}
			if dbtrBIC != "" {
				if err := ValidateBICFI(dbtrBIC); err != nil {
					return nil, fmt.Errorf("%w: %s.DebtorAgentBIC: %w", ErrInvalidCamt053V10, fieldPrefix, err)
				}
				rltdAgts.DbtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: dbtrBIC}}
			}
			if cdtrBIC != "" {
				if err := ValidateBICFI(cdtrBIC); err != nil {
					return nil, fmt.Errorf("%w: %s.CreditorAgentBIC: %w", ErrInvalidCamt053V10, fieldPrefix, err)
				}
				rltdAgts.CdtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: cdtrBIC}}
			}
		}

		var rltdPties *xmlCamt053V10RltdPties
		if strings.TrimSpace(e.DebtorName) != "" || strings.TrimSpace(e.CreditorName) != "" {
			rltdPties = &xmlCamt053V10RltdPties{}
			if strings.TrimSpace(e.DebtorName) != "" {
				rltdPties.Dbtr = &xmlPain001Party{Nm: strings.TrimSpace(e.DebtorName)}
			}
			if strings.TrimSpace(e.CreditorName) != "" {
				rltdPties.Cdtr = &xmlPain001Party{Nm: strings.TrimSpace(e.CreditorName)}
			}
		}

		var rmt *xmlPain001RmtInf
		if u := strings.TrimSpace(e.RemittanceInfo); u != "" {
			rmt = &xmlPain001RmtInf{Ustrd: u}
		}

		refs := xmlCamt053Refs{
			AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
			InstrId:     strings.TrimSpace(e.InstructionID),
			EndToEndId:  strings.TrimSpace(e.EndToEndID),
			TxId:        strings.TrimSpace(e.TxID),
			UETR:        uetr,
		}
		var ntryDtls []xmlCamt053V10NtryDtls
		if refs != (xmlCamt053Refs{}) || rltdPties != nil || rltdAgts != nil || rmt != nil {
			ntryDtls = []xmlCamt053V10NtryDtls{{
				TxDtls: []xmlCamt053V10TxDtls{{
					Refs:      refs,
					RltdPties: rltdPties,
					RltdAgts:  rltdAgts,
					RmtInf:    rmt,
				}},
			}}
		}

		xmlEntries = append(xmlEntries, xmlCamt053V10Ntry{
			NtryRef:     strings.TrimSpace(e.EntryRef),
			Amt:         xmlPain001InstdAmt{Ccy: cur, Value: amtStr},
			CdtDbtInd:   ind,
			Sts:         xmlCamt053Status{Cd: sts},
			BookgDt:     formatDateChoice(e.BookingDate, creTime),
			ValDt:       formatDateChoice(e.ValueDate, creTime),
			AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
			BkTxCd:      resolveCamt053V10BkTxCd(e, ind),
			NtryDtls:    ntryDtls,
		})
	}

	netBooked, ok := safeAddInt64(totCredits, -totDebits)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	expectedCLBD, ok := safeAddInt64(opbdSigned, netBooked)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if expectedCLBD != clbdSigned {
		return nil, fmt.Errorf("%w: OPBD(%d) + Credits(%d) - Debits(%d) = %d != CLBD(%d)",
			ErrInvalidCamt053V10, opbdSigned, totCredits, totDebits, expectedCLBD, clbdSigned)
	}

	var acctID xmlCamt053AcctID
	if iban != "" {
		acctID = xmlCamt053AcctID{IBAN: iban}
	} else {
		acctID = xmlCamt053AcctID{Othr: &xmlPacsAcctOthr{Id: otherID}}
	}

	var seqStr string
	if stmt.ElectronicSeqNumber > 0 {
		seqStr = strconv.FormatInt(stmt.ElectronicSeqNumber, 10)
	}
	var frTo *xmlCamt053V10FrToDt
	if !stmt.FromDateTime.IsZero() && !stmt.ToDateTime.IsZero() {
		frTo = &xmlCamt053V10FrToDt{
			FrDtTm: formatRFC3339UTC(stmt.FromDateTime),
			ToDtTm: formatRFC3339UTC(stmt.ToDateTime),
		}
	}

	wire := xmlCamt053V10Document{
		Xmlns: ISO20022Camt053V10Namespace,
		BkToCstmrStmt: xmlCamt053V10Root{
			GrpHdr: xmlCamt053GrpHdr{
				MsgId:   msgID,
				CreDtTm: formatRFC3339UTC(creTime),
			},
			Stmt: []xmlCamt053V10Stmt{{
				Id:           stmtID,
				ElctrncSeqNb: seqStr,
				CreDtTm:      formatRFC3339UTC(creTime),
				FrToDt:       frTo,
				Acct: xmlCamt053V10Acct{
					Id:   acctID,
					Ccy:  cur,
					Nm:   strings.TrimSpace(stmt.AccountName),
					Svcr: svcr,
				},
				Bal:  xmlBals,
				Ntry: xmlEntries,
			}},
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

// ParseCamt053V10XML parses and strictly validates an ISO 20022 camt.053.001.10 XML statement,
// enforcing namespace, ISO 4217 currency scales, IBAN/BICFI/UETR validity, BkTxCd extraction,
// and exact OPBD + Credits - Debits == CLBD conservation.
func ParseCamt053V10XML(xmlBytes []byte) (*Camt053V10Statement, error) {
	var rawDoc xmlCamt053V10Document
	if err := xml.Unmarshal(xmlBytes, &rawDoc); err != nil {
		return nil, fmt.Errorf("%w: xml decode error: %v", ErrInvalidCamt053V10, err)
	}
	if rawDoc.XMLName.Local != "Document" || rawDoc.XMLName.Space != ISO20022Camt053V10Namespace {
		return nil, fmt.Errorf("%w: unexpected XML namespace %q (expected %q)",
			ErrInvalidCamt053V10, rawDoc.XMLName.Space, ISO20022Camt053V10Namespace)
	}
	msgID := strings.TrimSpace(rawDoc.BkToCstmrStmt.GrpHdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing GrpHdr.MsgId", ErrInvalidCamt053V10)
	}
	creDt, err := parseRFC3339Strict(rawDoc.BkToCstmrStmt.GrpHdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
	}
	if len(rawDoc.BkToCstmrStmt.Stmt) == 0 {
		return nil, fmt.Errorf("%w: missing BkToCstmrStmt.Stmt", ErrInvalidCamt053V10)
	}

	rs := rawDoc.BkToCstmrStmt.Stmt[0]
	stmtID := strings.TrimSpace(rs.Id)
	if stmtID == "" {
		return nil, fmt.Errorf("%w: missing Stmt.Id", ErrInvalidCamt053V10)
	}

	var seqNum int64
	if strings.TrimSpace(rs.ElctrncSeqNb) != "" {
		seqNum, err = strconv.ParseInt(strings.TrimSpace(rs.ElctrncSeqNb), 10, 64)
		if err != nil || seqNum <= 0 {
			return nil, fmt.Errorf("%w: invalid Stmt.ElctrncSeqNb %q", ErrInvalidCamt053V10, rs.ElctrncSeqNb)
		}
	}

	var rawOther string
	if rs.Acct.Id.Othr != nil {
		rawOther = rs.Acct.Id.Othr.Id
	}
	iban, otherID, err := validateAccountChoice(rs.Acct.Id.IBAN, rawOther, "Stmt.Acct")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
	}
	cur := strings.ToUpper(strings.TrimSpace(rs.Acct.Ccy))
	if _, err := CurrencyMinorDigits(cur); err != nil {
		return nil, fmt.Errorf("%w: Stmt.Acct.Ccy: %w", ErrInvalidCamt053V10, err)
	}

	var svcrBIC string
	if rs.Acct.Svcr != nil && strings.TrimSpace(rs.Acct.Svcr.FinInstnId.BICFI) != "" {
		svcrBIC = strings.TrimSpace(rs.Acct.Svcr.FinInstnId.BICFI)
		if err := ValidateBICFI(svcrBIC); err != nil {
			return nil, fmt.Errorf("%w: Stmt.Acct.Svcr.BICFI: %w", ErrInvalidCamt053V10, err)
		}
	}

	var frDt, toDt time.Time
	if rs.FrToDt != nil {
		if strings.TrimSpace(rs.FrToDt.FrDtTm) != "" {
			frDt, err = parseRFC3339Strict(rs.FrToDt.FrDtTm, "Stmt.FrToDt.FrDtTm")
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
			}
		}
		if strings.TrimSpace(rs.FrToDt.ToDtTm) != "" {
			toDt, err = parseRFC3339Strict(rs.FrToDt.ToDtTm, "Stmt.FrToDt.ToDtTm")
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
			}
		}
	}

	var (
		balances                []Camt053V10Balance
		opBal                   Camt053V10Balance
		clBal                   Camt053V10Balance
		itavPtr                 *Camt053V10Balance
		hasOPBD, hasCLBD        bool
	)
	for bIdx, b := range rs.Bal {
		code := strings.ToUpper(strings.TrimSpace(b.Tp.CdOrPrtry.Cd))
		if code == "" {
			code = strings.ToUpper(strings.TrimSpace(b.Tp.CdOrPrtry.Prtry))
		}
		if code == "" {
			return nil, fmt.Errorf("%w: Bal[%d] missing balance type code", ErrInvalidCamt053V10, bIdx)
		}
		bCur := strings.ToUpper(strings.TrimSpace(b.Amt.Ccy))
		if bCur != cur {
			return nil, fmt.Errorf("%w: Bal[%d] currency %s != statement currency %s", ErrInvalidCamt053V10, bIdx, bCur, cur)
		}
		amtMinor, err := parseNonNegativeMinorAmountExactScale(b.Amt.Value, cur, fmt.Sprintf("Bal[%d].Amt", bIdx))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
		}
		ind := strings.ToUpper(strings.TrimSpace(b.CdtDbtInd))
		if ind != "CRDT" && ind != "DBIT" {
			return nil, fmt.Errorf("%w: Bal[%d] invalid CdtDbtInd %q", ErrInvalidCamt053V10, bIdx, b.CdtDbtInd)
		}
		signed := amtMinor
		if ind == "DBIT" && amtMinor > 0 {
			signed = -amtMinor
		}
		dt, err := parseISO20022DateOrTime(b.Dt)
		if err != nil {
			return nil, fmt.Errorf("%w: Bal[%d].Dt: %v", ErrInvalidCamt053V10, bIdx, err)
		}
		parsedBal := Camt053V10Balance{
			TypeCode:          code,
			Currency:          cur,
			AmountMinor:       amtMinor,
			CreditDebitInd:    ind,
			SignedAmountMinor: signed,
			Date:              dt,
		}
		balances = append(balances, parsedBal)
		switch code {
		case "OPBD":
			hasOPBD = true
			opBal = parsedBal
		case "CLBD":
			hasCLBD = true
			clBal = parsedBal
		case "ITAV":
			cp := parsedBal
			itavPtr = &cp
		}
	}
	if !hasOPBD || !hasCLBD {
		return nil, fmt.Errorf("%w: Stmt requires both OPBD and CLBD balances", ErrInvalidCamt053V10)
	}

	entries := make([]Camt053V10Entry, 0, len(rs.Ntry))
	var totCredits, totDebits int64
	for eIdx, n := range rs.Ntry {
		eCur := strings.ToUpper(strings.TrimSpace(n.Amt.Ccy))
		if eCur != cur {
			return nil, fmt.Errorf("%w: Ntry[%d] currency %s != statement currency %s", ErrInvalidCamt053V10, eIdx, eCur, cur)
		}
		amtMinor, err := parseStrictMinorAmountExactScale(n.Amt.Value, cur, fmt.Sprintf("Ntry[%d].Amt", eIdx))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCamt053V10, err)
		}
		ind := strings.ToUpper(strings.TrimSpace(n.CdtDbtInd))
		if ind != "CRDT" && ind != "DBIT" {
			return nil, fmt.Errorf("%w: Ntry[%d] invalid CdtDbtInd %q", ErrInvalidCamt053V10, eIdx, n.CdtDbtInd)
		}
		signed := amtMinor
		if ind == "DBIT" {
			signed = -amtMinor
		}
		sts := strings.ToUpper(n.Sts.code())
		if sts == "" {
			sts = "BOOK"
		}
		if sts != "BOOK" && sts != "PDNG" && sts != "INFO" {
			return nil, fmt.Errorf("%w: Ntry[%d] unsupported status %q", ErrInvalidCamt053V10, eIdx, sts)
		}
		if sts == "BOOK" {
			var ok bool
			if ind == "CRDT" {
				totCredits, ok = safeAddInt64(totCredits, amtMinor)
			} else {
				totDebits, ok = safeAddInt64(totDebits, amtMinor)
			}
			if !ok {
				return nil, ErrArithmeticOverflow
			}
		}

		bookDt, err := parseISO20022DateOrTime(n.BookgDt)
		if err != nil {
			return nil, fmt.Errorf("%w: Ntry[%d].BookgDt: %v", ErrInvalidCamt053V10, eIdx, err)
		}
		valDt, err := parseISO20022DateOrTime(n.ValDt)
		if err != nil {
			return nil, fmt.Errorf("%w: Ntry[%d].ValDt: %v", ErrInvalidCamt053V10, eIdx, err)
		}

		var dom, fam, sub, prtry, bkTxCd string
		if n.BkTxCd.Domn != nil {
			dom = strings.ToUpper(strings.TrimSpace(n.BkTxCd.Domn.Cd))
			fam = strings.ToUpper(strings.TrimSpace(n.BkTxCd.Domn.Fmly.Cd))
			sub = strings.ToUpper(strings.TrimSpace(n.BkTxCd.Domn.Fmly.SubFmlyCd))
			if dom != "" && fam != "" && sub != "" {
				bkTxCd = dom + "-" + fam + "-" + sub
			}
		}
		if n.BkTxCd.Prtry != nil {
			prtry = strings.TrimSpace(n.BkTxCd.Prtry.Cd)
			if bkTxCd == "" {
				bkTxCd = prtry
			}
		}
		if bkTxCd == "" {
			return nil, fmt.Errorf("%w: Ntry[%d] missing BkTxCd", ErrInvalidCamt053V10, eIdx)
		}

		var instrID, e2e, txID, uetr, svcrRef, dbtrNm, cdtrNm, dbtrBIC, cdtrBIC, rmt string
		svcrRef = strings.TrimSpace(n.AcctSvcrRef)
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
				if rawU := strings.TrimSpace(td.Refs.UETR); rawU != "" && uetr == "" {
					if err := ValidateUETR(rawU); err != nil {
						return nil, fmt.Errorf("%w: Ntry[%d].UETR: %w", ErrInvalidCamt053V10, eIdx, err)
					}
					uetr = rawU
				}
				if svcrRef == "" && strings.TrimSpace(td.Refs.AcctSvcrRef) != "" {
					svcrRef = strings.TrimSpace(td.Refs.AcctSvcrRef)
				}
				if td.RltdPties != nil {
					if td.RltdPties.Dbtr != nil && dbtrNm == "" {
						dbtrNm = strings.TrimSpace(td.RltdPties.Dbtr.Nm)
					}
					if td.RltdPties.Cdtr != nil && cdtrNm == "" {
						cdtrNm = strings.TrimSpace(td.RltdPties.Cdtr.Nm)
					}
				}
				if td.RltdAgts != nil {
					if td.RltdAgts.DbtrAgt != nil {
						if b := strings.TrimSpace(td.RltdAgts.DbtrAgt.FinInstnId.BICFI); b != "" && dbtrBIC == "" {
							if err := ValidateBICFI(b); err != nil {
								return nil, fmt.Errorf("%w: Ntry[%d].DbtrAgt: %w", ErrInvalidCamt053V10, eIdx, err)
							}
							dbtrBIC = b
						}
					}
					if td.RltdAgts.CdtrAgt != nil {
						if b := strings.TrimSpace(td.RltdAgts.CdtrAgt.FinInstnId.BICFI); b != "" && cdtrBIC == "" {
							if err := ValidateBICFI(b); err != nil {
								return nil, fmt.Errorf("%w: Ntry[%d].CdtrAgt: %w", ErrInvalidCamt053V10, eIdx, err)
							}
							cdtrBIC = b
						}
					}
				}
				if td.RmtInf != nil && rmt == "" {
					rmt = strings.TrimSpace(td.RmtInf.Ustrd)
				}
			}
		}

		entries = append(entries, Camt053V10Entry{
			EntryRef:              strings.TrimSpace(n.NtryRef),
			Currency:              cur,
			AmountMinor:           amtMinor,
			CreditDebitInd:        ind,
			SignedAmountMinor:     signed,
			Status:                sts,
			BookingDate:           bookDt,
			ValueDate:             valDt,
			AcctSvcrRef:           svcrRef,
			BankTxCode:            bkTxCd,
			DomainCode:            dom,
			FamilyCode:            fam,
			SubFamilyCode:         sub,
			ProprietaryBankTxCode: prtry,
			InstructionID:         instrID,
			EndToEndID:            e2e,
			TxID:                  txID,
			UETR:                  uetr,
			DebtorName:            dbtrNm,
			CreditorName:          cdtrNm,
			DebtorAgentBIC:        dbtrBIC,
			CreditorAgentBIC:      cdtrBIC,
			RemittanceInfo:        rmt,
		})
	}

	netBooked, ok := safeAddInt64(totCredits, -totDebits)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	expectedCLBD, ok := safeAddInt64(opBal.SignedAmountMinor, netBooked)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if expectedCLBD != clBal.SignedAmountMinor {
		return nil, fmt.Errorf("%w: OPBD(%d) + Credits(%d) - Debits(%d) = %d != CLBD(%d)",
			ErrInvalidCamt053V10, opBal.SignedAmountMinor, totCredits, totDebits, expectedCLBD, clBal.SignedAmountMinor)
	}

	return &Camt053V10Statement{
		Namespace:               ISO20022Camt053V10Namespace,
		MessageID:               msgID,
		CreationDateTime:        creDt,
		StatementID:             stmtID,
		ElectronicSeqNumber:     seqNum,
		AccountIBAN:             iban,
		AccountOtherID:          otherID,
		AccountName:             strings.TrimSpace(rs.Acct.Nm),
		Currency:                cur,
		ServicerBIC:             svcrBIC,
		FromDateTime:            frDt,
		ToDateTime:              toDt,
		Balances:                balances,
		OpeningBalance:          opBal,
		ClosingBalance:          clBal,
		InterimAvailableBalance: itavPtr,
		TotalCreditsMinor:       totCredits,
		TotalDebitsMinor:        totDebits,
		NetBookedMinor:          netBooked,
		ConservationVerified:    true,
		Entries:                 entries,
	}, nil
}

const (
	Camt053V10StatusMatched           = "Matched"
	Camt053V10StatusUnmatchedExternal = "UnmatchedExternal"
	Camt053V10StatusUnmatchedInternal = "UnmatchedInternal"
	Camt053V10StatusAmountMismatch    = "AmountMismatch"
)

// Camt053V10ReconcileRequest configures three-way reconciliation across an ISO 20022 camt.053.001.10 statement,
// live Ledger Engine postings, and an optional CRC32C-framed durable FileJournal.
type Camt053V10ReconcileRequest struct {
	Engine    *Engine              `json:"-"`
	Journal   *FileJournal         `json:"-"`
	AccountID string               `json:"account_id"`
	From      time.Time            `json:"from,omitempty"`
	To        time.Time            `json:"to,omitempty"`
	Statement *Camt053V10Statement `json:"statement,omitempty"`
	RawXML    []byte               `json:"raw_xml,omitempty"`
}

// Camt053V10MatchedItem links a reconciled camt.053.001.10 booked entry and internal ledger posting.
type Camt053V10MatchedItem struct {
	Status           string    `json:"status"` // "Matched"
	LedgerTxID       string    `json:"ledger_tx_id"`
	StatementEntryID string    `json:"statement_entry_id"`
	MatchedReference string    `json:"matched_reference,omitempty"`
	SignedDeltaMinor int64     `json:"signed_delta_minor"`
	BankTxCode       string    `json:"bank_tx_code,omitempty"`
	LedgerTimestamp  time.Time `json:"ledger_timestamp"`
	BookingDate      time.Time `json:"booking_date,omitempty"`
}

// Camt053V10AmountMismatch reports a reference-matched item whose external statement and internal ledger amounts disagree.
type Camt053V10AmountMismatch struct {
	Status              string `json:"status"` // "AmountMismatch"
	LedgerTxID          string `json:"ledger_tx_id"`
	StatementEntryID    string `json:"statement_entry_id"`
	MatchedReference    string `json:"matched_reference"`
	InternalSignedMinor int64  `json:"internal_signed_minor"`
	ExternalSignedMinor int64  `json:"external_signed_minor"`
	DifferenceMinor     int64  `json:"difference_minor"`
}

// Camt053V10ReconcileReport summarizes three-way EOD reconciliation across camt.053.001.10, Ledger Engine, and FileJournal.
type Camt053V10ReconcileReport struct {
	StatementID                string                     `json:"statement_id"`
	MessageID                  string                     `json:"message_id"`
	AccountID                  string                     `json:"account_id"`
	Currency                   string                     `json:"currency"`
	StatementOpeningMinor      int64                      `json:"statement_opening_minor"`
	StatementClosingMinor      int64                      `json:"statement_closing_minor"`
	InternalOpeningMinor       int64                      `json:"internal_opening_minor"`
	InternalClosingMinor       int64                      `json:"internal_closing_minor"`
	Matched                    []Camt053V10MatchedItem    `json:"matched"`
	UnmatchedExternal          []Camt053V10Entry          `json:"unmatched_external"`
	UnmatchedInternal          []AccountStatementLine     `json:"unmatched_internal"`
	AmountMismatch             []Camt053V10AmountMismatch `json:"amount_mismatch"`
	IgnoredPendingCount        int                        `json:"ignored_pending_count"`
	StatementConservationOK    bool                       `json:"statement_conservation_ok"`
	JournalAttached            bool                       `json:"journal_attached"`
	JournalVerified            bool                       `json:"journal_verified"`
	JournalFrameCount          int                        `json:"journal_frame_count"`
	ReconciliationBridgeZeroOK bool                       `json:"reconciliation_bridge_zero_ok"`
	ClosingBalanceParityOK     bool                       `json:"closing_balance_parity_ok"`
	ThreeWayReconciled         bool                       `json:"three_way_reconciled"`
	AuditHashHex               string                     `json:"audit_hash_hex"`
}

func camt053V10CandidateRefs(e Camt053V10Entry) []string {
	raw := []string{e.UETR, e.EndToEndID, e.TxID, e.EntryRef, e.AcctSvcrRef, e.InstructionID}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, r := range raw {
		s := strings.TrimSpace(r)
		if s == "" {
			continue
		}
		if _, exists := seen[s]; !exists {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

func ledgerLineMatchesRef(ll AccountStatementLine, ref string) bool {
	if strings.EqualFold(strings.TrimSpace(ll.ExternalRef), ref) ||
		strings.EqualFold(strings.TrimSpace(ll.TxID), ref) {
		return true
	}
	if len(ref) >= 6 {
		if strings.Contains(ll.Memo, ref) || strings.Contains(ll.Description, ref) {
			return true
		}
	}
	return false
}

// ReconcileCamt053V10Statement performs three-way reconciliation across an ISO 20022 camt.053.001.10 statement,
// live Ledger Engine account postings, and durable CRC32C FileJournal replay frames, classifying every booked
// item into Matched, UnmatchedExternal, UnmatchedInternal, or AmountMismatch.
func ReconcileCamt053V10Statement(req Camt053V10ReconcileRequest) (*Camt053V10ReconcileReport, error) {
	accID := strings.TrimSpace(req.AccountID)
	if accID == "" {
		return nil, fmt.Errorf("%w: account_id is required for reconciliation", ErrInvalidCamt053V10)
	}

	var parsedStmt *Camt053V10Statement
	var err error
	if len(req.RawXML) > 0 {
		parsedStmt, err = ParseCamt053V10XML(req.RawXML)
		if err != nil {
			return nil, err
		}
	} else if req.Statement != nil {
		canonicalXML, mErr := MarshalCamt053V10XML(req.Statement)
		if mErr != nil {
			return nil, mErr
		}
		parsedStmt, err = ParseCamt053V10XML(canonicalXML)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, fmt.Errorf("%w: either Statement or RawXML must be provided", ErrInvalidCamt053V10)
	}

	eng := req.Engine
	jrnl := req.Journal
	if eng != nil && jrnl == nil {
		eng.mu.RLock()
		jrnl = eng.journal
		eng.mu.RUnlock()
	}
	if eng == nil && jrnl == nil {
		return nil, fmt.Errorf("%w: either Engine or Journal must be provided", ErrInvalidCamt053V10)
	}

	journalAttached := jrnl != nil
	journalVerified := false
	journalFrames := 0

	if jrnl != nil {
		journalFrames = jrnl.FrameCount()
		// Replay frames into an isolated Engine without overwriting eng's attached journal pointer.
		jrnl.mu.Lock()
		snap := make([]journalFrame, len(jrnl.frames))
		copy(snap, jrnl.frames)
		jrnl.mu.Unlock()

		replayed := NewEngine()
		for idx, fr := range snap {
			switch fr.kind {
			case journalRecordAccount:
				var sp AccountSpec
				if uErr := json.Unmarshal(fr.payload, &sp); uErr != nil {
					return nil, fmt.Errorf("%w: frame %d: %v", ErrJournalCorrupted, idx, uErr)
				}
				if rErr := replayed.registerAccountInternal(sp, false); rErr != nil {
					return nil, rErr
				}
			case journalRecordTx:
				var tx Transaction
				if uErr := json.Unmarshal(fr.payload, &tx); uErr != nil {
					return nil, fmt.Errorf("%w: frame %d: %v", ErrJournalCorrupted, idx, uErr)
				}
				wantRoot := tx.StateRoot
				gotTx, cErr := replayed.commitTransactionInternal(tx, false)
				if cErr != nil {
					return nil, cErr
				}
				if wantRoot != "" && gotTx.StateRoot != wantRoot {
					return nil, fmt.Errorf("%w: state root mismatch on replay of %q", ErrJournalCorrupted, tx.TxID)
				}
			case journalRecordReversal:
				var link reversalLinkRecord
				if uErr := json.Unmarshal(fr.payload, &link); uErr != nil {
					return nil, fmt.Errorf("%w: frame %d: %v", ErrJournalCorrupted, idx, uErr)
				}
				replayed.mu.Lock()
				replayed.reversedBy[link.OriginalTxID] = link.ReversalTxID
				if origIdx, ok := replayed.txIndexByID[link.OriginalTxID]; ok {
					replayed.committedTxs[origIdx].ReversedByTxID = link.ReversalTxID
				}
				replayed.mu.Unlock()
			default:
				return nil, fmt.Errorf("%w: unknown frame kind %q", ErrJournalCorrupted, fr.kind)
			}
		}

		if eng == nil {
			eng = replayed
			journalVerified = true
		} else {
			journalVerified = eng.Balance(accID) == replayed.Balance(accID) &&
				eng.trie.RootHash() == replayed.trie.RootHash()
		}
	}

	from := req.From
	if from.IsZero() && !parsedStmt.FromDateTime.IsZero() {
		from = parsedStmt.FromDateTime
	}
	to := req.To
	if to.IsZero() && !parsedStmt.ToDateTime.IsZero() {
		to = parsedStmt.ToDateTime
	}

	acctStmt, err := eng.AccountStatement(accID, from, to)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(acctStmt.Currency, parsedStmt.Currency) {
		return nil, fmt.Errorf("%w: account %q currency (%s) != statement currency (%s)",
			ErrCurrencyMismatch, accID, acctStmt.Currency, parsedStmt.Currency)
	}

	internalLines := acctStmt.Lines
	internalUsed := make([]bool, len(internalLines))

	var bookedExt []Camt053V10Entry
	ignoredPending := 0
	for _, e := range parsedStmt.Entries {
		if e.Status == "BOOK" {
			bookedExt = append(bookedExt, e)
		} else {
			ignoredPending++
		}
	}
	extUsed := make([]bool, len(bookedExt))

	var (
		matched           []Camt053V10MatchedItem
		unmatchedExternal []Camt053V10Entry
		unmatchedInternal []AccountStatementLine
		amountMismatches  []Camt053V10AmountMismatch
	)

	// Pass 1: Reference match (UETR -> EndToEndId -> TxId -> EntryRef -> AcctSvcrRef -> InstructionId).
	for ei, ext := range bookedExt {
		refs := camt053V10CandidateRefs(ext)
		if len(refs) == 0 {
			continue
		}
		matchedIdx := -1
		matchedRef := ""
		for _, r := range refs {
			for li, ll := range internalLines {
				if internalUsed[li] {
					continue
				}
				if ledgerLineMatchesRef(ll, r) {
					matchedIdx = li
					matchedRef = r
					break
				}
			}
			if matchedIdx >= 0 {
				break
			}
		}
		if matchedIdx < 0 {
			continue
		}
		extUsed[ei] = true
		internalUsed[matchedIdx] = true
		ll := internalLines[matchedIdx]
		if ll.SignedDeltaMinor == ext.SignedAmountMinor {
			matched = append(matched, Camt053V10MatchedItem{
				Status:           Camt053V10StatusMatched,
				LedgerTxID:       ll.TxID,
				StatementEntryID: ext.EntryRef,
				MatchedReference: matchedRef,
				SignedDeltaMinor: ll.SignedDeltaMinor,
				BankTxCode:       ext.BankTxCode,
				LedgerTimestamp:  ll.Timestamp,
				BookingDate:      ext.BookingDate,
			})
		} else {
			amountMismatches = append(amountMismatches, Camt053V10AmountMismatch{
				Status:              Camt053V10StatusAmountMismatch,
				LedgerTxID:          ll.TxID,
				StatementEntryID:    ext.EntryRef,
				MatchedReference:    matchedRef,
				InternalSignedMinor: ll.SignedDeltaMinor,
				ExternalSignedMinor: ext.SignedAmountMinor,
				DifferenceMinor:     ll.SignedDeltaMinor - ext.SignedAmountMinor,
			})
		}
	}

	// Pass 2: Deterministic FIFO match for completely unreferenced items with identical signed amount within 5 days.
	const maxSkew = 5 * 24 * time.Hour
	for ei, ext := range bookedExt {
		if extUsed[ei] || (ext.UETR != "" || ext.EndToEndID != "" || ext.TxID != "") {
			continue
		}
		for li, ll := range internalLines {
			if internalUsed[li] || ll.ExternalRef != "" || ll.SignedDeltaMinor != ext.SignedAmountMinor {
				continue
			}
			if !ext.BookingDate.IsZero() && !ll.Timestamp.IsZero() {
				d := ext.BookingDate.Sub(ll.Timestamp)
				if d < 0 {
					d = -d
				}
				if d > maxSkew {
					continue
				}
			}
			extUsed[ei] = true
			internalUsed[li] = true
			matched = append(matched, Camt053V10MatchedItem{
				Status:           Camt053V10StatusMatched,
				LedgerTxID:       ll.TxID,
				StatementEntryID: ext.EntryRef,
				SignedDeltaMinor: ll.SignedDeltaMinor,
				BankTxCode:       ext.BankTxCode,
				LedgerTimestamp:  ll.Timestamp,
				BookingDate:      ext.BookingDate,
			})
			break
		}
	}

	var sumUnmatchedExt, sumUnmatchedInt, sumMismatchDiff int64
	for ei, ext := range bookedExt {
		if !extUsed[ei] {
			unmatchedExternal = append(unmatchedExternal, ext)
			sumUnmatchedExt += ext.SignedAmountMinor
		}
	}
	for li, ll := range internalLines {
		if !internalUsed[li] {
			unmatchedInternal = append(unmatchedInternal, ll)
			sumUnmatchedInt += ll.SignedDeltaMinor
		}
	}
	for _, mm := range amountMismatches {
		sumMismatchDiff += mm.DifferenceMinor
	}

	intDelta := acctStmt.ClosingBalanceMinor - acctStmt.OpeningBalanceMinor
	extDelta := parsedStmt.ClosingBalance.SignedAmountMinor - parsedStmt.OpeningBalance.SignedAmountMinor
	bridgeOK := (intDelta - extDelta) == (sumUnmatchedInt - sumUnmatchedExt + sumMismatchDiff)

	reconciledClosing := acctStmt.ClosingBalanceMinor - sumUnmatchedInt + sumUnmatchedExt - sumMismatchDiff
	closingParityOK := (acctStmt.OpeningBalanceMinor == parsedStmt.OpeningBalance.SignedAmountMinor) &&
		(reconciledClosing == parsedStmt.ClosingBalance.SignedAmountMinor)

	threeWayOK := parsedStmt.ConservationVerified &&
		bridgeOK &&
		closingParityOK &&
		len(unmatchedExternal) == 0 &&
		len(unmatchedInternal) == 0 &&
		len(amountMismatches) == 0 &&
		(!journalAttached || journalVerified)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "CAMT053V10-RECON|%s|%s|%s|m=%d|ue=%d|ui=%d|mm=%d|cl=%d|ok=%t",
		parsedStmt.StatementID, accID, parsedStmt.Currency,
		len(matched), len(unmatchedExternal), len(unmatchedInternal), len(amountMismatches),
		parsedStmt.ClosingBalance.SignedAmountMinor, threeWayOK)

	return &Camt053V10ReconcileReport{
		StatementID:                parsedStmt.StatementID,
		MessageID:                  parsedStmt.MessageID,
		AccountID:                  accID,
		Currency:                   parsedStmt.Currency,
		StatementOpeningMinor:      parsedStmt.OpeningBalance.SignedAmountMinor,
		StatementClosingMinor:      parsedStmt.ClosingBalance.SignedAmountMinor,
		InternalOpeningMinor:       acctStmt.OpeningBalanceMinor,
		InternalClosingMinor:       acctStmt.ClosingBalanceMinor,
		Matched:                    matched,
		UnmatchedExternal:          unmatchedExternal,
		UnmatchedInternal:          unmatchedInternal,
		AmountMismatch:             amountMismatches,
		IgnoredPendingCount:        ignoredPending,
		StatementConservationOK:    parsedStmt.ConservationVerified,
		JournalAttached:            journalAttached,
		JournalVerified:            journalVerified,
		JournalFrameCount:          journalFrames,
		ReconciliationBridgeZeroOK: bridgeOK,
		ClosingBalanceParityOK:     closingParityOK,
		ThreeWayReconciled:         threeWayOK,
		AuditHashHex:               hex.EncodeToString(h.Sum(nil)),
	}, nil
}
