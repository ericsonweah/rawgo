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

const (
	// ISO20022Colr016Namespace is the canonical ISO 20022 CollateralAndExposureReportV05 XML namespace.
	ISO20022Colr016Namespace = "urn:iso:std:iso:20022:tech:xsd:colr.016.001.05"
	// ISO20022Semt002Namespace is the canonical ISO 20022 CustodyStatementOfHoldingsV11 XML namespace.
	ISO20022Semt002Namespace = "urn:iso:std:iso:20022:tech:xsd:semt.002.001.11"

	// BaselSecMaxRiskWeight is the 1250% (12.5x) maximum securitization risk weight / deduction equivalent.
	BaselSecMaxRiskWeight = 12.5
	// BaselSecNonSTCFloor is the 15% (0.15) risk-weight floor for non-STC securitization tranches.
	BaselSecNonSTCFloor = 0.15
	// BaselSecSTCFloor is the 10% (0.10) risk-weight floor for STC-compliant securitization tranches.
	BaselSecSTCFloor = 0.10

	// BaselFinalOutputFloorRate is the Basel III RBC20.11 steady-state 72.5% consolidated output floor.
	BaselFinalOutputFloorRate = 0.725
	// BaselMinTransitionalOutputFloorRate is the Basel III RBC20.13 initial 50.0% transitional output floor.
	BaselMinTransitionalOutputFloorRate = 0.50
	// BaselDefaultConservationBufferRate is the Basel III RBC30.2 2.5% Capital Conservation Buffer.
	BaselDefaultConservationBufferRate = 0.025
)

var (
	// ErrInvalidSecuritizationInput indicates invalid Basel III CRE40-CRE44 securitization parameters.
	ErrInvalidSecuritizationInput = errors.New("ledger: invalid Basel III CRE40-CRE44 securitization input")
	// ErrInvalidBaselOutputFloor indicates invalid Basel III RBC25 output floor or capital stack parameters.
	ErrInvalidBaselOutputFloor = errors.New("ledger: invalid Basel III RBC25 output floor or capital stack input")
	// ErrInvalidColr016 indicates invalid ISO 20022 colr.016.001.05 triparty collateral valuation report data.
	ErrInvalidColr016 = errors.New("ledger: invalid ISO 20022 colr.016.001.05 collateral and exposure report")
	// ErrInvalidSemt002 indicates invalid ISO 20022 semt.002.001.11 custody statement of holdings data.
	ErrInvalidSemt002 = errors.New("ledger: invalid ISO 20022 semt.002.001.11 custody statement of holdings")
)

func v14RoundRatBankersInt64(r *big.Rat) (int64, error) {
	if r == nil {
		return 0, nil
	}
	res := RoundBigQuoRem(r.Num(), r.Denom(), RoundHalfEven)
	if !res.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return res.Int64(), nil
}

func v14FloatToExactRat(x float64) (*big.Rat, error) {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil, errors.New("non-finite float")
	}
	r := new(big.Rat).SetFloat64(x)
	if r == nil {
		return nil, errors.New("failed float-to-rat conversion")
	}
	return r, nil
}

func v14ScaleMinorByFloat(amountMinor int64, factor float64) (int64, error) {
	if amountMinor == 0 || factor == 0 {
		return 0, nil
	}
	fr, err := v14FloatToExactRat(factor)
	if err != nil {
		return 0, err
	}
	prod := new(big.Rat).Mul(new(big.Rat).SetInt64(amountMinor), fr)
	return v14RoundRatBankersInt64(prod)
}

// ============================================================================
// 1. Basel III CRE40–CRE44 Securitization Framework (SEC-IRBA & SEC-SA)
// ============================================================================

// SecuritizationApproach enumerates Basel III CRE40 hierarchy approaches ("SEC-IRBA", "SEC-SA").
type SecuritizationApproach string

const (
	SecApproachIRBA SecuritizationApproach = "SEC-IRBA"
	SecApproachSA   SecuritizationApproach = "SEC-SA"
)

// SecuritizationPoolType classifies the underlying securitized pool for CRE44.14 supervisory p-parameters.
type SecuritizationPoolType string

const (
	SecPoolWholesale SecuritizationPoolType = "WHOLESALE"
	SecPoolRetail    SecuritizationPoolType = "RETAIL"
)

// SecuritizationTrancheInput specifies a securitization tranche evaluated under Basel III CRE40–CRE44.
type SecuritizationTrancheInput struct {
	TrancheID              string                 `json:"tranche_id"`
	PoolID                 string                 `json:"pool_id,omitempty"`
	Currency               string                 `json:"currency,omitempty"`
	ExposureEADMinor       int64                  `json:"exposure_ead_minor"`
	Approach               SecuritizationApproach `json:"approach"`             // "SEC-IRBA" or "SEC-SA"
	PoolType               SecuritizationPoolType `json:"pool_type,omitempty"`  // "WHOLESALE" (default) or "RETAIL"
	AttachmentPoint        float64                `json:"attachment_point"`     // A in [0, 1)
	DetachmentPoint        float64                `json:"detachment_point"`     // D in (A, 1]
	EffectiveMaturityYears float64                `json:"effective_maturity"`   // M_T clamped to [1.0, 5.0] per CRE40.46
	IsSTC                  bool                   `json:"is_stc,omitempty"`     // Simple, Transparent and Comparable (CRE40.66)
	IsSenior               *bool                  `json:"is_senior,omitempty"`  // Optional override; defaults to true iff D == 1.0

	// SEC-IRBA (CRE44) pool parameters:
	KIRB                    float64 `json:"k_irb,omitempty"`                      // K_IRB in (0, 1)
	EffectivePoolExposuresN float64 `json:"effective_pool_exposures_n,omitempty"` // N >= 1 (effective number of pool exposures)
	PoolExposureWeightedLGD float64 `json:"pool_exposure_weighted_lgd,omitempty"` // Exposure-weighted pool LGD in (0, 1]

	// SEC-SA (CRE41) pool parameters:
	KSA               float64 `json:"k_sa,omitempty"`                // K_SA in (0, 1)
	DelinquencyRatioW float64 `json:"delinquency_ratio_w,omitempty"` // W in [0, 1], K_A = (1 - W)*K_SA + 0.5*W
}

// SecuritizationTrancheResult reports the exact Basel III CRE40–CRE44 tranche risk weight, RWA, and capital charge.
type SecuritizationTrancheResult struct {
	TrancheID              string                 `json:"tranche_id"`
	PoolID                 string                 `json:"pool_id,omitempty"`
	Approach               SecuritizationApproach `json:"approach"`
	PoolType               SecuritizationPoolType `json:"pool_type"`
	IsSTC                  bool                   `json:"is_stc"`
	IsSenior               bool                   `json:"is_senior"`
	ExposureEADMinor       int64                  `json:"exposure_ead_minor"`
	AttachmentPoint        float64                `json:"attachment_point"`
	DetachmentPoint        float64                `json:"detachment_point"`
	Thickness              float64                `json:"thickness"`
	EffectiveMaturityYears float64                `json:"effective_maturity_years"`
	CapitalThresholdK      float64                `json:"capital_threshold_k"` // K_IRB (SEC-IRBA) or K_A (SEC-SA)
	SupervisoryP           float64                `json:"supervisory_p"`
	KSSFA                  float64                `json:"k_ssfa"`
	DeductionPortion       float64                `json:"deduction_portion"`
	RiskWeightFloor        float64                `json:"risk_weight_floor"`
	UnflooredRiskWeight    float64                `json:"unfloored_risk_weight"` // Decimal (e.g. 12.5 = 1250%, 0.15 = 15%)
	RiskWeight             float64                `json:"risk_weight"`           // Decimal in [0.10, 12.5]
	RiskWeightPct          float64                `json:"risk_weight_pct"`       // Percentage in [10.0, 1250.0]
	RiskWeightBps          int64                  `json:"risk_weight_bps"`       // Basis points in [1000, 125000]
	RWAMinor               int64                  `json:"rwa_minor"`
	CapitalChargeMinor     int64                  `json:"capital_charge_minor"`
}

// SecuritizationPortfolioInput groups multiple securitization tranches for portfolio-level CRE40–CRE44 evaluation.
type SecuritizationPortfolioInput struct {
	PortfolioID       string                       `json:"portfolio_id,omitempty"`
	ReportingCurrency string                       `json:"reporting_currency"`
	Tranches          []SecuritizationTrancheInput `json:"tranches"`
}

// SecuritizationPortfolioReport summarizes portfolio-level Basel III CRE40–CRE44 securitization RWA and capital.
type SecuritizationPortfolioReport struct {
	PortfolioID                  string                        `json:"portfolio_id,omitempty"`
	ReportingCurrency            string                        `json:"reporting_currency"`
	TotalExposureEADMinor        int64                         `json:"total_exposure_ead_minor"`
	TotalRWAMinor                int64                         `json:"total_rwa_minor"`
	TotalCapitalChargeMinor      int64                         `json:"total_capital_charge_minor"`
	WeightedAverageRiskWeightPct float64                       `json:"weighted_average_risk_weight_pct"`
	Tranches                     []SecuritizationTrancheResult `json:"tranches"`
	AuditHashHex                 string                        `json:"audit_hash_hex"`
}

// evalExpm1OverX computes (exp(x) - 1) / x without catastrophic cancellation when |x| is near zero.
func evalExpm1OverX(x float64) float64 {
	if math.Abs(x) < 1e-10 {
		return 1.0 + x*(0.5+x/6.0)
	}
	return math.Expm1(x) / x
}

