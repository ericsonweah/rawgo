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
	"sync"
	"time"
)

const (
	// ISO20022Sese023Namespace is the canonical ISO 20022 SecuritiesSettlementTransactionInstructionV11 XML namespace.
	ISO20022Sese023Namespace = "urn:iso:std:iso:20022:tech:xsd:sese.023.001.11"
	// ISO20022Sese025Namespace is the canonical ISO 20022 SecuritiesSettlementTransactionConfirmationV11 XML namespace.
	ISO20022Sese025Namespace = "urn:iso:std:iso:20022:tech:xsd:sese.025.001.11"
	// ISO20022Pacs010Namespace is the canonical ISO 20022 FinancialInstitutionDirectDebitV05 XML namespace.
	ISO20022Pacs010Namespace = "urn:iso:std:iso:20022:tech:xsd:pacs.010.001.05"

	// BaselLEV30MinLeverageBps is the Basel III LEV20.5 Pillar-1 minimum Tier-1 leverage ratio (3.00% == 300 bps).
	BaselLEV30MinLeverageBps int64 = 300
	// BaselLEXGeneralLimitBps is the Basel III LEX30.3 Large Exposure limit (25.00% of Tier 1 == 2,500 bps).
	BaselLEXGeneralLimitBps int64 = 2_500
	// BaselLEXGSIBToGSIBLimitBps is the Basel III LEX30.4 G-SIB-to-G-SIB Large Exposure limit (15.00% of Tier 1 == 1,500 bps).
	BaselLEXGSIBToGSIBLimitBps int64 = 1_500
	// BaselLEXReportingThresholdBps is the Basel III LEX10.9 Large Exposure supervisory reporting threshold (10.00% of Tier 1 == 1,000 bps).
	BaselLEXReportingThresholdBps int64 = 1_000
	// BaselLEXInterdependenceThresholdBps is the Basel III LEX20.7 5.00% of Tier 1 economic interdependence threshold (500 bps).
	BaselLEXInterdependenceThresholdBps int64 = 500
)

var (
	ErrInvalidIRBInput     = errors.New("ledger: invalid Basel III CRE30-CRE36 IRB credit risk input")
	ErrInvalidLEV30OrLEX   = errors.New("ledger: invalid Basel III LEV30 leverage ratio or LEX10-LEX40 large exposure input")
	ErrInvalidISIN         = errors.New("ledger: invalid ISO 6166 12-character ISIN or Luhn mod-10 check digit")
	ErrInvalidSese023      = errors.New("ledger: invalid ISO 20022 sese.023.001.11 securities settlement instruction")
	ErrInvalidSese025      = errors.New("ledger: invalid ISO 20022 sese.025.001.11 securities settlement confirmation")
	ErrInvalidPacs010      = errors.New("ledger: invalid ISO 20022 pacs.010.001.05 financial institution direct debit")
	ErrDvPSettlementFailed = errors.New("ledger: atomic securities DvP settlement failed")
)

// ============================================================================
// 1. Basel III CRE30–CRE36 Internal Ratings-Based (F-IRB & A-IRB) Credit Risk
//    RWA & Vasicek Asymptotic Single Risk Factor (ASRF) Engine
// ============================================================================

// IRBExposureClass enumerates Basel III CRE30 asset classes for IRB credit risk.
type IRBExposureClass string

const (
	IRBClassCorporate                 IRBExposureClass = "CORPORATE"
	IRBClassCorporateSME              IRBExposureClass = "CORPORATE_SME"
	IRBClassSovereign                 IRBExposureClass = "SOVEREIGN"
	IRBClassBank                      IRBExposureClass = "BANK"
	IRBClassResidentialMortgage       IRBExposureClass = "RESIDENTIAL_MORTGAGE"
	IRBClassQualifyingRevolvingRetail IRBExposureClass = "QUALIFYING_REVOLVING_RETAIL"
	IRBClassOtherRetail               IRBExposureClass = "OTHER_RETAIL"
)

// IRBApproach specifies Foundation IRB ("F-IRB") or Advanced IRB ("A-IRB").
type IRBApproach string

const (
	IRBApproachFIRB IRBApproach = "F-IRB"
	IRBApproachAIRB IRBApproach = "A-IRB"
)

// IRBCollateralType classifies eligible CRE32 collateral for F-IRB supervisory LGD and A-IRB LGD floors.
type IRBCollateralType string

const (
	IRBCollateralNone          IRBCollateralType = "NONE"
	IRBCollateralFinancial     IRBCollateralType = "FINANCIAL"
	IRBCollateralReceivables   IRBCollateralType = "RECEIVABLES"
	IRBCollateralRealEstate    IRBCollateralType = "REAL_ESTATE"
	IRBCollateralOtherPhysical IRBCollateralType = "OTHER_PHYSICAL"
)

func normalizeIRBExposureClass(raw IRBExposureClass) (IRBExposureClass, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	s = strings.ReplaceAll(s, "-", "_")
	s = strings.ReplaceAll(s, " ", "_")
	switch s {
	case "CORPORATE", "CORP":
		return IRBClassCorporate, nil
	case "CORPORATE_SME", "SME", "CORP_SME":
		return IRBClassCorporateSME, nil
	case "SOVEREIGN", "SOV", "CENTRAL_BANK":
		return IRBClassSovereign, nil
	case "BANK", "FI", "FINANCIAL_INSTITUTION":
		return IRBClassBank, nil
	case "RESIDENTIAL_MORTGAGE", "MORTGAGE", "RETAIL_MORTGAGE", "RRE":
		return IRBClassResidentialMortgage, nil
	case "QUALIFYING_REVOLVING_RETAIL", "QRRE", "REVOLVING_RETAIL":
		return IRBClassQualifyingRevolvingRetail, nil
	case "OTHER_RETAIL", "RETAIL_OTHER":
		return IRBClassOtherRetail, nil
	default:
		return "", fmt.Errorf("%w: unsupported exposure_class %q", ErrInvalidIRBInput, raw)
	}
}

func isRetailIRBClass(ec IRBExposureClass) bool {
	return ec == IRBClassResidentialMortgage || ec == IRBClassQualifyingRevolvingRetail || ec == IRBClassOtherRetail
}

func normalizeIRBApproach(raw IRBApproach, ec IRBExposureClass) (IRBApproach, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	if s == "" {
		if isRetailIRBClass(ec) {
			return IRBApproachAIRB, nil
		}
		return IRBApproachFIRB, nil
	}
	switch s {
	case "F-IRB", "FIRB", "FOUNDATION":
		if isRetailIRBClass(ec) {
			return "", fmt.Errorf("%w: CRE30.32 retail class %s does not permit F-IRB", ErrInvalidIRBInput, ec)
		}
		return IRBApproachFIRB, nil
	case "A-IRB", "AIRB", "ADVANCED":
		return IRBApproachAIRB, nil
	default:
		return "", fmt.Errorf("%w: unsupported IRB approach %q", ErrInvalidIRBInput, raw)
	}
}

func normalizeIRBCollateralType(raw IRBCollateralType) (IRBCollateralType, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	s = strings.ReplaceAll(s, "-", "_")
	switch s {
	case "", "NONE", "UNSECURED":
		return IRBCollateralNone, nil
	case "FINANCIAL", "CASH", "ELIGIBLE_FINANCIAL":
		return IRBCollateralFinancial, nil
	case "RECEIVABLES":
		return IRBCollateralReceivables, nil
	case "REAL_ESTATE", "CRE", "RRE":
		return IRBCollateralRealEstate, nil
	case "OTHER_PHYSICAL", "PHYSICAL":
		return IRBCollateralOtherPhysical, nil
	default:
		return "", fmt.Errorf("%w: unsupported collateral_type %q", ErrInvalidIRBInput, raw)
	}
}

// StandardNormalCDF evaluates the exact cumulative standard normal distribution Phi(z)
// via complementary error function 0.5 * erfc(-z / sqrt(2)) with full IEEE-754 tail accuracy.
func StandardNormalCDF(z float64) float64 {
	return 0.5 * math.Erfc(-z/math.Sqrt2)
}

