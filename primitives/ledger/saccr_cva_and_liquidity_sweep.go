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

// ============================================================================
// 1. Constants, Account IDs & Error Sentinels (v0.8.0)
// ============================================================================

const (
	// Basel III CRE52 SA-CCR Asset Classes.
	SACCRClassIR     = "IR"
	SACCRClassFX     = "FX"
	SACCRClassCredit = "CREDIT"

	// Basel III CRE52 SA-CCR Credit Rating & Index Buckets.
	SACCRRatingAAAAA   = "AAA_AA"
	SACCRRatingA       = "A"
	SACCRRatingBBB     = "BBB"
	SACCRRatingBB      = "BB"
	SACCRRatingBCCC    = "B_CCC"
	SACCRRatingIndexIG = "INDEX_IG"
	SACCRRatingIndexSG = "INDEX_SG"

	// Basel III CRE52 SA-CCR Regulatory Calibration Constants (in basis points / scaled integers).
	SACCRYearScale              int64 = 10_000 // 10_000 == 1.0000 year (basis-years; e.g. 5_000 == 0.5Y, 50_000 == 5.0Y)
	SACCRMinTenorYearsScaled    int64 = 400    // 10 business days / 250 == 0.0400 years
	SACCRAlphaBps               int64 = 14_000 // 1.4000x regulatory alpha multiplier
	SACCRPFEFloorBps            int64 = 500    // 5.00% floor on negative-MtM / over-collateralization PFE multiplier
	SACCRSupervisoryFactorIRBps int64 = 50     // 0.50% (50 bps) supervisory factor for Interest Rate derivatives
	SACCRSupervisoryFactorFXBps int64 = 400    // 4.00% (400 bps) supervisory factor for Foreign Exchange derivatives
	SACCRPillar1CapRatioBps     int64 = 800    // 8.00% (800 bps) Basel III Pillar 1 minimum capital ratio
	SACCRDefaultMPORDays        int64 = 10     // 10 business days standard bilateral OTC CSA Margin Period of Risk

	// Basel III MAR50 Basic CVA (BA-CVA) Calibration Constants.
	BACVARhoBps            int64 = 5_000 // 0.50 supervisory systematic counterparty correlation
	BACVADiscountScalarBps int64 = 6_500 // 0.65 DS_BA_CVA supervisory discount scalar
	BACVABetaBps           int64 = 2_500 // 0.25 beta weight on K_reduced in full hedged BA-CVA
	CVAHedgeSingleName           = "SINGLE_NAME"
	CVAHedgeIndex                = "INDEX"

	// ISO 20022 camt.052.001.08 BankToCustomerAccountReportV08 XML Namespace & Balance Codes.
	ISO20022Camt052Namespace    = "urn:iso:std:iso:20022:tech:xsd:camt.052.001.08"
	Camt052BalOpeningBooked     = "OPBD"
	Camt052BalInterimBooked     = "ITBD"
	Camt052BalInterimAvailable  = "ITAV"
	Camt052BalExpected          = "XPCD"

	// Automated Intraday Nostro Target-Band Liquidity Sweep Actions.
	LiquiditySweepActionExcessToFacility        = "SWEEP_EXCESS_TO_FACILITY"
	LiquiditySweepActionDrawDeficitFromFacility = "DRAW_DEFICIT_FROM_FACILITY"
	LiquiditySweepActionWithinTargetBand        = "WITHIN_TARGET_BAND"
)

var (
	// ErrInvalidSACCRRequest indicates malformed trades, asset classes, rating buckets, tenors, deltas, or collateral inputs in SA-CCR.
	ErrInvalidSACCRRequest = errors.New("ledger: invalid Basel III SA-CCR calculation request")
	// ErrInvalidBACVARequest indicates malformed counterparty netting sets, risk weights, maturities, or CVA hedges in BA-CVA.
	ErrInvalidBACVARequest = errors.New("ledger: invalid Basel III BA-CVA capital calculation request")
	// ErrInvalidLiquiditySweepPolicy indicates malformed band thresholds, increment, BICs, currency, or account IDs on LiquiditySweepPolicy.
	ErrInvalidLiquiditySweepPolicy = errors.New("ledger: invalid intraday liquidity sweep policy")
	// ErrLiquiditySweepPolicyNotFound indicates no LiquiditySweepPolicy has been configured on FXTreasuryDesk for the currency.
	ErrLiquiditySweepPolicyNotFound = errors.New("ledger: intraday liquidity sweep policy not configured for currency")
	// ErrLiquiditySweepConflict indicates a SweepID was reused with mutated sweep execution parameters.
	ErrLiquiditySweepConflict = errors.New("ledger: intraday liquidity sweep ID reused with conflicting parameters")
	// ErrInsufficientFacilityLiquidity indicates central-bank reserve facility liquidity is insufficient and intraday repo is disabled or capped.
	ErrInsufficientFacilityLiquidity = errors.New("ledger: insufficient central bank facility liquidity for Nostro deficit draw")
)

// FXCentralBankFacilityAccountID returns the dedicated central-bank reserve facility asset account ID
// (`fx:<ccy>:asset:central_bank_facility`).
func FXCentralBankFacilityAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":asset:central_bank_facility"
}

// FXIntradayRepoLiabilityAccountID returns the dedicated central-bank intraday repo facility liability account ID
// (`fx:<ccy>:liability:intraday_repo_facility`).
func FXIntradayRepoLiabilityAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":liability:intraday_repo_facility"
}

var (
	saccrBigZero = big.NewInt(0)
	saccrBig6    = big.NewInt(6)
	saccrBig10   = big.NewInt(10)
	saccrBig14   = big.NewInt(14)
	saccrBig20   = big.NewInt(20)
	saccrBig1e4  = big.NewInt(10_000)
	saccrBig1e6  = big.NewInt(1_000_000)
	saccrBig1e8  = big.NewInt(100_000_000)
	saccrBig1e12 = big.NewInt(1_000_000_000_000)
	saccrBig1e16 = new(big.Int).Mul(big.NewInt(10_000), big.NewInt(1_000_000_000_000))
	saccrBig1e24 = new(big.Int).Mul(big.NewInt(1_000_000_000_000), big.NewInt(1_000_000_000_000))
	saccrBig1e30 = new(big.Int).Mul(saccrBig1e24, big.NewInt(1_000_000))
	saccrBig1e40 = new(big.Int).Mul(saccrBig1e24, saccrBig1e16)
	saccrMaxExpX = big.NewRat(60, 1)
)

// expNegRatScaled24 evaluates exp(-x) * 10^24 for exact rational x >= 0 using pure math/big.Int
// binary range reduction (x = 2^k * u with 0 <= u <= 1/2) and a 30-digit fixed-point Taylor series,
// eliminating all binary float64 platform drift.
func expNegRatScaled24(x *big.Rat) *big.Int {
	if x == nil || x.Sign() <= 0 {
		return new(big.Int).Set(saccrBig1e24)
	}
	if x.Cmp(saccrMaxExpX) >= 0 {
		return big.NewInt(0)
	}

	uNum := new(big.Int).Set(x.Num())
	uDen := new(big.Int).Set(x.Denom())
	halvings := 0
	twoUNum := new(big.Int).Lsh(uNum, 1)
	for twoUNum.Cmp(uDen) > 0 {
		uDen.Lsh(uDen, 1)
		halvings++
	}

	// Fixed-point representation of u in [0, 1/2] at 10^30 scale.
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
		if n%2 == 1 {
			sum30.Sub(sum30, term30)
		} else {
			sum30.Add(sum30, term30)
		}
	}
	if sum30.Sign() < 0 {
		sum30.SetInt64(0)
	}

	for i := 0; i < halvings; i++ {
		sum30.Mul(sum30, sum30)
		sum30.Quo(sum30, saccrBig1e30)
	}

	return RoundBigQuoRem(sum30, saccrBig1e6, RoundHalfEven)
}

// computeSupervisoryDurationScaled12 computes Basel III CRE52.34 supervisory duration:
//
//	SD = (exp(-0.05 * S) - exp(-0.05 * E)) / 0.05
//
// scaled by 10^12 using conservative ceiling rounding, where startScaled and endScaled are in basis-years
// (SACCRYearScale = 10_000 == 1.0000Y) and E - S is floored at 10 business days (400 basis-years = 0.04Y).
func computeSupervisoryDurationScaled12(startScaled, endScaled int64) *big.Int {
	effEnd := endScaled
	if effEnd-startScaled < SACCRMinTenorYearsScaled {
		effEnd = startScaled + SACCRMinTenorYearsScaled
	}
	// 0.05 * (yearsScaled / 10_000) == yearsScaled / 200_000
	xStart := new(big.Rat).SetFrac(big.NewInt(startScaled), big.NewInt(200_000))
	xEnd := new(big.Rat).SetFrac(big.NewInt(effEnd), big.NewInt(200_000))

	expS24 := expNegRatScaled24(xStart)
	expE24 := expNegRatScaled24(xEnd)

	diff24 := new(big.Int).Sub(expS24, expE24)
	if diff24.Sign() <= 0 {
		return big.NewInt(1)
	}
	// Divide by 0.05 (== multiply by 20), then scale from 10^24 down to 10^12 with ceiling rounding.
	num24 := new(big.Int).Mul(diff24, saccrBig20)
	return ceilDivBigPositive(num24, saccrBig1e12)
}

// computeMaturityFactorScaled12 computes Basel III CRE52.48-52 maturity factor MF scaled by 10^12:
//   - Margined: 1.5 * sqrt(MPORDays / 250)
//   - Unmargined: sqrt(min(max(M, 10d), 1Y) / 1Y)
func computeMaturityFactorScaled12(margined bool, mporDays, maturityYearsScaled int64) *big.Int {
	if margined {
		// (1.5 * sqrt(mporDays / 250) * 10^12)^2 = (9 * mporDays * 10^24) / (4 * 250) = (9 * mporDays * 10^24) / 1000
		radNum := new(big.Int).Mul(big.NewInt(9*mporDays), saccrBig1e24)
		radCeil := ceilDivBigPositive(radNum, big.NewInt(1_000))
		return ceilSqrtBigInt(radCeil)
	}
	effM := maturityYearsScaled
	if effM < SACCRMinTenorYearsScaled {
		effM = SACCRMinTenorYearsScaled
	}
	if effM > SACCRYearScale {
		effM = SACCRYearScale
	}
	if effM == SACCRYearScale {
		return new(big.Int).Set(saccrBig1e12)
	}
	radNum := new(big.Int).Mul(big.NewInt(effM), saccrBig1e24)
	radCeil := ceilDivBigPositive(radNum, big.NewInt(SACCRYearScale))
	return ceilSqrtBigInt(radCeil)
}

// computeSACCRMultiplierBps computes the Basel III CRE52.23 over-collateralization / negative-MtM PFE multiplier in bps:
//
//	Multiplier = min(1, Floor + (1 - Floor) * exp((V - C) / (2 * (1 - Floor) * AddOn_agg)))
//
// with Floor = 500 bps (0.05) and 1 - Floor = 9500 bps (0.95).
func computeSACCRMultiplierBps(vMinusC *big.Int, addOnAggMinor int64) int64 {
	if vMinusC.Sign() >= 0 || addOnAggMinor <= 0 {
		return 10_000
	}
	// x = -(V - C) / (2 * 0.95 * AddOn_agg) = 10 * (C - V) / (19 * AddOn_agg) > 0
	absExcess := new(big.Int).Neg(vMinusC)
	xNum := new(big.Int).Mul(absExcess, saccrBig10)
	xDen := new(big.Int).Mul(big.NewInt(19), big.NewInt(addOnAggMinor))
	xRat := new(big.Rat).SetFrac(xNum, xDen)

	exp24 := expNegRatScaled24(xRat)
	if exp24.Sign() <= 0 {
		return SACCRPFEFloorBps
	}
	// multBps = 500 + ceil((9500 * exp24) / 10^24), clamped to [500, 10_000]
	scaledTerm := ceilDivBigPositive(new(big.Int).Mul(big.NewInt(10_000-SACCRPFEFloorBps), exp24), saccrBig1e24)
	multBps := SACCRPFEFloorBps + scaledTerm.Int64()
	if multBps > 10_000 {
		multBps = 10_000
	}
	if multBps < SACCRPFEFloorBps {
		multBps = SACCRPFEFloorBps
	}
	return multBps
}

// ============================================================================
// 2. Capability 1A — Basel III CRE52 SA-CCR Netting-Set Capital Engine
// ============================================================================

// SACCRTrade represents a derivative contract inside a bilateral netting set for Basel III CRE52 SA-CCR.
type SACCRTrade struct {
	TradeID                string `json:"trade_id"`
	AssetClass             string `json:"asset_class"`                        // "IR", "FX", or "CREDIT"
	HedgingSet             string `json:"hedging_set"`                        // e.g. "USD", "EURUSD", "CDX_IG"
	CreditEntity           string `json:"credit_entity,omitempty"`            // reference entity/index name for CREDIT
	RatingBucket           string `json:"rating_bucket,omitempty"`            // "AAA_AA", "A", "BBB", "BB", "B_CCC", "INDEX_IG", "INDEX_SG"
	AdjustedNotionalMinor  int64  `json:"adjusted_notional_minor"`            // > 0 in BaseCurrency minor units
	MtMMinor               int64  `json:"mtm_minor"`                          // signed mark-to-market in BaseCurrency minor units
	DeltaSignBps           int64  `json:"delta_sign_bps"`                     // supervisory delta in [-10_000, +10_000] bps (non-zero)
	StartYearsScaled       int64  `json:"start_years_scaled,omitempty"`       // S_i in basis-years (10_000 == 1.0Y)
	EndYearsScaled         int64  `json:"end_years_scaled"`                   // E_i in basis-years (10_000 == 1.0Y, > 0)
	MaturityYearsScaled    int64  `json:"maturity_years_scaled,omitempty"`    // optional M_i override (defaults to EndYearsScaled)
	SoldOptionPremiumMinor int64  `json:"sold_option_premium_minor,omitempty"`
}

// SACCRNettingSetRequest specifies trades, margining/CSA terms, UMR NICA collateral, and counterparty RW for SA-CCR.
type SACCRNettingSetRequest struct {
	NettingSetID                      string       `json:"netting_set_id,omitempty"`
	CounterpartyID                    string       `json:"counterparty_id,omitempty"`
	BaseCurrency                      string       `json:"base_currency"`
	Margined                          bool         `json:"margined"`
	MPORDays                          int64        `json:"mpor_days,omitempty"` // defaults to 10 when Margined == true
	ThresholdMinor                    int64        `json:"threshold_minor,omitempty"`
	MinimumTransferAmountMinor        int64        `json:"minimum_transfer_amount_minor,omitempty"`
	NetHaircutAdjustedCollateralMinor int64        `json:"net_haircut_adjusted_collateral_minor,omitempty"` // C
	SegregatedHeldIMMinor             int64        `json:"segregated_held_im_minor,omitempty"`
	SegregatedPostedIMMinor           int64        `json:"segregated_posted_im_minor,omitempty"`
	NICAMinor                         int64        `json:"nica_minor,omitempty"` // explicit override; else SegregatedHeldIM - SegregatedPostedIM
	CounterpartyRiskWeightBps         int64        `json:"counterparty_risk_weight_bps,omitempty"` // defaults to 10_000 (100%) unless ZeroRiskWeightSovereign
	ZeroRiskWeightSovereign           bool         `json:"zero_risk_weight_sovereign,omitempty"`
	Trades                            []SACCRTrade `json:"trades"`
}

// SACCRIRHedgingSetSummary audits the 3-bucket maturity aggregation and cross-bucket correlation for one IR currency hedging set.
type SACCRIRHedgingSetSummary struct {
	HedgingSet                  string `json:"hedging_set"`
	Bucket1EffectiveNotional    int64  `json:"bucket1_effective_notional_minor"` // < 1Y
	Bucket2EffectiveNotional    int64  `json:"bucket2_effective_notional_minor"` // 1Y..5Y
	Bucket3EffectiveNotional    int64  `json:"bucket3_effective_notional_minor"` // > 5Y
	CorrelatedEffectiveNotional int64  `json:"correlated_effective_notional_minor"`
	SupervisoryFactorBps        int64  `json:"supervisory_factor_bps"`
	AddOnMinor                  int64  `json:"addon_minor"`
}

// SACCRFXHedgingSetSummary audits the net effective notional and add-on for one FX currency-pair hedging set.
type SACCRFXHedgingSetSummary struct {
	HedgingSet              string `json:"hedging_set"`
	NetEffectiveNotional    int64  `json:"net_effective_notional_minor"`
	SupervisoryFactorBps    int64  `json:"supervisory_factor_bps"`
	AddOnMinor              int64  `json:"addon_minor"`
}

// SACCRCreditEntitySummary audits the entity-level add-on and systematic correlation for one Credit entity/index.
type SACCRCreditEntitySummary struct {
	CreditEntity            string `json:"credit_entity"`
	RatingBucket            string `json:"rating_bucket"`
	IsIndex                 bool   `json:"is_index"`
	SupervisoryFactorBps    int64  `json:"supervisory_factor_bps"`
	CorrelationRhoBps       int64  `json:"correlation_rho_bps"`
	SignedEntityAddOnMinor  int64  `json:"signed_entity_addon_minor"`
}

// SACCRNettingSetResult reports Basel III CRE52 RC, AddOn, Multiplier, PFE, EAD, CCR RWA, and Pillar 1 Capital.
type SACCRNettingSetResult struct {
	NettingSetID                      string                     `json:"netting_set_id"`
	CounterpartyID                    string                     `json:"counterparty_id,omitempty"`
	BaseCurrency                      string                     `json:"base_currency"`
	Margined                          bool                       `json:"margined"`
	MPORDays                          int64                      `json:"mpor_days"`
	TradeCount                        int                        `json:"trade_count"`
	NotionalWeightedMaturityScaled    int64                      `json:"notional_weighted_maturity_scaled"`
	GrossMtMMinor                     int64                      `json:"gross_mtm_minor"`
	NetHaircutAdjustedCollateralMinor int64                      `json:"net_haircut_adjusted_collateral_minor"`
	ThresholdMinor                    int64                      `json:"threshold_minor"`
	MinimumTransferAmountMinor        int64                      `json:"minimum_transfer_amount_minor"`
	SegregatedHeldIMMinor             int64                      `json:"segregated_held_im_minor"`
	SegregatedPostedIMMinor           int64                      `json:"segregated_posted_im_minor"`
	NICAMinor                         int64                      `json:"nica_minor"`
	TotalSoldOptionPremiumMinor       int64                      `json:"total_sold_option_premium_minor"`
	ReplacementCostMinor              int64                      `json:"replacement_cost_minor"`
	IRAddOnMinor                      int64                      `json:"ir_addon_minor"`
	FXAddOnMinor                      int64                      `json:"fx_addon_minor"`
	CreditAddOnMinor                  int64                      `json:"credit_addon_minor"`
	IRHedgingSets                     []SACCRIRHedgingSetSummary `json:"ir_hedging_sets,omitempty"`
	FXHedgingSets                     []SACCRFXHedgingSetSummary `json:"fx_hedging_sets,omitempty"`
	CreditEntities                    []SACCRCreditEntitySummary `json:"credit_entities,omitempty"`
	AggregateAddOnMinor               int64                      `json:"aggregate_addon_minor"`
	MultiplierBps                     int64                      `json:"multiplier_bps"`
	PFEMinor                          int64                      `json:"pfe_minor"`
	AlphaBps                          int64                      `json:"alpha_bps"`
	EADMinor                          int64                      `json:"ead_minor"`
	CounterpartyRiskWeightBps         int64                      `json:"counterparty_risk_weight_bps"`
	CCR_RWAMinor                      int64                      `json:"ccr_rwa_minor"`
	Pillar1CapitalMinor               int64                      `json:"pillar1_capital_minor"`
	AuditHashHex                      string                     `json:"audit_hash_hex"`
}