// ComputeSecuritizationTrancheRWA evaluates a single securitization tranche under Basel III CRE44 (SEC-IRBA)
// or CRE41 (SEC-SA), including CRE40.66 STC p-scaling and 15% non-STC / 10% STC risk-weight floors.
func ComputeSecuritizationTrancheRWA(in SecuritizationTrancheInput) (*SecuritizationTrancheResult, error) {
	tid := strings.TrimSpace(in.TrancheID)
	if tid == "" {
		return nil, fmt.Errorf("%w: tranche_id is required", ErrInvalidSecuritizationInput)
	}
	if in.Currency != "" {
		if _, err := CurrencyMinorDigits(strings.ToUpper(strings.TrimSpace(in.Currency))); err != nil {
			return nil, fmt.Errorf("%w: tranche %q currency: %v", ErrInvalidSecuritizationInput, tid, err)
		}
	}
	if in.ExposureEADMinor <= 0 {
		return nil, fmt.Errorf("%w: tranche %q exposure_ead_minor (%d) must be > 0", ErrInvalidSecuritizationInput, tid, in.ExposureEADMinor)
	}
	if math.IsNaN(in.AttachmentPoint) || math.IsNaN(in.DetachmentPoint) ||
		in.AttachmentPoint < 0 || in.AttachmentPoint >= 1.0 ||
		in.DetachmentPoint <= in.AttachmentPoint || in.DetachmentPoint > 1.0 {
		return nil, fmt.Errorf("%w: tranche %q invalid attachment/detachment [%.6f, %.6f]",
			ErrInvalidSecuritizationInput, tid, in.AttachmentPoint, in.DetachmentPoint)
	}

	A := in.AttachmentPoint
	D := in.DetachmentPoint
	T := D - A

	isSenior := D >= 1.0-1e-12
	if in.IsSenior != nil {
		isSenior = *in.IsSenior
	}

	poolType := SecPoolWholesale
	if strings.TrimSpace(string(in.PoolType)) != "" {
		switch strings.ToUpper(strings.TrimSpace(string(in.PoolType))) {
		case "WHOLESALE", "CORP", "CORPORATE":
			poolType = SecPoolWholesale
		case "RETAIL", "RMBS", "ABS_RETAIL":
			poolType = SecPoolRetail
		default:
			return nil, fmt.Errorf("%w: tranche %q unsupported pool_type %q", ErrInvalidSecuritizationInput, tid, in.PoolType)
		}
	}

	rawApp := strings.ToUpper(strings.TrimSpace(string(in.Approach)))
	rawApp = strings.ReplaceAll(rawApp, "_", "-")
	var approach SecuritizationApproach
	switch rawApp {
	case "SEC-IRBA", "IRBA":
		approach = SecApproachIRBA
	case "SEC-SA", "SA":
		approach = SecApproachSA
	default:
		return nil, fmt.Errorf("%w: tranche %q unsupported approach %q", ErrInvalidSecuritizationInput, tid, in.Approach)
	}

	mt := in.EffectiveMaturityYears
	if math.IsNaN(mt) || math.IsInf(mt, 0) || mt < 0 {
		return nil, fmt.Errorf("%w: tranche %q invalid effective_maturity %v", ErrInvalidSecuritizationInput, tid, mt)
	}
	if approach == SecApproachIRBA && mt <= 0 {
		return nil, fmt.Errorf("%w: tranche %q SEC-IRBA requires effective_maturity > 0", ErrInvalidSecuritizationInput, tid)
	}
	if mt == 0 {
		mt = 1.0
	}
	// CRE40.46 maturity floor 1.0 year and cap 5.0 years.
	if mt < 1.0 {
		mt = 1.0
	} else if mt > 5.0 {
		mt = 5.0
	}

	var capK float64
	var pParam float64

	switch approach {
	case SecApproachIRBA:
		if math.IsNaN(in.KIRB) || in.KIRB <= 0 || in.KIRB >= 1.0 {
			return nil, fmt.Errorf("%w: tranche %q SEC-IRBA requires k_irb in (0, 1), got %v",
				ErrInvalidSecuritizationInput, tid, in.KIRB)
		}
		capK = in.KIRB

		nPool := in.EffectivePoolExposuresN
		lgdPool := in.PoolExposureWeightedLGD
		if poolType == SecPoolWholesale {
			if math.IsNaN(nPool) || math.IsInf(nPool, 0) || nPool < 1.0 {
				return nil, fmt.Errorf("%w: tranche %q wholesale SEC-IRBA requires effective_pool_exposures_n >= 1, got %v",
					ErrInvalidSecuritizationInput, tid, nPool)
			}
			if math.IsNaN(lgdPool) || lgdPool <= 0 || lgdPool > 1.0 {
				return nil, fmt.Errorf("%w: tranche %q wholesale SEC-IRBA requires pool_exposure_weighted_lgd in (0, 1], got %v",
					ErrInvalidSecuritizationInput, tid, lgdPool)
			}
		} else {
			if math.IsNaN(nPool) || nPool < 0 || math.IsNaN(lgdPool) || lgdPool < 0 || lgdPool > 1.0 {
				return nil, fmt.Errorf("%w: tranche %q invalid retail pool N/LGD", ErrInvalidSecuritizationInput, tid)
			}
			if nPool == 0 {
				nPool = 100.0 // B_c = 0 for retail in CRE44.14 Table 1
			}
		}

		// CRE44.14 Table 1 supervisory coefficients (A_c, B_c, C_c, D_c, E_c).
		var cA, cB, cC, cD, cE float64
		if poolType == SecPoolRetail {
			if isSenior {
				cA, cB, cC, cD, cE = 0.00, 0.00, -7.48, 0.00, 0.07
			} else {
				cA, cB, cC, cD, cE = 0.00, 0.00, -5.78, 0.00, 0.07
			}
		} else if nPool >= 25.0 {
			if isSenior {
				cA, cB, cC, cD, cE = 0.00, 3.56, -1.85, 0.55, 0.07
			} else {
				cA, cB, cC, cD, cE = 0.11, 2.61, -2.91, 0.68, 0.07
			}
		} else {
			if isSenior {
				cA, cB, cC, cD, cE = 0.11, 1.54, -2.57, 0.97, 0.07
			} else {
				cA, cB, cC, cD, cE = 0.22, 2.35, -2.46, 0.48, 0.07
			}
		}

		rawLinear := cA + (cB / nPool) + cC*capK + cD*lgdPool + cE*mt
		if in.IsSTC {
			// CRE44.29: STC securitizations scale the supervisory formula by 0.5 subject to the 0.30 floor.
			rawLinear *= 0.5
		}
		pParam = math.Max(0.3, rawLinear)

	case SecApproachSA:
		if math.IsNaN(in.KSA) || in.KSA <= 0 || in.KSA >= 1.0 {
			return nil, fmt.Errorf("%w: tranche %q SEC-SA requires k_sa in (0, 1), got %v",
				ErrInvalidSecuritizationInput, tid, in.KSA)
		}
		if math.IsNaN(in.DelinquencyRatioW) || in.DelinquencyRatioW < 0 || in.DelinquencyRatioW > 1.0 {
			return nil, fmt.Errorf("%w: tranche %q SEC-SA requires delinquency_ratio_w in [0, 1], got %v",
				ErrInvalidSecuritizationInput, tid, in.DelinquencyRatioW)
		}
		// CRE41.6: K_A = (1 - W) * K_SA + W * 0.5
		capK = (1.0-in.DelinquencyRatioW)*in.KSA + 0.5*in.DelinquencyRatioW
		if in.IsSTC {
			pParam = 0.5 // CRE41.22
		} else {
			pParam = 1.0 // CRE41.12
		}
	}

	rwFloor := BaselSecNonSTCFloor
	if in.IsSTC {
		rwFloor = BaselSecSTCFloor
	}

	var kSSFA float64
	var deductFrac float64
	var unflooredRW float64

	if D <= capK {
		// CRE44.19 / CRE41.13: Tranche completely below K receives 1250% risk weight.
		deductFrac = 1.0
		kSSFA = 1.0
		unflooredRW = BaselSecMaxRiskWeight
	} else {
		// K_SSFA(K) = (exp(a*u) - exp(a*l)) / (a*(u - l))
		//           = exp(a*l) * (exp(a*(u - l)) - 1) / (a*(u - l))
		// where a = -1 / (p * K), u = D - K > 0, l = max(A - K, 0).
		a := -1.0 / (pParam * capK)
		u := D - capK
		l := math.Max(A-capK, 0.0)
		span := u - l
		kSSFA = math.Exp(a*l) * evalExpm1OverX(a*span)

		if A >= capK {
			// CRE44.20 / CRE41.14: Entire tranche is at or above K.
			deductFrac = 0.0
			unflooredRW = 12.5 * kSSFA
		} else {
			// CRE44.23 / CRE41.15: Tranche straddles K (A < K < D).
			deductFrac = (capK - A) / T
			ssfaFrac := (D - capK) / T
			unflooredRW = deductFrac*BaselSecMaxRiskWeight + ssfaFrac*(12.5*kSSFA)
		}
	}

	effectiveRW := math.Min(BaselSecMaxRiskWeight, math.Max(rwFloor, unflooredRW))
	rwaMinor, err := v14ScaleMinorByFloat(in.ExposureEADMinor, effectiveRW)
	if err != nil {
		return nil, err
	}
	capChargeMinor := RoundBigQuoRem(
		new(big.Int).Mul(big.NewInt(rwaMinor), big.NewInt(8)),
		big.NewInt(100),
		RoundHalfEven,
	).Int64()
	rwBps, err := v14ScaleMinorByFloat(10_000, effectiveRW)
	if err != nil {
		return nil, err
	}

	return &SecuritizationTrancheResult{
		TrancheID:              tid,
		PoolID:                 strings.TrimSpace(in.PoolID),
		Approach:               approach,
		PoolType:               poolType,
		IsSTC:                  in.IsSTC,
		IsSenior:               isSenior,
		ExposureEADMinor:       in.ExposureEADMinor,
		AttachmentPoint:        A,
		DetachmentPoint:        D,
		Thickness:              T,
		EffectiveMaturityYears: mt,
		CapitalThresholdK:      capK,
		SupervisoryP:           pParam,
		KSSFA:                  kSSFA,
		DeductionPortion:       deductFrac,
		RiskWeightFloor:        rwFloor,
		UnflooredRiskWeight:    unflooredRW,
		RiskWeight:             effectiveRW,
		RiskWeightPct:          effectiveRW * 100.0,
		RiskWeightBps:          rwBps,
		RWAMinor:               rwaMinor,
		CapitalChargeMinor:     capChargeMinor,
	}, nil
}