// InverseStandardNormalCDF evaluates Phi^{-1}(p) for p in (0, 1) using Peter J. Acklam's
// rational approximation followed by two third-order Halley refinements against math.Erfc
// to achieve full 53-bit machine precision (|Phi(Phi^{-1}(p)) - p| < 1e-15).
func InverseStandardNormalCDF(p float64) (float64, error) {
	if math.IsNaN(p) || p <= 0.0 || p >= 1.0 {
		return 0, fmt.Errorf("%w: probability p=%.12g out of (0, 1)", ErrInvalidIRBInput, p)
	}

	// Acklam rational approximation coefficients.
	const (
		a1 = -3.969683028665376e+01
		a2 = 2.209460984245205e+02
		a3 = -2.759285104469687e+02
		a4 = 1.383577518672690e+02
		a5 = -3.066479806614716e+01
		a6 = 2.506628277459239e+00

		b1 = -5.447609879822406e+01
		b2 = 1.615858368580409e+02
		b3 = -1.556989798598866e+02
		b4 = 6.680131188771972e+01
		b5 = -1.328068155288572e+01

		c1 = -7.784894002430293e-03
		c2 = -3.223964580411365e-01
		c3 = -2.400758277161838e+00
		c4 = -2.549732539343734e+00
		c5 = 4.374664141464968e+00
		c6 = 2.938163982698783e+00

		d1 = 7.784695709041462e-03
		d2 = 3.224671290700398e-01
		d3 = 2.445134137142996e+00
		d4 = 3.754408661907416e+00

		pLow  = 0.02425
		pHigh = 1.0 - pLow
	)

	var z float64
	if p < pLow {
		q := math.Sqrt(-2.0 * math.Log(p))
		z = (((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1.0)
	} else if p <= pHigh {
		q := p - 0.5
		r := q * q
		z = (((((a1*r+a2)*r+a3)*r+a4)*r+a5)*r + a6) * q / (((((b1*r+b2)*r+b3)*r+b4)*r+b5)*r + 1.0)
	} else {
		q := math.Sqrt(-2.0 * math.Log(1.0-p))
		z = -(((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1.0)
	}

	// Two third-order Halley refinement steps using exact erfc CDF.
	invSqrt2Pi := 1.0 / math.Sqrt(2.0*math.Pi)
	for step := 0; step < 2; step++ {
		errCDF := StandardNormalCDF(z) - p
		pdf := invSqrt2Pi * math.Exp(-0.5*z*z)
		if pdf > 0 {
			u := errCDF / pdf
			z -= u / (1.0 + 0.5*z*u)
		}
	}
	return z, nil
}

// IRBExposureInput defines a single credit exposure under Basel III CRE30–CRE36 F-IRB or A-IRB.
type IRBExposureInput struct {
	ExposureID                 string            `json:"exposure_id"`
	ObligorID                  string            `json:"obligor_id,omitempty"`
	ExposureClass              IRBExposureClass  `json:"exposure_class"`
	Approach                   IRBApproach       `json:"approach,omitempty"` // "F-IRB" or "A-IRB"
	EADMinor                   int64             `json:"ead_minor"`          // Exposure at Default in minor units (> 0)
	PD                         float64           `json:"pd,omitempty"`       // probability in (0, 1]; or set PDBps
	PDBps                      float64           `json:"pd_bps,omitempty"`   // optional PD in basis points (100 bps == 1% == 0.01)
	LGD                        float64           `json:"lgd,omitempty"`      // downturn LGD in [0, 1] for A-IRB (or override)
	LGDBps                     int64             `json:"lgd_bps,omitempty"`  // optional LGD in basis points (4500 bps == 45%)
	MaturityYears              float64           `json:"maturity_years,omitempty"`
	AnnualSalesMillions        float64           `json:"annual_sales_millions,omitempty"` // SME turnover S in [5, 50]M for CRE31.6 firm-size adjustment
	IsSubordinated             bool              `json:"is_subordinated,omitempty"`
	IsRepoStyle                bool              `json:"is_repo_style,omitempty"`
	IsLargeRegulatedFI         bool              `json:"is_large_regulated_fi,omitempty"`  // CRE31.5 1.25x AVC multiplier
	IsUnregulatedFI            bool              `json:"is_unregulated_fi,omitempty"`      // CRE31.5 1.25x AVC multiplier
	IsQRRERevolver             bool              `json:"is_qrre_revolver,omitempty"`       // CRE31.9 10 bps revolver floor when true (5 bps default)
	CollateralType             IRBCollateralType `json:"collateral_type,omitempty"`        // eligible CRE32 collateral class
	CollateralPostHaircutMinor int64             `json:"collateral_post_haircut_minor,omitempty"`
	IsDefaulted                bool              `json:"is_defaulted,omitempty"`
	BestEstimateEL             float64           `json:"best_estimate_el,omitempty"`       // CRE31.3 EL_BE for defaulted A-IRB exposures
	SpecificProvisionMinor     int64             `json:"specific_provision_minor,omitempty"`
}

// IRBPortfolioInput configures a Basel III CRE30–CRE36 IRB credit risk capital & expected-loss evaluation.
type IRBPortfolioInput struct {
	PortfolioID                       string             `json:"portfolio_id,omitempty"`
	ReportingCurrency                 string             `json:"reporting_currency"`
	Exposures                         []IRBExposureInput `json:"exposures"`
	EligibleProvisionsMinor           int64              `json:"eligible_provisions_minor,omitempty"`            // total eligible provisions (general + specific); if 0, sums SpecificProvisionMinor + AdditionalEligibleProvisionsMinor
	AdditionalEligibleProvisionsMinor int64              `json:"additional_eligible_provisions_minor,omitempty"` // general provisions added to per-exposure SpecificProvisionMinor
	UseLegacyFIRB45PctCorporate       bool               `json:"use_legacy_firb_45pct_corporate,omitempty"`      // if true, uses 45% senior corporate F-IRB LGD instead of Final Basel III CRE32.6 40%
	RoundingMode                      RoundingMode       `json:"rounding_mode,omitempty"`
}

// IRBExposureResult details the regulatory floors, Vasicek correlation, maturity factor, capital K, RWA, and EL for one exposure.
type IRBExposureResult struct {
	ExposureID          string           `json:"exposure_id"`
	ObligorID           string           `json:"obligor_id,omitempty"`
	ExposureClass       IRBExposureClass `json:"exposure_class"`
	Approach            IRBApproach      `json:"approach"`
	EADMinor            int64            `json:"ead_minor"`
	RawPD               float64          `json:"raw_pd"`
	EffectivePD         float64          `json:"effective_pd"`
	PDFloorApplied      bool             `json:"pd_floor_applied"`
	EffectiveLGD        float64          `json:"effective_lgd"`
	LGDFloorApplied     bool             `json:"lgd_floor_applied"`
	EffectiveMaturityY  float64          `json:"effective_maturity_years"`
	AssetCorrelationR   float64          `json:"asset_correlation_r"`
	SMEAdjustment       float64          `json:"sme_adjustment"`
	MaturitySlopeB      float64          `json:"maturity_slope_b"`
	MaturityFactor      float64          `json:"maturity_factor"`
	CapitalFactorK      float64          `json:"capital_factor_k"`
	RiskWeightPct       float64          `json:"risk_weight_pct"` // 1250 * K (in percent, e.g. 62.5 == 62.5%)
	RWAMinor            int64            `json:"rwa_minor"`
	Pillar1CapitalMinor int64            `json:"pillar1_capital_minor"` // 8% of RWAMinor
	ExpectedLossMinor   int64            `json:"expected_loss_minor"`
	IsDefaulted         bool             `json:"is_defaulted"`
}

// IRBClassSummary aggregates EAD, RWA, Pillar-1 Capital, and Expected Loss by Basel III exposure class.
type IRBClassSummary struct {
	ExposureClass     IRBExposureClass `json:"exposure_class"`
	ExposureCount     int              `json:"exposure_count"`
	TotalEADMinor     int64            `json:"total_ead_minor"`
	TotalRWAMinor     int64            `json:"total_rwa_minor"`
	TotalCapitalMinor int64            `json:"total_capital_minor"`
	TotalELMinor      int64            `json:"total_el_minor"`
	AverageRWBps      int64            `json:"average_rw_bps"`
}

// IRBPortfolioReport reports portfolio-level Basel III CRE30–CRE36 IRB Credit RWA, Vasicek ASRF breakdown,
// and CRE35 Expected Loss vs. Eligible Provisions CET1 shortfall deduction / Tier-2 excess add-back (capped at 0.6% of credit RWA).
type IRBPortfolioReport struct {
	PortfolioID                 string                             `json:"portfolio_id"`
	ReportingCurrency           string                             `json:"reporting_currency"`
	TotalEADMinor               int64                              `json:"total_ead_minor"`
	TotalCreditRWAMinor         int64                              `json:"total_credit_rwa_minor"`
	TotalPillar1CapitalMinor    int64                              `json:"total_pillar1_capital_minor"`
	TotalExpectedLossMinor      int64                              `json:"total_expected_loss_minor"`
	TotalEligibleProvisionsMinor int64                             `json:"total_eligible_provisions_minor"`
	CET1ShortfallDeductionMinor int64                              `json:"cet1_shortfall_deduction_minor"`
	RawExcessProvisionsMinor    int64                              `json:"raw_excess_provisions_minor"`
	Tier2ExcessCapMinor         int64                              `json:"tier2_excess_cap_minor"` // 0.6% (60 bps) of TotalCreditRWAMinor
	Tier2ExcessAddBackMinor     int64                              `json:"tier2_excess_add_back_minor"`
	ExposureResults             []IRBExposureResult                `json:"exposure_results"`
	ByExposureClass             map[IRBExposureClass]IRBClassSummary `json:"by_exposure_class"`
	AuditHashHex                string                             `json:"audit_hash_hex"`
}

func irbPDFloor(ec IRBExposureClass, qrreRevolver bool) float64 {
	switch ec {
	case IRBClassSovereign:
		return 0.0 // CRE31.4 sovereign exemption from 5 bps PD floor
	case IRBClassResidentialMortgage:
		return 0.0010 // 10 bps residential mortgage PD floor
	case IRBClassQualifyingRevolvingRetail:
		if qrreRevolver {
			return 0.0010 // 10 bps QRRE revolver floor
		}
		return 0.0005 // 5 bps QRRE floor
	default:
		return 0.0005 // 5 bps corporate / SME / bank / other retail PD floor
	}
}

func supervisoryFIRBLGD(ec IRBExposureClass, isSubordinated bool, colType IRBCollateralType, colMinor, eadMinor int64, legacy45Corp bool) float64 {
	if isSubordinated {
		return 0.75 // CRE32.6 subordinated unsecured LGD = 75%
	}
	lgdUnsec := 0.45
	if (ec == IRBClassCorporate || ec == IRBClassCorporateSME) && !legacy45Corp {
		lgdUnsec = 0.40 // Final Basel III CRE32.6 senior non-financial corporate LGD = 40%
	}
	if colType == IRBCollateralNone || colMinor <= 0 || eadMinor <= 0 {
		return lgdUnsec
	}
	var lgdSec float64
	switch colType {
	case IRBCollateralFinancial:
		lgdSec = 0.00
	case IRBCollateralReceivables, IRBCollateralRealEstate:
		lgdSec = 0.20 // CRE32.10 supervisory secured LGD = 20%
	case IRBCollateralOtherPhysical:
		lgdSec = 0.25 // CRE32.10 other physical LGD = 25%
	default:
		return lgdUnsec
	}
	cov := math.Min(float64(eadMinor), float64(colMinor)) / float64(eadMinor)
	return lgdSec*cov + lgdUnsec*(1.0-cov)
}

func airbLGDFloor(ec IRBExposureClass, colType IRBCollateralType, colMinor, eadMinor int64) (float64, bool) {
	switch ec {
	case IRBClassSovereign:
		return 0.0, false
	case IRBClassResidentialMortgage:
		return 0.05, true // CRE32.57 residential mortgage A-IRB LGD floor = 5%
	case IRBClassQualifyingRevolvingRetail:
		return 0.50, true // CRE32.57 QRRE unsecured LGD floor = 50%
	case IRBClassOtherRetail:
		lgdUnsec := 0.30 // CRE32.57 other retail unsecured floor = 30%
		if colType == IRBCollateralNone || colMinor <= 0 || eadMinor <= 0 {
			return lgdUnsec, true
		}
		lgdSec := collateralAIRBFloor(colType)
		cov := math.Min(float64(eadMinor), float64(colMinor)) / float64(eadMinor)
		return lgdSec*cov + lgdUnsec*(1.0-cov), true
	default:
		// Corporate / SME / Bank (CRE32.15-16): 25% unsecured floor, blended when collateralized.
		lgdUnsec := 0.25
		if colType == IRBCollateralNone || colMinor <= 0 || eadMinor <= 0 {
			return lgdUnsec, true
		}
		lgdSec := collateralAIRBFloor(colType)
		cov := math.Min(float64(eadMinor), float64(colMinor)) / float64(eadMinor)
		return lgdSec*cov + lgdUnsec*(1.0-cov), true
	}
}

func collateralAIRBFloor(colType IRBCollateralType) float64 {
	switch colType {
	case IRBCollateralFinancial:
		return 0.00
	case IRBCollateralReceivables, IRBCollateralRealEstate:
		return 0.10
	case IRBCollateralOtherPhysical:
		return 0.15
	default:
		return 0.25
	}
}

func computeIRBAssetCorrelation(ec IRBExposureClass, pd float64, annualSalesM float64, avcMult125 bool) (r float64, smeAdj float64) {
	switch ec {
	case IRBClassResidentialMortgage:
		return 0.15, 0.0
	case IRBClassQualifyingRevolvingRetail:
		return 0.04, 0.0
	case IRBClassOtherRetail:
		denom := 1.0 - math.Exp(-35.0)
		w := (1.0 - math.Exp(-35.0*pd)) / denom
		return 0.03*w + 0.16*(1.0-w), 0.0
	default:
		// Wholesale: Corporate, Corporate SME, Sovereign, Bank (CRE31.5-6)
		denom := 1.0 - math.Exp(-50.0)
		w := (1.0 - math.Exp(-50.0*pd)) / denom
		r = 0.12*w + 0.24*(1.0-w)
		if ec == IRBClassCorporateSME || (ec == IRBClassCorporate && annualSalesM > 0 && annualSalesM < 50.0) {
			sClamped := annualSalesM
			if sClamped <= 0 {
				sClamped = 5.0
			}
			if sClamped < 5.0 {
				sClamped = 5.0
			}
			if sClamped < 50.0 {
				smeAdj = -0.04 * (1.0 - (sClamped-5.0)/45.0)
				r += smeAdj
			}
		}
		if avcMult125 && (ec == IRBClassBank || ec == IRBClassCorporate) {
			r *= 1.25 // CRE31.5 Asset Value Correlation multiplier for large/unregulated FIs
		}
		return r, smeAdj
	}
}

// ComputeBaselIRBCreditRWA computes Basel III CRE30–CRE36 Foundation & Advanced IRB Credit Risk RWA,
// Vasicek ASRF capital factors K, and CRE35 Expected Loss vs. Eligible Provisions CET1/Tier-2 adjustments.
func ComputeBaselIRBCreditRWA(input IRBPortfolioInput) (*IRBPortfolioReport, error) {
	cur := strings.ToUpper(strings.TrimSpace(input.ReportingCurrency))
	if _, err := CurrencyScale(cur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %v", ErrInvalidIRBInput, err)
	}
	if len(input.Exposures) == 0 {
		return nil, fmt.Errorf("%w: at least one IRB exposure is required", ErrInvalidIRBInput)
	}
	if input.EligibleProvisionsMinor < 0 || input.AdditionalEligibleProvisionsMinor < 0 {
		return nil, fmt.Errorf("%w: eligible provisions cannot be negative", ErrInvalidIRBInput)
	}
	mode := normalizeRoundingMode(input.RoundingMode)

	z999, err := InverseStandardNormalCDF(0.999)
	if err != nil {
		return nil, err
	}

	results := make([]IRBExposureResult, 0, len(input.Exposures))
	byClass := make(map[IRBExposureClass]IRBClassSummary)
	seenIDs := make(map[string]struct{}, len(input.Exposures))

	var (
		totEAD     int64
		totRWA     int64
		totCap     int64
		totEL      int64
		sumSpecPrv int64
	)

	for idx, exp := range input.Exposures {
		expID := strings.TrimSpace(exp.ExposureID)
		if expID == "" {
			expID = fmt.Sprintf("irb-exp-%d", idx+1)
		}
		if _, dup := seenIDs[expID]; dup {
			return nil, fmt.Errorf("%w: duplicate exposure_id %q", ErrInvalidIRBInput, expID)
		}
		seenIDs[expID] = struct{}{}

		if exp.EADMinor <= 0 {
			return nil, fmt.Errorf("%w: exposure %q ead_minor (%d) must be > 0", ErrInvalidIRBInput, expID, exp.EADMinor)
		}
		if exp.CollateralPostHaircutMinor < 0 || exp.SpecificProvisionMinor < 0 {
			return nil, fmt.Errorf("%w: exposure %q negative collateral or provision", ErrInvalidIRBInput, expID)
		}

		ec, err := normalizeIRBExposureClass(exp.ExposureClass)
		if err != nil {
			return nil, err
		}
		app, err := normalizeIRBApproach(exp.Approach, ec)
		if err != nil {
			return nil, err
		}
		colType, err := normalizeIRBCollateralType(exp.CollateralType)
		if err != nil {
			return nil, err
		}

		rawPD := exp.PD
		if rawPD == 0 && exp.PDBps > 0 {
			rawPD = exp.PDBps / 10_000.0
		}
		isDef := exp.IsDefaulted || rawPD >= 1.0
		if !isDef && (math.IsNaN(rawPD) || rawPD <= 0.0 || rawPD > 1.0) {
			return nil, fmt.Errorf("%w: exposure %q invalid PD %.8g", ErrInvalidIRBInput, expID, rawPD)
		}

		effPD := rawPD
		pdFloored := false
		if isDef {
			effPD = 1.0
		} else {
			fl := irbPDFloor(ec, exp.IsQRRERevolver)
			if effPD < fl {
				effPD = fl
				pdFloored = true
			}
		}

		var effLGD float64
		lgdFloored := false
		if app == IRBApproachFIRB {
			if exp.LGD > 0 || exp.LGDBps > 0 {
				effLGD = exp.LGD
				if effLGD == 0 {
					effLGD = float64(exp.LGDBps) / 10_000.0
				}
			} else {
				effLGD = supervisoryFIRBLGD(ec, exp.IsSubordinated, colType, exp.CollateralPostHaircutMinor, exp.EADMinor, input.UseLegacyFIRB45PctCorporate)
			}
		} else {
			effLGD = exp.LGD
			if effLGD == 0 && exp.LGDBps > 0 {
				effLGD = float64(exp.LGDBps) / 10_000.0
			}
			if effLGD <= 0 || effLGD > 1.0 || math.IsNaN(effLGD) {
				return nil, fmt.Errorf("%w: exposure %q A-IRB requires LGD in (0, 1], got %.6g", ErrInvalidIRBInput, expID, effLGD)
			}
			if !isDef {
				if fl, hasFloor := airbLGDFloor(ec, colType, exp.CollateralPostHaircutMinor, exp.EADMinor); hasFloor && effLGD < fl {
					effLGD = fl
					lgdFloored = true
				}
			}
		}
		if effLGD < 0 || effLGD > 1.0 || math.IsNaN(effLGD) {
			return nil, fmt.Errorf("%w: exposure %q invalid LGD %.6g", ErrInvalidIRBInput, expID, effLGD)
		}

		// Effective maturity M and maturity adjustment factor MA.
		effM := 1.0
		slopeB := 0.0
		matFactor := 1.0
		if !isRetailIRBClass(ec) {
			if app == IRBApproachFIRB {
				if exp.IsRepoStyle {
					effM = 0.5
				} else if exp.MaturityYears > 0 {
					effM = math.Max(1.0, math.Min(5.0, exp.MaturityYears))
				} else {
					effM = 2.5
				}
			} else {
				mIn := exp.MaturityYears
				if mIn <= 0 {
					mIn = 2.5
				}
				if exp.IsRepoStyle && mIn < 1.0 {
					effM = math.Max(0.5, mIn)
				} else {
					effM = math.Max(1.0, math.Min(5.0, mIn))
				}
			}
			if !isDef {
				lnPD := math.Log(effPD)
				bRoot := 0.11852 - 0.05478*lnPD
				slopeB = bRoot * bRoot
				matFactor = (1.0 + (effM-2.5)*slopeB) / (1.0 - 1.5*slopeB)
			}
		} else if exp.MaturityYears > 0 {
			effM = exp.MaturityYears
		}

		var (
			corrR  float64
			smeAdj float64
			capK   float64
			elRate float64
		)

		if isDef {
			if app == IRBApproachFIRB {
				capK = 0.0
				elRate = effLGD
			} else {
				elBE := exp.BestEstimateEL
				if elBE <= 0 {
					elBE = effLGD
				}
				if elBE > 1.0 {
					return nil, fmt.Errorf("%w: exposure %q best_estimate_el > 1", ErrInvalidIRBInput, expID)
				}
				capK = math.Max(0.0, effLGD-elBE)
				elRate = elBE
			}
		} else {
			corrR, smeAdj = computeIRBAssetCorrelation(ec, effPD, exp.AnnualSalesMillions, exp.IsLargeRegulatedFI || exp.IsUnregulatedFI)
			zPD, err := InverseStandardNormalCDF(effPD)
			if err != nil {
				return nil, err
			}
			condArg := zPD/math.Sqrt(1.0-corrR) + math.Sqrt(corrR/(1.0-corrR))*z999
			condPD := StandardNormalCDF(condArg)
			capK = (effLGD*condPD - effPD*effLGD) * matFactor
			if capK < 0 {
				capK = 0
			}
			elRate = effPD * effLGD
		}

		rwaMinor, err := scaleFloatFactorByMinor(12.5*capK, exp.EADMinor, mode)
		if err != nil {
			return nil, err
		}
		capMinor := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(rwaMinor), big.NewInt(8)),
			big.NewInt(100),
			mode,
		).Int64()
		elMinor, err := scaleFloatFactorByMinor(elRate, exp.EADMinor, mode)
		if err != nil {
			return nil, err
		}

		var ok bool
		if totEAD, ok = safeAddInt64(totEAD, exp.EADMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totRWA, ok = safeAddInt64(totRWA, rwaMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totCap, ok = safeAddInt64(totCap, capMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totEL, ok = safeAddInt64(totEL, elMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if sumSpecPrv, ok = safeAddInt64(sumSpecPrv, exp.SpecificProvisionMinor); !ok {
			return nil, ErrArithmeticOverflow
		}

		cs := byClass[ec]
		cs.ExposureClass = ec
		cs.ExposureCount++
		cs.TotalEADMinor += exp.EADMinor
		cs.TotalRWAMinor += rwaMinor
		cs.TotalCapitalMinor += capMinor
		cs.TotalELMinor += elMinor
		byClass[ec] = cs

		results = append(results, IRBExposureResult{
			ExposureID:          expID,
			ObligorID:           strings.TrimSpace(exp.ObligorID),
			ExposureClass:       ec,
			Approach:            app,
			EADMinor:            exp.EADMinor,
			RawPD:               rawPD,
			EffectivePD:         effPD,
			PDFloorApplied:      pdFloored,
			EffectiveLGD:        effLGD,
			LGDFloorApplied:     lgdFloored,
			EffectiveMaturityY:  effM,
			AssetCorrelationR:   corrR,
			SMEAdjustment:       smeAdj,
			MaturitySlopeB:      slopeB,
			MaturityFactor:      matFactor,
			CapitalFactorK:      capK,
			RiskWeightPct:       1250.0 * capK,
			RWAMinor:            rwaMinor,
			Pillar1CapitalMinor: capMinor,
			ExpectedLossMinor:   elMinor,
			IsDefaulted:         isDef,
		})
	}

	for ec, cs := range byClass {
		if cs.TotalEADMinor > 0 {
			cs.AverageRWBps = RoundBigQuoRem(
				new(big.Int).Mul(big.NewInt(cs.TotalRWAMinor), big.NewInt(10_000)),
				big.NewInt(cs.TotalEADMinor),
				mode,
			).Int64()
			byClass[ec] = cs
		}
	}

	eligProv := input.EligibleProvisionsMinor
	if eligProv == 0 {
		var ok bool
		eligProv, ok = safeAddInt64(sumSpecPrv, input.AdditionalEligibleProvisionsMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
	}

	// CRE35.4-9 & CAP10.18 / CAP30.13:
	// - Shortfall (EL > Provisions): 100% deducted from CET1.
	// - Excess (Provisions > EL): added to Tier 2 up to 0.6% (60 bps) of total IRB credit RWA.
	tier2Cap := RoundBigQuoRem(
		new(big.Int).Mul(big.NewInt(totRWA), big.NewInt(6)),
		big.NewInt(1_000),
		mode,
	).Int64()

	var cet1Shortfall, rawExcess, tier2AddBack int64
	if totEL > eligProv {
		cet1Shortfall = totEL - eligProv
	} else {
		rawExcess = eligProv - totEL
		if rawExcess > tier2Cap {
			tier2AddBack = tier2Cap
		} else {
			tier2AddBack = rawExcess
		}
	}

	portID := strings.TrimSpace(input.PortfolioID)
	if portID == "" {
		portID = "irb-portfolio"
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "BASEL-IRB-CRE30|%s|%s|n=%d|ead=%d|rwa=%d|el=%d|prov=%d|cet1_ded=%d|t2_add=%d",
		portID, cur, len(results), totEAD, totRWA, totEL, eligProv, cet1Shortfall, tier2AddBack)

	return &IRBPortfolioReport{
		PortfolioID:                  portID,
		ReportingCurrency:            cur,
		TotalEADMinor:                totEAD,
		TotalCreditRWAMinor:          totRWA,
		TotalPillar1CapitalMinor:     totCap,
		TotalExpectedLossMinor:       totEL,
		TotalEligibleProvisionsMinor: eligProv,
		CET1ShortfallDeductionMinor:  cet1Shortfall,
		RawExcessProvisionsMinor:     rawExcess,
		Tier2ExcessCapMinor:          tier2Cap,
		Tier2ExcessAddBackMinor:      tier2AddBack,
		ExposureResults:              results,
		ByExposureClass:              byClass,
		AuditHashHex:                 hex.EncodeToString(h.Sum(nil)),
	}, nil
}

func scaleFloatFactorByMinor(factor float64, amountMinor int64, mode RoundingMode) (int64, error) {
	if factor <= 0 || amountMinor == 0 {
		return 0, nil
	}
	r := new(big.Rat).SetFloat64(factor)
	if r == nil {
		return 0, ErrInvalidIRBInput
	}
	r.Mul(r, new(big.Rat).SetInt64(amountMinor))
	return RoundRatToInt64(r, mode)
}

// ============================================================================
// 2. Basel III LEV30 Leverage Ratio & LEX10–LEX40 Large Exposures
//    Connected-Counterparty & CRM Substitution Engine
// ============================================================================

// LeverageOBSItem represents an off-balance-sheet commitment or contingent facility subject to
// Basel III LEV30.49–55 / LEX30.14 credit conversion factors (10%, 20%, 40%, 50%, or 100%).
type LeverageOBSItem struct {
	ItemID                 string `json:"item_id,omitempty"`
	Category               string `json:"category,omitempty"`                 // optional: "UCC_10", "TRADE_LC_20", "COMMITMENT_40", "CONTINGENT_50", "DIRECT_CREDIT_SUB_100"
	NotionalMinor          int64  `json:"notional_minor"`                     // gross off-balance-sheet notional in minor units (>= 0)
	CCFBps                 int64  `json:"ccf_bps,omitempty"`                  // 1000 (10%), 2000 (20%), 4000 (40%), 5000 (50%), or 10000 (100%)
	SpecificProvisionMinor int64  `json:"specific_provision_minor,omitempty"` // LEV30.48 deductible specific provision
}

// SFTLeverageNettingSet models a repo / securities-financing counterparty netting set under Basel III LEV30.37–41,
// contributing GrossSFTAssetsMinor + max(0, CashAndSecuritiesPostedMinor - CashAndSecuritiesReceivedMinor).
type SFTLeverageNettingSet struct {
	NettingSetID                   string `json:"netting_set_id"`
	GrossSFTAssetsMinor            int64  `json:"gross_sft_assets_minor"`
	CashAndSecuritiesPostedMinor   int64  `json:"cash_and_securities_posted_minor"`
	CashAndSecuritiesReceivedMinor int64  `json:"cash_and_securities_received_minor"`
}

// LeverageRatioInput configures Basel III LEV30 Total Exposure Measure & G-SIB leverage buffer evaluation
// (and optionally embeds Large Exposure counterparties & interdependence links when nil slices are passed).
type LeverageRatioInput struct {
	ReportingCurrency                       string                        `json:"reporting_currency"`
	Tier1CapitalMinor                       int64                         `json:"tier1_capital_minor"`
	IsGSIB                                  bool                          `json:"is_gsib,omitempty"`
	GSIBBucket                              int                           `json:"gsib_bucket,omitempty"`        // BCBS SCO40 bucket 1..5 -> [1.0%, 1.5%, 2.0%, 2.5%, 3.5%] HLA -> 50% leverage buffer [50, 75, 100, 125, 175] bps
	GSIBSurchargeBps                        int64                         `json:"gsib_surcharge_bps,omitempty"` // explicit G-SIB CET1 surcharge in bps (leverage buffer = 50% * GSIBSurchargeBps)
	OnBalanceSheetGrossAssetsMinor          int64                         `json:"on_balance_sheet_gross_assets_minor"`
	SpecificProvisionsOnBSMinor             int64                         `json:"specific_provisions_on_bs_minor,omitempty"`
	CET1RegulatoryDeductionsMinor           int64                         `json:"cet1_regulatory_deductions_minor,omitempty"`
	DerivativeExposureMinor                 int64                         `json:"derivative_exposure_minor,omitempty"` // pre-computed SA-CCR EAD
	DerivativeRCMinor                       int64                         `json:"derivative_rc_minor,omitempty"`       // SA-CCR RC (multiplied by alpha=1.4 when set)
	DerivativePFEMinor                      int64                         `json:"derivative_pfe_minor,omitempty"`      // SA-CCR PFE (multiplied by alpha=1.4 when set)
	WrittenCreditDerivNotionalMinor         int64                         `json:"written_credit_deriv_notional_minor,omitempty"`
	EligiblePurchasedCreditDerivOffsetMinor int64                         `json:"eligible_purchased_credit_deriv_offset_minor,omitempty"`
	SFTGrossAssetsMinor                     int64                         `json:"sft_gross_assets_minor,omitempty"`
	SFTCCRAddOnMinor                        int64                         `json:"sft_ccr_add_on_minor,omitempty"`
	SFTNettingSets                          []SFTLeverageNettingSet       `json:"sft_netting_sets,omitempty"`
	OBSUCC10PctMinor                        int64                         `json:"obs_ucc_10pct_minor,omitempty"`
	OBSTradeLC20PctMinor                    int64                         `json:"obs_trade_lc_20pct_minor,omitempty"`
	OBSCommitments40PctMinor                int64                         `json:"obs_commitments_40pct_minor,omitempty"`
	OBSContingent50PctMinor                 int64                         `json:"obs_contingent_50pct_minor,omitempty"`
	OBSDirectCreditSub100PctMinor           int64                         `json:"obs_direct_credit_sub_100pct_minor,omitempty"`
	OBSItems                                []LeverageOBSItem             `json:"obs_items,omitempty"`
	Counterparties                          []LargeExposureCounterparty   `json:"counterparties,omitempty"`
	InterdependenceLinks                    []EconomicInterdependenceLink `json:"interdependence_links,omitempty"`
	RoundingMode                            RoundingMode                  `json:"rounding_mode,omitempty"`
}

// LEXCreditRiskMitigation represents an eligible guarantee, credit derivative, or financial collateral
// under Basel III LEX30.32–55, triggering mandatory CRM exposure substitution onto ProtectionProviderID
// when backed by a guarantor, CDS protection seller, or non-cash security issuer.
type LEXCreditRiskMitigation struct {
	ProtectionID               string `json:"protection_id,omitempty"`
	Kind                       string `json:"kind"`                                    // "GUARANTEE", "CREDIT_DERIVATIVE", "FINANCIAL_COLLATERAL", "CASH_COLLATERAL"
	ProtectedAmountMinor       int64  `json:"protected_amount_minor"`                  // post-haircut eligible CRM amount in minor units
	ProtectionProviderID       string `json:"protection_provider_id,omitempty"`        // guarantor / CDS seller / non-cash collateral issuer ID (empty only for cash collateral)
	ProtectionProviderName     string `json:"protection_provider_name,omitempty"`
	ProviderIsGSIB             bool   `json:"provider_is_gsib,omitempty"`
	ProviderIsSovereignOrExempt bool  `json:"provider_is_sovereign_or_exempt,omitempty"`
}

// LargeExposureCounterparty defines a legal entity's exposures, ownership control parent, G-SIB / sovereign
// flags, and eligible CRM protections for Basel III LEX10–LEX40 evaluation.
type LargeExposureCounterparty struct {
	CounterpartyID               string                    `json:"counterparty_id"`
	Name                         string                    `json:"name,omitempty"`
	IsGSIB                       bool                      `json:"is_gsib,omitempty"`
	IsSovereignOrExempt          bool                      `json:"is_sovereign_or_exempt,omitempty"` // LEX10.7 sovereign / central bank / QCCP exemption
	ControlParentID              string                    `json:"control_parent_id,omitempty"`
	ControlVotingBps             int64                     `json:"control_voting_bps,omitempty"`     // > 5000 bps (>50.00% voting ownership) triggers LEX20.3 control union
	HasDirectControl             bool                      `json:"has_direct_control,omitempty"`     // LEX20.4 board/management control even if <= 50% voting
	OnBalanceSheetMinor          int64                     `json:"on_balance_sheet_minor,omitempty"`
	SpecificProvisionsMinor      int64                     `json:"specific_provisions_minor,omitempty"`
	DerivativeEADMinor           int64                     `json:"derivative_ead_minor,omitempty"`
	SFTExposureMinor             int64                     `json:"sft_exposure_minor,omitempty"`
	OffBalanceSheetPostCCFMinor  int64                     `json:"off_balance_sheet_post_ccf_minor,omitempty"`
	OBSItems                     []LeverageOBSItem         `json:"obs_items,omitempty"`
	CRMProtections               []LEXCreditRiskMitigation `json:"crm_protections,omitempty"`
}

// EconomicInterdependenceLink records a funding, revenue, guarantee, or common-repayment dependency between
// two counterparties under Basel III LEX20.6–10. Dependencies >= 5.00% (500 bps) of Tier 1 Capital (or
// marked ForceInterdependent) merge the counterparties transitively into one connected group.
type EconomicInterdependenceLink struct {
	FromCounterpartyID  string `json:"from_counterparty_id"`
	ToCounterpartyID    string `json:"to_counterparty_id"`
	DependencyMinor     int64  `json:"dependency_minor,omitempty"`       // funding/revenue exposure in minor units (active if >= 5% of Tier 1)
	DependencyTier1Bps  int64  `json:"dependency_tier1_bps,omitempty"`   // explicit dependency in bps of Tier 1 (active if >= 500 bps)
	ForceInterdependent bool   `json:"force_interdependent,omitempty"`   // explicit LEX20.8 supervisory interdependence determination
	LinkType            string `json:"link_type,omitempty"`              // e.g. "FUNDING", "REVENUE", "CROSS_GUARANTEE"
}

// LEXMemberBreachAttribution attributes a connected group's post-CRM exposure and limit breach across its members.
type LEXMemberBreachAttribution struct {
	CounterpartyID               string `json:"counterparty_id"`
	Name                         string `json:"name,omitempty"`
	IsGSIB                       bool   `json:"is_gsib"`
	GrossDirectExposureMinor     int64  `json:"gross_direct_exposure_minor"`
	CRMTransferredOutMinor       int64  `json:"crm_transferred_out_minor"`
	DirectPostCRMMinor           int64  `json:"direct_post_crm_minor"`
	CRMSubstitutedInboundMinor   int64  `json:"crm_substituted_inbound_minor"`
	NetMemberExposureMinor       int64  `json:"net_member_exposure_minor"`
	ShareOfGroupBps              int64  `json:"share_of_group_bps"`
	AttributedBreachAmountMinor  int64  `json:"attributed_breach_amount_minor"`
}

// LEXConnectedGroupReport summarizes one single or connected-counterparty group under Basel III LEX10–LEX40.
type LEXConnectedGroupReport struct {
	GroupID                     string                       `json:"group_id"`
	MemberIDs                   []string                     `json:"member_ids"`
	ConnectionReasons           []string                     `json:"connection_reasons,omitempty"`
	ContainsGSIB                bool                         `json:"contains_gsib"`
	ExemptFromLimit             bool                         `json:"exempt_from_limit"`
	GrossExposureMinor          int64                        `json:"gross_exposure_minor"`
	NetExposurePostCRMMinor     int64                        `json:"net_exposure_post_crm_minor"`
	ExposureToTier1Bps          int64                        `json:"exposure_to_tier1_bps"`
	ExposureToTier1Pct          float64                      `json:"exposure_to_tier1_pct"`
	IsLargeExposure             bool                         `json:"is_large_exposure"` // >= 10% of Tier 1
	ApplicableLimitBps          int64                        `json:"applicable_limit_bps"` // 2500 (25%) or 1500 (15% G-SIB-to-G-SIB), 0 if exempt
	ApplicableLimitMinor        int64                        `json:"applicable_limit_minor"`
	LimitBreached               bool                         `json:"limit_breached"`
	BreachExcessMinor           int64                        `json:"breach_excess_minor"`
	MemberAttributions          []LEXMemberBreachAttribution `json:"member_attributions"`
}

// BaselLevAndLexReport contains the unified Basel III LEV30 Leverage Ratio & LEX10–LEX40 Large Exposures report.
type BaselLevAndLexReport struct {
	ReportingCurrency                 string                    `json:"reporting_currency"`
	Tier1CapitalMinor                 int64                     `json:"tier1_capital_minor"`
	ReportingBankIsGSIB               bool                      `json:"reporting_bank_is_gsib"`
	OnBalanceSheetExposureMinor       int64                     `json:"on_balance_sheet_exposure_minor"`
	DerivativeExposureMinor           int64                     `json:"derivative_exposure_minor"`
	SFTExposureMinor                  int64                     `json:"sft_exposure_minor"`
	OffBalanceSheetExposureMinor      int64                     `json:"off_balance_sheet_exposure_minor"`
	TotalExposureMeasureMinor         int64                     `json:"total_exposure_measure_minor"`
	LeverageRatioBps                  int64                     `json:"leverage_ratio_bps"`
	LeverageRatioPct                  float64                   `json:"leverage_ratio_pct"`
	MinimumLeverageRequirementBps     int64                     `json:"minimum_leverage_requirement_bps"` // 300 bps (3.00%)
	GSIBLeverageBufferBps             int64                     `json:"gsib_leverage_buffer_bps"`         // 50% * G-SIB HLA bucket
	TotalRequiredLeverageBps          int64                     `json:"total_required_leverage_bps"`
	MinimumLeverageCompliant          bool                      `json:"minimum_leverage_compliant"`
	LeverageBufferCompliant           bool                      `json:"leverage_buffer_compliant"`
	Tier1LeverageSurplusDeficitMinor  int64                     `json:"tier1_leverage_surplus_deficit_minor"`
	ConnectedGroups                   []LEXConnectedGroupReport `json:"connected_groups"`
	LargeExposureCount                int                       `json:"large_exposure_count"`
	LimitBreachCount                  int                       `json:"limit_breach_count"`
	TotalBreachExcessMinor            int64                     `json:"total_breach_excess_minor"`
	TotalCRMSubstitutedMinor          int64                     `json:"total_crm_substituted_minor"`
	AllLargeExposuresCompliant        bool                      `json:"all_large_exposures_compliant"`
	AuditHashHex                      string                    `json:"audit_hash_hex"`
}

func resolveLEV30OBSCCFBps(item LeverageOBSItem) (int64, error) {
	if item.CCFBps != 0 {
		switch item.CCFBps {
		case 1_000, 2_000, 4_000, 5_000, 10_000:
			return item.CCFBps, nil
		default:
			return 0, fmt.Errorf("%w: unsupported OBS CCF %d bps (expected 1000, 2000, 4000, 5000, or 10000)", ErrInvalidLEV30OrLEX, item.CCFBps)
		}
	}
	cat := strings.ToUpper(strings.TrimSpace(item.Category))
	switch cat {
	case "UCC", "UCC_10", "UNCONDITIONALLY_CANCELLABLE":
		return 1_000, nil
	case "TRADE_LC", "TRADE_LC_20", "SHORT_TERM_TRADE_LC":
		return 2_000, nil
	case "COMMITMENT", "COMMITMENT_40", "UNDRAWN_COMMITMENT":
		return 4_000, nil
	case "CONTINGENT", "CONTINGENT_50", "NIF", "RUF", "PERFORMANCE_BOND":
		return 5_000, nil
	case "DIRECT_CREDIT_SUB", "DIRECT_CREDIT_SUB_100", "FINANCIAL_GUARANTEE", "STANDBY_LC", "ACCEPTANCE":
		return 10_000, nil
	default:
		return 0, fmt.Errorf("%w: OBS item %q requires valid ccf_bps (10%%/20%%/40%%/50%%/100%%) or category", ErrInvalidLEV30OrLEX, item.ItemID)
	}
}

func computeOBSExposureMinor(items []LeverageOBSItem, mode RoundingMode) (int64, error) {
	var total int64
	for _, it := range items {
		if it.NotionalMinor < 0 || it.SpecificProvisionMinor < 0 {
			return 0, fmt.Errorf("%w: negative OBS notional or provision", ErrInvalidLEV30OrLEX)
		}
		if it.NotionalMinor == 0 {
			continue
		}
		ccfBps, err := resolveLEV30OBSCCFBps(it)
		if err != nil {
			return 0, err
		}
		conv := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(it.NotionalMinor), big.NewInt(ccfBps)),
			big.NewInt(10_000),
			mode,
		).Int64()
		if it.SpecificProvisionMinor >= conv {
			conv = 0
		} else {
			conv -= it.SpecificProvisionMinor
		}
		var ok bool
		total, ok = safeAddInt64(total, conv)
		if !ok {
			return 0, ErrArithmeticOverflow
		}
	}
	return total, nil
}

func resolveGSIBLeverageBufferBps(lev LeverageRatioInput) (bufferBps int64, isGSIB bool, err error) {
	if lev.GSIBBucket < 0 || lev.GSIBBucket > 5 || lev.GSIBSurchargeBps < 0 {
		return 0, false, fmt.Errorf("%w: invalid G-SIB bucket (%d) or surcharge (%d bps)", ErrInvalidLEV30OrLEX, lev.GSIBBucket, lev.GSIBSurchargeBps)
	}
	if lev.GSIBSurchargeBps > 0 {
		buf := RoundBigQuoRem(big.NewInt(lev.GSIBSurchargeBps), big.NewInt(2), RoundHalfEven).Int64()
		return buf, true, nil
	}
	switch lev.GSIBBucket {
	case 0:
		return 0, lev.IsGSIB, nil
	case 1:
		return 50, true, nil // 50% of 1.0% (100 bps)
	case 2:
		return 75, true, nil // 50% of 1.5% (150 bps)
	case 3:
		return 100, true, nil // 50% of 2.0% (200 bps)
	case 4:
		return 125, true, nil // 50% of 2.5% (250 bps)
	case 5:
		return 175, true, nil // 50% of 3.5% (350 bps)
	default:
		return 0, false, ErrInvalidLEV30OrLEX
	}
}

// ComputeBaselLeverageAndLargeExposures evaluates Basel III LEV30 Leverage Ratio (3.0% minimum + 50% * G-SIB bucket buffer)
// and LEX10–LEX40 Connected-Counterparty Large Exposures (control >50% voting & transitive economic interdependence >=5% Tier 1,
// CRM substitution, and 25% general / 15% G-SIB-to-G-SIB Tier-1 limits with exact member breach attribution).
func ComputeBaselLeverageAndLargeExposures(
	lev LeverageRatioInput,
	counterparties []LargeExposureCounterparty,
	links []EconomicInterdependenceLink,
) (*BaselLevAndLexReport, error) {
	cur := strings.ToUpper(strings.TrimSpace(lev.ReportingCurrency))
	if _, err := CurrencyScale(cur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %v", ErrInvalidLEV30OrLEX, err)
	}
	if lev.Tier1CapitalMinor <= 0 {
		return nil, fmt.Errorf("%w: tier1_capital_minor (%d) must be > 0", ErrInvalidLEV30OrLEX, lev.Tier1CapitalMinor)
	}
	if lev.OnBalanceSheetGrossAssetsMinor < 0 || lev.SpecificProvisionsOnBSMinor < 0 || lev.CET1RegulatoryDeductionsMinor < 0 ||
		lev.DerivativeExposureMinor < 0 || lev.DerivativeRCMinor < 0 || lev.DerivativePFEMinor < 0 ||
		lev.WrittenCreditDerivNotionalMinor < 0 || lev.EligiblePurchasedCreditDerivOffsetMinor < 0 ||
		lev.SFTGrossAssetsMinor < 0 || lev.SFTCCRAddOnMinor < 0 ||
		lev.OBSUCC10PctMinor < 0 || lev.OBSTradeLC20PctMinor < 0 || lev.OBSCommitments40PctMinor < 0 ||
		lev.OBSContingent50PctMinor < 0 || lev.OBSDirectCreditSub100PctMinor < 0 {
		return nil, fmt.Errorf("%w: exposure components cannot be negative", ErrInvalidLEV30OrLEX)
	}

	mode := normalizeRoundingMode(lev.RoundingMode)
	gsibBufferBps, bankIsGSIB, err := resolveGSIBLeverageBufferBps(lev)
	if err != nil {
		return nil, err
	}

	// 1. LEV30 On-balance-sheet exposure (net of specific provisions & CET1 deductions).
	onBS := lev.OnBalanceSheetGrossAssetsMinor - lev.SpecificProvisionsOnBSMinor - lev.CET1RegulatoryDeductionsMinor
	if onBS < 0 {
		onBS = 0
	}

	// 2. LEV30 Derivative exposure (SA-CCR 1.4*(RC+PFE) + written credit derivatives net of eligible offsets).
	derivExp := lev.DerivativeExposureMinor
	if lev.DerivativeRCMinor > 0 || lev.DerivativePFEMinor > 0 {
		rcPFE, ok := safeAddInt64(lev.DerivativeRCMinor, lev.DerivativePFEMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		saccrAdd := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(rcPFE), big.NewInt(14)),
			big.NewInt(10),
			mode,
		).Int64()
		if derivExp, ok = safeAddInt64(derivExp, saccrAdd); !ok {
			return nil, ErrArithmeticOverflow
		}
	}
	if lev.WrittenCreditDerivNotionalMinor > lev.EligiblePurchasedCreditDerivOffsetMinor {
		netWCD := lev.WrittenCreditDerivNotionalMinor - lev.EligiblePurchasedCreditDerivOffsetMinor
		var ok bool
		if derivExp, ok = safeAddInt64(derivExp, netWCD); !ok {
			return nil, ErrArithmeticOverflow
		}
	}

	// 3. LEV30 SFT exposure (gross accounting SFT assets + counterparty credit risk add-on E* = max(0, sum E_i - sum C_j)).
	sftExp, ok := safeAddInt64(lev.SFTGrossAssetsMinor, lev.SFTCCRAddOnMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	for _, ns := range lev.SFTNettingSets {
		if ns.GrossSFTAssetsMinor < 0 || ns.CashAndSecuritiesPostedMinor < 0 || ns.CashAndSecuritiesReceivedMinor < 0 {
			return nil, fmt.Errorf("%w: negative SFT netting set values in %q", ErrInvalidLEV30OrLEX, ns.NettingSetID)
		}
		ccrAddOn := int64(0)
		if ns.CashAndSecuritiesPostedMinor > ns.CashAndSecuritiesReceivedMinor {
			ccrAddOn = ns.CashAndSecuritiesPostedMinor - ns.CashAndSecuritiesReceivedMinor
		}
		nsTot, ok := safeAddInt64(ns.GrossSFTAssetsMinor, ccrAddOn)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if sftExp, ok = safeAddInt64(sftExp, nsTot); !ok {
			return nil, ErrArithmeticOverflow
		}
	}

	// 4. LEV30 Off-balance-sheet exposure across 10%/20%/40%/50%/100% CCF buckets.
	obsList := make([]LeverageOBSItem, 0, len(lev.OBSItems)+5)
	obsList = append(obsList, lev.OBSItems...)
	if lev.OBSUCC10PctMinor > 0 {
		obsList = append(obsList, LeverageOBSItem{NotionalMinor: lev.OBSUCC10PctMinor, CCFBps: 1_000})
	}
	if lev.OBSTradeLC20PctMinor > 0 {
		obsList = append(obsList, LeverageOBSItem{NotionalMinor: lev.OBSTradeLC20PctMinor, CCFBps: 2_000})
	}
	if lev.OBSCommitments40PctMinor > 0 {
		obsList = append(obsList, LeverageOBSItem{NotionalMinor: lev.OBSCommitments40PctMinor, CCFBps: 4_000})
	}
	if lev.OBSContingent50PctMinor > 0 {
		obsList = append(obsList, LeverageOBSItem{NotionalMinor: lev.OBSContingent50PctMinor, CCFBps: 5_000})
	}
	if lev.OBSDirectCreditSub100PctMinor > 0 {
		obsList = append(obsList, LeverageOBSItem{NotionalMinor: lev.OBSDirectCreditSub100PctMinor, CCFBps: 10_000})
	}
	obsExp, err := computeOBSExposureMinor(obsList, mode)
	if err != nil {
		return nil, err
	}

	tem, ok := safeAddInt64(onBS, derivExp)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if tem, ok = safeAddInt64(tem, sftExp); !ok {
		return nil, ErrArithmeticOverflow
	}
	if tem, ok = safeAddInt64(tem, obsExp); !ok {
		return nil, ErrArithmeticOverflow
	}
	if tem <= 0 {
		return nil, fmt.Errorf("%w: total exposure measure must be > 0", ErrInvalidLEV30OrLEX)
	}

	reqLevBps := BaselLEV30MinLeverageBps + gsibBufferBps
	levRatioBps := RoundBigQuoRem(
		new(big.Int).Mul(big.NewInt(lev.Tier1CapitalMinor), big.NewInt(10_000)),
		big.NewInt(tem),
		mode,
	).Int64()
	levRatioPct := float64(lev.Tier1CapitalMinor) * 100.0 / float64(tem)

	t1Times10k := new(big.Int).Mul(big.NewInt(lev.Tier1CapitalMinor), big.NewInt(10_000))
	minReqProd := new(big.Int).Mul(big.NewInt(tem), big.NewInt(BaselLEV30MinLeverageBps))
	totReqProd := new(big.Int).Mul(big.NewInt(tem), big.NewInt(reqLevBps))

	minCompliant := t1Times10k.Cmp(minReqProd) >= 0
	bufCompliant := t1Times10k.Cmp(totReqProd) >= 0

	reqTier1Minor := RoundBigQuoRem(totReqProd, big.NewInt(10_000), RoundUp).Int64()
	surplusDeficit := lev.Tier1CapitalMinor - reqTier1Minor

	// ========================================================================
	// 5. LEX10–LEX40 Large Exposures, Connected-Counterparty Graph & CRM Substitution
	// ========================================================================
	if len(counterparties) == 0 && len(lev.Counterparties) > 0 {
		counterparties = lev.Counterparties
	}
	if len(links) == 0 && len(lev.InterdependenceLinks) > 0 {
		links = lev.InterdependenceLinks
	}

	type cptyState struct {
		spec               LargeExposureCounterparty
		grossDirect        int64
		crmOut             int64
		directPostCRM      int64
		crmSubstitutedIn   int64
	}
	nodes := make(map[string]*cptyState, len(counterparties))
	var orderedIDs []string

	for _, cp := range counterparties {
		id := strings.TrimSpace(cp.CounterpartyID)
		if id == "" {
			return nil, fmt.Errorf("%w: empty counterparty_id", ErrInvalidLEV30OrLEX)
		}
		if _, dup := nodes[id]; dup {
			return nil, fmt.Errorf("%w: duplicate counterparty_id %q", ErrInvalidLEV30OrLEX, id)
		}
		if cp.OnBalanceSheetMinor < 0 || cp.SpecificProvisionsMinor < 0 || cp.DerivativeEADMinor < 0 ||
			cp.SFTExposureMinor < 0 || cp.OffBalanceSheetPostCCFMinor < 0 {
			return nil, fmt.Errorf("%w: negative exposure on counterparty %q", ErrInvalidLEV30OrLEX, id)
		}
		netOnBS := cp.OnBalanceSheetMinor - cp.SpecificProvisionsMinor
		if netOnBS < 0 {
			netOnBS = 0
		}
		obsItemMinor, err := computeOBSExposureMinor(cp.OBSItems, mode)
		if err != nil {
			return nil, err
		}
		gross := netOnBS + cp.DerivativeEADMinor + cp.SFTExposureMinor + cp.OffBalanceSheetPostCCFMinor + obsItemMinor
		cpNorm := cp
		cpNorm.CounterpartyID = id
		cpNorm.ControlParentID = strings.TrimSpace(cp.ControlParentID)
		nodes[id] = &cptyState{
			spec:          cpNorm,
			grossDirect:   gross,
			directPostCRM: gross,
		}
		orderedIDs = append(orderedIDs, id)
	}

	ensureProviderNode := func(provID, provName string, isGSIB, isExempt bool) *cptyState {
		if st, ok := nodes[provID]; ok {
			if isGSIB {
				st.spec.IsGSIB = true
			}
			return st
		}
		st := &cptyState{
			spec: LargeExposureCounterparty{
				CounterpartyID:      provID,
				Name:                provName,
				IsGSIB:              isGSIB,
				IsSovereignOrExempt: isExempt,
			},
		}
		nodes[provID] = st
		orderedIDs = append(orderedIDs, provID)
		return st
	}

	// Apply LEX30.32–55 Credit Risk Mitigation (CRM) reductions and protection-provider substitutions.
	var totalCRMSubstituted int64
	for _, id := range append([]string(nil), orderedIDs...) {
		st := nodes[id]
		remDirect := st.grossDirect
		for _, crm := range st.spec.CRMProtections {
			if crm.ProtectedAmountMinor < 0 {
				return nil, fmt.Errorf("%w: negative CRM protected amount on %q", ErrInvalidLEV30OrLEX, id)
			}
			if crm.ProtectedAmountMinor == 0 || remDirect == 0 {
				continue
			}
			kind := strings.ToUpper(strings.TrimSpace(crm.Kind))
			provID := strings.TrimSpace(crm.ProtectionProviderID)
			switch kind {
			case "GUARANTEE", "CREDIT_DERIVATIVE", "CDS":
				if provID == "" {
					return nil, fmt.Errorf("%w: %s CRM on %q requires protection_provider_id", ErrInvalidLEV30OrLEX, kind, id)
				}
			case "FINANCIAL_COLLATERAL", "CASH_COLLATERAL", "":
				// Cash collateral has empty provID (pure exposure reduction); security collateral substitutes onto issuer when provID != "".
			default:
				return nil, fmt.Errorf("%w: unsupported CRM kind %q on %q", ErrInvalidLEV30OrLEX, crm.Kind, id)
			}
			applied := crm.ProtectedAmountMinor
			if applied > remDirect {
				applied = remDirect
			}
			remDirect -= applied
			st.crmOut += applied
			if provID != "" && provID != id {
				provNode := ensureProviderNode(provID, strings.TrimSpace(crm.ProtectionProviderName), crm.ProviderIsGSIB, crm.ProviderIsSovereignOrExempt)
				provNode.crmSubstitutedIn += applied
				totalCRMSubstituted += applied
			}
		}
		st.directPostCRM = remDirect
	}

	sort.Strings(orderedIDs)
	parentDSU := make(map[string]string, len(orderedIDs))
	reasonsByRoot := make(map[string]map[string]struct{})
	for _, id := range orderedIDs {
		parentDSU[id] = id
	}
	var findRoot func(string) string
	findRoot = func(x string) string {
		for parentDSU[x] != x {
			parentDSU[x] = parentDSU[parentDSU[x]]
			x = parentDSU[x]
		}
		return x
	}
	addReason := func(root, reason string) {
		if reason == "" {
			return
		}
		m := reasonsByRoot[root]
		if m == nil {
			m = make(map[string]struct{})
			reasonsByRoot[root] = m
		}
		m[reason] = struct{}{}
	}
	unionNodes := func(a, b, reason string) {
		ra, rb := findRoot(a), findRoot(b)
		if ra == rb {
			addReason(ra, reason)
			return
		}
		// Canonical lexicographic root for deterministic group IDs.
		if ra > rb {
			ra, rb = rb, ra
		}
		parentDSU[rb] = ra
		for r := range reasonsByRoot[rb] {
			addReason(ra, r)
		}
		delete(reasonsByRoot, rb)
		addReason(ra, reason)
	}

	// LEX20.3-5: Control union (>50% voting ownership, i.e., ControlVotingBps > 5000, or HasDirectControl),
	// subject to LEX20.6 sovereign-parent exemption (state-owned enterprises are not merged solely via a sovereign parent).
	for _, id := range orderedIDs {
		st := nodes[id]
		parID := st.spec.ControlParentID
		if parID == "" {
			continue
		}
		if st.spec.ControlVotingBps > 5_000 || st.spec.HasDirectControl {
			parNode, exists := nodes[parID]
			if !exists {
				parNode = ensureProviderNode(parID, parID, false, false)
				parentDSU[parID] = parID
			}
			if parNode.spec.IsSovereignOrExempt {
				continue // LEX20.6 sovereign parent does not merge independent commercial SOEs
			}
			unionNodes(id, parID, fmt.Sprintf("CONTROL(%s->%s)", parID, id))
		}
	}

	// LEX20.6-10: Transitive Economic Interdependence union (>= 5.00% / 500 bps of Tier 1 funding/revenue dependency).
	t1Big := big.NewInt(lev.Tier1CapitalMinor)
	for _, lnk := range links {
		u := strings.TrimSpace(lnk.FromCounterpartyID)
		v := strings.TrimSpace(lnk.ToCounterpartyID)
		if u == "" || v == "" || u == v {
			continue
		}
		if lnk.DependencyMinor < 0 || lnk.DependencyTier1Bps < 0 {
			return nil, fmt.Errorf("%w: negative economic interdependence link %s->%s", ErrInvalidLEV30OrLEX, u, v)
		}
		meets5Pct := lnk.ForceInterdependent || lnk.DependencyTier1Bps >= BaselLEXInterdependenceThresholdBps
		if !meets5Pct && lnk.DependencyMinor > 0 {
			lhs := new(big.Int).Mul(big.NewInt(lnk.DependencyMinor), big.NewInt(10_000))
			rhs := new(big.Int).Mul(t1Big, big.NewInt(BaselLEXInterdependenceThresholdBps))
			meets5Pct = lhs.Cmp(rhs) >= 0
		}
		if meets5Pct {
			if _, ok := nodes[u]; !ok {
				ensureProviderNode(u, u, false, false)
				parentDSU[u] = u
			}
			if _, ok := nodes[v]; !ok {
				ensureProviderNode(v, v, false, false)
				parentDSU[v] = v
			}
			lt := strings.ToUpper(strings.TrimSpace(lnk.LinkType))
			if lt == "" {
				lt = "ECONOMIC_INTERDEPENDENCE"
			}
			unionNodes(u, v, fmt.Sprintf("%s(%s<->%s)", lt, u, v))
		}
	}

	sort.Strings(orderedIDs)
	membersByRoot := make(map[string][]string)
	for _, id := range orderedIDs {
		r := findRoot(id)
		membersByRoot[r] = append(membersByRoot[r], id)
	}
	var groupRoots []string
	for r := range membersByRoot {
		groupRoots = append(groupRoots, r)
	}
	sort.Strings(groupRoots)

	generalLimitMinor := RoundBigQuoRem(
		new(big.Int).Mul(t1Big, big.NewInt(BaselLEXGeneralLimitBps)),
		big.NewInt(10_000),
		RoundDown,
	).Int64()
	gsibLimitMinor := RoundBigQuoRem(
		new(big.Int).Mul(t1Big, big.NewInt(BaselLEXGSIBToGSIBLimitBps)),
		big.NewInt(10_000),
		RoundDown,
	).Int64()

	var (
		groupReports    []LEXConnectedGroupReport
		largeExpCount   int
		breachCount     int
		totBreachExcess int64
	)

	for _, root := range groupRoots {
		mems := membersByRoot[root]
		sort.Strings(mems)

		var (
			grpGross  int64
			grpNet    int64
			hasGSIB   bool
			allExempt = true
		)
		attrs := make([]LEXMemberBreachAttribution, len(mems))
		for i, mid := range mems {
			st := nodes[mid]
			netMem := st.directPostCRM + st.crmSubstitutedIn
			grpGross += st.grossDirect
			grpNet += netMem
			if !st.spec.IsSovereignOrExempt {
				allExempt = false
				if st.spec.IsGSIB {
					hasGSIB = true
				}
			}
			attrs[i] = LEXMemberBreachAttribution{
				CounterpartyID:             mid,
				Name:                       st.spec.Name,
				IsGSIB:                     st.spec.IsGSIB,
				GrossDirectExposureMinor:   st.grossDirect,
				CRMTransferredOutMinor:     st.crmOut,
				DirectPostCRMMinor:         st.directPostCRM,
				CRMSubstitutedInboundMinor: st.crmSubstitutedIn,
				NetMemberExposureMinor:     netMem,
			}
		}

		expTimes10k := new(big.Int).Mul(big.NewInt(grpNet), big.NewInt(10_000))
		expBps := RoundBigQuoRem(expTimes10k, t1Big, mode).Int64()
		expPct := float64(grpNet) * 100.0 / float64(lev.Tier1CapitalMinor)
		isLarge := expTimes10k.Cmp(new(big.Int).Mul(t1Big, big.NewInt(BaselLEXReportingThresholdBps))) >= 0
		if isLarge && !allExempt {
			largeExpCount++
		}

		var limitBps, limitMinor, excessMinor int64
		var breached bool
		if !allExempt {
			if bankIsGSIB && hasGSIB {
				limitBps = BaselLEXGSIBToGSIBLimitBps
				limitMinor = gsibLimitMinor
			} else {
				limitBps = BaselLEXGeneralLimitBps
				limitMinor = generalLimitMinor
			}
			if expTimes10k.Cmp(new(big.Int).Mul(t1Big, big.NewInt(limitBps))) > 0 {
				breached = true
				if grpNet > limitMinor {
					excessMinor = grpNet - limitMinor
				} else {
					excessMinor = 1
				}
				breachCount++
				totBreachExcess += excessMinor
			}
		}

		// Compute member exposure shares and exact Hare-Niemeyer breach attribution summing to excessMinor.
		if grpNet > 0 {
			type remEntry struct {
				idx int
				rem *big.Int
			}
			var rems []remEntry
			var assignedSum int64
			grpNetBig := big.NewInt(grpNet)
			excessBig := big.NewInt(excessMinor)
			for i := range attrs {
				mNetBig := big.NewInt(attrs[i].NetMemberExposureMinor)
				attrs[i].ShareOfGroupBps = RoundBigQuoRem(
					new(big.Int).Mul(mNetBig, big.NewInt(10_000)),
					grpNetBig,
					mode,
				).Int64()
				if breached && excessMinor > 0 && attrs[i].NetMemberExposureMinor > 0 {
					num := new(big.Int).Mul(excessBig, mNetBig)
					q, r := new(big.Int).QuoRem(num, grpNetBig, new(big.Int))
					attrs[i].AttributedBreachAmountMinor = q.Int64()
					assignedSum += q.Int64()
					rems = append(rems, remEntry{idx: i, rem: r})
				}
			}
			leftover := excessMinor - assignedSum
			if leftover > 0 && len(rems) > 0 {
				sort.Slice(rems, func(i, j int) bool {
					if c := rems[i].rem.Cmp(rems[j].rem); c != 0 {
						return c > 0
					}
					return attrs[rems[i].idx].CounterpartyID < attrs[rems[j].idx].CounterpartyID
				})
				for k := int64(0); k < leftover; k++ {
					attrs[rems[int(k)%len(rems)].idx].AttributedBreachAmountMinor++
				}
			}
		}

		var reasons []string
		for rs := range reasonsByRoot[root] {
			reasons = append(reasons, rs)
		}
		sort.Strings(reasons)

		groupID := root
		if len(mems) > 1 {
			groupID = "GRP:" + root
		}
		groupReports = append(groupReports, LEXConnectedGroupReport{
			GroupID:                 groupID,
			MemberIDs:               mems,
			ConnectionReasons:       reasons,
			ContainsGSIB:            hasGSIB,
			ExemptFromLimit:         allExempt,
			GrossExposureMinor:      grpGross,
			NetExposurePostCRMMinor: grpNet,
			ExposureToTier1Bps:      expBps,
			ExposureToTier1Pct:      expPct,
			IsLargeExposure:         isLarge,
			ApplicableLimitBps:      limitBps,
			ApplicableLimitMinor:    limitMinor,
			LimitBreached:           breached,
			BreachExcessMinor:       excessMinor,
			MemberAttributions:      attrs,
		})
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "BASEL-LEV30-LEX|%s|t1=%d|tem=%d|lev=%d|req=%d|grps=%d|breach=%d|ex=%d",
		cur, lev.Tier1CapitalMinor, tem, levRatioBps, reqLevBps, len(groupReports), breachCount, totBreachExcess)

	return &BaselLevAndLexReport{
		ReportingCurrency:                cur,
		Tier1CapitalMinor:                lev.Tier1CapitalMinor,
		ReportingBankIsGSIB:              bankIsGSIB,
		OnBalanceSheetExposureMinor:      onBS,
		DerivativeExposureMinor:          derivExp,
		SFTExposureMinor:                 sftExp,
		OffBalanceSheetExposureMinor:     obsExp,
		TotalExposureMeasureMinor:        tem,
		LeverageRatioBps:                 levRatioBps,
		LeverageRatioPct:                 levRatioPct,
		MinimumLeverageRequirementBps:    BaselLEV30MinLeverageBps,
		GSIBLeverageBufferBps:            gsibBufferBps,
		TotalRequiredLeverageBps:         reqLevBps,
		MinimumLeverageCompliant:         minCompliant,
		LeverageBufferCompliant:          bufCompliant,
		Tier1LeverageSurplusDeficitMinor: surplusDeficit,
		ConnectedGroups:                  groupReports,
		LargeExposureCount:               largeExpCount,
		LimitBreachCount:                 breachCount,
		TotalBreachExcessMinor:           totBreachExcess,
		TotalCRMSubstitutedMinor:         totalCRMSubstituted,
		AllLargeExposuresCompliant:       breachCount == 0,
		AuditHashHex:                     hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 3. ISO 6166 ISIN Check-Digit Validation, ISO 20022 sese.023.001.11 &
//    sese.025.001.11 Atomic Securities DvP Settlement & pacs.010.001.05 FI Direct Debit
// ============================================================================

// ComputeISINCheckDigit computes the ISO 6166 Luhn mod-10 ("double-add-double") check digit ('0'..'9')
// for an 11-character ISIN prefix ([A-Z]{2}[A-Z0-9]{9}).
func ComputeISINCheckDigit(prefix11 string) (byte, error) {
	s := strings.ToUpper(strings.TrimSpace(prefix11))
	if len(s) != 11 {
		return 0, fmt.Errorf("%w: ISIN prefix %q must be 11 characters", ErrInvalidISIN, prefix11)
	}
	if s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return 0, fmt.Errorf("%w: ISIN country prefix %q must be 2 uppercase letters", ErrInvalidISIN, s[:2])
	}
	var digits []int
	for i := 0; i < 11; i++ {
		ch := s[i]
		if ch >= '0' && ch <= '9' {
			digits = append(digits, int(ch-'0'))
		} else if ch >= 'A' && ch <= 'Z' {
			v := 10 + int(ch-'A')
			digits = append(digits, v/10, v%10)
		} else {
			return 0, fmt.Errorf("%w: invalid character %q in ISIN prefix %q", ErrInvalidISIN, ch, prefix11)
		}
	}
	// Rightmost payload digit is adjacent to the check digit, so it receives weight 2, alternating 2, 1, 2, 1...
	sum := 0
	double := true
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if double {
			d *= 2
			if d >= 10 {
				d = d/10 + d%10
			}
		}
		sum += d
		double = !double
	}
	check := (10 - (sum % 10)) % 10
	return byte('0' + check), nil
}

// ValidateISIN validates a 12-character ISO 6166 International Securities Identification Number
// including country prefix, alphanumeric NSIN, and Luhn mod-10 check digit.
func ValidateISIN(isin string) error {
	s := strings.TrimSpace(isin)
	if len(s) != 12 {
		return fmt.Errorf("%w: %q must be 12 characters", ErrInvalidISIN, isin)
	}
	for i := 0; i < 12; i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			return fmt.Errorf("%w: %q must be uppercase ASCII", ErrInvalidISIN, isin)
		}
	}
	if s[11] < '0' || s[11] > '9' {
		return fmt.Errorf("%w: 12th character of %q must be a decimal check digit", ErrInvalidISIN, isin)
	}
	want, err := ComputeISINCheckDigit(s[:11])
	if err != nil {
		return err
	}
	if s[11] != want {
		return fmt.Errorf("%w: ISIN %q check digit %c != expected %c", ErrInvalidISIN, s, s[11], want)
	}
	return nil
}

// Sese023Document represents an ISO 20022 sese.023.001.11 SecuritiesSettlementTransactionInstructionV11 message.
type Sese023Document struct {
	Namespace                     string `json:"namespace,omitempty"`
	TransactionID                 string `json:"transaction_id"`
	CommonTradeID                 string `json:"common_trade_id,omitempty"`
	UETR                          string `json:"uetr,omitempty"`
	SecuritiesMovementType        string `json:"securities_movement_type"` // "DELI" (Deliver) or "RECE" (Receive)
	PaymentType                   string `json:"payment_type"`             // "APMT" (Against Payment / DvP) or "FREE"
	SecuritiesTxTypeCode          string `json:"securities_tx_type_code,omitempty"` // default "TRAD" (or "REPU", "RVPO", "COLI", "COLO")
	TradeDate                     string `json:"trade_date"`               // YYYY-MM-DD
	SettlementDate                string `json:"settlement_date"`          // YYYY-MM-DD (must be >= TradeDate)
	ISIN                          string `json:"isin"`                     // 12-char Luhn-validated ISO 6166 ISIN
	SecurityDescription           string `json:"security_description,omitempty"`
	QuantityType                  string `json:"quantity_type,omitempty"`  // "UNIT" (default) or "FAMT"
	QuantityUnits                 int64  `json:"quantity_units"`           // > 0 integer units / face-amount units
	AccountOwnerBIC               string `json:"account_owner_bic,omitempty"`
	SafekeepingAccountID          string `json:"safekeeping_account_id"`
	CashAccountIBAN               string `json:"cash_account_iban,omitempty"`
	CashAccountOtherID            string `json:"cash_account_other_id,omitempty"`
	DepositoryBIC                 string `json:"depository_bic"`
	DeliveringAgentBIC            string `json:"delivering_agent_bic"`
	DeliveringSafekeepingAccount  string `json:"delivering_safekeeping_account"`
	ReceivingAgentBIC             string `json:"receiving_agent_bic"`
	ReceivingSafekeepingAccount   string `json:"receiving_safekeeping_account"`
	SettlementCurrency            string `json:"settlement_currency,omitempty"`
	SettlementAmountMinor         int64  `json:"settlement_amount_minor,omitempty"`
	CreditDebitInd                string `json:"credit_debit_ind,omitempty"` // "CRDT" for DELI, "DBIT" for RECE
}

// Sese025Document represents an ISO 20022 sese.025.001.11 SecuritiesSettlementTransactionConfirmationV11 message.
type Sese025Document struct {
	Namespace                     string    `json:"namespace,omitempty"`
	AccountOwnerTxID              string    `json:"account_owner_tx_id"`
	AccountServicerTxID           string    `json:"account_servicer_tx_id"`
	MarketInfrastructureTxID      string    `json:"market_infrastructure_tx_id,omitempty"`
	CommonTradeID                 string    `json:"common_trade_id,omitempty"`
	UETR                          string    `json:"uetr,omitempty"`
	SecuritiesMovementType        string    `json:"securities_movement_type"` // "DELI" or "RECE"
	PaymentType                   string    `json:"payment_type"`             // "APMT" or "FREE"
	SecuritiesTxTypeCode          string    `json:"securities_tx_type_code,omitempty"`
	TradeDate                     string    `json:"trade_date"`
	EffectiveSettlementDate       string    `json:"effective_settlement_date"`
	EffectiveSettlementTime       time.Time `json:"effective_settlement_time,omitempty"`
	ISIN                          string    `json:"isin"`
	SecurityDescription           string    `json:"security_description,omitempty"`
	QuantityType                  string    `json:"quantity_type,omitempty"` // "UNIT" or "FAMT"
	SettledQuantityUnits          int64     `json:"settled_quantity_units"`
	AccountOwnerBIC               string    `json:"account_owner_bic,omitempty"`
	SafekeepingAccountID          string    `json:"safekeeping_account_id"`
	CashAccountIBAN               string    `json:"cash_account_iban,omitempty"`
	CashAccountOtherID            string    `json:"cash_account_other_id,omitempty"`
	DepositoryBIC                 string    `json:"depository_bic"`
	DeliveringAgentBIC            string    `json:"delivering_agent_bic"`
	DeliveringSafekeepingAccount  string    `json:"delivering_safekeeping_account"`
	ReceivingAgentBIC             string    `json:"receiving_agent_bic"`
	ReceivingSafekeepingAccount   string    `json:"receiving_safekeeping_account"`
	SettlementCurrency            string    `json:"settlement_currency,omitempty"`
	SettledAmountMinor            int64     `json:"settled_amount_minor,omitempty"`
	CreditDebitInd                string    `json:"credit_debit_ind,omitempty"`
}

type xmlSese023Envelope struct {
	XMLName            xml.Name       `xml:"Document"`
	Xmlns              string         `xml:"xmlns,attr"`
	SctiesSttlmTxInstr xmlSese023Body `xml:"SctiesSttlmTxInstr"`
}

type xmlSese023Body struct {
	TxId                  string               `xml:"TxId"`
	SttlmTpAndAddtlParams xmlSeseSttlmTp       `xml:"SttlmTpAndAddtlParams"`
	TrdDtls               xmlSese023TrdDtls    `xml:"TrdDtls"`
	FinInstrmId           xmlSeseFinInstrmID   `xml:"FinInstrmId"`
	QtyAndAcctDtls        xmlSese023QtyAndAcct `xml:"QtyAndAcctDtls"`
	SttlmParams           xmlSeseSttlmParams   `xml:"SttlmParams"`
	DlvrngSttlmPties      xmlSeseSttlmParties  `xml:"DlvrngSttlmPties"`
	RcvgSttlmPties        xmlSeseSttlmParties  `xml:"RcvgSttlmPties"`
	SttlmAmt              *xmlSeseAmtBlock     `xml:"SttlmAmt,omitempty"`
}

type xmlSese025Envelope struct {
	XMLName           xml.Name       `xml:"Document"`
	Xmlns             string         `xml:"xmlns,attr"`
	SctiesSttlmTxConf xmlSese025Body `xml:"SctiesSttlmTxConf"`
}

type xmlSese025Body struct {
	TxIdDtls         xmlSese025TxIDDtls   `xml:"TxIdDtls"`
	AddtlParams      *xmlSese025Addtl     `xml:"AddtlParams,omitempty"`
	TrdDtls          xmlSese025TrdDtls    `xml:"TrdDtls"`
	FinInstrmId      xmlSeseFinInstrmID   `xml:"FinInstrmId"`
	QtyAndAcctDtls   xmlSese025QtyAndAcct `xml:"QtyAndAcctDtls"`
	SttlmParams      xmlSeseSttlmParams   `xml:"SttlmParams"`
	DlvrngSttlmPties xmlSeseSttlmParties  `xml:"DlvrngSttlmPties"`
	RcvgSttlmPties   xmlSeseSttlmParties  `xml:"RcvgSttlmPties"`
	SttldAmt         *xmlSeseAmtBlock     `xml:"SttldAmt,omitempty"`
}

type xmlSeseSttlmTp struct {
	SctiesMvmntTp string `xml:"SctiesMvmntTp"`
	Pmt           string `xml:"Pmt"`
	CmonId        string `xml:"CmonId,omitempty"`
	UETR          string `xml:"UETR,omitempty"`
}

type xmlSese025TxIDDtls struct {
	AcctOwnrTxId     string `xml:"AcctOwnrTxId"`
	AcctSvcrTxId     string `xml:"AcctSvcrTxId"`
	MktInfrstrctrTxId string `xml:"MktInfrstrctrTxId,omitempty"`
	SctiesMvmntTp    string `xml:"SctiesMvmntTp"`
	Pmt              string `xml:"Pmt"`
}

type xmlSese025Addtl struct {
	CmonId string `xml:"CmonId,omitempty"`
	UETR   string `xml:"UETR,omitempty"`
}

type xmlSeseDateOnly struct {
	Dt string `xml:"Dt"`
}

type xmlSeseDateWrap struct {
	Dt     *xmlSeseDateOnly `xml:"Dt,omitempty"`
	DtTm   string           `xml:"DtTm,omitempty"`
}

type xmlSese023TrdDtls struct {
	TrdDt   xmlSeseDateWrap `xml:"TrdDt"`
	SttlmDt xmlSeseDateWrap `xml:"SttlmDt"`
}

type xmlSese025TrdDtls struct {
	TrdDt        xmlSeseDateWrap `xml:"TrdDt"`
	EfctvSttlmDt xmlSeseDateWrap `xml:"EfctvSttlmDt"`
}

type xmlSeseFinInstrmID struct {
	ISIN string `xml:"ISIN"`
	Desc string `xml:"Desc,omitempty"`
}

type xmlSeseQtyChoice struct {
	Unit    string `xml:"Unit,omitempty"`
	FaceAmt string `xml:"FaceAmt,omitempty"`
}

type xmlSeseQtyWrap struct {
	Qty xmlSeseQtyChoice `xml:"Qty"`
}

type xmlSeseBICParty struct {
	Id xmlSeseBICID `xml:"Id"`
}

type xmlSeseBICID struct {
	BICFI string `xml:"BICFI"`
}

type xmlSeseSfkpgAcct struct {
	Id string `xml:"Id"`
}

type xmlSeseCshAcct struct {
	IBAN string           `xml:"IBAN,omitempty"`
	Othr *xmlPacsAcctOthr `xml:"Othr,omitempty"`
}

type xmlSese023QtyAndAcct struct {
	SttlmQty  xmlSeseQtyWrap    `xml:"SttlmQty"`
	AcctOwnr  *xmlSeseBICParty  `xml:"AcctOwnr,omitempty"`
	SfkpgAcct xmlSeseSfkpgAcct  `xml:"SfkpgAcct"`
	CshAcct   *xmlSeseCshAcct   `xml:"CshAcct,omitempty"`
}

type xmlSese025QtyAndAcct struct {
	SttldQty  xmlSeseQtyWrap   `xml:"SttldQty"`
	AcctOwnr  *xmlSeseBICParty `xml:"AcctOwnr,omitempty"`
	SfkpgAcct xmlSeseSfkpgAcct `xml:"SfkpgAcct"`
	CshAcct   *xmlSeseCshAcct  `xml:"CshAcct,omitempty"`
}

type xmlSeseCode struct {
	Cd string `xml:"Cd"`
}

type xmlSeseSttlmParams struct {
	SctiesTxTp xmlSeseCode `xml:"SctiesTxTp"`
}

type xmlSeseParty1 struct {
	Id        xmlSeseBICID     `xml:"Id"`
	SfkpgAcct xmlSeseSfkpgAcct `xml:"SfkpgAcct"`
}

type xmlSeseSttlmParties struct {
	Dpstry xmlSeseBICParty `xml:"Dpstry"`
	Pty1   xmlSeseParty1   `xml:"Pty1"`
}

type xmlSeseAmtBlock struct {
	Amt       xmlActiveCurrencyAndAmt `xml:"Amt"`
	CdtDbtInd string                  `xml:"CdtDbtInd"`
}

func validateSeseCommonFields(
	movType, pmtType, txTypeCd, trdDt, sttlmDt, isin, qtyType string,
	qtyUnits int64,
	acctOwnerBIC, sfkpgAcct, cshIBAN, cshOther string,
	dpstryBIC, dlvrBIC, dlvrSfkpg, rcvBIC, rcvSfkpg string,
	ccy string, amtMinor int64, cdtDbt, uetr string,
	errSentinel error,
) (
	normMov, normPmt, normTxTp, normTrd, normSttlm, normISIN, normQtyTp, normCshIBAN, normCshOther, normCcy, normInd string,
	err error,
) {
	normMov = strings.ToUpper(strings.TrimSpace(movType))
	if normMov != "DELI" && normMov != "RECE" {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: SctiesMvmntTp %q must be DELI or RECE", errSentinel, movType)
	}
	normPmt = strings.ToUpper(strings.TrimSpace(pmtType))
	if normPmt != "APMT" && normPmt != "FREE" {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: Pmt %q must be APMT or FREE", errSentinel, pmtType)
	}
	normTxTp = strings.ToUpper(strings.TrimSpace(txTypeCd))
	if normTxTp == "" {
		normTxTp = "TRAD"
	}
	normTrd, err = parseISODateStrict(trdDt, "TrdDt")
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: %v", errSentinel, err)
	}
	normSttlm, err = parseISODateStrict(sttlmDt, "SttlmDt")
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: %v", errSentinel, err)
	}
	if normSttlm < normTrd {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: settlement_date %s precedes trade_date %s", errSentinel, normSttlm, normTrd)
	}

	normISIN = strings.TrimSpace(isin)
	if err := ValidateISIN(normISIN); err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: %w", errSentinel, err)
	}
	if qtyUnits <= 0 {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: quantity_units (%d) must be > 0", errSentinel, qtyUnits)
	}
	normQtyTp = strings.ToUpper(strings.TrimSpace(qtyType))
	if normQtyTp == "" {
		normQtyTp = "UNIT"
	}
	if normQtyTp != "UNIT" && normQtyTp != "FAMT" {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: unsupported quantity_type %q", errSentinel, qtyType)
	}

	if strings.TrimSpace(acctOwnerBIC) != "" {
		if err := ValidateBICFI(strings.TrimSpace(acctOwnerBIC)); err != nil {
			return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: AcctOwnr.BICFI: %w", errSentinel, err)
		}
	}
	if strings.TrimSpace(sfkpgAcct) == "" {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: missing SfkpgAcct.Id", errSentinel)
	}

	ib := strings.TrimSpace(cshIBAN)
	ot := strings.TrimSpace(cshOther)
	if ib != "" && ot != "" {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: CshAcct cannot specify both IBAN and Othr/Id", errSentinel)
	}
	if ib != "" {
		normCshIBAN, err = normalizeIBANElectronic(ib)
		if err != nil {
			return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: CshAcct.IBAN: %w", errSentinel, err)
		}
	} else {
		normCshOther = ot
	}

	for _, pair := range []struct {
		name, bic string
	}{
		{"Dpstry.BICFI", dpstryBIC},
		{"DlvrngSttlmPties.Pty1.BICFI", dlvrBIC},
		{"RcvgSttlmPties.Pty1.BICFI", rcvBIC},
	} {
		if err := ValidateBICFI(strings.TrimSpace(pair.bic)); err != nil {
			return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: %s: %w", errSentinel, pair.name, err)
		}
	}
	if strings.TrimSpace(dlvrSfkpg) == "" || strings.TrimSpace(rcvSfkpg) == "" {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: delivering and receiving safekeeping accounts are required", errSentinel)
	}
	if strings.TrimSpace(dlvrSfkpg) == strings.TrimSpace(rcvSfkpg) {
		return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: delivering and receiving safekeeping accounts (%q) must be distinct", errSentinel, dlvrSfkpg)
	}

	if strings.TrimSpace(uetr) != "" {
		if err := ValidateUETR(strings.TrimSpace(uetr)); err != nil {
			return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: UETR: %w", errSentinel, err)
		}
	}

	if normPmt == "APMT" {
		normCcy = strings.ToUpper(strings.TrimSpace(ccy))
		if _, err := CurrencyScale(normCcy); err != nil {
			return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: settlement_currency: %w", errSentinel, err)
		}
		if amtMinor <= 0 {
			return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: APMT requires settlement_amount_minor > 0", errSentinel)
		}
		expectedInd := "CRDT"
		if normMov == "RECE" {
			expectedInd = "DBIT"
		}
		normInd = strings.ToUpper(strings.TrimSpace(cdtDbt))
		if normInd == "" {
			normInd = expectedInd
		} else if normInd != expectedInd {
			return "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("%w: SctiesMvmntTp=%s requires CdtDbtInd=%s, got %q", errSentinel, normMov, expectedInd, cdtDbt)
		}
	}
	return normMov, normPmt, normTxTp, normTrd, normSttlm, normISIN, normQtyTp, normCshIBAN, normCshOther, normCcy, normInd, nil
}