func resolveCreditRatingParams(bucket string) (sfBps int64, rhoBps int64, isIndex bool, err error) {
	switch bucket {
	case SACCRRatingAAAAA:
		return 38, 5_000, false, nil
	case SACCRRatingA:
		return 42, 5_000, false, nil
	case SACCRRatingBBB:
		return 54, 5_000, false, nil
	case SACCRRatingBB:
		return 106, 5_000, false, nil
	case SACCRRatingBCCC:
		return 600, 5_000, false, nil
	case SACCRRatingIndexIG:
		return 38, 8_000, true, nil
	case SACCRRatingIndexSG:
		return 106, 8_000, true, nil
	default:
		return 0, 0, false, fmt.Errorf("%w: unsupported credit rating_bucket %q", ErrInvalidSACCRRequest, bucket)
	}
}

type saccrIRBucketAcc struct {
	b1Scaled12 *big.Int
	b2Scaled12 *big.Int
	b3Scaled12 *big.Int
}

type saccrCreditEntityAcc struct {
	entity      string
	rating      string
	sfBps       int64
	rhoBps      int64
	isIndex     bool
	dEffScaled12 *big.Int
}

// ComputeSACCRNettingSet executes a deterministic Basel III CRE52 SA-CCR Exposure at Default and Pillar 1 RWA calculation:
//   - Unmargined RC = max(V - C, 0); Margined RC = max(V - C, TH + MTA - NICA, 0).
//   - Asset-class AddOns across IR (3 maturity buckets <1Y, 1Y..5Y, >5Y with cross-bucket correlation [1, 0.7, 0.3]),
//     FX (per currency-pair hedging set), and Credit (single-name rho=0.50 & index rho=0.80 systematic/idiosyncratic formula).
//   - Over-collateralization / negative-MtM PFE Multiplier floored at 500 bps (5%), EAD = ceil(1.4 * (RC + PFE)),
//     CCR_RWA = ceil(EAD * RW), and Pillar1Capital = ceil(8% * CCR_RWA).
func ComputeSACCRNettingSet(req SACCRNettingSetRequest) (*SACCRNettingSetResult, error) {
	baseCur := strings.ToUpper(strings.TrimSpace(req.BaseCurrency))
	if _, err := CurrencyMinorDigits(baseCur); err != nil {
		return nil, fmt.Errorf("%w: base_currency: %w", ErrInvalidSACCRRequest, err)
	}
	if len(req.Trades) == 0 {
		return nil, fmt.Errorf("%w: trades slice must not be empty", ErrInvalidSACCRRequest)
	}
	if req.ThresholdMinor < 0 {
		return nil, fmt.Errorf("%w: threshold_minor (%d) must be >= 0", ErrInvalidSACCRRequest, req.ThresholdMinor)
	}
	if req.MinimumTransferAmountMinor < 0 {
		return nil, fmt.Errorf("%w: minimum_transfer_amount_minor (%d) must be >= 0",
			ErrInvalidSACCRRequest, req.MinimumTransferAmountMinor)
	}
	if req.SegregatedHeldIMMinor < 0 || req.SegregatedPostedIMMinor < 0 {
		return nil, fmt.Errorf("%w: segregated IM balances must be >= 0 (held=%d posted=%d)",
			ErrInvalidSACCRRequest, req.SegregatedHeldIMMinor, req.SegregatedPostedIMMinor)
	}
	if req.MPORDays < 0 {
		return nil, fmt.Errorf("%w: mpor_days (%d) must be >= 0", ErrInvalidSACCRRequest, req.MPORDays)
	}

	mporDays := req.MPORDays
	if req.Margined && mporDays == 0 {
		mporDays = SACCRDefaultMPORDays
	}
	if !req.Margined {
		mporDays = 0
	}

	rwBps := req.CounterpartyRiskWeightBps
	if rwBps < 0 {
		return nil, fmt.Errorf("%w: counterparty_risk_weight_bps (%d) must be >= 0", ErrInvalidSACCRRequest, rwBps)
	}
	if rwBps == 0 && !req.ZeroRiskWeightSovereign {
		rwBps = 10_000
	}

	nicaMinor := req.NICAMinor
	if nicaMinor == 0 && (req.SegregatedHeldIMMinor != 0 || req.SegregatedPostedIMMinor != 0) {
		var ok bool
		nicaMinor, ok = safeAddInt64(req.SegregatedHeldIMMinor, -req.SegregatedPostedIMMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
	}

	seenTrades := make(map[string]struct{}, len(req.Trades))
	irByHS := make(map[string]*saccrIRBucketAcc)
	fxByHS := make(map[string]*big.Int)
	creditByEntity := make(map[string]*saccrCreditEntityAcc)

	var grossMtM int64
	var totalSoldPremium int64
	weightedMatNum := big.NewInt(0)
	totalNotionalBig := big.NewInt(0)

	for i, tr := range req.Trades {
		tID := strings.TrimSpace(tr.TradeID)
		if tID == "" {
			return nil, fmt.Errorf("%w: trade[%d] trade_id is required", ErrInvalidSACCRRequest, i)
		}
		if _, dup := seenTrades[tID]; dup {
			return nil, fmt.Errorf("%w: duplicate trade_id %q", ErrInvalidSACCRRequest, tID)
		}
		seenTrades[tID] = struct{}{}

		ac := strings.ToUpper(strings.TrimSpace(tr.AssetClass))
		if ac != SACCRClassIR && ac != SACCRClassFX && ac != SACCRClassCredit {
			return nil, fmt.Errorf("%w: trade[%d] (%s) unsupported asset_class %q",
				ErrInvalidSACCRRequest, i, tID, tr.AssetClass)
		}
		if tr.AdjustedNotionalMinor <= 0 {
			return nil, fmt.Errorf("%w: trade[%d] (%s) adjusted_notional_minor (%d) must be > 0",
				ErrInvalidSACCRRequest, i, tID, tr.AdjustedNotionalMinor)
		}
		if tr.DeltaSignBps == 0 || tr.DeltaSignBps < -10_000 || tr.DeltaSignBps > 10_000 {
			return nil, fmt.Errorf("%w: trade[%d] (%s) delta_sign_bps (%d) must be non-zero within [-10000, 10000]",
				ErrInvalidSACCRRequest, i, tID, tr.DeltaSignBps)
		}
		if tr.StartYearsScaled < 0 || tr.EndYearsScaled <= 0 || tr.EndYearsScaled < tr.StartYearsScaled {
			return nil, fmt.Errorf("%w: trade[%d] (%s) invalid tenor [start=%d, end=%d]",
				ErrInvalidSACCRRequest, i, tID, tr.StartYearsScaled, tr.EndYearsScaled)
		}
		matScaled := tr.MaturityYearsScaled
		if matScaled == 0 {
			matScaled = tr.EndYearsScaled
		}
		if matScaled <= 0 || matScaled > tr.EndYearsScaled {
			return nil, fmt.Errorf("%w: trade[%d] (%s) maturity_years_scaled (%d) must be in (0, %d]",
				ErrInvalidSACCRRequest, i, tID, matScaled, tr.EndYearsScaled)
		}
		if tr.SoldOptionPremiumMinor < 0 {
			return nil, fmt.Errorf("%w: trade[%d] (%s) sold_option_premium_minor (%d) must be >= 0",
				ErrInvalidSACCRRequest, i, tID, tr.SoldOptionPremiumMinor)
		}

		var ok bool
		if grossMtM, ok = safeAddInt64(grossMtM, tr.MtMMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totalSoldPremium, ok = safeAddInt64(totalSoldPremium, tr.SoldOptionPremiumMinor); !ok {
			return nil, ErrArithmeticOverflow
		}

		notionalBig := big.NewInt(tr.AdjustedNotionalMinor)
		totalNotionalBig.Add(totalNotionalBig, notionalBig)
		weightedMatNum.Add(weightedMatNum, new(big.Int).Mul(notionalBig, big.NewInt(matScaled)))

		mfScaled12 := computeMaturityFactorScaled12(req.Margined, mporDays, matScaled)

		switch ac {
		case SACCRClassIR:
			hs := strings.ToUpper(strings.TrimSpace(tr.HedgingSet))
			if hs == "" {
				return nil, fmt.Errorf("%w: trade[%d] (%s) IR hedging_set is required", ErrInvalidSACCRRequest, i, tID)
			}
			sdScaled12 := computeSupervisoryDurationScaled12(tr.StartYearsScaled, tr.EndYearsScaled)
			// dEffScaled12 = deltaBps * notional * sdScaled12 * mfScaled12 / (10_000 * 10^12)
			num := new(big.Int).Mul(big.NewInt(tr.DeltaSignBps), notionalBig)
			num.Mul(num, sdScaled12)
			num.Mul(num, mfScaled12)
			dEffScaled12 := RoundBigQuoRem(num, saccrBig1e16, RoundHalfEven)

			acc := irByHS[hs]
			if acc == nil {
				acc = &saccrIRBucketAcc{
					b1Scaled12: big.NewInt(0),
					b2Scaled12: big.NewInt(0),
					b3Scaled12: big.NewInt(0),
				}
				irByHS[hs] = acc
			}
			switch {
			case tr.EndYearsScaled < SACCRYearScale:
				acc.b1Scaled12.Add(acc.b1Scaled12, dEffScaled12)
			case tr.EndYearsScaled <= 5*SACCRYearScale:
				acc.b2Scaled12.Add(acc.b2Scaled12, dEffScaled12)
			default:
				acc.b3Scaled12.Add(acc.b3Scaled12, dEffScaled12)
			}

		case SACCRClassFX:
			hs := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(tr.HedgingSet)), "/", "")
			if hs == "" {
				return nil, fmt.Errorf("%w: trade[%d] (%s) FX hedging_set is required", ErrInvalidSACCRRequest, i, tID)
			}
			// For FX, supervisory duration SD = 1: dEffScaled12 = deltaBps * notional * mfScaled12 / 10_000
			num := new(big.Int).Mul(big.NewInt(tr.DeltaSignBps), notionalBig)
			num.Mul(num, mfScaled12)
			dEffScaled12 := RoundBigQuoRem(num, saccrBig1e4, RoundHalfEven)

			if fxByHS[hs] == nil {
				fxByHS[hs] = big.NewInt(0)
			}
			fxByHS[hs].Add(fxByHS[hs], dEffScaled12)

		case SACCRClassCredit:
			entity := strings.ToUpper(strings.TrimSpace(tr.CreditEntity))
			if entity == "" {
				entity = strings.ToUpper(strings.TrimSpace(tr.HedgingSet))
			}
			if entity == "" {
				return nil, fmt.Errorf("%w: trade[%d] (%s) CREDIT credit_entity or hedging_set is required",
					ErrInvalidSACCRRequest, i, tID)
			}
			rating := strings.ToUpper(strings.TrimSpace(tr.RatingBucket))
			sfBps, rhoBps, isIdx, err := resolveCreditRatingParams(rating)
			if err != nil {
				return nil, fmt.Errorf("trade[%d] (%s): %w", i, tID, err)
			}

			sdScaled12 := computeSupervisoryDurationScaled12(tr.StartYearsScaled, tr.EndYearsScaled)
			num := new(big.Int).Mul(big.NewInt(tr.DeltaSignBps), notionalBig)
			num.Mul(num, sdScaled12)
			num.Mul(num, mfScaled12)
			dEffScaled12 := RoundBigQuoRem(num, saccrBig1e16, RoundHalfEven)

			acc := creditByEntity[entity]
			if acc == nil {
				acc = &saccrCreditEntityAcc{
					entity:       entity,
					rating:       rating,
					sfBps:        sfBps,
					rhoBps:       rhoBps,
					isIndex:      isIdx,
					dEffScaled12: big.NewInt(0),
				}
				creditByEntity[entity] = acc
			} else if acc.rating != rating {
				return nil, fmt.Errorf("%w: conflicting rating_bucket for credit_entity %q (%s vs %s)",
					ErrInvalidSACCRRequest, entity, acc.rating, rating)
			}
			acc.dEffScaled12.Add(acc.dEffScaled12, dEffScaled12)
		}
	}

	// 1. Replacement Cost (RC)
	vMinusCBig := new(big.Int).Sub(big.NewInt(grossMtM), big.NewInt(req.NetHaircutAdjustedCollateralMinor))
	rcBig := big.NewInt(0)
	if vMinusCBig.Sign() > 0 {
		rcBig.Set(vMinusCBig)
	}
	if req.Margined {
		// RC = max(V - C, TH + MTA - NICA, 0)
		thMtaMinusNica := new(big.Int).Add(big.NewInt(req.ThresholdMinor), big.NewInt(req.MinimumTransferAmountMinor))
		thMtaMinusNica.Sub(thMtaMinusNica, big.NewInt(nicaMinor))
		if thMtaMinusNica.Cmp(rcBig) > 0 {
			rcBig.Set(thMtaMinusNica)
		}
	}
	if !rcBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	rcMinor := rcBig.Int64()

	// 2. IR AddOn across currency hedging sets
	var irAddOnMinor int64
	var irSummaries []SACCRIRHedgingSetSummary
	if len(irByHS) > 0 {
		irKeys := make([]string, 0, len(irByHS))
		for k := range irByHS {
			irKeys = append(irKeys, k)
		}
		sort.Strings(irKeys)

		// Denom for AddOn_IR_j^2: SF_IR = 50/10_000 = 1/200 => (1/200)^2 = 1/40_000; Q25 has factor 10 * 10^24 => 400_000 * 10^24
		irAddOnVarDen := new(big.Int).Mul(big.NewInt(400_000), saccrBig1e24)
		irDhsVarDen := new(big.Int).Mul(saccrBig10, saccrBig1e24)

		for _, hs := range irKeys {
			acc := irByHS[hs]
			b1, b2, b3 := acc.b1Scaled12, acc.b2Scaled12, acc.b3Scaled12
			// Q25 = 10*(b1^2 + b2^2 + b3^2) + 14*b1*b2 + 14*b2*b3 + 6*b1*b3
			q25 := new(big.Int).Mul(saccrBig10, new(big.Int).Add(
				new(big.Int).Mul(b1, b1),
				new(big.Int).Add(new(big.Int).Mul(b2, b2), new(big.Int).Mul(b3, b3)),
			))
			q25.Add(q25, new(big.Int).Mul(saccrBig14, new(big.Int).Mul(b1, b2)))
			q25.Add(q25, new(big.Int).Mul(saccrBig14, new(big.Int).Mul(b2, b3)))
			q25.Add(q25, new(big.Int).Mul(saccrBig6, new(big.Int).Mul(b1, b3)))
			if q25.Sign() < 0 {
				q25.SetInt64(0)
			}

			dhsMinor, err := ceilSqrtRatToInt64(new(big.Rat).SetFrac(q25, irDhsVarDen))
			if err != nil {
				return nil, err
			}
			hsAddOn, err := ceilSqrtRatToInt64(new(big.Rat).SetFrac(q25, irAddOnVarDen))
			if err != nil {
				return nil, err
			}

			var ok bool
			if irAddOnMinor, ok = safeAddInt64(irAddOnMinor, hsAddOn); !ok {
				return nil, ErrArithmeticOverflow
			}
			irSummaries = append(irSummaries, SACCRIRHedgingSetSummary{
				HedgingSet:                  hs,
				Bucket1EffectiveNotional:    RoundBigQuoRem(b1, saccrBig1e12, RoundHalfEven).Int64(),
				Bucket2EffectiveNotional:    RoundBigQuoRem(b2, saccrBig1e12, RoundHalfEven).Int64(),
				Bucket3EffectiveNotional:    RoundBigQuoRem(b3, saccrBig1e12, RoundHalfEven).Int64(),
				CorrelatedEffectiveNotional: dhsMinor,
				SupervisoryFactorBps:        SACCRSupervisoryFactorIRBps,
				AddOnMinor:                  hsAddOn,
			})
		}
	}

	// 3. FX AddOn across currency-pair hedging sets
	var fxAddOnMinor int64
	var fxSummaries []SACCRFXHedgingSetSummary
	if len(fxByHS) > 0 {
		fxKeys := make([]string, 0, len(fxByHS))
		for k := range fxByHS {
			fxKeys = append(fxKeys, k)
		}
		sort.Strings(fxKeys)

		for _, hs := range fxKeys {
			dNet12 := fxByHS[hs]
			absNet12 := new(big.Int).Abs(dNet12)
			// AddOn_FX_hs = ceil(|dNet12| * 400 / (10_000 * 10^12))
			hsAddOnBig := ceilDivBigPositive(
				new(big.Int).Mul(absNet12, big.NewInt(SACCRSupervisoryFactorFXBps)),
				saccrBig1e16,
			)
			if !hsAddOnBig.IsInt64() {
				return nil, ErrArithmeticOverflow
			}
			hsAddOn := hsAddOnBig.Int64()
			var ok bool
			if fxAddOnMinor, ok = safeAddInt64(fxAddOnMinor, hsAddOn); !ok {
				return nil, ErrArithmeticOverflow
			}
			fxSummaries = append(fxSummaries, SACCRFXHedgingSetSummary{
				HedgingSet:           hs,
				NetEffectiveNotional: RoundBigQuoRem(dNet12, saccrBig1e12, RoundHalfEven).Int64(),
				SupervisoryFactorBps: SACCRSupervisoryFactorFXBps,
				AddOnMinor:           hsAddOn,
			})
		}
	}

	// 4. Credit AddOn across entities/indices with systematic & idiosyncratic decomposition
	var creditAddOnMinor int64
	var creditSummaries []SACCRCreditEntitySummary
	if len(creditByEntity) > 0 {
		cKeys := make([]string, 0, len(creditByEntity))
		for k := range creditByEntity {
			cKeys = append(cKeys, k)
		}
		sort.Strings(cKeys)

		sysSum20 := big.NewInt(0)
		idioSum40 := big.NewInt(0)

		for _, ent := range cKeys {
			acc := creditByEntity[ent]
			// addOnScaled16 = sfBps * dEffScaled12  (represents AddOn_k * 10^16)
			addOnScaled16 := new(big.Int).Mul(big.NewInt(acc.sfBps), acc.dEffScaled12)

			// Systematic: rho_k * AddOn_k => rhoBps * addOnScaled16 (scaled by 10^20)
			sysTerm20 := new(big.Int).Mul(big.NewInt(acc.rhoBps), addOnScaled16)
			sysSum20.Add(sysSum20, sysTerm20)

			// Idiosyncratic: (1 - rho_k^2) * AddOn_k^2 => (10^8 - rhoBps^2) * addOnScaled16^2 (scaled by 10^40)
			oneMinusRhoSq8 := 100_000_000 - acc.rhoBps*acc.rhoBps
			sq32 := new(big.Int).Mul(addOnScaled16, addOnScaled16)
			idioTerm40 := new(big.Int).Mul(big.NewInt(oneMinusRhoSq8), sq32)
			idioSum40.Add(idioSum40, idioTerm40)

			creditSummaries = append(creditSummaries, SACCRCreditEntitySummary{
				CreditEntity:           acc.entity,
				RatingBucket:           acc.rating,
				IsIndex:                acc.isIndex,
				SupervisoryFactorBps:   acc.sfBps,
				CorrelationRhoBps:      acc.rhoBps,
				SignedEntityAddOnMinor: RoundBigQuoRem(addOnScaled16, saccrBig1e16, RoundHalfEven).Int64(),
			})
		}

		totalCreditVar40 := new(big.Int).Mul(sysSum20, sysSum20)
		totalCreditVar40.Add(totalCreditVar40, idioSum40)
		var err error
		creditAddOnMinor, err = ceilSqrtRatToInt64(new(big.Rat).SetFrac(totalCreditVar40, saccrBig1e40))
		if err != nil {
			return nil, err
		}
	}

	// 5. Aggregate AddOn, Multiplier, PFE, EAD, CCR RWA, and Pillar 1 Capital
	aggAddOn, ok := safeAddInt64(irAddOnMinor, fxAddOnMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if aggAddOn, ok = safeAddInt64(aggAddOn, creditAddOnMinor); !ok {
		return nil, ErrArithmeticOverflow
	}

	multBps := computeSACCRMultiplierBps(vMinusCBig, aggAddOn)

	pfeBig := ceilDivBigPositive(new(big.Int).Mul(big.NewInt(multBps), big.NewInt(aggAddOn)), saccrBig1e4)
	if !pfeBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	pfeMinor := pfeBig.Int64()

	rcPlusPFE := new(big.Int).Add(big.NewInt(rcMinor), pfeBig)
	eadBig := ceilDivBigPositive(new(big.Int).Mul(big.NewInt(SACCRAlphaBps), rcPlusPFE), saccrBig1e4)
	if !eadBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	eadMinor := eadBig.Int64()

	ccrRWABig := ceilDivBigPositive(new(big.Int).Mul(eadBig, big.NewInt(rwBps)), saccrBig1e4)
	if !ccrRWABig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	ccrRWAMinor := ccrRWABig.Int64()

	pillar1Big := ceilDivBigPositive(new(big.Int).Mul(ccrRWABig, big.NewInt(SACCRPillar1CapRatioBps)), saccrBig1e4)
	if !pillar1Big.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	pillar1Minor := pillar1Big.Int64()

	weightedMatScaled := SACCRYearScale
	if totalNotionalBig.Sign() > 0 {
		wMat := RoundBigQuoRem(weightedMatNum, totalNotionalBig, RoundHalfEven).Int64()
		if wMat > weightedMatScaled {
			weightedMatScaled = wMat
		}
	}

	nsID := strings.TrimSpace(req.NettingSetID)
	if nsID == "" {
		nsID = "NS-" + strings.TrimSpace(req.CounterpartyID)
		if nsID == "NS-" {
			nsID = "NS-DEFAULT"
		}
	}

	res := &SACCRNettingSetResult{
		NettingSetID:                      nsID,
		CounterpartyID:                    strings.TrimSpace(req.CounterpartyID),
		BaseCurrency:                      baseCur,
		Margined:                          req.Margined,
		MPORDays:                          mporDays,
		TradeCount:                        len(req.Trades),
		NotionalWeightedMaturityScaled:    weightedMatScaled,
		GrossMtMMinor:                     grossMtM,
		NetHaircutAdjustedCollateralMinor: req.NetHaircutAdjustedCollateralMinor,
		ThresholdMinor:                    req.ThresholdMinor,
		MinimumTransferAmountMinor:        req.MinimumTransferAmountMinor,
		SegregatedHeldIMMinor:             req.SegregatedHeldIMMinor,
		SegregatedPostedIMMinor:           req.SegregatedPostedIMMinor,
		NICAMinor:                         nicaMinor,
		TotalSoldOptionPremiumMinor:       totalSoldPremium,
		ReplacementCostMinor:              rcMinor,
		IRAddOnMinor:                      irAddOnMinor,
		FXAddOnMinor:                      fxAddOnMinor,
		CreditAddOnMinor:                  creditAddOnMinor,
		IRHedgingSets:                     irSummaries,
		FXHedgingSets:                     fxSummaries,
		CreditEntities:                    creditSummaries,
		AggregateAddOnMinor:               aggAddOn,
		MultiplierBps:                     multBps,
		PFEMinor:                          pfeMinor,
		AlphaBps:                          SACCRAlphaBps,
		EADMinor:                          eadMinor,
		CounterpartyRiskWeightBps:         rwBps,
		CCR_RWAMinor:                      ccrRWAMinor,
		Pillar1CapitalMinor:               pillar1Minor,
	}
	res.AuditHashHex = computeSACCRAuditHash(res)
	return res, nil
}

func computeSACCRAuditHash(r *SACCRNettingSetResult) string {
	h := sha256.New()
	fmt.Fprintf(h, "SACCR|%s|%s|%s|%t|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|",
		r.NettingSetID,
		r.CounterpartyID,
		r.BaseCurrency,
		r.Margined,
		r.MPORDays,
		r.TradeCount,
		r.GrossMtMMinor,
		r.NetHaircutAdjustedCollateralMinor,
		r.ThresholdMinor,
		r.MinimumTransferAmountMinor,
		r.NICAMinor,
		r.TotalSoldOptionPremiumMinor,
		r.ReplacementCostMinor,
		r.IRAddOnMinor,
		r.FXAddOnMinor,
		r.CreditAddOnMinor,
		r.AggregateAddOnMinor,
		r.MultiplierBps,
		r.PFEMinor,
		r.EADMinor,
		r.CounterpartyRiskWeightBps,
		r.CCR_RWAMinor,
		r.Pillar1CapitalMinor,
	)
	for _, ir := range r.IRHedgingSets {
		fmt.Fprintf(h, "IR:%s:%d:%d:%d:%d;", ir.HedgingSet, ir.Bucket1EffectiveNotional, ir.Bucket2EffectiveNotional, ir.Bucket3EffectiveNotional, ir.AddOnMinor)
	}
	for _, fx := range r.FXHedgingSets {
		fmt.Fprintf(h, "FX:%s:%d:%d;", fx.HedgingSet, fx.NetEffectiveNotional, fx.AddOnMinor)
	}
	for _, cr := range r.CreditEntities {
		fmt.Fprintf(h, "CR:%s:%s:%d;", cr.CreditEntity, cr.RatingBucket, cr.SignedEntityAddOnMinor)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ============================================================================
// 3. Capability 1B — Basel III MAR50 Basic CVA (BA-CVA) Portfolio Engine
// ============================================================================

// CVAHedge represents an eligible single-name CDS or index CDS CVA hedge under Basel III MAR50.20-26.
type CVAHedge struct {
	HedgeID                  string `json:"hedge_id"`
	HedgeType                string `json:"hedge_type"`                            // "SINGLE_NAME" or "INDEX"
	CounterpartyID           string `json:"counterparty_id,omitempty"`             // target counterparty ID for SINGLE_NAME
	NotionalMinor            int64  `json:"notional_minor"`                        // B_h > 0 in BaseCurrency minor units
	MaturityYearsScaled      int64  `json:"maturity_years_scaled"`                 // M_h > 0 in basis-years (10_000 == 1.0Y)
	SupervisoryRiskWeightBps int64  `json:"supervisory_risk_weight_bps,omitempty"` // RW_h in bps
	CorrelationBps           int64  `json:"correlation_bps,omitempty"`             // r_{hc} in bps for SINGLE_NAME (default 10_000; e.g. 8_000 affiliate, 5_000 proxy)
}

// BACVACounterpartyInput supplies one counterparty's SA-CCR netting set(s), maturity, DF override, and MAR50 CVA risk weight.
type BACVACounterpartyInput struct {
	CounterpartyID               string                   `json:"counterparty_id"`
	NettingSet                   *SACCRNettingSetResult   `json:"netting_set,omitempty"`
	NettingSets                  []*SACCRNettingSetResult `json:"netting_sets,omitempty"`
	EADMinor                     int64                    `json:"ead_minor,omitempty"`
	EffectiveMaturityYearsScaled int64                    `json:"effective_maturity_years_scaled,omitempty"` // defaults to NettingSet maturity (floored at 1Y = 10_000)
	SupervisoryDFBpsOverride     int64                    `json:"supervisory_df_bps_override,omitempty"`     // optional override; else MAR50 (1 - exp(-0.05*M))/(0.05*M)
	SupervisoryRiskWeightBps     int64                    `json:"supervisory_risk_weight_bps,omitempty"`     // MAR50 RW_c in bps
	Sector                       string                   `json:"sector,omitempty"`                          // optional lookup: "SOVEREIGN", "FINANCIAL", "CORPORATE"
	Rating                       string                   `json:"rating,omitempty"`                          // optional lookup: "IG" or "HY"
}

// BACVACapitalRequest aggregates N counterparty SA-CCR exposures and optional CVA CDS hedges for ComputeBACVACapital.
type BACVACapitalRequest struct {
	PortfolioID    string                   `json:"portfolio_id,omitempty"`
	BaseCurrency   string                   `json:"base_currency"`
	Counterparties []BACVACounterpartyInput `json:"counterparties"`
	Hedges         []CVAHedge               `json:"hedges,omitempty"`
}

// BACVACounterpartySummary audits stand-alone SCVA_c, single-name hedge offset, and CCR RWA/Capital for one counterparty.
type BACVACounterpartySummary struct {
	CounterpartyID               string `json:"counterparty_id"`
	EADMinor                     int64  `json:"ead_minor"`
	EffectiveMaturityYearsScaled int64  `json:"effective_maturity_years_scaled"`
	SupervisoryDFBps             int64  `json:"supervisory_df_bps"`
	SupervisoryRiskWeightBps     int64  `json:"supervisory_risk_weight_bps"`
	SCVAMinor                    int64  `json:"scva_minor"`
	SingleNameHedgeOffsetMinor   int64  `json:"single_name_hedge_offset_minor"`
	NetSCVAMinor                 int64  `json:"net_scva_minor"`
	CCR_RWAMinor                 int64  `json:"ccr_rwa_minor"`
	CCRPillar1CapitalMinor       int64  `json:"ccr_pillar1_capital_minor"`
}

// BACVACapitalResult reports Basel III MAR50 Reduced & Hedged BA-CVA Capital, CVA RWA, and Combined CCR + CVA Capital.
type BACVACapitalResult struct {
	PortfolioID                 string                     `json:"portfolio_id"`
	BaseCurrency                string                     `json:"base_currency"`
	CounterpartySummaries       []BACVACounterpartySummary `json:"counterparty_summaries"`
	RhoBps                      int64                      `json:"rho_bps"`
	DiscountScalarBps           int64                      `json:"discount_scalar_bps"`
	BetaBps                     int64                      `json:"beta_bps"`
	TotalSCVAMinor              int64                      `json:"total_scva_minor"`
	IndexHedgeOffsetMinor       int64                      `json:"index_hedge_offset_minor"`
	KReducedMinor               int64                      `json:"k_reduced_minor"`
	KHedgedMinor                int64                      `json:"k_hedged_minor"`
	KFullMinor                  int64                      `json:"k_full_minor"`
	Hedged                      bool                       `json:"hedged"`
	CVACapitalChargeMinor       int64                      `json:"cva_capital_charge_minor"`
	CVARWAMinor                 int64                      `json:"cvarwa_minor"`
	TotalCCRRWAMinor            int64                      `json:"total_ccr_rwa_minor"`
	TotalCCRPillar1CapitalMinor int64                      `json:"total_ccr_pillar1_capital_minor"`
	TotalRWAMinor               int64                      `json:"total_rwa_minor"`
	TotalCCRandCVACapitalMinor  int64                      `json:"total_ccr_and_cva_capital_minor"`
	AuditHashHex                string                     `json:"audit_hash_hex"`
}

func resolveBACVARiskWeightBps(explicitBps int64, sector, rating string) (int64, error) {
	if explicitBps < 0 {
		return 0, fmt.Errorf("%w: supervisory_risk_weight_bps (%d) must be > 0", ErrInvalidBACVARequest, explicitBps)
	}
	if explicitBps > 0 {
		return explicitBps, nil
	}
	sec := strings.ToUpper(strings.TrimSpace(sector))
	rat := strings.ToUpper(strings.TrimSpace(rating))
	isHY := rat == "HY" || rat == "SG" || rat == "BB" || rat == "B_CCC"
	switch sec {
	case "SOVEREIGN", "CENTRAL_BANK":
		if isHY {
			return 200, nil // 2.0%
		}
		return 50, nil // 0.5%
	case "FINANCIAL", "BANK":
		if isHY {
			return 1_200, nil // 12.0%
		}
		return 500, nil // 5.0%
	case "CORPORATE", "":
		if isHY {
			return 700, nil // 7.0%
		}
		return 300, nil // 3.0%
	default:
		return 0, fmt.Errorf("%w: unsupported BA-CVA sector %q", ErrInvalidBACVARequest, sector)
	}
}

func computeBACVAMaturityTimesDFScaled12(matYearsScaled, dfOverrideBps int64) (mTimesDFScaled12 *big.Int, dfBps int64) {
	if dfOverrideBps > 0 {
		// (matYearsScaled / 10_000) * (dfOverrideBps / 10_000) * 10^12 = matYearsScaled * dfOverrideBps * 10^4
		mTimesDF := new(big.Int).Mul(big.NewInt(matYearsScaled), big.NewInt(dfOverrideBps))
		mTimesDF.Mul(mTimesDF, saccrBig1e4)
		return mTimesDF, dfOverrideBps
	}
	// MAR50.16: M * DF = M * ((1 - exp(-0.05*M)) / (0.05*M)) = (1 - exp(-0.05*M)) / 0.05
	mTimesDF := computeSupervisoryDurationScaled12(0, matYearsScaled)
	// Report DF in bps: DF = (M * DF) / M => dfBps = round((mTimesDF * 10^8) / (matYearsScaled * 10^12)) = round(mTimesDF / (matYearsScaled * 10^4))
	dfDen := new(big.Int).Mul(big.NewInt(matYearsScaled), saccrBig1e4)
	dfBps = RoundBigQuoRem(new(big.Int).Mul(mTimesDF, saccrBig1e4), dfDen, RoundHalfEven).Int64()
	if dfBps > 10_000 {
		dfBps = 10_000
	}
	return mTimesDF, dfBps
}

// ComputeBACVACapital computes Basel III MAR50 Basic CVA (Reduced and Full/Hedged) regulatory capital:
//   - SCVA_c = (1 / alpha) * RW_c * sum_{NS in c} (M_NS * EAD_NS * DF_NS) with alpha = 1.4.
//   - K_reduced = sqrt((rho * sum_c SCVA_c)^2 + (1 - rho^2) * sum_c SCVA_c^2) with rho = 0.50 (5000 bps).
//   - When eligible single-name / index CDS CVA hedges are provided:
//     K_hedged = sqrt((rho * sum_c (SCVA_c - SNH_c) - IH)^2 + (1 - rho^2) * sum_c (SCVA_c - SNH_c)^2 + sum_c HMA_c)
//     and K_full = 0.25 * K_reduced + 0.75 * K_hedged; otherwise K_full = K_reduced.
//   - CVACapitalCharge = ceil(0.65 * K_full), CVARWA = ceil(12.5 * CVACapitalCharge),
//     and TotalCCRandCVACapitalMinor = TotalCCRPillar1Capital + CVACapitalCharge.
func ComputeBACVACapital(req BACVACapitalRequest) (*BACVACapitalResult, error) {
	baseCur := strings.ToUpper(strings.TrimSpace(req.BaseCurrency))
	if _, err := CurrencyMinorDigits(baseCur); err != nil {
		return nil, fmt.Errorf("%w: base_currency: %w", ErrInvalidBACVARequest, err)
	}
	if len(req.Counterparties) == 0 {
		return nil, fmt.Errorf("%w: counterparties slice must not be empty", ErrInvalidBACVARequest)
	}

	type cptyAcc struct {
		id          string
		eadMinor    int64
		matScaled   int64
		dfBps       int64
		rwBps       int64
		ccrRWA      int64
		ccrPillar1  int64
		scvaRat     *big.Rat
		snhRat      *big.Rat
		hmaRat      *big.Rat
	}

	cptyIndex := make(map[string]int, len(req.Counterparties))
	cptys := make([]cptyAcc, 0, len(req.Counterparties))
	var totalCCRRWA, totalCCRPillar1 int64

	// Denominator for SCVA_c: (1 / 1.4) * (RW_c / 10_000) * EAD * (mTimesDFScaled12 / 10^12)
	// == (5 * RW_c * EAD * mTimesDFScaled12) / (7 * 10^16)
	scvaDen := new(big.Int).Mul(big.NewInt(7), saccrBig1e16)

	for i, in := range req.Counterparties {
		cID := strings.TrimSpace(in.CounterpartyID)
		var nsList []*SACCRNettingSetResult
		if in.NettingSet != nil {
			nsList = append(nsList, in.NettingSet)
		}
		for _, ns := range in.NettingSets {
			if ns != nil {
				nsList = append(nsList, ns)
			}
		}
		if cID == "" && len(nsList) > 0 {
			cID = strings.TrimSpace(nsList[0].CounterpartyID)
		}
		if cID == "" {
			return nil, fmt.Errorf("%w: counterparties[%d] counterparty_id is required", ErrInvalidBACVARequest, i)
		}
		if _, dup := cptyIndex[cID]; dup {
			return nil, fmt.Errorf("%w: duplicate counterparty_id %q in BA-CVA request", ErrInvalidBACVARequest, cID)
		}
		if in.SupervisoryDFBpsOverride < 0 || in.SupervisoryDFBpsOverride > 10_000 {
			return nil, fmt.Errorf("%w: counterparty %q supervisory_df_bps_override (%d) outside [0, 10000]",
				ErrInvalidBACVARequest, cID, in.SupervisoryDFBpsOverride)
		}

		rwBps, err := resolveBACVARiskWeightBps(in.SupervisoryRiskWeightBps, in.Sector, in.Rating)
		if err != nil {
			return nil, fmt.Errorf("counterparty %q: %w", cID, err)
		}

		scvaRat := new(big.Rat)
		var cptyEAD, cptyCCRRWA, cptyCCRCap int64
		var repMatScaled, repDFBps int64

		if len(nsList) > 0 {
			for _, ns := range nsList {
				if strings.ToUpper(strings.TrimSpace(ns.BaseCurrency)) != baseCur {
					return nil, fmt.Errorf("%w: counterparty %q netting set %s currency %s != portfolio base_currency %s",
						ErrInvalidBACVARequest, cID, ns.NettingSetID, ns.BaseCurrency, baseCur)
				}
				if ns.EADMinor < 0 {
					return nil, fmt.Errorf("%w: counterparty %q netting set %s has negative EAD (%d)",
						ErrInvalidBACVARequest, cID, ns.NettingSetID, ns.EADMinor)
				}
				var ok bool
				if cptyEAD, ok = safeAddInt64(cptyEAD, ns.EADMinor); !ok {
					return nil, ErrArithmeticOverflow
				}
				if cptyCCRRWA, ok = safeAddInt64(cptyCCRRWA, ns.CCR_RWAMinor); !ok {
					return nil, ErrArithmeticOverflow
				}
				if cptyCCRCap, ok = safeAddInt64(cptyCCRCap, ns.Pillar1CapitalMinor); !ok {
					return nil, ErrArithmeticOverflow
				}

				mat := in.EffectiveMaturityYearsScaled
				if mat == 0 {
					mat = ns.NotionalWeightedMaturityScaled
				}
				if mat < SACCRYearScale {
					mat = SACCRYearScale
				}
				mTimesDF12, dfBps := computeBACVAMaturityTimesDFScaled12(mat, in.SupervisoryDFBpsOverride)
				repMatScaled = mat
				repDFBps = dfBps

				num := new(big.Int).Mul(big.NewInt(5*rwBps), big.NewInt(ns.EADMinor))
				num.Mul(num, mTimesDF12)
				scvaRat.Add(scvaRat, new(big.Rat).SetFrac(num, scvaDen))
			}
		} else {
			if in.EADMinor < 0 {
				return nil, fmt.Errorf("%w: counterparty %q ead_minor (%d) must be >= 0",
					ErrInvalidBACVARequest, cID, in.EADMinor)
			}
			cptyEAD = in.EADMinor
			mat := in.EffectiveMaturityYearsScaled
			if mat == 0 {
				mat = SACCRYearScale
			}
			if mat < 0 {
				return nil, fmt.Errorf("%w: counterparty %q effective_maturity_years_scaled (%d) must be > 0",
					ErrInvalidBACVARequest, cID, mat)
			}
			mTimesDF12, dfBps := computeBACVAMaturityTimesDFScaled12(mat, in.SupervisoryDFBpsOverride)
			repMatScaled = mat
			repDFBps = dfBps

			num := new(big.Int).Mul(big.NewInt(5*rwBps), big.NewInt(cptyEAD))
			num.Mul(num, mTimesDF12)
			scvaRat.SetFrac(num, scvaDen)
		}

		var ok bool
		if totalCCRRWA, ok = safeAddInt64(totalCCRRWA, cptyCCRRWA); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totalCCRPillar1, ok = safeAddInt64(totalCCRPillar1, cptyCCRCap); !ok {
			return nil, ErrArithmeticOverflow
		}

		cptyIndex[cID] = len(cptys)
		cptys = append(cptys, cptyAcc{
			id:         cID,
			eadMinor:   cptyEAD,
			matScaled:  repMatScaled,
			dfBps:      repDFBps,
			rwBps:      rwBps,
			ccrRWA:     cptyCCRRWA,
			ccrPillar1: cptyCCRCap,
			scvaRat:    scvaRat,
			snhRat:     new(big.Rat),
			hmaRat:     new(big.Rat),
		})
	}

	// Process optional eligible single-name and index CDS CVA hedges
	ihRat := new(big.Rat)
	seenHedges := make(map[string]struct{}, len(req.Hedges))

	for i, h := range req.Hedges {
		hID := strings.TrimSpace(h.HedgeID)
		if hID == "" {
			return nil, fmt.Errorf("%w: hedges[%d] hedge_id is required", ErrInvalidBACVARequest, i)
		}
		if _, dup := seenHedges[hID]; dup {
			return nil, fmt.Errorf("%w: duplicate hedge_id %q", ErrInvalidBACVARequest, hID)
		}
		seenHedges[hID] = struct{}{}

		if h.NotionalMinor <= 0 {
			return nil, fmt.Errorf("%w: hedge %q notional_minor (%d) must be > 0", ErrInvalidBACVARequest, hID, h.NotionalMinor)
		}
		if h.MaturityYearsScaled <= 0 {
			return nil, fmt.Errorf("%w: hedge %q maturity_years_scaled (%d) must be > 0",
				ErrInvalidBACVARequest, hID, h.MaturityYearsScaled)
		}

		hType := strings.ToUpper(strings.TrimSpace(h.HedgeType))
		mTimesDF12, _ := computeBACVAMaturityTimesDFScaled12(h.MaturityYearsScaled, 0)

		switch hType {
		case CVAHedgeSingleName:
			targetID := strings.TrimSpace(h.CounterpartyID)
			idx, ok := cptyIndex[targetID]
			if !ok {
				return nil, fmt.Errorf("%w: single-name hedge %q references unknown counterparty_id %q",
					ErrInvalidBACVARequest, hID, targetID)
			}
			rwH := h.SupervisoryRiskWeightBps
			if rwH == 0 {
				rwH = cptys[idx].rwBps
			}
			if rwH <= 0 {
				return nil, fmt.Errorf("%w: single-name hedge %q supervisory_risk_weight_bps (%d) must be > 0",
					ErrInvalidBACVARequest, hID, rwH)
			}
			corrBps := h.CorrelationBps
			if corrBps == 0 {
				corrBps = 10_000
			}
			if corrBps <= 0 || corrBps > 10_000 {
				return nil, fmt.Errorf("%w: single-name hedge %q correlation_bps (%d) outside (0, 10000]",
					ErrInvalidBACVARequest, hID, corrBps)
			}

			// Base hedge sensitivity: hBase = (rwH / 10_000) * Notional * (mTimesDF12 / 10^12)
			baseNum := new(big.Int).Mul(big.NewInt(rwH), big.NewInt(h.NotionalMinor))
			baseNum.Mul(baseNum, mTimesDF12)
			hBaseRat := new(big.Rat).SetFrac(baseNum, saccrBig1e16)

			// SNH_c += r_{hc} * hBase
			snhTerm := new(big.Rat).Mul(new(big.Rat).SetFrac(big.NewInt(corrBps), saccrBig1e4), hBaseRat)
			cptys[idx].snhRat.Add(cptys[idx].snhRat, snhTerm)

			// HMA_c += (1 - r_{hc}^2) * hBase^2
			if corrBps < 10_000 {
				oneMinusRSq := new(big.Rat).SetFrac(big.NewInt(100_000_000-corrBps*corrBps), saccrBig1e8)
				hSq := new(big.Rat).Mul(hBaseRat, hBaseRat)
				cptys[idx].hmaRat.Add(cptys[idx].hmaRat, new(big.Rat).Mul(oneMinusRSq, hSq))
			}

		case CVAHedgeIndex:
			rwInd := h.SupervisoryRiskWeightBps
			if rwInd == 0 {
				rwInd = 210 // MAR50.25 0.70 * 300 bps default IG index supervisory RW
			}
			if rwInd < 0 {
				return nil, fmt.Errorf("%w: index hedge %q supervisory_risk_weight_bps (%d) must be > 0",
					ErrInvalidBACVARequest, hID, rwInd)
			}
			indNum := new(big.Int).Mul(big.NewInt(rwInd), big.NewInt(h.NotionalMinor))
			indNum.Mul(indNum, mTimesDF12)
			ihRat.Add(ihRat, new(big.Rat).SetFrac(indNum, saccrBig1e16))

		default:
			return nil, fmt.Errorf("%w: hedge %q unsupported hedge_type %q (expected SINGLE_NAME or INDEX)",
				ErrInvalidBACVARequest, hID, h.HedgeType)
		}
	}

	// Aggregate Reduced & Hedged BA-CVA
	sumSCVA := new(big.Rat)
	sumSCVASq := new(big.Rat)
	sumNetSCVA := new(big.Rat)
	sumNetSCVASq := new(big.Rat)
	sumHMA := new(big.Rat)

	summaries := make([]BACVACounterpartySummary, 0, len(cptys))
	var totalSCVAMinor int64

	for _, c := range cptys {
		sumSCVA.Add(sumSCVA, c.scvaRat)
		sumSCVASq.Add(sumSCVASq, new(big.Rat).Mul(c.scvaRat, c.scvaRat))

		netRat := new(big.Rat).Sub(c.scvaRat, c.snhRat)
		sumNetSCVA.Add(sumNetSCVA, netRat)
		sumNetSCVASq.Add(sumNetSCVASq, new(big.Rat).Mul(netRat, netRat))
		sumHMA.Add(sumHMA, c.hmaRat)

		scvaMinorBig := ceilDivBigPositive(c.scvaRat.Num(), c.scvaRat.Denom())
		if !scvaMinorBig.IsInt64() {
			return nil, ErrArithmeticOverflow
		}
		scvaMinor := scvaMinorBig.Int64()
		var ok bool
		if totalSCVAMinor, ok = safeAddInt64(totalSCVAMinor, scvaMinor); !ok {
			return nil, ErrArithmeticOverflow
		}

		snhMinor, err := RoundRatToInt64(c.snhRat, RoundHalfEven)
		if err != nil {
			return nil, err
		}
		netMinor, err := RoundRatToInt64(netRat, RoundHalfEven)
		if err != nil {
			return nil, err
		}

		summaries = append(summaries, BACVACounterpartySummary{
			CounterpartyID:               c.id,
			EADMinor:                     c.eadMinor,
			EffectiveMaturityYearsScaled: c.matScaled,
			SupervisoryDFBps:             c.dfBps,
			SupervisoryRiskWeightBps:     c.rwBps,
			SCVAMinor:                    scvaMinor,
			SingleNameHedgeOffsetMinor:   snhMinor,
			NetSCVAMinor:                 netMinor,
			CCR_RWAMinor:                 c.ccrRWA,
			CCRPillar1CapitalMinor:       c.ccrPillar1,
		})
	}

	rhoRat := new(big.Rat).SetFrac(big.NewInt(BACVARhoBps), saccrBig1e4)                       // 0.50
	oneMinusRhoSqRat := new(big.Rat).SetFrac(big.NewInt(100_000_000-BACVARhoBps*BACVARhoBps), saccrBig1e8) // 0.75

	// K_reduced^2 = (rho * sum SCVA)^2 + (1 - rho^2) * sum(SCVA^2)
	sysRed := new(big.Rat).Mul(rhoRat, sumSCVA)
	kRedVar := new(big.Rat).Add(
		new(big.Rat).Mul(sysRed, sysRed),
		new(big.Rat).Mul(oneMinusRhoSqRat, sumSCVASq),
	)
	kReducedMinor, err := ceilSqrtRatToInt64(kRedVar)
	if err != nil {
		return nil, err
	}

	hedged := len(req.Hedges) > 0
	kHedgedMinor := kReducedMinor
	kFullMinor := kReducedMinor

	if hedged {
		// K_hedged^2 = (rho * sum(SCVA - SNH) - IH)^2 + (1 - rho^2) * sum((SCVA - SNH)^2) + sum(HMA)
		sysHedged := new(big.Rat).Sub(new(big.Rat).Mul(rhoRat, sumNetSCVA), ihRat)
		kHedgedVar := new(big.Rat).Add(
			new(big.Rat).Mul(sysHedged, sysHedged),
			new(big.Rat).Add(new(big.Rat).Mul(oneMinusRhoSqRat, sumNetSCVASq), sumHMA),
		)
		kHedgedMinor, err = ceilSqrtRatToInt64(kHedgedVar)
		if err != nil {
			return nil, err
		}

		// K_full = ceil((0.25 * K_reduced + 0.75 * K_hedged))
		kFullNum := new(big.Int).Add(
			new(big.Int).Mul(big.NewInt(BACVABetaBps), big.NewInt(kReducedMinor)),
			new(big.Int).Mul(big.NewInt(10_000-BACVABetaBps), big.NewInt(kHedgedMinor)),
		)
		kFullBig := ceilDivBigPositive(kFullNum, saccrBig1e4)
		if !kFullBig.IsInt64() {
			return nil, ErrArithmeticOverflow
		}
		kFullMinor = kFullBig.Int64()
	}

	// CVACapitalCharge = ceil(DS_BA_CVA * K_full) where DS_BA_CVA = 0.65 (6500 bps)
	cvaCapBig := ceilDivBigPositive(
		new(big.Int).Mul(big.NewInt(BACVADiscountScalarBps), big.NewInt(kFullMinor)),
		saccrBig1e4,
	)
	if !cvaCapBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	cvaCapMinor := cvaCapBig.Int64()

	// CVARWA = ceil(12.5 * CVACapitalCharge) = ceil(25 * CVACapitalCharge / 2)
	cvaRWABig := ceilDivBigPositive(new(big.Int).Mul(cvaCapBig, big.NewInt(25)), big.NewInt(2))
	if !cvaRWABig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	cvaRWAMinor := cvaRWABig.Int64()

	totalRWAMinor, ok := safeAddInt64(totalCCRRWA, cvaRWAMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	totalCapMinor, ok := safeAddInt64(totalCCRPillar1, cvaCapMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	ihMinor, err := RoundRatToInt64(ihRat, RoundHalfEven)
	if err != nil {
		return nil, err
	}

	portfolioID := strings.TrimSpace(req.PortfolioID)
	if portfolioID == "" {
		portfolioID = "BACVA-PORTFOLIO"
	}

	out := &BACVACapitalResult{
		PortfolioID:                 portfolioID,
		BaseCurrency:                baseCur,
		CounterpartySummaries:       summaries,
		RhoBps:                      BACVARhoBps,
		DiscountScalarBps:           BACVADiscountScalarBps,
		BetaBps:                     BACVABetaBps,
		TotalSCVAMinor:              totalSCVAMinor,
		IndexHedgeOffsetMinor:       ihMinor,
		KReducedMinor:               kReducedMinor,
		KHedgedMinor:                kHedgedMinor,
		KFullMinor:                  kFullMinor,
		Hedged:                      hedged,
		CVACapitalChargeMinor:       cvaCapMinor,
		CVARWAMinor:                 cvaRWAMinor,
		TotalCCRRWAMinor:            totalCCRRWA,
		TotalCCRPillar1CapitalMinor: totalCCRPillar1,
		TotalRWAMinor:               totalRWAMinor,
		TotalCCRandCVACapitalMinor:  totalCapMinor,
	}
	out.AuditHashHex = computeBACVAAuditHash(out)
	return out, nil
}

func computeBACVAAuditHash(r *BACVACapitalResult) string {
	h := sha256.New()
	fmt.Fprintf(h, "BACVA|%s|%s|%t|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|",
		r.PortfolioID,
		r.BaseCurrency,
		r.Hedged,
		r.TotalSCVAMinor,
		r.IndexHedgeOffsetMinor,
		r.KReducedMinor,
		r.KHedgedMinor,
		r.KFullMinor,
		r.CVACapitalChargeMinor,
		r.CVARWAMinor,
		r.TotalCCRRWAMinor,
		r.TotalCCRPillar1CapitalMinor,
		r.TotalCCRandCVACapitalMinor,
	)
	for _, c := range r.CounterpartySummaries {
		fmt.Fprintf(h, "C:%s:%d:%d:%d:%d:%d:%d;",
			c.CounterpartyID, c.EADMinor, c.EffectiveMaturityYearsScaled, c.SupervisoryRiskWeightBps,
			c.SCVAMinor, c.SingleNameHedgeOffsetMinor, c.CCR_RWAMinor)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ============================================================================
// 4. Capability 1C — Live FXTreasuryDesk SA-CCR + BA-CVA Capital Evaluation
// ============================================================================

// DeskCounterpartyCapitalInput specifies trades and optional live CSA / UMR agreement bindings on FXTreasuryDesk.
type DeskCounterpartyCapitalInput struct {
	NettingSetID                 string       `json:"netting_set_id,omitempty"`
	CounterpartyID               string       `json:"counterparty_id,omitempty"`
	AgreementID                  string       `json:"agreement_id,omitempty"`     // registered ISDA CSA AgreementID on FXTreasuryDesk
	UMRAgreementID               string       `json:"umr_agreement_id,omitempty"` // registered UMR SIMM AgreementID on FXTreasuryDesk
	Margined                     *bool        `json:"margined,omitempty"`         // defaults to true when AgreementID != ""
	MPORDays                     int64        `json:"mpor_days,omitempty"`
	AdditionalCollateralMinor    int64        `json:"additional_collateral_minor,omitempty"`
	CounterpartyRiskWeightBps    int64        `json:"counterparty_risk_weight_bps,omitempty"`
	ZeroRiskWeightSovereign      bool         `json:"zero_risk_weight_sovereign,omitempty"`
	CVARiskWeightBps             int64        `json:"cva_risk_weight_bps,omitempty"`
	CVASector                    string       `json:"cva_sector,omitempty"`
	CVARating                    string       `json:"cva_rating,omitempty"`
	EffectiveMaturityYearsScaled int64        `json:"effective_maturity_years_scaled,omitempty"`
	Trades                       []SACCRTrade `json:"trades"`
}

// DeskCapitalEvaluationRequest evaluates live SA-CCR + BA-CVA capital across counterparties on FXTreasuryDesk.
type DeskCapitalEvaluationRequest struct {
	EvaluationID   string                         `json:"evaluation_id,omitempty"`
	BaseCurrency   string                         `json:"base_currency,omitempty"` // defaults to desk ReportingCurrency
	Counterparties []DeskCounterpartyCapitalInput `json:"counterparties"`
	Hedges         []CVAHedge                     `json:"hedges,omitempty"`
	FXRatesToBase  map[string]int64               `json:"fx_rates_to_base,omitempty"`
}

// DeskCounterpartyCapitalSummary links live CSA + UMR collateral balances on FXTreasuryDesk to a counterparty's SA-CCR result.
type DeskCounterpartyCapitalSummary struct {
	CounterpartyID                    string                 `json:"counterparty_id"`
	AgreementID                       string                 `json:"agreement_id,omitempty"`
	UMRAgreementID                    string                 `json:"umr_agreement_id,omitempty"`
	PostHaircutCSAHeldMinor           int64                  `json:"post_haircut_csa_held_minor"`
	PostHaircutCSAPostedMinor         int64                  `json:"post_haircut_csa_posted_minor"`
	SegregatedHeldIMMinor             int64                  `json:"segregated_held_im_minor"`
	SegregatedPostedIMMinor           int64                  `json:"segregated_posted_im_minor"`
	NICAMinor                         int64                  `json:"nica_minor"`
	NetHaircutAdjustedCollateralMinor int64                  `json:"net_haircut_adjusted_collateral_minor"`
	SACCR                             *SACCRNettingSetResult `json:"saccr"`
}

// DeskCapitalEvaluationReport aggregates live desk collateral, per-counterparty SA-CCR EAD/RWA, and portfolio BA-CVA capital.
type DeskCapitalEvaluationReport struct {
	EvaluationID                string                           `json:"evaluation_id"`
	DeskID                      string                           `json:"desk_id"`
	BaseCurrency                string                           `json:"base_currency"`
	CounterpartyResults         []DeskCounterpartyCapitalSummary `json:"counterparty_results"`
	BACVA                       *BACVACapitalResult              `json:"bacva"`
	TotalEADMinor               int64                            `json:"total_ead_minor"`
	TotalCCRRWAMinor            int64                            `json:"total_ccr_rwa_minor"`
	TotalCVARWAMinor            int64                            `json:"total_cva_rwa_minor"`
	TotalRWAMinor               int64                            `json:"total_rwa_minor"`
	TotalCCRPillar1CapitalMinor int64                            `json:"total_ccr_pillar1_capital_minor"`
	CVACapitalChargeMinor       int64                            `json:"cva_capital_charge_minor"`
	TotalCCRandCVACapitalMinor  int64                            `json:"total_ccr_and_cva_capital_minor"`
	AuditHashHex                string                           `json:"audit_hash_hex"`
}

func resolveDeskFXRateToBase(rates map[string]int64, fromCur, baseCur string) (int64, error) {
	if fromCur == baseCur {
		return FXRateScale, nil
	}
	if rates != nil {
		if r := rates[fromCur]; r > 0 {
			return r, nil
		}
		if r := rates[strings.ToLower(fromCur)]; r > 0 {
			return r, nil
		}
	}
	return 0, fmt.Errorf("%w: missing positive FX rate %s -> %s", ErrInvalidFXRate, fromCur, baseCur)
}

// EvaluateDeskCounterpartyCapital computes live Basel III CRE52 SA-CCR and MAR50 BA-CVA regulatory capital on FXTreasuryDesk,
// automatically pulling post-haircut CSA Variation Margin balances and segregated third-party UMR SIMM Initial Margin balances
// whenever AgreementID and/or UMRAgreementID are referenced.
func (d *FXTreasuryDesk) EvaluateDeskCounterpartyCapital(req DeskCapitalEvaluationRequest) (*DeskCapitalEvaluationReport, error) {
	if len(req.Counterparties) == 0 {
		return nil, fmt.Errorf("%w: counterparties slice must not be empty", ErrInvalidSACCRRequest)
	}

	d.mu.RLock()
	deskID := d.cfg.DeskID
	baseCur := strings.ToUpper(strings.TrimSpace(req.BaseCurrency))
	if baseCur == "" {
		baseCur = d.cfg.ReportingCurrency
	}
	if _, err := CurrencyMinorDigits(baseCur); err != nil {
		d.mu.RUnlock()
		return nil, fmt.Errorf("%w: base_currency: %w", ErrInvalidSACCRRequest, err)
	}

	type resolvedCpty struct {
		input           DeskCounterpartyCapitalInput
		cptyID          string
		margined        bool
		thMinor         int64
		mtaMinor        int64
		postCSAHeld     int64
		postCSAPosted   int64
		segHeldIM       int64
		segPostedIM     int64
		nicaMinor       int64
		netCollatMinor  int64
	}

	resolved := make([]resolvedCpty, 0, len(req.Counterparties))
	for i, cp := range req.Counterparties {
		agID := strings.TrimSpace(cp.AgreementID)
		umrID := strings.TrimSpace(cp.UMRAgreementID)
		cptyID := strings.TrimSpace(cp.CounterpartyID)

		var thMinor, mtaMinor, postCSAHeld, postCSAPosted int64
		margined := false
		if cp.Margined != nil {
			margined = *cp.Margined
		}

		if agID != "" {
			csaPtr, exists := d.csaAgreements[agID]
			if !exists {
				d.mu.RUnlock()
				return nil, fmt.Errorf("%w: %q", ErrCSAAgreementNotFound, agID)
			}
			csa := cloneCSAAgreement(csaPtr)
			if cptyID == "" {
				cptyID = csa.CounterpartyID
			}
			if cp.Margined == nil {
				margined = true
			}

			// Convert CSA TH and MTA into BaseCurrency if needed
			if csa.BaseCurrency == baseCur {
				thMinor = csa.ThresholdMinor
				mtaMinor = csa.MinimumTransferAmountMinor
			} else {
				rate, err := resolveDeskFXRateToBase(req.FXRatesToBase, csa.BaseCurrency, baseCur)
				if err != nil {
					d.mu.RUnlock()
					return nil, err
				}
				var convErr error
				thMinor, convErr = ConvertMinorUnitsBankers(csa.ThresholdMinor, csa.BaseCurrency, baseCur, rate)
				if convErr != nil {
					d.mu.RUnlock()
					return nil, convErr
				}
				mtaMinor, convErr = ConvertMinorUnitsBankers(csa.MinimumTransferAmountMinor, csa.BaseCurrency, baseCur, rate)
				if convErr != nil {
					d.mu.RUnlock()
					return nil, convErr
				}
			}

			// Value all active live CSA collateral buckets post-haircut in BaseCurrency
			for _, spec := range csa.EligibleCollateral {
				for _, dir := range []CollateralDirection{CollateralHeld, CollateralPosted} {
					bKey := csaPositionBucketKey(agID, dir, spec.AssetCode, spec.Currency)
					mktMinor := d.csaBalances[bKey]
					if mktMinor <= 0 {
						continue
					}
					fxRate, err := resolveDeskFXRateToBase(req.FXRatesToBase, spec.Currency, baseCur)
					if err != nil {
						d.mu.RUnlock()
						return nil, err
					}
					vLot, err := ValueCollateralLotPostHaircut(PostedCollateralLot{
						AssetCode:        spec.AssetCode,
						Currency:         spec.Currency,
						Direction:        dir,
						MarketValueMinor: mktMinor,
						FXRateScaled:     fxRate,
					}, spec, baseCur)
					if err != nil {
						d.mu.RUnlock()
						return nil, err
					}
					var ok bool
					if dir == CollateralHeld {
						if postCSAHeld, ok = safeAddInt64(postCSAHeld, vLot.PostHaircutBaseMinor); !ok {
							d.mu.RUnlock()
							return nil, ErrArithmeticOverflow
						}
					} else {
						if postCSAPosted, ok = safeAddInt64(postCSAPosted, vLot.PostHaircutBaseMinor); !ok {
							d.mu.RUnlock()
							return nil, ErrArithmeticOverflow
						}
					}
				}
			}
		}

		var segHeldIM, segPostedIM int64
		if umrID != "" {
			umrPtr, exists := d.umrAgreements[umrID]
			if !exists {
				d.mu.RUnlock()
				return nil, fmt.Errorf("%w: %q", ErrUMRAgreementNotFound, umrID)
			}
			if cptyID == "" {
				cptyID = umrPtr.CounterpartyID
			}
			for _, ccy := range d.currencies {
				pos := d.simmPositions[simmPosKey(umrID, ccy)]
				if pos == nil || (pos.HeldIMMinor == 0 && pos.PostedIMMinor == 0) {
					continue
				}
				rate, err := resolveDeskFXRateToBase(req.FXRatesToBase, ccy, baseCur)
				if err != nil {
					d.mu.RUnlock()
					return nil, err
				}
				if pos.HeldIMMinor > 0 {
					conv, err := ConvertMinorUnitsBankers(pos.HeldIMMinor, ccy, baseCur, rate)
					if err != nil {
						d.mu.RUnlock()
						return nil, err
					}
					var ok bool
					if segHeldIM, ok = safeAddInt64(segHeldIM, conv); !ok {
						d.mu.RUnlock()
						return nil, ErrArithmeticOverflow
					}
				}
				if pos.PostedIMMinor > 0 {
					conv, err := ConvertMinorUnitsBankers(pos.PostedIMMinor, ccy, baseCur, rate)
					if err != nil {
						d.mu.RUnlock()
						return nil, err
					}
					var ok bool
					if segPostedIM, ok = safeAddInt64(segPostedIM, conv); !ok {
						d.mu.RUnlock()
						return nil, ErrArithmeticOverflow
					}
				}
			}
		}

		if cptyID == "" {
			d.mu.RUnlock()
			return nil, fmt.Errorf("%w: counterparties[%d] counterparty_id is required", ErrInvalidSACCRRequest, i)
		}

		nicaMinor, ok := safeAddInt64(segHeldIM, -segPostedIM)
		if !ok {
			d.mu.RUnlock()
			return nil, ErrArithmeticOverflow
		}
		vmNet, ok := safeAddInt64(postCSAHeld, -postCSAPosted)
		if !ok {
			d.mu.RUnlock()
			return nil, ErrArithmeticOverflow
		}
		netCollat, ok := safeAddInt64(vmNet, nicaMinor)
		if !ok {
			d.mu.RUnlock()
			return nil, ErrArithmeticOverflow
		}
		if netCollat, ok = safeAddInt64(netCollat, cp.AdditionalCollateralMinor); !ok {
			d.mu.RUnlock()
			return nil, ErrArithmeticOverflow
		}

		resolved = append(resolved, resolvedCpty{
			input:          cp,
			cptyID:         cptyID,
			margined:       margined,
			thMinor:        thMinor,
			mtaMinor:       mtaMinor,
			postCSAHeld:    postCSAHeld,
			postCSAPosted:  postCSAPosted,
			segHeldIM:      segHeldIM,
			segPostedIM:    segPostedIM,
			nicaMinor:      nicaMinor,
			netCollatMinor: netCollat,
		})
	}
	d.mu.RUnlock()

	cptySummaries := make([]DeskCounterpartyCapitalSummary, 0, len(resolved))
	bacvaInputs := make([]BACVACounterpartyInput, 0, len(resolved))
	var totalEAD int64

	for _, rc := range resolved {
		nsID := strings.TrimSpace(rc.input.NettingSetID)
		if nsID == "" {
			nsID = "NS-" + rc.cptyID
		}
		saccrRes, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
			NettingSetID:                      nsID,
			CounterpartyID:                    rc.cptyID,
			BaseCurrency:                      baseCur,
			Margined:                          rc.margined,
			MPORDays:                          rc.input.MPORDays,
			ThresholdMinor:                    rc.thMinor,
			MinimumTransferAmountMinor:        rc.mtaMinor,
			NetHaircutAdjustedCollateralMinor: rc.netCollatMinor,
			SegregatedHeldIMMinor:             rc.segHeldIM,
			SegregatedPostedIMMinor:           rc.segPostedIM,
			NICAMinor:                         rc.nicaMinor,
			CounterpartyRiskWeightBps:         rc.input.CounterpartyRiskWeightBps,
			ZeroRiskWeightSovereign:           rc.input.ZeroRiskWeightSovereign,
			Trades:                            rc.input.Trades,
		})
		if err != nil {
			return nil, err
		}

		var ok bool
		if totalEAD, ok = safeAddInt64(totalEAD, saccrRes.EADMinor); !ok {
			return nil, ErrArithmeticOverflow
		}

		cptySummaries = append(cptySummaries, DeskCounterpartyCapitalSummary{
			CounterpartyID:                    rc.cptyID,
			AgreementID:                       strings.TrimSpace(rc.input.AgreementID),
			UMRAgreementID:                    strings.TrimSpace(rc.input.UMRAgreementID),
			PostHaircutCSAHeldMinor:           rc.postCSAHeld,
			PostHaircutCSAPostedMinor:         rc.postCSAPosted,
			SegregatedHeldIMMinor:             rc.segHeldIM,
			SegregatedPostedIMMinor:           rc.segPostedIM,
			NICAMinor:                         rc.nicaMinor,
			NetHaircutAdjustedCollateralMinor: rc.netCollatMinor,
			SACCR:                             saccrRes,
		})

		bacvaInputs = append(bacvaInputs, BACVACounterpartyInput{
			CounterpartyID:               rc.cptyID,
			NettingSet:                   saccrRes,
			EffectiveMaturityYearsScaled: rc.input.EffectiveMaturityYearsScaled,
			SupervisoryRiskWeightBps:     rc.input.CVARiskWeightBps,
			Sector:                       rc.input.CVASector,
			Rating:                       rc.input.CVARating,
		})
	}

	evalID := strings.TrimSpace(req.EvaluationID)
	if evalID == "" {
		evalID = "CAP-EVAL-" + deskID
	}

	bacvaRes, err := ComputeBACVACapital(BACVACapitalRequest{
		PortfolioID:    evalID,
		BaseCurrency:   baseCur,
		Counterparties: bacvaInputs,
		Hedges:         req.Hedges,
	})
	if err != nil {
		return nil, err
	}

	h := sha256.New()
	fmt.Fprintf(h, "DESKCAP|%s|%s|%s|%d|%s|", evalID, deskID, baseCur, totalEAD, bacvaRes.AuditHashHex)
	for _, cs := range cptySummaries {
		fmt.Fprintf(h, "%s:%s;", cs.CounterpartyID, cs.SACCR.AuditHashHex)
	}

	return &DeskCapitalEvaluationReport{
		EvaluationID:                evalID,
		DeskID:                      deskID,
		BaseCurrency:                baseCur,
		CounterpartyResults:         cptySummaries,
		BACVA:                       bacvaRes,
		TotalEADMinor:               totalEAD,
		TotalCCRRWAMinor:            bacvaRes.TotalCCRRWAMinor,
		TotalCVARWAMinor:            bacvaRes.CVARWAMinor,
		TotalRWAMinor:               bacvaRes.TotalRWAMinor,
		TotalCCRPillar1CapitalMinor: bacvaRes.TotalCCRPillar1CapitalMinor,
		CVACapitalChargeMinor:       bacvaRes.CVACapitalChargeMinor,
		TotalCCRandCVACapitalMinor:  bacvaRes.TotalCCRandCVACapitalMinor,
		AuditHashHex:                hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 5. Capability 2A — ISO 20022 camt.052.001.08 Intraday Account Report Codec
// ============================================================================

// Camt052Balance represents an intraday <Bal> block (`OPBD`, `ITBD`, `ITAV`, `XPCD`) in ISO 20022 camt.052.001.08.
type Camt052Balance struct {
	TypeCode          string    `json:"type_code"`                  // "OPBD", "ITBD", "ITAV", or "XPCD"
	Currency          string    `json:"currency,omitempty"`         // defaults to report Currency
	AmountMinor       int64     `json:"amount_minor,omitempty"`     // unsigned magnitude >= 0
	CreditDebitInd    string    `json:"credit_debit_ind,omitempty"` // "CRDT" or "DBIT"
	SignedAmountMinor int64     `json:"signed_amount_minor"`        // +AmountMinor for CRDT, -AmountMinor for DBIT
	Date              time.Time `json:"date,omitempty"`
}

// Camt052TransactionsSummary represents <TxsSummry> control totals in ISO 20022 camt.052.001.08.
type Camt052TransactionsSummary struct {
	TotalEntriesCount       int    `json:"total_entries_count"`
	TotalAbsSumMinor        int64  `json:"total_abs_sum_minor"`
	TotalNetEntryMinor      int64  `json:"total_net_entry_minor"`
	TotalNetCreditDebitInd  string `json:"total_net_credit_debit_ind"` // "CRDT" or "DBIT"
	TotalNetSignedMinor     int64  `json:"total_net_signed_minor"`
	CreditEntriesCount      int    `json:"credit_entries_count"`
	CreditSumMinor          int64  `json:"credit_sum_minor"`
	DebitEntriesCount       int    `json:"debit_entries_count"`
	DebitSumMinor           int64  `json:"debit_sum_minor"`
}

// Camt052Entry represents an intraday <Ntry> item inside ISO 20022 camt.052.001.08.
type Camt052Entry struct {
	EntryRef          string    `json:"entry_ref"`
	Currency          string    `json:"currency,omitempty"`
	AmountMinor       int64     `json:"amount_minor"`
	CreditDebitInd    string    `json:"credit_debit_ind"`    // "CRDT" or "DBIT"
	SignedAmountMinor int64     `json:"signed_amount_minor"` // +AmountMinor for CRDT, -AmountMinor for DBIT
	Status            string    `json:"status"`              // "BOOK" or "PDNG"
	BookingDate       time.Time `json:"booking_date,omitempty"`
	ValueDate         time.Time `json:"value_date,omitempty"`
	AcctSvcrRef       string    `json:"acct_svcr_ref,omitempty"`
	InstructionID     string    `json:"instruction_id,omitempty"`
	EndToEndID        string    `json:"end_to_end_id,omitempty"`
	TxID              string    `json:"tx_id,omitempty"`
	UETR              string    `json:"uetr"`
	DebtorAgentBIC    string    `json:"debtor_agent_bic,omitempty"`
	CreditorAgentBIC  string    `json:"creditor_agent_bic,omitempty"`
	RemittanceUstrd   string    `json:"remittance_ustrd,omitempty"`
}

// BankToCustomerAccountReportV08 represents an ISO 20022 camt.052.001.08 intraday account report document.
type BankToCustomerAccountReportV08 struct {
	MessageID              string                      `json:"message_id"`
	CreationDateTime       time.Time                   `json:"creation_date_time"`
	ReportID               string                      `json:"report_id"`
	ElectronicSeqNb        int64                       `json:"electronic_seq_nb"`
	ReportCreationDateTime time.Time                   `json:"report_creation_date_time,omitempty"`
	AccountIBAN            string                      `json:"account_iban,omitempty"`
	AccountOtherID         string                      `json:"account_other_id,omitempty"`
	Currency               string                      `json:"currency"`
	ServicerBIC            string                      `json:"servicer_bic,omitempty"`
	Balances               []Camt052Balance            `json:"balances"`
	TransactionsSummary    *Camt052TransactionsSummary `json:"transactions_summary,omitempty"`
	Entries                []Camt052Entry              `json:"entries,omitempty"`
}

type xmlCamt052Document struct {
	XMLName           xml.Name       `xml:"Document"`
	Xmlns             string         `xml:"xmlns,attr"`
	BkToCstmrAcctRpt  xmlCamt052Root `xml:"BkToCstmrAcctRpt"`
}

type xmlCamt052Root struct {
	GrpHdr xmlCamt053GrpHdr  `xml:"GrpHdr"`
	Rpt    []xmlCamt052Rpt   `xml:"Rpt"`
}

type xmlCamt052NetNtry struct {
	Amt       string `xml:"Amt"`
	CdtDbtInd string `xml:"CdtDbtInd"`
}

type xmlCamt052TtlNtries struct {
	NbOfNtries string             `xml:"NbOfNtries"`
	Sum        string             `xml:"Sum,omitempty"`
	TtlNetNtry *xmlCamt052NetNtry `xml:"TtlNetNtry,omitempty"`
}

type xmlCamt052NbAndSum struct {
	NbOfNtries string `xml:"NbOfNtries"`
	Sum        string `xml:"Sum,omitempty"`
}

type xmlCamt052TxsSummry struct {
	TtlNtries    *xmlCamt052TtlNtries `xml:"TtlNtries,omitempty"`
	TtlCdtNtries *xmlCamt052NbAndSum  `xml:"TtlCdtNtries,omitempty"`
	TtlDbtNtries *xmlCamt052NbAndSum  `xml:"TtlDbtNtries,omitempty"`
}

type xmlCamt052Rpt struct {
	Id           string               `xml:"Id"`
	ElctrncSeqNb string               `xml:"ElctrncSeqNb"`
	CreDtTm      string               `xml:"CreDtTm"`
	Acct         xmlCamt053Acct       `xml:"Acct"`
	Bal          []xmlCamt053Bal      `xml:"Bal"`
	TxsSummry    *xmlCamt052TxsSummry `xml:"TxsSummry,omitempty"`
	Ntry         []xmlCamt053Ntry     `xml:"Ntry,omitempty"`
}

func isSupportedCamt052BalType(code string) bool {
	switch code {
	case Camt052BalOpeningBooked, Camt052BalInterimBooked, Camt052BalInterimAvailable, Camt052BalExpected:
		return true
	default:
		return false
	}
}

func normalizeCamt052BalanceSigned(bal Camt052Balance, fieldPrefix string) (absMinor int64, ind string, signed int64, err error) {
	ind = strings.ToUpper(strings.TrimSpace(bal.CreditDebitInd))
	if bal.AmountMinor < 0 {
		return 0, "", 0, fmt.Errorf("%w: %s AmountMinor (%d) cannot be negative", ErrInvalidISO20022, fieldPrefix, bal.AmountMinor)
	}
	if ind == "" {
		if bal.SignedAmountMinor == math.MinInt64 {
			return 0, "", 0, ErrArithmeticOverflow
		}
		if bal.SignedAmountMinor < 0 {
			ind = "DBIT"
			absMinor = -bal.SignedAmountMinor
		} else {
			ind = "CRDT"
			if bal.SignedAmountMinor > 0 {
				absMinor = bal.SignedAmountMinor
			} else {
				absMinor = bal.AmountMinor
			}
		}
		if bal.AmountMinor > 0 && bal.AmountMinor != absMinor {
			return 0, "", 0, fmt.Errorf("%w: %s AmountMinor (%d) contradicts SignedAmountMinor (%d)",
				ErrInvalidISO20022, fieldPrefix, bal.AmountMinor, bal.SignedAmountMinor)
		}
	} else {
		if ind != "CRDT" && ind != "DBIT" {
			return 0, "", 0, fmt.Errorf("%w: %s invalid CdtDbtInd %q (expected CRDT or DBIT)",
				ErrInvalidISO20022, fieldPrefix, bal.CreditDebitInd)
		}
		absMinor = bal.AmountMinor
		if absMinor == 0 && bal.SignedAmountMinor != 0 {
			if bal.SignedAmountMinor == math.MinInt64 {
				return 0, "", 0, ErrArithmeticOverflow
			}
			if bal.SignedAmountMinor < 0 {
				absMinor = -bal.SignedAmountMinor
			} else {
				absMinor = bal.SignedAmountMinor
			}
		}
	}
	signed, err = applySignedInd(absMinor, ind)
	if err != nil {
		return 0, "", 0, err
	}
	if bal.SignedAmountMinor != 0 && bal.SignedAmountMinor != signed {
		return 0, "", 0, fmt.Errorf("%w: %s SignedAmountMinor (%d) contradicts %s %d",
			ErrInvalidISO20022, fieldPrefix, bal.SignedAmountMinor, ind, absMinor)
	}
	return absMinor, ind, signed, nil
}

func parseStrictNonNegativeCount(raw, fieldName string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: missing %s", ErrInvalidISO20022, fieldName)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("%w: non-numeric %s %q", ErrInvalidISO20022, fieldName, raw)
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: invalid %s %q", ErrInvalidISO20022, fieldName, raw)
	}
	return n, nil
}

// EncodeISO20022Camt052 validates GrpHdr, Rpt/Id, ElctrncSeqNb, Acct (IBAN or Othr/Id, ISO 4217 Ccy, optional Svcr BICFI),
// intraday balance blocks (`OPBD`, `ITBD`, `ITAV`, `XPCD`), `<TxsSummry>` totals, `<Ntry>` items (`BOOK`/`PDNG`, `CRDT`/`DBIT`,
// exact ISO 4217 decimal scale, RFC 4122 UUIDv4 UETR), and signed `OPBD + sum(BOOK) == ITBD` intraday conservation,
// and emits canonical ISO 20022 camt.052.001.08 UTF-8 XML.
func EncodeISO20022Camt052(msg BankToCustomerAccountReportV08) ([]byte, error) {
	msgID := strings.TrimSpace(msg.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: camt.052 GrpHdr.MsgId is required", ErrInvalidISO20022)
	}
	rptID := strings.TrimSpace(msg.ReportID)
	if rptID == "" {
		return nil, fmt.Errorf("%w: camt.052 Rpt.Id is required", ErrInvalidISO20022)
	}
	if msg.ElectronicSeqNb <= 0 {
		return nil, fmt.Errorf("%w: camt.052 Rpt.ElctrncSeqNb (%d) must be > 0", ErrInvalidISO20022, msg.ElectronicSeqNb)
	}

	cur := strings.ToUpper(strings.TrimSpace(msg.Currency))
	if _, err := CurrencyMinorDigits(cur); err != nil {
		return nil, fmt.Errorf("%w: camt.052 Rpt.Acct.Ccy: %w", ErrInvalidISO20022, err)
	}

	iban, otherID, err := validateAccountChoice(msg.AccountIBAN, msg.AccountOtherID, "camt.052 Rpt.Acct")
	if err != nil {
		return nil, err
	}

	var svcr *xmlPain001Agent
	if svcrBIC := strings.TrimSpace(msg.ServicerBIC); svcrBIC != "" {
		if err := ValidateBICFI(svcrBIC); err != nil {
			return nil, fmt.Errorf("%w: camt.052 ServicerBIC: %w", ErrInvalidISO20022, err)
		}
		svcr = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: svcrBIC}}
	}

	if len(msg.Balances) == 0 {
		return nil, fmt.Errorf("%w: camt.052 Rpt requires at least one Bal element", ErrInvalidISO20022)
	}

	creTime := msg.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}
	rptCreTime := msg.ReportCreationDateTime
	if rptCreTime.IsZero() {
		rptCreTime = creTime
	}

	seenBalTypes := make(map[string]struct{}, len(msg.Balances))
	xmlBals := make([]xmlCamt053Bal, 0, len(msg.Balances))
	var hasOPBD, hasITBD bool
	var opbdSigned, itbdSigned int64

	for i, b := range msg.Balances {
		fieldPrefix := fmt.Sprintf("camt.052 Bal[%d]", i)
		tp := strings.ToUpper(strings.TrimSpace(b.TypeCode))
		if !isSupportedCamt052BalType(tp) {
			return nil, fmt.Errorf("%w: %s unsupported balance type %q (expected OPBD, ITBD, ITAV, or XPCD)",
				ErrInvalidISO20022, fieldPrefix, b.TypeCode)
		}
		if _, dup := seenBalTypes[tp]; dup {
			return nil, fmt.Errorf("%w: duplicate balance type %q in camt.052 Rpt", ErrInvalidISO20022, tp)
		}
		seenBalTypes[tp] = struct{}{}

		bCur := strings.ToUpper(strings.TrimSpace(b.Currency))
		if bCur == "" {
			bCur = cur
		}
		if bCur != cur {
			return nil, fmt.Errorf("%w: %s currency %s != report currency %s", ErrInvalidISO20022, fieldPrefix, bCur, cur)
		}

		absMinor, ind, signed, err := normalizeCamt052BalanceSigned(b, fieldPrefix)
		if err != nil {
			return nil, err
		}
		amtStr, err := FormatMinorAmount(absMinor, cur)
		if err != nil {
			return nil, err
		}

		switch tp {
		case Camt052BalOpeningBooked:
			hasOPBD = true
			opbdSigned = signed
		case Camt052BalInterimBooked:
			hasITBD = true
			itbdSigned = signed
		}

		xmlBals = append(xmlBals, xmlCamt053Bal{
			Tp:        xmlCamt053BalTp{CdOrPrtry: xmlCamt053CdOrPrtry{Cd: tp}},
			Amt:       xmlPain001InstdAmt{Ccy: cur, Value: amtStr},
			CdtDbtInd: ind,
			Dt:        formatDateChoice(b.Date, rptCreTime),
		})
	}

	seenEntryRefs := make(map[string]struct{}, len(msg.Entries))
	xmlEntries := make([]xmlCamt053Ntry, 0, len(msg.Entries))
	var bookedNetSigned int64
	var totalAbsSum, totalNetSigned, creditSum, debitSum int64
	var creditCount, debitCount int

	for i, e := range msg.Entries {
		fieldPrefix := fmt.Sprintf("camt.052 Ntry[%d]", i)
		ref := strings.TrimSpace(e.EntryRef)
		if ref == "" {
			return nil, fmt.Errorf("%w: %s NtryRef is required", ErrInvalidISO20022, fieldPrefix)
		}
		if _, dup := seenEntryRefs[ref]; dup {
			return nil, fmt.Errorf("%w: duplicate NtryRef %q in camt.052", ErrInvalidISO20022, ref)
		}
		seenEntryRefs[ref] = struct{}{}

		eCur := strings.ToUpper(strings.TrimSpace(e.Currency))
		if eCur == "" {
			eCur = cur
		}
		if eCur != cur {
			return nil, fmt.Errorf("%w: %s currency %s != report currency %s", ErrInvalidISO20022, fieldPrefix, eCur, cur)
		}

		absMinor, ind, signedMinor, err := normalizeEntryAmountAndDirection(
			e.AmountMinor,
			e.CreditDebitInd,
			e.SignedAmountMinor,
			fieldPrefix,
		)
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
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: %s.UETR: %w", ErrInvalidISO20022, fieldPrefix, err)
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

		var ok bool
		if totalAbsSum, ok = safeAddInt64(totalAbsSum, absMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totalNetSigned, ok = safeAddInt64(totalNetSigned, signedMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if ind == "CRDT" {
			creditCount++
			if creditSum, ok = safeAddInt64(creditSum, absMinor); !ok {
				return nil, ErrArithmeticOverflow
			}
		} else {
			debitCount++
			if debitSum, ok = safeAddInt64(debitSum, absMinor); !ok {
				return nil, ErrArithmeticOverflow
			}
		}
		if sts == "BOOK" {
			if bookedNetSigned, ok = safeAddInt64(bookedNetSigned, signedMinor); !ok {
				return nil, ErrArithmeticOverflow
			}
		}

		var rmt *xmlPain001RmtInf
		if u := strings.TrimSpace(e.RemittanceUstrd); u != "" {
			rmt = &xmlPain001RmtInf{Ustrd: u}
		}

		refs := xmlCamt053Refs{
			AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
			InstrId:     strings.TrimSpace(e.InstructionID),
			EndToEndId:  strings.TrimSpace(e.EndToEndID),
			TxId:        strings.TrimSpace(e.TxID),
			UETR:        uetr,
		}
		ntryDtls := []xmlCamt053NtryDtls{{
			TxDtls: []xmlCamt053TxDtls{{
				Refs:     refs,
				RltdAgts: rltdAgts,
				RmtInf:   rmt,
			}},
		}}

		xmlEntries = append(xmlEntries, xmlCamt053Ntry{
			NtryRef:     ref,
			Amt:         xmlPain001InstdAmt{Ccy: cur, Value: amtStr},
			CdtDbtInd:   ind,
			Sts:         xmlCamt053Status{Cd: sts},
			BookgDt:     formatDateChoice(e.BookingDate, rptCreTime),
			ValDt:       formatDateChoice(e.ValueDate, rptCreTime),
			AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
			NtryDtls:    ntryDtls,
		})
	}

	// Enforce signed intraday balance consistency when OPBD and ITBD are both present
	if hasOPBD && hasITBD {
		expectedITBD, ok := safeAddInt64(opbdSigned, bookedNetSigned)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if expectedITBD != itbdSigned {
			return nil, fmt.Errorf("%w: camt.052 intraday balance conservation failed: OPBD(%d) + booked_delta(%d) == %d != ITBD(%d)",
				ErrInvalidISO20022, opbdSigned, bookedNetSigned, expectedITBD, itbdSigned)
		}
	}

	// Validate optional caller-supplied TxsSummry against computed entry totals
	netAmtStr, netInd, err := formatSignedBalanceToAmtInd(totalNetSigned, cur)
	if err != nil {
		return nil, err
	}
	if s := msg.TransactionsSummary; s != nil {
		if s.TotalEntriesCount != len(msg.Entries) ||
			s.TotalAbsSumMinor != totalAbsSum ||
			s.CreditEntriesCount != creditCount ||
			s.CreditSumMinor != creditSum ||
			s.DebitEntriesCount != debitCount ||
			s.DebitSumMinor != debitSum ||
			(s.TotalNetSignedMinor != 0 && s.TotalNetSignedMinor != totalNetSigned) {
			return nil, fmt.Errorf("%w: camt.052 TransactionsSummary contradicts entry totals", ErrInvalidISO20022)
		}
		if sInd := strings.ToUpper(strings.TrimSpace(s.TotalNetCreditDebitInd)); sInd != "" && sInd != netInd {
			return nil, fmt.Errorf("%w: camt.052 TransactionsSummary net CdtDbtInd %q != %q",
				ErrInvalidISO20022, sInd, netInd)
		}
	}

	absSumStr, err := FormatMinorAmount(totalAbsSum, cur)
	if err != nil {
		return nil, err
	}
	cdtSumStr, err := FormatMinorAmount(creditSum, cur)
	if err != nil {
		return nil, err
	}
	dbtSumStr, err := FormatMinorAmount(debitSum, cur)
	if err != nil {
		return nil, err
	}

	var acctID xmlCamt053AcctID
	if iban != "" {
		acctID = xmlCamt053AcctID{IBAN: iban}
	} else {
		acctID = xmlCamt053AcctID{Othr: &xmlPacsAcctOthr{Id: otherID}}
	}

	doc := xmlCamt052Document{
		Xmlns: ISO20022Camt052Namespace,
		BkToCstmrAcctRpt: xmlCamt052Root{
			GrpHdr: xmlCamt053GrpHdr{
				MsgId:   msgID,
				CreDtTm: formatRFC3339UTC(creTime),
			},
			Rpt: []xmlCamt052Rpt{{
				Id:           rptID,
				ElctrncSeqNb: strconv.FormatInt(msg.ElectronicSeqNb, 10),
				CreDtTm:      formatRFC3339UTC(rptCreTime),
				Acct: xmlCamt053Acct{
					Id:   acctID,
					Ccy:  cur,
					Svcr: svcr,
				},
				Bal: xmlBals,
				TxsSummry: &xmlCamt052TxsSummry{
					TtlNtries: &xmlCamt052TtlNtries{
						NbOfNtries: strconv.Itoa(len(xmlEntries)),
						Sum:        absSumStr,
						TtlNetNtry: &xmlCamt052NetNtry{
							Amt:       netAmtStr,
							CdtDbtInd: netInd,
						},
					},
					TtlCdtNtries: &xmlCamt052NbAndSum{
						NbOfNtries: strconv.Itoa(creditCount),
						Sum:        cdtSumStr,
					},
					TtlDbtNtries: &xmlCamt052NbAndSum{
						NbOfNtries: strconv.Itoa(debitCount),
						Sum:        dbtSumStr,
					},
				},
				Ntry: xmlEntries,
			}},
		},
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParseISO20022Camt052 parses and strictly validates an ISO 20022 camt.052.001.08 XML document,
// enforcing namespace, GrpHdr, Rpt/Id, ElctrncSeqNb, Acct (IBAN or Othr/Id + ISO 4217 Ccy + optional Svcr BICFI),
// intraday balance types (`OPBD`, `ITBD`, `ITAV`, `XPCD`), `<TxsSummry>` totals, `<Ntry>` items (`BOOK`/`PDNG`,
// `CRDT`/`DBIT`, exact ISO 4217 decimal scale, RFC 4122 UUIDv4 UETR), and `OPBD + sum(BOOK) == ITBD` conservation.
func ParseISO20022Camt052(xmlBytes []byte) (*BankToCustomerAccountReportV08, error) {
	var doc xmlCamt052Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: camt.052 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Camt052Namespace {
		return nil, fmt.Errorf("%w: unexpected camt.052 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Camt052Namespace)
	}

	msgID := strings.TrimSpace(doc.BkToCstmrAcctRpt.GrpHdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing camt.052 GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(doc.BkToCstmrAcctRpt.GrpHdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	if len(doc.BkToCstmrAcctRpt.Rpt) == 0 {
		return nil, fmt.Errorf("%w: missing camt.052 Rpt", ErrInvalidISO20022)
	}

	rawRpt := doc.BkToCstmrAcctRpt.Rpt[0]
	rptID := strings.TrimSpace(rawRpt.Id)
	if rptID == "" {
		return nil, fmt.Errorf("%w: missing camt.052 Rpt.Id", ErrInvalidISO20022)
	}
	seqCount, err := parseStrictPositiveCount(rawRpt.ElctrncSeqNb, "Rpt.ElctrncSeqNb")
	if err != nil {
		return nil, err
	}

	rptCreDt := creDt
	if s := strings.TrimSpace(rawRpt.CreDtTm); s != "" {
		rptCreDt, err = parseRFC3339Strict(s, "Rpt.CreDtTm")
		if err != nil {
			return nil, err
		}
	}

	var rawOther string
	if rawRpt.Acct.Id.Othr != nil {
		rawOther = rawRpt.Acct.Id.Othr.Id
	}
	iban, otherID, err := validateAccountChoice(rawRpt.Acct.Id.IBAN, rawOther, "Rpt.Acct")
	if err != nil {
		return nil, err
	}

	cur := strings.ToUpper(strings.TrimSpace(rawRpt.Acct.Ccy))
	if _, err := CurrencyMinorDigits(cur); err != nil {
		return nil, fmt.Errorf("%w: Rpt.Acct.Ccy: %w", ErrInvalidISO20022, err)
	}

	var svcrBIC string
	if rawRpt.Acct.Svcr != nil {
		svcrBIC = strings.TrimSpace(rawRpt.Acct.Svcr.FinInstnId.BICFI)
		if svcrBIC != "" {
			if err := ValidateBICFI(svcrBIC); err != nil {
				return nil, fmt.Errorf("%w: Rpt.Acct.Svcr.BICFI: %w", ErrInvalidISO20022, err)
			}
		}
	}

	if len(rawRpt.Bal) == 0 {
		return nil, fmt.Errorf("%w: camt.052 Rpt requires at least one Bal element", ErrInvalidISO20022)
	}

	seenBalTypes := make(map[string]struct{}, len(rawRpt.Bal))
	bals := make([]Camt052Balance, 0, len(rawRpt.Bal))
	var hasOPBD, hasITBD bool
	var opbdSigned, itbdSigned int64

	for i, b := range rawRpt.Bal {
		tp := strings.ToUpper(strings.TrimSpace(b.Tp.CdOrPrtry.Cd))
		if !isSupportedCamt052BalType(tp) {
			return nil, fmt.Errorf("%w: Bal[%d] unsupported intraday balance type %q", ErrInvalidISO20022, i, tp)
		}
		if _, dup := seenBalTypes[tp]; dup {
			return nil, fmt.Errorf("%w: duplicate Bal type %q in camt.052 Rpt", ErrInvalidISO20022, tp)
		}
		seenBalTypes[tp] = struct{}{}

		bCur := strings.ToUpper(strings.TrimSpace(b.Amt.Ccy))
		if bCur != cur {
			return nil, fmt.Errorf("%w: Bal[%d] currency %s != report currency %s", ErrInvalidISO20022, i, bCur, cur)
		}
		amtMinor, err := parseNonNegativeMinorAmountExactScale(b.Amt.Value, cur, fmt.Sprintf("Bal[%d].Amt", i))
		if err != nil {
			return nil, err
		}
		ind := strings.ToUpper(strings.TrimSpace(b.CdtDbtInd))
		signed, err := applySignedInd(amtMinor, ind)
		if err != nil {
			return nil, err
		}
		balDt, err := parseISO20022DateOrTime(b.Dt)
		if err != nil {
			return nil, fmt.Errorf("%w: Bal[%d] invalid Dt: %v", ErrInvalidISO20022, i, err)
		}

		switch tp {
		case Camt052BalOpeningBooked:
			hasOPBD = true
			opbdSigned = signed
		case Camt052BalInterimBooked:
			hasITBD = true
			itbdSigned = signed
		}

		bals = append(bals, Camt052Balance{
			TypeCode:          tp,
			Currency:          cur,
			AmountMinor:       amtMinor,
			CreditDebitInd:    ind,
			SignedAmountMinor: signed,
			Date:              balDt,
		})
	}

	seenEntryRefs := make(map[string]struct{}, len(rawRpt.Ntry))
	entries := make([]Camt052Entry, 0, len(rawRpt.Ntry))
	var bookedNetSigned, totalAbsSum, totalNetSigned, creditSum, debitSum int64
	var creditCount, debitCount int

	for i, n := range rawRpt.Ntry {
		ref := strings.TrimSpace(n.NtryRef)
		if ref == "" {
			return nil, fmt.Errorf("%w: camt.052 Ntry[%d] missing NtryRef", ErrInvalidISO20022, i)
		}
		if _, dup := seenEntryRefs[ref]; dup {
			return nil, fmt.Errorf("%w: duplicate NtryRef %q in camt.052", ErrInvalidISO20022, ref)
		}
		seenEntryRefs[ref] = struct{}{}

		eCur := strings.ToUpper(strings.TrimSpace(n.Amt.Ccy))
		if eCur != cur {
			return nil, fmt.Errorf("%w: camt.052 Ntry[%d] currency %s != report currency %s",
				ErrInvalidISO20022, i, eCur, cur)
		}
		amtMinor, err := parseStrictMinorAmountExactScale(n.Amt.Value, cur, fmt.Sprintf("Ntry[%d].Amt", i))
		if err != nil {
			return nil, err
		}
		ind := strings.ToUpper(strings.TrimSpace(n.CdtDbtInd))
		signed, err := applySignedInd(amtMinor, ind)
		if err != nil {
			return nil, err
		}
		sts := strings.ToUpper(n.Sts.code())
		if sts != "BOOK" && sts != "PDNG" {
			return nil, fmt.Errorf("%w: camt.052 Ntry[%d] invalid status %q (expected BOOK or PDNG)",
				ErrInvalidISO20022, i, sts)
		}

		bookDt, err := parseISO20022DateOrTime(n.BookgDt)
		if err != nil {
			return nil, fmt.Errorf("%w: camt.052 Ntry[%d] invalid BookgDt: %v", ErrInvalidISO20022, i, err)
		}
		valDt, err := parseISO20022DateOrTime(n.ValDt)
		if err != nil {
			return nil, fmt.Errorf("%w: camt.052 Ntry[%d] invalid ValDt: %v", ErrInvalidISO20022, i, err)
		}

		var instrID, e2e, txID, uetr, svcrRef, dbtrBIC, cdtrBIC, ustrd string
		svcrRef = strings.TrimSpace(n.AcctSvcrRef)
		ustrd = strings.TrimSpace(n.AddtlNtryInf)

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
						return nil, fmt.Errorf("%w: camt.052 Ntry[%d] UETR: %w", ErrInvalidISO20022, i, err)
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
								return nil, fmt.Errorf("%w: camt.052 Ntry[%d] DbtrAgt.BICFI: %w", ErrInvalidISO20022, i, err)
							}
							dbtrBIC = b
						}
					}
					if td.RltdAgts.CdtrAgt != nil {
						if b := strings.TrimSpace(td.RltdAgts.CdtrAgt.FinInstnId.BICFI); b != "" && cdtrBIC == "" {
							if err := ValidateBICFI(b); err != nil {
								return nil, fmt.Errorf("%w: camt.052 Ntry[%d] CdtrAgt.BICFI: %w", ErrInvalidISO20022, i, err)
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

		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: camt.052 Ntry[%d] missing or invalid UETR: %w", ErrInvalidISO20022, i, err)
		}

		var ok bool
		if totalAbsSum, ok = safeAddInt64(totalAbsSum, amtMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totalNetSigned, ok = safeAddInt64(totalNetSigned, signed); !ok {
			return nil, ErrArithmeticOverflow
		}
		if ind == "CRDT" {
			creditCount++
			if creditSum, ok = safeAddInt64(creditSum, amtMinor); !ok {
				return nil, ErrArithmeticOverflow
			}
		} else {
			debitCount++
			if debitSum, ok = safeAddInt64(debitSum, amtMinor); !ok {
				return nil, ErrArithmeticOverflow
			}
		}
		if sts == "BOOK" {
			if bookedNetSigned, ok = safeAddInt64(bookedNetSigned, signed); !ok {
				return nil, ErrArithmeticOverflow
			}
		}

		entries = append(entries, Camt052Entry{
			EntryRef:          ref,
			Currency:          cur,
			AmountMinor:       amtMinor,
			CreditDebitInd:    ind,
			SignedAmountMinor: signed,
			Status:            sts,
			BookingDate:       bookDt,
			ValueDate:         valDt,
			AcctSvcrRef:       svcrRef,
			InstructionID:     instrID,
			EndToEndID:        e2e,
			TxID:              txID,
			UETR:              uetr,
			DebtorAgentBIC:    dbtrBIC,
			CreditorAgentBIC:  cdtrBIC,
			RemittanceUstrd:   ustrd,
		})
	}

	if hasOPBD && hasITBD {
		expectedITBD, ok := safeAddInt64(opbdSigned, bookedNetSigned)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if expectedITBD != itbdSigned {
			return nil, fmt.Errorf("%w: camt.052 intraday balance conservation failed: OPBD(%d) + booked_delta(%d) == %d != ITBD(%d)",
				ErrInvalidISO20022, opbdSigned, bookedNetSigned, expectedITBD, itbdSigned)
		}
	}

	netAbs := totalNetSigned
	netInd := "CRDT"
	if totalNetSigned < 0 {
		netAbs = -totalNetSigned
		netInd = "DBIT"
	}

	txSummry := &Camt052TransactionsSummary{
		TotalEntriesCount:      len(entries),
		TotalAbsSumMinor:       totalAbsSum,
		TotalNetEntryMinor:     netAbs,
		TotalNetCreditDebitInd: netInd,
		TotalNetSignedMinor:    totalNetSigned,
		CreditEntriesCount:     creditCount,
		CreditSumMinor:         creditSum,
		DebitEntriesCount:      debitCount,
		DebitSumMinor:          debitSum,
	}

	if rawRpt.TxsSummry != nil {
		if rawRpt.TxsSummry.TtlNtries != nil {
			nb, err := parseStrictNonNegativeCount(rawRpt.TxsSummry.TtlNtries.NbOfNtries, "TxsSummry.TtlNtries.NbOfNtries")
			if err != nil {
				return nil, err
			}
			if nb != len(entries) {
				return nil, fmt.Errorf("%w: TxsSummry.TtlNtries.NbOfNtries (%d) != actual Ntry count (%d)",
					ErrInvalidISO20022, nb, len(entries))
			}
			if strings.TrimSpace(rawRpt.TxsSummry.TtlNtries.Sum) != "" {
				parsedSum, err := parseNonNegativeMinorAmountExactScale(
					rawRpt.TxsSummry.TtlNtries.Sum, cur, "TxsSummry.TtlNtries.Sum")
				if err != nil {
					return nil, err
				}
				if parsedSum != totalAbsSum {
					return nil, fmt.Errorf("%w: TxsSummry.TtlNtries.Sum (%d) != computed sum (%d)",
						ErrInvalidISO20022, parsedSum, totalAbsSum)
				}
			}
			if rawRpt.TxsSummry.TtlNtries.TtlNetNtry != nil {
				parsedNetAbs, err := parseNonNegativeMinorAmountExactScale(
					rawRpt.TxsSummry.TtlNtries.TtlNetNtry.Amt, cur, "TxsSummry.TtlNtries.TtlNetNtry.Amt")
				if err != nil {
					return nil, err
				}
				parsedNetSigned, err := applySignedInd(parsedNetAbs, rawRpt.TxsSummry.TtlNtries.TtlNetNtry.CdtDbtInd)
				if err != nil {
					return nil, err
				}
				if parsedNetSigned != totalNetSigned {
					return nil, fmt.Errorf("%w: TxsSummry.TtlNtries.TtlNetNtry (%d) != computed net (%d)",
						ErrInvalidISO20022, parsedNetSigned, totalNetSigned)
				}
			}
		}
		if rawRpt.TxsSummry.TtlCdtNtries != nil {
			nb, err := parseStrictNonNegativeCount(rawRpt.TxsSummry.TtlCdtNtries.NbOfNtries, "TxsSummry.TtlCdtNtries.NbOfNtries")
			if err != nil {
				return nil, err
			}
			if nb != creditCount {
				return nil, fmt.Errorf("%w: TxsSummry.TtlCdtNtries.NbOfNtries (%d) != credit count (%d)",
					ErrInvalidISO20022, nb, creditCount)
			}
			if strings.TrimSpace(rawRpt.TxsSummry.TtlCdtNtries.Sum) != "" {
				parsedCdt, err := parseNonNegativeMinorAmountExactScale(
					rawRpt.TxsSummry.TtlCdtNtries.Sum, cur, "TxsSummry.TtlCdtNtries.Sum")
				if err != nil {
					return nil, err
				}
				if parsedCdt != creditSum {
					return nil, fmt.Errorf("%w: TxsSummry.TtlCdtNtries.Sum (%d) != credit sum (%d)",
						ErrInvalidISO20022, parsedCdt, creditSum)
				}
			}
		}
		if rawRpt.TxsSummry.TtlDbtNtries != nil {
			nb, err := parseStrictNonNegativeCount(rawRpt.TxsSummry.TtlDbtNtries.NbOfNtries, "TxsSummry.TtlDbtNtries.NbOfNtries")
			if err != nil {
				return nil, err
			}
			if nb != debitCount {
				return nil, fmt.Errorf("%w: TxsSummry.TtlDbtNtries.NbOfNtries (%d) != debit count (%d)",
					ErrInvalidISO20022, nb, debitCount)
			}
			if strings.TrimSpace(rawRpt.TxsSummry.TtlDbtNtries.Sum) != "" {
				parsedDbt, err := parseNonNegativeMinorAmountExactScale(
					rawRpt.TxsSummry.TtlDbtNtries.Sum, cur, "TxsSummry.TtlDbtNtries.Sum")
				if err != nil {
					return nil, err
				}
				if parsedDbt != debitSum {
					return nil, fmt.Errorf("%w: TxsSummry.TtlDbtNtries.Sum (%d) != debit sum (%d)",
						ErrInvalidISO20022, parsedDbt, debitSum)
				}
			}
		}
	}

	return &BankToCustomerAccountReportV08{
		MessageID:              msgID,
		CreationDateTime:       creDt,
		ReportID:               rptID,
		ElectronicSeqNb:        int64(seqCount),
		ReportCreationDateTime: rptCreDt,
		AccountIBAN:            iban,
		AccountOtherID:         otherID,
		Currency:               cur,
		ServicerBIC:            svcrBIC,
		Balances:               bals,
		TransactionsSummary:    txSummry,
		Entries:                entries,
	}, nil
}

// ============================================================================
// 6. Capability 2B — Automated Intraday Nostro Target-Band Liquidity Sweep
// ============================================================================

// LiquiditySweepPolicy configures target-band automated intraday Nostro liquidity sweeping & central-bank facility topping.
type LiquiditySweepPolicy struct {
	Currency               string `json:"currency"`
	LowerFloorMinor        int64  `json:"lower_floor_minor"`
	TargetBalanceMinor     int64  `json:"target_balance_minor"`
	UpperBandMinor         int64  `json:"upper_band_minor"`
	MinSweepIncrementMinor int64  `json:"min_sweep_increment_minor"`
	DeskBIC                string `json:"desk_bic"`
	CentralBankBIC         string `json:"central_bank_bic"`
	NostroAccountID        string `json:"nostro_account_id"`
	FacilityAccountID      string `json:"facility_account_id"`
	AllowIntradayRepoDraw  bool   `json:"allow_intraday_repo_draw,omitempty"`
	MaxIntradayRepoMinor   int64  `json:"max_intraday_repo_minor,omitempty"`
	ClearingSystem         string `json:"clearing_system,omitempty"`
}

// LiquiditySweepEvaluation reports the live Nostro target-band evaluation and exact sweep/draw breakdown.
type LiquiditySweepEvaluation struct {
	Currency                    string `json:"currency"`
	Action                      string `json:"action"` // "SWEEP_EXCESS_TO_FACILITY", "DRAW_DEFICIT_FROM_FACILITY", or "WITHIN_TARGET_BAND"
	CurrentNostroMinor          int64  `json:"current_nostro_minor"`
	CurrentFacilityMinor        int64  `json:"current_facility_minor"`
	CurrentRepoLiabilityMinor   int64  `json:"current_repo_liability_minor"`
	LowerFloorMinor             int64  `json:"lower_floor_minor"`
	TargetBalanceMinor          int64  `json:"target_balance_minor"`
	UpperBandMinor              int64  `json:"upper_band_minor"`
	MinSweepIncrementMinor      int64  `json:"min_sweep_increment_minor"`
	RawVarianceFromTargetMinor  int64  `json:"raw_variance_from_target_minor"`
	SweepAmountMinor            int64  `json:"sweep_amount_minor"`
	FacilityTransferMinor       int64  `json:"facility_transfer_minor"`      // excess swept to facility OR deficit drawn from facility
	IntradayRepoDrawMinor       int64  `json:"intraday_repo_draw_minor"`     // shortfall drawn via intraday repo liability
	ProjectedNostroMinor        int64  `json:"projected_nostro_minor"`
	ProjectedFacilityMinor      int64  `json:"projected_facility_minor"`
	ProjectedRepoLiabilityMinor int64  `json:"projected_repo_liability_minor"`
}

// LiquiditySweepExecutionRequest submits an idempotent intraday Nostro target-band sweep / topping execution.
type LiquiditySweepExecutionRequest struct {
	SweepID             string    `json:"sweep_id"`
	UETR                string    `json:"uetr,omitempty"`
	Currency            string    `json:"currency"`
	ExpectedAction      string    `json:"expected_action,omitempty"`
	ExpectedAmountMinor int64     `json:"expected_amount_minor,omitempty"`
	ExecutedAt          time.Time `json:"executed_at,omitempty"`
	Reference           string    `json:"reference,omitempty"`
}

// LiquiditySweepExecutionResult reports atomic Nostro sweep double-entry postings, pacs.009 wire XML, and camt.052 intraday XML.
type LiquiditySweepExecutionResult struct {
	SweepID                  string    `json:"sweep_id"`
	UETR                     string    `json:"uetr"`
	Currency                 string    `json:"currency"`
	Action                   string    `json:"action"`
	SweepAmountMinor         int64     `json:"sweep_amount_minor"`
	FacilityTransferMinor    int64     `json:"facility_transfer_minor"`
	IntradayRepoDrawMinor    int64     `json:"intraday_repo_draw_minor"`
	OpeningNostroMinor       int64     `json:"opening_nostro_minor"`
	ClosingNostroMinor       int64     `json:"closing_nostro_minor"`
	ClosingFacilityMinor     int64     `json:"closing_facility_minor"`
	ClosingRepoLiabilityMinor int64    `json:"closing_repo_liability_minor"`
	LedgerTxID               string    `json:"ledger_tx_id,omitempty"`
	ElectronicSeqNb          int64     `json:"electronic_seq_nb"`
	OutboundPacs009XML       []byte    `json:"outbound_pacs009_xml,omitempty"`
	IntradayCamt052XML       []byte    `json:"intraday_camt052_xml"`
	TrialBalanceOK           bool      `json:"trial_balance_ok"`
	BalanceSheetOK           bool      `json:"balance_sheet_ok"`
	ExecutedAt               time.Time `json:"executed_at"`
	IdempotentReplay         bool      `json:"idempotent_replay"`
}

type liquiditySweepIdemEntry struct {
	fingerprint string
	result      *LiquiditySweepExecutionResult
}

func cloneLiquiditySweepResult(r *LiquiditySweepExecutionResult, replay bool) *LiquiditySweepExecutionResult {
	cp := *r
	if len(r.OutboundPacs009XML) > 0 {
		cp.OutboundPacs009XML = append([]byte(nil), r.OutboundPacs009XML...)
	}
	if len(r.IntradayCamt052XML) > 0 {
		cp.IntradayCamt052XML = append([]byte(nil), r.IntradayCamt052XML...)
	}
	cp.IdempotentReplay = replay
	return &cp
}

func validateSweepAccountRef(rawAcct, expectedLedgerID, fieldName string) (string, error) {
	acct := strings.TrimSpace(rawAcct)
	if acct == "" {
		return expectedLedgerID, nil
	}
	if strings.HasPrefix(strings.ToLower(acct), "fx:") {
		if strings.ToLower(acct) != expectedLedgerID {
			return "", fmt.Errorf("%w: %s %q does not match expected currency account %q",
				ErrInvalidLiquiditySweepPolicy, fieldName, acct, expectedLedgerID)
		}
		return expectedLedgerID, nil
	}
	// Accept valid IBAN or ISO 20022 Othr/Id (<= 34 chars)
	if ValidateIBAN(acct) == nil {
		norm, err := normalizeIBANElectronic(acct)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %w", ErrInvalidLiquiditySweepPolicy, fieldName, err)
		}
		return norm, nil
	}
	if len(acct) > 34 {
		return "", fmt.Errorf("%w: %s %q exceeds ISO 20022 Max34Text limit", ErrInvalidLiquiditySweepPolicy, fieldName, acct)
	}
	return acct, nil
}

// ConfigureLiquiditySweepPolicy validates and registers a target-band Nostro liquidity sweep policy on FXTreasuryDesk.
func (d *FXTreasuryDesk) ConfigureLiquiditySweepPolicy(policy LiquiditySweepPolicy) error {
	ccy := strings.ToUpper(strings.TrimSpace(policy.Currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return fmt.Errorf("%w: currency: %w", ErrInvalidLiquiditySweepPolicy, err)
	}
	if policy.LowerFloorMinor < 0 {
		return fmt.Errorf("%w: lower_floor_minor (%d) must be >= 0", ErrInvalidLiquiditySweepPolicy, policy.LowerFloorMinor)
	}
	if policy.LowerFloorMinor >= policy.TargetBalanceMinor {
		return fmt.Errorf("%w: require lower_floor_minor (%d) < target_balance_minor (%d)",
			ErrInvalidLiquiditySweepPolicy, policy.LowerFloorMinor, policy.TargetBalanceMinor)
	}
	if policy.TargetBalanceMinor >= policy.UpperBandMinor {
		return fmt.Errorf("%w: require target_balance_minor (%d) < upper_band_minor (%d)",
			ErrInvalidLiquiditySweepPolicy, policy.TargetBalanceMinor, policy.UpperBandMinor)
	}
	if policy.MinSweepIncrementMinor <= 0 {
		return fmt.Errorf("%w: min_sweep_increment_minor (%d) must be > 0",
			ErrInvalidLiquiditySweepPolicy, policy.MinSweepIncrementMinor)
	}
	if policy.MaxIntradayRepoMinor < 0 {
		return fmt.Errorf("%w: max_intraday_repo_minor (%d) must be >= 0",
			ErrInvalidLiquiditySweepPolicy, policy.MaxIntradayRepoMinor)
	}

	cbBIC := strings.TrimSpace(policy.CentralBankBIC)
	if err := ValidateBICFI(cbBIC); err != nil {
		return fmt.Errorf("%w: central_bank_bic: %w", ErrInvalidLiquiditySweepPolicy, err)
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.subLedgers[ccy]; !ok {
		return fmt.Errorf("%w: %s is not configured on desk %s", ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}

	deskBIC := strings.TrimSpace(policy.DeskBIC)
	if deskBIC == "" {
		deskBIC = d.cfg.InstitutionBIC
	}
	if err := ValidateBICFI(deskBIC); err != nil {
		return fmt.Errorf("%w: desk_bic: %w", ErrInvalidLiquiditySweepPolicy, err)
	}

	nostroRef, err := validateSweepAccountRef(policy.NostroAccountID, FXNostroReserveAccountID(ccy), "nostro_account_id")
	if err != nil {
		return err
	}
	facilityRef, err := validateSweepAccountRef(policy.FacilityAccountID, FXCentralBankFacilityAccountID(ccy), "facility_account_id")
	if err != nil {
		return err
	}

	norm := LiquiditySweepPolicy{
		Currency:               ccy,
		LowerFloorMinor:        policy.LowerFloorMinor,
		TargetBalanceMinor:     policy.TargetBalanceMinor,
		UpperBandMinor:         policy.UpperBandMinor,
		MinSweepIncrementMinor: policy.MinSweepIncrementMinor,
		DeskBIC:                deskBIC,
		CentralBankBIC:         cbBIC,
		NostroAccountID:        nostroRef,
		FacilityAccountID:      facilityRef,
		AllowIntradayRepoDraw:  policy.AllowIntradayRepoDraw,
		MaxIntradayRepoMinor:   policy.MaxIntradayRepoMinor,
		ClearingSystem:         strings.ToUpper(strings.TrimSpace(policy.ClearingSystem)),
	}
	d.sweepPolicies[ccy] = &norm
	return nil
}

// GetLiquiditySweepPolicy returns a copy of the configured LiquiditySweepPolicy for currency.
func (d *FXTreasuryDesk) GetLiquiditySweepPolicy(currency string) (LiquiditySweepPolicy, bool) {
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	d.mu.RLock()
	defer d.mu.RUnlock()
	p, ok := d.sweepPolicies[ccy]
	if !ok {
		return LiquiditySweepPolicy{}, false
	}
	return *p, true
}

// FundCentralBankFacility funds `fx:<ccy>:asset:central_bank_facility` balanced against treasury clearing/funding
// (`Dr central_bank_facility` / `Cr counterparty_clearing`), enforcing idempotency by `idempotencyKey`.
func (d *FXTreasuryDesk) FundCentralBankFacility(idempotencyKey, currency string, amountMinor int64) error {
	idem := strings.TrimSpace(idempotencyKey)
	if idem == "" {
		return fmt.Errorf("%w: idempotencyKey is required", ErrInvalidTxID)
	}
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	if amountMinor <= 0 {
		return fmt.Errorf("%w: FundCentralBankFacility amountMinor (%d) must be > 0", ErrUnbalancedPostings, amountMinor)
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return fmt.Errorf("%w: %q is not configured on desk %s", ErrUnsupportedCurrency, currency, d.cfg.DeskID)
	}

	txID := fmt.Sprintf("cb-facility-fund-%s-%s", strings.ToLower(ccy), idem)
	_, err := sub.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: txID,
		ExternalRef:    idem,
		Description:    fmt.Sprintf("Fund %s central bank reserve facility (%s)", ccy, idem),
		Timestamp:      time.Now().UTC(),
		Postings: []Posting{
			{
				AccountID:   FXCentralBankFacilityAccountID(ccy),
				Type:        EntryDebit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "central bank reserve facility funding " + idem,
			},
			{
				AccountID:   FXCounterpartyClearingAccountID(ccy),
				Type:        EntryCredit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "treasury reserve facility funding source " + idem,
			},
		},
	})
	return err
}

func (d *FXTreasuryDesk) evaluateIntradayLiquiditySweepLocked(ccy string) (*LiquiditySweepEvaluation, *LiquiditySweepPolicy, error) {
	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q is not configured on desk %s", ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}
	pol, ok := d.sweepPolicies[ccy]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s", ErrLiquiditySweepPolicyNotFound, ccy)
	}

	nostroMinor := sub.Balance(FXNostroReserveAccountID(ccy))
	facilityMinor := sub.Balance(FXCentralBankFacilityAccountID(ccy))
	repoLiabMinor := sub.Balance(FXIntradayRepoLiabilityAccountID(ccy))
	rawVariance := nostroMinor - pol.TargetBalanceMinor

	eval := &LiquiditySweepEvaluation{
		Currency:                    ccy,
		Action:                      LiquiditySweepActionWithinTargetBand,
		CurrentNostroMinor:          nostroMinor,
		CurrentFacilityMinor:        facilityMinor,
		CurrentRepoLiabilityMinor:   repoLiabMinor,
		LowerFloorMinor:             pol.LowerFloorMinor,
		TargetBalanceMinor:          pol.TargetBalanceMinor,
		UpperBandMinor:              pol.UpperBandMinor,
		MinSweepIncrementMinor:      pol.MinSweepIncrementMinor,
		RawVarianceFromTargetMinor:  rawVariance,
		ProjectedNostroMinor:        nostroMinor,
		ProjectedFacilityMinor:      facilityMinor,
		ProjectedRepoLiabilityMinor: repoLiabMinor,
	}

	if nostroMinor > pol.UpperBandMinor {
		excess := nostroMinor - pol.TargetBalanceMinor
		sweepMinor := roundDownToIntegralMultiple(excess, pol.MinSweepIncrementMinor)
		if sweepMinor > 0 {
			projFac, ok := safeAddInt64(facilityMinor, sweepMinor)
			if !ok {
				return nil, nil, ErrArithmeticOverflow
			}
			eval.Action = LiquiditySweepActionExcessToFacility
			eval.SweepAmountMinor = sweepMinor
			eval.FacilityTransferMinor = sweepMinor
			eval.ProjectedNostroMinor = nostroMinor - sweepMinor
			eval.ProjectedFacilityMinor = projFac
		}
		return eval, pol, nil
	}

	if nostroMinor < pol.LowerFloorMinor {
		deficit := pol.TargetBalanceMinor - nostroMinor
		drawTotal, err := roundUpToIntegralMultiple(deficit, pol.MinSweepIncrementMinor)
		if err != nil {
			return nil, nil, err
		}
		fromFacility := drawTotal
		if facilityMinor < fromFacility {
			fromFacility = facilityMinor
		}
		shortfall := drawTotal - fromFacility
		if shortfall > 0 {
			if !pol.AllowIntradayRepoDraw {
				return nil, nil, fmt.Errorf("%w: %s Nostro deficit draw requires %d, central_bank_facility has %d and intraday repo is disabled",
					ErrInsufficientFacilityLiquidity, ccy, drawTotal, facilityMinor)
			}
			projRepo, ok := safeAddInt64(repoLiabMinor, shortfall)
			if !ok {
				return nil, nil, ErrArithmeticOverflow
			}
			if pol.MaxIntradayRepoMinor > 0 && projRepo > pol.MaxIntradayRepoMinor {
				return nil, nil, fmt.Errorf("%w: %s intraday repo draw %d would push repo liability %d above cap %d",
					ErrInsufficientFacilityLiquidity, ccy, shortfall, projRepo, pol.MaxIntradayRepoMinor)
			}
			eval.ProjectedRepoLiabilityMinor = projRepo
		}
		projNostro, ok := safeAddInt64(nostroMinor, drawTotal)
		if !ok {
			return nil, nil, ErrArithmeticOverflow
		}
		eval.Action = LiquiditySweepActionDrawDeficitFromFacility
		eval.SweepAmountMinor = drawTotal
		eval.FacilityTransferMinor = fromFacility
		eval.IntradayRepoDrawMinor = shortfall
		eval.ProjectedNostroMinor = projNostro
		eval.ProjectedFacilityMinor = facilityMinor - fromFacility
	}

	return eval, pol, nil
}

// EvaluateIntradayLiquiditySweep inspects live `fx:<ccy>:nostro_reserve` against the configured `[LowerFloorMinor, UpperBandMinor]`
// policy and computes the exact `SWEEP_EXCESS_TO_FACILITY`, `DRAW_DEFICIT_FROM_FACILITY` (using `central_bank_facility` first
// and `intraday_repo_facility` for any shortfall when `AllowIntradayRepoDraw == true`), or `WITHIN_TARGET_BAND` action.
func (d *FXTreasuryDesk) EvaluateIntradayLiquiditySweep(currency string) (*LiquiditySweepEvaluation, error) {
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	eval, _, err := d.evaluateIntradayLiquiditySweepLocked(ccy)
	return eval, err
}

func computeLiquiditySweepFingerprint(req LiquiditySweepExecutionRequest) string {
	return strings.Join([]string{
		strings.TrimSpace(req.SweepID),
		strings.TrimSpace(req.UETR),
		strings.ToUpper(strings.TrimSpace(req.Currency)),
		strings.ToUpper(strings.TrimSpace(req.ExpectedAction)),
		strconv.FormatInt(req.ExpectedAmountMinor, 10),
		strings.TrimSpace(req.Reference),
	}, "|")
}

// ExecuteIntradayLiquiditySweep executes an atomic, `SweepID`-idempotent double-entry Nostro liquidity sweep or deficit draw,
// emitting both an outbound ISO 20022 `pacs.009.001.08` sweep/draw instruction XML and a real-time ISO 20022 `camt.052.001.08`
// intraday account report XML (`OPBD` -> `ITBD` + `ITAV`), while preserving strict `TrialBalance` & `BalanceSheet` conservation.
func (d *FXTreasuryDesk) ExecuteIntradayLiquiditySweep(req LiquiditySweepExecutionRequest) (*LiquiditySweepExecutionResult, error) {
	sweepID := strings.TrimSpace(req.SweepID)
	if sweepID == "" {
		return nil, fmt.Errorf("%w: sweep_id is required", ErrInvalidTxID)
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, err
	}

	uetr := strings.TrimSpace(req.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, err
		}
	} else {
		uetr = DeterministicUETR(fmt.Sprintf("fx-liquidity-sweep:%s:%s", ccy, sweepID))
	}

	fp := computeLiquiditySweepFingerprint(req)

	d.mu.Lock()
	defer d.mu.Unlock()

	if existing, exists := d.sweepRuns[sweepID]; exists {
		if existing.fingerprint != fp {
			return nil, fmt.Errorf("%w: sweep_id=%q reused with mutated parameters", ErrLiquiditySweepConflict, sweepID)
		}
		return cloneLiquiditySweepResult(existing.result, true), nil
	}

	eval, pol, err := d.evaluateIntradayLiquiditySweepLocked(ccy)
	if err != nil {
		return nil, err
	}

	if expAct := strings.ToUpper(strings.TrimSpace(req.ExpectedAction)); expAct != "" && expAct != eval.Action {
		return nil, fmt.Errorf("%w: expected_action %q != evaluated action %q", ErrLiquiditySweepConflict, expAct, eval.Action)
	}
	if req.ExpectedAmountMinor < 0 || (req.ExpectedAmountMinor > 0 && req.ExpectedAmountMinor != eval.SweepAmountMinor) {
		return nil, fmt.Errorf("%w: expected_amount_minor (%d) != evaluated sweep_amount_minor (%d)",
			ErrLiquiditySweepConflict, req.ExpectedAmountMinor, eval.SweepAmountMinor)
	}

	executedAt := req.ExecutedAt
	if executedAt.IsZero() {
		executedAt = time.Now().UTC()
	}

	sub := d.subLedgers[ccy]
	nostroLedgerID := FXNostroReserveAccountID(ccy)
	facilityLedgerID := FXCentralBankFacilityAccountID(ccy)
	repoLedgerID := FXIntradayRepoLiabilityAccountID(ccy)
	openingNostro := eval.CurrentNostroMinor

	var outboundPacs009 []byte
	var camtEntries []Camt052Entry
	var committedTxID string

	if eval.Action == LiquiditySweepActionExcessToFacility {
		sttlmDt := executedAt.UTC().Format("2006-01-02")
		var dbtrIBAN, cdtrIBAN string
		if ValidateIBAN(pol.NostroAccountID) == nil {
			dbtrIBAN = pol.NostroAccountID
		}
		if ValidateIBAN(pol.FacilityAccountID) == nil {
			cdtrIBAN = pol.FacilityAccountID
		}
		outboundPacs009, err = EncodeISO20022Pacs009(ISO20022Pacs009Message{
			MsgID:               "PACS009-SWEEP-" + sweepID,
			CreationDateTime:    executedAt,
			SettlementDate:      sttlmDt,
			SettlementMethod:    "INDA",
			ClearingSystem:      pol.ClearingSystem,
			InstructingAgentBIC: pol.DeskBIC,
			InstructedAgentBIC:  pol.CentralBankBIC,
			Transactions: []ISO20022Pacs009Tx{{
				InstructionID:       "INSTR-SWEEP-" + sweepID,
				EndToEndID:          "E2E-SWEEP-" + sweepID,
				TxID:                "TX-SWEEP-" + sweepID,
				UETR:                uetr,
				AmountMinor:         eval.SweepAmountMinor,
				Currency:            ccy,
				DebtorFIBIC:         pol.DeskBIC,
				DebtorFIName:        d.cfg.InstitutionName,
				CreditorFIBIC:       pol.CentralBankBIC,
				DebtorAccountIBAN:   dbtrIBAN,
				CreditorAccountIBAN: cdtrIBAN,
				RemittanceInfo:      fmt.Sprintf("Intraday Nostro excess sweep to central bank facility (%s)", sweepID),
			}},
		})
		if err != nil {
			return nil, err
		}

		txID := "fx-sweep-" + sweepID
		committed, err := sub.CommitTransaction(Transaction{
			TxID:           txID,
			IdempotencyKey: txID,
			ExternalRef:    uetr,
			Description:    fmt.Sprintf("Sweep excess %s Nostro liquidity to central bank facility (%s)", ccy, sweepID),
			Timestamp:      executedAt,
			Metadata: map[string]string{
				"sweep_id":     sweepID,
				"sweep_action": eval.Action,
				"uetr":         uetr,
			},
			Postings: []Posting{
				{
					AccountID:   facilityLedgerID,
					Type:        EntryDebit,
					AmountCents: eval.SweepAmountMinor,
					AmountMinor: eval.SweepAmountMinor,
					Currency:    ccy,
					Memo:        "sweep excess nostro into central bank facility " + sweepID,
				},
				{
					AccountID:   nostroLedgerID,
					Type:        EntryCredit,
					AmountCents: eval.SweepAmountMinor,
					AmountMinor: eval.SweepAmountMinor,
					Currency:    ccy,
					Memo:        "sweep excess nostro outflow " + sweepID,
				},
			},
		})
		if err != nil {
			return nil, err
		}
		committedTxID = committed.TxID

		camtEntries = []Camt052Entry{{
			EntryRef:          "NTRY-" + sweepID,
			Currency:          ccy,
			AmountMinor:       eval.SweepAmountMinor,
			CreditDebitInd:    "DBIT",
			SignedAmountMinor: -eval.SweepAmountMinor,
			Status:            "BOOK",
			BookingDate:       executedAt,
			ValueDate:         executedAt,
			AcctSvcrRef:       "SVCR-" + sweepID,
			InstructionID:     "INSTR-SWEEP-" + sweepID,
			EndToEndID:        "E2E-SWEEP-" + sweepID,
			TxID:              committed.TxID,
			UETR:              uetr,
			DebtorAgentBIC:    pol.DeskBIC,
			CreditorAgentBIC:  pol.CentralBankBIC,
			RemittanceUstrd:   "Intraday excess Nostro sweep to central bank facility",
		}}
	} else if eval.Action == LiquiditySweepActionDrawDeficitFromFacility {
		sttlmDt := executedAt.UTC().Format("2006-01-02")
		var dbtrIBAN, cdtrIBAN string
		if ValidateIBAN(pol.FacilityAccountID) == nil {
			dbtrIBAN = pol.FacilityAccountID
		}
		if ValidateIBAN(pol.NostroAccountID) == nil {
			cdtrIBAN = pol.NostroAccountID
		}
		outboundPacs009, err = EncodeISO20022Pacs009(ISO20022Pacs009Message{
			MsgID:               "PACS009-DRAW-" + sweepID,
			CreationDateTime:    executedAt,
			SettlementDate:      sttlmDt,
			SettlementMethod:    "INDA",
			ClearingSystem:      pol.ClearingSystem,
			InstructingAgentBIC: pol.DeskBIC,
			InstructedAgentBIC:  pol.CentralBankBIC,
			Transactions: []ISO20022Pacs009Tx{{
				InstructionID:       "INSTR-DRAW-" + sweepID,
				EndToEndID:          "E2E-DRAW-" + sweepID,
				TxID:                "TX-DRAW-" + sweepID,
				UETR:                uetr,
				AmountMinor:         eval.SweepAmountMinor,
				Currency:            ccy,
				DebtorFIBIC:         pol.CentralBankBIC,
				CreditorFIBIC:       pol.DeskBIC,
				CreditorFIName:      d.cfg.InstitutionName,
				DebtorAccountIBAN:   dbtrIBAN,
				CreditorAccountIBAN: cdtrIBAN,
				RemittanceInfo:      fmt.Sprintf("Intraday Nostro deficit liquidity draw from central bank facility (%s)", sweepID),
			}},
		})
		if err != nil {
			return nil, err
		}

		postings := []Posting{
			{
				AccountID:   nostroLedgerID,
				Type:        EntryDebit,
				AmountCents: eval.SweepAmountMinor,
				AmountMinor: eval.SweepAmountMinor,
				Currency:    ccy,
				Memo:        "top up nostro from central bank liquidity facility " + sweepID,
			},
		}
		if eval.FacilityTransferMinor > 0 {
			postings = append(postings, Posting{
				AccountID:   facilityLedgerID,
				Type:        EntryCredit,
				AmountCents: eval.FacilityTransferMinor,
				AmountMinor: eval.FacilityTransferMinor,
				Currency:    ccy,
				Memo:        "draw central bank reserve facility " + sweepID,
			})
		}
		if eval.IntradayRepoDrawMinor > 0 {
			postings = append(postings, Posting{
				AccountID:   repoLedgerID,
				Type:        EntryCredit,
				AmountCents: eval.IntradayRepoDrawMinor,
				AmountMinor: eval.IntradayRepoDrawMinor,
				Currency:    ccy,
				Memo:        "draw central bank intraday repo facility " + sweepID,
			})
		}

		txID := "fx-sweep-" + sweepID
		committed, err := sub.CommitTransaction(Transaction{
			TxID:           txID,
			IdempotencyKey: txID,
			ExternalRef:    uetr,
			Description:    fmt.Sprintf("Draw %s central bank facility/repo to top up Nostro (%s)", ccy, sweepID),
			Timestamp:      executedAt,
			Metadata: map[string]string{
				"sweep_id":     sweepID,
				"sweep_action": eval.Action,
				"uetr":         uetr,
			},
			Postings: postings,
		})
		if err != nil {
			return nil, err
		}
		committedTxID = committed.TxID

		camtEntries = []Camt052Entry{{
			EntryRef:          "NTRY-" + sweepID,
			Currency:          ccy,
			AmountMinor:       eval.SweepAmountMinor,
			CreditDebitInd:    "CRDT",
			SignedAmountMinor: eval.SweepAmountMinor,
			Status:            "BOOK",
			BookingDate:       executedAt,
			ValueDate:         executedAt,
			AcctSvcrRef:       "SVCR-" + sweepID,
			InstructionID:     "INSTR-DRAW-" + sweepID,
			EndToEndID:        "E2E-DRAW-" + sweepID,
			TxID:              committed.TxID,
			UETR:              uetr,
			DebtorAgentBIC:    pol.CentralBankBIC,
			CreditorAgentBIC:  pol.DeskBIC,
			RemittanceUstrd:   "Intraday Nostro deficit draw from central bank facility",
		}}
	}

	closingNostro := sub.Balance(nostroLedgerID)
	closingFacility := sub.Balance(facilityLedgerID)
	closingRepo := sub.Balance(repoLedgerID)

	d.camt052Seq[ccy]++
	seqNb := d.camt052Seq[ccy]

	var rptIBAN, rptOther string
	if ValidateIBAN(pol.NostroAccountID) == nil {
		rptIBAN = pol.NostroAccountID
	} else {
		rptOther = pol.NostroAccountID
	}

	camt052XML, err := EncodeISO20022Camt052(BankToCustomerAccountReportV08{
		MessageID:              "CAMT052-MSG-" + sweepID,
		CreationDateTime:       executedAt,
		ReportID:               "CAMT052-RPT-" + sweepID,
		ElectronicSeqNb:        seqNb,
		ReportCreationDateTime: executedAt,
		AccountIBAN:            rptIBAN,
		AccountOtherID:         rptOther,
		Currency:               ccy,
		ServicerBIC:            pol.CentralBankBIC,
		Balances: []Camt052Balance{
			{
				TypeCode:          Camt052BalOpeningBooked,
				Currency:          ccy,
				SignedAmountMinor: openingNostro,
				Date:              executedAt,
			},
			{
				TypeCode:          Camt052BalInterimBooked,
				Currency:          ccy,
				SignedAmountMinor: closingNostro,
				Date:              executedAt,
			},
			{
				TypeCode:          Camt052BalInterimAvailable,
				Currency:          ccy,
				SignedAmountMinor: closingNostro,
				Date:              executedAt,
			},
		},
		Entries: camtEntries,
	})
	if err != nil {
		return nil, err
	}

	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor
	bs, bsErr := sub.BalanceSheet(ccy, time.Time{})
	bsOK := bsErr == nil && bs.Balanced

	res := &LiquiditySweepExecutionResult{
		SweepID:                   sweepID,
		UETR:                      uetr,
		Currency:                  ccy,
		Action:                    eval.Action,
		SweepAmountMinor:          eval.SweepAmountMinor,
		FacilityTransferMinor:     eval.FacilityTransferMinor,
		IntradayRepoDrawMinor:     eval.IntradayRepoDrawMinor,
		OpeningNostroMinor:        openingNostro,
		ClosingNostroMinor:        closingNostro,
		ClosingFacilityMinor:      closingFacility,
		ClosingRepoLiabilityMinor: closingRepo,
		LedgerTxID:                committedTxID,
		ElectronicSeqNb:           seqNb,
		OutboundPacs009XML:        outboundPacs009,
		IntradayCamt052XML:        camt052XML,
		TrialBalanceOK:            tbOK,
		BalanceSheetOK:            bsOK,
		ExecutedAt:                executedAt,
		IdempotentReplay:          false,
	}
	d.sweepRuns[sweepID] = &liquiditySweepIdemEntry{
		fingerprint: fp,
		result:      res,
	}
	return cloneLiquiditySweepResult(res, false), nil
}