// ComputeBaselSecuritizationRWA evaluates a portfolio of securitization exposures under Basel III CRE40–CRE44
// (SEC-IRBA and SEC-SA), returning tranche-level risk weights, exact minor-unit RWA, and a deterministic SHA-256 audit hash.
func ComputeBaselSecuritizationRWA(in SecuritizationPortfolioInput) (*SecuritizationPortfolioReport, error) {
	ccy := strings.ToUpper(strings.TrimSpace(in.ReportingCurrency))
	if ccy == "" {
		ccy = "USD"
	}
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %v", ErrInvalidSecuritizationInput, err)
	}
	if len(in.Tranches) == 0 {
		return nil, fmt.Errorf("%w: at least one securitization tranche is required", ErrInvalidSecuritizationInput)
	}

	results := make([]SecuritizationTrancheResult, len(in.Tranches))
	var totalEAD, totalRWA, totalCap int64
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "CRE40-44|%s|%s|%d|", strings.TrimSpace(in.PortfolioID), ccy, len(in.Tranches))

	for i, tr := range in.Tranches {
		if tr.Currency != "" && strings.ToUpper(strings.TrimSpace(tr.Currency)) != ccy {
			return nil, fmt.Errorf("%w: tranche %q currency %q != reporting_currency %q",
				ErrInvalidSecuritizationInput, tr.TrancheID, tr.Currency, ccy)
		}
		res, err := ComputeSecuritizationTrancheRWA(tr)
		if err != nil {
			return nil, err
		}
		results[i] = *res
		totalEAD += res.ExposureEADMinor
		totalRWA += res.RWAMinor
		totalCap += res.CapitalChargeMinor
		_, _ = fmt.Fprintf(h, "%s:%s:%t:%d:%d:%d;",
			res.TrancheID, res.Approach, res.IsSTC, res.ExposureEADMinor, res.RiskWeightBps, res.RWAMinor)
	}

	var avgRWPct float64
	if totalEAD > 0 {
		avgRWPct = (float64(totalRWA) / float64(totalEAD)) * 100.0
	}

	return &SecuritizationPortfolioReport{
		PortfolioID:                  strings.TrimSpace(in.PortfolioID),
		ReportingCurrency:            ccy,
		TotalExposureEADMinor:        totalEAD,
		TotalRWAMinor:                totalRWA,
		TotalCapitalChargeMinor:      totalCap,
		WeightedAverageRiskWeightPct: avgRWPct,
		Tranches:                     results,
		AuditHashHex:                 hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 2. Basel III RBC25 Consolidated 72.5% Output Floor & Capital Adequacy Stack
// ============================================================================

// BaselModelledRWAComponents holds internal-model / unfloored Pillar-1 RWA components in minor units.
type BaselModelledRWAComponents struct {
	CreditIRB          int64 `json:"credit_irb"`
	MarketIMA_FRTB     int64 `json:"market_ima_frtb"`
	CVA                int64 `json:"cva"`
	SecuritizationIRBA int64 `json:"securitization_irba"`
	OpRiskSMA          int64 `json:"op_risk_sma"`
}

// BaselStandardizedRWAComponents holds Standardized Approach Pillar-1 RWA counterparts in minor units.
type BaselStandardizedRWAComponents struct {
	CreditSA         int64 `json:"credit_sa"`
	MarketSA         int64 `json:"market_sa"`
	CVASA            int64 `json:"cva_sa"`
	SecuritizationSA int64 `json:"securitization_sa"`
	OpRiskSMA        int64 `json:"op_risk_sma"`
}

// BaselOutputFloorCapitalInput configures Basel III RBC20 / RBC25 / RBC30 consolidated Output Floor,
// CET1 / Tier 1 / Total Capital ratios, and Maximum Distributable Amount (MDA) trigger headroom.
type BaselOutputFloorCapitalInput struct {
	EntityID                    string                         `json:"entity_id,omitempty"`
	ReportingCurrency           string                         `json:"reporting_currency"`
	ModelledRWA                 BaselModelledRWAComponents     `json:"modelled_rwa"`
	StandardizedRWA             BaselStandardizedRWAComponents `json:"standardized_rwa"`
	FloorRate                   float64                        `json:"floor_rate,omitempty"` // [0.50, 0.725]; 0 defaults to 0.725
	CET1Minor                   int64                          `json:"cet1_minor"`
	AT1Minor                    int64                          `json:"at1_minor"`
	Tier2Minor                  int64                          `json:"tier2_minor"`
	CapitalConservationBuffer   float64                        `json:"capital_conservation_buffer,omitempty"` // default 0.025 (2.5%)
	AllowZeroConservationBuffer bool                           `json:"allow_zero_conservation_buffer,omitempty"`
	CountercyclicalBuffer       float64                        `json:"countercyclical_buffer,omitempty"` // e.g. 0.00 .. 0.025
	GSIBBuffer                  float64                        `json:"gsib_buffer,omitempty"`            // e.g. 0.01 .. 0.035
	Pillar2CET1Requirement      float64                        `json:"pillar2_cet1_requirement,omitempty"`
}

// BaselOutputFloorCapitalReport reports unfloored vs. floored RWA, output-floor add-on, capital ratios,
// and Basel III RBC30 Maximum Distributable Amount (MDA) trigger headroom and payout restriction quartile.
type BaselOutputFloorCapitalReport struct {
	EntityID                     string  `json:"entity_id,omitempty"`
	ReportingCurrency            string  `json:"reporting_currency"`
	FloorRate                    float64 `json:"floor_rate"`
	FloorRateBps                 int64   `json:"floor_rate_bps"`
	UnflooredRWA                 int64   `json:"unfloored_rwa"`
	StandardizedRWA              int64   `json:"standardized_rwa"`
	FlooredStandardizedBenchmark int64   `json:"floored_standardized_benchmark"`
	FlooredRWA                   int64   `json:"floored_rwa"`
	OutputFloorAddOn             int64   `json:"output_floor_add_on"`
	IsFloorBinding               bool    `json:"is_floor_binding"`
	CET1Minor                    int64   `json:"cet1_minor"`
	AT1Minor                     int64   `json:"at1_minor"`
	Tier1Minor                   int64   `json:"tier1_minor"`
	Tier2Minor                   int64   `json:"tier2_minor"`
	TotalCapitalMinor            int64   `json:"total_capital_minor"`
	CET1Ratio                    float64 `json:"cet1_ratio"`
	CET1RatioBps                 int64   `json:"cet1_ratio_bps"`
	Tier1Ratio                   float64 `json:"tier1_ratio"`
	Tier1RatioBps                int64   `json:"tier1_ratio_bps"`
	TotalCapitalRatio            float64 `json:"total_capital_ratio"`
	TotalCapitalRatioBps         int64   `json:"total_capital_ratio_bps"`
	UnflooredCET1Ratio           float64 `json:"unfloored_cet1_ratio"`
	CombinedBufferRate           float64 `json:"combined_buffer_rate"`
	CombinedBufferRequiredMinor  int64   `json:"combined_buffer_required_minor"`
	CET1AvailableForBuffersMinor int64   `json:"cet1_available_for_buffers_minor"`
	MDATriggerCET1RequiredMinor  int64   `json:"mda_trigger_cet1_required_minor"`
	MDATriggerRatio              float64 `json:"mda_trigger_ratio"`
	MDATriggerHeadroomMinor      int64   `json:"mda_trigger_headroom_minor"`
	MDATriggerHeadroomRatio      float64 `json:"mda_trigger_headroom_ratio"`
	MDATriggerHeadroomBps        int64   `json:"mda_trigger_headroom_bps"`
	MDARestrictionTriggered      bool    `json:"mda_restriction_triggered"`
	MDADistributableFactorPct    int     `json:"mda_distributable_factor_pct"`
	Pillar1MinimumsCompliant     bool    `json:"pillar1_minimums_compliant"`
	AuditHashHex                 string  `json:"audit_hash_hex"`
}

// ComputeBaselOutputFloorCapitalStack evaluates the Basel III RBC25 consolidated Output Floor (50%..72.5%
// transitional/steady-state), Tiered Capital Adequacy Stack, and RBC30 Maximum Distributable Amount (MDA) headroom.
func ComputeBaselOutputFloorCapitalStack(in BaselOutputFloorCapitalInput) (*BaselOutputFloorCapitalReport, error) {
	ccy := strings.ToUpper(strings.TrimSpace(in.ReportingCurrency))
	if ccy == "" {
		ccy = "USD"
	}
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %v", ErrInvalidBaselOutputFloor, err)
	}

	m := in.ModelledRWA
	if m.CreditIRB < 0 || m.MarketIMA_FRTB < 0 || m.CVA < 0 || m.SecuritizationIRBA < 0 || m.OpRiskSMA < 0 {
		return nil, fmt.Errorf("%w: modelled RWA components cannot be negative", ErrInvalidBaselOutputFloor)
	}
	s := in.StandardizedRWA
	if s.CreditSA < 0 || s.MarketSA < 0 || s.CVASA < 0 || s.SecuritizationSA < 0 || s.OpRiskSMA < 0 {
		return nil, fmt.Errorf("%w: standardized RWA components cannot be negative", ErrInvalidBaselOutputFloor)
	}
	if in.CET1Minor < 0 || in.AT1Minor < 0 || in.Tier2Minor < 0 {
		return nil, fmt.Errorf("%w: capital tiers (CET1, AT1, Tier2) cannot be negative", ErrInvalidBaselOutputFloor)
	}

	floorRate := in.FloorRate
	if floorRate == 0 {
		floorRate = BaselFinalOutputFloorRate
	}
	if math.IsNaN(floorRate) || floorRate < BaselMinTransitionalOutputFloorRate-1e-12 || floorRate > BaselFinalOutputFloorRate+1e-12 {
		return nil, fmt.Errorf("%w: floor_rate %.6f must be in [0.50, 0.725]", ErrInvalidBaselOutputFloor, floorRate)
	}

	ccb := in.CapitalConservationBuffer
	if ccb == 0 && !in.AllowZeroConservationBuffer {
		ccb = BaselDefaultConservationBufferRate
	}
	if math.IsNaN(ccb) || ccb < 0 || math.IsNaN(in.CountercyclicalBuffer) || in.CountercyclicalBuffer < 0 ||
		math.IsNaN(in.GSIBBuffer) || in.GSIBBuffer < 0 || math.IsNaN(in.Pillar2CET1Requirement) || in.Pillar2CET1Requirement < 0 {
		return nil, fmt.Errorf("%w: regulatory buffer rates cannot be negative or NaN", ErrInvalidBaselOutputFloor)
	}

	// Sum RWA stacks via big.Int to guard against int64 overflow.
	unflooredBig := new(big.Int)
	for _, x := range []int64{m.CreditIRB, m.MarketIMA_FRTB, m.CVA, m.SecuritizationIRBA, m.OpRiskSMA} {
		unflooredBig.Add(unflooredBig, big.NewInt(x))
	}
	stdBig := new(big.Int)
	for _, x := range []int64{s.CreditSA, s.MarketSA, s.CVASA, s.SecuritizationSA, s.OpRiskSMA} {
		stdBig.Add(stdBig, big.NewInt(x))
	}
	if !unflooredBig.IsInt64() || !stdBig.IsInt64() {
		return nil, ErrArithmeticOverflow
	}
	unflooredRWA := unflooredBig.Int64()
	standardizedRWA := stdBig.Int64()

	floorBenchmark, err := v14ScaleMinorByFloat(standardizedRWA, floorRate)
	if err != nil {
		return nil, err
	}

	flooredRWA := unflooredRWA
	isBinding := false
	var addOn int64
	if floorBenchmark > unflooredRWA {
		flooredRWA = floorBenchmark
		addOn = floorBenchmark - unflooredRWA
		isBinding = true
	}
	if flooredRWA <= 0 {
		return nil, fmt.Errorf("%w: floored RWA must be strictly positive (got %d)", ErrInvalidBaselOutputFloor, flooredRWA)
	}

	tier1Minor := in.CET1Minor + in.AT1Minor
	totalCapMinor := tier1Minor + in.Tier2Minor

	ratioBps := func(num, den int64) int64 {
		return RoundBigQuoRem(new(big.Int).Mul(big.NewInt(num), big.NewInt(10_000)), big.NewInt(den), RoundHalfEven).Int64()
	}

	cet1Ratio := float64(in.CET1Minor) / float64(flooredRWA)
	tier1Ratio := float64(tier1Minor) / float64(flooredRWA)
	totalCapRatio := float64(totalCapMinor) / float64(flooredRWA)
	var unflooredCET1Ratio float64
	if unflooredRWA > 0 {
		unflooredCET1Ratio = float64(in.CET1Minor) / float64(unflooredRWA)
	}

	// RBC30.5: CET1 must first satisfy the 4.5% CET1 minimum (+ Pillar 2 CET1) AND fill any AT1 shortfall
	// below the 6.0% Tier 1 minimum and any Tier 2 shortfall below the 8.0% Total Capital minimum before
	// excess CET1 counts toward the Combined Buffer Requirement (CBR).
	minCET1Req, err := v14ScaleMinorByFloat(flooredRWA, 0.045+in.Pillar2CET1Requirement)
	if err != nil {
		return nil, err
	}
	minTier1Req, err := v14ScaleMinorByFloat(flooredRWA, 0.060+in.Pillar2CET1Requirement)
	if err != nil {
		return nil, err
	}
	minTotalReq, err := v14ScaleMinorByFloat(flooredRWA, 0.080+in.Pillar2CET1Requirement)
	if err != nil {
		return nil, err
	}

	cet1UsedForMin := minCET1Req
	if needT1 := minTier1Req - in.AT1Minor; needT1 > cet1UsedForMin {
		cet1UsedForMin = needT1
	}
	if needTot := minTotalReq - in.AT1Minor - in.Tier2Minor; needTot > cet1UsedForMin {
		cet1UsedForMin = needTot
	}

	pillar1Compliant := in.CET1Minor >= minCET1Req && tier1Minor >= minTier1Req && totalCapMinor >= minTotalReq
	cet1AvailBuffers := in.CET1Minor - cet1UsedForMin

	cbrRate := ccb + in.CountercyclicalBuffer + in.GSIBBuffer
	cbrRequiredMinor, err := v14ScaleMinorByFloat(flooredRWA, cbrRate)
	if err != nil {
		return nil, err
	}

	mdaTriggerCET1Minor := cet1UsedForMin + cbrRequiredMinor
	mdaTriggerRatio := float64(mdaTriggerCET1Minor) / float64(flooredRWA)
	headroomMinor := in.CET1Minor - mdaTriggerCET1Minor
	headroomRatio := float64(headroomMinor) / float64(flooredRWA)
	headroomBps := ratioBps(headroomMinor, flooredRWA)

	mdaTriggered := headroomMinor < 0 || !pillar1Compliant
	mdaFactorPct := 100
	if !pillar1Compliant || cet1AvailBuffers <= 0 {
		mdaFactorPct = 0
	} else if cbrRequiredMinor > 0 && cet1AvailBuffers < cbrRequiredMinor {
		// Basel III RBC30.15 quartiles of CBR:
		// Q1: [0, 25%] -> 0%, Q2: (25%, 50%] -> 20%, Q3: (50%, 75%] -> 40%, Q4: (75%, 100%) -> 60%.
		// Compare 4 * cet1AvailBuffers against {1, 2, 3} * cbrRequiredMinor in exact big.Int arithmetic.
		fourAvail := new(big.Int).Mul(big.NewInt(cet1AvailBuffers), big.NewInt(4))
		q1 := big.NewInt(cbrRequiredMinor)
		q2 := new(big.Int).Mul(q1, big.NewInt(2))
		q3 := new(big.Int).Mul(q1, big.NewInt(3))
		switch {
		case fourAvail.Cmp(q1) <= 0:
			mdaFactorPct = 0
		case fourAvail.Cmp(q2) <= 0:
			mdaFactorPct = 20
		case fourAvail.Cmp(q3) <= 0:
			mdaFactorPct = 40
		default:
			mdaFactorPct = 60
		}
	}

	floorRateBps, _ := v14ScaleMinorByFloat(10_000, floorRate)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "RBC25|%s|%s|%d|%d|%d|%d|%d|%d|%d|%d",
		strings.TrimSpace(in.EntityID), ccy, floorRateBps, unflooredRWA, standardizedRWA,
		flooredRWA, in.CET1Minor, in.AT1Minor, in.Tier2Minor, headroomMinor)

	return &BaselOutputFloorCapitalReport{
		EntityID:                     strings.TrimSpace(in.EntityID),
		ReportingCurrency:            ccy,
		FloorRate:                    floorRate,
		FloorRateBps:                 floorRateBps,
		UnflooredRWA:                 unflooredRWA,
		StandardizedRWA:              standardizedRWA,
		FlooredStandardizedBenchmark: floorBenchmark,
		FlooredRWA:                   flooredRWA,
		OutputFloorAddOn:             addOn,
		IsFloorBinding:               isBinding,
		CET1Minor:                    in.CET1Minor,
		AT1Minor:                     in.AT1Minor,
		Tier1Minor:                   tier1Minor,
		Tier2Minor:                   in.Tier2Minor,
		TotalCapitalMinor:            totalCapMinor,
		CET1Ratio:                    cet1Ratio,
		CET1RatioBps:                 ratioBps(in.CET1Minor, flooredRWA),
		Tier1Ratio:                   tier1Ratio,
		Tier1RatioBps:                ratioBps(tier1Minor, flooredRWA),
		TotalCapitalRatio:            totalCapRatio,
		TotalCapitalRatioBps:         ratioBps(totalCapMinor, flooredRWA),
		UnflooredCET1Ratio:           unflooredCET1Ratio,
		CombinedBufferRate:           cbrRate,
		CombinedBufferRequiredMinor:  cbrRequiredMinor,
		CET1AvailableForBuffersMinor: cet1AvailBuffers,
		MDATriggerCET1RequiredMinor:  mdaTriggerCET1Minor,
		MDATriggerRatio:              mdaTriggerRatio,
		MDATriggerHeadroomMinor:      headroomMinor,
		MDATriggerHeadroomRatio:      headroomRatio,
		MDATriggerHeadroomBps:        headroomBps,
		MDARestrictionTriggered:      mdaTriggered,
		MDADistributableFactorPct:    mdaFactorPct,
		Pillar1MinimumsCompliant:     pillar1Compliant,
		AuditHashHex:                 hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// ============================================================================
// 3A. ISO 20022 colr.016.001.05 CollateralAndExposureReportV05 (Triparty)
// ============================================================================

// Colr016CollateralLot represents an individual security or cash lot held in triparty collateral custody.
type Colr016CollateralLot struct {
	CollateralID                 string `json:"collateral_id"`
	AssetType                    string `json:"asset_type"` // "SECU" or "CASH"
	ISIN                         string `json:"isin,omitempty"`
	Description                  string `json:"description,omitempty"`
	SafekeepingAccountID         string `json:"safekeeping_account_id,omitempty"`
	QuantityUnits                int64  `json:"quantity_units,omitempty"`
	LotCurrency                  string `json:"lot_currency"`
	GrossMarketValueMinor        int64  `json:"gross_market_value_minor"`
	FXRateScaled                 int64  `json:"fx_rate_scaled,omitempty"` // FXRateScale = 10^8 (1 LotCurrency major -> ValuationCurrency major)
	HaircutBps                   int64  `json:"haircut_bps"`              // [0, 10000)
	GrossValueValuationCcyMinor  int64  `json:"gross_value_valuation_ccy_minor"`
	PostHaircutValuationCcyMinor int64  `json:"post_haircut_valuation_ccy_minor"`
}

// CollateralAndExposureReportV05 models an ISO 20022 colr.016.001.05 Triparty Collateral & Exposure Valuation Report.
type CollateralAndExposureReportV05 struct {
	ReportID                        string                 `json:"report_id"`
	ReportDateTime                  time.Time              `json:"report_date_time"`
	ValuationDate                   string                 `json:"valuation_date"`
	Frequency                       string                 `json:"frequency"` // e.g. "DAIL", "INTR"
	AgreementID                     string                 `json:"agreement_id"`
	CollateralAccountID             string                 `json:"collateral_account_id"`
	ValuationCurrency               string                 `json:"valuation_currency"`
	CollateralGiverBIC              string                 `json:"collateral_giver_bic"`
	CollateralGiverName             string                 `json:"collateral_giver_name,omitempty"`
	CollateralTakerBIC              string                 `json:"collateral_taker_bic"`
	CollateralTakerName             string                 `json:"collateral_taker_name,omitempty"`
	TripartyAgentBIC                string                 `json:"triparty_agent_bic"`
	TripartyAgentName               string                 `json:"triparty_agent_name,omitempty"`
	RequiredMarginMinor             int64                  `json:"required_margin_minor"`
	CollateralLots                  []Colr016CollateralLot `json:"collateral_lots"`
	TotalGrossCollateralMinor       int64                  `json:"total_gross_collateral_minor"`
	TotalPostHaircutCollateralMinor int64                  `json:"total_post_haircut_collateral_minor"`
	MarginSurplusDeficitMinor       int64                  `json:"margin_surplus_deficit_minor"` // >0 surplus, <0 deficit
	CollateralStatus                string                 `json:"collateral_status"`            // "SURPLUS", "DEFICIT", "BALANCED"
}

func v14ConvertAndHaircutLot(
	grossLotMinor int64,
	lotCcy string,
	valCcy string,
	fxScaled int64,
	haircutBps int64,
) (grossValMinor int64, postHaircutMinor int64, effectiveFX int64, err error) {
	lotDigits, err := CurrencyMinorDigits(lotCcy)
	if err != nil {
		return 0, 0, 0, err
	}
	valDigits, err := CurrencyMinorDigits(valCcy)
	if err != nil {
		return 0, 0, 0, err
	}
	if grossLotMinor < 0 {
		return 0, 0, 0, fmt.Errorf("%w: gross_market_value_minor (%d) must be >= 0", ErrInvalidColr016, grossLotMinor)
	}
	if haircutBps < 0 || haircutBps >= 10_000 {
		return 0, 0, 0, fmt.Errorf("%w: haircut_bps (%d) must be in [0, 10000)", ErrInvalidColr016, haircutBps)
	}
	if lotCcy == valCcy {
		if fxScaled == 0 {
			fxScaled = FXRateScale
		}
		if fxScaled != FXRateScale {
			return 0, 0, 0, fmt.Errorf("%w: same-currency lot (%s) requires FXRateScaled == %d", ErrInvalidColr016, lotCcy, FXRateScale)
		}
	} else if fxScaled <= 0 {
		return 0, 0, 0, fmt.Errorf("%w: cross-currency lot (%s -> %s) requires positive FXRateScaled", ErrInvalidColr016, lotCcy, valCcy)
	}

	// Gross valuation in ValuationCurrency: grossLotMinor * fxScaled * 10^valDigits / (FXRateScale * 10^lotDigits)
	numGross := big.NewInt(grossLotMinor)
	numGross.Mul(numGross, big.NewInt(fxScaled))
	if valDigits > 0 {
		numGross.Mul(numGross, pow10Big(valDigits))
	}
	denGross := big.NewInt(FXRateScale)
	if lotDigits > 0 {
		denGross.Mul(denGross, pow10Big(lotDigits))
	}
	gBig := RoundBigQuoRem(numGross, denGross, RoundHalfEven)
	if !gBig.IsInt64() {
		return 0, 0, 0, ErrArithmeticOverflow
	}

	// Single-step exact post-haircut valuation: numGross * (10000 - haircutBps) / (denGross * 10000)
	numPost := new(big.Int).Mul(numGross, big.NewInt(10_000-haircutBps))
	denPost := new(big.Int).Mul(denGross, big.NewInt(10_000))
	pBig := RoundBigQuoRem(numPost, denPost, RoundHalfEven)
	if !pBig.IsInt64() {
		return 0, 0, 0, ErrArithmeticOverflow
	}
	return gBig.Int64(), pBig.Int64(), fxScaled, nil
}

// EvaluateTripartyCollateralValuation validates a CollateralAndExposureReportV05 input, computes exact
// banker's-rounded cross-currency gross & post-haircut collateral valuations per lot, aggregates portfolio totals,
// and determines triparty margin surplus or deficit.
func EvaluateTripartyCollateralValuation(in CollateralAndExposureReportV05) (*CollateralAndExposureReportV05, error) {
	rptID := strings.TrimSpace(in.ReportID)
	agID := strings.TrimSpace(in.AgreementID)
	acctID := strings.TrimSpace(in.CollateralAccountID)
	if rptID == "" || agID == "" || acctID == "" {
		return nil, fmt.Errorf("%w: report_id, agreement_id, and collateral_account_id are required", ErrInvalidColr016)
	}
	valCcy := strings.ToUpper(strings.TrimSpace(in.ValuationCurrency))
	if _, err := CurrencyMinorDigits(valCcy); err != nil {
		return nil, fmt.Errorf("%w: valuation_currency: %v", ErrInvalidColr016, err)
	}
	giverBIC := strings.TrimSpace(in.CollateralGiverBIC)
	if err := ValidateBICFI(giverBIC); err != nil {
		return nil, fmt.Errorf("%w: collateral_giver_bic: %v", ErrInvalidColr016, err)
	}
	takerBIC := strings.TrimSpace(in.CollateralTakerBIC)
	if err := ValidateBICFI(takerBIC); err != nil {
		return nil, fmt.Errorf("%w: collateral_taker_bic: %v", ErrInvalidColr016, err)
	}
	agentBIC := strings.TrimSpace(in.TripartyAgentBIC)
	if err := ValidateBICFI(agentBIC); err != nil {
		return nil, fmt.Errorf("%w: triparty_agent_bic: %v", ErrInvalidColr016, err)
	}
	if in.RequiredMarginMinor < 0 {
		return nil, fmt.Errorf("%w: required_margin_minor (%d) must be >= 0", ErrInvalidColr016, in.RequiredMarginMinor)
	}
	if len(in.CollateralLots) == 0 {
		return nil, fmt.Errorf("%w: at least one collateral lot is required", ErrInvalidColr016)
	}

	rptTime := in.ReportDateTime.UTC()
	if in.ReportDateTime.IsZero() {
		rptTime = time.Date(2026, 11, 16, 17, 0, 0, 0, time.UTC)
	}
	valDt := strings.TrimSpace(in.ValuationDate)
	if valDt == "" {
		valDt = rptTime.Format("2006-01-02")
	} else {
		var err error
		valDt, err = parseISODateStrict(valDt, "ValuationDate")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
		}
	}
	freq := strings.ToUpper(strings.TrimSpace(in.Frequency))
	if freq == "" {
		freq = "DAIL"
	}

	lotsOut := make([]Colr016CollateralLot, len(in.CollateralLots))
	seenID := make(map[string]struct{}, len(in.CollateralLots))
	var sumGross, sumPost int64

	for i, lot := range in.CollateralLots {
		cid := strings.TrimSpace(lot.CollateralID)
		if cid == "" {
			return nil, fmt.Errorf("%w: lot %d missing collateral_id", ErrInvalidColr016, i)
		}
		if _, dup := seenID[cid]; dup {
			return nil, fmt.Errorf("%w: duplicate collateral_id %q", ErrInvalidColr016, cid)
		}
		seenID[cid] = struct{}{}

		atype := strings.ToUpper(strings.TrimSpace(lot.AssetType))
		if atype != "SECU" && atype != "CASH" {
			return nil, fmt.Errorf("%w: lot %q unsupported asset_type %q (want SECU or CASH)", ErrInvalidColr016, cid, lot.AssetType)
		}
		isin := strings.ToUpper(strings.TrimSpace(lot.ISIN))
		if atype == "SECU" {
			if err := ValidateISIN(isin); err != nil {
				return nil, fmt.Errorf("%w: lot %q ISIN: %v", ErrInvalidColr016, cid, err)
			}
			if lot.QuantityUnits <= 0 {
				return nil, fmt.Errorf("%w: SECU lot %q quantity_units (%d) must be > 0", ErrInvalidColr016, cid, lot.QuantityUnits)
			}
		}

		lotCcy := strings.ToUpper(strings.TrimSpace(lot.LotCurrency))
		grossVal, postVal, effFX, err := v14ConvertAndHaircutLot(lot.GrossMarketValueMinor, lotCcy, valCcy, lot.FXRateScaled, lot.HaircutBps)
		if err != nil {
			return nil, err
		}

		lotsOut[i] = Colr016CollateralLot{
			CollateralID:                 cid,
			AssetType:                    atype,
			ISIN:                         isin,
			Description:                  strings.TrimSpace(lot.Description),
			SafekeepingAccountID:         strings.TrimSpace(lot.SafekeepingAccountID),
			QuantityUnits:                lot.QuantityUnits,
			LotCurrency:                  lotCcy,
			GrossMarketValueMinor:        lot.GrossMarketValueMinor,
			FXRateScaled:                 effFX,
			HaircutBps:                   lot.HaircutBps,
			GrossValueValuationCcyMinor:  grossVal,
			PostHaircutValuationCcyMinor: postVal,
		}
		sumGross += grossVal
		sumPost += postVal
	}

	// Deterministic canonical ordering by CollateralID.
	sort.Slice(lotsOut, func(i, j int) bool {
		return lotsOut[i].CollateralID < lotsOut[j].CollateralID
	})

	surplusDeficit := sumPost - in.RequiredMarginMinor
	status := "BALANCED"
	if surplusDeficit > 0 {
		status = "SURPLUS"
	} else if surplusDeficit < 0 {
		status = "DEFICIT"
	}

	return &CollateralAndExposureReportV05{
		ReportID:                        rptID,
		ReportDateTime:                  rptTime,
		ValuationDate:                   valDt,
		Frequency:                       freq,
		AgreementID:                     agID,
		CollateralAccountID:             acctID,
		ValuationCurrency:               valCcy,
		CollateralGiverBIC:              giverBIC,
		CollateralGiverName:             strings.TrimSpace(in.CollateralGiverName),
		CollateralTakerBIC:              takerBIC,
		CollateralTakerName:             strings.TrimSpace(in.CollateralTakerName),
		TripartyAgentBIC:                agentBIC,
		TripartyAgentName:               strings.TrimSpace(in.TripartyAgentName),
		RequiredMarginMinor:             in.RequiredMarginMinor,
		CollateralLots:                  lotsOut,
		TotalGrossCollateralMinor:       sumGross,
		TotalPostHaircutCollateralMinor: sumPost,
		MarginSurplusDeficitMinor:       surplusDeficit,
		CollateralStatus:                status,
	}, nil
}