// EncodeISO20022Sese023 validates and encodes a Sese023Document into canonical ISO 20022 sese.023.001.11 XML.
func EncodeISO20022Sese023(doc Sese023Document) ([]byte, error) {
	txID := strings.TrimSpace(doc.TransactionID)
	if txID == "" {
		return nil, fmt.Errorf("%w: missing transaction_id", ErrInvalidSese023)
	}
	mov, pmt, txTp, trdDt, sttlmDt, isin, qtyTp, cshIBAN, cshOther, ccy, ind, err := validateSeseCommonFields(
		doc.SecuritiesMovementType, doc.PaymentType, doc.SecuritiesTxTypeCode,
		doc.TradeDate, doc.SettlementDate, doc.ISIN, doc.QuantityType, doc.QuantityUnits,
		doc.AccountOwnerBIC, doc.SafekeepingAccountID, doc.CashAccountIBAN, doc.CashAccountOtherID,
		doc.DepositoryBIC, doc.DeliveringAgentBIC, doc.DeliveringSafekeepingAccount,
		doc.ReceivingAgentBIC, doc.ReceivingSafekeepingAccount,
		doc.SettlementCurrency, doc.SettlementAmountMinor, doc.CreditDebitInd, doc.UETR,
		ErrInvalidSese023,
	)
	if err != nil {
		return nil, err
	}

	var qtyChoice xmlSeseQtyChoice
	if qtyTp == "FAMT" {
		qtyChoice.FaceAmt = strconv.FormatInt(doc.QuantityUnits, 10)
	} else {
		qtyChoice.Unit = strconv.FormatInt(doc.QuantityUnits, 10)
	}

	var acctOwnr *xmlSeseBICParty
	if b := strings.TrimSpace(doc.AccountOwnerBIC); b != "" {
		acctOwnr = &xmlSeseBICParty{Id: xmlSeseBICID{BICFI: b}}
	}
	var cshAcct *xmlSeseCshAcct
	if cshIBAN != "" {
		cshAcct = &xmlSeseCshAcct{IBAN: cshIBAN}
	} else if cshOther != "" {
		cshAcct = &xmlSeseCshAcct{Othr: &xmlPacsAcctOthr{Id: cshOther}}
	}

	var sttlmAmt *xmlSeseAmtBlock
	if pmt == "APMT" {
		amtStr, err := FormatMinorAmount(doc.SettlementAmountMinor, ccy)
		if err != nil {
			return nil, err
		}
		sttlmAmt = &xmlSeseAmtBlock{
			Amt:       xmlActiveCurrencyAndAmt{Ccy: ccy, Value: amtStr},
			CdtDbtInd: ind,
		}
	}

	env := xmlSese023Envelope{
		Xmlns: ISO20022Sese023Namespace,
		SctiesSttlmTxInstr: xmlSese023Body{
			TxId: txID,
			SttlmTpAndAddtlParams: xmlSeseSttlmTp{
				SctiesMvmntTp: mov,
				Pmt:           pmt,
				CmonId:        strings.TrimSpace(doc.CommonTradeID),
				UETR:          strings.TrimSpace(doc.UETR),
			},
			TrdDtls: xmlSese023TrdDtls{
				TrdDt:   xmlSeseDateWrap{Dt: &xmlSeseDateOnly{Dt: trdDt}},
				SttlmDt: xmlSeseDateWrap{Dt: &xmlSeseDateOnly{Dt: sttlmDt}},
			},
			FinInstrmId: xmlSeseFinInstrmID{
				ISIN: isin,
				Desc: strings.TrimSpace(doc.SecurityDescription),
			},
			QtyAndAcctDtls: xmlSese023QtyAndAcct{
				SttlmQty:  xmlSeseQtyWrap{Qty: qtyChoice},
				AcctOwnr:  acctOwnr,
				SfkpgAcct: xmlSeseSfkpgAcct{Id: strings.TrimSpace(doc.SafekeepingAccountID)},
				CshAcct:   cshAcct,
			},
			SttlmParams: xmlSeseSttlmParams{
				SctiesTxTp: xmlSeseCode{Cd: txTp},
			},
			DlvrngSttlmPties: xmlSeseSttlmParties{
				Dpstry: xmlSeseBICParty{Id: xmlSeseBICID{BICFI: strings.TrimSpace(doc.DepositoryBIC)}},
				Pty1: xmlSeseParty1{
					Id:        xmlSeseBICID{BICFI: strings.TrimSpace(doc.DeliveringAgentBIC)},
					SfkpgAcct: xmlSeseSfkpgAcct{Id: strings.TrimSpace(doc.DeliveringSafekeepingAccount)},
				},
			},
			RcvgSttlmPties: xmlSeseSttlmParties{
				Dpstry: xmlSeseBICParty{Id: xmlSeseBICID{BICFI: strings.TrimSpace(doc.DepositoryBIC)}},
				Pty1: xmlSeseParty1{
					Id:        xmlSeseBICID{BICFI: strings.TrimSpace(doc.ReceivingAgentBIC)},
					SfkpgAcct: xmlSeseSfkpgAcct{Id: strings.TrimSpace(doc.ReceivingSafekeepingAccount)},
				},
			},
			SttlmAmt: sttlmAmt,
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

// ParseISO20022Sese023 parses and strictly validates an ISO 20022 sese.023.001.11 XML instruction.
func ParseISO20022Sese023(xmlBytes []byte) (*Sese023Document, error) {
	var env xmlSese023Envelope
	if err := xml.Unmarshal(xmlBytes, &env); err != nil {
		return nil, fmt.Errorf("%w: xml decode error: %v", ErrInvalidSese023, err)
	}
	if env.XMLName.Local != "Document" || env.XMLName.Space != ISO20022Sese023Namespace {
		return nil, fmt.Errorf("%w: unexpected XML namespace %q (expected %q)", ErrInvalidSese023, env.XMLName.Space, ISO20022Sese023Namespace)
	}

	b := env.SctiesSttlmTxInstr
	txID := strings.TrimSpace(b.TxId)
	if txID == "" {
		return nil, fmt.Errorf("%w: missing TxId", ErrInvalidSese023)
	}

	trdRaw := extractSeseDateString(b.TrdDtls.TrdDt)
	sttlmRaw := extractSeseDateString(b.TrdDtls.SttlmDt)

	qtyUnits, qtyTp, err := parseSeseQty(b.QtyAndAcctDtls.SttlmQty.Qty, ErrInvalidSese023)
	if err != nil {
		return nil, err
	}

	var acctOwnrBIC, cshIBAN, cshOther string
	if b.QtyAndAcctDtls.AcctOwnr != nil {
		acctOwnrBIC = strings.TrimSpace(b.QtyAndAcctDtls.AcctOwnr.Id.BICFI)
	}
	if b.QtyAndAcctDtls.CshAcct != nil {
		cshIBAN = strings.TrimSpace(b.QtyAndAcctDtls.CshAcct.IBAN)
		if b.QtyAndAcctDtls.CshAcct.Othr != nil {
			cshOther = strings.TrimSpace(b.QtyAndAcctDtls.CshAcct.Othr.Id)
		}
	}

	var ccy, cdtDbt string
	var amtMinor int64
	if b.SttlmAmt != nil {
		ccy = strings.ToUpper(strings.TrimSpace(b.SttlmAmt.Amt.Ccy))
		amtMinor, err = parseStrictMinorAmountExactScale(b.SttlmAmt.Amt.Value, ccy, "SttlmAmt.Amt")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSese023, err)
		}
		cdtDbt = strings.TrimSpace(b.SttlmAmt.CdtDbtInd)
	}

	dlvrDpstry := strings.TrimSpace(b.DlvrngSttlmPties.Dpstry.Id.BICFI)
	rcvDpstry := strings.TrimSpace(b.RcvgSttlmPties.Dpstry.Id.BICFI)
	if dlvrDpstry != "" && rcvDpstry != "" && dlvrDpstry != rcvDpstry {
		return nil, fmt.Errorf("%w: delivering depository %q != receiving depository %q", ErrInvalidSese023, dlvrDpstry, rcvDpstry)
	}
	dpstry := dlvrDpstry
	if dpstry == "" {
		dpstry = rcvDpstry
	}

	mov, pmt, txTp, trdDt, sttlmDt, isin, normQtyTp, normCshIBAN, normCshOther, normCcy, normInd, err := validateSeseCommonFields(
		b.SttlmTpAndAddtlParams.SctiesMvmntTp, b.SttlmTpAndAddtlParams.Pmt, b.SttlmParams.SctiesTxTp.Cd,
		trdRaw, sttlmRaw, b.FinInstrmId.ISIN, qtyTp, qtyUnits,
		acctOwnrBIC, b.QtyAndAcctDtls.SfkpgAcct.Id, cshIBAN, cshOther,
		dpstry, b.DlvrngSttlmPties.Pty1.Id.BICFI, b.DlvrngSttlmPties.Pty1.SfkpgAcct.Id,
		b.RcvgSttlmPties.Pty1.Id.BICFI, b.RcvgSttlmPties.Pty1.SfkpgAcct.Id,
		ccy, amtMinor, cdtDbt, b.SttlmTpAndAddtlParams.UETR,
		ErrInvalidSese023,
	)
	if err != nil {
		return nil, err
	}

	return &Sese023Document{
		Namespace:                    ISO20022Sese023Namespace,
		TransactionID:                txID,
		CommonTradeID:                strings.TrimSpace(b.SttlmTpAndAddtlParams.CmonId),
		UETR:                         strings.TrimSpace(b.SttlmTpAndAddtlParams.UETR),
		SecuritiesMovementType:       mov,
		PaymentType:                  pmt,
		SecuritiesTxTypeCode:         txTp,
		TradeDate:                    trdDt,
		SettlementDate:               sttlmDt,
		ISIN:                         isin,
		SecurityDescription:          strings.TrimSpace(b.FinInstrmId.Desc),
		QuantityType:                 normQtyTp,
		QuantityUnits:                qtyUnits,
		AccountOwnerBIC:              acctOwnrBIC,
		SafekeepingAccountID:         strings.TrimSpace(b.QtyAndAcctDtls.SfkpgAcct.Id),
		CashAccountIBAN:              normCshIBAN,
		CashAccountOtherID:           normCshOther,
		DepositoryBIC:                dpstry,
		DeliveringAgentBIC:           strings.TrimSpace(b.DlvrngSttlmPties.Pty1.Id.BICFI),
		DeliveringSafekeepingAccount: strings.TrimSpace(b.DlvrngSttlmPties.Pty1.SfkpgAcct.Id),
		ReceivingAgentBIC:            strings.TrimSpace(b.RcvgSttlmPties.Pty1.Id.BICFI),
		ReceivingSafekeepingAccount:  strings.TrimSpace(b.RcvgSttlmPties.Pty1.SfkpgAcct.Id),
		SettlementCurrency:           normCcy,
		SettlementAmountMinor:        amtMinor,
		CreditDebitInd:               normInd,
	}, nil
}

// EncodeISO20022Sese025 validates and encodes a Sese025Document into canonical ISO 20022 sese.025.001.11 XML.
func EncodeISO20022Sese025(doc Sese025Document) ([]byte, error) {
	ownrTxID := strings.TrimSpace(doc.AccountOwnerTxID)
	svcrTxID := strings.TrimSpace(doc.AccountServicerTxID)
	if ownrTxID == "" || svcrTxID == "" {
		return nil, fmt.Errorf("%w: AccountOwnerTxID and AccountServicerTxID are required", ErrInvalidSese025)
	}
	effDtStr := strings.TrimSpace(doc.EffectiveSettlementDate)
	if effDtStr == "" && !doc.EffectiveSettlementTime.IsZero() {
		effDtStr = doc.EffectiveSettlementTime.UTC().Format("2006-01-02")
	}

	mov, pmt, txTp, trdDt, sttlmDt, isin, qtyTp, cshIBAN, cshOther, ccy, ind, err := validateSeseCommonFields(
		doc.SecuritiesMovementType, doc.PaymentType, doc.SecuritiesTxTypeCode,
		doc.TradeDate, effDtStr, doc.ISIN, doc.QuantityType, doc.SettledQuantityUnits,
		doc.AccountOwnerBIC, doc.SafekeepingAccountID, doc.CashAccountIBAN, doc.CashAccountOtherID,
		doc.DepositoryBIC, doc.DeliveringAgentBIC, doc.DeliveringSafekeepingAccount,
		doc.ReceivingAgentBIC, doc.ReceivingSafekeepingAccount,
		doc.SettlementCurrency, doc.SettledAmountMinor, doc.CreditDebitInd, doc.UETR,
		ErrInvalidSese025,
	)
	if err != nil {
		return nil, err
	}

	var qtyChoice xmlSeseQtyChoice
	if qtyTp == "FAMT" {
		qtyChoice.FaceAmt = strconv.FormatInt(doc.SettledQuantityUnits, 10)
	} else {
		qtyChoice.Unit = strconv.FormatInt(doc.SettledQuantityUnits, 10)
	}

	var acctOwnr *xmlSeseBICParty
	if b := strings.TrimSpace(doc.AccountOwnerBIC); b != "" {
		acctOwnr = &xmlSeseBICParty{Id: xmlSeseBICID{BICFI: b}}
	}
	var cshAcct *xmlSeseCshAcct
	if cshIBAN != "" {
		cshAcct = &xmlSeseCshAcct{IBAN: cshIBAN}
	} else if cshOther != "" {
		cshAcct = &xmlSeseCshAcct{Othr: &xmlPacsAcctOthr{Id: cshOther}}
	}

	var sttldAmt *xmlSeseAmtBlock
	if pmt == "APMT" {
		amtStr, err := FormatMinorAmount(doc.SettledAmountMinor, ccy)
		if err != nil {
			return nil, err
		}
		sttldAmt = &xmlSeseAmtBlock{
			Amt:       xmlActiveCurrencyAndAmt{Ccy: ccy, Value: amtStr},
			CdtDbtInd: ind,
		}
	}

	effWrap := xmlSeseDateWrap{Dt: &xmlSeseDateOnly{Dt: sttlmDt}}
	if !doc.EffectiveSettlementTime.IsZero() {
		effWrap = xmlSeseDateWrap{DtTm: formatRFC3339UTC(doc.EffectiveSettlementTime)}
	}

	var addtl *xmlSese025Addtl
	if strings.TrimSpace(doc.CommonTradeID) != "" || strings.TrimSpace(doc.UETR) != "" {
		addtl = &xmlSese025Addtl{
			CmonId: strings.TrimSpace(doc.CommonTradeID),
			UETR:   strings.TrimSpace(doc.UETR),
		}
	}

	env := xmlSese025Envelope{
		Xmlns: ISO20022Sese025Namespace,
		SctiesSttlmTxConf: xmlSese025Body{
			TxIdDtls: xmlSese025TxIDDtls{
				AcctOwnrTxId:      ownrTxID,
				AcctSvcrTxId:      svcrTxID,
				MktInfrstrctrTxId: strings.TrimSpace(doc.MarketInfrastructureTxID),
				SctiesMvmntTp:     mov,
				Pmt:               pmt,
			},
			AddtlParams: addtl,
			TrdDtls: xmlSese025TrdDtls{
				TrdDt:        xmlSeseDateWrap{Dt: &xmlSeseDateOnly{Dt: trdDt}},
				EfctvSttlmDt: effWrap,
			},
			FinInstrmId: xmlSeseFinInstrmID{
				ISIN: isin,
				Desc: strings.TrimSpace(doc.SecurityDescription),
			},
			QtyAndAcctDtls: xmlSese025QtyAndAcct{
				SttldQty:  xmlSeseQtyWrap{Qty: qtyChoice},
				AcctOwnr:  acctOwnr,
				SfkpgAcct: xmlSeseSfkpgAcct{Id: strings.TrimSpace(doc.SafekeepingAccountID)},
				CshAcct:   cshAcct,
			},
			SttlmParams: xmlSeseSttlmParams{
				SctiesTxTp: xmlSeseCode{Cd: txTp},
			},
			DlvrngSttlmPties: xmlSeseSttlmParties{
				Dpstry: xmlSeseBICParty{Id: xmlSeseBICID{BICFI: strings.TrimSpace(doc.DepositoryBIC)}},
				Pty1: xmlSeseParty1{
					Id:        xmlSeseBICID{BICFI: strings.TrimSpace(doc.DeliveringAgentBIC)},
					SfkpgAcct: xmlSeseSfkpgAcct{Id: strings.TrimSpace(doc.DeliveringSafekeepingAccount)},
				},
			},
			RcvgSttlmPties: xmlSeseSttlmParties{
				Dpstry: xmlSeseBICParty{Id: xmlSeseBICID{BICFI: strings.TrimSpace(doc.DepositoryBIC)}},
				Pty1: xmlSeseParty1{
					Id:        xmlSeseBICID{BICFI: strings.TrimSpace(doc.ReceivingAgentBIC)},
					SfkpgAcct: xmlSeseSfkpgAcct{Id: strings.TrimSpace(doc.ReceivingSafekeepingAccount)},
				},
			},
			SttldAmt: sttldAmt,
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

// ParseISO20022Sese025 parses and strictly validates an ISO 20022 sese.025.001.11 XML settlement confirmation.
func ParseISO20022Sese025(xmlBytes []byte) (*Sese025Document, error) {
	var env xmlSese025Envelope
	if err := xml.Unmarshal(xmlBytes, &env); err != nil {
		return nil, fmt.Errorf("%w: xml decode error: %v", ErrInvalidSese025, err)
	}
	if env.XMLName.Local != "Document" || env.XMLName.Space != ISO20022Sese025Namespace {
		return nil, fmt.Errorf("%w: unexpected XML namespace %q (expected %q)", ErrInvalidSese025, env.XMLName.Space, ISO20022Sese025Namespace)
	}

	b := env.SctiesSttlmTxConf
	ownrTxID := strings.TrimSpace(b.TxIdDtls.AcctOwnrTxId)
	svcrTxID := strings.TrimSpace(b.TxIdDtls.AcctSvcrTxId)
	if ownrTxID == "" || svcrTxID == "" {
		return nil, fmt.Errorf("%w: missing AcctOwnrTxId or AcctSvcrTxId", ErrInvalidSese025)
	}

	trdRaw := extractSeseDateString(b.TrdDtls.TrdDt)
	var effDtRaw string
	var effTm time.Time
	var err error
	if strings.TrimSpace(b.TrdDtls.EfctvSttlmDt.DtTm) != "" {
		effTm, err = parseRFC3339Strict(b.TrdDtls.EfctvSttlmDt.DtTm, "EfctvSttlmDt.DtTm")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSese025, err)
		}
		effDtRaw = effTm.UTC().Format("2006-01-02")
	} else {
		effDtRaw = extractSeseDateString(b.TrdDtls.EfctvSttlmDt)
	}

	qtyUnits, qtyTp, err := parseSeseQty(b.QtyAndAcctDtls.SttldQty.Qty, ErrInvalidSese025)
	if err != nil {
		return nil, err
	}

	var acctOwnrBIC, cshIBAN, cshOther, cmonID, uetr string
	if b.QtyAndAcctDtls.AcctOwnr != nil {
		acctOwnrBIC = strings.TrimSpace(b.QtyAndAcctDtls.AcctOwnr.Id.BICFI)
	}
	if b.QtyAndAcctDtls.CshAcct != nil {
		cshIBAN = strings.TrimSpace(b.QtyAndAcctDtls.CshAcct.IBAN)
		if b.QtyAndAcctDtls.CshAcct.Othr != nil {
			cshOther = strings.TrimSpace(b.QtyAndAcctDtls.CshAcct.Othr.Id)
		}
	}
	if b.AddtlParams != nil {
		cmonID = strings.TrimSpace(b.AddtlParams.CmonId)
		uetr = strings.TrimSpace(b.AddtlParams.UETR)
	}

	var ccy, cdtDbt string
	var amtMinor int64
	if b.SttldAmt != nil {
		ccy = strings.ToUpper(strings.TrimSpace(b.SttldAmt.Amt.Ccy))
		amtMinor, err = parseStrictMinorAmountExactScale(b.SttldAmt.Amt.Value, ccy, "SttldAmt.Amt")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSese025, err)
		}
		cdtDbt = strings.TrimSpace(b.SttldAmt.CdtDbtInd)
	}

	dlvrDpstry := strings.TrimSpace(b.DlvrngSttlmPties.Dpstry.Id.BICFI)
	rcvDpstry := strings.TrimSpace(b.RcvgSttlmPties.Dpstry.Id.BICFI)
	if dlvrDpstry != "" && rcvDpstry != "" && dlvrDpstry != rcvDpstry {
		return nil, fmt.Errorf("%w: delivering depository %q != receiving depository %q", ErrInvalidSese025, dlvrDpstry, rcvDpstry)
	}
	dpstry := dlvrDpstry
	if dpstry == "" {
		dpstry = rcvDpstry
	}

	mov, pmt, txTp, trdDt, sttlmDt, isin, normQtyTp, normCshIBAN, normCshOther, normCcy, normInd, err := validateSeseCommonFields(
		b.TxIdDtls.SctiesMvmntTp, b.TxIdDtls.Pmt, b.SttlmParams.SctiesTxTp.Cd,
		trdRaw, effDtRaw, b.FinInstrmId.ISIN, qtyTp, qtyUnits,
		acctOwnrBIC, b.QtyAndAcctDtls.SfkpgAcct.Id, cshIBAN, cshOther,
		dpstry, b.DlvrngSttlmPties.Pty1.Id.BICFI, b.DlvrngSttlmPties.Pty1.SfkpgAcct.Id,
		b.RcvgSttlmPties.Pty1.Id.BICFI, b.RcvgSttlmPties.Pty1.SfkpgAcct.Id,
		ccy, amtMinor, cdtDbt, uetr,
		ErrInvalidSese025,
	)
	if err != nil {
		return nil, err
	}

	return &Sese025Document{
		Namespace:                    ISO20022Sese025Namespace,
		AccountOwnerTxID:             ownrTxID,
		AccountServicerTxID:          svcrTxID,
		MarketInfrastructureTxID:     strings.TrimSpace(b.TxIdDtls.MktInfrstrctrTxId),
		CommonTradeID:                cmonID,
		UETR:                         uetr,
		SecuritiesMovementType:       mov,
		PaymentType:                  pmt,
		SecuritiesTxTypeCode:         txTp,
		TradeDate:                    trdDt,
		EffectiveSettlementDate:      sttlmDt,
		EffectiveSettlementTime:      effTm,
		ISIN:                         isin,
		SecurityDescription:          strings.TrimSpace(b.FinInstrmId.Desc),
		QuantityType:                 normQtyTp,
		SettledQuantityUnits:         qtyUnits,
		AccountOwnerBIC:              acctOwnrBIC,
		SafekeepingAccountID:         strings.TrimSpace(b.QtyAndAcctDtls.SfkpgAcct.Id),
		CashAccountIBAN:              normCshIBAN,
		CashAccountOtherID:           normCshOther,
		DepositoryBIC:                dpstry,
		DeliveringAgentBIC:           strings.TrimSpace(b.DlvrngSttlmPties.Pty1.Id.BICFI),
		DeliveringSafekeepingAccount: strings.TrimSpace(b.DlvrngSttlmPties.Pty1.SfkpgAcct.Id),
		ReceivingAgentBIC:            strings.TrimSpace(b.RcvgSttlmPties.Pty1.Id.BICFI),
		ReceivingSafekeepingAccount:  strings.TrimSpace(b.RcvgSttlmPties.Pty1.SfkpgAcct.Id),
		SettlementCurrency:           normCcy,
		SettledAmountMinor:           amtMinor,
		CreditDebitInd:               normInd,
	}, nil
}

