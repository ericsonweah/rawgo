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
// 1. Constants, Segregated Account IDs & Error Sentinels (v0.7.0)
// ============================================================================

const (
	// ISDA SIMM Risk Classes.
	SIMMRiskClassFX               = "FX"
	SIMMRiskClassGIRR             = "GIRR"
	SIMMRiskClassCreditQualifying = "CREDIT_Q"

	// ISDA SIMM Sensitivity Margin Kinds.
	SIMMSensitivityDelta     = "DELTA"
	SIMMSensitivityVega      = "VEGA"
	SIMMSensitivityCurvature = "CURVATURE"

	// BCBS-IOSCO UMR Segregated Initial Margin Actions.
	SIMMActionPostIM            = "POST_IM"
	SIMMActionReleasePostedIM   = "RELEASE_POSTED_IM"
	SIMMActionCallIM            = "CALL_IM"
	SIMMActionReturnHeldIM      = "RETURN_HELD_IM"
	SIMMActionWithinMTANoAction = "WITHIN_MTA_NO_ACTION"

	// Default BCBS-IOSCO UMR Phase 5/6 Parameters (in 2-decimal USD minor units / cents).
	DefaultUMRThresholdUSDMinor int64 = 50_000_000_00 // $50,000,000.00 regulatory IM threshold
	DefaultUMRMTAUSDMinor       int64 = 500_000_00    // $500,000.00 minimum transfer amount

	// ISO 20022 Payment Cancellation & Investigation Resolution XML Namespaces.
	ISO20022Camt056Namespace = "urn:iso:std:iso:20022:tech:xsd:camt.056.001.08"
	ISO20022Camt029Namespace = "urn:iso:std:iso:20022:tech:xsd:camt.029.001.09"

	// ISO 20022 camt.056.001.08 Cancellation Reason Codes (ExternalCancellationReason1Code).
	RecallReasonDuplicate           = "DUPL"
	RecallReasonFraud               = "FRAD"
	RecallReasonTech                = "TECH"
	RecallReasonWrongAmount         = "AM09"
	RecallReasonRequestedByCustomer = "CUST"

	// ISO 20022 camt.029.001.09 Investigation Resolution Confirmation Codes (ExternalInvestigationExecutionConfirmation1Code).
	Camt029StatusCancelled     = "CNCL"
	Camt029StatusPartialReturn = "PDCR"
	Camt029StatusRejected      = "RJCR"
	Camt029StatusPending       = "PDNG"

	// ISO 20022 camt.029.001.09 Cancellation Status Reason Codes (PaymentCancellationRejection2Code / External).
	Camt029ReasonLegalDecision        = "LEGL"
	Camt029ReasonNoAnswerFromCustomer = "NOAS"
	Camt029ReasonCustomerRefusal      = "CUST"
	Camt029ReasonAlreadyReturned      = "ARDT"
	Camt029ReasonAccountClosed        = "AC04"
	Camt029ReasonInsufficientFunds    = "AM04"

	// Stateful Payment Recall Lifecycle Statuses on FXTreasuryDesk.
	RecallStatusOpen             = "OPEN"
	RecallStatusResolvedReturned = "RESOLVED_RETURNED"
	RecallStatusResolvedRejected = "RESOLVED_REJECTED"
)

var (
	// ErrInvalidSIMMRequest indicates malformed sensitivities, currencies, risk classes, kinds, or SIMM parameters.
	ErrInvalidSIMMRequest = errors.New("ledger: invalid ISDA SIMM initial margin calculation request")
	// ErrInvalidUMRAgreement indicates invalid thresholds, BICs, currency, or rehypothecation flags on UMRCustodianAgreement.
	ErrInvalidUMRAgreement = errors.New("ledger: invalid BCBS-IOSCO UMR segregated custodian agreement")
	// ErrUMRRehypothecationForbidden indicates an attempt to permit rehypothecation of segregated UMR initial margin.
	ErrUMRRehypothecationForbidden = errors.New("ledger: BCBS-IOSCO UMR strictly prohibits rehypothecation of segregated initial margin")
	// ErrDuplicateUMRAgreement indicates a UMR AgreementID was re-registered with conflicting terms.
	ErrDuplicateUMRAgreement = errors.New("ledger: UMR custodian agreement already registered with conflicting specification")
	// ErrUMRAgreementNotFound indicates the referenced UMR AgreementID is not registered on FXTreasuryDesk.
	ErrUMRAgreementNotFound = errors.New("ledger: UMR custodian agreement not found")
	// ErrSIMMTransferConflict indicates a SIMM TransferID was reused with mutated parameters or operation.
	ErrSIMMTransferConflict = errors.New("ledger: SIMM initial margin transfer ID reused with conflicting parameters")
	// ErrInsufficientSIMMCollateral indicates a SIMM release exceeds the segregated custodian IM balance.
	ErrInsufficientSIMMCollateral = errors.New("ledger: insufficient segregated SIMM custodian collateral balance for release")

	// ErrInvalidRecallRequest indicates missing or malformed fields in a camt.056 / camt.029 recall request.
	ErrInvalidRecallRequest = errors.New("ledger: invalid ISO 20022 payment recall or resolution request")
	// ErrRecallTargetNotFound indicates the underlying pacs.009 / PvP wire settlement could not be found on the desk.
	ErrRecallTargetNotFound = errors.New("ledger: underlying settled wire not found for camt.056 recall")
	// ErrRecallNotFound indicates the referenced RecallID does not exist on FXTreasuryDesk.
	ErrRecallNotFound = errors.New("ledger: payment recall record not found")
	// ErrRecallConflict indicates a RecallID was reused with conflicting underlying wire or cancellation parameters.
	ErrRecallConflict = errors.New("ledger: payment recall ID reused with conflicting parameters")
	// ErrDuplicateActiveRecall indicates an open camt.056 recall already exists for the target UETR.
	ErrDuplicateActiveRecall = errors.New("ledger: another active open payment recall already exists for UETR")
	// ErrRecallStateConflict indicates an illegal state transition on an already-resolved recall or returned wire.
	ErrRecallStateConflict = errors.New("ledger: payment recall resolution conflicts with current recall state")
)

// FXSIMMCustodianPostedAccountID returns the segregated third-party custodian asset account ID for posted UMR IM
// (`fx:<ccy>:asset:simm_im_custodian_posted`).
func FXSIMMCustodianPostedAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":asset:simm_im_custodian_posted"
}

// FXSIMMPledgedNostroReserveAccountID returns the dedicated pledged reserve asset account ID for UMR IM
// (`fx:<ccy>:asset:simm_im_pledged_reserve`).
func FXSIMMPledgedNostroReserveAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":asset:simm_im_pledged_reserve"
}

// FXSIMMThirdPartyCustodyAccountID returns the bankruptcy-remote third-party custody asset account ID for held UMR IM
// (`fx:<ccy>:asset:simm_im_thirdparty_custody`).
func FXSIMMThirdPartyCustodyAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":asset:simm_im_thirdparty_custody"
}

// FXSIMMSegregatedObligationAccountID returns the segregated return-obligation liability account ID for held UMR IM
// (`fx:<ccy>:liability:simm_im_segregated_obligation`).
func FXSIMMSegregatedObligationAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":liability:simm_im_segregated_obligation"
}

// FXRecallClaimPendingAccountID returns the dedicated suspense tracking asset account ID for open camt.056 recalls
// (`fx:<ccy>:asset:recall_claim_pending`).
func FXRecallClaimPendingAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":asset:recall_claim_pending"
}

// FXRecallReturnFeeAccountID returns the dedicated expense account ID for correspondent recall return fee deductions
// (`fx:<ccy>:expense:recall_return_fee`).
func FXRecallReturnFeeAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":expense:recall_return_fee"
}

// ExecuteCLSPvPSettlement aliases ExecutePvPSettlement for CLS-style atomic FX PvP workflows.
func (d *FXTreasuryDesk) ExecuteCLSPvPSettlement(req PvPSettlementRequest) (*PvPSettlementResult, error) {
	return d.ExecutePvPSettlement(req)
}

// ============================================================================
// 2. Capability 1 — BCBS-IOSCO UMR Segregated Initial Margin (ISDA SIMM)
// ============================================================================

// SIMMSensitivity represents a signed risk-factor sensitivity input in BaseCurrency minor units.
type SIMMSensitivity struct {
	SensitivityID   string `json:"sensitivity_id"`
	RiskClass       string `json:"risk_class"`          // "FX", "GIRR", or "CREDIT_Q"
	Bucket          string `json:"bucket"`              // e.g. "FX_LIQUID", "FX_ILLIQUID", "USD", "EUR", "JPY", "IG_CORP"
	RiskFactor      string `json:"risk_factor"`         // e.g. "EURUSD", "USDJPY", "USD_OIS", "CDX_IG"
	Tenor           string `json:"tenor,omitempty"`     // e.g. "2W", "1M", "3M", "6M", "1Y", "2Y", "3Y", "5Y", "10Y", "15Y", "20Y", "30Y"
	Currency        string `json:"currency,omitempty"`  // underlying risk currency (ISO 4217)
	AmountBaseMinor int64  `json:"amount_base_minor"`   // signed sensitivity in BaseCurrency minor units
	Kind            string `json:"kind"`                // "DELTA", "VEGA", or "CURVATURE"
}

// SIMMParameters configures regulatory ISDA SIMM risk weights, concentration thresholds, within/cross-bucket
// correlations, cross-risk-class correlations, UMR threshold, MTA, and transfer rounding.
// All weights and correlations are expressed in integer basis points (10_000 bps == 1.0000 == 100%).
type SIMMParameters struct {
	// FX risk weights (bps).
	FXDeltaRiskWeightByBucketBps map[string]int64 `json:"fx_delta_rw_by_bucket_bps"`
	FXDefaultDeltaRiskWeightBps  int64            `json:"fx_default_delta_rw_bps"`
	FXVegaRiskWeightBps          int64            `json:"fx_vega_rw_bps"`
	FXCurvatureRiskWeightBps     int64            `json:"fx_curvature_rw_bps"`

	// GIRR risk weights (bps).
	GIRRTenorDeltaRiskWeightsBps  map[string]int64 `json:"girr_tenor_delta_rw_bps"`
	GIRRDefaultDeltaRiskWeightBps int64            `json:"girr_default_delta_rw_bps"`
	GIRRVegaRiskWeightBps         int64            `json:"girr_vega_rw_bps"`
	GIRRCurvatureRiskWeightBps    int64            `json:"girr_curvature_rw_bps"`

	// Credit Qualifying risk weights (bps).
	CreditDeltaRiskWeightByBucketBps map[string]int64 `json:"credit_delta_rw_by_bucket_bps"`
	CreditDefaultDeltaRiskWeightBps  int64            `json:"credit_default_delta_rw_bps"`
	CreditVegaRiskWeightBps          int64            `json:"credit_vega_rw_bps"`
	CreditCurvatureRiskWeightBps     int64            `json:"credit_curvature_rw_bps"`

	// Concentration thresholds T_b in BaseCurrency minor units:
	// ConcentrationFactor = max(1, sqrt(|sum WS| / T_b)).
	ConcentrationThresholdByBucketMinor map[string]int64 `json:"concentration_threshold_by_bucket_minor"`
	DefaultConcentrationThresholdMinor  map[string]int64 `json:"default_concentration_threshold_minor"`
	FactorConcentrationThresholdMinor   map[string]int64 `json:"factor_concentration_threshold_minor,omitempty"`

	// Within-bucket correlations rho_{kl} in basis points ([-10_000, 10_000]).
	FXWithinBucketRhoBps             int64                       `json:"fx_within_bucket_rho_bps"`
	GIRRWithinBucketSameTenorRhoBps  int64                       `json:"girr_within_bucket_same_tenor_rho_bps"`
	GIRRWithinBucketCrossTenorRhoBps map[string]map[string]int64 `json:"girr_within_bucket_cross_tenor_rho_bps"`
	GIRRDefaultWithinBucketRhoBps    int64                       `json:"girr_default_within_bucket_rho_bps"`
	CreditWithinBucketRhoBps         int64                       `json:"credit_within_bucket_rho_bps"`

	// Cross-bucket correlations gamma_{bc} in basis points ([-10_000, 10_000]).
	FXCrossBucketGammaBps     int64 `json:"fx_cross_bucket_gamma_bps"`
	GIRRCrossBucketGammaBps   int64 `json:"girr_cross_bucket_gamma_bps"`
	CreditCrossBucketGammaBps int64 `json:"credit_cross_bucket_gamma_bps"`

	// Cross-risk-class correlation matrix psi_{r,r'} in basis points ([-10_000, 10_000]).
	CrossRiskClassPsiBps map[string]map[string]int64 `json:"cross_risk_class_psi_bps"`

	// BCBS-IOSCO UMR threshold, MTA, and rounding in BaseCurrency minor units.
	UMRThresholdMinor int64 `json:"umr_threshold_minor"`
	MTAMinor          int64 `json:"mta_minor"`
	RoundingMinor     int64 `json:"rounding_minor"`
}

var defaultGIRRTenorYears = map[string]float64{
	"2W":  14.0 / 365.0,
	"1M":  1.0 / 12.0,
	"3M":  0.25,
	"6M":  0.50,
	"1Y":  1.0,
	"2Y":  2.0,
	"3Y":  3.0,
	"5Y":  5.0,
	"10Y": 10.0,
	"15Y": 15.0,
	"20Y": 20.0,
	"30Y": 30.0,
}

func buildDefaultGIRRCrossTenorCorrelations() map[string]map[string]int64 {
	tenors := []string{"2W", "1M", "3M", "6M", "1Y", "2Y", "3Y", "5Y", "10Y", "15Y", "20Y", "30Y"}
	// Calibrated ISDA SIMM GIRR cross-tenor correlation table in integer bps (symmetric, floored at 4000 bps = 0.40).
	out := make(map[string]map[string]int64, len(tenors))
	for _, t1 := range tenors {
		out[t1] = make(map[string]int64, len(tenors))
		y1 := defaultGIRRTenorYears[t1]
		for _, t2 := range tenors {
			if t1 == t2 {
				out[t1][t2] = 10_000
				continue
			}
			y2 := defaultGIRRTenorYears[t2]
			minY := y1
			if y2 < minY {
				minY = y2
			}
			diff := math.Abs(y1 - y2)
			// ISDA SIMM curve correlation decay exp(-0.03 * |T_k - T_l| / min(T_k, T_l)) floored at 0.40
			rho := math.Exp(-0.03 * diff / minY)
			if rho < 0.40 {
				rho = 0.40
			}
			bps := int64(math.Round(rho * 10_000))
			if bps > 9900 {
				bps = 9900
			}
			out[t1][t2] = bps
		}
	}
	return out
}

// DefaultSIMMParameters returns deterministic ISDA SIMM v2.6-aligned regulatory risk weights,
// concentration thresholds, within/cross-bucket correlations, cross-risk-class correlations,
// $50,000,000.00 UMR threshold, and $500,000.00 MTA (in USD minor units / cents).
func DefaultSIMMParameters() SIMMParameters {
	return SIMMParameters{
		FXDeltaRiskWeightByBucketBps: map[string]int64{
			"FX_LIQUID":   780,  // 7.80%
			"FX_ILLIQUID": 1100, // 11.00%
		},
		FXDefaultDeltaRiskWeightBps: 850,  // 8.50%
		FXVegaRiskWeightBps:         3000, // 30.00%
		FXCurvatureRiskWeightBps:    5000, // 50.00%

		GIRRTenorDeltaRiskWeightsBps: map[string]int64{
			"2W":  111,
			"1M":  106,
			"3M":  95,
			"6M":  74,
			"1Y":  69,
			"2Y":  68,
			"3Y":  70,
			"5Y":  71,
			"10Y": 74,
			"15Y": 75,
			"20Y": 78,
			"30Y": 79,
		},
		GIRRDefaultDeltaRiskWeightBps: 75,
		GIRRVegaRiskWeightBps:         2100, // 21.00%
		GIRRCurvatureRiskWeightBps:    5000, // 50.00%

		CreditDeltaRiskWeightByBucketBps: map[string]int64{
			"IG_SOVEREIGN": 85,
			"IG_FIN":       115,
			"IG_CORP":      130,
			"HY":           350,
		},
		CreditDefaultDeltaRiskWeightBps: 150,
		CreditVegaRiskWeightBps:         3500, // 35.00%
		CreditCurvatureRiskWeightBps:    5000, // 50.00%

		ConcentrationThresholdByBucketMinor: map[string]int64{
			"FX_LIQUID":    250_000_000_00, // $250M
			"FX_ILLIQUID":  50_000_000_00,  // $50M
			"USD":          300_000_000_00, // $300M
			"EUR":          300_000_000_00, // $300M
			"JPY":          200_000_000_00, // $200M
			"GBP":          200_000_000_00, // $200M
			"CHF":          150_000_000_00, // $150M
			"IG_SOVEREIGN": 150_000_000_00, // $150M
			"IG_FIN":       100_000_000_00, // $100M
			"IG_CORP":      100_000_000_00, // $100M
			"HY":           40_000_000_00,  // $40M
		},
		DefaultConcentrationThresholdMinor: map[string]int64{
			SIMMRiskClassFX:               100_000_000_00, // $100M
			SIMMRiskClassGIRR:             150_000_000_00, // $150M
			SIMMRiskClassCreditQualifying: 80_000_000_00,  // $80M
		},

		FXWithinBucketRhoBps:             5000, // 0.50
		GIRRWithinBucketSameTenorRhoBps:  9820, // 0.982 sub-curve correlation
		GIRRWithinBucketCrossTenorRhoBps: buildDefaultGIRRCrossTenorCorrelations(),
		GIRRDefaultWithinBucketRhoBps:    6500, // 0.65
		CreditWithinBucketRhoBps:         5500, // 0.55

		FXCrossBucketGammaBps:     5000, // 0.50
		GIRRCrossBucketGammaBps:   2700, // 0.27 ISDA SIMM cross-currency GIRR correlation
		CreditCrossBucketGammaBps: 4200, // 0.42

		CrossRiskClassPsiBps: map[string]map[string]int64{
			SIMMRiskClassFX: {
				SIMMRiskClassFX:               10_000,
				SIMMRiskClassGIRR:             2700, // 0.27
				SIMMRiskClassCreditQualifying: 2800, // 0.28
			},
			SIMMRiskClassGIRR: {
				SIMMRiskClassFX:               2700, // 0.27
				SIMMRiskClassGIRR:             10_000,
				SIMMRiskClassCreditQualifying: 1900, // 0.19
			},
			SIMMRiskClassCreditQualifying: {
				SIMMRiskClassFX:               2800, // 0.28
				SIMMRiskClassGIRR:             1900, // 0.19
				SIMMRiskClassCreditQualifying: 10_000,
			},
		},

		UMRThresholdMinor: DefaultUMRThresholdUSDMinor,
		MTAMinor:          DefaultUMRMTAUSDMinor,
		RoundingMinor:     1,
	}
}

// SIMMCalculationRequest specifies sensitivities, parameters, and current segregated custodian IM balances
// for ComputeSIMMInitialMargin.
type SIMMCalculationRequest struct {
	PortfolioID                  string              `json:"portfolio_id,omitempty"`
	BaseCurrency                 string              `json:"base_currency"`
	Sensitivities                []SIMMSensitivity   `json:"sensitivities"`
	Parameters                   *SIMMParameters     `json:"parameters,omitempty"`
	UMRThresholdMinorOverride    *int64              `json:"umr_threshold_minor_override,omitempty"`
	MTAMinorOverride             *int64              `json:"mta_minor_override,omitempty"`
	RoundingMinorOverride        *int64              `json:"rounding_minor_override,omitempty"`
	Direction                    CollateralDirection `json:"direction,omitempty"` // defaults to "POSTED"
	CurrentPostedIMMinor         int64               `json:"current_posted_im_minor,omitempty"`
	CurrentHeldIMMinor           int64               `json:"current_held_im_minor,omitempty"`
	CSAVariationMarginPostedMinor int64              `json:"csa_variation_margin_posted_minor,omitempty"` // ignored per UMR segregation!
	CSAVariationMarginHeldMinor   int64              `json:"csa_variation_margin_held_minor,omitempty"`   // ignored per UMR segregation!
}

// SIMMBucketMargin reports the audited weighted sensitivity, concentration amplification, and K_b margin for one bucket.
type SIMMBucketMargin struct {
	RiskClass                    string `json:"risk_class"`
	Kind                         string `json:"kind"`
	Bucket                       string `json:"bucket"`
	FactorCount                  int    `json:"factor_count"`
	UnconcentratedNetWSMinor     int64  `json:"unconcentrated_net_ws_minor"`
	NetWeightedSensitivityMinor  int64  `json:"net_weighted_sensitivity_minor"`
	ConcentrationThresholdMinor  int64  `json:"concentration_threshold_minor"`
	ConcentrationFactorBps       int64  `json:"concentration_factor_bps"` // >= 10_000 (10_000 == 1.0000x)
	BucketMarginMinor            int64  `json:"bucket_margin_minor"`
}

// SIMMRiskClassMargin summarizes Delta, Vega, Curvature, and total Initial Margin for one SIMM risk class.
type SIMMRiskClassMargin struct {
	RiskClass             string `json:"risk_class"`
	UndiversifiedBucketIM int64  `json:"undiversified_bucket_im_minor"`
	DeltaMarginMinor      int64  `json:"delta_margin_minor"`
	VegaMarginMinor       int64  `json:"vega_margin_minor"`
	CurvatureMarginMinor  int64  `json:"curvature_margin_minor"`
	TotalRiskClassIMMinor int64  `json:"total_risk_class_im_minor"`
}

// SIMMCalculationResult reports exact conservative ceiling-rounded ISDA SIMM Initial Margin,
// UMR threshold application, segregated transfer amounts, and BCBS-IOSCO zero-VM-offset segregation status.
type SIMMCalculationResult struct {
	PortfolioID                   string                         `json:"portfolio_id,omitempty"`
	AgreementID                   string                         `json:"agreement_id,omitempty"`
	CounterpartyID                string                         `json:"counterparty_id,omitempty"`
	BaseCurrency                  string                         `json:"base_currency"`
	BucketResults                 []SIMMBucketMargin             `json:"bucket_results"`
	RiskClassMargins              map[string]SIMMRiskClassMargin `json:"risk_class_margins"`
	UndiversifiedIMSumMinor       int64                          `json:"undiversified_im_sum_minor"`
	DiversificationBenefitMinor   int64                          `json:"diversification_benefit_minor"`
	GrossIMMinor                  int64                          `json:"gross_im_minor"`
	UMRThresholdMinor             int64                          `json:"umr_threshold_minor"`
	RequiredSegregatedIMMinor     int64                          `json:"required_segregated_im_minor"`
	MTAMinor                      int64                          `json:"mta_minor"`
	RoundingMinor                 int64                          `json:"rounding_minor"`
	CurrentPostedIMMinor          int64                          `json:"current_posted_im_minor"`
	CurrentHeldIMMinor            int64                          `json:"current_held_im_minor"`
	AdditionalPostIMMinor         int64                          `json:"additional_post_im_minor"`
	ReleasePostedIMMinor          int64                          `json:"release_posted_im_minor"`
	AdditionalCallIMMinor         int64                          `json:"additional_call_im_minor"`
	ReleaseHeldIMMinor            int64                          `json:"release_held_im_minor"`
	Direction                     CollateralDirection            `json:"direction"`
	Action                        string                         `json:"action"`
	RequiredTransferMinor         int64                          `json:"required_transfer_minor"`
	IgnoredCSAVariationMarginMinor int64                         `json:"ignored_csa_variation_margin_minor"`
	VMOffsetAppliedMinor           int64                         `json:"vm_offset_applied_minor"`
	UMRSegregatedFromVM            bool                          `json:"umr_segregated_from_vm"`
	RehypothecationAllowed         bool                          `json:"rehypothecation_allowed"`
	AuditHashHex                   string                        `json:"audit_hash_hex"`
}