type xmlColr016RptParams struct {
	RptId      string `xml:"RptId"`
	RptDtAndTm string `xml:"RptDtAndTm"`
	ValtnDt    string `xml:"ValtnDt"`
	Frqcy      string `xml:"Frqcy"`
}

type xmlColr016Pgntn struct {
	PgNb      string `xml:"PgNb"`
	LastPgInd bool   `xml:"LastPgInd"`
}

type xmlColr016Oblgtn struct {
	PtyA       xmlColrParty `xml:"PtyA"`
	PtyB       xmlColrParty `xml:"PtyB"`
	TriptyAgt  xmlColrParty `xml:"TriptyAgt"`
	CollAcctId string       `xml:"CollAcctId"`
	ValtnCcy   string       `xml:"ValtnCcy"`
}

type xmlColr016Lot struct {
	CollId       string                  `xml:"CollId"`
	AsstTp       string                  `xml:"AsstTp"`
	ISIN         string                  `xml:"ISIN,omitempty"`
	Desc         string                  `xml:"Desc,omitempty"`
	SfkpgAcctId  string                  `xml:"SfkpgAcctId,omitempty"`
	QtyUnits     int64                   `xml:"QtyUnits,omitempty"`
	GrossMktVal  xmlActiveCurrencyAndAmt `xml:"GrossMktVal"`
	XchgRateScld int64                   `xml:"XchgRateScld"`
	HrcutBps     int64                   `xml:"HrcutBps"`
	GrossValRptg xmlActiveCurrencyAndAmt `xml:"GrossValRptg"`
	PstHrcutVal  xmlActiveCurrencyAndAmt `xml:"PstHrcutVal"`
}