func extractSeseDateString(w xmlSeseDateWrap) string {
	if w.Dt != nil && strings.TrimSpace(w.Dt.Dt) != "" {
		return strings.TrimSpace(w.Dt.Dt)
	}
	if len(strings.TrimSpace(w.DtTm)) >= 10 {
		return strings.TrimSpace(w.DtTm)[:10]
	}
	return ""
}

func parseSeseQty(q xmlSeseQtyChoice, sentinel error) (int64, string, error) {
	u := strings.TrimSpace(q.Unit)
	f := strings.TrimSpace(q.FaceAmt)
	if (u == "" && f == "") || (u != "" && f != "") {
		return 0, "", fmt.Errorf("%w: Qty requires exactly one of Unit or FaceAmt", sentinel)
	}
	raw := u
	tp := "UNIT"
	if f != "" {
		raw = f
		tp = "FAMT"
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val <= 0 {
		return 0, "", fmt.Errorf("%w: invalid positive integer quantity %q", sentinel, raw)
	}
	return val, tp, nil
}

// SecuritiesDvPSettlementRequest configures atomic Delivery-versus-Payment (DvP) execution of a sese.023.001.11 instruction.
// Cash moves from BuyerCashAccountID -> SellerCashAccountID simultaneously and atomically with securities units moving from
// SellerSecuritiesAccountID -> BuyerSecuritiesAccountID (either in a single atomic Engine.CommitTransaction when SecuritiesEngine
// is nil, or across eng and SecuritiesEngine with rollback protection).
type SecuritiesDvPSettlementRequest struct {
	SettlementID              string           `json:"settlement_id,omitempty"`
	MarketInfrastructureTxID  string           `json:"market_infrastructure_tx_id,omitempty"`
	BuyerCashAccountID        string           `json:"buyer_cash_account_id"`
	SellerCashAccountID       string           `json:"seller_cash_account_id"`
	SellerSecuritiesAccountID string           `json:"seller_securities_account_id"`
	BuyerSecuritiesAccountID  string           `json:"buyer_securities_account_id"`
	SecuritiesUnitCurrency    string           `json:"securities_unit_currency,omitempty"` // optional 0-decimal unit currency (default "JPY" if unregistered)
	SecuritiesEngine          *Engine          `json:"-"`                                  // optional separate custody unit ledger; if nil, commits all 4 legs in 1 atomic Transaction on eng
	Instruction               *Sese023Document `json:"instruction,omitempty"`
	RawXML                    []byte           `json:"raw_xml,omitempty"`
	SettledAt                 time.Time        `json:"settled_at,omitempty"`
}

// SecuritiesDvPSettlementResult reports the committed atomic DvP double-entry transaction(s) and sese.025.001.11 confirmation XML.
type SecuritiesDvPSettlementResult struct {
	SettlementID             string           `json:"settlement_id"`
	InstructionID            string           `json:"instruction_id"`
	ISIN                     string           `json:"isin"`
	SettledQuantityUnits     int64            `json:"settled_quantity_units"`
	SettlementCurrency       string           `json:"settlement_currency"`
	SettledAmountMinor       int64            `json:"settled_amount_minor"`
	LedgerTxID               string           `json:"ledger_tx_id"`
	SecuritiesLedgerTxID     string           `json:"securities_ledger_tx_id,omitempty"`
	StateRoot                string           `json:"state_root"`
	InstructionXML           []byte           `json:"instruction_xml"`
	Confirmation             *Sese025Document `json:"confirmation"`
	ConfirmationXML          []byte           `json:"confirmation_xml"`
	CashTrialBalanceOK       bool             `json:"cash_trial_balance_ok"`
	AtomicDvPPrincipalSafeOK bool             `json:"atomic_dvp_principal_safe_ok"`
}

func engineAllowsExplicitOverdraft(eng *Engine, accountID string) bool {
	eng.mu.RLock()
	allow := eng.allowOverdraft[accountID]
	eng.mu.RUnlock()
	return allow
}

var dvpAtomicMu sync.Mutex

func buildTransferPostingsForEngine(eng *Engine, payerOrDelivererAcc, payeeOrReceiverAcc, fallbackCur, memo string, amt int64) ([]Posting, string, error) {
	pSpec, pReg := eng.Account(payerOrDelivererAcc)
	rSpec, rReg := eng.Account(payeeOrReceiverAcc)
	cur := fallbackCur
	if pReg {
		cur = pSpec.Currency
	} else if rReg {
		cur = rSpec.Currency
	}
	if pReg && rReg && pSpec.Currency != rSpec.Currency {
		return nil, "", fmt.Errorf("%w: %s (%s) != %s (%s)", ErrCurrencyMismatch, payerOrDelivererAcc, pSpec.Currency, payeeOrReceiverAcc, rSpec.Currency)
	}

	// Determine debit/credit polarity so payerOrDelivererAcc strictly decreases (-amt) and payeeOrReceiverAcc strictly increases (+amt).
	// - Asset accounts (IsDebitNormal == true) decrease on CREDIT and increase on DEBIT.
	// - Liability / Equity / unregistered participant accounts decrease on DEBIT and increase on CREDIT.
	payerDebitNormal := pReg && pSpec.Type.IsDebitNormal()
	payeeDebitNormal := rReg && rSpec.Type.IsDebitNormal()
	if pReg && rReg && payerDebitNormal != payeeDebitNormal {
		return nil, "", fmt.Errorf("%w: account polarity mismatch between %q (%s) and %q (%s)",
			ErrDvPSettlementFailed, payerOrDelivererAcc, pSpec.Type, payeeOrReceiverAcc, rSpec.Type)
	}

	payerType := EntryDebit
	payeeType := EntryCredit
	if payerDebitNormal {
		payerType = EntryCredit
		payeeType = EntryDebit
	}
	return []Posting{
		{
			AccountID:   payerOrDelivererAcc,
			Type:        payerType,
			AmountCents: amt,
			AmountMinor: amt,
			Currency:    cur,
			Memo:        memo,
		},
		{
			AccountID:   payeeOrReceiverAcc,
			Type:        payeeType,
			AmountCents: amt,
			AmountMinor: amt,
			Currency:    cur,
			Memo:        memo,
		},
	}, cur, nil
}

// SettleSecuritiesDvPSese023 validates an ISO 20022 sese.023.001.11 instruction (ISIN Luhn mod-10, safekeeping accounts,
// trade/settlement dates, BICFIs, and APMT DvP polarity), atomically settles both the cash payment leg and securities-unit
// custody leg (guaranteeing zero principal/Herstatt exposure on insufficient cash or securities), and emits a validated
// ISO 20022 sese.025.001.11 settlement confirmation XML.
func SettleSecuritiesDvPSese023(eng *Engine, req SecuritiesDvPSettlementRequest) (*SecuritiesDvPSettlementResult, error) {
	if eng == nil {
		return nil, fmt.Errorf("%w: nil cash Ledger Engine", ErrInvalidSese023)
	}

	var (
		parsedInstr *Sese023Document
		instrXML    []byte
		err         error
	)
	if len(req.RawXML) > 0 {
		parsedInstr, err = ParseISO20022Sese023(req.RawXML)
		if err != nil {
			return nil, err
		}
		instrXML, err = EncodeISO20022Sese023(*parsedInstr)
		if err != nil {
			return nil, err
		}
	} else if req.Instruction != nil {
		instrXML, err = EncodeISO20022Sese023(*req.Instruction)
		if err != nil {
			return nil, err
		}
		parsedInstr, err = ParseISO20022Sese023(instrXML)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, fmt.Errorf("%w: either Instruction or RawXML is required", ErrInvalidSese023)
	}

	if parsedInstr.PaymentType != "APMT" {
		return nil, fmt.Errorf("%w: SettleSecuritiesDvPSese023 requires PaymentType=APMT (got %q)", ErrInvalidSese023, parsedInstr.PaymentType)
	}

	buyerCash := strings.TrimSpace(req.BuyerCashAccountID)
	sellerCash := strings.TrimSpace(req.SellerCashAccountID)
	sellerSec := strings.TrimSpace(req.SellerSecuritiesAccountID)
	buyerSec := strings.TrimSpace(req.BuyerSecuritiesAccountID)
	if sellerSec == "" {
		sellerSec = parsedInstr.DeliveringSafekeepingAccount
	}
	if buyerSec == "" {
		buyerSec = parsedInstr.ReceivingSafekeepingAccount
	}
	if buyerCash == "" || sellerCash == "" || buyerCash == sellerCash {
		return nil, fmt.Errorf("%w: distinct non-empty buyer (%q) and seller (%q) cash accounts required", ErrInvalidSese023, buyerCash, sellerCash)
	}
	if sellerSec == "" || buyerSec == "" || sellerSec == buyerSec {
		return nil, fmt.Errorf("%w: distinct non-empty seller (%q) and buyer (%q) securities safekeeping accounts required", ErrInvalidSese023, sellerSec, buyerSec)
	}

	settlementID := strings.TrimSpace(req.SettlementID)
	if settlementID == "" {
		settlementID = "dvp-" + parsedInstr.TransactionID
	}
	settledAt := req.SettledAt
	if settledAt.IsZero() {
		tp, pErr := time.Parse("2006-01-02", parsedInstr.SettlementDate)
		if pErr == nil {
			settledAt = tp.Add(16 * time.Hour).UTC()
		} else {
			settledAt = time.Now().UTC()
		}
	}

	cashMemo := fmt.Sprintf("ISO 20022 sese.023 DvP CASH ISIN=%s Qty=%d TxId=%s",
		parsedInstr.ISIN, parsedInstr.QuantityUnits, parsedInstr.TransactionID)
	cashPostings, cashCur, err := buildTransferPostingsForEngine(
		eng, buyerCash, sellerCash, parsedInstr.SettlementCurrency, cashMemo, parsedInstr.SettlementAmountMinor,
	)
	if err != nil {
		return nil, err
	}
	if cashCur != parsedInstr.SettlementCurrency {
		return nil, fmt.Errorf("%w: cash account currency %s != sese.023 currency %s",
			ErrCurrencyMismatch, cashCur, parsedInstr.SettlementCurrency)
	}

	secUnitCur := strings.ToUpper(strings.TrimSpace(req.SecuritiesUnitCurrency))
	if secUnitCur == "" {
		secUnitCur = "JPY" // 0-decimal unit scale when custody accounts are unregistered
	}
	secEng := req.SecuritiesEngine
	if secEng == nil {
		secEng = eng
	}
	secMemo := fmt.Sprintf("ISO 20022 sese.023 DvP SECURITIES ISIN=%s Units=%d TxId=%s",
		parsedInstr.ISIN, parsedInstr.QuantityUnits, parsedInstr.TransactionID)
	secPostings, _, err := buildTransferPostingsForEngine(
		secEng, sellerSec, buyerSec, secUnitCur, secMemo, parsedInstr.QuantityUnits,
	)
	if err != nil {
		return nil, err
	}

	var committedCashTx Transaction
	var secTxID string

	dvpAtomicMu.Lock()
	if req.SecuritiesEngine == nil {
		if buyerCash == sellerSec || buyerCash == buyerSec || sellerCash == sellerSec || sellerCash == buyerSec {
			dvpAtomicMu.Unlock()
			return nil, fmt.Errorf("%w: cash and securities safekeeping account IDs must be distinct", ErrInvalidSese023)
		}
		allPostings := make([]Posting, 0, 4)
		allPostings = append(allPostings, cashPostings...)
		allPostings = append(allPostings, secPostings...)

		// Enforce strict DvP prefunding on both cash and securities even when AccountSpec.EnforceNonNegative was omitted,
		// while permitting idempotent replays of already-settled instructions.
		if _, exists := eng.TransactionByID(settlementID); !exists {
			if !engineAllowsExplicitOverdraft(eng, buyerCash) && eng.Balance(buyerCash) < parsedInstr.SettlementAmountMinor {
				dvpAtomicMu.Unlock()
				return nil, fmt.Errorf("%w: buyer cash account %q balance %d < DvP amount %d",
					ErrInsufficientBalance, buyerCash, eng.Balance(buyerCash), parsedInstr.SettlementAmountMinor)
			}
			if !engineAllowsExplicitOverdraft(eng, sellerSec) && eng.Balance(sellerSec) < parsedInstr.QuantityUnits {
				dvpAtomicMu.Unlock()
				return nil, fmt.Errorf("%w: seller safekeeping account %q units %d < DvP quantity %d",
					ErrInsufficientBalance, sellerSec, eng.Balance(sellerSec), parsedInstr.QuantityUnits)
			}
		}

		committedCashTx, err = eng.CommitTransaction(Transaction{
			TxID:           settlementID,
			IdempotencyKey: "sese023-dvp:" + settlementID,
			ExternalRef:    parsedInstr.TransactionID,
			Description:    fmt.Sprintf("Atomic DvP Settlement %s (%d units @ %d %s)", parsedInstr.ISIN, parsedInstr.QuantityUnits, parsedInstr.SettlementAmountMinor, parsedInstr.SettlementCurrency),
			Timestamp:      settledAt,
			Postings:       allPostings,
		})
		dvpAtomicMu.Unlock()
		if err != nil {
			return nil, err
		}
		secTxID = committedCashTx.TxID
	} else {
		if _, exists := eng.TransactionByID(settlementID + "-cash"); !exists {
			if !engineAllowsExplicitOverdraft(eng, buyerCash) && eng.Balance(buyerCash) < parsedInstr.SettlementAmountMinor {
				dvpAtomicMu.Unlock()
				return nil, fmt.Errorf("%w: buyer cash account %q balance %d < DvP amount %d",
					ErrInsufficientBalance, buyerCash, eng.Balance(buyerCash), parsedInstr.SettlementAmountMinor)
			}
			if !engineAllowsExplicitOverdraft(secEng, sellerSec) && secEng.Balance(sellerSec) < parsedInstr.QuantityUnits {
				dvpAtomicMu.Unlock()
				return nil, fmt.Errorf("%w: seller safekeeping account %q units %d < DvP quantity %d",
					ErrInsufficientBalance, sellerSec, secEng.Balance(sellerSec), parsedInstr.QuantityUnits)
			}
		}
		secTx, sErr := secEng.CommitTransaction(Transaction{
			TxID:           settlementID + "-sec",
			IdempotencyKey: "sese023-dvp-sec:" + settlementID,
			ExternalRef:    parsedInstr.TransactionID,
			Description:    secMemo,
			Timestamp:      settledAt,
			Postings:       secPostings,
		})
		if sErr != nil {
			dvpAtomicMu.Unlock()
			return nil, sErr
		}
		committedCashTx, err = eng.CommitTransaction(Transaction{
			TxID:           settlementID + "-cash",
			IdempotencyKey: "sese023-dvp-cash:" + settlementID,
			ExternalRef:    parsedInstr.TransactionID,
			Description:    cashMemo,
			Timestamp:      settledAt,
			Postings:       cashPostings,
		})
		if err != nil {
			_, _ = secEng.ReverseTransaction(secTx.TxID, settlementID+"-sec-rollback", "DvP cash leg rejected", settledAt)
			dvpAtomicMu.Unlock()
			return nil, err
		}
		dvpAtomicMu.Unlock()
		secTxID = secTx.TxID
	}

	mktTxID := strings.TrimSpace(req.MarketInfrastructureTxID)
	if mktTxID == "" {
		mktTxID = "CSD-" + settlementID
	}
	confDoc := Sese025Document{
		Namespace:                    ISO20022Sese025Namespace,
		AccountOwnerTxID:             parsedInstr.TransactionID,
		AccountServicerTxID:          settlementID,
		MarketInfrastructureTxID:     mktTxID,
		CommonTradeID:                parsedInstr.CommonTradeID,
		UETR:                         parsedInstr.UETR,
		SecuritiesMovementType:       parsedInstr.SecuritiesMovementType,
		PaymentType:                  parsedInstr.PaymentType,
		SecuritiesTxTypeCode:         parsedInstr.SecuritiesTxTypeCode,
		TradeDate:                    parsedInstr.TradeDate,
		EffectiveSettlementDate:      parsedInstr.SettlementDate,
		EffectiveSettlementTime:      settledAt,
		ISIN:                         parsedInstr.ISIN,
		SecurityDescription:          parsedInstr.SecurityDescription,
		QuantityType:                 parsedInstr.QuantityType,
		SettledQuantityUnits:         parsedInstr.QuantityUnits,
		AccountOwnerBIC:              parsedInstr.AccountOwnerBIC,
		SafekeepingAccountID:         parsedInstr.SafekeepingAccountID,
		CashAccountIBAN:              parsedInstr.CashAccountIBAN,
		CashAccountOtherID:           parsedInstr.CashAccountOtherID,
		DepositoryBIC:                parsedInstr.DepositoryBIC,
		DeliveringAgentBIC:           parsedInstr.DeliveringAgentBIC,
		DeliveringSafekeepingAccount: parsedInstr.DeliveringSafekeepingAccount,
		ReceivingAgentBIC:            parsedInstr.ReceivingAgentBIC,
		ReceivingSafekeepingAccount:  parsedInstr.ReceivingSafekeepingAccount,
		SettlementCurrency:           parsedInstr.SettlementCurrency,
		SettledAmountMinor:           parsedInstr.SettlementAmountMinor,
		CreditDebitInd:               parsedInstr.CreditDebitInd,
	}
	confXML, err := EncodeISO20022Sese025(confDoc)
	if err != nil {
		return nil, err
	}
	verifiedConf, err := ParseISO20022Sese025(confXML)
	if err != nil {
		return nil, err
	}

	tb, tbErr := eng.TrialBalance(parsedInstr.SettlementCurrency)
	tbOK := tbErr == nil && tb != nil && tb.Balanced

	return &SecuritiesDvPSettlementResult{
		SettlementID:             settlementID,
		InstructionID:            parsedInstr.TransactionID,
		ISIN:                     parsedInstr.ISIN,
		SettledQuantityUnits:     parsedInstr.QuantityUnits,
		SettlementCurrency:       parsedInstr.SettlementCurrency,
		SettledAmountMinor:       parsedInstr.SettlementAmountMinor,
		LedgerTxID:               committedCashTx.TxID,
		SecuritiesLedgerTxID:     secTxID,
		StateRoot:                committedCashTx.StateRoot,
		InstructionXML:           instrXML,
		Confirmation:             verifiedConf,
		ConfirmationXML:          confXML,
		CashTrialBalanceOK:       tbOK,
		AtomicDvPPrincipalSafeOK: true,
	}, nil
}

// ============================================================================
// 4. ISO 20022 pacs.010.001.05 Financial Institution Direct Debit (FIDrctDbt)
// ============================================================================

// Pacs010DirectDebitTx represents an individual <DrctDbtTxInf> debit leg inside a pacs.010.001.05 <CdtInstr>.
type Pacs010DirectDebitTx struct {
	InstructionID        string `json:"instruction_id,omitempty"`
	EndToEndID           string `json:"end_to_end_id"`
	TxID                 string `json:"tx_id,omitempty"`
	UETR                 string `json:"uetr"`
	ServiceLevelCode     string `json:"service_level_code,omitempty"`
	Currency             string `json:"currency"`
	AmountMinor          int64  `json:"amount_minor"`
	SettlementDate       string `json:"settlement_date,omitempty"` // YYYY-MM-DD (defaults to header SettlementDate)
	DebtorFIBIC          string `json:"debtor_fi_bic"`
	DebtorFIName         string `json:"debtor_fi_name,omitempty"`
	DebtorAccountIBAN    string `json:"debtor_account_iban,omitempty"`
	DebtorAccountOtherID string `json:"debtor_account_other_id,omitempty"`
	DebtorAgentBIC       string `json:"debtor_agent_bic,omitempty"`
	PurposeCode          string `json:"purpose_code,omitempty"` // e.g. "COLL", "MARG", "CCPM"
	RemittanceInfo       string `json:"remittance_info,omitempty"`
}

// Pacs010CreditInstruction represents a <CdtInstr> block in ISO 20022 pacs.010.001.05,
// grouping one or more <DrctDbtTxInf> collections credited to a Creditor FI (e.g. CCP / Central Bank).
type Pacs010CreditInstruction struct {
	CreditID               string                 `json:"credit_id"`
	CreditorFIBIC          string                 `json:"creditor_fi_bic"`
	CreditorFIName         string                 `json:"creditor_fi_name,omitempty"`
	CreditorAccountIBAN    string                 `json:"creditor_account_iban,omitempty"`
	CreditorAccountOtherID string                 `json:"creditor_account_other_id,omitempty"`
	DirectDebitTxs         []Pacs010DirectDebitTx `json:"direct_debit_txs"`
}

// Pacs010Document represents an ISO 20022 pacs.010.001.05 FinancialInstitutionDirectDebitV05 document.
type Pacs010Document struct {
	Namespace                        string                     `json:"namespace,omitempty"`
	MessageID                        string                     `json:"message_id"`
	CreationDateTime                 time.Time                  `json:"creation_date_time"`
	SettlementDate                   string                     `json:"settlement_date"`
	SettlementMethod                 string                     `json:"settlement_method"` // "CLRG", "INGA", or "INDA"
	ClearingSystem                   string                     `json:"clearing_system,omitempty"`
	InstructingAgentBIC              string                     `json:"instructing_agent_bic"`
	InstructedAgentBIC               string                     `json:"instructed_agent_bic"`
	TotalInterbankSettlementMinor    int64                      `json:"total_interbank_settlement_minor,omitempty"`
	TotalInterbankSettlementCurrency string                     `json:"total_interbank_settlement_currency,omitempty"`
	CreditInstructions               []Pacs010CreditInstruction `json:"credit_instructions"`
}

type xmlPacs010Envelope struct {
	XMLName   xml.Name       `xml:"Document"`
	Xmlns     string         `xml:"xmlns,attr"`
	FIDrctDbt xmlPacs010Root `xml:"FIDrctDbt"`
}

type xmlPacs010Root struct {
	GrpHdr   xmlPacs009GrpHdr     `xml:"GrpHdr"`
	CdtInstr []xmlPacs010CdtInstr `xml:"CdtInstr"`
}

type xmlPacs010CdtInstr struct {
	CdtId        string                    `xml:"CdtId"`
	Cdtr         xmlPacs009FIAgent         `xml:"Cdtr"`
	CdtrAcct     *xmlPacs009V10AcctChoice  `xml:"CdtrAcct,omitempty"`
	DrctDbtTxInf []xmlPacs010DrctDbtTxInf  `xml:"DrctDbtTxInf"`
}

type xmlPacs010DrctDbtTxInf struct {
	PmtId          xmlPacs009PmtID          `xml:"PmtId"`
	PmtTpInf       *xmlPacs009V10PmtTpInf   `xml:"PmtTpInf,omitempty"`
	IntrBkSttlmAmt xmlActiveCurrencyAndAmt  `xml:"IntrBkSttlmAmt"`
	IntrBkSttlmDt  string                   `xml:"IntrBkSttlmDt,omitempty"`
	Dbtr           xmlPacs009FIAgent        `xml:"Dbtr"`
	DbtrAcct       *xmlPacs009V10AcctChoice `xml:"DbtrAcct,omitempty"`
	DbtrAgt        *xmlPacs009FIAgent       `xml:"DbtrAgt,omitempty"`
	Purp           *xmlPacs009V10Purp       `xml:"Purp,omitempty"`
	RmtInf         *xmlPain001RmtInf        `xml:"RmtInf,omitempty"`
}

func buildPacs010AcctChoice(ibanRaw, otherRaw, fieldName string) (*xmlPacs009V10AcctChoice, string, string, error) {
	ib := strings.TrimSpace(ibanRaw)
	ot := strings.TrimSpace(otherRaw)
	if ib == "" && ot == "" {
		return nil, "", "", nil
	}
	if ib != "" && ot != "" {
		return nil, "", "", fmt.Errorf("%w: %s cannot specify both IBAN and Othr/Id", ErrInvalidPacs010, fieldName)
	}
	if ib != "" {
		norm, err := normalizeIBANElectronic(ib)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: %s: %w", ErrInvalidPacs010, fieldName, err)
		}
		return &xmlPacs009V10AcctChoice{Id: xmlCamt053AcctID{IBAN: norm}}, norm, "", nil
	}
	return &xmlPacs009V10AcctChoice{Id: xmlCamt053AcctID{Othr: &xmlPacsAcctOthr{Id: ot}}}, "", ot, nil
}