var (
	simmBigOne  = big.NewInt(1)
	simmBig100  = big.NewInt(100)
	simmBig1e4  = big.NewInt(10_000)
	simmBig1e6  = big.NewInt(1_000_000)
	simmBig1e10 = big.NewInt(10_000_000_000)
	simmBig1e12 = big.NewInt(1_000_000_000_000)
	simmBig1e24 = new(big.Int).Mul(big.NewInt(1_000_000_000_000), big.NewInt(1_000_000_000_000))
)

// ceilDivBigPositive returns ceil(num / den) for num >= 0 and den > 0.
func ceilDivBigPositive(num, den *big.Int) *big.Int {
	if num.Sign() <= 0 {
		return big.NewInt(0)
	}
	quo, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() > 0 {
		quo.Add(quo, simmBigOne)
	}
	return quo
}

// ceilSqrtBigInt returns exact integer ceiling ceil(sqrt(n)) for n >= 0.
func ceilSqrtBigInt(n *big.Int) *big.Int {
	if n.Sign() <= 0 {
		return big.NewInt(0)
	}
	rt := new(big.Int).Sqrt(n)
	sq := new(big.Int).Mul(rt, rt)
	if sq.Cmp(n) < 0 {
		rt.Add(rt, simmBigOne)
	}
	return rt
}

// ceilSqrtRatToInt64 computes exact mathematical ceiling ceil(sqrt(max(0, r))) using the identity:
// for any real x > 0 and integer m >= 1, sqrt(x) <= m <=> x <= m^2 <=> ceil(x) <= m^2 <=> ceil(sqrt(ceil(x))) <= m.
func ceilSqrtRatToInt64(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() <= 0 {
		return 0, nil
	}
	ceilRad := ceilDivBigPositive(r.Num(), r.Denom())
	res := ceilSqrtBigInt(ceilRad)
	if !res.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return res.Int64(), nil
}

func isSupportedSIMMRiskClass(rc string) bool {
	switch rc {
	case SIMMRiskClassFX, SIMMRiskClassGIRR, SIMMRiskClassCreditQualifying:
		return true
	default:
		return false
	}
}

func isSupportedSIMMKind(kind string) bool {
	switch kind {
	case SIMMSensitivityDelta, SIMMSensitivityVega, SIMMSensitivityCurvature:
		return true
	default:
		return false
	}
}

func resolveSIMMRiskWeightBps(params *SIMMParameters, riskClass, kind, bucket, tenor string) (int64, error) {
	var rw int64
	switch riskClass {
	case SIMMRiskClassFX:
		switch kind {
		case SIMMSensitivityDelta:
			if v, ok := params.FXDeltaRiskWeightByBucketBps[bucket]; ok {
				rw = v
			} else {
				rw = params.FXDefaultDeltaRiskWeightBps
			}
		case SIMMSensitivityVega:
			rw = params.FXVegaRiskWeightBps
		case SIMMSensitivityCurvature:
			rw = params.FXCurvatureRiskWeightBps
		}
	case SIMMRiskClassGIRR:
		switch kind {
		case SIMMSensitivityDelta:
			if v, ok := params.GIRRTenorDeltaRiskWeightsBps[tenor]; ok {
				rw = v
			} else {
				rw = params.GIRRDefaultDeltaRiskWeightBps
			}
		case SIMMSensitivityVega:
			rw = params.GIRRVegaRiskWeightBps
		case SIMMSensitivityCurvature:
			rw = params.GIRRCurvatureRiskWeightBps
		}
	case SIMMRiskClassCreditQualifying:
		switch kind {
		case SIMMSensitivityDelta:
			if v, ok := params.CreditDeltaRiskWeightByBucketBps[bucket]; ok {
				rw = v
			} else {
				rw = params.CreditDefaultDeltaRiskWeightBps
			}
		case SIMMSensitivityVega:
			rw = params.CreditVegaRiskWeightBps
		case SIMMSensitivityCurvature:
			rw = params.CreditCurvatureRiskWeightBps
		}
	}
	if rw <= 0 {
		return 0, fmt.Errorf("%w: non-positive SIMM risk weight (%d bps) for %s/%s/%s/%s",
			ErrInvalidSIMMRequest, rw, riskClass, kind, bucket, tenor)
	}
	return rw, nil
}

func resolveSIMMConcentrationThresholdMinor(params *SIMMParameters, riskClass, bucket string) (int64, error) {
	if params.ConcentrationThresholdByBucketMinor != nil {
		if v, ok := params.ConcentrationThresholdByBucketMinor[riskClass+":"+bucket]; ok {
			if v <= 0 {
				return 0, fmt.Errorf("%w: concentration threshold for %s:%s (%d) must be > 0",
					ErrInvalidSIMMRequest, riskClass, bucket, v)
			}
			return v, nil
		}
		if v, ok := params.ConcentrationThresholdByBucketMinor[bucket]; ok {
			if v <= 0 {
				return 0, fmt.Errorf("%w: concentration threshold for bucket %s (%d) must be > 0",
					ErrInvalidSIMMRequest, bucket, v)
			}
			return v, nil
		}
	}
	if params.DefaultConcentrationThresholdMinor != nil {
		if v, ok := params.DefaultConcentrationThresholdMinor[riskClass]; ok {
			if v <= 0 {
				return 0, fmt.Errorf("%w: default concentration threshold for %s (%d) must be > 0",
					ErrInvalidSIMMRequest, riskClass, v)
			}
			return v, nil
		}
	}
	return 0, fmt.Errorf("%w: missing concentration threshold T_b for %s bucket %q",
		ErrInvalidSIMMRequest, riskClass, bucket)
}

func validateCorrelationBps(val int64, label string) error {
	if val < -10_000 || val > 10_000 {
		return fmt.Errorf("%w: %s correlation %d bps outside [-10000, 10000]", ErrInvalidSIMMRequest, label, val)
	}
	return nil
}

func resolveSIMMWithinBucketRhoBps(params *SIMMParameters, riskClass string, rfA, tenorA, rfB, tenorB string) (int64, error) {
	var rho int64
	switch riskClass {
	case SIMMRiskClassFX:
		rho = params.FXWithinBucketRhoBps
	case SIMMRiskClassGIRR:
		if tenorA != "" && tenorA == tenorB {
			// Distinct sub-curves (e.g. OIS vs SOFR) at identical tenor
			rho = params.GIRRWithinBucketSameTenorRhoBps
			if rho == 0 {
				rho = 9820
			}
		} else {
			found := false
			if params.GIRRWithinBucketCrossTenorRhoBps != nil {
				if row, ok := params.GIRRWithinBucketCrossTenorRhoBps[tenorA]; ok {
					if v, ok2 := row[tenorB]; ok2 {
						rho = v
						found = true
					}
				}
				if !found {
					if row, ok := params.GIRRWithinBucketCrossTenorRhoBps[tenorB]; ok {
						if v, ok2 := row[tenorA]; ok2 {
							rho = v
							found = true
						}
					}
				}
			}
			if !found {
				rho = params.GIRRDefaultWithinBucketRhoBps
			}
			// Apply sub-curve discount if different curve families at different tenors
			if rfA != rfB && params.GIRRWithinBucketSameTenorRhoBps > 0 && params.GIRRWithinBucketSameTenorRhoBps < 10_000 {
				rho = (rho * params.GIRRWithinBucketSameTenorRhoBps) / 10_000
			}
		}
	case SIMMRiskClassCreditQualifying:
		rho = params.CreditWithinBucketRhoBps
	}
	if err := validateCorrelationBps(rho, riskClass+" within-bucket rho"); err != nil {
		return 0, err
	}
	return rho, nil
}

func resolveSIMMCrossBucketGammaBps(params *SIMMParameters, riskClass string) (int64, error) {
	var gamma int64
	switch riskClass {
	case SIMMRiskClassFX:
		gamma = params.FXCrossBucketGammaBps
	case SIMMRiskClassGIRR:
		gamma = params.GIRRCrossBucketGammaBps
	case SIMMRiskClassCreditQualifying:
		gamma = params.CreditCrossBucketGammaBps
	}
	if err := validateCorrelationBps(gamma, riskClass+" cross-bucket gamma"); err != nil {
		return 0, err
	}
	return gamma, nil
}

func resolveSIMMCrossRiskClassPsiBps(params *SIMMParameters, rcA, rcB string) (int64, error) {
	if rcA == rcB {
		return 10_000, nil
	}
	var psi int64
	found := false
	if params.CrossRiskClassPsiBps != nil {
		if row, ok := params.CrossRiskClassPsiBps[rcA]; ok {
			if v, ok2 := row[rcB]; ok2 {
				psi = v
				found = true
			}
		}
		if !found {
			if row, ok := params.CrossRiskClassPsiBps[rcB]; ok {
				if v, ok2 := row[rcA]; ok2 {
					psi = v
					found = true
				}
			}
		}
	}
	if err := validateCorrelationBps(psi, fmt.Sprintf("psi(%s,%s)", rcA, rcB)); err != nil {
		return 0, err
	}
	return psi, nil
}

// computeConcentrationFactorScaled6 computes ceil(10^6 * max(1, sqrt(|absWS0Num / 10000| / thresholdMinor)))
// where absWS0Num == |sum(s_k * RW_k)| (so |sum WS^(0)| == absWS0Num / 10000).
func computeConcentrationFactorScaled6(absWS0Num *big.Int, thresholdMinor int64) *big.Int {
	// |sum WS^(0)| <= T_b  <=>  absWS0Num <= T_b * 10000
	denomThreshold := new(big.Int).Mul(big.NewInt(thresholdMinor), simmBig1e4)
	if absWS0Num.Cmp(denomThreshold) <= 0 {
		return big.NewInt(1_000_000)
	}
	// rad = ceil(absWS0Num * 10^12 / (T_b * 10000))
	radNum := new(big.Int).Mul(absWS0Num, simmBig1e12)
	radCeil := ceilDivBigPositive(radNum, denomThreshold)
	rt := ceilSqrtBigInt(radCeil)
	if rt.Cmp(simmBig1e6) < 0 {
		return big.NewInt(1_000_000)
	}
	return rt
}

type simmFactorAgg struct {
	key        string
	riskFactor string
	tenor      string
	netSensBig *big.Int
	rwBps      int64
	ws0Num     *big.Int // s_k * rwBps (represents WS_k^(0) * 10^4)
	crScaled6  *big.Int // CR_k * 10^6
	wsScaled10 *big.Int // s_k * rwBps * crScaled6 (represents WS_k * 10^10)
}

type simmBucketComputed struct {
	bucket      string
	summary     SIMMBucketMargin
	varNum24    *big.Int // exact K_b^2 * 10^24 (>= 0)
	kScaled12   *big.Int // ceil(K_b * 10^12)
	sScaled12   *big.Int // clamped S_b * 10^12 in [-kScaled12, +kScaled12]
	crScaled6   *big.Int // bucket CR_b * 10^6
}