type xmlColr016Summry struct {
	TtlGrossCollVal    xmlActiveCurrencyAndAmt `xml:"TtlGrossCollVal"`
	TtlPstHrcutCollVal xmlActiveCurrencyAndAmt `xml:"TtlPstHrcutCollVal"`
	ReqrdMrgnAmt       xmlActiveCurrencyAndAmt `xml:"ReqrdMrgnAmt"`
	MrgnSrplsDfctAmt   xmlActiveCurrencyAndAmt `xml:"MrgnSrplsDfctAmt"`
	SrplsDfctCdtDbtInd string                  `xml:"SrplsDfctCdtDbtInd"`
	CollSts            string                  `xml:"CollSts"`
}

type xmlColr016Root struct {
	RptParams xmlColr016RptParams `xml:"RptParams"`
	Pgntn     xmlColr016Pgntn     `xml:"Pgntn"`
	Oblgtn    xmlColr016Oblgtn    `xml:"Oblgtn"`
	Agrmt     xmlColrAgrmt        `xml:"Agrmt"`
	CollValtn []xmlColr016Lot     `xml:"CollValtn"`
	Summry    xmlColr016Summry    `xml:"Summry"`
}

type xmlColr016Document struct {
	XMLName        xml.Name       `xml:"Document"`
	Xmlns          string         `xml:"xmlns,attr"`
	CollAndXpsrRpt xmlColr016Root `xml:"CollAndXpsrRpt"`
}

// MarshalISO20022Colr016XML validates and deterministically marshals an ISO 20022 colr.016.001.05
// CollateralAndExposureReportV05 XML document.
func MarshalISO20022Colr016XML(rpt *CollateralAndExposureReportV05) ([]byte, error) {
	if rpt == nil {
		return nil, fmt.Errorf("%w: nil CollateralAndExposureReportV05", ErrInvalidColr016)
	}
	eval, err := EvaluateTripartyCollateralValuation(*rpt)
	if err != nil {
		return nil, err
	}
	valCcy := eval.ValuationCurrency

	xmlLots := make([]xmlColr016Lot, len(eval.CollateralLots))
	for i, lot := range eval.CollateralLots {
		gLotStr, err := FormatMinorAmount(lot.GrossMarketValueMinor, lot.LotCurrency)
		if err != nil {
			return nil, err
		}
		gRptStr, err := FormatMinorAmount(lot.GrossValueValuationCcyMinor, valCcy)
		if err != nil {
			return nil, err
		}
		pRptStr, err := FormatMinorAmount(lot.PostHaircutValuationCcyMinor, valCcy)
		if err != nil {
			return nil, err
		}
		xmlLots[i] = xmlColr016Lot{
			CollId:       lot.CollateralID,
			AsstTp:       lot.AssetType,
			ISIN:         lot.ISIN,
			Desc:         lot.Description,
			SfkpgAcctId:  lot.SafekeepingAccountID,
			QtyUnits:     lot.QuantityUnits,
			GrossMktVal:  xmlActiveCurrencyAndAmt{Ccy: lot.LotCurrency, Value: gLotStr},
			XchgRateScld: lot.FXRateScaled,
			HrcutBps:     lot.HaircutBps,
			GrossValRptg: xmlActiveCurrencyAndAmt{Ccy: valCcy, Value: gRptStr},
			PstHrcutVal:  xmlActiveCurrencyAndAmt{Ccy: valCcy, Value: pRptStr},
		}
	}

	totGrossStr, err := FormatMinorAmount(eval.TotalGrossCollateralMinor, valCcy)
	if err != nil {
		return nil, err
	}
	totPostStr, err := FormatMinorAmount(eval.TotalPostHaircutCollateralMinor, valCcy)
	if err != nil {
		return nil, err
	}
	reqStr, err := FormatMinorAmount(eval.RequiredMarginMinor, valCcy)
	if err != nil {
		return nil, err
	}

	absSD := eval.MarginSurplusDeficitMinor
	cdInd := "CRDT"
	if absSD < 0 {
		absSD = -absSD
		cdInd = "DBIT"
	}
	sdStr, err := FormatMinorAmount(absSD, valCcy)
	if err != nil {
		return nil, err
	}

	doc := xmlColr016Document{
		Xmlns: ISO20022Colr016Namespace,
		CollAndXpsrRpt: xmlColr016Root{
			RptParams: xmlColr016RptParams{
				RptId:      eval.ReportID,
				RptDtAndTm: eval.ReportDateTime.UTC().Format(time.RFC3339),
				ValtnDt:    eval.ValuationDate,
				Frqcy:      eval.Frequency,
			},
			Pgntn: xmlColr016Pgntn{PgNb: "1", LastPgInd: true},
			Oblgtn: xmlColr016Oblgtn{
				PtyA:       xmlColrParty{AnyBIC: eval.CollateralGiverBIC, Nm: eval.CollateralGiverName},
				PtyB:       xmlColrParty{AnyBIC: eval.CollateralTakerBIC, Nm: eval.CollateralTakerName},
				TriptyAgt:  xmlColrParty{AnyBIC: eval.TripartyAgentBIC, Nm: eval.TripartyAgentName},
				CollAcctId: eval.CollateralAccountID,
				ValtnCcy:   valCcy,
			},
			Agrmt: xmlColrAgrmt{
				AgrmtId: eval.AgreementID,
				BaseCcy: valCcy,
			},
			CollValtn: xmlLots,
			Summry: xmlColr016Summry{
				TtlGrossCollVal:    xmlActiveCurrencyAndAmt{Ccy: valCcy, Value: totGrossStr},
				TtlPstHrcutCollVal: xmlActiveCurrencyAndAmt{Ccy: valCcy, Value: totPostStr},
				ReqrdMrgnAmt:       xmlActiveCurrencyAndAmt{Ccy: valCcy, Value: reqStr},
				MrgnSrplsDfctAmt:   xmlActiveCurrencyAndAmt{Ccy: valCcy, Value: sdStr},
				SrplsDfctCdtDbtInd: cdInd,
				CollSts:            eval.CollateralStatus,
			},
		},
	}

	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	buf.Write(body)
	return buf.Bytes(), nil
}

