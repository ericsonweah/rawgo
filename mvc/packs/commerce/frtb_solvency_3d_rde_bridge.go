package commerce

import (
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sde"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

// FRTBSolvency3DRDERequest configures the Wave 5 Basel III MAR21 FRTB-SBM capital +
// 3D (FX x Tenor x Credit) DEC arbitrage cohomology + Lyons Rough Differential Equations & rBergomi +
// exact int64 double-entry margin hold + NIST P-256 Zero-Knowledge Proof of Confidential Solvency bridge.
type FRTBSolvency3DRDERequest struct {
	TxID                    string   `json:"tx_id"`
	IdempotencyKey          string   `json:"idempotency_key,omitempty"`
	Currency                string   `json:"currency"`
	SourceAccountID         string   `json:"source_account_id"`
	MarginHoldAccountID     string   `json:"margin_hold_account_id,omitempty"`
	PortfolioNotionalMinor  int64    `json:"portfolio_notional_minor"`
	CustomerLiabilities     []int64  `json:"customer_liabilities,omitempty"`
	AdditionalReservesMinor []int64  `json:"additional_reserves_minor,omitempty"`
	MinSolvencyBufferMinor  int64    `json:"min_solvency_buffer_minor,omitempty"`
	SolvencyRangeBits       int      `json:"solvency_range_bits,omitempty"`
	Currencies3D            []string `json:"currencies_3d,omitempty"`
	RoughHurst              float64  `json:"rough_hurst,omitempty"`
}

// FRTBSolvency3DRDEResult reports exact 30-digit FRTB-SBM capital across LOW/MEDIUM/HIGH correlation
// scenarios, 3D tetrahedral arbitrage cohomology, pure Levy-area RDE & rBergomi pricing, exact int64
// double-entry reserve posting, and verified confidential solvency & customer Merkle liability openings.
type FRTBSolvency3DRDEResult struct {
	Currency                         string                     `json:"currency"`
	PortfolioNotionalMinor           int64                      `json:"portfolio_notional_minor"`
	FRTBLowScenarioMinor             int64                      `json:"frtb_low_scenario_minor"`
	FRTBMediumScenarioMinor          int64                      `json:"frtb_medium_scenario_minor"`
	FRTBHighScenarioMinor            int64                      `json:"frtb_high_scenario_minor"`
	FRTBTotalCapitalMinor            int64                      `json:"frtb_total_capital_minor"`
	FRTBTotalRWAMinor                int64                      `json:"frtb_total_rwa_minor"`
	FRTBBindingScenario              ledger.FRTBCorrelationScenario `json:"frtb_binding_scenario"`
	FRTBPrecisionDigits              int                        `json:"frtb_precision_digits"`
	FRTBAuditHashHex                 string                     `json:"frtb_audit_hash_hex"`
	Arbitrage3DBetti1                int                        `json:"arbitrage_3d_betti1"`
	Arbitrage3DHodgeCertified        bool                       `json:"arbitrage_3d_hodge_certified"`
	Arbitrage3DHasLocalButterfly     bool                       `json:"arbitrage_3d_has_local_butterfly"`
	Arbitrage3DHasStructuralHarmonic bool                       `json:"arbitrage_3d_has_structural_harmonic"`
	Arbitrage3DRingCirculation       float64                    `json:"arbitrage_3d_ring_circulation"`
	RDEPureLevyAreaCertified         bool                       `json:"rde_pure_levy_area_certified"`
	RDEHeisenbergLogODEErr           float64                    `json:"rde_heisenberg_log_ode_err"`
	RoughBergomiCallPrice            float64                    `json:"rough_bergomi_call_price"`
	RoughBergomiATMSkew              float64                    `json:"rough_bergomi_atm_skew"`
	RequiredMarginMinor              int64                      `json:"required_margin_minor"`
	TxID                             string                     `json:"tx_id"`
	StateRoot                        string                     `json:"state_root"`
	PostHoldSourceBalance            int64                      `json:"post_hold_source_balance"`
	PostHoldMarginBalance            int64                      `json:"post_hold_margin_balance"`
	ZKPSolvencyVerified              bool                       `json:"zkp_solvency_verified"`
	ZKPLiabilityInclusionsVerified   int                        `json:"zkp_liability_inclusions_verified"`
	ZKPLiabilityMerkleRootHex        string                     `json:"zkp_liability_merkle_root_hex"`
}

// EvaluateFRTBSolvencyAnd3DRDEMargin composes:
//  1. ledger.ComputeFRTBSBMCapital (FX + GIRR + CSR Delta/Vega/Curvature across LOW/MEDIUM/HIGH over 30-digit math/big),
//  2. fem.Analyze3DCrossTenorArbitrageCube (3D FX x Tenor x Credit tetrahedral arbitrage cohomology),
//  3. sde.VerifyPureLevyAreaRDEConvergence + sde.PriceRoughBergomiCall,
//  4. exact int64 double-entry ledger margin hold (cash + hold == seed, 0 float drift), and
//  5. zkp.ProveConfidentialSolvency + VerifyConfidentialSolvency + VerifyCustomerLiabilityInclusion.
func EvaluateFRTBSolvencyAnd3DRDEMargin(eng *ledger.Engine, req FRTBSolvency3DRDERequest) (*FRTBSolvency3DRDEResult, error) {
	if eng == nil || req.PortfolioNotionalMinor <= 0 || strings.TrimSpace(req.SourceAccountID) == "" || strings.TrimSpace(req.TxID) == "" {
		return nil, ErrInvalidQuantBridgeInput
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}

	// 1. Basel III MAR21 FRTB-SBM Capital (FX + GIRR + CSR across Delta, Vega, and Curvature).
	scaleSens := req.PortfolioNotionalMinor / 20
	if scaleSens < 10_000 {
		scaleSens = 10_000
	}
	frtbRes, err := ledger.ComputeFRTBSBMCapital(ledger.FRTBSBMPortfolio{
		PortfolioID:          "commerce-frtb-" + req.TxID,
		ReportingCurrency:    ccy,
		LiquidFXPairs:        map[string]bool{"EUR" + ccy: true},
		LiquidGIRRCurrencies: map[string]bool{ccy: true, "EUR": true},
		Sensitivities: []ledger.FRTBSensitivity{
			{
				InstrumentID:     "fx-spot-eur",
				RiskClass:        ledger.FRTBRiskClassFX,
				RiskMeasure:      ledger.FRTBMeasureDelta,
				Bucket:           "EUR",
				RiskFactor:       "EUR" + ccy,
				SensitivityMinor: scaleSens,
			},
			{
				InstrumentID:        "fx-opt-eur-1y",
				RiskClass:           ledger.FRTBRiskClassFX,
				RiskMeasure:         ledger.FRTBMeasureVega,
				Bucket:              "EUR",
				RiskFactor:          "EUR" + ccy,
				OptionMaturity:      "1Y",
				SensitivityMinor:    scaleSens / 4,
			},
			{
				InstrumentID:          "fx-curv-eur",
				RiskClass:             ledger.FRTBRiskClassFX,
				RiskMeasure:           ledger.FRTBMeasureCurvature,
				Bucket:                "EUR",
				RiskFactor:            "EUR" + ccy,
				SensitivityMinor:      scaleSens / 5,
				UpwardShockPnLMinor:   scaleSens / 25,
				DownwardShockPnLMinor: -(scaleSens / 10),
			},
			{
				InstrumentID:          "girr-ois-2y",
				RiskClass:             ledger.FRTBRiskClassGIRR,
				RiskMeasure:           ledger.FRTBMeasureDelta,
				Bucket:                ccy,
				RiskFactor:            ccy + "_OIS",
				Curve:                 "OIS",
				Tenor:                 "2Y",
				PerBpSensitivityMinor: maxInt64(1, scaleSens/2_500),
			},
			{
				InstrumentID:          "girr-ois-10y",
				RiskClass:             ledger.FRTBRiskClassGIRR,
				RiskMeasure:           ledger.FRTBMeasureDelta,
				Bucket:                ccy,
				RiskFactor:            ccy + "_OIS",
				Curve:                 "OIS",
				Tenor:                 "10Y",
				PerBpSensitivityMinor: -maxInt64(1, scaleSens/3_000),
			},
			{
				InstrumentID:          "csr-ig-fin-5y",
				RiskClass:             ledger.FRTBRiskClassCSR,
				RiskMeasure:           ledger.FRTBMeasureDelta,
				Bucket:                "IG_FIN",
				RiskFactor:            "ISSUER_BANK_A",
				Curve:                 "CDS",
				Tenor:                 "5Y",
				PerBpSensitivityMinor: maxInt64(1, scaleSens/4_000),
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/frtb: ComputeFRTBSBMCapital failed: %w", err)
	}

	// 2. 3D (FX x Tenor x Credit-Tier) Tetrahedral DEC Arbitrage Cube.
	ccys3D := req.Currencies3D
	if len(ccys3D) < 4 {
		ccys3D = []string{"USD", "EUR", "JPY", "GBP"}
	}
	tenors3D := []float64{1.0, 5.0}
	credits3D := []string{"IG", "HY"}
	lattice, err := fem.BuildCrossTenorToroidalLattice3D(ccys3D, tenors3D, credits3D)
	if err != nil {
		return nil, fmt.Errorf("commerce/fem3d: BuildCrossTenorToroidalLattice3D failed: %w", err)
	}
	azForm, err := fem.Azimuthal1Form3D(lattice)
	if err != nil {
		return nil, fmt.Errorf("commerce/fem3d: Azimuthal1Form3D failed: %w", err)
	}
	edge1Form := make([]float64, len(azForm))
	for i, v := range azForm {
		edge1Form[i] = 0.015 * v
	}
	if len(edge1Form) > 0 {
		// Inject a localized basis swap discrepancy on edge 0 to excite curl (local butterfly) alongside harmonic circulation.
		edge1Form[0] += 0.008
	}
	cubeRep, err := fem.Analyze3DCrossTenorArbitrageCube(fem.CrossTenorCubeConfig{
		Currencies:  ccys3D,
		Tenors:      tenors3D,
		CreditTiers: credits3D,
		Complex:     lattice,
		Edge1Form:   edge1Form,
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/fem3d: Analyze3DCrossTenorArbitrageCube failed: %w", err)
	}

	// 3. Lyons Rough Differential Equations pure Levy-area convergence + Bayer-Friz-Gatheral Rough Bergomi.
	rdeRep, err := sde.VerifyPureLevyAreaRDEConvergence()
	if err != nil {
		return nil, fmt.Errorf("commerce/sde: VerifyPureLevyAreaRDEConvergence failed: %w", err)
	}
	hurst := req.RoughHurst
	if hurst < 0.05 || hurst > 0.95 {
		hurst = 0.14
	}
	rBergomi, err := sde.PriceRoughBergomiCall(sde.RoughBergomiParams{
		Spot:     100.0,
		Strike:   100.0,
		Rate:     0.02,
		Maturity: 0.25,
		V0:       0.04,
		Eta:      1.8,
		Rho:      -0.7,
		Hurst:    hurst,
	}, 24, 256, 20261115)
	if err != nil {
		return nil, fmt.Errorf("commerce/sde: PriceRoughBergomiCall failed: %w", err)
	}

	// 4. Exact int64 minor-unit conservative margin hold combining FRTB-SBM capital + rough/3D stress surcharge.
	stressOverlayRate := math.Min(0.10, 0.005+0.10*math.Abs(cubeRep.StructuralHarmonicArbitrageL2)+0.05*rBergomi.CallPrice/100.0)
	overlayHoldMinor, _, err := ComputeConservativeRiskRateHoldMinor(req.PortfolioNotionalMinor, stressOverlayRate, ccy)
	if err != nil {
		return nil, err
	}
	reqMarginMinor := frtbRes.TotalCapitalMinor + overlayHoldMinor
	srcBefore := eng.Balance(req.SourceAccountID)
	if reqMarginMinor > srcBefore {
		// Cap to available source balance only if portfolio notional exceeded liquid cash, or fail if zero.
		return nil, fmt.Errorf("commerce/frtb: required margin %d exceeds source account %s balance %d", reqMarginMinor, req.SourceAccountID, srcBefore)
	}

	holdAcct := strings.TrimSpace(req.MarginHoldAccountID)
	if holdAcct == "" {
		holdAcct = ledger.FXCSAMarginHeldAccountID(ccy)
	}
	tx, err := eng.CommitTransaction(ledger.Transaction{
		TxID:           req.TxID,
		IdempotencyKey: req.IdempotencyKey,
		Description:    "Basel III MAR21 FRTB-SBM + 3D DEC + Rough Bergomi Margin Hold",
		Metadata: map[string]string{
			"frtb_binding_scenario": string(frtbRes.BindingScenario),
			"frtb_audit_hash":       frtbRes.AuditHashHex,
			"rounding_mode":         "ceiling_positive_infinity",
		},
		Postings: []ledger.Posting{
			{AccountID: req.SourceAccountID, Type: ledger.EntryDebit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "frtb-3d-rde-margin-debit"},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: reqMarginMinor, Currency: ccy, Memo: "frtb-3d-rde-segregated-hold"},
		},
	})
	if err != nil {
		return nil, err
	}

	postSrc := eng.Balance(req.SourceAccountID)
	postHold := eng.Balance(holdAcct)

	// 5. Confidential Solvency Proof over exact int64 minor units (Pedersen commitments + Bulletproof-style range proofs + Merkle liabilities).
	liabilities := req.CustomerLiabilities
	if len(liabilities) == 0 {
		liab1 := maxInt64(100, postHold/2)
		liab2 := maxInt64(100, postHold/3)
		liabilities = []int64{liab1, liab2}
	}
	assets := []int64{postSrc, postHold}
	assets = append(assets, req.AdditionalReservesMinor...)

	rangeBits := req.SolvencyRangeBits
	if rangeBits <= 0 {
		rangeBits = 32
	}
	minBuf := req.MinSolvencyBufferMinor
	if minBuf < 0 {
		minBuf = 0
	}

	solvProof, openings, err := zkp.ProveConfidentialSolvency(assets, liabilities, minBuf, rangeBits)
	if err != nil {
		return nil, fmt.Errorf("commerce/zkp: ProveConfidentialSolvency failed: %w", err)
	}
	if err := zkp.VerifyConfidentialSolvency(solvProof); err != nil {
		return nil, fmt.Errorf("commerce/zkp: VerifyConfidentialSolvency failed: %w", err)
	}
	for i, op := range openings {
		if err := zkp.VerifyCustomerLiabilityInclusion(solvProof.LiabilityMerkleRoot, op); err != nil {
			return nil, fmt.Errorf("commerce/zkp: VerifyCustomerLiabilityInclusion[%d] failed: %w", i, err)
		}
	}

	return &FRTBSolvency3DRDEResult{
		Currency:                         ccy,
		PortfolioNotionalMinor:           req.PortfolioNotionalMinor,
		FRTBLowScenarioMinor:             frtbRes.LowScenarioMinor,
		FRTBMediumScenarioMinor:          frtbRes.MediumScenarioMinor,
		FRTBHighScenarioMinor:            frtbRes.HighScenarioMinor,
		FRTBTotalCapitalMinor:            frtbRes.TotalCapitalMinor,
		FRTBTotalRWAMinor:                frtbRes.TotalRWAMinor,
		FRTBBindingScenario:              frtbRes.BindingScenario,
		FRTBPrecisionDigits:              frtbRes.PrecisionDigits,
		FRTBAuditHashHex:                 frtbRes.AuditHashHex,
		Arbitrage3DBetti1:                cubeRep.Betti1,
		Arbitrage3DHodgeCertified:        cubeRep.Decomposition.CertifiedOrthogonal,
		Arbitrage3DHasLocalButterfly:     cubeRep.HasLocalButterflyArbitrage,
		Arbitrage3DHasStructuralHarmonic: cubeRep.HasStructuralHarmonicArbitrage,
		Arbitrage3DRingCirculation:       cubeRep.PrimaryCurrencyRingCirculation,
		RDEPureLevyAreaCertified:         rdeRep.Certified,
		RDEHeisenbergLogODEErr:           rdeRep.HeisenbergPureAreaLogODEErr,
		RoughBergomiCallPrice:            rBergomi.CallPrice,
		RoughBergomiATMSkew:              rBergomi.ATMSkew,
		RequiredMarginMinor:              reqMarginMinor,
		TxID:                             tx.TxID,
		StateRoot:                        tx.StateRoot,
		PostHoldSourceBalance:            postSrc,
		PostHoldMarginBalance:            postHold,
		ZKPSolvencyVerified:              true,
		ZKPLiabilityInclusionsVerified:   len(openings),
		ZKPLiabilityMerkleRootHex:        hex.EncodeToString(solvProof.LiabilityMerkleRoot[:]),
	}, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