// ComputeSIMMInitialMargin executes an auditable, deterministic ISDA SIMM Initial Margin aggregation:
//   - Nets identical risk factors within each `(RiskClass, Kind, Bucket, RiskFactor, Tenor)` tuple.
//   - Applies regulatory risk weights `RW_k` and concentration factors `CR_b = max(1, sqrt(|sum WS| / T_b))`.
//   - Aggregates within each bucket (`K_b = sqrt(max(0, sum_k WS_k^2 + sum_{k!=l} rho_{kl} f_{kl} WS_k WS_l))`),
//     across buckets within each risk class (`Delta + Vega + Curvature`), and across risk classes
//     (`IM_total = sqrt(max(0, sum_r IM_r^2 + sum_{r!=r'} psi_{r,r'} IM_r IM_{r'}))`).
//   - Uses conservative integer / `math/big` ceiling rounding to `int64` minor units, subtracts `UMRThresholdMinor`
//     (floored at 0), applies `MTAMinor` and `RoundingMinor`, and strictly enforces BCBS-IOSCO UMR segregation
//     (zero CSA Variation Margin offset and `RehypothecationAllowed: false`).
func ComputeSIMMInitialMargin(req SIMMCalculationRequest) (*SIMMCalculationResult, error) {
	baseCur := strings.ToUpper(strings.TrimSpace(req.BaseCurrency))
	if _, err := CurrencyMinorDigits(baseCur); err != nil {
		return nil, fmt.Errorf("%w: base_currency: %w", ErrInvalidSIMMRequest, err)
	}
	if len(req.Sensitivities) == 0 {
		return nil, fmt.Errorf("%w: sensitivities slice must not be empty", ErrInvalidSIMMRequest)
	}
	if req.CurrentPostedIMMinor < 0 || req.CurrentHeldIMMinor < 0 {
		return nil, fmt.Errorf("%w: current segregated IM balances cannot be negative (posted=%d held=%d)",
			ErrInvalidSIMMRequest, req.CurrentPostedIMMinor, req.CurrentHeldIMMinor)
	}

	dir := CollateralDirection(strings.ToUpper(strings.TrimSpace(string(req.Direction))))
	if dir == "" {
		dir = CollateralPosted
	}
	if dir != CollateralPosted && dir != CollateralHeld {
		return nil, fmt.Errorf("%w: invalid direction %q (expected POSTED or HELD)", ErrInvalidSIMMRequest, req.Direction)
	}

	params := DefaultSIMMParameters()
	if req.Parameters != nil {
		params = *req.Parameters
	}

	umrThreshold := params.UMRThresholdMinor
	if req.UMRThresholdMinorOverride != nil {
		umrThreshold = *req.UMRThresholdMinorOverride
	}
	mtaMinor := params.MTAMinor
	if req.MTAMinorOverride != nil {
		mtaMinor = *req.MTAMinorOverride
	}
	roundingMinor := params.RoundingMinor
	if req.RoundingMinorOverride != nil {
		roundingMinor = *req.RoundingMinorOverride
	}
	if roundingMinor == 0 {
		roundingMinor = 1
	}
	if umrThreshold < 0 {
		return nil, fmt.Errorf("%w: umr_threshold_minor (%d) must be >= 0", ErrInvalidSIMMRequest, umrThreshold)
	}
	if mtaMinor < 0 {
		return nil, fmt.Errorf("%w: mta_minor (%d) must be >= 0", ErrInvalidSIMMRequest, mtaMinor)
	}
	if roundingMinor < 0 {
		return nil, fmt.Errorf("%w: rounding_minor (%d) must be > 0", ErrInvalidSIMMRequest, roundingMinor)
	}

	// Validate and group sensitivities by RiskClass -> Kind -> Bucket -> (RiskFactor, Tenor)
	seenSensID := make(map[string]struct{}, len(req.Sensitivities))
	grouped := make(map[string]map[string]map[string]map[string]*simmFactorAgg)

	for i, raw := range req.Sensitivities {
		sID := strings.TrimSpace(raw.SensitivityID)
		if sID == "" {
			return nil, fmt.Errorf("%w: sensitivity[%d] sensitivity_id is required", ErrInvalidSIMMRequest, i)
		}
		if _, dup := seenSensID[sID]; dup {
			return nil, fmt.Errorf("%w: duplicate sensitivity_id %q", ErrInvalidSIMMRequest, sID)
		}
		seenSensID[sID] = struct{}{}

		rc := strings.ToUpper(strings.TrimSpace(raw.RiskClass))
		if !isSupportedSIMMRiskClass(rc) {
			return nil, fmt.Errorf("%w: sensitivity[%d] (%s) unsupported risk_class %q",
				ErrInvalidSIMMRequest, i, sID, raw.RiskClass)
		}
		kind := strings.ToUpper(strings.TrimSpace(raw.Kind))
		if !isSupportedSIMMKind(kind) {
			return nil, fmt.Errorf("%w: sensitivity[%d] (%s) unsupported kind %q (expected DELTA, VEGA, or CURVATURE)",
				ErrInvalidSIMMRequest, i, sID, raw.Kind)
		}
		bucket := strings.ToUpper(strings.TrimSpace(raw.Bucket))
		if bucket == "" {
			return nil, fmt.Errorf("%w: sensitivity[%d] (%s) bucket is required", ErrInvalidSIMMRequest, i, sID)
		}
		rf := strings.ToUpper(strings.TrimSpace(raw.RiskFactor))
		if rf == "" {
			return nil, fmt.Errorf("%w: sensitivity[%d] (%s) risk_factor is required", ErrInvalidSIMMRequest, i, sID)
		}
		tenor := strings.ToUpper(strings.TrimSpace(raw.Tenor))
		if rawCur := strings.TrimSpace(raw.Currency); rawCur != "" {
			if _, err := CurrencyMinorDigits(rawCur); err != nil {
				return nil, fmt.Errorf("%w: sensitivity[%d] (%s) currency: %w", ErrInvalidSIMMRequest, i, sID, err)
			}
		}
		if raw.AmountBaseMinor == math.MinInt64 {
			return nil, ErrArithmeticOverflow
		}

		if grouped[rc] == nil {
			grouped[rc] = make(map[string]map[string]map[string]*simmFactorAgg)
		}
		if grouped[rc][kind] == nil {
			grouped[rc][kind] = make(map[string]map[string]*simmFactorAgg)
		}
		if grouped[rc][kind][bucket] == nil {
			grouped[rc][kind][bucket] = make(map[string]*simmFactorAgg)
		}
		fKey := rf + "|" + tenor
		agg := grouped[rc][kind][bucket][fKey]
		if agg == nil {
			agg = &simmFactorAgg{
				key:        fKey,
				riskFactor: rf,
				tenor:      tenor,
				netSensBig: big.NewInt(0),
			}
			grouped[rc][kind][bucket][fKey] = agg
		}
		agg.netSensBig.Add(agg.netSensBig, big.NewInt(raw.AmountBaseMinor))
	}

	riskClassOrder := []string{SIMMRiskClassFX, SIMMRiskClassGIRR, SIMMRiskClassCreditQualifying}
	kindOrder := []string{SIMMSensitivityDelta, SIMMSensitivityVega, SIMMSensitivityCurvature}

	var allBucketResults []SIMMBucketMargin
	riskClassMargins := make(map[string]SIMMRiskClassMargin, len(riskClassOrder))
	activeRiskClasses := make([]string, 0, len(riskClassOrder))
	var undiversifiedSum int64

	for _, rc := range riskClassOrder {
		kindMap := grouped[rc]
		if len(kindMap) == 0 {
			continue
		}
		rcSummary := SIMMRiskClassMargin{RiskClass: rc}

		for _, kind := range kindOrder {
			bucketMap := kindMap[kind]
			if len(bucketMap) == 0 {
				continue
			}

			bucketNames := make([]string, 0, len(bucketMap))
			for bName := range bucketMap {
				bucketNames = append(bucketNames, bName)
			}
			sort.Strings(bucketNames)

			computedBuckets := make([]simmBucketComputed, 0, len(bucketNames))

			for _, bName := range bucketNames {
				fMap := bucketMap[bName]
				fKeys := make([]string, 0, len(fMap))
				for fk := range fMap {
					fKeys = append(fKeys, fk)
				}
				sort.Strings(fKeys)

				tB, err := resolveSIMMConcentrationThresholdMinor(&params, rc, bName)
				if err != nil {
					return nil, err
				}

				factors := make([]*simmFactorAgg, 0, len(fKeys))
				sumWS0Num := big.NewInt(0) // sum(s_k * RW_k)

				for _, fk := range fKeys {
					fa := fMap[fk]
					rwBps, err := resolveSIMMRiskWeightBps(&params, rc, kind, bName, fa.tenor)
					if err != nil {
						return nil, err
					}
					fa.rwBps = rwBps
					fa.ws0Num = new(big.Int).Mul(fa.netSensBig, big.NewInt(rwBps))
					sumWS0Num.Add(sumWS0Num, fa.ws0Num)
					factors = append(factors, fa)
				}

				absSumWS0Num := new(big.Int).Abs(sumWS0Num)
				bucketCR6 := computeConcentrationFactorScaled6(absSumWS0Num, tB)

				hasDistinctFactorCR := false
				sumWSScaled10 := big.NewInt(0)

				for _, fa := range factors {
					cr6 := bucketCR6
					if params.FactorConcentrationThresholdMinor != nil {
						if fT, ok := params.FactorConcentrationThresholdMinor[fa.riskFactor]; ok {
							if fT <= 0 {
								return nil, fmt.Errorf("%w: factor concentration threshold for %s (%d) must be > 0",
									ErrInvalidSIMMRequest, fa.riskFactor, fT)
							}
							cr6 = computeConcentrationFactorScaled6(new(big.Int).Abs(fa.ws0Num), fT)
							if cr6.Cmp(bucketCR6) != 0 {
								hasDistinctFactorCR = true
							}
						}
					}
					fa.crScaled6 = cr6
					fa.wsScaled10 = new(big.Int).Mul(fa.ws0Num, cr6)
					sumWSScaled10.Add(sumWSScaled10, fa.wsScaled10)
				}

				// Accumulate V_b * 10^24 = 10000 * sum_k (wsScaled10_k^2) + 2 * sum_{k<l} rhoBps_{kl} * f_{kl} * wsScaled10_k * wsScaled10_l
				varNum24 := big.NewInt(0)
				term := new(big.Int)
				for i := 0; i < len(factors); i++ {
					fk := factors[i]
					if fk.wsScaled10.Sign() == 0 {
						continue
					}
					term.Mul(fk.wsScaled10, fk.wsScaled10)
					term.Mul(term, simmBig1e4)
					varNum24.Add(varNum24, term)

					for j := i + 1; j < len(factors); j++ {
						fl := factors[j]
						if fl.wsScaled10.Sign() == 0 {
							continue
						}
						rhoBps, err := resolveSIMMWithinBucketRhoBps(
							&params, rc, fk.riskFactor, fk.tenor, fl.riskFactor, fl.tenor,
						)
						if err != nil {
							return nil, err
						}
						if rhoBps == 0 {
							continue
						}
						term.Mul(fk.wsScaled10, fl.wsScaled10)
						term.Mul(term, big.NewInt(2*rhoBps))
						if hasDistinctFactorCR && fk.crScaled6.Cmp(fl.crScaled6) != 0 {
							minCR, maxCR := fk.crScaled6, fl.crScaled6
							if minCR.Cmp(maxCR) > 0 {
								minCR, maxCR = maxCR, minCR
							}
							term.Mul(term, minCR)
							term = RoundBigQuoRem(term, maxCR, RoundHalfEven)
						}
						varNum24.Add(varNum24, term)
					}
				}

				// Floor quadratic form inside sqrt at 0 per ISDA SIMM specification
				if varNum24.Sign() < 0 {
					varNum24.SetInt64(0)
				}

				kScaled12 := ceilSqrtBigInt(varNum24)
				kCeilBig := ceilSqrtBigInt(ceilDivBigPositive(varNum24, simmBig1e24))
				if !kCeilBig.IsInt64() {
					return nil, ErrArithmeticOverflow
				}
				kMinor := kCeilBig.Int64()

				// Clamped net sensitivity S_b = max(min(sum_k WS_k, K_b), -K_b) at 10^12 scale
				s12 := new(big.Int).Mul(sumWSScaled10, simmBig100)
				if s12.Cmp(kScaled12) > 0 {
					s12.Set(kScaled12)
				} else {
					negK12 := new(big.Int).Neg(kScaled12)
					if s12.Cmp(negK12) < 0 {
						s12.Set(negK12)
					}
				}

				unconcWSBig := RoundBigQuoRem(sumWS0Num, simmBig1e4, RoundHalfEven)
				netWSBig := RoundBigQuoRem(sumWSScaled10, simmBig1e10, RoundHalfEven)
				if !unconcWSBig.IsInt64() || !netWSBig.IsInt64() {
					return nil, ErrArithmeticOverflow
				}
				crBpsBig := ceilDivBigPositive(new(big.Int).Mul(bucketCR6, simmBig1e4), simmBig1e6)
				if !crBpsBig.IsInt64() {
					return nil, ErrArithmeticOverflow
				}

				bSum := SIMMBucketMargin{
					RiskClass:                   rc,
					Kind:                        kind,
					Bucket:                      bName,
					FactorCount:                 len(factors),
					UnconcentratedNetWSMinor:    unconcWSBig.Int64(),
					NetWeightedSensitivityMinor: netWSBig.Int64(),
					ConcentrationThresholdMinor: tB,
					ConcentrationFactorBps:      crBpsBig.Int64(),
					BucketMarginMinor:           kMinor,
				}
				allBucketResults = append(allBucketResults, bSum)
				computedBuckets = append(computedBuckets, simmBucketComputed{
					bucket:    bName,
					summary:   bSum,
					varNum24:  varNum24,
					kScaled12: kScaled12,
					sScaled12: s12,
					crScaled6: bucketCR6,
				})

				var ok bool
				rcSummary.UndiversifiedBucketIM, ok = safeAddInt64(rcSummary.UndiversifiedBucketIM, kMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
			}

			var kindMarginMinor int64
			if len(computedBuckets) == 1 {
				kindMarginMinor = computedBuckets[0].summary.BucketMarginMinor
			} else {
				gammaBps, err := resolveSIMMCrossBucketGammaBps(&params, rc)
				if err != nil {
					return nil, err
				}
				// Cross-bucket variance at 10^28 (= 10^24 * 10^4) scale:
				// V_kind * 10^28 = 10000 * sum_b varNum24_b + 2 * gammaBps * sum_{b<c} g_{bc} * s12_b * s12_c
				kindVar28 := big.NewInt(0)
				tmp := new(big.Int)
				for i := 0; i < len(computedBuckets); i++ {
					bi := computedBuckets[i]
					tmp.Mul(bi.varNum24, simmBig1e4)
					kindVar28.Add(kindVar28, tmp)

					for j := i + 1; j < len(computedBuckets); j++ {
						bj := computedBuckets[j]
						if gammaBps == 0 || bi.sScaled12.Sign() == 0 || bj.sScaled12.Sign() == 0 {
							continue
						}
						tmp.Mul(bi.sScaled12, bj.sScaled12)
						tmp.Mul(tmp, big.NewInt(2*gammaBps))
						if bi.crScaled6.Cmp(bj.crScaled6) != 0 {
							minCR, maxCR := bi.crScaled6, bj.crScaled6
							if minCR.Cmp(maxCR) > 0 {
								minCR, maxCR = maxCR, minCR
							}
							tmp.Mul(tmp, minCR)
							tmp = RoundBigQuoRem(tmp, maxCR, RoundHalfEven)
						}
						kindVar28.Add(kindVar28, tmp)
					}
				}
				if kindVar28.Sign() < 0 {
					kindVar28.SetInt64(0)
				}
				denom28 := new(big.Int).Mul(simmBig1e24, simmBig1e4)
				kindRat := new(big.Rat).SetFrac(kindVar28, denom28)
				kindMarginMinor, err = ceilSqrtRatToInt64(kindRat)
				if err != nil {
					return nil, err
				}
			}

			switch kind {
			case SIMMSensitivityDelta:
				rcSummary.DeltaMarginMinor = kindMarginMinor
			case SIMMSensitivityVega:
				rcSummary.VegaMarginMinor = kindMarginMinor
			case SIMMSensitivityCurvature:
				rcSummary.CurvatureMarginMinor = kindMarginMinor
			}
		}

		totRC, ok := safeAddInt64(rcSummary.DeltaMarginMinor, rcSummary.VegaMarginMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		totRC, ok = safeAddInt64(totRC, rcSummary.CurvatureMarginMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		rcSummary.TotalRiskClassIMMinor = totRC
		riskClassMargins[rc] = rcSummary

		if totRC > 0 {
			activeRiskClasses = append(activeRiskClasses, rc)
			undiversifiedSum, ok = safeAddInt64(undiversifiedSum, totRC)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
		}
	}

	// Cross-risk-class aggregation: IM_total = ceil(sqrt(max(0, sum_r IM_r^2 + sum_{r!=r'} psi_{r,r'} IM_r IM_{r'})))
	var grossIMMinor int64
	if len(activeRiskClasses) == 1 {
		grossIMMinor = riskClassMargins[activeRiskClasses[0]].TotalRiskClassIMMinor
	} else if len(activeRiskClasses) > 1 {
		totalVar1e4 := big.NewInt(0) // scaled by 10_000
		tmp := new(big.Int)
		for i := 0; i < len(activeRiskClasses); i++ {
			rA := activeRiskClasses[i]
			imA := big.NewInt(riskClassMargins[rA].TotalRiskClassIMMinor)
			tmp.Mul(imA, imA)
			tmp.Mul(tmp, simmBig1e4)
			totalVar1e4.Add(totalVar1e4, tmp)

			for j := i + 1; j < len(activeRiskClasses); j++ {
				rB := activeRiskClasses[j]
				psiBps, err := resolveSIMMCrossRiskClassPsiBps(&params, rA, rB)
				if err != nil {
					return nil, err
				}
				if psiBps == 0 {
					continue
				}
				imB := big.NewInt(riskClassMargins[rB].TotalRiskClassIMMinor)
				tmp.Mul(imA, imB)
				tmp.Mul(tmp, big.NewInt(2*psiBps))
				totalVar1e4.Add(totalVar1e4, tmp)
			}
		}
		if totalVar1e4.Sign() < 0 {
			totalVar1e4.SetInt64(0)
		}
		var err error
		grossIMMinor, err = ceilSqrtRatToInt64(new(big.Rat).SetFrac(totalVar1e4, simmBig1e4))
		if err != nil {
			return nil, err
		}
	}

	divBenefit := int64(0)
	if undiversifiedSum > grossIMMinor {
		divBenefit = undiversifiedSum - grossIMMinor
	}

	// Subtract BCBS-IOSCO UMR IM Threshold (floored at 0).
	// Strictly zero offset from any CSA Variation Margin balances!
	requiredSegregatedIM := int64(0)
	if grossIMMinor > umrThreshold {
		requiredSegregatedIM = grossIMMinor - umrThreshold
	}

	// Evaluate two-way segregated custodian IM deficits/excesses against MTAMinor & RoundingMinor.
	var addPostIM, relPostIM, addCallIM, relHeldIM int64
	if requiredSegregatedIM > req.CurrentPostedIMMinor {
		def := requiredSegregatedIM - req.CurrentPostedIMMinor
		if def >= mtaMinor {
			var err error
			addPostIM, err = roundUpToIntegralMultiple(def, roundingMinor)
			if err != nil {
				return nil, err
			}
		}
	} else if req.CurrentPostedIMMinor > requiredSegregatedIM {
		exc := req.CurrentPostedIMMinor - requiredSegregatedIM
		if exc >= mtaMinor {
			relPostIM = roundDownToIntegralMultiple(exc, roundingMinor)
		}
	}

	if requiredSegregatedIM > req.CurrentHeldIMMinor {
		def := requiredSegregatedIM - req.CurrentHeldIMMinor
		if def >= mtaMinor {
			var err error
			addCallIM, err = roundUpToIntegralMultiple(def, roundingMinor)
			if err != nil {
				return nil, err
			}
		}
	} else if req.CurrentHeldIMMinor > requiredSegregatedIM {
		exc := req.CurrentHeldIMMinor - requiredSegregatedIM
		if exc >= mtaMinor {
			relHeldIM = roundDownToIntegralMultiple(exc, roundingMinor)
		}
	}

	action := SIMMActionWithinMTANoAction
	var reqTransfer int64
	if dir == CollateralPosted {
		if addPostIM > 0 {
			action = SIMMActionPostIM
			reqTransfer = addPostIM
		} else if relPostIM > 0 {
			action = SIMMActionReleasePostedIM
			reqTransfer = relPostIM
		}
	} else {
		if addCallIM > 0 {
			action = SIMMActionCallIM
			reqTransfer = addCallIM
		} else if relHeldIM > 0 {
			action = SIMMActionReturnHeldIM
			reqTransfer = relHeldIM
		}
	}

	ignoredVM := int64(0)
	if req.CSAVariationMarginPostedMinor > 0 {
		ignoredVM += req.CSAVariationMarginPostedMinor
	}
	if req.CSAVariationMarginHeldMinor > 0 {
		if next, ok := safeAddInt64(ignoredVM, req.CSAVariationMarginHeldMinor); ok {
			ignoredVM = next
		}
	}

	out := &SIMMCalculationResult{
		PortfolioID:                    strings.TrimSpace(req.PortfolioID),
		BaseCurrency:                   baseCur,
		BucketResults:                  allBucketResults,
		RiskClassMargins:               riskClassMargins,
		UndiversifiedIMSumMinor:        undiversifiedSum,
		DiversificationBenefitMinor:    divBenefit,
		GrossIMMinor:                   grossIMMinor,
		UMRThresholdMinor:              umrThreshold,
		RequiredSegregatedIMMinor:      requiredSegregatedIM,
		MTAMinor:                       mtaMinor,
		RoundingMinor:                  roundingMinor,
		CurrentPostedIMMinor:           req.CurrentPostedIMMinor,
		CurrentHeldIMMinor:             req.CurrentHeldIMMinor,
		AdditionalPostIMMinor:          addPostIM,
		ReleasePostedIMMinor:           relPostIM,
		AdditionalCallIMMinor:          addCallIM,
		ReleaseHeldIMMinor:             relHeldIM,
		Direction:                      dir,
		Action:                         action,
		RequiredTransferMinor:          reqTransfer,
		IgnoredCSAVariationMarginMinor: ignoredVM,
		VMOffsetAppliedMinor:           0,
		UMRSegregatedFromVM:            true,
		RehypothecationAllowed:         false,
	}
	out.AuditHashHex = computeSIMMAuditHash(out)
	return out, nil
}

func computeSIMMAuditHash(res *SIMMCalculationResult) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s|%d|%d|%d|%d|%d|%d|%d|%s|%s|%d|",
		res.PortfolioID,
		res.AgreementID,
		res.BaseCurrency,
		res.GrossIMMinor,
		res.UMRThresholdMinor,
		res.RequiredSegregatedIMMinor,
		res.MTAMinor,
		res.RoundingMinor,
		res.CurrentPostedIMMinor,
		res.CurrentHeldIMMinor,
		res.Direction,
		res.Action,
		res.RequiredTransferMinor,
	)
	for _, b := range res.BucketResults {
		fmt.Fprintf(h, "B:%s/%s/%s:%d:%d:%d;",
			b.RiskClass, b.Kind, b.Bucket, b.NetWeightedSensitivityMinor, b.ConcentrationFactorBps, b.BucketMarginMinor)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ============================================================================
// 3. Segregated UMR Third-Party Custodian Accounting on FXTreasuryDesk
// ============================================================================

// UMRCustodianAgreement defines a bankruptcy-remote third-party custodian Initial Margin agreement under BCBS-IOSCO UMR.
type UMRCustodianAgreement struct {
	AgreementID               string   `json:"agreement_id"`
	CounterpartyID            string   `json:"counterparty_id"`
	CounterpartyBIC           string   `json:"counterparty_bic,omitempty"`
	CustodianBIC              string   `json:"custodian_bic"`
	CustodianName             string   `json:"custodian_name,omitempty"`
	CustodianAccountRef       string   `json:"custodian_account_ref"`
	BaseCurrency              string   `json:"base_currency"`
	EligibleCurrencies        []string `json:"eligible_currencies,omitempty"`
	UMRThresholdMinor         int64    `json:"umr_threshold_minor"`
	MTAMinor                  int64    `json:"mta_minor"`
	RoundingMinor             int64    `json:"rounding_minor"`
	RehypothecationProhibited bool     `json:"rehypothecation_prohibited"`
	RehypothecationAllowed    bool     `json:"rehypothecation_allowed,omitempty"`
}

func normalizeAndValidateUMRAgreement(spec UMRCustodianAgreement) (UMRCustodianAgreement, error) {
	spec.AgreementID = strings.TrimSpace(spec.AgreementID)
	spec.CounterpartyID = strings.TrimSpace(spec.CounterpartyID)
	spec.CounterpartyBIC = strings.TrimSpace(spec.CounterpartyBIC)
	spec.CustodianBIC = strings.TrimSpace(spec.CustodianBIC)
	spec.CustodianName = strings.TrimSpace(spec.CustodianName)
	spec.CustodianAccountRef = strings.TrimSpace(spec.CustodianAccountRef)
	spec.BaseCurrency = strings.ToUpper(strings.TrimSpace(spec.BaseCurrency))

	if spec.AgreementID == "" {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: agreement_id is required", ErrInvalidUMRAgreement)
	}
	if spec.CounterpartyID == "" {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: counterparty_id is required", ErrInvalidUMRAgreement)
	}
	if spec.CounterpartyBIC != "" {
		if err := ValidateBICFI(spec.CounterpartyBIC); err != nil {
			return UMRCustodianAgreement{}, fmt.Errorf("%w: counterparty_bic: %w", ErrInvalidUMRAgreement, err)
		}
	}
	if err := ValidateBICFI(spec.CustodianBIC); err != nil {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: custodian_bic: %w", ErrInvalidUMRAgreement, err)
	}
	if spec.CustodianAccountRef == "" {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: custodian_account_ref is required", ErrInvalidUMRAgreement)
	}
	if _, err := CurrencyMinorDigits(spec.BaseCurrency); err != nil {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: base_currency: %w", ErrInvalidUMRAgreement, err)
	}
	if spec.UMRThresholdMinor < 0 {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: umr_threshold_minor (%d) must be >= 0",
			ErrInvalidUMRAgreement, spec.UMRThresholdMinor)
	}
	if spec.MTAMinor < 0 {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: mta_minor (%d) must be >= 0", ErrInvalidUMRAgreement, spec.MTAMinor)
	}
	if spec.RoundingMinor < 0 {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: rounding_minor (%d) must be > 0", ErrInvalidUMRAgreement, spec.RoundingMinor)
	}
	if spec.RoundingMinor == 0 {
		spec.RoundingMinor = 1
	}

	// Strictly enforce BCBS-IOSCO UMR non-rehypothecation rule!
	if spec.RehypothecationAllowed || !spec.RehypothecationProhibited {
		return UMRCustodianAgreement{}, fmt.Errorf("%w: %w (RehypothecationProhibited=%v RehypothecationAllowed=%v)",
			ErrInvalidUMRAgreement, ErrUMRRehypothecationForbidden, spec.RehypothecationProhibited, spec.RehypothecationAllowed)
	}

	seenCur := make(map[string]struct{}, len(spec.EligibleCurrencies)+1)
	var elig []string
	for _, rc := range spec.EligibleCurrencies {
		c := strings.ToUpper(strings.TrimSpace(rc))
		if _, err := CurrencyMinorDigits(c); err != nil {
			return UMRCustodianAgreement{}, fmt.Errorf("%w: eligible_currencies: %w", ErrInvalidUMRAgreement, err)
		}
		if _, exists := seenCur[c]; !exists {
			seenCur[c] = struct{}{}
			elig = append(elig, c)
		}
	}
	if len(elig) > 0 {
		sort.Strings(elig)
	}
	spec.EligibleCurrencies = elig
	return spec, nil
}

// ValidateUMRCustodianAgreement validates all fields and enforces BCBS-IOSCO non-rehypothecation on spec.
func ValidateUMRCustodianAgreement(spec UMRCustodianAgreement) error {
	_, err := normalizeAndValidateUMRAgreement(spec)
	return err
}

func cloneUMRAgreement(ag *UMRCustodianAgreement) UMRCustodianAgreement {
	cp := *ag
	if len(ag.EligibleCurrencies) > 0 {
		cp.EligibleCurrencies = append([]string(nil), ag.EligibleCurrencies...)
	}
	return cp
}

func umrAgreementsEqual(a, b UMRCustodianAgreement) bool {
	if a.AgreementID != b.AgreementID ||
		a.CounterpartyID != b.CounterpartyID ||
		a.CounterpartyBIC != b.CounterpartyBIC ||
		a.CustodianBIC != b.CustodianBIC ||
		a.CustodianName != b.CustodianName ||
		a.CustodianAccountRef != b.CustodianAccountRef ||
		a.BaseCurrency != b.BaseCurrency ||
		a.UMRThresholdMinor != b.UMRThresholdMinor ||
		a.MTAMinor != b.MTAMinor ||
		a.RoundingMinor != b.RoundingMinor ||
		a.RehypothecationProhibited != b.RehypothecationProhibited ||
		a.RehypothecationAllowed != b.RehypothecationAllowed ||
		len(a.EligibleCurrencies) != len(b.EligibleCurrencies) {
		return false
	}
	for i := range a.EligibleCurrencies {
		if a.EligibleCurrencies[i] != b.EligibleCurrencies[i] {
			return false
		}
	}
	return true
}

// UMRMarginEvaluationRequest evaluates ISDA SIMM Initial Margin against a registered UMRCustodianAgreement on FXTreasuryDesk.
type UMRMarginEvaluationRequest struct {
	AgreementID   string              `json:"agreement_id"`
	PortfolioID   string              `json:"portfolio_id,omitempty"`
	Sensitivities []SIMMSensitivity   `json:"sensitivities"`
	Parameters    *SIMMParameters     `json:"parameters,omitempty"`
	Direction     CollateralDirection `json:"direction,omitempty"` // defaults to "POSTED"
	FXRatesToBase map[string]int64    `json:"fx_rates_to_base,omitempty"`
}

// SIMMCollateralTransferRequest specifies a segregated third-party custodian Initial Margin post or release.
type SIMMCollateralTransferRequest struct {
	TransferID            string              `json:"transfer_id"`
	UETR                  string              `json:"uetr,omitempty"`
	AgreementID           string              `json:"agreement_id"`
	Direction             CollateralDirection `json:"direction"` // "POSTED" (desk -> custodian) or "HELD" (cpty -> custodian)
	Currency              string              `json:"currency,omitempty"`
	AmountMinor           int64               `json:"amount_minor"`
	SettlementAccountID   string              `json:"settlement_account_id,omitempty"`
	AllowRehypothecation  bool                `json:"allow_rehypothecation,omitempty"` // rejected if true!
	TransferredAt         time.Time           `json:"transferred_at,omitempty"`
	Reference             string              `json:"reference,omitempty"`
}

// SIMMCollateralPosition tracks segregated bankruptcy-remote third-party custodian IM for (AgreementID, Currency).
type SIMMCollateralPosition struct {
	AgreementID                   string              `json:"agreement_id"`
	CounterpartyID                string              `json:"counterparty_id"`
	CustodianBIC                  string              `json:"custodian_bic"`
	CustodianAccountRef           string              `json:"custodian_account_ref"`
	Currency                      string              `json:"currency"`
	PostedIMMinor                 int64               `json:"posted_im_minor"`
	HeldIMMinor                   int64               `json:"held_im_minor"`
	RehypothecationProhibited     bool                `json:"rehypothecation_prohibited"`
	RehypothecationAllowed        bool                `json:"rehypothecation_allowed"`
	LastTransferID                string              `json:"last_transfer_id,omitempty"`
	LastOperation                 string              `json:"last_operation,omitempty"` // "POST" or "RELEASE"
	LastDirection                 CollateralDirection `json:"last_direction,omitempty"`
	LastAmountMinor               int64               `json:"last_amount_minor,omitempty"`
	LastLedgerTxID                string              `json:"last_ledger_tx_id,omitempty"`
	LastUETR                      string              `json:"last_uetr,omitempty"`
	SegregatedAccountID           string              `json:"segregated_account_id,omitempty"`
	SettlementAccountID           string              `json:"settlement_account_id,omitempty"`
	SegregatedAccountBalanceMinor int64               `json:"segregated_account_balance_minor"`
	TrialBalanceOK                bool                `json:"trial_balance_ok"`
	IdempotentReplay              bool                `json:"idempotent_replay"`
	UpdatedAt                     time.Time           `json:"updated_at"`
}

type simmTransferIdemEntry struct {
	fingerprint string
	snapshot    *SIMMCollateralPosition
}

func cloneSIMMPosition(p *SIMMCollateralPosition, replay bool) *SIMMCollateralPosition {
	cp := *p
	cp.IdempotentReplay = replay
	return &cp
}

func simmPosKey(agreementID, ccy string) string {
	return agreementID + "|" + ccy
}

func simmBucketKey(agreementID string, dir CollateralDirection, ccy string) string {
	return agreementID + "|" + string(dir) + "|" + ccy
}

func computeSIMMTransferFingerprint(op string, req SIMMCollateralTransferRequest) string {
	return strings.Join([]string{
		op,
		strings.TrimSpace(req.TransferID),
		strings.TrimSpace(req.UETR),
		strings.TrimSpace(req.AgreementID),
		strings.ToUpper(strings.TrimSpace(string(req.Direction))),
		strings.ToUpper(strings.TrimSpace(req.Currency)),
		strconv.FormatInt(req.AmountMinor, 10),
		strings.TrimSpace(req.SettlementAccountID),
		strconv.FormatBool(req.AllowRehypothecation),
		strings.TrimSpace(req.Reference),
	}, "|")
}

// RegisterUMRCustodianAgreement validates and registers a BCBS-IOSCO UMR third-party custodian agreement on FXTreasuryDesk,
// strictly enforcing RehypothecationProhibited == true and RehypothecationAllowed == false.
func (d *FXTreasuryDesk) RegisterUMRCustodianAgreement(spec UMRCustodianAgreement) error {
	norm, err := normalizeAndValidateUMRAgreement(spec)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.subLedgers[norm.BaseCurrency]; !ok {
		return fmt.Errorf("%w: base_currency %s is not configured on desk %s",
			ErrUnsupportedCurrency, norm.BaseCurrency, d.cfg.DeskID)
	}
	for _, ec := range norm.EligibleCurrencies {
		if _, ok := d.subLedgers[ec]; !ok {
			return fmt.Errorf("%w: eligible currency %s is not configured on desk %s",
				ErrUnsupportedCurrency, ec, d.cfg.DeskID)
		}
	}

	if existing, exists := d.umrAgreements[norm.AgreementID]; exists {
		if umrAgreementsEqual(*existing, norm) {
			return nil
		}
		return fmt.Errorf("%w: %q", ErrDuplicateUMRAgreement, norm.AgreementID)
	}

	stored := cloneUMRAgreement(&norm)
	d.umrAgreements[norm.AgreementID] = &stored
	return nil
}

// GetUMRCustodianAgreement returns a copy of a registered UMRCustodianAgreement by agreementID.
func (d *FXTreasuryDesk) GetUMRCustodianAgreement(agreementID string) (UMRCustodianAgreement, bool) {
	id := strings.TrimSpace(agreementID)
	d.mu.RLock()
	defer d.mu.RUnlock()
	ag, ok := d.umrAgreements[id]
	if !ok {
		return UMRCustodianAgreement{}, false
	}
	return cloneUMRAgreement(ag), true
}

// EvaluateUMRInitialMargin evaluates ISDA SIMM Initial Margin for a registered UMRCustodianAgreement,
// comparing RequiredSegregatedIMMinor ONLY against segregated third-party custodian SIMM balances
// and strictly ignoring all CSA Variation Margin balances (zero VM offset).
func (d *FXTreasuryDesk) EvaluateUMRInitialMargin(req UMRMarginEvaluationRequest) (*SIMMCalculationResult, error) {
	agID := strings.TrimSpace(req.AgreementID)
	if agID == "" {
		return nil, fmt.Errorf("%w: agreement_id is required", ErrUMRAgreementNotFound)
	}

	d.mu.RLock()
	agPtr, ok := d.umrAgreements[agID]
	if !ok {
		d.mu.RUnlock()
		return nil, fmt.Errorf("%w: %q", ErrUMRAgreementNotFound, agID)
	}
	ag := cloneUMRAgreement(agPtr)

	// Aggregate segregated SIMM custodian IM across currencies into ag.BaseCurrency.
	var currentPostedBase, currentHeldBase int64
	for _, ccy := range d.currencies {
		pos := d.simmPositions[simmPosKey(ag.AgreementID, ccy)]
		if pos == nil || (pos.PostedIMMinor == 0 && pos.HeldIMMinor == 0) {
			continue
		}
		if ccy == ag.BaseCurrency {
			var addOK bool
			if currentPostedBase, addOK = safeAddInt64(currentPostedBase, pos.PostedIMMinor); !addOK {
				d.mu.RUnlock()
				return nil, ErrArithmeticOverflow
			}
			if currentHeldBase, addOK = safeAddInt64(currentHeldBase, pos.HeldIMMinor); !addOK {
				d.mu.RUnlock()
				return nil, ErrArithmeticOverflow
			}
			continue
		}
		rate := req.FXRatesToBase[ccy]
		if rate == 0 {
			rate = req.FXRatesToBase[strings.ToLower(ccy)]
		}
		if rate <= 0 {
			d.mu.RUnlock()
			return nil, fmt.Errorf("%w: missing positive FX rate to convert segregated %s SIMM IM into %s",
				ErrInvalidFXRate, ccy, ag.BaseCurrency)
		}
		if pos.PostedIMMinor > 0 {
			conv, err := ConvertMinorUnitsBankers(pos.PostedIMMinor, ccy, ag.BaseCurrency, rate)
			if err != nil {
				d.mu.RUnlock()
				return nil, err
			}
			var addOK bool
			if currentPostedBase, addOK = safeAddInt64(currentPostedBase, conv); !addOK {
				d.mu.RUnlock()
				return nil, ErrArithmeticOverflow
			}
		}
		if pos.HeldIMMinor > 0 {
			conv, err := ConvertMinorUnitsBankers(pos.HeldIMMinor, ccy, ag.BaseCurrency, rate)
			if err != nil {
				d.mu.RUnlock()
				return nil, err
			}
			var addOK bool
			if currentHeldBase, addOK = safeAddInt64(currentHeldBase, conv); !addOK {
				d.mu.RUnlock()
				return nil, ErrArithmeticOverflow
			}
		}
	}

	// Capture base-currency CSA Variation Margin balances strictly for zero-offset audit proof (NEVER subtracted!).
	var csaPostedBase, csaHeldBase int64
	if baseSub := d.subLedgers[ag.BaseCurrency]; baseSub != nil {
		csaPostedBase = baseSub.Balance(FXCSAMarginPostedAccountID(ag.BaseCurrency))
		csaHeldBase = baseSub.Balance(FXCSAMarginHeldAccountID(ag.BaseCurrency))
	}
	d.mu.RUnlock()

	th := ag.UMRThresholdMinor
	mta := ag.MTAMinor
	rnd := ag.RoundingMinor
	res, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:                   req.PortfolioID,
		BaseCurrency:                  ag.BaseCurrency,
		Sensitivities:                 req.Sensitivities,
		Parameters:                    req.Parameters,
		UMRThresholdMinorOverride:     &th,
		MTAMinorOverride:              &mta,
		RoundingMinorOverride:         &rnd,
		Direction:                     req.Direction,
		CurrentPostedIMMinor:          currentPostedBase,
		CurrentHeldIMMinor:            currentHeldBase,
		CSAVariationMarginPostedMinor: csaPostedBase,
		CSAVariationMarginHeldMinor:   csaHeldBase,
	})
	if err != nil {
		return nil, err
	}
	res.AgreementID = ag.AgreementID
	res.CounterpartyID = ag.CounterpartyID
	res.AuditHashHex = computeSIMMAuditHash(res)
	return res, nil
}