// ParseISO20022Colr016XML parses and strictly verifies an ISO 20022 colr.016.001.05 XML document,
// enforcing namespace, BICFI/ISIN validity, per-lot post-haircut arithmetic, and summary surplus/deficit conservation.
func ParseISO20022Colr016XML(xmlBytes []byte) (*CollateralAndExposureReportV05, error) {
	var doc xmlColr016Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: xml decode: %v", ErrInvalidColr016, err)
	}
	if doc.XMLName.Space != ISO20022Colr016Namespace {
		return nil, fmt.Errorf("%w: unexpected namespace %q (want %q)",
			ErrInvalidColr016, doc.XMLName.Space, ISO20022Colr016Namespace)
	}

	r := doc.CollAndXpsrRpt
	rptDt, err := parseRFC3339Strict(r.RptParams.RptDtAndTm, "RptParams.RptDtAndTm")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
	}
	valCcy := strings.ToUpper(strings.TrimSpace(r.Oblgtn.ValtnCcy))
	if _, err := CurrencyMinorDigits(valCcy); err != nil {
		return nil, fmt.Errorf("%w: ValtnCcy: %v", ErrInvalidColr016, err)
	}

	reqMinor, err := parseColrAmountMatchingCurrency(r.Summry.ReqrdMrgnAmt, valCcy, "Summry.ReqrdMrgnAmt", false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
	}
	totGrossXML, err := parseColrAmountMatchingCurrency(r.Summry.TtlGrossCollVal, valCcy, "Summry.TtlGrossCollVal", false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
	}
	totPostXML, err := parseColrAmountMatchingCurrency(r.Summry.TtlPstHrcutCollVal, valCcy, "Summry.TtlPstHrcutCollVal", false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
	}
	sdAbsXML, err := parseColrAmountMatchingCurrency(r.Summry.MrgnSrplsDfctAmt, valCcy, "Summry.MrgnSrplsDfctAmt", false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
	}
	cdInd := strings.ToUpper(strings.TrimSpace(r.Summry.SrplsDfctCdtDbtInd))
	if cdInd != "CRDT" && cdInd != "DBIT" {
		return nil, fmt.Errorf("%w: invalid SrplsDfctCdtDbtInd %q", ErrInvalidColr016, r.Summry.SrplsDfctCdtDbtInd)
	}
	sdSignedXML := sdAbsXML
	if cdInd == "DBIT" {
		sdSignedXML = -sdAbsXML
	}

	lots := make([]Colr016CollateralLot, len(r.CollValtn))
	xmlPostByID := make(map[string]int64, len(r.CollValtn))
	for i, xl := range r.CollValtn {
		lotCcy := strings.ToUpper(strings.TrimSpace(xl.GrossMktVal.Ccy))
		if _, err := CurrencyMinorDigits(lotCcy); err != nil {
			return nil, fmt.Errorf("%w: lot %d GrossMktVal.Ccy: %v", ErrInvalidColr016, i, err)
		}
		gLotMinor, err := parseColrAmountMatchingCurrency(xl.GrossMktVal, lotCcy, "CollValtn.GrossMktVal", false)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
		}
		pValXML, err := parseColrAmountMatchingCurrency(xl.PstHrcutVal, valCcy, "CollValtn.PstHrcutVal", false)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidColr016, err)
		}
		xmlPostByID[strings.TrimSpace(xl.CollId)] = pValXML
		lots[i] = Colr016CollateralLot{
			CollateralID:          xl.CollId,
			AssetType:             xl.AsstTp,
			ISIN:                  xl.ISIN,
			Description:           xl.Desc,
			SafekeepingAccountID:  xl.SfkpgAcctId,
			QuantityUnits:         xl.QtyUnits,
			LotCurrency:           lotCcy,
			GrossMarketValueMinor: gLotMinor,
			FXRateScaled:          xl.XchgRateScld,
			HaircutBps:            xl.HrcutBps,
		}
	}

	eval, err := EvaluateTripartyCollateralValuation(CollateralAndExposureReportV05{
		ReportID:            r.RptParams.RptId,
		ReportDateTime:      rptDt,
		ValuationDate:       r.RptParams.ValtnDt,
		Frequency:           r.RptParams.Frqcy,
		AgreementID:         r.Agrmt.AgrmtId,
		CollateralAccountID: r.Oblgtn.CollAcctId,
		ValuationCurrency:   valCcy,
		CollateralGiverBIC:  r.Oblgtn.PtyA.AnyBIC,
		CollateralGiverName: r.Oblgtn.PtyA.Nm,
		CollateralTakerBIC:  r.Oblgtn.PtyB.AnyBIC,
		CollateralTakerName: r.Oblgtn.PtyB.Nm,
		TripartyAgentBIC:    r.Oblgtn.TriptyAgt.AnyBIC,
		TripartyAgentName:   r.Oblgtn.TriptyAgt.Nm,
		RequiredMarginMinor: reqMinor,
		CollateralLots:      lots,
	})
	if err != nil {
		return nil, err
	}

	for _, l := range eval.CollateralLots {
		if xmlPostByID[l.CollateralID] != l.PostHaircutValuationCcyMinor {
			return nil, fmt.Errorf("%w: lot %q post-haircut conservation mismatch (xml=%d != computed=%d)",
				ErrInvalidColr016, l.CollateralID, xmlPostByID[l.CollateralID], l.PostHaircutValuationCcyMinor)
		}
	}
	if totGrossXML != eval.TotalGrossCollateralMinor ||
		totPostXML != eval.TotalPostHaircutCollateralMinor ||
		sdSignedXML != eval.MarginSurplusDeficitMinor {
		return nil, fmt.Errorf("%w: summary conservation mismatch (gross=%d/%d post=%d/%d surplusDeficit=%d/%d)",
			ErrInvalidColr016, totGrossXML, eval.TotalGrossCollateralMinor,
			totPostXML, eval.TotalPostHaircutCollateralMinor, sdSignedXML, eval.MarginSurplusDeficitMinor)
	}

	return eval, nil
}

// ============================================================================
// 3B. ISO 20022 semt.002.001.11 CustodyStatementOfHoldingsV11 & Reconciliation
// ============================================================================

// Semt002SecurityHolding represents a custodian's per-ISIN position and sub-balance breakdown in semt.002.001.11.
type Semt002SecurityHolding struct {
	ISIN                string `json:"isin"`
	Description         string `json:"description,omitempty"`
	SettledUnits        int64  `json:"settled_units"`         // SettledUnits == AvailableUnits + PledgedUnits
	AvailableUnits      int64  `json:"available_units"`       // Unencumbered settled units
	PledgedUnits        int64  `json:"pledged_units"`         // Encumbered / triparty-pledged settled units
	PendingReceiveUnits int64  `json:"pending_receive_units"` // Unsettled inbound DvP buys/transfers
	PendingDeliverUnits int64  `json:"pending_deliver_units"` // Unsettled outbound DvP sells/transfers
	UnitPriceMinor      int64  `json:"unit_price_minor"`
	PriceCurrency       string `json:"price_currency"`
	HoldingValueMinor   int64  `json:"holding_value_minor"` // Valuation in statement ReportingCurrency
}

// CustodyStatementOfHoldingsV11 models an ISO 20022 semt.002.001.11 Securities Custody Statement of Holdings.
type CustodyStatementOfHoldingsV11 struct {
	StatementID             string                   `json:"statement_id"`
	CreationDateTime        time.Time                `json:"creation_date_time"`
	StatementDate           string                   `json:"statement_date"`
	AccountOwnerBIC         string                   `json:"account_owner_bic"`
	AccountOwnerName        string                   `json:"account_owner_name,omitempty"`
	CustodianBIC            string                   `json:"custodian_bic"`
	CustodianName           string                   `json:"custodian_name,omitempty"`
	SafekeepingAccountID    string                   `json:"safekeeping_account_id"`
	ReportingCurrency       string                   `json:"reporting_currency"`
	AuditedStatement        bool                     `json:"audited_statement"`
	Holdings                []Semt002SecurityHolding `json:"holdings"`
	TotalHoldingsValueMinor int64                    `json:"total_holdings_value_minor"`
}

type xmlSemt002StmtGnlDtls struct {
	StmtId   string `xml:"StmtId"`
	CreDtTm  string `xml:"CreDtTm"`
	StmtDt   string `xml:"StmtDt"`
	ActvtyIn bool   `xml:"ActvtyInd"`
	AudtdInd bool   `xml:"AudtdInd"`
}

type xmlSemt002SfkpgAcct struct {
	Id      string `xml:"Id"`
	BaseCcy string `xml:"BaseCcy"`
}

type xmlSemt002BalForAcct struct {
	ISIN        string                  `xml:"FinInstrmId>ISIN"`
	Desc        string                  `xml:"FinInstrmId>Desc,omitempty"`
	SttldUnits  int64                   `xml:"AggtBal>Unit"`
	AvlblUnits  int64                   `xml:"AvlblBal>Unit"`
	PldgdUnits  int64                   `xml:"PldgdBal>Unit"`
	PdgRcvUnits int64                   `xml:"PdgRcvBal>Unit,omitempty"`
	PdgDlvUnits int64                   `xml:"PdgDlvrBal>Unit,omitempty"`
	UnitPric    xmlActiveCurrencyAndAmt `xml:"PricDtls>Val"`
	HldgVal     xmlActiveCurrencyAndAmt `xml:"AcctBaseCcyAmts>HldgVal"`
}