// EncodeISO20022Pacs010 validates and encodes a Pacs010Document into canonical ISO 20022 pacs.010.001.05 XML.
func EncodeISO20022Pacs010(doc Pacs010Document) ([]byte, error) {
	msgID := strings.TrimSpace(doc.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing MessageID", ErrInvalidPacs010)
	}
	if len(doc.CreditInstructions) == 0 {
		return nil, fmt.Errorf("%w: at least one CreditInstruction is required", ErrInvalidPacs010)
	}
	sttlmDt, err := parseISODateStrict(doc.SettlementDate, "SettlementDate")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPacs010, err)
	}
	sttlmMtd := strings.ToUpper(strings.TrimSpace(doc.SettlementMethod))
	if sttlmMtd == "" {
		sttlmMtd = "CLRG"
	}
	if sttlmMtd != "CLRG" && sttlmMtd != "INGA" && sttlmMtd != "INDA" {
		return nil, fmt.Errorf("%w: invalid SettlementMethod %q (expected CLRG, INGA, or INDA)", ErrInvalidPacs010, doc.SettlementMethod)
	}
	instgBIC := strings.TrimSpace(doc.InstructingAgentBIC)
	if err := ValidateBICFI(instgBIC); err != nil {
		return nil, fmt.Errorf("%w: InstructingAgentBIC: %w", ErrInvalidPacs010, err)
	}
	instdBIC := strings.TrimSpace(doc.InstructedAgentBIC)
	if err := ValidateBICFI(instdBIC); err != nil {
		return nil, fmt.Errorf("%w: InstructedAgentBIC: %w", ErrInvalidPacs010, err)
	}

	creTime := doc.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	seenE2E := make(map[string]struct{})
	seenUETR := make(map[string]struct{})
	seenCdtID := make(map[string]struct{})

	xmlCdtInstrs := make([]xmlPacs010CdtInstr, 0, len(doc.CreditInstructions))
	var (
		totalTxCount int
		firstCur     string
		homogeneous  = true
		sumMinor     int64
	)

	for ciIdx, ci := range doc.CreditInstructions {
		cdtID := strings.TrimSpace(ci.CreditID)
		if cdtID == "" {
			return nil, fmt.Errorf("%w: CreditInstructions[%d] missing CreditID", ErrInvalidPacs010, ciIdx)
		}
		if _, dup := seenCdtID[cdtID]; dup {
			return nil, fmt.Errorf("%w: duplicate CreditID %q", ErrInvalidPacs010, cdtID)
		}
		seenCdtID[cdtID] = struct{}{}

		cdtrBIC := strings.TrimSpace(ci.CreditorFIBIC)
		if err := ValidateBICFI(cdtrBIC); err != nil {
			return nil, fmt.Errorf("%w: CreditInstructions[%d].CreditorFIBIC: %w", ErrInvalidPacs010, ciIdx, err)
		}
		cdtrAcct, _, _, err := buildPacs010AcctChoice(ci.CreditorAccountIBAN, ci.CreditorAccountOtherID, fmt.Sprintf("CreditInstructions[%d].CreditorAccount", ciIdx))
		if err != nil {
			return nil, err
		}
		if len(ci.DirectDebitTxs) == 0 {
			return nil, fmt.Errorf("%w: CreditInstructions[%d] requires at least one DirectDebitTx", ErrInvalidPacs010, ciIdx)
		}

		xmlDDTxs := make([]xmlPacs010DrctDbtTxInf, 0, len(ci.DirectDebitTxs))
		for txIdx, dd := range ci.DirectDebitTxs {
			e2e := strings.TrimSpace(dd.EndToEndID)
			if e2e == "" {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d] missing EndToEndID", ErrInvalidPacs010, ciIdx, txIdx)
			}
			if _, dup := seenE2E[e2e]; dup {
				return nil, fmt.Errorf("%w: duplicate EndToEndID %q", ErrInvalidPacs010, e2e)
			}
			seenE2E[e2e] = struct{}{}

			uetr := strings.TrimSpace(dd.UETR)
			if err := ValidateUETR(uetr); err != nil {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d].UETR: %w", ErrInvalidPacs010, ciIdx, txIdx, err)
			}
			if _, dup := seenUETR[uetr]; dup {
				return nil, fmt.Errorf("%w: duplicate UETR %s", ErrInvalidPacs010, uetr)
			}
			seenUETR[uetr] = struct{}{}

			cur := strings.ToUpper(strings.TrimSpace(dd.Currency))
			if dd.AmountMinor <= 0 {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d] AmountMinor (%d) must be > 0", ErrInvalidPacs010, ciIdx, txIdx, dd.AmountMinor)
			}
			amtStr, err := FormatMinorAmount(dd.AmountMinor, cur)
			if err != nil {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d]: %w", ErrInvalidPacs010, ciIdx, txIdx, err)
			}

			if totalTxCount == 0 {
				firstCur = cur
				sumMinor = dd.AmountMinor
			} else if cur != firstCur {
				homogeneous = false
			} else if homogeneous {
				var ok bool
				if sumMinor, ok = safeAddInt64(sumMinor, dd.AmountMinor); !ok {
					return nil, ErrArithmeticOverflow
				}
			}
			totalTxCount++

			dbtrBIC := strings.TrimSpace(dd.DebtorFIBIC)
			if err := ValidateBICFI(dbtrBIC); err != nil {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d].DebtorFIBIC: %w", ErrInvalidPacs010, ciIdx, txIdx, err)
			}
			dbtrAcct, _, _, err := buildPacs010AcctChoice(dd.DebtorAccountIBAN, dd.DebtorAccountOtherID, fmt.Sprintf("CdtInstr[%d].DrctDbtTxInf[%d].DebtorAccount", ciIdx, txIdx))
			if err != nil {
				return nil, err
			}

			var dbtrAgt *xmlPacs009FIAgent
			if b := strings.TrimSpace(dd.DebtorAgentBIC); b != "" {
				if err := ValidateBICFI(b); err != nil {
					return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d].DebtorAgentBIC: %w", ErrInvalidPacs010, ciIdx, txIdx, err)
				}
				dbtrAgt = &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: b}}
			}

			txDt := sttlmDt
			if strings.TrimSpace(dd.SettlementDate) != "" {
				txDt, err = parseISODateStrict(dd.SettlementDate, "DrctDbtTxInf.IntrBkSttlmDt")
				if err != nil {
					return nil, fmt.Errorf("%w: %v", ErrInvalidPacs010, err)
				}
			}

			var pmtTp *xmlPacs009V10PmtTpInf
			if sl := strings.TrimSpace(dd.ServiceLevelCode); sl != "" {
				pmtTp = &xmlPacs009V10PmtTpInf{SvcLvl: &xmlPacs009V10SvcLvl{Cd: sl}}
			}
			var purp *xmlPacs009V10Purp
			if pc := strings.ToUpper(strings.TrimSpace(dd.PurposeCode)); pc != "" {
				purp = &xmlPacs009V10Purp{Cd: pc}
			}
			var rmt *xmlPain001RmtInf
			if u := strings.TrimSpace(dd.RemittanceInfo); u != "" {
				rmt = &xmlPain001RmtInf{Ustrd: u}
			}

			xmlDDTxs = append(xmlDDTxs, xmlPacs010DrctDbtTxInf{
				PmtId: xmlPacs009PmtID{
					InstrId:    strings.TrimSpace(dd.InstructionID),
					EndToEndId: e2e,
					TxId:       strings.TrimSpace(dd.TxID),
					UETR:       uetr,
				},
				PmtTpInf:       pmtTp,
				IntrBkSttlmAmt: xmlActiveCurrencyAndAmt{Ccy: cur, Value: amtStr},
				IntrBkSttlmDt:  txDt,
				Dbtr: xmlPacs009FIAgent{
					FinInstnId: xmlPacs009FinInstnID{
						BICFI: dbtrBIC,
						Nm:    strings.TrimSpace(dd.DebtorFIName),
					},
				},
				DbtrAcct: dbtrAcct,
				DbtrAgt:  dbtrAgt,
				Purp:     purp,
				RmtInf:   rmt,
			})
		}

		xmlCdtInstrs = append(xmlCdtInstrs, xmlPacs010CdtInstr{
			CdtId: cdtID,
			Cdtr: xmlPacs009FIAgent{
				FinInstnId: xmlPacs009FinInstnID{
					BICFI: cdtrBIC,
					Nm:    strings.TrimSpace(ci.CreditorFIName),
				},
			},
			CdtrAcct:     cdtrAcct,
			DrctDbtTxInf: xmlDDTxs,
		})
	}

	var hdrTotal *xmlActiveCurrencyAndAmt
	if homogeneous {
		if doc.TotalInterbankSettlementMinor > 0 && doc.TotalInterbankSettlementMinor != sumMinor {
			return nil, fmt.Errorf("%w: TotalInterbankSettlementMinor (%d) != sum of DrctDbtTxInf (%d)",
				ErrInvalidPacs010, doc.TotalInterbankSettlementMinor, sumMinor)
		}
		totStr, err := FormatMinorAmount(sumMinor, firstCur)
		if err != nil {
			return nil, err
		}
		hdrTotal = &xmlActiveCurrencyAndAmt{Ccy: firstCur, Value: totStr}
	}

	var clrSys *xmlClrSysID
	if cs := strings.ToUpper(strings.TrimSpace(doc.ClearingSystem)); cs != "" {
		clrSys = &xmlClrSysID{Cd: cs}
	}

	env := xmlPacs010Envelope{
		Xmlns: ISO20022Pacs010Namespace,
		FIDrctDbt: xmlPacs010Root{
			GrpHdr: xmlPacs009GrpHdr{
				MsgId:             msgID,
				CreDtTm:           formatRFC3339UTC(creTime),
				NbOfTxs:           strconv.Itoa(totalTxCount),
				TtlIntrBkSttlmAmt: hdrTotal,
				IntrBkSttlmDt:     sttlmDt,
				SttlmInf: xmlPacsSttlmInf{
					SttlmMtd: sttlmMtd,
					ClrSys:   clrSys,
				},
				InstgAgt: &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instgBIC}},
				InstdAgt: &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instdBIC}},
			},
			CdtInstr: xmlCdtInstrs,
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