// FundSIMMPledgedReserve earmarks Nostro liquidity into `fx:<ccy>:asset:simm_im_pledged_reserve`
// via a balanced double-entry posting (`Dr simm_im_pledged_reserve` / `Cr nostro_reserve`).
func (d *FXTreasuryDesk) FundSIMMPledgedReserve(currency string, amountMinor int64, ref string, at time.Time) error {
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	if amountMinor <= 0 {
		return fmt.Errorf("%w: FundSIMMPledgedReserve amountMinor (%d) must be > 0", ErrUnbalancedPostings, amountMinor)
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return fmt.Errorf("%w: %q is not configured on desk %s", ErrUnsupportedCurrency, currency, d.cfg.DeskID)
	}
	nostroID := FXNostroReserveAccountID(ccy)
	avail := sub.Balance(nostroID)
	if avail < amountMinor {
		return fmt.Errorf("%w: %s available Nostro %d < required %d", ErrInsufficientNostroLiquidity, ccy, avail, amountMinor)
	}

	cleanRef := strings.TrimSpace(ref)
	var txID, idemKey string
	if cleanRef != "" {
		txID = fmt.Sprintf("simm-pledge-fund-%s-%s", strings.ToLower(ccy), cleanRef)
		idemKey = txID
	} else {
		d.fundSeq++
		txID = fmt.Sprintf("simm-pledge-fund-%s-seq-%d", strings.ToLower(ccy), d.fundSeq)
	}

	_, err := sub.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: idemKey,
		ExternalRef:    cleanRef,
		Description:    fmt.Sprintf("Earmark %s Nostro into SIMM pledged reserve (%s)", ccy, cleanRef),
		Timestamp:      at,
		Postings: []Posting{
			{
				AccountID:   FXSIMMPledgedNostroReserveAccountID(ccy),
				Type:        EntryDebit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "earmark simm im pledged reserve " + cleanRef,
			},
			{
				AccountID:   nostroID,
				Type:        EntryCredit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "transfer from nostro to simm pledged reserve " + cleanRef,
			},
		},
	})
	return err
}

// PostInitialMarginSIMM posts segregated Initial Margin under a registered UMRCustodianAgreement:
//   - For `Direction == "POSTED"` (desk pledges IM to third-party custodian):
//     `Dr fx:<ccy>:asset:simm_im_custodian_posted` / `Cr fx:<ccy>:nostro_reserve` (or explicit SettlementAccountID).
//   - For `Direction == "HELD"` (counterparty pledges IM at third-party custodian):
//     `Dr fx:<ccy>:asset:simm_im_thirdparty_custody` / `Cr fx:<ccy>:liability:simm_im_segregated_obligation`,
//     preserving 100% TrialBalance conservation with zero commingling into house Nostro or CSA VM!
//   - Idempotent by `TransferID`; conflicting replays return `ErrSIMMTransferConflict`.
func (d *FXTreasuryDesk) PostInitialMarginSIMM(req SIMMCollateralTransferRequest) (*SIMMCollateralPosition, error) {
	return d.executeSIMMCollateralTransfer("POST", req)
}

// ReleaseInitialMarginSIMM releases segregated Initial Margin from third-party custody back to its pledgor,
// rejecting over-releases with `ErrInsufficientSIMMCollateral` and conflicting `TransferID` replays with `ErrSIMMTransferConflict`.
func (d *FXTreasuryDesk) ReleaseInitialMarginSIMM(req SIMMCollateralTransferRequest) (*SIMMCollateralPosition, error) {
	return d.executeSIMMCollateralTransfer("RELEASE", req)
}

func (d *FXTreasuryDesk) executeSIMMCollateralTransfer(op string, req SIMMCollateralTransferRequest) (*SIMMCollateralPosition, error) {
	trfID := strings.TrimSpace(req.TransferID)
	if trfID == "" {
		return nil, fmt.Errorf("%w: transfer_id is required", ErrInvalidTxID)
	}
	if req.AllowRehypothecation {
		return nil, ErrUMRRehypothecationForbidden
	}
	agID := strings.TrimSpace(req.AgreementID)
	if agID == "" {
		return nil, fmt.Errorf("%w: agreement_id is required", ErrUMRAgreementNotFound)
	}
	dir := CollateralDirection(strings.ToUpper(strings.TrimSpace(string(req.Direction))))
	if dir == "" {
		dir = CollateralPosted
	}
	if dir != CollateralPosted && dir != CollateralHeld {
		return nil, fmt.Errorf("%w: invalid direction %q (expected POSTED or HELD)", ErrInvalidSIMMRequest, req.Direction)
	}
	if req.AmountMinor <= 0 {
		return nil, fmt.Errorf("%w: amount_minor (%d) must be > 0", ErrUnbalancedPostings, req.AmountMinor)
	}

	uetr := strings.TrimSpace(req.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, err
		}
	} else {
		uetr = DeterministicUETR(fmt.Sprintf("simm-im:%s:%s:%s", op, agID, trfID))
	}

	fp := computeSIMMTransferFingerprint(op, req)

	d.mu.Lock()
	defer d.mu.Unlock()

	if existing, exists := d.simmTransfers[trfID]; exists {
		if existing.fingerprint != fp {
			return nil, fmt.Errorf("%w: transfer_id=%q reused with conflicting parameters", ErrSIMMTransferConflict, trfID)
		}
		return cloneSIMMPosition(existing.snapshot, true), nil
	}

	ag, ok := d.umrAgreements[agID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUMRAgreementNotFound, agID)
	}

	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = ag.BaseCurrency
	}
	if len(ag.EligibleCurrencies) > 0 {
		allowed := false
		for _, ec := range ag.EligibleCurrencies {
			if ec == ccy {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, fmt.Errorf("%w: currency %s is not in UMR agreement %s eligible_currencies",
				ErrIneligibleCollateral, ccy, agID)
		}
	}

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, fmt.Errorf("%w: currency %s is not configured on desk %s", ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}

	pKey := simmPosKey(agID, ccy)
	pos := d.simmPositions[pKey]
	if pos == nil {
		pos = &SIMMCollateralPosition{
			AgreementID:               ag.AgreementID,
			CounterpartyID:            ag.CounterpartyID,
			CustodianBIC:              ag.CustodianBIC,
			CustodianAccountRef:       ag.CustodianAccountRef,
			Currency:                  ccy,
			RehypothecationProhibited: true,
			RehypothecationAllowed:    false,
		}
	}

	bKey := simmBucketKey(agID, dir, ccy)
	if op == "RELEASE" {
		if dir == CollateralPosted && pos.PostedIMMinor < req.AmountMinor {
			return nil, fmt.Errorf("%w: UMR %s POSTED %s has %d minor units, cannot release %d",
				ErrInsufficientSIMMCollateral, agID, ccy, pos.PostedIMMinor, req.AmountMinor)
		}
		if dir == CollateralHeld && pos.HeldIMMinor < req.AmountMinor {
			return nil, fmt.Errorf("%w: UMR %s HELD %s has %d minor units, cannot release %d",
				ErrInsufficientSIMMCollateral, agID, ccy, pos.HeldIMMinor, req.AmountMinor)
		}
	}

	at := req.TransferredAt
	if at.IsZero() {
		at = time.Now().UTC()
	}

	txID := fmt.Sprintf("simm-%s-%s", strings.ToLower(op), trfID)
	var segregatedAcctID, settlementAcctID, desc string
	var postings []Posting

	if dir == CollateralPosted {
		segregatedAcctID = FXSIMMCustodianPostedAccountID(ccy)
		settlementAcctID = strings.TrimSpace(req.SettlementAccountID)
		if settlementAcctID != "" {
			accSpec, registered := sub.Account(settlementAcctID)
			if !registered {
				return nil, fmt.Errorf("%w: settlement_account_id %q in %s subledger", ErrAccountNotFound, settlementAcctID, ccy)
			}
			if accSpec.Type != AccountAsset {
				return nil, fmt.Errorf("%w: settlement_account_id %q must be an ASSET account", ErrInvalidSIMMRequest, settlementAcctID)
			}
		} else if op == "POST" {
			pledgedID := FXSIMMPledgedNostroReserveAccountID(ccy)
			if sub.Balance(pledgedID) >= req.AmountMinor {
				settlementAcctID = pledgedID
			} else {
				settlementAcctID = FXNostroReserveAccountID(ccy)
			}
		} else {
			acctMap := d.simmAccountBuckets[bKey]
			pledgedID := FXSIMMPledgedNostroReserveAccountID(ccy)
			nostroID := FXNostroReserveAccountID(ccy)
			if acctMap != nil && acctMap[pledgedID] >= req.AmountMinor {
				settlementAcctID = pledgedID
			} else {
				settlementAcctID = nostroID
			}
		}

		if op == "POST" {
			avail := sub.Balance(settlementAcctID)
			if avail < req.AmountMinor {
				return nil, fmt.Errorf("%w: %s (%s) balance %d < required %d for SIMM IM post",
					ErrInsufficientNostroLiquidity, settlementAcctID, ccy, avail, req.AmountMinor)
			}
			desc = fmt.Sprintf("Post segregated UMR SIMM %s initial margin to custodian %s (%s)", ccy, ag.CustodianBIC, agID)
			postings = []Posting{
				{
					AccountID:   segregatedAcctID,
					Type:        EntryDebit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "segregated umr simm im posted " + ag.CustodianAccountRef,
				},
				{
					AccountID:   settlementAcctID,
					Type:        EntryCredit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "transfer to third-party custodian " + trfID,
				},
			}
		} else {
			if acctMap := d.simmAccountBuckets[bKey]; acctMap != nil && acctMap[settlementAcctID] < req.AmountMinor {
				return nil, fmt.Errorf("%w: UMR %s POSTED %s has only %d backed by %s, cannot release %d",
					ErrInsufficientSIMMCollateral, agID, ccy, acctMap[settlementAcctID], settlementAcctID, req.AmountMinor)
			}
			desc = fmt.Sprintf("Release segregated UMR SIMM %s initial margin from custodian %s (%s)", ccy, ag.CustodianBIC, agID)
			postings = []Posting{
				{
					AccountID:   settlementAcctID,
					Type:        EntryDebit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "return released simm im from custodian " + trfID,
				},
				{
					AccountID:   segregatedAcctID,
					Type:        EntryCredit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "relieve segregated umr simm im posted " + ag.CustodianAccountRef,
				},
			}
		}
	} else {
		// Direction == CollateralHeld: bankruptcy-remote third-party custody asset <-> segregated obligation liability
		// Zero commingling with house Nostro Reserve or CSA Variation Margin!
		segregatedAcctID = FXSIMMThirdPartyCustodyAccountID(ccy)
		settlementAcctID = FXSIMMSegregatedObligationAccountID(ccy)
		if op == "POST" {
			desc = fmt.Sprintf("Record segregated third-party custodian HELD UMR SIMM %s IM (%s)", ccy, agID)
			postings = []Posting{
				{
					AccountID:   segregatedAcctID,
					Type:        EntryDebit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "third-party custodian segregated im custody " + ag.CustodianAccountRef,
				},
				{
					AccountID:   settlementAcctID,
					Type:        EntryCredit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "segregated im return obligation " + agID,
				},
			}
		} else {
			desc = fmt.Sprintf("Release segregated third-party custodian HELD UMR SIMM %s IM (%s)", ccy, agID)
			postings = []Posting{
				{
					AccountID:   settlementAcctID,
					Type:        EntryDebit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "extinguish segregated im return obligation " + agID,
				},
				{
					AccountID:   segregatedAcctID,
					Type:        EntryCredit,
					AmountCents: req.AmountMinor,
					AmountMinor: req.AmountMinor,
					Currency:    ccy,
					Memo:        "release third-party custodian segregated im " + trfID,
				},
			}
		}
	}

	committed, err := sub.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: txID,
		ExternalRef:    uetr,
		Description:    desc,
		Timestamp:      at,
		Metadata: map[string]string{
			"umr_agreement_id":      agID,
			"simm_transfer_id":      trfID,
			"simm_operation":        op,
			"simm_direction":        string(dir),
			"custodian_bic":         ag.CustodianBIC,
			"custodian_account_ref": ag.CustodianAccountRef,
			"rehypothecation":       "PROHIBITED",
			"uetr":                  uetr,
		},
		Postings: postings,
	})
	if err != nil {
		return nil, err
	}

	if d.simmAccountBuckets[bKey] == nil {
		d.simmAccountBuckets[bKey] = make(map[string]int64)
	}
	if op == "POST" {
		if dir == CollateralPosted {
			pos.PostedIMMinor += req.AmountMinor
		} else {
			pos.HeldIMMinor += req.AmountMinor
		}
		d.simmAccountBuckets[bKey][settlementAcctID] += req.AmountMinor
	} else {
		if dir == CollateralPosted {
			pos.PostedIMMinor -= req.AmountMinor
		} else {
			pos.HeldIMMinor -= req.AmountMinor
		}
		d.simmAccountBuckets[bKey][settlementAcctID] -= req.AmountMinor
	}

	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor

	pos.LastTransferID = trfID
	pos.LastOperation = op
	pos.LastDirection = dir
	pos.LastAmountMinor = req.AmountMinor
	pos.LastLedgerTxID = committed.TxID
	pos.LastUETR = uetr
	pos.SegregatedAccountID = segregatedAcctID
	pos.SettlementAccountID = settlementAcctID
	pos.SegregatedAccountBalanceMinor = sub.Balance(segregatedAcctID)
	pos.TrialBalanceOK = tbOK
	pos.IdempotentReplay = false
	pos.UpdatedAt = at

	d.simmPositions[pKey] = pos
	snap := cloneSIMMPosition(pos, false)
	d.simmTransfers[trfID] = &simmTransferIdemEntry{
		fingerprint: fp,
		snapshot:    snap,
	}
	return cloneSIMMPosition(snap, false), nil
}

// GetSIMMCollateralPosition retrieves the segregated third-party custodian SIMM IM position for (agreementID, currency).
func (d *FXTreasuryDesk) GetSIMMCollateralPosition(agreementID, currency string) (SIMMCollateralPosition, bool) {
	agID := strings.TrimSpace(agreementID)
	ccy := strings.ToUpper(strings.TrimSpace(currency))

	d.mu.RLock()
	defer d.mu.RUnlock()

	ag, ok := d.umrAgreements[agID]
	if !ok {
		return SIMMCollateralPosition{}, false
	}
	if ccy == "" {
		ccy = ag.BaseCurrency
	}
	if pos, exists := d.simmPositions[simmPosKey(agID, ccy)]; exists {
		return *cloneSIMMPosition(pos, false), true
	}
	sub, ok := d.subLedgers[ccy]
	if !ok {
		return SIMMCollateralPosition{}, false
	}
	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor
	return SIMMCollateralPosition{
		AgreementID:               ag.AgreementID,
		CounterpartyID:            ag.CounterpartyID,
		CustodianBIC:              ag.CustodianBIC,
		CustodianAccountRef:       ag.CustodianAccountRef,
		Currency:                  ccy,
		PostedIMMinor:             0,
		HeldIMMinor:               0,
		RehypothecationProhibited: true,
		RehypothecationAllowed:    false,
		TrialBalanceOK:            tbOK,
	}, true
}

// ============================================================================
// 4. Capability 2 — ISO 20022 camt.056.001.08 & camt.029.001.09 XML Codecs
// ============================================================================

// Camt056CancellationTx represents one underlying transaction cancellation instruction (<TxInf>) in camt.056.001.08.
type Camt056CancellationTx struct {
	CancellationID                string    `json:"cancellation_id"`
	CaseID                        string    `json:"case_id,omitempty"`
	OriginalMsgID                 string    `json:"original_msg_id"`
	OriginalMsgNameID             string    `json:"original_msg_name_id"` // e.g. "pacs.009.001.08" or "pacs.008.001.08"
	OriginalCreationDateTime      time.Time `json:"original_creation_date_time,omitempty"`
	OriginalInstructionID         string    `json:"original_instruction_id,omitempty"`
	OriginalEndToEndID            string    `json:"original_end_to_end_id"`
	OriginalTxID                  string    `json:"original_tx_id,omitempty"`
	OriginalUETR                  string    `json:"original_uetr"`
	Currency                      string    `json:"currency"`
	OriginalSettlementAmountMinor int64     `json:"original_settlement_amount_minor"`
	OriginalSettlementDate        string    `json:"original_settlement_date"` // YYYY-MM-DD
	CancellationReasonCode        string    `json:"cancellation_reason_code"` // e.g. "DUPL", "FRAD", "TECH", "AM09", "CUST"
	OriginatorName                string    `json:"originator_name,omitempty"`
	AdditionalInfo                string    `json:"additional_info,omitempty"`
}

// FIToFIPaymentCancellationRequestV08 represents an ISO 20022 camt.056.001.08 FIToFIPaymentCancellationRequestV08 message.
type FIToFIPaymentCancellationRequestV08 struct {
	AssignmentID     string                  `json:"assignment_id"`
	AssignerBIC      string                  `json:"assigner_bic"`
	AssignerName     string                  `json:"assigner_name,omitempty"`
	AssigneeBIC      string                  `json:"assignee_bic"`
	AssigneeName     string                  `json:"assignee_name,omitempty"`
	CreationDateTime time.Time               `json:"creation_date_time"`
	CaseID           string                  `json:"case_id,omitempty"`
	CaseCreatorBIC   string                  `json:"case_creator_bic,omitempty"`
	Transactions     []Camt056CancellationTx `json:"transactions"`
}

// Camt029TxStatus represents one transaction cancellation resolution entry (<TxInfAndSts>) in camt.029.001.09.
type Camt029TxStatus struct {
	CancellationStatusID          string `json:"cancellation_status_id,omitempty"`
	ResolvedCaseID                string `json:"resolved_case_id,omitempty"`
	OriginalMsgID                 string `json:"original_msg_id,omitempty"`
	OriginalMsgNameID             string `json:"original_msg_name_id,omitempty"`
	OriginalInstructionID         string `json:"original_instruction_id,omitempty"`
	OriginalEndToEndID            string `json:"original_end_to_end_id,omitempty"`
	OriginalTxID                  string `json:"original_tx_id,omitempty"`
	OriginalUETR                  string `json:"original_uetr"`
	TxCancellationStatus          string `json:"tx_cancellation_status,omitempty"` // "CNCL", "PDCR", "RJCR", or "PDNG"
	StatusReasonCode              string `json:"status_reason_code,omitempty"`     // e.g. "LEGL", "NOAS", "CUST", "ARDT"
	OriginatorName                string `json:"originator_name,omitempty"`
	AdditionalInfo                string `json:"additional_info,omitempty"`
	Currency                      string `json:"currency,omitempty"`
	OriginalSettlementAmountMinor int64  `json:"original_settlement_amount_minor,omitempty"`
	OriginalSettlementDate        string `json:"original_settlement_date,omitempty"`
	ReturnedSettlementAmountMinor int64  `json:"returned_settlement_amount_minor,omitempty"`
	ReturnedSettlementDate        string `json:"returned_settlement_date,omitempty"`
	ReturnFeeMinor                int64  `json:"return_fee_minor,omitempty"`
	ChargeAgentBIC                string `json:"charge_agent_bic,omitempty"`
}

// ResolutionOfInvestigationV09 represents an ISO 20022 camt.029.001.09 ResolutionOfInvestigationV09 message.
type ResolutionOfInvestigationV09 struct {
	AssignmentID        string            `json:"assignment_id"`
	AssignerBIC         string            `json:"assigner_bic"`
	AssignerName        string            `json:"assigner_name,omitempty"`
	AssigneeBIC         string            `json:"assignee_bic"`
	AssigneeName        string            `json:"assignee_name,omitempty"`
	CreationDateTime    time.Time         `json:"creation_date_time"`
	ResolvedCaseID      string            `json:"resolved_case_id"`
	CaseCreatorBIC      string            `json:"case_creator_bic,omitempty"`
	ConfirmationStatus  string            `json:"confirmation_status"` // "CNCL", "PDCR", "RJCR", or "PDNG"
	CancellationDetails []Camt029TxStatus `json:"cancellation_details"`
}

type xmlCamtParty40Choice struct {
	Agt        *xmlPacs009FIAgent    `xml:"Agt,omitempty"`
	FinInstnId *xmlPacs009FinInstnID `xml:"FinInstnId,omitempty"`
}

func toXMLCamtParty40(bic, name string) xmlCamtParty40Choice {
	return xmlCamtParty40Choice{
		Agt: &xmlPacs009FIAgent{
			FinInstnId: xmlPacs009FinInstnID{
				BICFI: bic,
				Nm:    strings.TrimSpace(name),
			},
		},
	}
}