type xmlSemt002Root struct {
	Pgntn       xmlColr016Pgntn        `xml:"Pgntn"`
	StmtGnlDtls xmlSemt002StmtGnlDtls  `xml:"StmtGnlDtls"`
	AcctOwnr    xmlColrParty           `xml:"AcctOwnr"`
	AcctSvcr    xmlColrParty           `xml:"AcctSvcr"`
	SfkpgAcct   xmlSemt002SfkpgAcct    `xml:"SfkpgAcct"`
	BalForAcct  []xmlSemt002BalForAcct `xml:"BalForAcct"`
	TtlHldgsVal xmlActiveCurrencyAndAmt `xml:"TtlVals>TtlHldgsVal"`
}

type xmlSemt002Document struct {
	XMLName         xml.Name       `xml:"Document"`
	Xmlns           string         `xml:"xmlns,attr"`
	CtdyStmtOfHldgs xmlSemt002Root `xml:"CtdyStmtOfHldgs"`
}

func validateAndNormalizeSemt002(stmt *CustodyStatementOfHoldingsV11) (*CustodyStatementOfHoldingsV11, error) {
	if stmt == nil {
		return nil, fmt.Errorf("%w: nil CustodyStatementOfHoldingsV11", ErrInvalidSemt002)
	}
	sid := strings.TrimSpace(stmt.StatementID)
	sfk := strings.TrimSpace(stmt.SafekeepingAccountID)
	if sid == "" || sfk == "" {
		return nil, fmt.Errorf("%w: statement_id and safekeeping_account_id are required", ErrInvalidSemt002)
	}
	ownBIC := strings.TrimSpace(stmt.AccountOwnerBIC)
	if err := ValidateBICFI(ownBIC); err != nil {
		return nil, fmt.Errorf("%w: account_owner_bic: %v", ErrInvalidSemt002, err)
	}
	cusBIC := strings.TrimSpace(stmt.CustodianBIC)
	if err := ValidateBICFI(cusBIC); err != nil {
		return nil, fmt.Errorf("%w: custodian_bic: %v", ErrInvalidSemt002, err)
	}
	repCcy := strings.ToUpper(strings.TrimSpace(stmt.ReportingCurrency))
	if _, err := CurrencyMinorDigits(repCcy); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %v", ErrInvalidSemt002, err)
	}

	creTime := stmt.CreationDateTime.UTC()
	if stmt.CreationDateTime.IsZero() {
		creTime = time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC)
	}
	stmtDt := strings.TrimSpace(stmt.StatementDate)
	if stmtDt == "" {
		stmtDt = creTime.Format("2006-01-02")
	} else {
		var err error
		stmtDt, err = parseISODateStrict(stmtDt, "StatementDate")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSemt002, err)
		}
	}

	seenISIN := make(map[string]struct{}, len(stmt.Holdings))
	holdings := make([]Semt002SecurityHolding, len(stmt.Holdings))
	var sumHoldings int64

	for i, h := range stmt.Holdings {
		isin := strings.ToUpper(strings.TrimSpace(h.ISIN))
		if err := ValidateISIN(isin); err != nil {
			return nil, fmt.Errorf("%w: holding %d ISIN: %v", ErrInvalidSemt002, i, err)
		}
		if _, dup := seenISIN[isin]; dup {
			return nil, fmt.Errorf("%w: duplicate ISIN %q in custody statement", ErrInvalidSemt002, isin)
		}
		seenISIN[isin] = struct{}{}

		if h.SettledUnits < 0 || h.AvailableUnits < 0 || h.PledgedUnits < 0 ||
			h.PendingReceiveUnits < 0 || h.PendingDeliverUnits < 0 ||
			h.UnitPriceMinor < 0 || h.HoldingValueMinor < 0 {
			return nil, fmt.Errorf("%w: ISIN %s has negative units or valuation", ErrInvalidSemt002, isin)
		}
		if h.AvailableUnits+h.PledgedUnits != h.SettledUnits {
			return nil, fmt.Errorf("%w: ISIN %s sub-balance conservation failed: available(%d) + pledged(%d) != settled(%d)",
				ErrInvalidSemt002, isin, h.AvailableUnits, h.PledgedUnits, h.SettledUnits)
		}
		pCcy := strings.ToUpper(strings.TrimSpace(h.PriceCurrency))
		if pCcy == "" {
			pCcy = repCcy
		}
		if _, err := CurrencyMinorDigits(pCcy); err != nil {
			return nil, fmt.Errorf("%w: ISIN %s price_currency: %v", ErrInvalidSemt002, isin, err)
		}

		holdings[i] = Semt002SecurityHolding{
			ISIN:                isin,
			Description:         strings.TrimSpace(h.Description),
			SettledUnits:        h.SettledUnits,
			AvailableUnits:      h.AvailableUnits,
			PledgedUnits:        h.PledgedUnits,
			PendingReceiveUnits: h.PendingReceiveUnits,
			PendingDeliverUnits: h.PendingDeliverUnits,
			UnitPriceMinor:      h.UnitPriceMinor,
			PriceCurrency:       pCcy,
			HoldingValueMinor:   h.HoldingValueMinor,
		}
		sumHoldings += h.HoldingValueMinor
	}

	sort.Slice(holdings, func(i, j int) bool {
		return holdings[i].ISIN < holdings[j].ISIN
	})

	if stmt.TotalHoldingsValueMinor != 0 && stmt.TotalHoldingsValueMinor != sumHoldings {
		return nil, fmt.Errorf("%w: total_holdings_value_minor (%d) != sum of holdings (%d)",
			ErrInvalidSemt002, stmt.TotalHoldingsValueMinor, sumHoldings)
	}

	return &CustodyStatementOfHoldingsV11{
		StatementID:             sid,
		CreationDateTime:        creTime,
		StatementDate:           stmtDt,
		AccountOwnerBIC:         ownBIC,
		AccountOwnerName:        strings.TrimSpace(stmt.AccountOwnerName),
		CustodianBIC:            cusBIC,
		CustodianName:           strings.TrimSpace(stmt.CustodianName),
		SafekeepingAccountID:    sfk,
		ReportingCurrency:       repCcy,
		AuditedStatement:        stmt.AuditedStatement,
		Holdings:                holdings,
		TotalHoldingsValueMinor: sumHoldings,
	}, nil
}

// MarshalISO20022Semt002XML validates and deterministically marshals an ISO 20022 semt.002.001.11
// CustodyStatementOfHoldingsV11 XML document sorted canonically by ISIN.
func MarshalISO20022Semt002XML(stmt *CustodyStatementOfHoldingsV11) ([]byte, error) {
	norm, err := validateAndNormalizeSemt002(stmt)
	if err != nil {
		return nil, err
	}

	bals := make([]xmlSemt002BalForAcct, len(norm.Holdings))
	for i, h := range norm.Holdings {
		pStr, err := FormatMinorAmount(h.UnitPriceMinor, h.PriceCurrency)
		if err != nil {
			return nil, err
		}
		vStr, err := FormatMinorAmount(h.HoldingValueMinor, norm.ReportingCurrency)
		if err != nil {
			return nil, err
		}
		bals[i] = xmlSemt002BalForAcct{
			ISIN:        h.ISIN,
			Desc:        h.Description,
			SttldUnits:  h.SettledUnits,
			AvlblUnits:  h.AvailableUnits,
			PldgdUnits:  h.PledgedUnits,
			PdgRcvUnits: h.PendingReceiveUnits,
			PdgDlvUnits: h.PendingDeliverUnits,
			UnitPric:    xmlActiveCurrencyAndAmt{Ccy: h.PriceCurrency, Value: pStr},
			HldgVal:     xmlActiveCurrencyAndAmt{Ccy: norm.ReportingCurrency, Value: vStr},
		}
	}

	totStr, err := FormatMinorAmount(norm.TotalHoldingsValueMinor, norm.ReportingCurrency)
	if err != nil {
		return nil, err
	}

	doc := xmlSemt002Document{
		Xmlns: ISO20022Semt002Namespace,
		CtdyStmtOfHldgs: xmlSemt002Root{
			Pgntn: xmlColr016Pgntn{PgNb: "1", LastPgInd: true},
			StmtGnlDtls: xmlSemt002StmtGnlDtls{
				StmtId:   norm.StatementID,
				CreDtTm:  norm.CreationDateTime.UTC().Format(time.RFC3339),
				StmtDt:   norm.StatementDate,
				ActvtyIn: len(norm.Holdings) > 0,
				AudtdInd: norm.AuditedStatement,
			},
			AcctOwnr:  xmlColrParty{AnyBIC: norm.AccountOwnerBIC, Nm: norm.AccountOwnerName},
			AcctSvcr:  xmlColrParty{AnyBIC: norm.CustodianBIC, Nm: norm.CustodianName},
			SfkpgAcct: xmlSemt002SfkpgAcct{Id: norm.SafekeepingAccountID, BaseCcy: norm.ReportingCurrency},
			BalForAcct: bals,
			TtlHldgsVal: xmlActiveCurrencyAndAmt{
				Ccy:   norm.ReportingCurrency,
				Value: totStr,
			},
		},
	}

	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	buf.Write(body)
	return buf.Bytes(), nil
}

// ParseISO20022Semt002XML parses and strictly validates an ISO 20022 semt.002.001.11 XML document.
func ParseISO20022Semt002XML(xmlBytes []byte) (*CustodyStatementOfHoldingsV11, error) {
	var doc xmlSemt002Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: xml decode: %v", ErrInvalidSemt002, err)
	}
	if doc.XMLName.Space != ISO20022Semt002Namespace {
		return nil, fmt.Errorf("%w: unexpected namespace %q (want %q)",
			ErrInvalidSemt002, doc.XMLName.Space, ISO20022Semt002Namespace)
	}

	r := doc.CtdyStmtOfHldgs
	creDt, err := parseRFC3339Strict(r.StmtGnlDtls.CreDtTm, "StmtGnlDtls.CreDtTm")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSemt002, err)
	}
	repCcy := strings.ToUpper(strings.TrimSpace(r.SfkpgAcct.BaseCcy))
	if _, err := CurrencyMinorDigits(repCcy); err != nil {
		return nil, fmt.Errorf("%w: SfkpgAcct.BaseCcy: %v", ErrInvalidSemt002, err)
	}
	totXML, err := parseColrAmountMatchingCurrency(r.TtlHldgsVal, repCcy, "TtlVals.TtlHldgsVal", false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSemt002, err)
	}

	holdings := make([]Semt002SecurityHolding, len(r.BalForAcct))
	for i, xb := range r.BalForAcct {
		pCcy := strings.ToUpper(strings.TrimSpace(xb.UnitPric.Ccy))
		if _, err := CurrencyMinorDigits(pCcy); err != nil {
			return nil, fmt.Errorf("%w: BalForAcct[%d] UnitPric.Ccy: %v", ErrInvalidSemt002, i, err)
		}
		pMinor, err := parseColrAmountMatchingCurrency(xb.UnitPric, pCcy, "PricDtls.Val", false)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSemt002, err)
		}
		hMinor, err := parseColrAmountMatchingCurrency(xb.HldgVal, repCcy, "AcctBaseCcyAmts.HldgVal", false)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSemt002, err)
		}
		holdings[i] = Semt002SecurityHolding{
			ISIN:                xb.ISIN,
			Description:         xb.Desc,
			SettledUnits:        xb.SttldUnits,
			AvailableUnits:      xb.AvlblUnits,
			PledgedUnits:        xb.PldgdUnits,
			PendingReceiveUnits: xb.PdgRcvUnits,
			PendingDeliverUnits: xb.PdgDlvUnits,
			UnitPriceMinor:      pMinor,
			PriceCurrency:       pCcy,
			HoldingValueMinor:   hMinor,
		}
	}

	norm, err := validateAndNormalizeSemt002(&CustodyStatementOfHoldingsV11{
		StatementID:             r.StmtGnlDtls.StmtId,
		CreationDateTime:        creDt,
		StatementDate:           r.StmtGnlDtls.StmtDt,
		AccountOwnerBIC:         r.AcctOwnr.AnyBIC,
		AccountOwnerName:        r.AcctOwnr.Nm,
		CustodianBIC:            r.AcctSvcr.AnyBIC,
		CustodianName:           r.AcctSvcr.Nm,
		SafekeepingAccountID:    r.SfkpgAcct.Id,
		ReportingCurrency:       repCcy,
		AuditedStatement:        r.StmtGnlDtls.AudtdInd,
		Holdings:                holdings,
		TotalHoldingsValueMinor: totXML,
	})
	if err != nil {
		return nil, err
	}
	if len(r.BalForAcct) == 0 && totXML != 0 {
		return nil, fmt.Errorf("%w: non-zero TtlHldgsVal (%d) on empty statement", ErrInvalidSemt002, totXML)
	}
	return norm, nil
}