// ParseISO20022Pacs010 parses and strictly validates an ISO 20022 pacs.010.001.05 XML document
// (urn:iso:std:iso:20022:tech:xsd:pacs.010.001.05), enforcing namespace, BICFI/IBAN/UETR rules,
// ISO 4217 currency scales, NbOfTxs parity, and header TtlIntrBkSttlmAmt conservation.
func ParseISO20022Pacs010(xmlBytes []byte) (*Pacs010Document, error) {
	var env xmlPacs010Envelope
	if err := xml.Unmarshal(xmlBytes, &env); err != nil {
		return nil, fmt.Errorf("%w: xml decode error: %v", ErrInvalidPacs010, err)
	}
	if env.XMLName.Local != "Document" || env.XMLName.Space != ISO20022Pacs010Namespace {
		return nil, fmt.Errorf("%w: unexpected XML namespace %q (expected %q)",
			ErrInvalidPacs010, env.XMLName.Space, ISO20022Pacs010Namespace)
	}

	hdr := env.FIDrctDbt.GrpHdr
	msgID := strings.TrimSpace(hdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing GrpHdr.MsgId", ErrInvalidPacs010)
	}
	creDt, err := parseRFC3339Strict(hdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPacs010, err)
	}
	hdrCount, err := strconv.Atoi(strings.TrimSpace(hdr.NbOfTxs))
	if err != nil || hdrCount <= 0 {
		return nil, fmt.Errorf("%w: invalid GrpHdr.NbOfTxs %q", ErrInvalidPacs010, hdr.NbOfTxs)
	}
	if len(env.FIDrctDbt.CdtInstr) == 0 {
		return nil, fmt.Errorf("%w: missing FIDrctDbt.CdtInstr", ErrInvalidPacs010)
	}

	sttlmMtd := strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.SttlmMtd))
	if sttlmMtd != "CLRG" && sttlmMtd != "INGA" && sttlmMtd != "INDA" {
		return nil, fmt.Errorf("%w: invalid GrpHdr.SttlmInf.SttlmMtd %q", ErrInvalidPacs010, hdr.SttlmInf.SttlmMtd)
	}
	var clrSys string
	if hdr.SttlmInf.ClrSys != nil {
		clrSys = strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.ClrSys.Cd))
	}

	var instgBIC, instdBIC string
	if hdr.InstgAgt != nil {
		instgBIC = strings.TrimSpace(hdr.InstgAgt.FinInstnId.BICFI)
	}
	if err := ValidateBICFI(instgBIC); err != nil {
		return nil, fmt.Errorf("%w: InstgAgt.BICFI: %w", ErrInvalidPacs010, err)
	}
	if hdr.InstdAgt != nil {
		instdBIC = strings.TrimSpace(hdr.InstdAgt.FinInstnId.BICFI)
	}
	if err := ValidateBICFI(instdBIC); err != nil {
		return nil, fmt.Errorf("%w: InstdAgt.BICFI: %w", ErrInvalidPacs010, err)
	}

	var hdrSttlmDt string
	if strings.TrimSpace(hdr.IntrBkSttlmDt) != "" {
		hdrSttlmDt, err = parseISODateStrict(hdr.IntrBkSttlmDt, "GrpHdr.IntrBkSttlmDt")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPacs010, err)
		}
	}

	seenE2E := make(map[string]struct{})
	seenUETR := make(map[string]struct{})
	seenCdtID := make(map[string]struct{})

	parsedCdtInstrs := make([]Pacs010CreditInstruction, 0, len(env.FIDrctDbt.CdtInstr))
	var (
		totalTxCount int
		firstCur     string
		homogeneous  = true
		sumMinor     int64
	)

	for ciIdx, xci := range env.FIDrctDbt.CdtInstr {
		cdtID := strings.TrimSpace(xci.CdtId)
		if cdtID == "" {
			return nil, fmt.Errorf("%w: CdtInstr[%d] missing CdtId", ErrInvalidPacs010, ciIdx)
		}
		if _, dup := seenCdtID[cdtID]; dup {
			return nil, fmt.Errorf("%w: duplicate CdtId %q", ErrInvalidPacs010, cdtID)
		}
		seenCdtID[cdtID] = struct{}{}

		cdtrBIC := strings.TrimSpace(xci.Cdtr.FinInstnId.BICFI)
		if err := ValidateBICFI(cdtrBIC); err != nil {
			return nil, fmt.Errorf("%w: CdtInstr[%d].Cdtr.BICFI: %w", ErrInvalidPacs010, ciIdx, err)
		}
		cdtrIBAN, cdtrOther, err := parsePacs010AcctChoice(xci.CdtrAcct, fmt.Sprintf("CdtInstr[%d].CdtrAcct", ciIdx))
		if err != nil {
			return nil, err
		}
		if len(xci.DrctDbtTxInf) == 0 {
			return nil, fmt.Errorf("%w: CdtInstr[%d] has zero DrctDbtTxInf", ErrInvalidPacs010, ciIdx)
		}

		parsedTxs := make([]Pacs010DirectDebitTx, 0, len(xci.DrctDbtTxInf))
		for txIdx, xdd := range xci.DrctDbtTxInf {
			e2e := strings.TrimSpace(xdd.PmtId.EndToEndId)
			if e2e == "" {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d] missing EndToEndId", ErrInvalidPacs010, ciIdx, txIdx)
			}
			if _, dup := seenE2E[e2e]; dup {
				return nil, fmt.Errorf("%w: duplicate EndToEndId %q", ErrInvalidPacs010, e2e)
			}
			seenE2E[e2e] = struct{}{}

			uetr := strings.TrimSpace(xdd.PmtId.UETR)
			if err := ValidateUETR(uetr); err != nil {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d].UETR: %w", ErrInvalidPacs010, ciIdx, txIdx, err)
			}
			if _, dup := seenUETR[uetr]; dup {
				return nil, fmt.Errorf("%w: duplicate UETR %s", ErrInvalidPacs010, uetr)
			}
			seenUETR[uetr] = struct{}{}

			cur := strings.ToUpper(strings.TrimSpace(xdd.IntrBkSttlmAmt.Ccy))
			amtMinor, err := parseStrictMinorAmountExactScale(
				xdd.IntrBkSttlmAmt.Value, cur, fmt.Sprintf("CdtInstr[%d].DrctDbtTxInf[%d].IntrBkSttlmAmt", ciIdx, txIdx),
			)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidPacs010, err)
			}

			if totalTxCount == 0 {
				firstCur = cur
				sumMinor = amtMinor
			} else if cur != firstCur {
				homogeneous = false
			} else if homogeneous {
				var ok bool
				if sumMinor, ok = safeAddInt64(sumMinor, amtMinor); !ok {
					return nil, ErrArithmeticOverflow
				}
			}
			totalTxCount++

			dbtrBIC := strings.TrimSpace(xdd.Dbtr.FinInstnId.BICFI)
			if err := ValidateBICFI(dbtrBIC); err != nil {
				return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d].Dbtr.BICFI: %w", ErrInvalidPacs010, ciIdx, txIdx, err)
			}
			dbtrIBAN, dbtrOther, err := parsePacs010AcctChoice(xdd.DbtrAcct, fmt.Sprintf("CdtInstr[%d].DrctDbtTxInf[%d].DbtrAcct", ciIdx, txIdx))
			if err != nil {
				return nil, err
			}

			var dbtrAgtBIC string
			if xdd.DbtrAgt != nil && strings.TrimSpace(xdd.DbtrAgt.FinInstnId.BICFI) != "" {
				dbtrAgtBIC = strings.TrimSpace(xdd.DbtrAgt.FinInstnId.BICFI)
				if err := ValidateBICFI(dbtrAgtBIC); err != nil {
					return nil, fmt.Errorf("%w: CdtInstr[%d].DrctDbtTxInf[%d].DbtrAgt.BICFI: %w", ErrInvalidPacs010, ciIdx, txIdx, err)
				}
			}

			txDt := hdrSttlmDt
			if strings.TrimSpace(xdd.IntrBkSttlmDt) != "" {
				txDt, err = parseISODateStrict(xdd.IntrBkSttlmDt, "DrctDbtTxInf.IntrBkSttlmDt")
				if err != nil {
					return nil, fmt.Errorf("%w: %v", ErrInvalidPacs010, err)
				}
				if hdrSttlmDt == "" {
					hdrSttlmDt = txDt
				}
			}
			if txDt == "" {
				return nil, fmt.Errorf("%w: missing IntrBkSttlmDt", ErrInvalidPacs010)
			}

			var svcLvl, purpCd, rmt string
			if xdd.PmtTpInf != nil && xdd.PmtTpInf.SvcLvl != nil {
				svcLvl = strings.TrimSpace(xdd.PmtTpInf.SvcLvl.Cd)
			}
			if xdd.Purp != nil {
				purpCd = strings.ToUpper(strings.TrimSpace(xdd.Purp.Cd))
			}
			if xdd.RmtInf != nil {
				rmt = strings.TrimSpace(xdd.RmtInf.Ustrd)
			}

			parsedTxs = append(parsedTxs, Pacs010DirectDebitTx{
				InstructionID:        strings.TrimSpace(xdd.PmtId.InstrId),
				EndToEndID:           e2e,
				TxID:                 strings.TrimSpace(xdd.PmtId.TxId),
				UETR:                 uetr,
				ServiceLevelCode:     svcLvl,
				Currency:             cur,
				AmountMinor:          amtMinor,
				SettlementDate:       txDt,
				DebtorFIBIC:          dbtrBIC,
				DebtorFIName:         strings.TrimSpace(xdd.Dbtr.FinInstnId.Nm),
				DebtorAccountIBAN:    dbtrIBAN,
				DebtorAccountOtherID: dbtrOther,
				DebtorAgentBIC:       dbtrAgtBIC,
				PurposeCode:          purpCd,
				RemittanceInfo:       rmt,
			})
		}

		parsedCdtInstrs = append(parsedCdtInstrs, Pacs010CreditInstruction{
			CreditID:               cdtID,
			CreditorFIBIC:          cdtrBIC,
			CreditorFIName:         strings.TrimSpace(xci.Cdtr.FinInstnId.Nm),
			CreditorAccountIBAN:    cdtrIBAN,
			CreditorAccountOtherID: cdtrOther,
			DirectDebitTxs:         parsedTxs,
		})
	}

	if totalTxCount != hdrCount {
		return nil, fmt.Errorf("%w: GrpHdr.NbOfTxs (%d) != total DrctDbtTxInf count (%d)", ErrInvalidPacs010, hdrCount, totalTxCount)
	}

	var hdrTotMinor int64
	var hdrTotCur string
	if hdr.TtlIntrBkSttlmAmt != nil {
		if !homogeneous {
			return nil, fmt.Errorf("%w: TtlIntrBkSttlmAmt cannot be set on multi-currency pacs.010 batch", ErrInvalidPacs010)
		}
		hdrTotCur = strings.ToUpper(strings.TrimSpace(hdr.TtlIntrBkSttlmAmt.Ccy))
		if hdrTotCur != firstCur {
			return nil, fmt.Errorf("%w: TtlIntrBkSttlmAmt currency %s != transaction currency %s", ErrInvalidPacs010, hdrTotCur, firstCur)
		}
		hdrTotMinor, err = parseStrictMinorAmountExactScale(hdr.TtlIntrBkSttlmAmt.Value, hdrTotCur, "GrpHdr.TtlIntrBkSttlmAmt")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPacs010, err)
		}
		if hdrTotMinor != sumMinor {
			return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt (%d) != sum of DrctDbtTxInf (%d)", ErrInvalidPacs010, hdrTotMinor, sumMinor)
		}
	} else if homogeneous {
		hdrTotMinor = sumMinor
		hdrTotCur = firstCur
	}

	return &Pacs010Document{
		Namespace:                        ISO20022Pacs010Namespace,
		MessageID:                        msgID,
		CreationDateTime:                 creDt,
		SettlementDate:                   hdrSttlmDt,
		SettlementMethod:                 sttlmMtd,
		ClearingSystem:                   clrSys,
		InstructingAgentBIC:              instgBIC,
		InstructedAgentBIC:               instdBIC,
		TotalInterbankSettlementMinor:    hdrTotMinor,
		TotalInterbankSettlementCurrency: hdrTotCur,
		CreditInstructions:               parsedCdtInstrs,
	}, nil
}

func parsePacs010AcctChoice(ac *xmlPacs009V10AcctChoice, fieldName string) (string, string, error) {
	if ac == nil {
		return "", "", nil
	}
	ib := strings.TrimSpace(ac.Id.IBAN)
	var ot string
	if ac.Id.Othr != nil {
		ot = strings.TrimSpace(ac.Id.Othr.Id)
	}
	if ib != "" && ot != "" {
		return "", "", fmt.Errorf("%w: %s cannot contain both IBAN and Othr/Id", ErrInvalidPacs010, fieldName)
	}
	if ib != "" {
		norm, err := normalizeIBANElectronic(ib)
		if err != nil {
			return "", "", fmt.Errorf("%w: %s: %w", ErrInvalidPacs010, fieldName, err)
		}
		return norm, "", nil
	}
	return "", ot, nil
}