func fromXMLCamtParty40(p xmlCamtParty40Choice, fieldName string) (string, string, error) {
	var bic, nm string
	if p.Agt != nil {
		bic = strings.TrimSpace(p.Agt.FinInstnId.BICFI)
		nm = strings.TrimSpace(p.Agt.FinInstnId.Nm)
	} else if p.FinInstnId != nil {
		bic = strings.TrimSpace(p.FinInstnId.BICFI)
		nm = strings.TrimSpace(p.FinInstnId.Nm)
	}
	if err := ValidateBICFI(bic); err != nil {
		return "", "", fmt.Errorf("%w: %s: %w", ErrInvalidISO20022, fieldName, err)
	}
	return bic, nm, nil
}

type xmlCamtAssgnmt struct {
	Id      string               `xml:"Id"`
	Assgnr  xmlCamtParty40Choice `xml:"Assgnr"`
	Assgne  xmlCamtParty40Choice `xml:"Assgne"`
	CreDtTm string               `xml:"CreDtTm"`
}

type xmlCamtCase struct {
	Id    string                `xml:"Id"`
	Cretr *xmlCamtParty40Choice `xml:"Cretr,omitempty"`
}

type xmlCamtCtrlData struct {
	NbOfTxs string `xml:"NbOfTxs"`
	CtrlSum string `xml:"CtrlSum,omitempty"`
}

type xmlCamtOrgnlGrpInf struct {
	OrgnlMsgId   string `xml:"OrgnlMsgId"`
	OrgnlMsgNmId string `xml:"OrgnlMsgNmId"`
	OrgnlCreDtTm string `xml:"OrgnlCreDtTm,omitempty"`
}

type xmlCamtRsnChoice struct {
	Cd    string `xml:"Cd,omitempty"`
	Prtry string `xml:"Prtry,omitempty"`
}

type xmlCamtPartyNm struct {
	Nm string `xml:"Nm,omitempty"`
}

type xmlCamtCxlRsnInf struct {
	Orgtr    *xmlCamtPartyNm   `xml:"Orgtr,omitempty"`
	Rsn      *xmlCamtRsnChoice `xml:"Rsn,omitempty"`
	AddtlInf string            `xml:"AddtlInf,omitempty"`
}

type xmlCamt056TxInf struct {
	CxlId               string                  `xml:"CxlId"`
	Case                *xmlCamtCase            `xml:"Case,omitempty"`
	OrgnlGrpInf         *xmlCamtOrgnlGrpInf     `xml:"OrgnlGrpInf,omitempty"`
	OrgnlInstrId        string                  `xml:"OrgnlInstrId,omitempty"`
	OrgnlEndToEndId     string                  `xml:"OrgnlEndToEndId"`
	OrgnlTxId           string                  `xml:"OrgnlTxId,omitempty"`
	OrgnlUETR           string                  `xml:"OrgnlUETR"`
	OrgnlIntrBkSttlmAmt xmlActiveCurrencyAndAmt `xml:"OrgnlIntrBkSttlmAmt"`
	OrgnlIntrBkSttlmDt  string                  `xml:"OrgnlIntrBkSttlmDt"`
	CxlRsnInf           []xmlCamtCxlRsnInf      `xml:"CxlRsnInf"`
}

type xmlCamt056Undrlyg struct {
	OrgnlGrpInfAndSts *xmlCamtOrgnlGrpInf `xml:"OrgnlGrpInfAndSts,omitempty"`
	TxInf             []xmlCamt056TxInf   `xml:"TxInf"`
}

type xmlCamt056Root struct {
	Assgnmt  xmlCamtAssgnmt    `xml:"Assgnmt"`
	Case     *xmlCamtCase      `xml:"Case,omitempty"`
	CtrlData *xmlCamtCtrlData  `xml:"CtrlData,omitempty"`
	Undrlyg  []xmlCamt056Undrlyg `xml:"Undrlyg"`
}

type xmlCamt056Document struct {
	XMLName        xml.Name       `xml:"Document"`
	Xmlns          string         `xml:"xmlns,attr"`
	FIToFIPmtCxlReq xmlCamt056Root `xml:"FIToFIPmtCxlReq"`
}

func validateISO20022ReasonCode4(code, fieldName string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(code))
	if len(c) < 2 || len(c) > 4 {
		return "", fmt.Errorf("%w: %s (%q) must be a 2..4 character uppercase ISO 20022 code", ErrInvalidISO20022, fieldName, code)
	}
	for i := 0; i < len(c); i++ {
		ch := c[i]
		if !((ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')) {
			return "", fmt.Errorf("%w: %s (%q) contains invalid character %q", ErrInvalidISO20022, fieldName, code, ch)
		}
	}
	return c, nil
}

func validateOriginalMsgNameID(nm string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(nm))
	if s == "" {
		return "", fmt.Errorf("%w: OrgnlMsgNmId is required", ErrInvalidISO20022)
	}
	if !strings.HasPrefix(s, "pacs.008.") && !strings.HasPrefix(s, "pacs.009.") && !strings.HasPrefix(s, "pain.001.") {
		return "", fmt.Errorf("%w: unsupported OrgnlMsgNmId %q (expected pacs.009.*, pacs.008.*, or pain.001.*)", ErrInvalidISO20022, nm)
	}
	return s, nil
}