// CustodyBreakStatus classifies per-ISIN securities reconciliation results between semt.002 and internal ledger books.
type CustodyBreakStatus string

const (
	CustodyReconMatched                CustodyBreakStatus = "MATCHED"
	CustodyReconSettlementTimingDiff   CustodyBreakStatus = "SETTLEMENT_TIMING_DIFF"
	CustodyReconPledgeEncumbranceBreak CustodyBreakStatus = "PLEDGE_ENCUMBRANCE_BREAK"
	CustodyReconQuantityBreak          CustodyBreakStatus = "QUANTITY_BREAK"
	CustodyReconMissingInLedger        CustodyBreakStatus = "MISSING_IN_LEDGER"
	CustodyReconMissingAtCustodian     CustodyBreakStatus = "MISSING_AT_CUSTODIAN"
)

// LedgerCustodyPosition represents an internal books-and-records securities custody position for ISIN reconciliation.
type LedgerCustodyPosition struct {
	ISIN                string `json:"isin"`
	SettledUnits        int64  `json:"settled_units"`
	AvailableUnits      int64  `json:"available_units"`
	PledgedUnits        int64  `json:"pledged_units"`
	PendingReceiveUnits int64  `json:"pending_receive_units,omitempty"`
	PendingDeliverUnits int64  `json:"pending_deliver_units,omitempty"`
	BookValueMinor      int64  `json:"book_value_minor"`
}

// CustodyISINReconciliationItem details custodian vs. internal ledger quantities and break classification for one ISIN.
type CustodyISINReconciliationItem struct {
	ISIN                        string             `json:"isin"`
	Status                      CustodyBreakStatus `json:"status"`
	CustodianSettledUnits       int64              `json:"custodian_settled_units"`
	LedgerSettledUnits          int64              `json:"ledger_settled_units"`
	SettledUnitDiff             int64              `json:"settled_unit_diff"` // Custodian - Ledger
	CustodianAvailableUnits     int64              `json:"custodian_available_units"`
	LedgerAvailableUnits        int64              `json:"ledger_available_units"`
	CustodianPledgedUnits       int64              `json:"custodian_pledged_units"`
	LedgerPledgedUnits          int64              `json:"ledger_pledged_units"`
	PledgedUnitDiff             int64              `json:"pledged_unit_diff"`
	CustodianTradedEconomicUnit int64              `json:"custodian_traded_economic_units"` // Settled + PendingRcv - PendingDlvr
	LedgerTradedEconomicUnits   int64              `json:"ledger_traded_economic_units"`
	CustodianValuationMinor     int64              `json:"custodian_valuation_minor"`
	LedgerBookValueMinor        int64              `json:"ledger_book_value_minor"`
	ValuationDiffMinor          int64              `json:"valuation_diff_minor"`
}

// CustodyReconciliationReport summarizes ISIN-level securities custody reconciliation against a semt.002.001.11 statement.
type CustodyReconciliationReport struct {
	StatementID                  string                          `json:"statement_id"`
	SafekeepingAccountID         string                          `json:"safekeeping_account_id"`
	ReportingCurrency            string                          `json:"reporting_currency"`
	MatchedISINCount             int                             `json:"matched_isin_count"`
	TimingDiffISINCount          int                             `json:"timing_diff_isin_count"`
	BreakISINCount               int                             `json:"break_isin_count"`
	TotalAbsSettledUnitBreak     int64                           `json:"total_abs_settled_unit_break"`
	TotalSignedValuationDiffMinor int64                          `json:"total_signed_valuation_diff_minor"`
	IsFullyReconciled            bool                            `json:"is_fully_reconciled"`
	IsEconomicallyReconciled     bool                            `json:"is_economically_reconciled"`
	Items                        []CustodyISINReconciliationItem `json:"items"`
	AuditHashHex                 string                          `json:"audit_hash_hex"`
}

// ReconcileCustodyHoldings reconciles an ISO 20022 semt.002.001.11 custodian statement of holdings against
// internal books-and-records securities custody positions at the ISIN level.
func ReconcileCustodyHoldings(
	stmt *CustodyStatementOfHoldingsV11,
	ledgerPositions []LedgerCustodyPosition,
) (*CustodyReconciliationReport, error) {
	normStmt, err := validateAndNormalizeSemt002(stmt)
	if err != nil {
		return nil, err
	}

	custByISIN := make(map[string]Semt002SecurityHolding, len(normStmt.Holdings))
	isinSet := make(map[string]struct{}, len(normStmt.Holdings)+len(ledgerPositions))
	for _, h := range normStmt.Holdings {
		custByISIN[h.ISIN] = h
		isinSet[h.ISIN] = struct{}{}
	}

	ledByISIN := make(map[string]LedgerCustodyPosition, len(ledgerPositions))
	for i, lp := range ledgerPositions {
		isin := strings.ToUpper(strings.TrimSpace(lp.ISIN))
		if err := ValidateISIN(isin); err != nil {
			return nil, fmt.Errorf("%w: ledger position %d ISIN: %v", ErrInvalidSemt002, i, err)
		}
		if _, dup := ledByISIN[isin]; dup {
			return nil, fmt.Errorf("%w: duplicate ledger ISIN %q", ErrInvalidSemt002, isin)
		}
		if lp.SettledUnits < 0 || lp.AvailableUnits < 0 || lp.PledgedUnits < 0 ||
			lp.PendingReceiveUnits < 0 || lp.PendingDeliverUnits < 0 || lp.BookValueMinor < 0 {
			return nil, fmt.Errorf("%w: ledger ISIN %s has negative quantities or book value", ErrInvalidSemt002, isin)
		}
		if lp.AvailableUnits+lp.PledgedUnits != lp.SettledUnits {
			return nil, fmt.Errorf("%w: ledger ISIN %s sub-balance mismatch: available(%d)+pledged(%d) != settled(%d)",
				ErrInvalidSemt002, isin, lp.AvailableUnits, lp.PledgedUnits, lp.SettledUnits)
		}
		lp.ISIN = isin
		ledByISIN[isin] = lp
		isinSet[isin] = struct{}{}
	}

	sortedISINs := make([]string, 0, len(isinSet))
	for isin := range isinSet {
		sortedISINs = append(sortedISINs, isin)
	}
	sort.Strings(sortedISINs)

	items := make([]CustodyISINReconciliationItem, 0, len(sortedISINs))
	var matchedCnt, timingCnt, breakCnt int
	var totalAbsBreak, totalValDiff int64

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "SEMT002-RECON|%s|%s|%s|", normStmt.StatementID, normStmt.SafekeepingAccountID, normStmt.ReportingCurrency)

	for _, isin := range sortedISINs {
		ch, hasCust := custByISIN[isin]
		lp, hasLed := ledByISIN[isin]

		custEcon := ch.SettledUnits + ch.PendingReceiveUnits - ch.PendingDeliverUnits
		ledEcon := lp.SettledUnits + lp.PendingReceiveUnits - lp.PendingDeliverUnits
		settledDiff := ch.SettledUnits - lp.SettledUnits
		pledgedDiff := ch.PledgedUnits - lp.PledgedUnits
		valDiff := ch.HoldingValueMinor - lp.BookValueMinor

		var status CustodyBreakStatus
		switch {
		case hasCust && !hasLed && (ch.SettledUnits > 0 || custEcon != 0):
			status = CustodyReconMissingInLedger
			breakCnt++
		case !hasCust && hasLed && (lp.SettledUnits > 0 || ledEcon != 0):
			status = CustodyReconMissingAtCustodian
			breakCnt++
		case settledDiff == 0 && pledgedDiff == 0 && ch.AvailableUnits == lp.AvailableUnits:
			status = CustodyReconMatched
			matchedCnt++
		case settledDiff == 0 && (pledgedDiff != 0 || ch.AvailableUnits != lp.AvailableUnits):
			status = CustodyReconPledgeEncumbranceBreak
			breakCnt++
		case settledDiff != 0 && custEcon == ledEcon:
			status = CustodyReconSettlementTimingDiff
			timingCnt++
		default:
			status = CustodyReconQuantityBreak
			breakCnt++
		}

		absSettled := settledDiff
		if absSettled < 0 {
			absSettled = -absSettled
		}
		totalAbsBreak += absSettled
		totalValDiff += valDiff

		items = append(items, CustodyISINReconciliationItem{
			ISIN:                        isin,
			Status:                      status,
			CustodianSettledUnits:       ch.SettledUnits,
			LedgerSettledUnits:          lp.SettledUnits,
			SettledUnitDiff:             settledDiff,
			CustodianAvailableUnits:     ch.AvailableUnits,
			LedgerAvailableUnits:        lp.AvailableUnits,
			CustodianPledgedUnits:       ch.PledgedUnits,
			LedgerPledgedUnits:          lp.PledgedUnits,
			PledgedUnitDiff:             pledgedDiff,
			CustodianTradedEconomicUnit: custEcon,
			LedgerTradedEconomicUnits:   ledEcon,
			CustodianValuationMinor:     ch.HoldingValueMinor,
			LedgerBookValueMinor:        lp.BookValueMinor,
			ValuationDiffMinor:          valDiff,
		})
		_, _ = fmt.Fprintf(h, "%s:%s:%s:%s;",
			isin, status, strconv.FormatInt(settledDiff, 10), strconv.FormatInt(valDiff, 10))
	}

	return &CustodyReconciliationReport{
		StatementID:                   normStmt.StatementID,
		SafekeepingAccountID:          normStmt.SafekeepingAccountID,
		ReportingCurrency:             normStmt.ReportingCurrency,
		MatchedISINCount:              matchedCnt,
		TimingDiffISINCount:           timingCnt,
		BreakISINCount:                breakCnt,
		TotalAbsSettledUnitBreak:      totalAbsBreak,
		TotalSignedValuationDiffMinor: totalValDiff,
		IsFullyReconciled:             breakCnt == 0 && timingCnt == 0,
		IsEconomicallyReconciled:      breakCnt == 0,
		Items:                         items,
		AuditHashHex:                  hex.EncodeToString(h.Sum(nil)),
	}, nil
}