// EncodeISO20022Camt056 validates AssignmentID, Assigner/Assignee BICFIs, CxlId, OrgnlMsgId, OrgnlMsgNmId,
// OrgnlEndToEndId, RFC 4122 UUIDv4 OrgnlUETR, ISO 4217 OrgnlIntrBkSttlmAmt minor-unit precision,
// OrgnlIntrBkSttlmDt, and CxlRsnInf.Rsn.Cd, emitting canonical ISO 20022 camt.056.001.08 UTF-8 XML.
func EncodeISO20022Camt056(msg FIToFIPaymentCancellationRequestV08) ([]byte, error) {
	assgnID := strings.TrimSpace(msg.AssignmentID)
	if assgnID == "" {
		return nil, fmt.Errorf("%w: camt.056 Assgnmt.Id is required", ErrInvalidISO20022)
	}
	assgnrBIC := strings.TrimSpace(msg.AssignerBIC)
	if err := ValidateBICFI(assgnrBIC); err != nil {
		return nil, fmt.Errorf("%w: camt.056 Assgnmt.Assgnr.BICFI: %w", ErrInvalidISO20022, err)
	}
	assgneBIC := strings.TrimSpace(msg.AssigneeBIC)
	if err := ValidateBICFI(assgneBIC); err != nil {
		return nil, fmt.Errorf("%w: camt.056 Assgnmt.Assgne.BICFI: %w", ErrInvalidISO20022, err)
	}
	if len(msg.Transactions) == 0 {
		return nil, fmt.Errorf("%w: camt.056 requires at least one Undrlyg.TxInf cancellation item", ErrInvalidISO20022)
	}

	creTime := msg.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	var topCase *xmlCamtCase
	topCaseID := strings.TrimSpace(msg.CaseID)
	if topCaseID != "" {
		creatorBIC := strings.TrimSpace(msg.CaseCreatorBIC)
		if creatorBIC == "" {
			creatorBIC = assgnrBIC
		} else if err := ValidateBICFI(creatorBIC); err != nil {
			return nil, fmt.Errorf("%w: camt.056 Case.Cretr.BICFI: %w", ErrInvalidISO20022, err)
		}
		p := toXMLCamtParty40(creatorBIC, "")
		topCase = &xmlCamtCase{Id: topCaseID, Cretr: &p}
	}

	seenCxlID := make(map[string]struct{}, len(msg.Transactions))
	seenUETR := make(map[string]struct{}, len(msg.Transactions))
	xmlTxs := make([]xmlCamt056TxInf, 0, len(msg.Transactions))

	var firstCur string
	homogeneousCur := true
	var sumMinor int64

	for i, tx := range msg.Transactions {
		cxlID := strings.TrimSpace(tx.CancellationID)
		if cxlID == "" {
			return nil, fmt.Errorf("%w: camt.056 TxInf[%d].CxlId is required", ErrInvalidISO20022, i)
		}
		if _, dup := seenCxlID[cxlID]; dup {
			return nil, fmt.Errorf("%w: duplicate CxlId %q in camt.056", ErrInvalidISO20022, cxlID)
		}
		seenCxlID[cxlID] = struct{}{}

		orgMsgID := strings.TrimSpace(tx.OriginalMsgID)
		if orgMsgID == "" {
			return nil, fmt.Errorf("%w: camt.056 TxInf[%d].OrgnlMsgId is required", ErrInvalidISO20022, i)
		}
		orgMsgNm, err := validateOriginalMsgNameID(tx.OriginalMsgNameID)
		if err != nil {
			return nil, fmt.Errorf("TxInf[%d]: %w", i, err)
		}

		e2e := strings.TrimSpace(tx.OriginalEndToEndID)
		if e2e == "" {
			return nil, fmt.Errorf("%w: camt.056 TxInf[%d].OrgnlEndToEndId is required", ErrInvalidISO20022, i)
		}
		uetr := strings.TrimSpace(tx.OriginalUETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: camt.056 TxInf[%d].OrgnlUETR: %w", ErrInvalidISO20022, i, err)
		}
		if _, dup := seenUETR[uetr]; dup {
			return nil, fmt.Errorf("%w: duplicate OrgnlUETR %s in camt.056", ErrInvalidISO20022, uetr)
		}
		seenUETR[uetr] = struct{}{}

		ccy := strings.ToUpper(strings.TrimSpace(tx.Currency))
		if _, err := CurrencyMinorDigits(ccy); err != nil {
			return nil, fmt.Errorf("%w: camt.056 TxInf[%d].Currency: %w", ErrInvalidISO20022, i, err)
		}
		if tx.OriginalSettlementAmountMinor <= 0 {
			return nil, fmt.Errorf("%w: camt.056 TxInf[%d].OrgnlIntrBkSttlmAmt (%d) must be > 0",
				ErrInvalidISO20022, i, tx.OriginalSettlementAmountMinor)
		}
		amtStr, err := FormatMinorAmount(tx.OriginalSettlementAmountMinor, ccy)
		if err != nil {
			return nil, err
		}
		sttlmDt, err := parseISODateStrict(tx.OriginalSettlementDate, fmt.Sprintf("TxInf[%d].OrgnlIntrBkSttlmDt", i))
		if err != nil {
			return nil, err
		}
		rsnCd, err := validateISO20022ReasonCode4(tx.CancellationReasonCode, fmt.Sprintf("TxInf[%d].CxlRsnInf.Rsn.Cd", i))
		if err != nil {
			return nil, err
		}

		if i == 0 {
			firstCur = ccy
			sumMinor = tx.OriginalSettlementAmountMinor
		} else if ccy != firstCur {
			homogeneousCur = false
		} else if homogeneousCur {
			var ok bool
			sumMinor, ok = safeAddInt64(sumMinor, tx.OriginalSettlementAmountMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
		}

		var orgCreStr string
		if !tx.OriginalCreationDateTime.IsZero() {
			orgCreStr = formatRFC3339UTC(tx.OriginalCreationDateTime)
		}
		var txCase *xmlCamtCase
		if cID := strings.TrimSpace(tx.CaseID); cID != "" {
			p := toXMLCamtParty40(assgnrBIC, "")
			txCase = &xmlCamtCase{Id: cID, Cretr: &p}
		}
		var orgtr *xmlCamtPartyNm
		if oNm := strings.TrimSpace(tx.OriginatorName); oNm != "" {
			orgtr = &xmlCamtPartyNm{Nm: oNm}
		}

		xmlTxs = append(xmlTxs, xmlCamt056TxInf{
			CxlId: cxlID,
			Case:  txCase,
			OrgnlGrpInf: &xmlCamtOrgnlGrpInf{
				OrgnlMsgId:   orgMsgID,
				OrgnlMsgNmId: orgMsgNm,
				OrgnlCreDtTm: orgCreStr,
			},
			OrgnlInstrId:        strings.TrimSpace(tx.OriginalInstructionID),
			OrgnlEndToEndId:     e2e,
			OrgnlTxId:           strings.TrimSpace(tx.OriginalTxID),
			OrgnlUETR:           uetr,
			OrgnlIntrBkSttlmAmt: xmlActiveCurrencyAndAmt{Ccy: ccy, Value: amtStr},
			OrgnlIntrBkSttlmDt:  sttlmDt,
			CxlRsnInf: []xmlCamtCxlRsnInf{{
				Orgtr:    orgtr,
				Rsn:      &xmlCamtRsnChoice{Cd: rsnCd},
				AddtlInf: strings.TrimSpace(tx.AdditionalInfo),
			}},
		})
	}

	ctrl := &xmlCamtCtrlData{NbOfTxs: strconv.Itoa(len(xmlTxs))}
	if homogeneousCur {
		sumStr, err := FormatMinorAmount(sumMinor, firstCur)
		if err != nil {
			return nil, err
		}
		ctrl.CtrlSum = sumStr
	}

	doc := xmlCamt056Document{
		Xmlns: ISO20022Camt056Namespace,
		FIToFIPmtCxlReq: xmlCamt056Root{
			Assgnmt: xmlCamtAssgnmt{
				Id:      assgnID,
				Assgnr:  toXMLCamtParty40(assgnrBIC, msg.AssignerName),
				Assgne:  toXMLCamtParty40(assgneBIC, msg.AssigneeName),
				CreDtTm: formatRFC3339UTC(creTime),
			},
			Case:     topCase,
			CtrlData: ctrl,
			Undrlyg:  []xmlCamt056Undrlyg{{TxInf: xmlTxs}},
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

// ParseISO20022Camt056 parses and strictly validates an ISO 20022 camt.056.001.08 XML document.
func ParseISO20022Camt056(xmlBytes []byte) (*FIToFIPaymentCancellationRequestV08, error) {
	var doc xmlCamt056Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: camt.056 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Camt056Namespace {
		return nil, fmt.Errorf("%w: unexpected camt.056 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Camt056Namespace)
	}

	r := doc.FIToFIPmtCxlReq
	assgnID := strings.TrimSpace(r.Assgnmt.Id)
	if assgnID == "" {
		return nil, fmt.Errorf("%w: missing camt.056 Assgnmt.Id", ErrInvalidISO20022)
	}
	assgnrBIC, assgnrNm, err := fromXMLCamtParty40(r.Assgnmt.Assgnr, "Assgnmt.Assgnr")
	if err != nil {
		return nil, err
	}
	assgneBIC, assgneNm, err := fromXMLCamtParty40(r.Assgnmt.Assgne, "Assgnmt.Assgne")
	if err != nil {
		return nil, err
	}
	creDt, err := parseRFC3339Strict(r.Assgnmt.CreDtTm, "Assgnmt.CreDtTm")
	if err != nil {
		return nil, err
	}

	var topCaseID, topCreatorBIC string
	if r.Case != nil {
		topCaseID = strings.TrimSpace(r.Case.Id)
		if r.Case.Cretr != nil {
			topCreatorBIC, _, err = fromXMLCamtParty40(*r.Case.Cretr, "Case.Cretr")
			if err != nil {
				return nil, err
			}
		}
	}

	if len(r.Undrlyg) == 0 {
		return nil, fmt.Errorf("%w: missing camt.056 Undrlyg", ErrInvalidISO20022)
	}

	seenCxlID := make(map[string]struct{})
	seenUETR := make(map[string]struct{})
	var parsedTxs []Camt056CancellationTx

	for uIdx, u := range r.Undrlyg {
		if len(u.TxInf) == 0 {
			return nil, fmt.Errorf("%w: camt.056 Undrlyg[%d] contains zero TxInf elements", ErrInvalidISO20022, uIdx)
		}
		for tIdx, xtx := range u.TxInf {
			cxlID := strings.TrimSpace(xtx.CxlId)
			if cxlID == "" {
				return nil, fmt.Errorf("%w: camt.056 Undrlyg[%d].TxInf[%d] missing CxlId", ErrInvalidISO20022, uIdx, tIdx)
			}
			if _, dup := seenCxlID[cxlID]; dup {
				return nil, fmt.Errorf("%w: duplicate CxlId %q in camt.056", ErrInvalidISO20022, cxlID)
			}
			seenCxlID[cxlID] = struct{}{}

			grp := xtx.OrgnlGrpInf
			if grp == nil {
				grp = u.OrgnlGrpInfAndSts
			}
			if grp == nil {
				return nil, fmt.Errorf("%w: camt.056 TxInf[%d] missing OrgnlGrpInf", ErrInvalidISO20022, tIdx)
			}
			orgMsgID := strings.TrimSpace(grp.OrgnlMsgId)
			if orgMsgID == "" {
				return nil, fmt.Errorf("%w: camt.056 TxInf[%d] missing OrgnlMsgId", ErrInvalidISO20022, tIdx)
			}
			orgMsgNm, err := validateOriginalMsgNameID(grp.OrgnlMsgNmId)
			if err != nil {
				return nil, fmt.Errorf("TxInf[%d]: %w", tIdx, err)
			}
			var orgCreDt time.Time
			if strings.TrimSpace(grp.OrgnlCreDtTm) != "" {
				orgCreDt, err = parseRFC3339Strict(grp.OrgnlCreDtTm, "OrgnlCreDtTm")
				if err != nil {
					return nil, err
				}
			}

			e2e := strings.TrimSpace(xtx.OrgnlEndToEndId)
			if e2e == "" {
				return nil, fmt.Errorf("%w: camt.056 TxInf[%d] missing OrgnlEndToEndId", ErrInvalidISO20022, tIdx)
			}
			uetr := strings.TrimSpace(xtx.OrgnlUETR)
			if err := ValidateUETR(uetr); err != nil {
				return nil, fmt.Errorf("%w: camt.056 TxInf[%d].OrgnlUETR: %w", ErrInvalidISO20022, tIdx, err)
			}
			if _, dup := seenUETR[uetr]; dup {
				return nil, fmt.Errorf("%w: duplicate OrgnlUETR %s in camt.056", ErrInvalidISO20022, uetr)
			}
			seenUETR[uetr] = struct{}{}

			ccy := strings.ToUpper(strings.TrimSpace(xtx.OrgnlIntrBkSttlmAmt.Ccy))
			amtMinor, err := parseStrictMinorAmountExactScale(
				xtx.OrgnlIntrBkSttlmAmt.Value,
				ccy,
				fmt.Sprintf("TxInf[%d].OrgnlIntrBkSttlmAmt", tIdx),
			)
			if err != nil {
				return nil, err
			}
			sttlmDt, err := parseISODateStrict(xtx.OrgnlIntrBkSttlmDt, fmt.Sprintf("TxInf[%d].OrgnlIntrBkSttlmDt", tIdx))
			if err != nil {
				return nil, err
			}

			if len(xtx.CxlRsnInf) == 0 || xtx.CxlRsnInf[0].Rsn == nil {
				return nil, fmt.Errorf("%w: camt.056 TxInf[%d] missing CxlRsnInf.Rsn.Cd", ErrInvalidISO20022, tIdx)
			}
			rsnCd, err := validateISO20022ReasonCode4(xtx.CxlRsnInf[0].Rsn.Cd, fmt.Sprintf("TxInf[%d].CxlRsnInf.Rsn.Cd", tIdx))
			if err != nil {
				return nil, err
			}
			var orgtrNm string
			if xtx.CxlRsnInf[0].Orgtr != nil {
				orgtrNm = strings.TrimSpace(xtx.CxlRsnInf[0].Orgtr.Nm)
			}
			var txCaseID string
			if xtx.Case != nil {
				txCaseID = strings.TrimSpace(xtx.Case.Id)
			}

			parsedTxs = append(parsedTxs, Camt056CancellationTx{
				CancellationID:                cxlID,
				CaseID:                        txCaseID,
				OriginalMsgID:                 orgMsgID,
				OriginalMsgNameID:             orgMsgNm,
				OriginalCreationDateTime:      orgCreDt,
				OriginalInstructionID:         strings.TrimSpace(xtx.OrgnlInstrId),
				OriginalEndToEndID:            e2e,
				OriginalTxID:                  strings.TrimSpace(xtx.OrgnlTxId),
				OriginalUETR:                  uetr,
				Currency:                      ccy,
				OriginalSettlementAmountMinor: amtMinor,
				OriginalSettlementDate:        sttlmDt,
				CancellationReasonCode:        rsnCd,
				OriginatorName:                orgtrNm,
				AdditionalInfo:                strings.TrimSpace(xtx.CxlRsnInf[0].AddtlInf),
			})
		}
	}

	if r.CtrlData != nil && strings.TrimSpace(r.CtrlData.NbOfTxs) != "" {
		hdrCount, err := parseStrictPositiveCount(r.CtrlData.NbOfTxs, "CtrlData.NbOfTxs")
		if err != nil {
			return nil, err
		}
		if hdrCount != len(parsedTxs) {
			return nil, fmt.Errorf("%w: camt.056 CtrlData.NbOfTxs (%d) != TxInf count (%d)",
				ErrInvalidISO20022, hdrCount, len(parsedTxs))
		}
	}

	return &FIToFIPaymentCancellationRequestV08{
		AssignmentID:     assgnID,
		AssignerBIC:      assgnrBIC,
		AssignerName:     assgnrNm,
		AssigneeBIC:      assgneBIC,
		AssigneeName:     assgneNm,
		CreationDateTime: creDt,
		CaseID:           topCaseID,
		CaseCreatorBIC:   topCreatorBIC,
		Transactions:     parsedTxs,
	}, nil
}

// --- camt.029.001.09 XML structures ---

type xmlCamt029Sts struct {
	Conf string `xml:"Conf"`
}

type xmlCamt029Chrgs struct {
	Amt xmlActiveCurrencyAndAmt `xml:"Amt"`
	Agt *xmlPacs009FIAgent      `xml:"Agt,omitempty"`
}

type xmlCamt029RsltnRltdInf struct {
	IntrBkSttlmAmt *xmlActiveCurrencyAndAmt `xml:"IntrBkSttlmAmt,omitempty"`
	IntrBkSttlmDt  string                   `xml:"IntrBkSttlmDt,omitempty"`
	Chrgs          []xmlCamt029Chrgs        `xml:"Chrgs,omitempty"`
}

type xmlCamt029TxInfAndSts struct {
	CxlStsId            string                   `xml:"CxlStsId,omitempty"`
	RslvdCase           *xmlCamtCase             `xml:"RslvdCase,omitempty"`
	OrgnlGrpInf         *xmlCamtOrgnlGrpInf      `xml:"OrgnlGrpInf,omitempty"`
	OrgnlInstrId        string                   `xml:"OrgnlInstrId,omitempty"`
	OrgnlEndToEndId     string                   `xml:"OrgnlEndToEndId,omitempty"`
	OrgnlTxId           string                   `xml:"OrgnlTxId,omitempty"`
	OrgnlUETR           string                   `xml:"OrgnlUETR"`
	TxCxlSts            string                   `xml:"TxCxlSts,omitempty"`
	CxlStsRsnInf        []xmlCamtCxlRsnInf       `xml:"CxlStsRsnInf,omitempty"`
	OrgnlIntrBkSttlmAmt *xmlActiveCurrencyAndAmt `xml:"OrgnlIntrBkSttlmAmt,omitempty"`
	OrgnlIntrBkSttlmDt  string                   `xml:"OrgnlIntrBkSttlmDt,omitempty"`
	RsltnRltdInf        *xmlCamt029RsltnRltdInf  `xml:"RsltnRltdInf,omitempty"`
}

type xmlCamt029CxlDtls struct {
	TxInfAndSts []xmlCamt029TxInfAndSts `xml:"TxInfAndSts"`
}

type xmlCamt029Root struct {
	Assgnmt   xmlCamtAssgnmt      `xml:"Assgnmt"`
	RslvdCase xmlCamtCase         `xml:"RslvdCase"`
	Sts       xmlCamt029Sts       `xml:"Sts"`
	CxlDtls   []xmlCamt029CxlDtls `xml:"CxlDtls"`
}

type xmlCamt029Document struct {
	XMLName        xml.Name       `xml:"Document"`
	Xmlns          string         `xml:"xmlns,attr"`
	RsltnOfInvstgtn xmlCamt029Root `xml:"RsltnOfInvstgtn"`
}

func isValidCamt029ConfirmationStatus(conf string) bool {
	switch conf {
	case Camt029StatusCancelled, Camt029StatusPartialReturn, Camt029StatusRejected, Camt029StatusPending:
		return true
	default:
		return false
	}
}

func validateCamt029TxAmounts(conf string, d Camt029TxStatus, idx int) (string, error) {
	if d.OriginalSettlementAmountMinor < 0 || d.ReturnedSettlementAmountMinor < 0 || d.ReturnFeeMinor < 0 {
		return "", fmt.Errorf("%w: camt.029 TxInfAndSts[%d] amounts cannot be negative", ErrInvalidISO20022, idx)
	}
	ccy := strings.ToUpper(strings.TrimSpace(d.Currency))
	needCurrency := d.OriginalSettlementAmountMinor > 0 || d.ReturnedSettlementAmountMinor > 0 || d.ReturnFeeMinor > 0
	if needCurrency {
		if _, err := CurrencyMinorDigits(ccy); err != nil {
			return "", fmt.Errorf("%w: camt.029 TxInfAndSts[%d].Currency: %w", ErrInvalidISO20022, idx, err)
		}
	} else if ccy != "" {
		if _, err := CurrencyMinorDigits(ccy); err != nil {
			return "", fmt.Errorf("%w: camt.029 TxInfAndSts[%d].Currency: %w", ErrInvalidISO20022, idx, err)
		}
	}

	switch conf {
	case Camt029StatusRejected, Camt029StatusPending:
		if d.ReturnedSettlementAmountMinor != 0 || d.ReturnFeeMinor != 0 {
			return "", fmt.Errorf("%w: camt.029 status %s cannot include returned settlement (%d) or return fee (%d)",
				ErrInvalidISO20022, conf, d.ReturnedSettlementAmountMinor, d.ReturnFeeMinor)
		}
	case Camt029StatusPartialReturn:
		if d.OriginalSettlementAmountMinor > 0 && d.ReturnedSettlementAmountMinor > 0 {
			tot, ok := safeAddInt64(d.ReturnedSettlementAmountMinor, d.ReturnFeeMinor)
			if !ok {
				return "", ErrArithmeticOverflow
			}
			if tot > d.OriginalSettlementAmountMinor || d.ReturnedSettlementAmountMinor >= d.OriginalSettlementAmountMinor {
				return "", fmt.Errorf("%w: camt.029 PDCR returned(%d) + fee(%d) must be <= original(%d) and returned < original",
					ErrInvalidISO20022, d.ReturnedSettlementAmountMinor, d.ReturnFeeMinor, d.OriginalSettlementAmountMinor)
			}
		}
	case Camt029StatusCancelled:
		if d.OriginalSettlementAmountMinor > 0 && (d.ReturnedSettlementAmountMinor > 0 || d.ReturnFeeMinor > 0) {
			tot, ok := safeAddInt64(d.ReturnedSettlementAmountMinor, d.ReturnFeeMinor)
			if !ok {
				return "", ErrArithmeticOverflow
			}
			if tot > d.OriginalSettlementAmountMinor {
				return "", fmt.Errorf("%w: camt.029 CNCL returned(%d) + fee(%d) exceeds original(%d)",
					ErrInvalidISO20022, d.ReturnedSettlementAmountMinor, d.ReturnFeeMinor, d.OriginalSettlementAmountMinor)
			}
		}
	}
	return ccy, nil
}

// EncodeISO20022Camt029 validates AssignmentID, Assigner/Assignee BICFIs, RslvdCase.Id, Sts.Conf
// (`CNCL`, `PDCR`, `RJCR`, `PDNG`), OrgnlUETR, CxlStsRsnInf reason code, and optional returned settlement / fee
// amounts, emitting canonical ISO 20022 camt.029.001.09 UTF-8 XML.
func EncodeISO20022Camt029(msg ResolutionOfInvestigationV09) ([]byte, error) {
	assgnID := strings.TrimSpace(msg.AssignmentID)
	if assgnID == "" {
		return nil, fmt.Errorf("%w: camt.029 Assgnmt.Id is required", ErrInvalidISO20022)
	}
	assgnrBIC := strings.TrimSpace(msg.AssignerBIC)
	if err := ValidateBICFI(assgnrBIC); err != nil {
		return nil, fmt.Errorf("%w: camt.029 Assgnmt.Assgnr.BICFI: %w", ErrInvalidISO20022, err)
	}
	assgneBIC := strings.TrimSpace(msg.AssigneeBIC)
	if err := ValidateBICFI(assgneBIC); err != nil {
		return nil, fmt.Errorf("%w: camt.029 Assgnmt.Assgne.BICFI: %w", ErrInvalidISO20022, err)
	}
	caseID := strings.TrimSpace(msg.ResolvedCaseID)
	if caseID == "" {
		return nil, fmt.Errorf("%w: camt.029 RslvdCase.Id is required", ErrInvalidISO20022)
	}
	conf := strings.ToUpper(strings.TrimSpace(msg.ConfirmationStatus))
	if !isValidCamt029ConfirmationStatus(conf) {
		return nil, fmt.Errorf("%w: unsupported camt.029 Sts.Conf %q (expected CNCL, PDCR, RJCR, or PDNG)",
			ErrInvalidISO20022, msg.ConfirmationStatus)
	}
	if len(msg.CancellationDetails) == 0 {
		return nil, fmt.Errorf("%w: camt.029 requires at least one CxlDtls.TxInfAndSts item", ErrInvalidISO20022)
	}

	creTime := msg.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	var caseCretr *xmlCamtParty40Choice
	if cBIC := strings.TrimSpace(msg.CaseCreatorBIC); cBIC != "" {
		if err := ValidateBICFI(cBIC); err != nil {
			return nil, fmt.Errorf("%w: camt.029 RslvdCase.Cretr.BICFI: %w", ErrInvalidISO20022, err)
		}
		p := toXMLCamtParty40(cBIC, "")
		caseCretr = &p
	}

	xmlItems := make([]xmlCamt029TxInfAndSts, 0, len(msg.CancellationDetails))
	for i, d := range msg.CancellationDetails {
		uetr := strings.TrimSpace(d.OriginalUETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: camt.029 TxInfAndSts[%d].OrgnlUETR: %w", ErrInvalidISO20022, i, err)
		}

		txSts := strings.ToUpper(strings.TrimSpace(d.TxCancellationStatus))
		if txSts == "" {
			txSts = conf
		}
		if !isValidCamt029ConfirmationStatus(txSts) {
			return nil, fmt.Errorf("%w: camt.029 TxInfAndSts[%d].TxCxlSts invalid %q", ErrInvalidISO20022, i, d.TxCancellationStatus)
		}

		ccy, err := validateCamt029TxAmounts(conf, d, i)
		if err != nil {
			return nil, err
		}

		rawRsn := strings.TrimSpace(d.StatusReasonCode)
		if conf == Camt029StatusRejected && rawRsn == "" {
			return nil, fmt.Errorf("%w: camt.029 RJCR requires CxlStsRsnInf.Rsn.Cd (e.g. LEGL, NOAS, CUST)", ErrInvalidISO20022)
		}
		var rsnList []xmlCamtCxlRsnInf
		if rawRsn != "" || strings.TrimSpace(d.AdditionalInfo) != "" || strings.TrimSpace(d.OriginatorName) != "" {
			var rsnChoice *xmlCamtRsnChoice
			if rawRsn != "" {
				rsnCd, err := validateISO20022ReasonCode4(rawRsn, fmt.Sprintf("TxInfAndSts[%d].CxlStsRsnInf.Rsn.Cd", i))
				if err != nil {
					return nil, err
				}
				rsnChoice = &xmlCamtRsnChoice{Cd: rsnCd}
			}
			var orgtr *xmlCamtPartyNm
			if oNm := strings.TrimSpace(d.OriginatorName); oNm != "" {
				orgtr = &xmlCamtPartyNm{Nm: oNm}
			}
			rsnList = []xmlCamtCxlRsnInf{{
				Orgtr:    orgtr,
				Rsn:      rsnChoice,
				AddtlInf: strings.TrimSpace(d.AdditionalInfo),
			}}
		}

		var orgGrp *xmlCamtOrgnlGrpInf
		if strings.TrimSpace(d.OriginalMsgID) != "" || strings.TrimSpace(d.OriginalMsgNameID) != "" {
			var orgNm string
			if strings.TrimSpace(d.OriginalMsgNameID) != "" {
				orgNm, err = validateOriginalMsgNameID(d.OriginalMsgNameID)
				if err != nil {
					return nil, err
				}
			}
			orgGrp = &xmlCamtOrgnlGrpInf{
				OrgnlMsgId:   strings.TrimSpace(d.OriginalMsgID),
				OrgnlMsgNmId: orgNm,
			}
		}

		var orgAmtElem *xmlActiveCurrencyAndAmt
		if d.OriginalSettlementAmountMinor > 0 {
			s, err := FormatMinorAmount(d.OriginalSettlementAmountMinor, ccy)
			if err != nil {
				return nil, err
			}
			orgAmtElem = &xmlActiveCurrencyAndAmt{Ccy: ccy, Value: s}
		}
		var orgDt string
		if strings.TrimSpace(d.OriginalSettlementDate) != "" {
			orgDt, err = parseISODateStrict(d.OriginalSettlementDate, fmt.Sprintf("TxInfAndSts[%d].OrgnlIntrBkSttlmDt", i))
			if err != nil {
				return nil, err
			}
		}

		var rsltnInfo *xmlCamt029RsltnRltdInf
		if d.ReturnedSettlementAmountMinor > 0 || d.ReturnFeeMinor > 0 || strings.TrimSpace(d.ReturnedSettlementDate) != "" {
			rsltnInfo = &xmlCamt029RsltnRltdInf{}
			if d.ReturnedSettlementAmountMinor > 0 {
				s, err := FormatMinorAmount(d.ReturnedSettlementAmountMinor, ccy)
				if err != nil {
					return nil, err
				}
				rsltnInfo.IntrBkSttlmAmt = &xmlActiveCurrencyAndAmt{Ccy: ccy, Value: s}
			}
			if strings.TrimSpace(d.ReturnedSettlementDate) != "" {
				rDt, err := parseISODateStrict(d.ReturnedSettlementDate, fmt.Sprintf("TxInfAndSts[%d].RsltnRltdInf.IntrBkSttlmDt", i))
				if err != nil {
					return nil, err
				}
				rsltnInfo.IntrBkSttlmDt = rDt
			}
			if d.ReturnFeeMinor > 0 {
				fStr, err := FormatMinorAmount(d.ReturnFeeMinor, ccy)
				if err != nil {
					return nil, err
				}
				chrgBIC := strings.TrimSpace(d.ChargeAgentBIC)
				if chrgBIC == "" {
					chrgBIC = assgnrBIC
				} else if err := ValidateBICFI(chrgBIC); err != nil {
					return nil, fmt.Errorf("%w: camt.029 TxInfAndSts[%d].ChargeAgentBIC: %w", ErrInvalidISO20022, i, err)
				}
				rsltnInfo.Chrgs = []xmlCamt029Chrgs{{
					Amt: xmlActiveCurrencyAndAmt{Ccy: ccy, Value: fStr},
					Agt: &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: chrgBIC}},
				}}
			}
		}

		var txCase *xmlCamtCase
		if rcID := strings.TrimSpace(d.ResolvedCaseID); rcID != "" {
			txCase = &xmlCamtCase{Id: rcID}
		}

		xmlItems = append(xmlItems, xmlCamt029TxInfAndSts{
			CxlStsId:            strings.TrimSpace(d.CancellationStatusID),
			RslvdCase:           txCase,
			OrgnlGrpInf:         orgGrp,
			OrgnlInstrId:        strings.TrimSpace(d.OriginalInstructionID),
			OrgnlEndToEndId:     strings.TrimSpace(d.OriginalEndToEndID),
			OrgnlTxId:           strings.TrimSpace(d.OriginalTxID),
			OrgnlUETR:           uetr,
			TxCxlSts:            txSts,
			CxlStsRsnInf:        rsnList,
			OrgnlIntrBkSttlmAmt: orgAmtElem,
			OrgnlIntrBkSttlmDt:  orgDt,
			RsltnRltdInf:        rsltnInfo,
		})
	}

	doc := xmlCamt029Document{
		Xmlns: ISO20022Camt029Namespace,
		RsltnOfInvstgtn: xmlCamt029Root{
			Assgnmt: xmlCamtAssgnmt{
				Id:      assgnID,
				Assgnr:  toXMLCamtParty40(assgnrBIC, msg.AssignerName),
				Assgne:  toXMLCamtParty40(assgneBIC, msg.AssigneeName),
				CreDtTm: formatRFC3339UTC(creTime),
			},
			RslvdCase: xmlCamtCase{
				Id:    caseID,
				Cretr: caseCretr,
			},
			Sts:     xmlCamt029Sts{Conf: conf},
			CxlDtls: []xmlCamt029CxlDtls{{TxInfAndSts: xmlItems}},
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

// ParseISO20022Camt029 parses and strictly validates an ISO 20022 camt.029.001.09 XML document.
func ParseISO20022Camt029(xmlBytes []byte) (*ResolutionOfInvestigationV09, error) {
	var doc xmlCamt029Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: camt.029 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Camt029Namespace {
		return nil, fmt.Errorf("%w: unexpected camt.029 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Camt029Namespace)
	}

	r := doc.RsltnOfInvstgtn
	assgnID := strings.TrimSpace(r.Assgnmt.Id)
	if assgnID == "" {
		return nil, fmt.Errorf("%w: missing camt.029 Assgnmt.Id", ErrInvalidISO20022)
	}
	assgnrBIC, assgnrNm, err := fromXMLCamtParty40(r.Assgnmt.Assgnr, "Assgnmt.Assgnr")
	if err != nil {
		return nil, err
	}
	assgneBIC, assgneNm, err := fromXMLCamtParty40(r.Assgnmt.Assgne, "Assgnmt.Assgne")
	if err != nil {
		return nil, err
	}
	creDt, err := parseRFC3339Strict(r.Assgnmt.CreDtTm, "Assgnmt.CreDtTm")
	if err != nil {
		return nil, err
	}

	caseID := strings.TrimSpace(r.RslvdCase.Id)
	if caseID == "" {
		return nil, fmt.Errorf("%w: missing camt.029 RslvdCase.Id", ErrInvalidISO20022)
	}
	var caseCreatorBIC string
	if r.RslvdCase.Cretr != nil {
		caseCreatorBIC, _, err = fromXMLCamtParty40(*r.RslvdCase.Cretr, "RslvdCase.Cretr")
		if err != nil {
			return nil, err
		}
	}

	conf := strings.ToUpper(strings.TrimSpace(r.Sts.Conf))
	if !isValidCamt029ConfirmationStatus(conf) {
		return nil, fmt.Errorf("%w: invalid camt.029 Sts.Conf %q", ErrInvalidISO20022, r.Sts.Conf)
	}
	if len(r.CxlDtls) == 0 {
		return nil, fmt.Errorf("%w: missing camt.029 CxlDtls", ErrInvalidISO20022)
	}

	var details []Camt029TxStatus
	for cIdx, cd := range r.CxlDtls {
		if len(cd.TxInfAndSts) == 0 {
			return nil, fmt.Errorf("%w: camt.029 CxlDtls[%d] contains zero TxInfAndSts items", ErrInvalidISO20022, cIdx)
		}
		for tIdx, x := range cd.TxInfAndSts {
			uetr := strings.TrimSpace(x.OrgnlUETR)
			if err := ValidateUETR(uetr); err != nil {
				return nil, fmt.Errorf("%w: camt.029 TxInfAndSts[%d].OrgnlUETR: %w", ErrInvalidISO20022, tIdx, err)
			}

			txSts := strings.ToUpper(strings.TrimSpace(x.TxCxlSts))
			if txSts == "" {
				txSts = conf
			}
			if !isValidCamt029ConfirmationStatus(txSts) {
				return nil, fmt.Errorf("%w: camt.029 TxInfAndSts[%d] invalid TxCxlSts %q", ErrInvalidISO20022, tIdx, x.TxCxlSts)
			}

			var rsnCd, orgtrNm, addtlInf string
			if len(x.CxlStsRsnInf) > 0 {
				if x.CxlStsRsnInf[0].Rsn != nil && strings.TrimSpace(x.CxlStsRsnInf[0].Rsn.Cd) != "" {
					rsnCd, err = validateISO20022ReasonCode4(
						x.CxlStsRsnInf[0].Rsn.Cd,
						fmt.Sprintf("TxInfAndSts[%d].CxlStsRsnInf.Rsn.Cd", tIdx),
					)
					if err != nil {
						return nil, err
					}
				}
				if x.CxlStsRsnInf[0].Orgtr != nil {
					orgtrNm = strings.TrimSpace(x.CxlStsRsnInf[0].Orgtr.Nm)
				}
				addtlInf = strings.TrimSpace(x.CxlStsRsnInf[0].AddtlInf)
			}
			if conf == Camt029StatusRejected && rsnCd == "" {
				return nil, fmt.Errorf("%w: camt.029 RJCR TxInfAndSts[%d] missing CxlStsRsnInf.Rsn.Cd", ErrInvalidISO20022, tIdx)
			}

			var ccy string
			var orgAmtMinor, retAmtMinor, feeMinor int64
			var orgDt, retDt, chrgBIC string

			if x.OrgnlIntrBkSttlmAmt != nil {
				ccy = strings.ToUpper(strings.TrimSpace(x.OrgnlIntrBkSttlmAmt.Ccy))
				orgAmtMinor, err = parseStrictMinorAmountExactScale(
					x.OrgnlIntrBkSttlmAmt.Value,
					ccy,
					fmt.Sprintf("TxInfAndSts[%d].OrgnlIntrBkSttlmAmt", tIdx),
				)
				if err != nil {
					return nil, err
				}
			}
			if strings.TrimSpace(x.OrgnlIntrBkSttlmDt) != "" {
				orgDt, err = parseISODateStrict(x.OrgnlIntrBkSttlmDt, fmt.Sprintf("TxInfAndSts[%d].OrgnlIntrBkSttlmDt", tIdx))
				if err != nil {
					return nil, err
				}
			}

			if x.RsltnRltdInf != nil {
				if x.RsltnRltdInf.IntrBkSttlmAmt != nil {
					rCcy := strings.ToUpper(strings.TrimSpace(x.RsltnRltdInf.IntrBkSttlmAmt.Ccy))
					if ccy == "" {
						ccy = rCcy
					} else if rCcy != ccy {
						return nil, fmt.Errorf("%w: camt.029 TxInfAndSts[%d] returned currency %s != original currency %s",
							ErrInvalidISO20022, tIdx, rCcy, ccy)
					}
					retAmtMinor, err = parseStrictMinorAmountExactScale(
						x.RsltnRltdInf.IntrBkSttlmAmt.Value,
						rCcy,
						fmt.Sprintf("TxInfAndSts[%d].RsltnRltdInf.IntrBkSttlmAmt", tIdx),
					)
					if err != nil {
						return nil, err
					}
				}
				if strings.TrimSpace(x.RsltnRltdInf.IntrBkSttlmDt) != "" {
					retDt, err = parseISODateStrict(
						x.RsltnRltdInf.IntrBkSttlmDt,
						fmt.Sprintf("TxInfAndSts[%d].RsltnRltdInf.IntrBkSttlmDt", tIdx),
					)
					if err != nil {
						return nil, err
					}
				}
				for chIdx, ch := range x.RsltnRltdInf.Chrgs {
					cCcy := strings.ToUpper(strings.TrimSpace(ch.Amt.Ccy))
					if ccy == "" {
						ccy = cCcy
					} else if cCcy != ccy {
						return nil, fmt.Errorf("%w: camt.029 TxInfAndSts[%d].Chrgs[%d] currency %s != %s",
							ErrInvalidISO20022, tIdx, chIdx, cCcy, ccy)
					}
					chAmt, err := parseStrictMinorAmountExactScale(
						ch.Amt.Value,
						cCcy,
						fmt.Sprintf("TxInfAndSts[%d].Chrgs[%d].Amt", tIdx, chIdx),
					)
					if err != nil {
						return nil, err
					}
					var ok bool
					feeMinor, ok = safeAddInt64(feeMinor, chAmt)
					if !ok {
						return nil, ErrArithmeticOverflow
					}
					if ch.Agt != nil && strings.TrimSpace(ch.Agt.FinInstnId.BICFI) != "" {
						b := strings.TrimSpace(ch.Agt.FinInstnId.BICFI)
						if err := ValidateBICFI(b); err != nil {
							return nil, fmt.Errorf("%w: camt.029 Chrgs[%d].Agt.BICFI: %w", ErrInvalidISO20022, chIdx, err)
						}
						if chrgBIC == "" {
							chrgBIC = b
						}
					}
				}
			}

			var orgMsgID, orgMsgNm string
			if x.OrgnlGrpInf != nil {
				orgMsgID = strings.TrimSpace(x.OrgnlGrpInf.OrgnlMsgId)
				if strings.TrimSpace(x.OrgnlGrpInf.OrgnlMsgNmId) != "" {
					orgMsgNm, err = validateOriginalMsgNameID(x.OrgnlGrpInf.OrgnlMsgNmId)
					if err != nil {
						return nil, err
					}
				}
			}
			var txCaseID string
			if x.RslvdCase != nil {
				txCaseID = strings.TrimSpace(x.RslvdCase.Id)
			}

			item := Camt029TxStatus{
				CancellationStatusID:          strings.TrimSpace(x.CxlStsId),
				ResolvedCaseID:                txCaseID,
				OriginalMsgID:                 orgMsgID,
				OriginalMsgNameID:             orgMsgNm,
				OriginalInstructionID:         strings.TrimSpace(x.OrgnlInstrId),
				OriginalEndToEndID:            strings.TrimSpace(x.OrgnlEndToEndId),
				OriginalTxID:                  strings.TrimSpace(x.OrgnlTxId),
				OriginalUETR:                  uetr,
				TxCancellationStatus:          txSts,
				StatusReasonCode:              rsnCd,
				OriginatorName:                orgtrNm,
				AdditionalInfo:                addtlInf,
				Currency:                      ccy,
				OriginalSettlementAmountMinor: orgAmtMinor,
				OriginalSettlementDate:        orgDt,
				ReturnedSettlementAmountMinor: retAmtMinor,
				ReturnedSettlementDate:        retDt,
				ReturnFeeMinor:                feeMinor,
				ChargeAgentBIC:                chrgBIC,
			}
			if _, err := validateCamt029TxAmounts(conf, item, tIdx); err != nil {
				return nil, err
			}
			details = append(details, item)
		}
	}

	return &ResolutionOfInvestigationV09{
		AssignmentID:        assgnID,
		AssignerBIC:         assgnrBIC,
		AssignerName:        assgnrNm,
		AssigneeBIC:         assgneBIC,
		AssigneeName:        assgneNm,
		CreationDateTime:    creDt,
		ResolvedCaseID:      caseID,
		CaseCreatorBIC:      caseCreatorBIC,
		ConfirmationStatus:  conf,
		CancellationDetails: details,
	}, nil
}

// ============================================================================
// 5. Correspondent pacs.009 Settlement & Stateful camt.056 / camt.029 Workflow
// ============================================================================

// CorrespondentWireRequest specifies an outbound or inbound ISO 20022 pacs.009.001.08 correspondent wire on FXTreasuryDesk.
type CorrespondentWireRequest struct {
	SettlementID               string    `json:"settlement_id"`
	UETR                       string    `json:"uetr,omitempty"`
	MsgID                      string    `json:"msg_id,omitempty"`
	InstructionID              string    `json:"instruction_id,omitempty"`
	EndToEndID                 string    `json:"end_to_end_id,omitempty"`
	TxID                       string    `json:"tx_id,omitempty"`
	Direction                  string    `json:"direction,omitempty"` // "OUTBOUND" (default) or "INBOUND"
	Currency                   string    `json:"currency"`
	AmountMinor                int64     `json:"amount_minor"`
	CounterpartyBIC            string    `json:"counterparty_bic"`
	CounterpartyName           string    `json:"counterparty_name,omitempty"`
	SettlementMethod           string    `json:"settlement_method,omitempty"` // defaults to "INDA"
	ClearingSystem             string    `json:"clearing_system,omitempty"`
	DebtorAccountIBAN          string    `json:"debtor_account_iban,omitempty"`
	CreditorAccountIBAN        string    `json:"creditor_account_iban,omitempty"`
	UnderlyingCustomerDebtor   string    `json:"underlying_customer_debtor,omitempty"`
	UnderlyingCustomerCreditor string    `json:"underlying_customer_creditor,omitempty"`
	RemittanceInfo             string    `json:"remittance_info,omitempty"`
	SettledAt                  time.Time `json:"settled_at,omitempty"`
}

// CorrespondentWireResult reports a settled ISO 20022 pacs.009.001.08 correspondent wire on FXTreasuryDesk.
type CorrespondentWireResult struct {
	SettlementID     string    `json:"settlement_id"`
	MsgID            string    `json:"msg_id"`
	UETR             string    `json:"uetr"`
	InstructionID    string    `json:"instruction_id"`
	EndToEndID       string    `json:"end_to_end_id"`
	TxID             string    `json:"tx_id"`
	Direction        string    `json:"direction"`
	Currency         string    `json:"currency"`
	AmountMinor      int64     `json:"amount_minor"`
	CounterpartyBIC  string    `json:"counterparty_bic"`
	CounterpartyName string    `json:"counterparty_name"`
	SettlementDate   string    `json:"settlement_date"`
	LedgerTxID       string    `json:"ledger_tx_id"`
	Pacs009XML       []byte    `json:"pacs009_xml"`
	SettledAt        time.Time `json:"settled_at"`
	TrialBalanceOK   bool      `json:"trial_balance_ok"`
	IdempotentReplay bool      `json:"idempotent_replay"`
}

type correspondentWireEntry struct {
	fingerprint string
	result      *CorrespondentWireResult
}

func cloneCorrespondentWireResult(r *CorrespondentWireResult, replay bool) *CorrespondentWireResult {
	cp := *r
	if len(r.Pacs009XML) > 0 {
		cp.Pacs009XML = append([]byte(nil), r.Pacs009XML...)
	}
	cp.IdempotentReplay = replay
	return &cp
}

func computeCorrespondentWireFingerprint(req CorrespondentWireRequest, uetr, dir string) string {
	return strings.Join([]string{
		strings.TrimSpace(req.SettlementID),
		uetr,
		strings.TrimSpace(req.MsgID),
		strings.TrimSpace(req.InstructionID),
		strings.TrimSpace(req.EndToEndID),
		strings.TrimSpace(req.TxID),
		dir,
		strings.ToUpper(strings.TrimSpace(req.Currency)),
		strconv.FormatInt(req.AmountMinor, 10),
		strings.TrimSpace(req.CounterpartyBIC),
		strings.TrimSpace(req.CounterpartyName),
		strings.ToUpper(strings.TrimSpace(req.SettlementMethod)),
		strings.ToUpper(strings.TrimSpace(req.ClearingSystem)),
		strings.TrimSpace(req.DebtorAccountIBAN),
		strings.TrimSpace(req.CreditorAccountIBAN),
		strings.TrimSpace(req.RemittanceInfo),
	}, "|")
}

// SettleCorrespondentPacs009 settles an outbound or inbound ISO 20022 pacs.009.001.08 correspondent wire
// idempotently by SettlementID and UETR on FXTreasuryDesk, enforcing Nostro liquidity on outbound wires
// and emitting canonical pacs.009.001.08 XML.
func (d *FXTreasuryDesk) SettleCorrespondentPacs009(req CorrespondentWireRequest) (*CorrespondentWireResult, error) {
	settleID := strings.TrimSpace(req.SettlementID)
	if settleID == "" {
		return nil, fmt.Errorf("%w: settlement_id is required", ErrInvalidTxID)
	}
	uetr := strings.TrimSpace(req.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, err
		}
	} else {
		uetr = DeterministicUETR("pacs009-wire:" + settleID)
	}

	dir := strings.ToUpper(strings.TrimSpace(req.Direction))
	if dir == "" {
		dir = "OUTBOUND"
	}
	if dir != "OUTBOUND" && dir != "INBOUND" {
		return nil, fmt.Errorf("%w: invalid correspondent wire direction %q (expected OUTBOUND or INBOUND)",
			ErrInvalidISO20022, req.Direction)
	}

	cptyBIC := strings.TrimSpace(req.CounterpartyBIC)
	if err := ValidateBICFI(cptyBIC); err != nil {
		return nil, err
	}
	cptyName := strings.TrimSpace(req.CounterpartyName)
	if cptyName == "" {
		cptyName = cptyBIC
	}
	if req.AmountMinor <= 0 {
		return nil, fmt.Errorf("%w: amount_minor (%d) must be > 0", ErrUnbalancedPostings, req.AmountMinor)
	}

	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	fp := computeCorrespondentWireFingerprint(req, uetr, dir)

	d.mu.Lock()
	defer d.mu.Unlock()

	exByID, hasID := d.wiresBySettlementID[settleID]
	exByUETR, hasUETR := d.wiresByUETR[uetr]
	if hasID || hasUETR {
		if hasID != hasUETR || exByID != exByUETR || exByID.fingerprint != fp {
			return nil, fmt.Errorf("%w: correspondent wire settlement_id=%q uetr=%s", ErrPvPIdempotencyConflict, settleID, uetr)
		}
		return cloneCorrespondentWireResult(exByID.result, true), nil
	}
	if _, pvpUETR := d.byUETR[uetr]; pvpUETR {
		return nil, fmt.Errorf("%w: uetr=%s already used by PvP settlement", ErrPvPIdempotencyConflict, uetr)
	}
	if _, pvpID := d.bySettlementID[settleID]; pvpID {
		return nil, fmt.Errorf("%w: settlement_id=%q already used by PvP settlement", ErrPvPIdempotencyConflict, settleID)
	}

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, fmt.Errorf("%w: currency %q is not configured on desk %s", ErrUnsupportedCurrency, req.Currency, d.cfg.DeskID)
	}

	nostroID := FXNostroReserveAccountID(ccy)
	clearingID := FXCounterpartyClearingAccountID(ccy)
	if dir == "OUTBOUND" {
		avail := sub.Balance(nostroID)
		if avail < req.AmountMinor {
			return nil, fmt.Errorf("%w: %s available Nostro %d < required %d",
				ErrInsufficientNostroLiquidity, ccy, avail, req.AmountMinor)
		}
	}

	settledAt := req.SettledAt
	if settledAt.IsZero() {
		settledAt = time.Now().UTC()
	}
	sttlmDt := settledAt.UTC().Format("2006-01-02")

	msgID := strings.TrimSpace(req.MsgID)
	if msgID == "" {
		msgID = "PACS009-WIRE-" + settleID
	}
	instrID := strings.TrimSpace(req.InstructionID)
	if instrID == "" {
		instrID = "INSTR-WIRE-" + settleID
	}
	e2e := strings.TrimSpace(req.EndToEndID)
	if e2e == "" {
		e2e = "E2E-WIRE-" + settleID
	}
	wireTxID := strings.TrimSpace(req.TxID)
	if wireTxID == "" {
		wireTxID = "TX-WIRE-" + settleID
	}

	var instgBIC, instdBIC, dbtrBIC, dbtrNm, cdtrBIC, cdtrNm string
	if dir == "OUTBOUND" {
		instgBIC = d.cfg.InstitutionBIC
		instdBIC = cptyBIC
		dbtrBIC = d.cfg.InstitutionBIC
		dbtrNm = d.cfg.InstitutionName
		cdtrBIC = cptyBIC
		cdtrNm = cptyName
	} else {
		instgBIC = cptyBIC
		instdBIC = d.cfg.InstitutionBIC
		dbtrBIC = cptyBIC
		dbtrNm = cptyName
		cdtrBIC = d.cfg.InstitutionBIC
		cdtrNm = d.cfg.InstitutionName
	}

	pacsXML, err := EncodeISO20022Pacs009(ISO20022Pacs009Message{
		MsgID:               msgID,
		CreationDateTime:    settledAt,
		SettlementDate:      sttlmDt,
		SettlementMethod:    strings.TrimSpace(req.SettlementMethod),
		ClearingSystem:      strings.TrimSpace(req.ClearingSystem),
		InstructingAgentBIC: instgBIC,
		InstructedAgentBIC:  instdBIC,
		Transactions: []ISO20022Pacs009Tx{{
			InstructionID:              instrID,
			EndToEndID:                 e2e,
			TxID:                       wireTxID,
			UETR:                       uetr,
			AmountMinor:                req.AmountMinor,
			Currency:                   ccy,
			DebtorFIBIC:                dbtrBIC,
			DebtorFIName:               dbtrNm,
			CreditorFIBIC:              cdtrBIC,
			CreditorFIName:             cdtrNm,
			DebtorAccountIBAN:          req.DebtorAccountIBAN,
			CreditorAccountIBAN:        req.CreditorAccountIBAN,
			UnderlyingCustomerDebtor:   req.UnderlyingCustomerDebtor,
			UnderlyingCustomerCreditor: req.UnderlyingCustomerCreditor,
			RemittanceInfo:             req.RemittanceInfo,
		}},
	})
	if err != nil {
		return nil, err
	}

	ledgerTxID := "pacs009-wire-" + strings.ToLower(dir) + "-" + uetr
	var postings []Posting
	var desc string
	if dir == "OUTBOUND" {
		desc = fmt.Sprintf("Settle outbound correspondent pacs.009 %s wire (%s)", ccy, settleID)
		postings = []Posting{
			{
				AccountID:   clearingID,
				Type:        EntryDebit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "correspondent wire beneficiary settlement " + settleID,
			},
			{
				AccountID:   nostroID,
				Type:        EntryCredit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "outbound pacs.009 nostro outflow " + settleID,
			},
		}
	} else {
		desc = fmt.Sprintf("Settle inbound correspondent pacs.009 %s wire (%s)", ccy, settleID)
		postings = []Posting{
			{
				AccountID:   nostroID,
				Type:        EntryDebit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "inbound pacs.009 nostro inflow " + settleID,
			},
			{
				AccountID:   clearingID,
				Type:        EntryCredit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "correspondent wire clearing credit " + settleID,
			},
		}
	}

	committed, err := sub.CommitTransaction(Transaction{
		TxID:           ledgerTxID,
		IdempotencyKey: ledgerTxID,
		ExternalRef:    uetr,
		Description:    desc,
		Timestamp:      settledAt,
		Metadata: map[string]string{
			"settlement_id":  settleID,
			"msg_id":         msgID,
			"instruction_id": instrID,
			"end_to_end_id":  e2e,
			"tx_id":          wireTxID,
			"uetr":           uetr,
			"direction":      dir,
		},
		Postings: postings,
	})
	if err != nil {
		return nil, err
	}

	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor

	res := &CorrespondentWireResult{
		SettlementID:     settleID,
		MsgID:            msgID,
		UETR:             uetr,
		InstructionID:    instrID,
		EndToEndID:       e2e,
		TxID:             wireTxID,
		Direction:        dir,
		Currency:         ccy,
		AmountMinor:      req.AmountMinor,
		CounterpartyBIC:  cptyBIC,
		CounterpartyName: cptyName,
		SettlementDate:   sttlmDt,
		LedgerTxID:       committed.TxID,
		Pacs009XML:       pacsXML,
		SettledAt:        settledAt,
		TrialBalanceOK:   tbOK,
		IdempotentReplay: false,
	}
	entry := &correspondentWireEntry{
		fingerprint: fp,
		result:      res,
	}
	d.wiresBySettlementID[settleID] = entry
	d.wiresByUETR[uetr] = entry
	return cloneCorrespondentWireResult(res, false), nil
}

// GetCorrespondentWire retrieves a settled correspondent pacs.009 wire by settlementID or UETR.
func (d *FXTreasuryDesk) GetCorrespondentWire(idOrUETR string) (*CorrespondentWireResult, bool) {
	key := strings.TrimSpace(idOrUETR)
	d.mu.RLock()
	defer d.mu.RUnlock()
	if e, ok := d.wiresBySettlementID[key]; ok {
		return cloneCorrespondentWireResult(e.result, false), true
	}
	if e, ok := d.wiresByUETR[key]; ok {
		return cloneCorrespondentWireResult(e.result, false), true
	}
	return nil, false
}

// PaymentRecallRequest initiates an ISO 20022 camt.056.001.08 recall against a settled outbound wire on FXTreasuryDesk.
type PaymentRecallRequest struct {
	RecallID               string    `json:"recall_id"`
	CaseID                 string    `json:"case_id,omitempty"`
	CancellationID         string    `json:"cancellation_id,omitempty"`
	OriginalSettlementID   string    `json:"original_settlement_id,omitempty"`
	OriginalUETR           string    `json:"original_uetr,omitempty"`
	OriginalMsgID          string    `json:"original_msg_id,omitempty"`
	OriginalMsgNameID      string    `json:"original_msg_name_id,omitempty"`
	OriginalInstructionID  string    `json:"original_instruction_id,omitempty"`
	OriginalEndToEndID     string    `json:"original_end_to_end_id,omitempty"`
	OriginalTxID           string    `json:"original_tx_id,omitempty"`
	Currency               string    `json:"currency,omitempty"`
	OriginalAmountMinor    int64     `json:"original_amount_minor,omitempty"`
	OriginalSettlementDate string    `json:"original_settlement_date,omitempty"`
	AssigneeBIC            string    `json:"assignee_bic,omitempty"`
	AssigneeName           string    `json:"assignee_name,omitempty"`
	ReasonCode             string    `json:"reason_code"` // "DUPL", "FRAD", "TECH", "AM09", "CUST"
	AdditionalInfo         string    `json:"additional_info,omitempty"`
	RequestedAt            time.Time `json:"requested_at,omitempty"`
}

// PaymentRecallResolutionRequest resolves an open camt.056 recall via ISO 20022 camt.029.001.09.
// Callers may supply either raw inbound `Camt029XML` (validated via ParseISO20022Camt029) or structured resolution fields.
type PaymentRecallResolutionRequest struct {
	RecallID            string    `json:"recall_id,omitempty"`
	ResolutionID        string    `json:"resolution_id,omitempty"`
	ConfirmationStatus  string    `json:"confirmation_status,omitempty"` // "CNCL", "PDCR", "RJCR", or "PDNG"
	StatusReasonCode    string    `json:"status_reason_code,omitempty"`  // e.g. "LEGL", "NOAS", "CUST", "ARDT"
	ReturnedAmountMinor int64     `json:"returned_amount_minor,omitempty"`
	ReturnFeeMinor      int64     `json:"return_fee_minor,omitempty"`
	AdditionalInfo      string    `json:"additional_info,omitempty"`
	ResolvedAt          time.Time `json:"resolved_at,omitempty"`
	Camt029XML          []byte    `json:"camt029_xml,omitempty"`
}

// PaymentRecallRecord captures the complete auditable state of a camt.056 / camt.029 payment recall investigation.
type PaymentRecallRecord struct {
	RecallID                string    `json:"recall_id"`
	CaseID                  string    `json:"case_id"`
	CancellationID          string    `json:"cancellation_id"`
	AssignmentID            string    `json:"assignment_id"`
	OriginalSettlementID    string    `json:"original_settlement_id,omitempty"`
	OriginalUETR            string    `json:"original_uetr"`
	OriginalMsgID           string    `json:"original_msg_id"`
	OriginalMsgNameID       string    `json:"original_msg_name_id"`
	OriginalInstructionID   string    `json:"original_instruction_id,omitempty"`
	OriginalEndToEndID      string    `json:"original_end_to_end_id"`
	OriginalTxID            string    `json:"original_tx_id,omitempty"`
	Currency                string    `json:"currency"`
	OriginalAmountMinor     int64     `json:"original_amount_minor"`
	OriginalSettlementDate  string    `json:"original_settlement_date"`
	AssignerBIC             string    `json:"assigner_bic"`
	AssigneeBIC             string    `json:"assignee_bic"`
	CancellationReasonCode  string    `json:"cancellation_reason_code"`
	AdditionalInfo          string    `json:"additional_info,omitempty"`
	Status                  string    `json:"status"` // "OPEN", "RESOLVED_RETURNED", or "RESOLVED_REJECTED"
	LastConfirmationStatus  string    `json:"last_confirmation_status,omitempty"`
	ResolutionReasonCode    string    `json:"resolution_reason_code,omitempty"`
	ResolutionAdditionalInfo string   `json:"resolution_additional_info,omitempty"`
	ReturnedAmountMinor     int64     `json:"returned_amount_minor"`
	ReturnFeeMinor          int64     `json:"return_fee_minor"`
	UnreturnedAmountMinor   int64     `json:"unreturned_amount_minor"`
	InitiationLedgerTxID    string    `json:"initiation_ledger_tx_id"`
	ResolutionLedgerTxID    string    `json:"resolution_ledger_tx_id,omitempty"`
	PendingSuspenseAccount  string    `json:"pending_suspense_account"`
	TrialBalanceOK          bool      `json:"trial_balance_ok"`
	IdempotentReplay        bool      `json:"idempotent_replay"`
	RequestedAt             time.Time `json:"requested_at"`
	ResolvedAt              time.Time `json:"resolved_at,omitempty"`
}

type paymentRecallEntry struct {
	initFingerprint    string
	resolveFingerprint string
	offsetAccountID    string
	record             *PaymentRecallRecord
	camt056XML         []byte
	camt029XML         []byte
}

func clonePaymentRecallRecord(r *PaymentRecallRecord, replay bool) *PaymentRecallRecord {
	cp := *r
	cp.IdempotentReplay = replay
	return &cp
}

func computeRecallInitFingerprint(req PaymentRecallRequest) string {
	return strings.Join([]string{
		strings.TrimSpace(req.RecallID),
		strings.TrimSpace(req.CaseID),
		strings.TrimSpace(req.CancellationID),
		strings.TrimSpace(req.OriginalSettlementID),
		strings.TrimSpace(req.OriginalUETR),
		strings.TrimSpace(req.OriginalMsgID),
		strings.ToLower(strings.TrimSpace(req.OriginalMsgNameID)),
		strings.TrimSpace(req.OriginalEndToEndID),
		strings.ToUpper(strings.TrimSpace(req.Currency)),
		strconv.FormatInt(req.OriginalAmountMinor, 10),
		strings.TrimSpace(req.OriginalSettlementDate),
		strings.TrimSpace(req.AssigneeBIC),
		strings.ToUpper(strings.TrimSpace(req.ReasonCode)),
		strings.TrimSpace(req.AdditionalInfo),
	}, "|")
}

// InitiatePaymentRecallCamt056 initiates an ISO 20022 camt.056.001.08 recall for a settled outbound wire:
//   - Looks up the underlying wire by `OriginalSettlementID` or `OriginalUETR` (supporting both `SettleCorrespondentPacs009`
//     and `ExecuteCLSPvPSettlement` / `ExecutePvPSettlement`, as well as explicit external wire details).
//   - Enforces `RecallID` idempotency (`ErrRecallConflict` on parameter mismatch) and rejects duplicate active recalls
//     on the same UETR (`ErrDuplicateActiveRecall`) or recalls on already-returned wires (`ErrRecallStateConflict`).
//   - Reclassifies the recalled claim into `fx:<ccy>:asset:recall_claim_pending` without distorting Nostro Reserve
//     until funds actually return, and emits canonical `camt.056.001.08` XML.
func (d *FXTreasuryDesk) InitiatePaymentRecallCamt056(req PaymentRecallRequest) (*PaymentRecallRecord, []byte, error) {
	recallID := strings.TrimSpace(req.RecallID)
	if recallID == "" {
		return nil, nil, fmt.Errorf("%w: recall_id is required", ErrInvalidRecallRequest)
	}
	rsnCd, err := validateISO20022ReasonCode4(req.ReasonCode, "PaymentRecallRequest.ReasonCode")
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidRecallRequest, err)
	}

	initFP := computeRecallInitFingerprint(req)

	d.mu.Lock()
	defer d.mu.Unlock()

	if existing, exists := d.recallsByID[recallID]; exists {
		if existing.initFingerprint != initFP {
			return nil, nil, fmt.Errorf("%w: recall_id=%q reused with conflicting parameters", ErrRecallConflict, recallID)
		}
		return clonePaymentRecallRecord(existing.record, true), append([]byte(nil), existing.camt056XML...), nil
	}

	// Resolve underlying wire metadata from desk records or explicit external fields.
	settleID := strings.TrimSpace(req.OriginalSettlementID)
	uetr := strings.TrimSpace(req.OriginalUETR)
	orgMsgID := strings.TrimSpace(req.OriginalMsgID)
	orgMsgNm := strings.TrimSpace(req.OriginalMsgNameID)
	orgInstrID := strings.TrimSpace(req.OriginalInstructionID)
	orgE2E := strings.TrimSpace(req.OriginalEndToEndID)
	orgTxID := strings.TrimSpace(req.OriginalTxID)
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	amtMinor := req.OriginalAmountMinor
	sttlmDt := strings.TrimSpace(req.OriginalSettlementDate)
	assigneeBIC := strings.TrimSpace(req.AssigneeBIC)
	assigneeNm := strings.TrimSpace(req.AssigneeName)
	var orgCreDt time.Time
	var offsetAcctID string

	var matchedWire *CorrespondentWireResult
	if settleID != "" {
		if w, ok := d.wiresBySettlementID[settleID]; ok {
			matchedWire = w.result
		}
	}
	if matchedWire == nil && uetr != "" {
		if w, ok := d.wiresByUETR[uetr]; ok {
			matchedWire = w.result
		}
	}

	var matchedPvP *PvPSettlementResult
	if matchedWire == nil {
		if settleID != "" {
			if p, ok := d.bySettlementID[settleID]; ok {
				matchedPvP = p.result
			}
		}
		if matchedPvP == nil && uetr != "" {
			if p, ok := d.byUETR[uetr]; ok {
				matchedPvP = p.result
			}
		}
	}

	switch {
	case matchedWire != nil:
		if matchedWire.Direction != "OUTBOUND" {
			return nil, nil, fmt.Errorf("%w: wire %s (%s) is %s; camt.056 recalls outbound wires",
				ErrInvalidRecallRequest, matchedWire.SettlementID, matchedWire.UETR, matchedWire.Direction)
		}
		if settleID != "" && settleID != matchedWire.SettlementID {
			return nil, nil, fmt.Errorf("%w: OriginalSettlementID %q != wire %q",
				ErrInvalidRecallRequest, settleID, matchedWire.SettlementID)
		}
		if uetr != "" && uetr != matchedWire.UETR {
			return nil, nil, fmt.Errorf("%w: OriginalUETR %q != wire %q",
				ErrInvalidRecallRequest, uetr, matchedWire.UETR)
		}
		if ccy != "" && ccy != matchedWire.Currency {
			return nil, nil, fmt.Errorf("%w: currency %s != wire currency %s",
				ErrCurrencyMismatch, ccy, matchedWire.Currency)
		}
		if amtMinor > 0 && amtMinor != matchedWire.AmountMinor {
			return nil, nil, fmt.Errorf("%w: OriginalAmountMinor %d != wire amount %d",
				ErrInvalidRecallRequest, amtMinor, matchedWire.AmountMinor)
		}
		settleID = matchedWire.SettlementID
		uetr = matchedWire.UETR
		if orgMsgID == "" {
			orgMsgID = matchedWire.MsgID
		}
		if orgMsgNm == "" {
			orgMsgNm = "pacs.009.001.08"
		}
		if orgInstrID == "" {
			orgInstrID = matchedWire.InstructionID
		}
		if orgE2E == "" {
			orgE2E = matchedWire.EndToEndID
		}
		if orgTxID == "" {
			orgTxID = matchedWire.TxID
		}
		ccy = matchedWire.Currency
		amtMinor = matchedWire.AmountMinor
		if sttlmDt == "" {
			sttlmDt = matchedWire.SettlementDate
		}
		if assigneeBIC == "" {
			assigneeBIC = matchedWire.CounterpartyBIC
		}
		if assigneeNm == "" {
			assigneeNm = matchedWire.CounterpartyName
		}
		orgCreDt = matchedWire.SettledAt
		offsetAcctID = FXCounterpartyClearingAccountID(ccy)

	case matchedPvP != nil:
		if matchedPvP.Status != PvPStatusSettled {
			return nil, nil, fmt.Errorf("%w: PvP settlement %s (%s) is %s, not SETTLED",
				ErrInvalidRecallRequest, matchedPvP.SettlementID, matchedPvP.UETR, matchedPvP.Status)
		}
		var parsedOut *ISO20022Pacs009Message
		if len(matchedPvP.OutboundPacs009XML) > 0 {
			parsedOut, _ = ParseISO20022Pacs009(matchedPvP.OutboundPacs009XML)
		}
		settleID = matchedPvP.SettlementID
		uetr = matchedPvP.UETR
		ccy = matchedPvP.SellCurrency
		amtMinor = matchedPvP.SellAmountMinor
		if orgMsgID == "" {
			orgMsgID = "PACS009-OUT-" + settleID
		}
		if orgMsgNm == "" {
			orgMsgNm = "pacs.009.001.08"
		}
		if orgInstrID == "" {
			orgInstrID = "INSTR-OUT-" + settleID
		}
		if orgE2E == "" {
			orgE2E = "E2E-SELL-" + settleID
		}
		if orgTxID == "" {
			orgTxID = "TX-SELL-" + settleID
		}
		if parsedOut != nil {
			if sttlmDt == "" {
				sttlmDt = parsedOut.SettlementDate
			}
			if assigneeBIC == "" {
				assigneeBIC = parsedOut.InstructedAgentBIC
			}
			orgCreDt = parsedOut.CreationDateTime
		}
		offsetAcctID = FXPositionAccountID(ccy)

	default:
		// External prior wire recall: require explicit UETR, MsgID, EndToEndID, Currency, AmountMinor, SettlementDate, AssigneeBIC.
		if uetr == "" || orgMsgID == "" || orgE2E == "" || ccy == "" || amtMinor <= 0 || sttlmDt == "" || assigneeBIC == "" {
			return nil, nil, fmt.Errorf("%w: target settlement_id=%q uetr=%q not found on desk and explicit wire fields incomplete",
				ErrRecallTargetNotFound, settleID, uetr)
		}
		if orgMsgNm == "" {
			orgMsgNm = "pacs.009.001.08"
		}
		offsetAcctID = FXCounterpartyClearingAccountID(ccy)
	}

	if activeID, hasOpen := d.activeRecallByUETR[uetr]; hasOpen {
		return nil, nil, fmt.Errorf("%w: uetr=%s already has open recall_id=%q", ErrDuplicateActiveRecall, uetr, activeID)
	}
	if prevRetID, alreadyRet := d.returnedWireUETRs[uetr]; alreadyRet {
		return nil, nil, fmt.Errorf("%w: uetr=%s was already returned under recall_id=%q", ErrRecallStateConflict, uetr, prevRetID)
	}
	if retAmt := d.returnedPrincipalByUETR[uetr]; retAmt > 0 {
		return nil, nil, fmt.Errorf("%w: uetr=%s already has %d returned principal via pacs.004", ErrRecallStateConflict, uetr, retAmt)
	}

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, nil, fmt.Errorf("%w: currency %s is not configured on desk %s", ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}

	requestedAt := req.RequestedAt
	if requestedAt.IsZero() {
		requestedAt = time.Now().UTC()
	}
	if sttlmDt == "" {
		sttlmDt = requestedAt.UTC().Format("2006-01-02")
	}

	caseID := strings.TrimSpace(req.CaseID)
	if caseID == "" {
		caseID = "CASE-" + recallID
	}
	cxlID := strings.TrimSpace(req.CancellationID)
	if cxlID == "" {
		cxlID = "CXL-" + recallID
	}
	assgnID := "CAMT056-" + recallID

	camt056Msg := FIToFIPaymentCancellationRequestV08{
		AssignmentID:     assgnID,
		AssignerBIC:      d.cfg.InstitutionBIC,
		AssignerName:     d.cfg.InstitutionName,
		AssigneeBIC:      assigneeBIC,
		AssigneeName:     assigneeNm,
		CreationDateTime: requestedAt,
		CaseID:           caseID,
		CaseCreatorBIC:   d.cfg.InstitutionBIC,
		Transactions: []Camt056CancellationTx{{
			CancellationID:                cxlID,
			CaseID:                        caseID,
			OriginalMsgID:                 orgMsgID,
			OriginalMsgNameID:             orgMsgNm,
			OriginalCreationDateTime:      orgCreDt,
			OriginalInstructionID:         orgInstrID,
			OriginalEndToEndID:            orgE2E,
			OriginalTxID:                  orgTxID,
			OriginalUETR:                  uetr,
			Currency:                      ccy,
			OriginalSettlementAmountMinor: amtMinor,
			OriginalSettlementDate:        sttlmDt,
			CancellationReasonCode:        rsnCd,
			OriginatorName:                d.cfg.InstitutionName,
			AdditionalInfo:                strings.TrimSpace(req.AdditionalInfo),
		}},
	}
	camt056XML, err := EncodeISO20022Camt056(camt056Msg)
	if err != nil {
		return nil, nil, err
	}

	// Reclassify recalled claim into dedicated suspense account without touching Nostro Reserve!
	suspenseID := FXRecallClaimPendingAccountID(ccy)
	initTxID := "camt056-init-" + recallID
	committed, err := sub.CommitTransaction(Transaction{
		TxID:           initTxID,
		IdempotencyKey: initTxID,
		ExternalRef:    recallID,
		Description:    fmt.Sprintf("Initiate camt.056 %s payment recall %s (%s)", ccy, recallID, rsnCd),
		Timestamp:      requestedAt,
		Metadata: map[string]string{
			"recall_id":       recallID,
			"case_id":         caseID,
			"cancellation_id": cxlID,
			"uetr":            uetr,
			"reason_code":     rsnCd,
		},
		Postings: []Posting{
			{
				AccountID:   suspenseID,
				Type:        EntryDebit,
				AmountCents: amtMinor,
				AmountMinor: amtMinor,
				Currency:    ccy,
				Memo:        "pending camt.056 payment recall claim " + recallID,
			},
			{
				AccountID:   offsetAcctID,
				Type:        EntryCredit,
				AmountCents: amtMinor,
				AmountMinor: amtMinor,
				Currency:    ccy,
				Memo:        "reclassify recalled settlement pending investigation " + uetr,
			},
		},
	})
	if err != nil {
		return nil, nil, err
	}

	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor

	rec := &PaymentRecallRecord{
		RecallID:               recallID,
		CaseID:                 caseID,
		CancellationID:         cxlID,
		AssignmentID:           assgnID,
		OriginalSettlementID:   settleID,
		OriginalUETR:           uetr,
		OriginalMsgID:          orgMsgID,
		OriginalMsgNameID:      strings.ToLower(strings.TrimSpace(orgMsgNm)),
		OriginalInstructionID:  orgInstrID,
		OriginalEndToEndID:     orgE2E,
		OriginalTxID:           orgTxID,
		Currency:               ccy,
		OriginalAmountMinor:    amtMinor,
		OriginalSettlementDate: sttlmDt,
		AssignerBIC:            d.cfg.InstitutionBIC,
		AssigneeBIC:            assigneeBIC,
		CancellationReasonCode: rsnCd,
		AdditionalInfo:         strings.TrimSpace(req.AdditionalInfo),
		Status:                 RecallStatusOpen,
		InitiationLedgerTxID:   committed.TxID,
		PendingSuspenseAccount: suspenseID,
		TrialBalanceOK:         tbOK,
		IdempotentReplay:       false,
		RequestedAt:            requestedAt,
	}

	d.recallsByID[recallID] = &paymentRecallEntry{
		initFingerprint: initFP,
		offsetAccountID: offsetAcctID,
		record:          rec,
		camt056XML:      camt056XML,
	}
	d.activeRecallByUETR[uetr] = recallID
	d.recallOrder = append(d.recallOrder, recallID)

	return clonePaymentRecallRecord(rec, false), append([]byte(nil), camt056XML...), nil
}

// ResolvePaymentRecallCamt029 processes an ISO 20022 camt.029.001.09 Resolution of Investigation:
//   - On `CNCL` (full return) or `PDCR` (partial return with optional correspondent fee deduction):
//     posts a balanced double-entry journal restoring returned cash to `FXNostroReserveAccountID(ccy)`,
//     booking any fee deduction to `FXRecallReturnFeeAccountID(ccy)` (`fx:<ccy>:expense:recall_return_fee`),
//     clearing `fx:<ccy>:asset:recall_claim_pending` to zero, and marking the recall `RESOLVED_RETURNED`.
//   - On `RJCR` (rejected cancellation, e.g. `"CUST"` or `"LEGL"`):
//     unwinds `fx:<ccy>:asset:recall_claim_pending` cleanly with zero Nostro distortion and marks `RESOLVED_REJECTED`.
//   - On `PDNG`: records interim investigation confirmation while keeping recall `OPEN` and suspense intact.
//   - Idempotent on identical retry; conflicting state transitions return `ErrRecallStateConflict`.
func (d *FXTreasuryDesk) ResolvePaymentRecallCamt029(req PaymentRecallResolutionRequest) (*PaymentRecallRecord, []byte, error) {
	var parsedXML *ResolutionOfInvestigationV09
	if len(req.Camt029XML) > 0 {
		var err error
		parsedXML, err = ParseISO20022Camt029(req.Camt029XML)
		if err != nil {
			return nil, nil, err
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	// Locate target PaymentRecallEntry by RecallID, or via parsedXML RslvdCase.Id / OrgnlUETR.
	recallID := strings.TrimSpace(req.RecallID)
	var entry *paymentRecallEntry
	if recallID != "" {
		entry = d.recallsByID[recallID]
	} else if parsedXML != nil {
		for _, id := range d.recallOrder {
			cand := d.recallsByID[id]
			if cand != nil && cand.record.CaseID == parsedXML.ResolvedCaseID {
				entry = cand
				recallID = id
				break
			}
		}
		if entry == nil && len(parsedXML.CancellationDetails) > 0 {
			u := parsedXML.CancellationDetails[0].OriginalUETR
			if openID, ok := d.activeRecallByUETR[u]; ok {
				entry = d.recallsByID[openID]
				recallID = openID
			}
		}
	}
	if entry == nil {
		return nil, nil, fmt.Errorf("%w: %q", ErrRecallNotFound, recallID)
	}

	rec := entry.record
	ccy := rec.Currency

	var conf, rsnCd, addtlInf, assgnID string
	var retMinor, feeMinor int64
	resolvedAt := req.ResolvedAt

	if parsedXML != nil {
		if len(parsedXML.CancellationDetails) != 1 {
			return nil, nil, fmt.Errorf("%w: ResolvePaymentRecallCamt029 expects 1 TxInfAndSts item in camt.029, got %d",
				ErrInvalidRecallRequest, len(parsedXML.CancellationDetails))
		}
		det := parsedXML.CancellationDetails[0]
		if det.OriginalUETR != rec.OriginalUETR {
			return nil, nil, fmt.Errorf("%w: camt.029 OrgnlUETR %s != recall OrgnlUETR %s",
				ErrRecallConflict, det.OriginalUETR, rec.OriginalUETR)
		}
		if det.Currency != "" && det.Currency != ccy {
			return nil, nil, fmt.Errorf("%w: camt.029 currency %s != recall currency %s",
				ErrCurrencyMismatch, det.Currency, ccy)
		}
		conf = parsedXML.ConfirmationStatus
		rsnCd = det.StatusReasonCode
		addtlInf = det.AdditionalInfo
		retMinor = det.ReturnedSettlementAmountMinor
		feeMinor = det.ReturnFeeMinor
		assgnID = parsedXML.AssignmentID
		if resolvedAt.IsZero() {
			resolvedAt = parsedXML.CreationDateTime
		}
	} else {
		conf = strings.ToUpper(strings.TrimSpace(req.ConfirmationStatus))
		if !isValidCamt029ConfirmationStatus(conf) {
			return nil, nil, fmt.Errorf("%w: invalid ConfirmationStatus %q (expected CNCL, PDCR, RJCR, or PDNG)",
				ErrInvalidRecallRequest, req.ConfirmationStatus)
		}
		rsnCd = strings.ToUpper(strings.TrimSpace(req.StatusReasonCode))
		addtlInf = strings.TrimSpace(req.AdditionalInfo)
		retMinor = req.ReturnedAmountMinor
		feeMinor = req.ReturnFeeMinor
		assgnID = strings.TrimSpace(req.ResolutionID)
		if assgnID == "" {
			assgnID = "CAMT029-" + recallID + "-" + conf
		}
	}

	if retMinor < 0 || feeMinor < 0 {
		return nil, nil, fmt.Errorf("%w: returned_amount_minor (%d) and return_fee_minor (%d) must be >= 0",
			ErrInvalidRecallRequest, retMinor, feeMinor)
	}

	// Normalize CNCL / PDCR / RJCR / PDNG principal + fee semantics against rec.OriginalAmountMinor.
	switch conf {
	case Camt029StatusCancelled:
		if retMinor == 0 {
			if feeMinor >= rec.OriginalAmountMinor {
				return nil, nil, fmt.Errorf("%w: return_fee_minor (%d) >= original_amount_minor (%d)",
					ErrInvalidRecallRequest, feeMinor, rec.OriginalAmountMinor)
			}
			retMinor = rec.OriginalAmountMinor - feeMinor
		}
		sum, ok := safeAddInt64(retMinor, feeMinor)
		if !ok {
			return nil, nil, ErrArithmeticOverflow
		}
		if sum != rec.OriginalAmountMinor {
			return nil, nil, fmt.Errorf("%w: CNCL requires returned(%d) + fee(%d) == original(%d); use PDCR for partial return",
				ErrInvalidRecallRequest, retMinor, feeMinor, rec.OriginalAmountMinor)
		}
		if rsnCd == "" {
			rsnCd = Camt029ReasonAlreadyReturned
		}
	case Camt029StatusPartialReturn:
		if retMinor <= 0 {
			return nil, nil, fmt.Errorf("%w: PDCR requires positive returned_amount_minor (got %d)",
				ErrInvalidRecallRequest, retMinor)
		}
		sum, ok := safeAddInt64(retMinor, feeMinor)
		if !ok {
			return nil, nil, ErrArithmeticOverflow
		}
		if sum > rec.OriginalAmountMinor || retMinor >= rec.OriginalAmountMinor {
			return nil, nil, fmt.Errorf("%w: PDCR requires returned(%d) < original(%d) and returned+fee(%d) <= original(%d)",
				ErrInvalidRecallRequest, retMinor, rec.OriginalAmountMinor, sum, rec.OriginalAmountMinor)
		}
	case Camt029StatusRejected:
		if retMinor != 0 || feeMinor != 0 {
			return nil, nil, fmt.Errorf("%w: RJCR cannot specify returned_amount_minor (%d) or return_fee_minor (%d)",
				ErrInvalidRecallRequest, retMinor, feeMinor)
		}
		if rsnCd == "" {
			rsnCd = Camt029ReasonCustomerRefusal
		}
	case Camt029StatusPending:
		if retMinor != 0 || feeMinor != 0 {
			return nil, nil, fmt.Errorf("%w: PDNG cannot specify returned_amount_minor (%d) or return_fee_minor (%d)",
				ErrInvalidRecallRequest, retMinor, feeMinor)
		}
	}

	resFP := strings.Join([]string{
		recallID,
		conf,
		rsnCd,
		strconv.FormatInt(retMinor, 10),
		strconv.FormatInt(feeMinor, 10),
	}, "|")

	// Check terminal resolution idempotency and illegal state transitions!
	if rec.Status != RecallStatusOpen {
		if entry.resolveFingerprint == resFP {
			return clonePaymentRecallRecord(rec, true), append([]byte(nil), entry.camt029XML...), nil
		}
		return nil, nil, fmt.Errorf("%w: recall %q is already %s (%s); cannot transition to %s",
			ErrRecallStateConflict, recallID, rec.Status, rec.LastConfirmationStatus, conf)
	}

	if resolvedAt.IsZero() {
		resolvedAt = time.Now().UTC()
	}
	retDt := resolvedAt.UTC().Format("2006-01-02")

	var camt029Bytes []byte
	if len(req.Camt029XML) > 0 {
		camt029Bytes = append([]byte(nil), req.Camt029XML...)
	} else {
		var err error
		camt029Bytes, err = EncodeISO20022Camt029(ResolutionOfInvestigationV09{
			AssignmentID:       assgnID,
			AssignerBIC:        rec.AssigneeBIC, // correspondent responder -> desk
			AssigneeBIC:        rec.AssignerBIC,
			CreationDateTime:   resolvedAt,
			ResolvedCaseID:     rec.CaseID,
			CaseCreatorBIC:     rec.AssignerBIC,
			ConfirmationStatus: conf,
			CancellationDetails: []Camt029TxStatus{{
				CancellationStatusID:          "CXLSTS-" + recallID,
				ResolvedCaseID:                rec.CaseID,
				OriginalMsgID:                 rec.OriginalMsgID,
				OriginalMsgNameID:             rec.OriginalMsgNameID,
				OriginalInstructionID:         rec.OriginalInstructionID,
				OriginalEndToEndID:            rec.OriginalEndToEndID,
				OriginalTxID:                  rec.OriginalTxID,
				OriginalUETR:                  rec.OriginalUETR,
				TxCancellationStatus:          conf,
				StatusReasonCode:              rsnCd,
				AdditionalInfo:                addtlInf,
				Currency:                      ccy,
				OriginalSettlementAmountMinor: rec.OriginalAmountMinor,
				OriginalSettlementDate:        rec.OriginalSettlementDate,
				ReturnedSettlementAmountMinor: retMinor,
				ReturnedSettlementDate:        func() string { if retMinor > 0 { return retDt }; return "" }(),
				ReturnFeeMinor:                feeMinor,
				ChargeAgentBIC:                func() string { if feeMinor > 0 { return rec.AssigneeBIC }; return "" }(),
			}},
		})
		if err != nil {
			return nil, nil, err
		}
	}

	sub := d.subLedgers[ccy]
	if conf == Camt029StatusPending {
		if entry.resolveFingerprint == resFP {
			return clonePaymentRecallRecord(rec, true), append([]byte(nil), entry.camt029XML...), nil
		}
		rec.LastConfirmationStatus = Camt029StatusPending
		rec.ResolutionReasonCode = rsnCd
		rec.ResolutionAdditionalInfo = addtlInf
		entry.resolveFingerprint = resFP
		entry.camt029XML = camt029Bytes
		return clonePaymentRecallRecord(rec, false), append([]byte(nil), camt029Bytes...), nil
	}

	suspenseID := FXRecallClaimPendingAccountID(ccy)
	nostroID := FXNostroReserveAccountID(ccy)
	feeAcctID := FXRecallReturnFeeAccountID(ccy)
	offsetAcctID := entry.offsetAccountID

	var postings []Posting
	var desc string
	var nextStatus string
	unreturnedMinor := rec.OriginalAmountMinor - retMinor - feeMinor

	if conf == Camt029StatusCancelled || conf == Camt029StatusPartialReturn {
		nextStatus = RecallStatusResolvedReturned
		desc = fmt.Sprintf("Resolve camt.029 %s payment recall %s (%s)", ccy, recallID, conf)
		postings = append(postings, Posting{
			AccountID:   nostroID,
			Type:        EntryDebit,
			AmountCents: retMinor,
			AmountMinor: retMinor,
			Currency:    ccy,
			Memo:        "camt.029 returned wire funds " + recallID,
		})
		if feeMinor > 0 {
			postings = append(postings, Posting{
				AccountID:   feeAcctID,
				Type:        EntryDebit,
				AmountCents: feeMinor,
				AmountMinor: feeMinor,
				Currency:    ccy,
				Memo:        "camt.029 correspondent recall return fee " + recallID,
			})
		}
		if unreturnedMinor > 0 {
			postings = append(postings, Posting{
				AccountID:   offsetAcctID,
				Type:        EntryDebit,
				AmountCents: unreturnedMinor,
				AmountMinor: unreturnedMinor,
				Currency:    ccy,
				Memo:        "unwind unrecovered partial recall remainder " + recallID,
			})
		}
		postings = append(postings, Posting{
			AccountID:   suspenseID,
			Type:        EntryCredit,
			AmountCents: rec.OriginalAmountMinor,
			AmountMinor: rec.OriginalAmountMinor,
			Currency:    ccy,
			Memo:        "clear pending camt.056 recall suspense " + recallID,
		})
	} else {
		// Camt029StatusRejected (RJCR): unwind pending recall suspense with zero Nostro distortion!
		nextStatus = RecallStatusResolvedRejected
		desc = fmt.Sprintf("Reject camt.029 %s payment recall %s (%s)", ccy, recallID, rsnCd)
		postings = []Posting{
			{
				AccountID:   offsetAcctID,
				Type:        EntryDebit,
				AmountCents: rec.OriginalAmountMinor,
				AmountMinor: rec.OriginalAmountMinor,
				Currency:    ccy,
				Memo:        "unwind rejected recall reclassification " + recallID,
			},
			{
				AccountID:   suspenseID,
				Type:        EntryCredit,
				AmountCents: rec.OriginalAmountMinor,
				AmountMinor: rec.OriginalAmountMinor,
				Currency:    ccy,
				Memo:        "clear rejected camt.056 recall suspense " + recallID,
			},
		}
	}

	resTxID := "camt029-resolve-" + recallID
	committed, err := sub.CommitTransaction(Transaction{
		TxID:           resTxID,
		IdempotencyKey: resTxID,
		ExternalRef:    recallID,
		Description:    desc,
		Timestamp:      resolvedAt,
		Metadata: map[string]string{
			"recall_id":           recallID,
			"case_id":             rec.CaseID,
			"uetr":                rec.OriginalUETR,
			"confirmation_status": conf,
			"reason_code":         rsnCd,
		},
		Postings: postings,
	})
	if err != nil {
		return nil, nil, err
	}

	delete(d.activeRecallByUETR, rec.OriginalUETR)
	if nextStatus == RecallStatusResolvedReturned {
		d.returnedWireUETRs[rec.OriginalUETR] = recallID
		d.returnedPrincipalByUETR[rec.OriginalUETR] += retMinor + feeMinor
	}

	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor

	rec.Status = nextStatus
	rec.LastConfirmationStatus = conf
	rec.ResolutionReasonCode = rsnCd
	rec.ResolutionAdditionalInfo = addtlInf
	rec.ReturnedAmountMinor = retMinor
	rec.ReturnFeeMinor = feeMinor
	rec.UnreturnedAmountMinor = unreturnedMinor
	rec.ResolutionLedgerTxID = committed.TxID
	rec.TrialBalanceOK = tbOK
	rec.IdempotentReplay = false
	rec.ResolvedAt = resolvedAt

	entry.resolveFingerprint = resFP
	entry.camt029XML = camt029Bytes

	return clonePaymentRecallRecord(rec, false), append([]byte(nil), camt029Bytes...), nil
}

// GetPaymentRecall retrieves a snapshot copy of a PaymentRecallRecord by recallID.
func (d *FXTreasuryDesk) GetPaymentRecall(recallID string) (PaymentRecallRecord, bool) {
	id := strings.TrimSpace(recallID)
	d.mu.RLock()
	defer d.mu.RUnlock()
	e, ok := d.recallsByID[id]
	if !ok {
		return PaymentRecallRecord{}, false
	}
	return *clonePaymentRecallRecord(e.record, false), true
}

// ListPaymentRecalls returns deterministic chronological copies of all PaymentRecallRecords on FXTreasuryDesk.
func (d *FXTreasuryDesk) ListPaymentRecalls() []PaymentRecallRecord {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]PaymentRecallRecord, 0, len(d.recallOrder))
	for _, id := range d.recallOrder {
		if e := d.recallsByID[id]; e != nil {
			out = append(out, *clonePaymentRecallRecord(e.record, false))
		}
	}
	return out
}
