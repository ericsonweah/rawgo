package commerce

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/benders"
	"github.com/ericsonweah/rawgo/primitives/dkg"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/ipa"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/networksimplex"
	"github.com/ericsonweah/rawgo/primitives/orderbook"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/vcgmech"
	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
)

// --- Consolidated from commerce_consolidated_bridge.go ---

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the commerce pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec1 := weintraubcyclecanceling.PresetWeintraubCycleSpec("", "standalone-showcase")
	rep1, err := weintraubcyclecanceling.CertifyWeintraubCycle(spec1)
	if err != nil {
		return nil, err
	}
	spec2 := vcgmech.PresetClearingSpec("", "standalone-showcase")
	rep2, err := vcgmech.ClearVCGMechanism(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack":                    "commerce",
		"weintraubcyclecanceling": rep1,
		"vcgmech":                 rep2,
		"all_certified":           rep1 != nil && rep2 != nil,
	}, nil
}

// --- Consolidated from commerce_wave10_bridge.go ---

// SecuritizationFloorSimplexCustodyRequest parameterizes the Wave 10 Commerce & Quant Treasury
// Basel III CRE40-CRE44 Securitization (SEC-IRBA + SEC-SA + STC), RBC20/RBC25 72.5% Output Floor
// & MDA Capital Stack, Strongly Feasible Network Simplex Multilateral Liquidity Routing, and
// ISO 20022 colr.016.001.05 Triparty Collateral + semt.002.001.11 Custody Reconciliation suite.
type SecuritizationFloorSimplexCustodyRequest struct {
	CLOPortfolioID      string  `json:"clo_portfolio_id,omitempty"`
	KIRB                float64 `json:"k_irb,omitempty"`
	OutputFloorRate     float64 `json:"output_floor_rate,omitempty"`
	RequiredMarginMinor int64   `json:"required_margin_minor,omitempty"`
}

// SecuritizationFloorSimplexCustodyReport summarizes the verified Wave 10 Commerce & Quant suite.
type SecuritizationFloorSimplexCustodyReport struct {
	LedgerVersion                   string   `json:"ledger_version"`
	NetworkSimplexVersion           string   `json:"network_simplex_version"`
	SecIRBEquityRiskWeightBps       int64    `json:"sec_irb_equity_risk_weight_bps"`
	SecIRBMezzRiskWeightBps         int64    `json:"sec_irb_mezz_risk_weight_bps"`
	SecIRBSeniorNonSTCRiskWeightBps int64    `json:"sec_irb_senior_non_stc_risk_weight_bps"`
	SecIRBSeniorSTCRiskWeightBps    int64    `json:"sec_irb_senior_stc_risk_weight_bps"`
	SecIRBSeniorSupervisoryP        float64  `json:"sec_irb_senior_supervisory_p"`
	SecIRBSubordinationMonotone     bool     `json:"sec_irb_subordination_monotone"`
	SecIRBSTCReliefVerified         bool     `json:"sec_irb_stc_relief_verified"`
	SecSAFirstLossRiskWeightBps     int64    `json:"sec_sa_first_loss_risk_weight_bps"`
	SecSACapitalThresholdKA         float64  `json:"sec_sa_capital_threshold_ka"`
	OutputFloorRate                 float64  `json:"output_floor_rate"`
	OutputFloorUnflooredRWAMinor    int64    `json:"output_floor_unfloored_rwa_minor"`
	OutputFloorStandardizedRWAMinor int64    `json:"output_floor_standardized_rwa_minor"`
	OutputFloorFlooredRWAMinor      int64    `json:"output_floor_floored_rwa_minor"`
	OutputFloorAddOnMinor           int64    `json:"output_floor_add_on_minor"`
	OutputFloorBinding              bool     `json:"output_floor_binding"`
	CET1RatioBps                    int64    `json:"cet1_ratio_bps"`
	MDATriggerHeadroomBps           int64    `json:"mda_trigger_headroom_bps"`
	MDADistributableFactorPct       int      `json:"mda_distributable_factor_pct"`
	SimplexOptimalCost              int64    `json:"simplex_optimal_cost"`
	SimplexPivots                   int      `json:"simplex_pivots"`
	SimplexDegeneratePivots         int      `json:"simplex_degenerate_pivots"`
	SimplexComplementarySlacknessOK bool     `json:"simplex_complementary_slackness_ok"`
	SimplexFlows                    []int64  `json:"simplex_flows"`
	Colr016XMLBytes                 int      `json:"colr016_xml_bytes"`
	Colr016PostHaircutMinor         int64    `json:"colr016_post_haircut_minor"`
	Colr016SurplusDeficitMinor      int64    `json:"colr016_surplus_deficit_minor"`
	Colr016Status                   string   `json:"colr016_status"`
	Semt002XMLBytes                 int      `json:"semt002_xml_bytes"`
	Semt002TotalHoldingsMinor       int64    `json:"semt002_total_holdings_minor"`
	CustodyMatchedISINCount         int      `json:"custody_matched_isin_count"`
	CustodyTimingDiffISINCount      int      `json:"custody_timing_diff_isin_count"`
	CustodyBreakISINCount           int      `json:"custody_break_isin_count"`
	CustodyBreakStatusesVerified    []string `json:"custody_break_statuses_verified"`
	AllCertified                    bool     `json:"all_certified"`
}

// EvaluateSecuritizationFloorSimplexAndCustodySuite executes the Wave 10 Commerce & Quant Treasury
// end-to-end regulatory capital, network simplex liquidity optimization, and triparty/custody suite.
func EvaluateSecuritizationFloorSimplexAndCustodySuite(ctx context.Context, req SecuritizationFloorSimplexCustodyRequest) (*SecuritizationFloorSimplexCustodyReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	portfolioID := req.CLOPortfolioID
	if portfolioID == "" {
		portfolioID = "CLO-WAVE10-SOVEREIGN"
	}
	kIRB := req.KIRB
	if kIRB <= 0 {
		kIRB = 0.06
	}
	floorRate := req.OutputFloorRate
	if floorRate <= 0 {
		floorRate = 0.725
	}
	reqMargin := req.RequiredMarginMinor
	if reqMargin <= 0 {
		reqMargin = 75_000_000_00
	}

	// 1. Basel III CRE40-CRE44 SEC-IRBA (Non-STC vs STC) & SEC-SA (Delinquency W-adjusted K_A)
	nonSTCPortfolio := ledger.SecuritizationPortfolioInput{
		PortfolioID:       portfolioID + "-NONSTC",
		ReportingCurrency: "USD",
		Tranches: []ledger.SecuritizationTrancheInput{
			{
				TrancheID:               "CLO-EQUITY",
				PoolID:                  "POOL-CORP-1",
				ExposureEADMinor:        10_000_000_00,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.00,
				DetachmentPoint:         0.05,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    kIRB,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
			{
				TrancheID:               "CLO-MEZZ",
				PoolID:                  "POOL-CORP-1",
				ExposureEADMinor:        18_000_000_00,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.05,
				DetachmentPoint:         0.14,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    kIRB,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
			{
				TrancheID:               "CLO-SENIOR",
				PoolID:                  "POOL-CORP-1",
				ExposureEADMinor:        172_000_000_00,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.14,
				DetachmentPoint:         1.00,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    kIRB,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
		},
	}
	nonSTCRpt, err := ledger.ComputeBaselSecuritizationRWA(nonSTCPortfolio)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: ComputeBaselSecuritizationRWA(non-STC): %w", err)
	}

	stcPortfolio := nonSTCPortfolio
	stcPortfolio.PortfolioID = portfolioID + "-STC"
	stcPortfolio.Tranches = append([]ledger.SecuritizationTrancheInput(nil), nonSTCPortfolio.Tranches...)
	for i := range stcPortfolio.Tranches {
		stcPortfolio.Tranches[i].IsSTC = true
	}
	stcRpt, err := ledger.ComputeBaselSecuritizationRWA(stcPortfolio)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: ComputeBaselSecuritizationRWA(STC): %w", err)
	}

	eq := nonSTCRpt.Tranches[0]
	mezz := nonSTCRpt.Tranches[1]
	senNonSTC := nonSTCRpt.Tranches[2]
	senSTC := stcRpt.Tranches[2]
	subordinationMonotone := senNonSTC.RiskWeight < mezz.RiskWeight && mezz.RiskWeight < eq.RiskWeight
	stcReliefOK := stcRpt.Tranches[1].RiskWeight < nonSTCRpt.Tranches[1].RiskWeight &&
		senSTC.RiskWeightBps == 1_000 && senNonSTC.RiskWeightBps == 1_500 && eq.RiskWeightBps == 125_000

	saRpt, err := ledger.ComputeBaselSecuritizationRWA(ledger.SecuritizationPortfolioInput{
		PortfolioID:       portfolioID + "-SECSA",
		ReportingCurrency: "USD",
		Tranches: []ledger.SecuritizationTrancheInput{
			{
				TrancheID:         "SA-FIRST-LOSS",
				ExposureEADMinor:  5_000_000_00,
				Approach:          ledger.SecApproachSA,
				AttachmentPoint:   0.00,
				DetachmentPoint:   0.06,
				KSA:               0.05,
				DelinquencyRatioW: 0.04,
			},
			{
				TrancheID:         "SA-SENIOR-STC",
				ExposureEADMinor:  95_000_000_00,
				Approach:          ledger.SecApproachSA,
				AttachmentPoint:   0.18,
				DetachmentPoint:   1.00,
				KSA:               0.05,
				DelinquencyRatioW: 0.04,
				IsSTC:             true,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: ComputeBaselSecuritizationRWA(SEC-SA): %w", err)
	}

	// 2. Basel III RBC20/RBC25 72.5% Output Floor & Maximum Distributable Amount (MDA) Capital Stack
	floorRpt, err := ledger.ComputeBaselOutputFloorCapitalStack(ledger.BaselOutputFloorCapitalInput{
		EntityID:          "RAWGO-GSIB-HOLDCO",
		ReportingCurrency: "USD",
		ModelledRWA: ledger.BaselModelledRWAComponents{
			CreditIRB:          75_000_000_000_00,
			MarketIMA_FRTB:     15_000_000_000_00,
			CVA:                6_000_000_000_00,
			SecuritizationIRBA: 4_000_000_000_00,
			OpRiskSMA:          20_000_000_000_00, // Unfloored = $120B
		},
		StandardizedRWA: ledger.BaselStandardizedRWAComponents{
			CreditSA:         135_000_000_000_00,
			MarketSA:         25_000_000_000_00,
			CVASA:            10_000_000_000_00,
			SecuritizationSA: 10_000_000_000_00,
			OpRiskSMA:        20_000_000_000_00, // Standardized = $200B -> 72.5% floor = $145B (+$25B add-on)
		},
		FloorRate:                 floorRate,
		CET1Minor:                 15_950_000_000_00,
		AT1Minor:                  2_175_000_000_00,
		Tier2Minor:                2_900_000_000_00,
		CapitalConservationBuffer: 0.025,
		CountercyclicalBuffer:     0.005,
		GSIBBuffer:                0.015,
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: ComputeBaselOutputFloorCapitalStack: %w", err)
	}

	// 3. Strongly Feasible Network Simplex with Cunningham Anti-Cycling & Block-Search Pivot Pricing
	simplexProb := networksimplex.NetworkSimplexProblem{
		NumNodes: 6,
		Supply:   []int64{30, 20, 0, 0, -25, -25},
		Arcs: []networksimplex.NetworkSimplexArc{
			{Tail: 0, Head: 2, LowerBound: 5, Capacity: 15, UnitCost: 2, Label: "nostro-tier1-cheap"},
			{Tail: 0, Head: 2, LowerBound: 0, Capacity: 25, UnitCost: 8, Label: "nostro-tier2-intraday"},
			{Tail: 0, Head: 3, LowerBound: 0, Capacity: 25, UnitCost: 5, Label: "usd-corridor-hubB"},
			{Tail: 1, Head: 2, LowerBound: 0, Capacity: 20, UnitCost: 4, Label: "eur-corridor-hubA"},
			{Tail: 1, Head: 3, LowerBound: 3, Capacity: 25, UnitCost: 3, Label: "eur-corridor-hubB"},
			{Tail: 2, Head: 3, LowerBound: 0, Capacity: 15, UnitCost: -3, Label: "pvp-rebate-bridge"},
			{Tail: 2, Head: 4, LowerBound: 4, Capacity: 30, UnitCost: 6, Label: "hubA-settle-ny"},
			{Tail: 3, Head: 4, LowerBound: 0, Capacity: 25, UnitCost: 3, Label: "hubB-settle-ny"},
			{Tail: 3, Head: 5, LowerBound: 5, Capacity: 35, UnitCost: 4, Label: "hubB-settle-ldn"},
			{Tail: 2, Head: 5, LowerBound: 0, Capacity: networksimplex.InfiniteCapacity, UnitCost: 12, Label: "cls-backup-facility"},
		},
		BlockSize: 4,
	}
	simplexRes, err := networksimplex.SolveNetworkSimplex(simplexProb)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: SolveNetworkSimplex: %w", err)
	}
	slacknessErr := networksimplex.VerifyComplementarySlackness(simplexRes)
	if slacknessErr != nil {
		return nil, fmt.Errorf("commerce/wave10: VerifyComplementarySlackness: %w", slacknessErr)
	}

	// Also exercise degenerate 16x16 unit-supply bipartite assignment to record anti-cycling degenerate pivots.
	const assignSide = 16
	degSupply := make([]int64, 2*assignSide)
	degArcs := make([]networksimplex.NetworkSimplexArc, 0, assignSide*assignSide)
	for i := 0; i < assignSide; i++ {
		degSupply[i] = 1
		degSupply[assignSide+i] = -1
		for j := 0; j < assignSide; j++ {
			degArcs = append(degArcs, networksimplex.NetworkSimplexArc{
				Tail:       i,
				Head:       assignSide + j,
				LowerBound: 0,
				Capacity:   1,
				UnitCost:   int64(((i*17 + j*31 + 7) % 29) - 5),
			})
		}
	}
	degAssign := networksimplex.NetworkSimplexProblem{
		NumNodes:  2 * assignSide,
		Supply:    degSupply,
		Arcs:      degArcs,
		BlockSize: 8,
	}
	degRes, err := networksimplex.SolveNetworkSimplex(degAssign)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: SolveNetworkSimplex(degAssign): %w", err)
	}
	if err := networksimplex.VerifyComplementarySlackness(degRes); err != nil {
		return nil, fmt.Errorf("commerce/wave10: VerifyComplementarySlackness(degAssign): %w", err)
	}

	// 4. ISO 20022 colr.016.001.05 Triparty Collateral Valuation & semt.002.001.11 Custody Reconciliation
	ustChk, err := ledger.ComputeISINCheckDigit("US912828ZT0")
	if err != nil {
		return nil, err
	}
	bundChk, err := ledger.ComputeISINCheckDigit("DE000110239")
	if err != nil {
		return nil, err
	}
	orphanChk, err := ledger.ComputeISINCheckDigit("FR000012027")
	if err != nil {
		return nil, err
	}
	isinUST := "US912828ZT0" + string(ustChk)
	isinBund := "DE000110239" + string(bundChk)
	isinOrphan := "FR000012027" + string(orphanChk)
	isinAAPL := "US0378331005"
	isinMSFT := "US5949181045"
	isinBAE := "GB0002634946"

	colrIn := &ledger.CollateralAndExposureReportV05{
		ReportID:            "COLR016-WAVE10-001",
		ReportDateTime:      time.Date(2026, 11, 16, 16, 30, 0, 0, time.UTC),
		ValuationDate:       "2026-11-16",
		Frequency:           "DAIL",
		AgreementID:         "GMRA-TRIPARTY-W10",
		CollateralAccountID: "TRIPARTY-SEG-9901",
		ValuationCurrency:   "USD",
		CollateralGiverBIC:  "CHASUS33XXX",
		CollateralGiverName: "JPMorgan Chase N.A.",
		CollateralTakerBIC:  "BARCGB22XXX",
		CollateralTakerName: "Barclays Bank PLC",
		TripartyAgentBIC:    "IRVTUS3NXXX",
		TripartyAgentName:   "BNY Mellon Triparty",
		RequiredMarginMinor: reqMargin,
		CollateralLots: []ledger.Colr016CollateralLot{
			{
				CollateralID:          "LOT-01-UST",
				AssetType:             "SECU",
				ISIN:                  isinUST,
				Description:           "US Treasury 4.125%",
				SafekeepingAccountID:  "SFK-USD-01",
				QuantityUnits:         500_000,
				LotCurrency:           "USD",
				GrossMarketValueMinor: 50_000_000_00,
				HaircutBps:            200,
			},
			{
				CollateralID:          "LOT-02-BUND",
				AssetType:             "SECU",
				ISIN:                  isinBund,
				Description:           "DBR 2.50% Bund",
				SafekeepingAccountID:  "SFK-EUR-01",
				QuantityUnits:         200_000,
				LotCurrency:           "EUR",
				GrossMarketValueMinor: 20_000_000_00,
				FXRateScaled:          108_000_000,
				HaircutBps:            400,
			},
			{
				CollateralID:          "LOT-03-JPYCASH",
				AssetType:             "CASH",
				Description:           "JPY Triparty Cash",
				LotCurrency:           "JPY",
				GrossMarketValueMinor: 1_500_000_000,
				FXRateScaled:          650_000,
				HaircutBps:            800,
			},
		},
	}
	colrXML, err := ledger.MarshalISO20022Colr016XML(colrIn)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: MarshalISO20022Colr016XML: %w", err)
	}
	colrXML2, err := ledger.MarshalISO20022Colr016XML(colrIn)
	if err != nil || !bytes.Equal(colrXML, colrXML2) {
		return nil, fmt.Errorf("commerce/wave10: non-deterministic colr.016 XML")
	}
	parsedColr, err := ledger.ParseISO20022Colr016XML(colrXML)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: ParseISO20022Colr016XML: %w", err)
	}

	semtStmt := &ledger.CustodyStatementOfHoldingsV11{
		StatementID:          "SEMT002-WAVE10-EOD",
		CreationDateTime:     time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC),
		StatementDate:        "2026-11-16",
		AccountOwnerBIC:      "CHASUS33XXX",
		AccountOwnerName:     "JPMorgan Treasury",
		CustodianBIC:         "MGTCBEBEXXX",
		CustodianName:        "Euroclear Bank SA/NV",
		SafekeepingAccountID: "EC-SAFE-77441",
		ReportingCurrency:    "USD",
		AuditedStatement:     true,
		Holdings: []ledger.Semt002SecurityHolding{
			{
				ISIN:              isinUST,
				Description:       "UST 4.125%",
				SettledUnits:      100_000,
				AvailableUnits:    60_000,
				PledgedUnits:      40_000,
				UnitPriceMinor:    100_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 10_000_000_00,
			},
			{
				ISIN:                isinAAPL,
				Description:         "Apple Inc.",
				SettledUnits:        50_000,
				AvailableUnits:      50_000,
				PledgedUnits:        0,
				PendingReceiveUnits: 10_000,
				UnitPriceMinor:      220_00,
				PriceCurrency:       "USD",
				HoldingValueMinor:   11_000_000_00,
			},
			{
				ISIN:              isinMSFT,
				Description:       "Microsoft Corp.",
				SettledUnits:      80_000,
				AvailableUnits:    50_000,
				PledgedUnits:      30_000,
				UnitPriceMinor:    400_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 32_000_000_00,
			},
			{
				ISIN:              isinBAE,
				Description:       "BAE Systems",
				SettledUnits:      24_500,
				AvailableUnits:    24_500,
				PledgedUnits:      0,
				UnitPriceMinor:    16_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 392_000_00,
			},
			{
				ISIN:              isinBund,
				Description:       "DBR Bund",
				SettledUnits:      15_000,
				AvailableUnits:    15_000,
				PledgedUnits:      0,
				UnitPriceMinor:    108_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 1_620_000_00,
			},
		},
	}
	semtXML, err := ledger.MarshalISO20022Semt002XML(semtStmt)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: MarshalISO20022Semt002XML: %w", err)
	}
	parsedSemt, err := ledger.ParseISO20022Semt002XML(semtXML)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: ParseISO20022Semt002XML: %w", err)
	}
	recon, err := ledger.ReconcileCustodyHoldings(parsedSemt, []ledger.LedgerCustodyPosition{
		{ISIN: isinUST, SettledUnits: 100_000, AvailableUnits: 60_000, PledgedUnits: 40_000, BookValueMinor: 10_000_000_00},
		{ISIN: isinAAPL, SettledUnits: 60_000, AvailableUnits: 60_000, PledgedUnits: 0, BookValueMinor: 13_200_000_00},
		{ISIN: isinMSFT, SettledUnits: 80_000, AvailableUnits: 60_000, PledgedUnits: 20_000, BookValueMinor: 32_000_000_00},
		{ISIN: isinBAE, SettledUnits: 25_000, AvailableUnits: 25_000, PledgedUnits: 0, BookValueMinor: 400_000_00},
		{ISIN: isinOrphan, SettledUnits: 5_000, AvailableUnits: 5_000, PledgedUnits: 0, BookValueMinor: 300_000_00},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave10: ReconcileCustodyHoldings: %w", err)
	}

	statuses := make([]string, 0, len(recon.Items))
	for _, it := range recon.Items {
		statuses = append(statuses, string(it.Status))
	}

	allOK := subordinationMonotone &&
		stcReliefOK &&
		saRpt.Tranches[0].RiskWeightBps == 125_000 &&
		floorRpt.IsFloorBinding &&
		floorRpt.FlooredRWA == 145_000_000_000_00 &&
		floorRpt.OutputFloorAddOn == 25_000_000_000_00 &&
		floorRpt.MDADistributableFactorPct == 100 &&
		parsedColr.TotalPostHaircutCollateralMinor == 78_706_000_00 &&
		recon.MatchedISINCount == 1 &&
		recon.TimingDiffISINCount == 1 &&
		recon.BreakISINCount == 4

	return &SecuritizationFloorSimplexCustodyReport{
		LedgerVersion:                   ledger.Version,
		NetworkSimplexVersion:           networksimplex.Version,
		SecIRBEquityRiskWeightBps:       eq.RiskWeightBps,
		SecIRBMezzRiskWeightBps:         mezz.RiskWeightBps,
		SecIRBSeniorNonSTCRiskWeightBps: senNonSTC.RiskWeightBps,
		SecIRBSeniorSTCRiskWeightBps:    senSTC.RiskWeightBps,
		SecIRBSeniorSupervisoryP:        senNonSTC.SupervisoryP,
		SecIRBSubordinationMonotone:     subordinationMonotone,
		SecIRBSTCReliefVerified:         stcReliefOK,
		SecSAFirstLossRiskWeightBps:     saRpt.Tranches[0].RiskWeightBps,
		SecSACapitalThresholdKA:         saRpt.Tranches[0].CapitalThresholdK,
		OutputFloorRate:                 floorRpt.FloorRate,
		OutputFloorUnflooredRWAMinor:    floorRpt.UnflooredRWA,
		OutputFloorStandardizedRWAMinor: floorRpt.StandardizedRWA,
		OutputFloorFlooredRWAMinor:      floorRpt.FlooredRWA,
		OutputFloorAddOnMinor:           floorRpt.OutputFloorAddOn,
		OutputFloorBinding:              floorRpt.IsFloorBinding,
		CET1RatioBps:                    floorRpt.CET1RatioBps,
		MDATriggerHeadroomBps:           floorRpt.MDATriggerHeadroomBps,
		MDADistributableFactorPct:       floorRpt.MDADistributableFactorPct,
		SimplexOptimalCost:              simplexRes.OptimalCost,
		SimplexPivots:                   simplexRes.Pivots + degRes.Pivots,
		SimplexDegeneratePivots:         simplexRes.DegeneratePivots + degRes.DegeneratePivots,
		SimplexComplementarySlacknessOK: true,
		SimplexFlows:                    simplexRes.Flows,
		Colr016XMLBytes:                 len(colrXML),
		Colr016PostHaircutMinor:         parsedColr.TotalPostHaircutCollateralMinor,
		Colr016SurplusDeficitMinor:      parsedColr.MarginSurplusDeficitMinor,
		Colr016Status:                   parsedColr.CollateralStatus,
		Semt002XMLBytes:                 len(semtXML),
		Semt002TotalHoldingsMinor:       parsedSemt.TotalHoldingsValueMinor,
		CustodyMatchedISINCount:         recon.MatchedISINCount,
		CustodyTimingDiffISINCount:      recon.TimingDiffISINCount,
		CustodyBreakISINCount:           recon.BreakISINCount,
		CustodyBreakStatusesVerified:    statuses,
		AllCertified:                    allOK,
	}, nil
}

// --- Consolidated from commerce_wave6_bridge.go ---

// FRTBPillar1FROSTSPDZBFVRiskReport summarizes the Wave 6 institutional capital, threshold custody,
// multiparty confidential netting, homomorphic risk dot-product, and Halo IPA folding certification:
//   - ledger v0.10.0 Basel III FRTB Pillar-1 (MAR21 SBM + MAR22 DRC + MAR23 RRAO) + camt.054.001.08 BCBS 248 intraday ladder
//   - dkg v0.2.0 RFC 9591 (3,5) FROST threshold Schnorr keygen, 2-round sign/verify, & proactive zero-secret refresh
//   - mpc v0.2.0 active SPDZ MACCheck confidential net exposure + NIST P-256 ECDH Private Set Intersection
//   - fhe v0.2.0 Ring-LWE BFV NTT SIMD batching, relinearization, & Galois encrypted inner product
//   - ipa v0.2.0 Halo-style succinct polynomial commitment folding (FoldIPA + VerifyAccumulatedIPA)
type FRTBPillar1FROSTSPDZBFVRiskReport struct {
	Pillar1                       *ledger.FRTBPillar1Report           `json:"pillar1"`
	Camt054XMLBytes               int                                 `json:"camt054_xml_bytes"`
	IntradayLadder                *ledger.BCBS248IntradayLadderReport `json:"intraday_ladder"`
	FROSTThreshold                int                                 `json:"frost_threshold"`
	FROSTParticipants             int                                 `json:"frost_participants"`
	FROSTInitialSignatureVerified bool                                `json:"frost_initial_signature_verified"`
	FROSTRefreshPreservedGroupKey bool                                `json:"frost_refresh_preserved_group_key"`
	FROSTPostRefreshVerified      bool                                `json:"frost_post_refresh_verified"`
	SPDZNetExposure               *mpc.ConfidentialNetExposureReport  `json:"spdz_net_exposure"`
	ECDHPSIIntersection           []string                            `json:"ecdh_psi_intersection"`
	BFVExpectedInnerProductModT   int64                               `json:"bfv_expected_inner_product_mod_t"`
	BFVDecryptedInnerProductSlot0 int64                               `json:"bfv_decrypted_inner_product_slot0"`
	BFVInnerProductExactMatch     bool                                `json:"bfv_inner_product_exact_match"`
	IPAFoldedClaimsCount          int                                 `json:"ipa_folded_claims_count"`
	IPAAccumulatedVerified        bool                                `json:"ipa_accumulated_verified"`
	AllCertified                  bool                                `json:"all_certified"`
}

func signWithFROSTSubset(out *dkg.FROSTKeyGenOutput, subsetIdx []int, msg []byte) (bool, error) {
	nonces := make([]*dkg.FROSTSigningNonces, len(subsetIdx))
	comms := make([]dkg.FROSTCommitment, len(subsetIdx))
	for i, idx := range subsetIdx {
		n, c, err := dkg.FROSTRound1Commit(out.SignerShares[idx])
		if err != nil {
			return false, err
		}
		nonces[i] = n
		comms[i] = c
	}
	sigShares := make([]dkg.FROSTSignatureShare, len(subsetIdx))
	for i, idx := range subsetIdx {
		sh, err := dkg.FROSTRound2SignShare(
			out.SignerShares[idx],
			nonces[i],
			msg,
			comms,
			out.GroupPublic.GroupPublicKey,
			out.GroupPublic.Threshold,
		)
		if err != nil {
			return false, err
		}
		sigShares[i] = sh
	}
	sig, cheaters, err := dkg.FROSTAggregate(out.GroupPublic, msg, comms, sigShares)
	if err != nil || len(cheaters) > 0 {
		return false, fmt.Errorf("FROSTAggregate failed (cheaters=%v): %w", cheaters, err)
	}
	return dkg.FROSTVerify(out.GroupPublic.GroupPublicKey, msg, sig), nil
}

// DefaultWave6FRTBPillar1Portfolio constructs a representative Basel III MAR21 SBM + MAR22 DRC + MAR23 RRAO trading book.
func DefaultWave6FRTBPillar1Portfolio() ledger.FRTBPillar1Portfolio {
	return ledger.FRTBPillar1Portfolio{
		PortfolioID:          "WAVE6-PILLAR1-BOOK-01",
		ReportingCurrency:    "USD",
		LiquidFXPairs:        map[string]bool{"EURUSD": true, "USDJPY": true},
		LiquidGIRRCurrencies: map[string]bool{"USD": true, "EUR": true},
		Sensitivities: []ledger.FRTBSensitivity{
			{
				InstrumentID:     "FX-FWD-EURUSD",
				RiskClass:        "FX",
				RiskMeasure:      "DELTA",
				Bucket:           "EUR",
				RiskFactor:       "EURUSD",
				SensitivityMinor: 250_000_00,
			},
			{
				InstrumentID:     "IRS-USD-5Y",
				RiskClass:        "GIRR",
				RiskMeasure:      "DELTA",
				Bucket:           "USD",
				RiskFactor:       "USD_OIS",
				Curve:            "OIS",
				Tenor:            "5Y",
				SensitivityMinor: 120_000_00,
			},
			{
				InstrumentID:     "CDS-ACME-5Y",
				RiskClass:        "CSR",
				RiskMeasure:      "DELTA",
				Bucket:           "3",
				RiskFactor:       "ACME_CORP",
				Curve:            "CDS",
				Tenor:            "5Y",
				SensitivityMinor: 85_000_00,
			},
		},
		DRCPositions: []ledger.FRTBDRCPosition{
			{
				PositionID:    "BOND-CORP-LONG-1",
				ObligorID:     "OBLIGOR-ACME",
				Bucket:        ledger.FRTBDRCBucketCorporate,
				CreditRating:  ledger.FRTBRatingA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCLong,
				Currency:      "USD",
				NotionalMinor: 500_000_00,
				MaturityYears: 3.0,
			},
			{
				PositionID:    "CDS-CORP-SHORT-1",
				ObligorID:     "OBLIGOR-ACME",
				Bucket:        ledger.FRTBDRCBucketCorporate,
				CreditRating:  ledger.FRTBRatingA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCShort,
				Currency:      "USD",
				NotionalMinor: 200_000_00,
				IsDerivative:  true,
				MaturityYears: 3.0,
			},
			{
				PositionID:    "SOV-AA-LONG-1",
				ObligorID:     "OBLIGOR-SOV-EU",
				Bucket:        ledger.FRTBDRCBucketSovereign,
				CreditRating:  ledger.FRTBRatingAA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCLong,
				Currency:      "USD",
				NotionalMinor: 1_000_000_00,
				MaturityYears: 5.0,
			},
		},
		RRAOPositions: []ledger.FRTBRRAOPosition{
			{
				PositionID:    "VAR-SWAP-EXOTIC-01",
				Category:      ledger.FRTBRRAOExoticUnderlying,
				Description:   "Dispersion / correlation swap",
				Currency:      "USD",
				NotionalMinor: 300_000_00, // 1.0% = 3,000.00
			},
			{
				PositionID:    "BARRIER-FX-OPT-01",
				Category:      ledger.FRTBRRAOOtherResidual,
				Description:   "Double knock-out FX barrier option",
				Currency:      "USD",
				NotionalMinor: 400_000_00, // 0.1% = 400.00
			},
		},
	}
}

// DefaultWave6Camt054Document constructs a canonical ISO 20022 camt.054.001.08 intraday notification schedule.
func DefaultWave6Camt054Document() *ledger.BankToCustomerDebitCreditNotificationV08 {
	day := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	return &ledger.BankToCustomerDebitCreditNotificationV08{
		MessageID:        "CAMT054-WAVE6-MSG-001",
		CreationDateTime: day.Add(17*time.Hour + 30*time.Minute),
		Notifications: []ledger.Camt054V08NotificationBlock{
			{
				NotificationID:   "NTF-WAVE6-USD-01",
				CreationDateTime: day.Add(17*time.Hour + 30*time.Minute),
				AccountOtherID:   "FEDWIRE-CUST-009182",
				Currency:         "USD",
				ServicerBIC:      "CHASUS33XXX",
				Entries: []ledger.Camt054IntradayEntry{
					{
						EntryRef:               "NTRY-0900-CLS-OUT",
						Currency:               "USD",
						AmountMinor:            400_000_00,
						CreditDebitInd:         "DBIT",
						Status:                 "BOOK",
						BookingDate:            day.Add(9*time.Hour + 15*time.Minute),
						ValueDate:              day.Add(9*time.Hour + 15*time.Minute),
						EndToEndID:             "E2E-CLS-PAYIN-01",
						UETR:                   "97ed4827-7b6f-4491-a06f-b548d5a7512d",
						TimeSpecificObligation: true,
					},
					{
						EntryRef:       "NTRY-1100-RTGS-IN",
						Currency:       "USD",
						AmountMinor:    650_000_00,
						CreditDebitInd: "CRDT",
						Status:         "BOOK",
						BookingDate:    day.Add(11*time.Hour + 30*time.Minute),
						ValueDate:      day.Add(11*time.Hour + 30*time.Minute),
						EndToEndID:     "E2E-RTGS-RECV-02",
						UETR:           "46ed4827-7b6f-4491-a06f-b548d5a7512e",
					},
					{
						EntryRef:       "NTRY-1430-RTGS-OUT",
						Currency:       "USD",
						AmountMinor:    200_000_00,
						CreditDebitInd: "DBIT",
						Status:         "BOOK",
						BookingDate:    day.Add(14*time.Hour + 30*time.Minute),
						ValueDate:      day.Add(14*time.Hour + 30*time.Minute),
						EndToEndID:     "E2E-MARGIN-CALL-03",
						UETR:           "58ed4827-7b6f-4491-a06f-b548d5a7512f",
					},
				},
			},
		},
	}
}

// EvaluateFRTBPillar1FROSTSPDZAndBFVRisk executes the full Wave 6 institutional quant & cryptographic risk suite.
func EvaluateFRTBPillar1FROSTSPDZAndBFVRisk(ctx context.Context) (*FRTBPillar1FROSTSPDZBFVRiskReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. Ledger v0.10.0: Unified FRTB Pillar-1 (SBM + DRC + RRAO) + ISO 20022 camt.054.001.08 BCBS 248 Intraday Ladder.
	pillar1, err := ledger.ComputeFRTBPillar1Capital(DefaultWave6FRTBPillar1Portfolio())
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ComputeFRTBPillar1Capital: %w", err)
	}
	if pillar1.SBMCapitalMinor <= 0 || pillar1.DRCCapitalMinor <= 0 || pillar1.RRAOCapitalMinor <= 0 ||
		pillar1.TotalPillar1CapitalMinor != pillar1.SBMCapitalMinor+pillar1.DRCCapitalMinor+pillar1.RRAOCapitalMinor {
		return nil, fmt.Errorf("commerce/wave6: invalid Pillar-1 breakdown: %+v", pillar1)
	}

	camtDoc := DefaultWave6Camt054Document()
	xmlBytes, err := ledger.MarshalCamt054V08XML(camtDoc)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: MarshalCamt054V08XML: %w", err)
	}
	parsedDoc, err := ledger.ParseCamt054V08XML(xmlBytes)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ParseCamt054V08XML: %w", err)
	}
	ladder, err := ledger.ComputeBCBS248IntradayLadder(1_000_000_00, parsedDoc.FlattenIntradayEntries())
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ComputeBCBS248IntradayLadder: %w", err)
	}
	if ladder.MaxIntradayLiquidityUsageMinor != 400_000_00 || ladder.TimeSpecificObligationsMinor != 400_000_00 || len(ladder.HourlyWindows) != 10 {
		return nil, fmt.Errorf("commerce/wave6: unexpected BCBS 248 intraday ladder metrics: %+v", ladder)
	}

	// 2. DKG v0.2.0: (3,5) FROST threshold Schnorr keygen, 2-round sign/verify, & proactive refresh.
	frostOut, err := dkg.RunFROSTKeyGen(3, 5)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: RunFROSTKeyGen(3,5): %w", err)
	}
	custodyMsg := []byte("FRTB-PILLAR1-APPROVAL:" + pillar1.AuditHashHex)
	initOK, err := signWithFROSTSubset(frostOut, []int{0, 1, 2}, custodyMsg)
	if err != nil || !initOK {
		return nil, fmt.Errorf("commerce/wave6: initial FROST (3,5) sign/verify failed: ok=%v err=%v", initOK, err)
	}
	refreshedOut, err := dkg.FROSTRefreshShares(frostOut)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: FROSTRefreshShares: %w", err)
	}
	groupKeyPreserved := refreshedOut.GroupPublic.GroupPublicKey.Equal(frostOut.GroupPublic.GroupPublicKey)
	postRefreshOK, err := signWithFROSTSubset(refreshedOut, []int{1, 3, 4}, custodyMsg)
	if err != nil || !postRefreshOK {
		return nil, fmt.Errorf("commerce/wave6: post-refresh FROST (3,5) sign/verify failed: ok=%v err=%v", postRefreshOK, err)
	}

	// 3. MPC v0.2.0: Active SPDZ MACCheck Confidential Net Exposure + NIST P-256 ECDH-PSI.
	spdzRep, err := mpc.ComputeConfidentialNetExposureSPDZ([][]int64{
		{150, -80, 40, 25},
		{-50, 120, -15, 35},
		{20, -10, 30, -60},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ComputeConfidentialNetExposureSPDZ: %w", err)
	}
	if spdzRep.MACTranscript == nil || !spdzRep.MACTranscript.TotalSigma.IsZero() {
		return nil, errors.New("commerce/wave6: SPDZ MACCheck transcript did not verify")
	}
	psiRes, err := mpc.RunECDHPrivateSetIntersection(
		[]string{"LEI-BANK-ALPHA", "LEI-CLEARING-CCP1", "LEI-FUND-OMEGA", "LEI-SOV-TREASURY"},
		[]string{"LEI-DEALER-BETA", "LEI-CLEARING-CCP1", "LEI-SOV-TREASURY", "LEI-HEDGE-ZETA"},
	)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: RunECDHPrivateSetIntersection: %w", err)
	}
	if psiRes.Cardinality != 2 {
		return nil, fmt.Errorf("commerce/wave6: expected ECDH-PSI cardinality 2, got %+v", psiRes)
	}

	// 4. FHE v0.2.0: Ring-LWE BFV NTT SIMD batching + relinearization + Galois encrypted inner product.
	bfvParams := fhe.DefaultBFVParams()
	bfvEnc, err := fhe.NewBFVEncoder(bfvParams)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: NewBFVEncoder: %w", err)
	}
	bfvKeys, err := fhe.BFVKeyGen(bfvParams)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVKeyGen: %w", err)
	}
	weights := []int64{12, 7, 19, 5, 11, 3, 8, 14}
	exposures := []int64{10, 20, 5, 16, 4, 25, 9, 6}
	var expectedDot int64
	for i := range weights {
		expectedDot += weights[i] * exposures[i]
	}
	expectedDotModT := expectedDot % int64(bfvParams.T)

	ctW, err := fhe.BFVEncryptSIMD(bfvParams, bfvEnc, bfvKeys.PublicKey, weights)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVEncryptSIMD(weights): %w", err)
	}
	ctX, err := fhe.BFVEncryptSIMD(bfvParams, bfvEnc, bfvKeys.PublicKey, exposures)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVEncryptSIMD(exposures): %w", err)
	}
	ctInner, err := fhe.BFVEncryptedInnerProduct(bfvParams, ctW, ctX, bfvKeys.RelinKey, bfvKeys.RotationKeys)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVEncryptedInnerProduct: %w", err)
	}
	decSlots, err := fhe.BFVDecryptSIMD(bfvParams, bfvEnc, bfvKeys.SecretKey, ctInner)
	if err != nil || len(decSlots) == 0 {
		return nil, fmt.Errorf("commerce/wave6: BFVDecryptSIMD: %w", err)
	}
	bfvExact := decSlots[0] == expectedDotModT && decSlots[bfvParams.N/2] == expectedDotModT
	if !bfvExact {
		return nil, fmt.Errorf("commerce/wave6: BFV inner product mismatch got=%d want=%d", decSlots[0], expectedDotModT)
	}

	// 5. IPA v0.2.0: Halo-style succinct polynomial commitment folding (FoldIPA + VerifyAccumulatedIPA).
	ipaParams, err := ipa.DefaultIPAParams(8)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: DefaultIPAParams(8): %w", err)
	}
	_, poly1, err := ipa.CommitPolynomialInt64(ipaParams, []int64{3, 1, 4, 1, 5, 9, 2, 6})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: CommitPolynomialInt64(poly1): %w", err)
	}
	_, poly2, err := ipa.CommitPolynomialInt64(ipaParams, []int64{2, 7, 1, 8, 2, 8, 1, 8})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: CommitPolynomialInt64(poly2): %w", err)
	}
	claim1, _, err := ipa.ProveOpeningWithSuccinctChallengePoly(ipaParams, poly1, big.NewInt(13))
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ProveOpening(claim1): %w", err)
	}
	claim2, _, err := ipa.ProveOpeningWithSuccinctChallengePoly(ipaParams, poly2, big.NewInt(29))
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ProveOpening(claim2): %w", err)
	}
	claims := []*ipa.IPAOpeningClaim{claim1, claim2}
	accInst, err := ipa.FoldIPA(ipaParams, claims)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: FoldIPA: %w", err)
	}
	ipaVerified := ipa.VerifyAccumulatedIPA(ipaParams, claims, accInst)
	if !ipaVerified {
		return nil, errors.New("commerce/wave6: VerifyAccumulatedIPA returned false")
	}

	return &FRTBPillar1FROSTSPDZBFVRiskReport{
		Pillar1:                       pillar1,
		Camt054XMLBytes:               len(xmlBytes),
		IntradayLadder:                ladder,
		FROSTThreshold:                3,
		FROSTParticipants:             5,
		FROSTInitialSignatureVerified: initOK,
		FROSTRefreshPreservedGroupKey: groupKeyPreserved,
		FROSTPostRefreshVerified:      postRefreshOK,
		SPDZNetExposure:               spdzRep,
		ECDHPSIIntersection:           psiRes.Intersection,
		BFVExpectedInnerProductModT:   expectedDotModT,
		BFVDecryptedInnerProductSlot0: decSlots[0],
		BFVInnerProductExactMatch:     bfvExact,
		IPAFoldedClaimsCount:          len(claims),
		IPAAccumulatedVerified:        ipaVerified,
		AllCertified: initOK && groupKeyPreserved && postRefreshOK &&
			spdzRep.MACTranscript.TotalSigma.IsZero() && psiRes.Cardinality == 2 &&
			bfvExact && ipaVerified,
	}, nil
}

// --- Consolidated from commerce_wave7_bridge.go ---

// OrderBookFBAIRRBBLCRReport summarizes the Wave 7 institutional market microstructure,
// sovereign/combinatorial auction clearing, Basel III ALM/liquidity, ISO 20022 pacs.009.001.10,
// and Rényi differential-privacy blotter accounting suite.
type OrderBookFBAIRRBBLCRReport struct {
	OrderBookVersion          string                              `json:"orderbook_version"`
	IcebergReplenished        bool                                `json:"iceberg_replenished"`
	STPPreventedSelfTrade     bool                                `json:"stp_prevented_self_trade"`
	STPCanceledMakerQty       int64                               `json:"stp_canceled_maker_qty"`
	Microstructure            orderbook.L3MicrostructureAnalytics `json:"microstructure"`
	FBAOutcome                auction.FrequentBatchOutcome        `json:"fba_outcome"`
	TreasuryOutcome           auction.TreasuryAuctionOutcome      `json:"treasury_outcome"`
	VCGVerification           auction.VCGVerificationReport       `json:"vcg_verification"`
	IRRBB                     *ledger.IRRBBStandardizedReport     `json:"irrbb"`
	LCR                       *ledger.BaselLCRReport              `json:"lcr"`
	NSFR                      *ledger.BaselNSFRReport             `json:"nsfr"`
	Pacs009V10SettledMinor    int64                               `json:"pacs009_v10_settled_minor"`
	Pacs009V10TrialBalanceOK  bool                                `json:"pacs009_v10_trial_balance_ok"`
	Pacs009V10CoverVerified   bool                                `json:"pacs009_v10_cover_verified"`
	DPBlotterNoisyNotionalSum int64                               `json:"dp_blotter_noisy_notional_sum"`
	DPBlotterEpsilon          float64                             `json:"dp_blotter_epsilon"`
	DPBlotterOptimalAlpha     float64                             `json:"dp_blotter_optimal_alpha"`
	DPBlotterDelta            float64                             `json:"dp_blotter_delta"`
	AllCertified              bool                                `json:"all_certified"`
}

// DefaultWave7IRRBB19BucketPortfolio builds a banking-book repricing profile spanning all 19 BCBS SRP31 time buckets.
func DefaultWave7IRRBB19BucketPortfolio() ledger.IRRBBPortfolioInput {
	buckets := ledger.IRRBBAllTimeBuckets()
	cfs := make([]ledger.IRRBBRepricingCashflow, 0, len(buckets))
	for i, bk := range buckets {
		side := "ASSET"
		amt := int64(35_000_000_00 + int64(i)*4_000_000_00)
		if i < 7 {
			// Short-dated deposit/funding repricing liabilities + long-dated fixed-rate loan assets
			side = "LIABILITY"
			amt = int64(60_000_000_00 + int64(i)*3_000_000_00)
		}
		cfs = append(cfs, ledger.IRRBBRepricingCashflow{
			PositionID:  fmt.Sprintf("SRP31-SLOT-%02d", i+1),
			Side:        side,
			Bucket:      bk,
			AmountMinor: amt,
		})
	}
	return ledger.IRRBBPortfolioInput{
		PortfolioID:       "WAVE7-ALM-BANKING-BOOK",
		Currency:          "USD",
		Tier1CapitalMinor: 2_500_000_000_00, // $2.5B Tier 1 capital
		BaseYieldCurveBps: 350,              // 3.50% baseline
		Cashflows:         cfs,
	}
}

// EvaluateOrderBookFBAIRRBBAndLCRSuite executes the Wave 7 Commerce & Quant domain certification suite.
func EvaluateOrderBookFBAIRRBBAndLCRSuite(ctx context.Context) (*OrderBookFBAIRRBBLCRReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. OrderBook v0.2.0: L3 Price-Time Priority, Iceberg peak replenishment, STP, & Microstructure.
	book := orderbook.NewL3OrderBook("BTC-USD")
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:               "ask-iceberg-1",
		ParticipantID:    "MM-ALPHA",
		Side:             "SELL",
		Price:            65010,
		TimeInForce:      orderbook.GTC,
		PeakDisplayQty:   10,
		DisplayQty:       10,
		HiddenReserveQty: 20,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(ask-iceberg-1): %w", err)
	}
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "ask-lit-2",
		ParticipantID: "MM-BETA",
		Side:          "SELL",
		Price:         65010,
		TimeInForce:   orderbook.GTC,
		DisplayQty:    8,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(ask-lit-2): %w", err)
	}
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "bid-lit-1",
		ParticipantID: "MM-GAMMA",
		Side:          "BUY",
		Price:         65000,
		TimeInForce:   orderbook.GTC,
		DisplayQty:    15,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(bid-lit-1): %w", err)
	}

	// Sweep 12 units against 65010: consumes ask-iceberg-1's visible 10 (triggering FIFO replenishment of 10 to back of queue) + 2 of ask-lit-2.
	sweepRep, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "buy-taker-sweep",
		ParticipantID: "TAKER-FUND-1",
		Side:          "BUY",
		Price:         65010,
		TimeInForce:   orderbook.IOC,
		DisplayQty:    12,
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(buy-taker-sweep): %w", err)
	}
	icebergReplenished := false
	for _, f := range sweepRep.Fills {
		if f.MakerOrderID == "ask-iceberg-1" && f.MakerReplenished {
			icebergReplenished = true
		}
	}
	if !icebergReplenished || sweepRep.FilledQty != 12 {
		return nil, fmt.Errorf("commerce/wave7: expected iceberg replenishment on 12-lot sweep, got %+v", sweepRep)
	}

	// Drain remaining 6 units of MM-BETA so MM-ALPHA's replenished iceberg is at the front of 65010, then test STP!
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "buy-taker-drain-beta",
		ParticipantID: "TAKER-FUND-2",
		Side:          "BUY",
		Price:         65010,
		TimeInForce:   orderbook.IOC,
		DisplayQty:    6,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(buy-taker-drain-beta): %w", err)
	}

	// MM-ALPHA submits a crossing BUY with STPCancelOldest: cancels MM-ALPHA's resting ask-iceberg-1 without wash trade!
	stpRep, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "buy-self-alpha",
		ParticipantID: "MM-ALPHA",
		Side:          "BUY",
		Price:         65010,
		TimeInForce:   orderbook.GTC,
		STPMode:       orderbook.STPCancelOldest,
		DisplayQty:    14,
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(buy-self-alpha): %w", err)
	}
	stpOK := len(stpRep.STPEvents) == 1 && stpRep.FilledQty == 0 && stpRep.STPEvents[0].MakerCanceledQty > 0
	if !stpOK {
		return nil, fmt.Errorf("commerce/wave7: expected STPCancelOldest to prevent wash fill, got %+v", stpRep)
	}

	// Post a fresh ask at 65020 so two-sided L3 microstructure analytics has both bid & ask quotes.
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:               "ask-top-refresh",
		ParticipantID:    "MM-DELTA",
		Side:             "SELL",
		Price:            65020,
		TimeInForce:      orderbook.GTC,
		PeakDisplayQty:   12,
		DisplayQty:       12,
		HiddenReserveQty: 12,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(ask-top-refresh): %w", err)
	}
	micro := orderbook.ComputeL3Microstructure(book, 5)
	if micro.BestBidTicks != 65010 || micro.BestAskTicks != 65020 || micro.SpreadTicks != 10 {
		return nil, fmt.Errorf("commerce/wave7: unexpected L3 microstructure: %+v", micro)
	}

	// 2. Auction v0.2.0: Frequent Batch Auction + Sovereign Multi-Unit Treasury + Combinatorial VCG DSIC.
	fbaOut, err := auction.ClearFrequentBatchAuction(auction.FrequentBatchConfig{
		BatchID:  "FBA-WAVE7-001",
		Symbol:   "ETH-USD",
		TickSize: 1,
		Orders: []auction.BatchOrder{
			{OrderID: "b1", ParticipantID: "BUYER-1", Side: "BUY", LimitPriceTicks: 3420, Quantity: 50},
			{OrderID: "b2", ParticipantID: "BUYER-2", Side: "BUY", LimitPriceTicks: 3410, Quantity: 40},
			{OrderID: "s1", ParticipantID: "SELLER-1", Side: "SELL", LimitPriceTicks: 3400, Quantity: 45},
			{OrderID: "s2", ParticipantID: "SELLER-2", Side: "SELL", LimitPriceTicks: 3410, Quantity: 35},
		},
	})
	if err != nil || !fbaOut.Cleared || !fbaOut.ExactConservationOK || fbaOut.MatchedVolume != 80 {
		return nil, fmt.Errorf("commerce/wave7: ClearFrequentBatchAuction failed: out=%+v err=%v", fbaOut, err)
	}

	wiRate := int64(418)
	tsyOut, err := auction.ClearMultiUnitTreasuryAuction(auction.TreasuryAuctionConfig{
		AuctionID:         "UST-10Y-WAVE7",
		SecurityTerm:      "10Y-UST",
		Mechanism:         auction.TreasurySinglePrice,
		OfferingAmount:    100_000_000,
		MaxBidderShareBps: auction.DefaultTreasuryBidderCapBps, // 35% cap
		WhenIssuedRateBps: &wiRate,
		Bids: []auction.TreasuryBid{
			{BidID: "nc-1", BidderID: "RETAIL-TREASURYDIRECT", NonCompetitive: true, Quantity: 10_000_000},
			{BidID: "pd-1", BidderID: "DEALER-ALPHA", RateBps: 415, Quantity: 50_000_000}, // shaved to 35,000,000 cap!
			{BidID: "pd-2", BidderID: "DEALER-BETA", RateBps: 418, Quantity: 35_000_000},
			{BidID: "pd-3", BidderID: "DEALER-GAMMA", RateBps: 420, Quantity: 35_000_000},
		},
	})
	if err != nil || tsyOut.TotalAwardedQuantity != 100_000_000 || tsyOut.BidderAwards["DEALER-ALPHA"] != 35_000_000 {
		return nil, fmt.Errorf("commerce/wave7: ClearMultiUnitTreasuryAuction failed: out=%+v err=%v", tsyOut, err)
	}

	vcgRep, err := auction.VerifyVCGProperties(auction.Config{
		NumItems: 3,
		Bids: []auction.PackageBid{
			{BidderID: "B1", Items: []int{0, 1}, Value: 90},
			{BidderID: "B2", Items: []int{1, 2}, Value: 85},
			{BidderID: "B3", Items: []int{0}, Value: 45},
			{BidderID: "B4", Items: []int{2}, Value: 55},
		},
		UniformMaxBound: 120,
	})
	if err != nil || !vcgRep.IndividuallyRational || !vcgRep.IncentiveCompatible || !vcgRep.NoPositiveTransfers {
		return nil, fmt.Errorf("commerce/wave7: VerifyVCGProperties failed: rep=%+v err=%v", vcgRep, err)
	}

	// 3. Ledger v0.11.0: IRRBB (19 buckets & 6 BCBS shocks) + LCR + NSFR + ISO 20022 pacs.009.001.10 FI Cover Settlement.
	irrbbRep, err := ledger.ComputeIRRBBStandardized(DefaultWave7IRRBB19BucketPortfolio())
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: ComputeIRRBBStandardized: %w", err)
	}
	if len(irrbbRep.Scenarios) != 6 || len(irrbbRep.Buckets) != 19 || irrbbRep.MaxEVELossMinor <= 0 {
		return nil, fmt.Errorf("commerce/wave7: unexpected IRRBB report: %+v", irrbbRep)
	}

	lcrRep, err := ledger.ComputeBaselLCR(ledger.BaselLCRInput{
		InstitutionID: "WAVE7-TREASURY-BANK",
		Currency:      "USD",
		HQLAAssets: []ledger.LCRHQLAAsset{
			{AssetID: "FED-RESERVES", Level: ledger.LCRHQLALevel1, MarketValueMinor: 95_000_000_00},
			{AssetID: "AGENCY-MBS-2A", Level: ledger.LCRHQLALevel2A, MarketValueMinor: 30_000_000_00},
			{AssetID: "IG-CORP-2B", Level: ledger.LCRHQLALevel2B, MarketValueMinor: 10_000_000_00},
		},
		CashOutflows: []ledger.LCRCashOutflow{
			{CategoryID: "RETAIL-STABLE", AmountMinor: 500_000_000_00, RunOffRateBps: 300},
			{CategoryID: "CORP-OPERATIONAL", AmountMinor: 240_000_000_00, RunOffRateBps: 2500},
			{CategoryID: "FI-UNSECURED", AmountMinor: 20_000_000_00, RunOffRateBps: 10_000},
		},
		CashInflows: []ledger.LCRCashInflow{
			{CategoryID: "PERFORMING-LOANS-30D", AmountMinor: 40_000_000_00, InflowRateBps: 5000},
		},
	})
	if err != nil || !lcrRep.Compliant || lcrRep.LCRBps < ledger.LCRMinimumComplianceBps {
		return nil, fmt.Errorf("commerce/wave7: ComputeBaselLCR failed: rep=%+v err=%v", lcrRep, err)
	}

	nsfrRep, err := ledger.ComputeBaselNSFR(ledger.BaselNSFRInput{
		InstitutionID: "WAVE7-TREASURY-BANK",
		Currency:      "USD",
		FundingItems: []ledger.NSFRFundingItem{
			{ItemID: "CET1-CAPITAL", Tier: ledger.NSFRASFCapitalAndLongTerm100, CarryingAmountMinor: 180_000_000_00},
			{ItemID: "RETAIL-DEPOSITS", Tier: ledger.NSFRASFStableRetail95, CarryingAmountMinor: 500_000_000_00},
			{ItemID: "CORP-OPERATIONAL", Tier: ledger.NSFRASFWholesaleOperational50, CarryingAmountMinor: 200_000_000_00},
		},
		AssetItems: []ledger.NSFRAssetItem{
			{ItemID: "CB-RESERVES", Tier: ledger.NSFRRSFCashAndCentralBank0, CarryingAmountMinor: 120_000_000_00},
			{ItemID: "UST-L1", Tier: ledger.NSFRRSFUnencumberedLevel1_5, CarryingAmountMinor: 160_000_000_00},
			{ItemID: "RESI-MORTGAGES", Tier: ledger.NSFRRSFResidentialMortgage65, CarryingAmountMinor: 400_000_000_00},
			{ItemID: "CORP-LOANS", Tier: ledger.NSFRRSFPerformingLoans85, CarryingAmountMinor: 200_000_000_00},
		},
	})
	if err != nil || !nsfrRep.Compliant || nsfrRep.NSFRBps < ledger.NSFRMinimumComplianceBps {
		return nil, fmt.Errorf("commerce/wave7: ComputeBaselNSFR failed: rep=%+v err=%v", nsfrRep, err)
	}

	now := time.Date(2026, 11, 15, 16, 0, 0, 0, time.UTC)
	pacsDoc, err := ledger.BuildPacs009V10FITransfer(ledger.Pacs009V10TransferSpec{
		MessageID:             "PACS009V10-WAVE7-001",
		CreationDateTime:      now,
		SettlementDate:        "2026-11-16",
		SettlementMethod:      "COVE",
		InstructingAgentBIC:   "CHASUS33XXX",
		InstructedAgentBIC:    "CITIUS33XXX",
		IntermediaryAgent1BIC: "IRVTUS3NXXX",
		InstructionID:         "INSTR-WAVE7-001",
		EndToEndID:            "E2E-WAVE7-001",
		TxID:                  "TX-WAVE7-001",
		SettlementPriority:    "HIGH",
		AmountMinor:           15_000_000_00,
		Currency:              "USD",
		DebtorFIBIC:           "DEUTDEFFXXX",
		DebtorFIName:          "Deutsche Bank AG",
		DebtorAccountIBAN:     "DE89370400440532013000",
		CreditorFIBIC:         "BARCGB22XXX",
		CreditorFIName:        "Barclays Bank PLC",
		CreditorAccountIBAN:   "GB29NWBK60161331926819",
		PurposeCode:           "INTC",
		RemittanceInfo:        "Wave 7 CBPR+ USD Cover Transfer",
		UnderlyingCustomerTransfer: &ledger.Pacs009V10UnderlyingCustomerCreditTransfer{
			DebtorName:            "EuroGrid GmbH",
			DebtorIBAN:            "DE89370400440532013000",
			DebtorAgentBIC:        "DEUTDEFFXXX",
			CreditorAgentBIC:      "BARCGB22XXX",
			CreditorName:          "Thames Turbines PLC",
			CreditorIBAN:          "GB29NWBK60161331926819",
			InstructedAmountMinor: 15_000_000_00,
			InstructedCurrency:    "USD",
			RemittanceInfo:        "HVDC Transformer Settlement",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: BuildPacs009V10FITransfer: %w", err)
	}
	eng := ledger.NewEngine()
	for _, sp := range []ledger.AccountSpec{
		{ID: "nostro:usd:citi", Name: "USD Nostro at Citi", Type: ledger.AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "vostro:usd:deut", Name: "USD Vostro Deutsche Bank", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "equity:usd:tier1", Name: "USD Tier 1 Capital", Type: ledger.AccountEquity, Currency: "USD"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			return nil, fmt.Errorf("commerce/wave7: RegisterAccount(%s): %w", sp.ID, err)
		}
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "wave7-prefund-nostro",
		Description: "Prefund USD Nostro and Vostro",
		Timestamp:   now,
		Postings: []ledger.Posting{
			{AccountID: "nostro:usd:citi", Type: ledger.EntryDebit, AmountCents: 25_000_000_00, Currency: "USD"},
			{AccountID: "vostro:usd:deut", Type: ledger.EntryCredit, AmountCents: 15_000_000_00, Currency: "USD"},
			{AccountID: "equity:usd:tier1", Type: ledger.EntryCredit, AmountCents: 10_000_000_00, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: prefund Nostro/Vostro: %w", err)
	}
	pacsRes, err := ledger.SettlePacs009V10FITransfer(eng, ledger.Pacs009V10SettlementRequest{
		SettlementID:    "SETTLE-WAVE7-COV-01",
		Direction:       ledger.Pacs009V10OutboundNostro,
		NostroAccountID: "nostro:usd:citi",
		VostroAccountID: "vostro:usd:deut",
		Document:        pacsDoc,
		SettledAt:       now,
	})
	if err != nil || !pacsRes.TrialBalanceOK || len(pacsRes.Legs) != 1 || !pacsRes.Legs[0].IsCoverPayment {
		return nil, fmt.Errorf("commerce/wave7: SettlePacs009V10FITransfer failed: res=%+v err=%v", pacsRes, err)
	}

	// 4. Privacy v0.2.0: Rényi DP Accountant + Discrete Gaussian Blotter Notional Release.
	rdp := privacy.NewRDPAccountant()
	blotterNotionals := []int64{4100, 4250, 3980, 4600, 4120, 4390}
	noisySum, err := privacy.ReleaseDPInt64Sum(blotterNotionals, 0, 5000, 15000, 1, rdp)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: ReleaseDPInt64Sum: %w", err)
	}
	if err := rdp.RecordSubsampledGaussian(0.02, 4.0, 10); err != nil {
		return nil, fmt.Errorf("commerce/wave7: RecordSubsampledGaussian: %w", err)
	}
	const delta = 1e-6
	eps, optAlpha := rdp.ConvertToApproxDP(delta)
	if eps <= 0 || optAlpha <= 1.0 {
		return nil, errors.New("commerce/wave7: invalid (epsilon, delta)-DP conversion from RDPAccountant")
	}

	allCertified := icebergReplenished &&
		stpOK &&
		fbaOut.Cleared &&
		fbaOut.ExactConservationOK &&
		tsyOut.TotalAwardedQuantity == 100_000_000 &&
		vcgRep.IndividuallyRational &&
		vcgRep.IncentiveCompatible &&
		len(irrbbRep.Scenarios) == 6 &&
		lcrRep.Compliant &&
		nsfrRep.Compliant &&
		pacsRes.TrialBalanceOK &&
		pacsRes.Legs[0].IsCoverPayment &&
		eps > 0

	return &OrderBookFBAIRRBBLCRReport{
		OrderBookVersion:          orderbook.Version,
		IcebergReplenished:        icebergReplenished,
		STPPreventedSelfTrade:     stpOK,
		STPCanceledMakerQty:       stpRep.STPEvents[0].MakerCanceledQty,
		Microstructure:            micro,
		FBAOutcome:                fbaOut,
		TreasuryOutcome:           tsyOut,
		VCGVerification:           vcgRep,
		IRRBB:                     irrbbRep,
		LCR:                       lcrRep,
		NSFR:                      nsfrRep,
		Pacs009V10SettledMinor:    pacsRes.TotalSettledMinor,
		Pacs009V10TrialBalanceOK:  pacsRes.TrialBalanceOK,
		Pacs009V10CoverVerified:   pacsRes.Legs[0].IsCoverPayment,
		DPBlotterNoisyNotionalSum: noisySum,
		DPBlotterEpsilon:          eps,
		DPBlotterOptimalAlpha:     optAlpha,
		DPBlotterDelta:            delta,
		AllCertified:              allCertified,
	}, nil
}

// --- Consolidated from commerce_wave8_bridge.go ---

// SACVASMAMinCostFlowCamt053Request configures optional parameters for the Commerce Wave 8 treasury & quant endpoint.
type SACVASMAMinCostFlowCamt053Request struct {
	PortfolioID          string `json:"portfolio_id,omitempty"`
	EntityID             string `json:"entity_id,omitempty"`
	NostroFundingCostBps int64  `json:"nostro_funding_cost_bps,omitempty"`
}

// SACVASMAMinCostFlowCamt053Report summarizes end-to-end verification of Commerce Pack Wave 8:
//   - ledger v0.12.0 (Basel III MAR50 SA-CVA + Basel III OPE25 SMA OpRisk + ISO 20022 camt.053.001.10 three-way reconciliation)
//   - mincostflow v0.2.0 (Goldberg-Tarjan cost-scaling circulation + multilateral FX/RTGS liquidity netting compression)
type SACVASMAMinCostFlowCamt053Report struct {
	LedgerVersion                string                              `json:"ledger_version"`
	MinCostFlowVersion           string                              `json:"mincostflow_version"`
	SACVAUnhedgedCapitalMinor    int64                               `json:"sacva_unhedged_capital_minor"`
	SACVAHedgedCapitalMinor      int64                               `json:"sacva_hedged_capital_minor"`
	SACVAHedgedRWAMinor          int64                               `json:"sacva_hedged_rwa_minor"`
	SACVAHedgeReliefVerified     bool                                `json:"sacva_hedge_relief_verified"`
	SMABusinessIndicatorBucket   int                                 `json:"sma_business_indicator_bucket"`
	SMAORCMinor                  int64                               `json:"sma_orc_minor"`
	SMAOpRiskRWAMinor            int64                               `json:"sma_op_risk_rwa_minor"`
	CirculationMinCost           int64                               `json:"circulation_min_cost"`
	CirculationStrongDualityZero bool                                `json:"circulation_strong_duality_zero"`
	NettingPlan                  mincostflow.MultilateralNettingPlan `json:"netting_plan"`
	Camt053V10XMLBytes           int                                 `json:"camt053_v10_xml_bytes"`
	Camt053V10Reconciliation     *ledger.Camt053V10ReconcileReport   `json:"camt053_v10_reconciliation"`
	AllCertified                 bool                                `json:"all_certified"`
}

// EvaluateSACVASMAMinCostFlowAndCamt053Suite runs the Commerce Pack Wave 8 Basel III SA-CVA / SMA,
// Goldberg-Tarjan multilateral netting, and ISO 20022 camt.053.001.10 three-way EOD reconciliation pipeline.
func EvaluateSACVASMAMinCostFlowAndCamt053Suite(ctx context.Context, req SACVASMAMinCostFlowCamt053Request) (*SACVASMAMinCostFlowCamt053Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	portfolioID := strings.TrimSpace(req.PortfolioID)
	if portfolioID == "" {
		portfolioID = "PORT-WAVE8-TREASURY-SACVA"
	}
	entityID := strings.TrimSpace(req.EntityID)
	if entityID == "" {
		entityID = "RAWGO-BANK-GROUP-USD"
	}
	nostroBps := req.NostroFundingCostBps
	if nostroBps <= 0 {
		nostroBps = 45
	}

	// 1. Ledger v0.12.0: Basel III MAR50 SA-CVA (unhedged vs single-name + index CDS hedged relief).
	sensitivities := []ledger.SACVASensitivity{
		{
			SensitivityID:    "S-FIN-CPTY-A",
			CounterpartyID:   "CPTY-ALPHA-BANK",
			RiskClass:        ledger.SACVARiskClassCreditIG,
			BucketID:         "FIN",
			RiskFactor:       "CPTY-ALPHA-BANK|5Y",
			Tenor:            "5Y",
			MarginType:       ledger.SACVAMarginDelta,
			SensitivityMinor: 180_000_000,
			RiskWeightBps:    500,
		},
		{
			SensitivityID:    "S-TECH-CPTY-B",
			CounterpartyID:   "CPTY-BETA-CLOUD",
			RiskClass:        ledger.SACVARiskClassCreditIG,
			BucketID:         "TECH",
			RiskFactor:       "CPTY-BETA-CLOUD|5Y",
			Tenor:            "5Y",
			MarginType:       ledger.SACVAMarginDelta,
			SensitivityMinor: 220_000_000,
			RiskWeightBps:    200,
		},
	}
	sacvaUnhedged, err := ledger.ComputeBaselSACVA(ledger.SACVAInput{
		PortfolioID:       portfolioID + "-UNHEDGED",
		ReportingCurrency: "USD",
		Sensitivities:     sensitivities,
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave8: ComputeBaselSACVA unhedged: %w", err)
	}
	sacvaHedged, err := ledger.ComputeBaselSACVA(ledger.SACVAInput{
		PortfolioID:       portfolioID,
		ReportingCurrency: "USD",
		Sensitivities:     sensitivities,
		Hedges: []ledger.SACVAHedgeInstrument{
			{
				HedgeID:          "H-CDS-ALPHA-AFFIL",
				HedgeType:        "SINGLE_NAME",
				ProxyRelation:    "AFFILIATE",
				CounterpartyID:   "CPTY-ALPHA-BANK",
				RiskClass:        ledger.SACVARiskClassCreditIG,
				BucketID:         "FIN",
				RiskFactor:       "CPTY-ALPHA-BANK|5Y",
				Tenor:            "5Y",
				SensitivityMinor: 120_000_000,
				RiskWeightBps:    500,
			},
			{
				HedgeID:          "H-CDX-IG-FIN",
				HedgeType:        "INDEX",
				RiskClass:        ledger.SACVARiskClassCreditIG,
				BucketID:         "FIN",
				SensitivityMinor: 200_000_000,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave8: ComputeBaselSACVA hedged: %w", err)
	}
	hedgeReliefOK := sacvaUnhedged.TotalSACVACapitalMinor > sacvaHedged.TotalSACVACapitalMinor && sacvaHedged.SACVARWAMinor > 0
	if !hedgeReliefOK {
		return nil, fmt.Errorf("commerce/wave8: expected SA-CVA hedge capital relief: unhedged=%d hedged=%d",
			sacvaUnhedged.TotalSACVACapitalMinor, sacvaHedged.TotalSACVACapitalMinor)
	}

	// 2. Ledger v0.12.0: Basel III OPE25 SMA Operational Risk Capital (Bucket 2 ILM > 0).
	smaRep, err := ledger.ComputeBaselSMAOpRisk(ledger.SMAOpRiskInput{
		EntityID:                   entityID,
		ReportingCurrency:          "USD",
		InterestIncomeMinor:        240_000_000_00,
		InterestExpenseMinor:       110_000_000_00,
		InterestEarningAssetsMinor: 4_500_000_000_00,
		DividendIncomeMinor:        15_000_000_00,
		FeeIncomeMinor:             195_000_000_00,
		FeeExpenseMinor:            45_000_000_00,
		OtherOperatingIncomeMinor:  30_000_000_00,
		OtherOperatingExpenseMinor: 20_000_000_00,
		NetPnLTradingBookMinor:     85_000_000_00,
		NetPnLBankingBookMinor:     40_000_000_00,
		AnnualHistoricalLossesMinor: []int64{
			18_000_000_00,
			22_000_000_00,
			20_000_000_00,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave8: ComputeBaselSMAOpRisk: %w", err)
	}
	if smaRep.ORCMinor <= 0 || smaRep.OpRiskRWAMinor != 125*smaRep.ORCMinor/10 {
		return nil, fmt.Errorf("commerce/wave8: unexpected SMA OpRisk report: %+v", smaRep)
	}

	// 3. MinCostFlow v0.2.0: Goldberg-Tarjan cost-scaling circulation + Multilateral Netting compression.
	circRep, err := mincostflow.SolveCostScalingCirculation(mincostflow.CostScalingConfig{
		NumNodes: 4,
		Supplies: []int64{500, 0, 0, -500},
		Arcs: []mincostflow.CostScalingArc{
			{From: 0, To: 1, Lower: 100, Upper: 400, Cost: 3},
			{From: 0, To: 2, Lower: 0, Upper: 400, Cost: 6},
			{From: 1, To: 2, Lower: 0, Upper: 250, Cost: -2},
			{From: 1, To: 3, Lower: 0, Upper: 350, Cost: 5},
			{From: 2, To: 3, Lower: 50, Upper: 450, Cost: 2},
		},
	})
	if err != nil || !circRep.FlowConservationVerified || !circRep.ComplementarySlacknessVerified || !circRep.StrongDualityZeroGapVerified {
		return nil, fmt.Errorf("commerce/wave8: SolveCostScalingCirculation failed: rep=%+v err=%v", circRep, err)
	}

	obligations := []mincostflow.NettingObligation{
		{ObligationID: "OBL-NYC-LON", From: "BANK_NYC", To: "BANK_LON", AmountMinor: 80_000_000_00},
		{ObligationID: "OBL-LON-FRA", From: "BANK_LON", To: "BANK_FRA", AmountMinor: 65_000_000_00},
		{ObligationID: "OBL-FRA-SGP", From: "BANK_FRA", To: "BANK_SGP", AmountMinor: 55_000_000_00},
		{ObligationID: "OBL-SGP-NYC", From: "BANK_SGP", To: "BANK_NYC", AmountMinor: 60_000_000_00},
		{ObligationID: "OBL-NYC-FRA", From: "BANK_NYC", To: "BANK_FRA", AmountMinor: 25_000_000_00},
	}
	corridors := []mincostflow.CreditLineCorridor{
		{CorridorID: "CL-NYC-LON", From: "BANK_NYC", To: "BANK_LON", CapacityMinor: 30_000_000_00, FundingCostBps: 12, Collateralized: true},
		{CorridorID: "CL-NYC-FRA", From: "BANK_NYC", To: "BANK_FRA", CapacityMinor: 25_000_000_00, FundingCostBps: 15, Collateralized: true},
	}
	netPlan, err := mincostflow.OptimizeMultilateralNettingFlow(obligations, corridors, nostroBps)
	if err != nil || netPlan.CompressionBps <= 0 || netPlan.FundingCostSavedMinor <= 0 || !netPlan.CirculationReport.StrongDualityZeroGapVerified {
		return nil, fmt.Errorf("commerce/wave8: OptimizeMultilateralNettingFlow failed: plan=%+v err=%v", netPlan, err)
	}

	// 4. Ledger v0.12.0: ISO 20022 camt.053.001.10 Statement Codec & Three-Way EOD Reconciliation.
	tmpDir, err := os.MkdirTemp("", "rawgo-commerce-wave8-camt053-*")
	if err != nil {
		return nil, fmt.Errorf("commerce/wave8: MkdirTemp: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	jrnl, err := ledger.OpenFileJournal(filepath.Join(tmpDir, "camt053_wave8.jrnl"))
	if err != nil {
		return nil, fmt.Errorf("commerce/wave8: OpenFileJournal: %w", err)
	}
	defer func() { _ = jrnl.Close() }()

	eng := ledger.NewEngine()
	eng.AttachJournal(jrnl)
	if err := eng.RegisterAccount(ledger.AccountSpec{ID: "cash:nostro:usd", Name: "USD Nostro Clearing", Type: ledger.AccountAsset, Currency: "USD"}); err != nil {
		return nil, err
	}
	if err := eng.RegisterAccount(ledger.AccountSpec{ID: "equity:treasury:usd", Name: "Treasury Capital", Type: ledger.AccountEquity, Currency: "USD"}); err != nil {
		return nil, err
	}
	if err := eng.RegisterAccount(ledger.AccountSpec{ID: "ap:rtgs:usd", Name: "RTGS Settlement Clearing", Type: ledger.AccountLiability, Currency: "USD"}); err != nil {
		return nil, err
	}

	fromTime := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	toTime := time.Date(2026, 11, 15, 23, 59, 59, 0, time.UTC)
	stmtTime := time.Date(2026, 11, 15, 22, 0, 0, 0, time.UTC)

	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-WAVE8-OPEN",
		Description: "Prior EOD Nostro balance",
		Timestamp:   fromTime.Add(-2 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: "cash:nostro:usd", Type: ledger.EntryDebit, AmountCents: 750_000_00, Currency: "USD"},
			{AccountID: "equity:treasury:usd", Type: ledger.EntryCredit, AmountCents: 750_000_00, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave8: CommitTransaction open: %w", err)
	}

	uetrIn := ledger.DeterministicUETR("commerce-wave8-camt053-in")
	uetrOut := ledger.DeterministicUETR("commerce-wave8-camt053-out")
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-WAVE8-IN-1",
		ExternalRef: uetrIn,
		Description: "Inbound multilateral netting receipt",
		Timestamp:   fromTime.Add(10 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: "cash:nostro:usd", Type: ledger.EntryDebit, AmountCents: 210_000_00, Currency: "USD"},
			{AccountID: "ap:rtgs:usd", Type: ledger.EntryCredit, AmountCents: 210_000_00, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave8: CommitTransaction inbound: %w", err)
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-WAVE8-OUT-2",
		ExternalRef: "E2E-WAVE8-OUT-002",
		Description: "Outbound net RTGS settlement",
		Timestamp:   fromTime.Add(15 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: "ap:rtgs:usd", Type: ledger.EntryDebit, AmountCents: 85_000_00, Currency: "USD"},
			{AccountID: "cash:nostro:usd", Type: ledger.EntryCredit, AmountCents: 85_000_00, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave8: CommitTransaction outbound: %w", err)
	}

	stmt, err := ledger.BuildCamt053V10Statement(ledger.Camt053V10StatementSpec{
		MessageID:                 "MSG-CAMT053V10-WAVE8",
		CreationDateTime:          stmtTime,
		StatementID:               "STMT-WAVE8-USD-01",
		AccountIBAN:               "DE89370400440532013000",
		AccountName:               "RawGo Sovereign Nostro USD",
		Currency:                  "USD",
		ServicerBIC:               "CHASUS33XXX",
		FromDateTime:              fromTime,
		ToDateTime:                toTime,
		StatementDate:             stmtTime,
		OpeningBalanceSignedMinor: 750_000_00,
		Entries: []ledger.Camt053V10Entry{
			{
				EntryRef:       "CAMT-EXT-IN-1",
				AmountMinor:    210_000_00,
				CreditDebitInd: "CRDT",
				Status:         "BOOK",
				BookingDate:    fromTime.Add(10 * time.Hour),
				ValueDate:      fromTime.Add(10 * time.Hour),
				BankTxCode:     "PMNT-RCDT-ESCT",
				UETR:           uetrIn,
				EndToEndID:     "E2E-WAVE8-IN-001",
			},
			{
				EntryRef:       "CAMT-EXT-OUT-2",
				AmountMinor:    85_000_00,
				CreditDebitInd: "DBIT",
				Status:         "BOOK",
				BookingDate:    fromTime.Add(15 * time.Hour),
				ValueDate:      fromTime.Add(15 * time.Hour),
				BankTxCode:     "PMNT-ICDT-ESCT",
				UETR:           uetrOut,
				EndToEndID:     "E2E-WAVE8-OUT-002",
			},
			{
				EntryRef:       "CAMT-EXT-PDNG-3",
				AmountMinor:    12_500_00,
				CreditDebitInd: "DBIT",
				Status:         "PDNG",
				BookingDate:    fromTime.Add(18 * time.Hour),
				ValueDate:      fromTime.Add(18 * time.Hour),
				BankTxCode:     "PMNT-ICDT-ESCT",
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave8: BuildCamt053V10Statement: %w", err)
	}
	rawXML, err := ledger.MarshalCamt053V10XML(stmt)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave8: MarshalCamt053V10XML: %w", err)
	}
	if !bytes.Contains(rawXML, []byte(ledger.ISO20022Camt053V10Namespace)) {
		return nil, fmt.Errorf("commerce/wave8: missing camt.053.001.10 namespace in XML")
	}
	parsedStmt, err := ledger.ParseCamt053V10XML(rawXML)
	if err != nil || !parsedStmt.ConservationVerified {
		return nil, fmt.Errorf("commerce/wave8: ParseCamt053V10XML failed: err=%v", err)
	}
	reconRep, err := ledger.ReconcileCamt053V10Statement(ledger.Camt053V10ReconcileRequest{
		Engine:    eng,
		Journal:   jrnl,
		AccountID: "cash:nostro:usd",
		RawXML:    rawXML,
	})
	if err != nil || !reconRep.ThreeWayReconciled || !reconRep.ClosingBalanceParityOK || !reconRep.ReconciliationBridgeZeroOK {
		return nil, fmt.Errorf("commerce/wave8: ReconcileCamt053V10Statement failed: rep=%+v err=%v", reconRep, err)
	}

	allOK := hedgeReliefOK && smaRep.ORCMinor > 0 && circRep.StrongDualityZeroGapVerified &&
		netPlan.CompressionBps > 0 && reconRep.ThreeWayReconciled

	return &SACVASMAMinCostFlowCamt053Report{
		LedgerVersion:                ledger.Version,
		MinCostFlowVersion:           mincostflow.Version,
		SACVAUnhedgedCapitalMinor:    sacvaUnhedged.TotalSACVACapitalMinor,
		SACVAHedgedCapitalMinor:      sacvaHedged.TotalSACVACapitalMinor,
		SACVAHedgedRWAMinor:          sacvaHedged.SACVARWAMinor,
		SACVAHedgeReliefVerified:     hedgeReliefOK,
		SMABusinessIndicatorBucket:   smaRep.BusinessIndicatorBucket,
		SMAORCMinor:                  smaRep.ORCMinor,
		SMAOpRiskRWAMinor:            smaRep.OpRiskRWAMinor,
		CirculationMinCost:           circRep.MinTotalCost,
		CirculationStrongDualityZero: circRep.StrongDualityZeroGapVerified,
		NettingPlan:                  netPlan,
		Camt053V10XMLBytes:           len(rawXML),
		Camt053V10Reconciliation:     reconRep,
		AllCertified:                 allOK,
	}, nil
}

// --- Consolidated from commerce_wave9_bridge.go ---

// IRBLEVLEXDvPBendersRequest configures optional parameters for the Commerce Wave 9 treasury & quant endpoint.
type IRBLEVLEXDvPBendersRequest struct {
	PortfolioID string `json:"portfolio_id,omitempty"`
	ISIN        string `json:"isin,omitempty"`
}

// IRBLEVLEXDvPBendersReport summarizes end-to-end verification of Commerce Pack Wave 9:
//   - ledger v0.13.0 (Basel III CRE30-36 F-IRB/A-IRB Credit RWA, LEV30 Leverage Ratio & LEX10-40 Connected-Counterparty Large Exposures,
//     ISO 20022 sese.023.001.11 / sese.025.001.11 Atomic Securities DvP Settlement, and pacs.010.001.05 FI Direct Debit)
//   - benders v0.2.0 (Two-Stage Stochastic L-Shaped Benders Decomposition, Magnanti-Wong Pareto cuts, and Multi-Currency Collateral Pre-Positioning)
type IRBLEVLEXDvPBendersReport struct {
	LedgerVersion                     string  `json:"ledger_version"`
	BendersVersion                    string  `json:"benders_version"`
	IRBTotalEADMinor                  int64   `json:"irb_total_ead_minor"`
	IRBTotalCreditRWAMinor            int64   `json:"irb_total_credit_rwa_minor"`
	IRBTotalPillar1CapitalMinor       int64   `json:"irb_total_pillar1_capital_minor"`
	IRBCET1ShortfallDeductionMinor    int64   `json:"irb_cet1_shortfall_deduction_minor"`
	LeverageRatioBps                  int64   `json:"leverage_ratio_bps"`
	GSIBLeverageBufferBps             int64   `json:"gsib_leverage_buffer_bps"`
	LeverageBufferCompliant           bool    `json:"leverage_buffer_compliant"`
	LEXConnectedGroupCount            int     `json:"lex_connected_group_count"`
	AllLargeExposuresCompliant        bool    `json:"all_large_exposures_compliant"`
	DvPISIN                           string  `json:"dvp_isin"`
	DvPSettledQuantityUnits           int64   `json:"dvp_settled_quantity_units"`
	DvPSettledAmountMinor             int64   `json:"dvp_settled_amount_minor"`
	DvPHerstattRollbackVerified       bool    `json:"dvp_herstatt_rollback_verified"`
	DvPConfirmationXMLBytes           int     `json:"dvp_confirmation_xml_bytes"`
	Pacs010XMLBytes                   int     `json:"pacs010_xml_bytes"`
	BendersLShapedIterations          int     `json:"benders_lshaped_iterations"`
	BendersMagnantiWongStrengthened   bool    `json:"benders_magnanti_wong_strengthened"`
	BendersExtensiveFormVerified      bool    `json:"benders_extensive_form_verified"`
	CollateralTotalExpectedCost       float64 `json:"collateral_total_expected_cost"`
	CollateralPrimalDualOptimalityGap float64 `json:"collateral_primal_dual_optimality_gap"`
	AllCertified                      bool    `json:"all_certified"`
}

// EvaluateIRBLEVLEXDvPAndBendersSuite runs the Commerce Pack Wave 9 Basel III IRB / LEV30 / LEX,
// ISO 20022 sese.023/sese.025 DvP + pacs.010 FI Direct Debit, and Stochastic Benders collateral allocation pipeline.
func EvaluateIRBLEVLEXDvPAndBendersSuite(ctx context.Context, req IRBLEVLEXDvPBendersRequest) (*IRBLEVLEXDvPBendersReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	portfolioID := strings.TrimSpace(req.PortfolioID)
	if portfolioID == "" {
		portfolioID = "PORT-WAVE9-IRB-TREASURY"
	}
	isin := strings.TrimSpace(req.ISIN)
	if isin == "" {
		isin = "US0378331005"
	}

	// 1. Ledger v0.13.0: Basel III CRE30-CRE36 IRB Credit Risk Capital & Expected-Loss Shortfall.
	irbRep, err := ledger.ComputeBaselIRBCreditRWA(ledger.IRBPortfolioInput{
		PortfolioID:       portfolioID,
		ReportingCurrency: "USD",
		Exposures: []ledger.IRBExposureInput{
			{
				ExposureID:             "EXP-CORP-FIRB-1",
				ObligorID:              "OBL-GLOBAL-IND",
				ExposureClass:          ledger.IRBClassCorporate,
				Approach:               ledger.IRBApproachFIRB,
				EADMinor:               120_000_000_00,
				PDBps:                  125, // 1.25%
				MaturityYears:          3.0,
				SpecificProvisionMinor: 400_000_00,
			},
			{
				ExposureID:             "EXP-SME-FIRB-2",
				ObligorID:              "OBL-MIDMARKET-SME",
				ExposureClass:          ledger.IRBClassCorporate,
				Approach:               ledger.IRBApproachFIRB,
				EADMinor:               45_000_000_00,
				PDBps:                  180, // 1.80%
				MaturityYears:          2.5,
				AnnualSalesMillions:    22.0,
				SpecificProvisionMinor: 150_000_00,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: ComputeBaselIRBCreditRWA: %w", err)
	}
	if irbRep.TotalCreditRWAMinor <= 0 || irbRep.TotalPillar1CapitalMinor <= 0 || irbRep.AuditHashHex == "" {
		return nil, fmt.Errorf("commerce/wave9: unexpected IRB report: %+v", irbRep)
	}

	// 2. Ledger v0.13.0: Basel III LEV30 Leverage Ratio & LEX10-40 Connected-Counterparty Large Exposures.
	levLexRep, err := ledger.ComputeBaselLeverageAndLargeExposures(
		ledger.LeverageRatioInput{
			ReportingCurrency:              "USD",
			Tier1CapitalMinor:              600_000_000_00, // $600M Tier 1
			IsGSIB:                         true,
			GSIBBucket:                     2,                // 1.5% HLA -> 75 bps leverage buffer -> 375 bps total
			OnBalanceSheetGrossAssetsMinor: 9_200_000_000_00, // $9.2B
			DerivativeRCMinor:              120_000_000_00,
			DerivativePFEMinor:             180_000_000_00,
			OBSCommitments40PctMinor:       300_000_000_00,
		},
		[]ledger.LargeExposureCounterparty{
			{
				CounterpartyID:      "CPTY-ALPHA-HOLDING",
				Name:                "Alpha Holding Corp",
				OnBalanceSheetMinor: 55_000_000_00,
				DerivativeEADMinor:  15_000_000_00,
			},
			{
				CounterpartyID:      "CPTY-ALPHA-SUPPLIER",
				Name:                "Alpha Captive Supplier",
				OnBalanceSheetMinor: 35_000_000_00,
			},
		},
		[]ledger.EconomicInterdependenceLink{
			{
				FromCounterpartyID: "CPTY-ALPHA-HOLDING",
				ToCounterpartyID:   "CPTY-ALPHA-SUPPLIER",
				DependencyTier1Bps: 650, // 6.50% >= 5.00% Tier 1 merges both into 1 connected group ($105M < 25% * $600M = $150M)
				LinkType:           "REVENUE",
			},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: ComputeBaselLeverageAndLargeExposures: %w", err)
	}
	if !levLexRep.MinimumLeverageCompliant || !levLexRep.LeverageBufferCompliant ||
		!levLexRep.AllLargeExposuresCompliant || len(levLexRep.ConnectedGroups) != 1 {
		return nil, fmt.Errorf("commerce/wave9: unexpected LEV30/LEX report: %+v", levLexRep)
	}

	// 3. Ledger v0.13.0: ISO 20022 sese.023.001.11 / sese.025.001.11 Atomic Securities DvP + pacs.010.001.05 FI Direct Debit.
	eng := ledger.NewEngine()
	for _, sp := range []ledger.AccountSpec{
		{ID: "dca:usd:buyer", Name: "Buyer USD DCA", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "dca:usd:seller", Name: "Seller USD DCA", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "dca:usd:cb_omnibus", Name: "Central Bank Omnibus", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "sfkpg:sec:seller", Name: "Seller Safekeeping", Type: ledger.AccountLiability, Currency: "JPY"},
		{ID: "sfkpg:sec:buyer", Name: "Buyer Safekeeping", Type: ledger.AccountLiability, Currency: "JPY"},
		{ID: "sfkpg:sec:csd_box", Name: "CSD Immobilized Vault", Type: ledger.AccountAsset, Currency: "JPY"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			return nil, fmt.Errorf("commerce/wave9: RegisterAccount(%s): %w", sp.ID, err)
		}
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-WAVE9-SEED-CASH",
		Description: "Prefund buyer cash DCA",
		Postings: []ledger.Posting{
			{AccountID: "dca:usd:cb_omnibus", Type: ledger.EntryDebit, AmountMinor: 2_000_000_00, Currency: "USD"},
			{AccountID: "dca:usd:buyer", Type: ledger.EntryCredit, AmountMinor: 2_000_000_00, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave9: seed cash: %w", err)
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-WAVE9-SEED-SEC",
		Description: "Deposit custody shares",
		Postings: []ledger.Posting{
			{AccountID: "sfkpg:sec:csd_box", Type: ledger.EntryDebit, AmountMinor: 8_000, Currency: "JPY"},
			{AccountID: "sfkpg:sec:seller", Type: ledger.EntryCredit, AmountMinor: 8_000, Currency: "JPY"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave9: seed securities: %w", err)
	}

	seseDoc := ledger.Sese023Document{
		TransactionID:                "SESE023-WAVE9-001",
		CommonTradeID:                "TRD-WAVE9-8801",
		UETR:                         ledger.DeterministicUETR("commerce-wave9-sese023"),
		SecuritiesMovementType:       "DELI",
		PaymentType:                  "APMT",
		SecuritiesTxTypeCode:         "TRAD",
		TradeDate:                    "2026-11-16",
		SettlementDate:               "2026-11-17",
		ISIN:                         isin,
		SecurityDescription:          "SOVEREIGN TECH COMMON",
		QuantityType:                 "UNIT",
		QuantityUnits:                3_000,
		AccountOwnerBIC:              "CHASUS33XXX",
		SafekeepingAccountID:         "sfkpg:sec:seller",
		CashAccountOtherID:           "dca:usd:seller",
		DepositoryBIC:                "DTCYUS33XXX",
		DeliveringAgentBIC:           "CHASUS33XXX",
		DeliveringSafekeepingAccount: "sfkpg:sec:seller",
		ReceivingAgentBIC:            "CITIUS33XXX",
		ReceivingSafekeepingAccount:  "sfkpg:sec:buyer",
		SettlementCurrency:           "USD",
		SettlementAmountMinor:        750_000_00,
		CreditDebitInd:               "CRDT",
	}

	// Verify Herstatt principal-risk elimination: insufficient buyer cash leaves seller securities untouched.
	overCash := seseDoc
	overCash.TransactionID = "SESE023-WAVE9-FAIL-CASH"
	overCash.SettlementAmountMinor = 5_000_000_00
	_, failErr := ledger.SettleSecuritiesDvPSese023(eng, ledger.SecuritiesDvPSettlementRequest{
		SettlementID:        "DVP-WAVE9-FAIL-CASH",
		BuyerCashAccountID:  "dca:usd:buyer",
		SellerCashAccountID: "dca:usd:seller",
		Instruction:         &overCash,
	})
	herstattSafe := errors.Is(failErr, ledger.ErrInsufficientBalance) &&
		eng.Balance("sfkpg:sec:seller") == 8_000 &&
		eng.Balance("sfkpg:sec:buyer") == 0
	if !herstattSafe {
		return nil, fmt.Errorf("commerce/wave9: Herstatt rollback failed: err=%v seller=%d buyer=%d",
			failErr, eng.Balance("sfkpg:sec:seller"), eng.Balance("sfkpg:sec:buyer"))
	}

	rawSese023, err := ledger.EncodeISO20022Sese023(seseDoc)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: EncodeISO20022Sese023: %w", err)
	}
	dvpRes, err := ledger.SettleSecuritiesDvPSese023(eng, ledger.SecuritiesDvPSettlementRequest{
		SettlementID:        "DVP-WAVE9-OK-001",
		BuyerCashAccountID:  "dca:usd:buyer",
		SellerCashAccountID: "dca:usd:seller",
		RawXML:              rawSese023,
		SettledAt:           time.Date(2026, 11, 17, 15, 0, 0, 0, time.UTC),
	})
	if err != nil || !dvpRes.CashTrialBalanceOK || !dvpRes.AtomicDvPPrincipalSafeOK || len(dvpRes.ConfirmationXML) == 0 {
		return nil, fmt.Errorf("commerce/wave9: SettleSecuritiesDvPSese023 failed: res=%+v err=%v", dvpRes, err)
	}

	pacs010XML, err := ledger.EncodeISO20022Pacs010(ledger.Pacs010Document{
		MessageID:                        "MSG-PACS010-WAVE9-01",
		CreationDateTime:                 time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC),
		SettlementDate:                   "2026-11-16",
		SettlementMethod:                 "CLRG",
		ClearingSystem:                   "FDW",
		InstructingAgentBIC:              "CMEXUS33XXX",
		InstructedAgentBIC:               "CHASUS33XXX",
		TotalInterbankSettlementMinor:    125_000_00,
		TotalInterbankSettlementCurrency: "USD",
		CreditInstructions: []ledger.Pacs010CreditInstruction{
			{
				CreditID:               "CDT-CCP-VM-01",
				CreditorFIBIC:          "CMEXUS33XXX",
				CreditorFIName:         "CME Clearing House",
				CreditorAccountOtherID: "ccp:vm:usd",
				DirectDebitTxs: []ledger.Pacs010DirectDebitTx{
					{
						EndToEndID:           "E2E-PACS010-VM-001",
						UETR:                 ledger.DeterministicUETR("commerce-wave9-pacs010"),
						Currency:             "USD",
						AmountMinor:          125_000_00,
						DebtorFIBIC:          "CHASUS33XXX",
						DebtorFIName:         "Clearing Member Alpha",
						DebtorAccountOtherID: "dca:usd:buyer",
						DebtorAgentBIC:       "CHASUS33XXX",
						PurposeCode:          "MARG",
						RemittanceInfo:       "Intraday CCP Variation Margin Call",
					},
				},
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: EncodeISO20022Pacs010: %w", err)
	}
	parsedPacs010, err := ledger.ParseISO20022Pacs010(pacs010XML)
	if err != nil || parsedPacs010.TotalInterbankSettlementMinor != 125_000_00 {
		return nil, fmt.Errorf("commerce/wave9: ParseISO20022Pacs010 failed: parsed=%+v err=%v", parsedPacs010, err)
	}

	// 4. Benders v0.2.0: Two-Stage Stochastic L-Shaped Benders + Magnanti-Wong cut + Multi-Currency Collateral Allocation.
	stochProb := benders.StochasticBendersProblem{
		NumMaster:         2,
		MasterCost:        []float64{2.0, 3.0},
		MasterUpperBounds: []float64{10.0, 10.0},
		FixedRecourseW:    [][]float64{{1.0, -1.0}},
		Scenarios: []benders.StochasticScenario{
			{
				Name:        "calm_demand",
				Probability: 0.5,
				CostQ:       []float64{8.0, 0.0},
				W:           [][]float64{{1.0, -1.0}},
				H:           []float64{6.0},
				T:           [][]float64{{1.0, 1.0}},
			},
			{
				Name:        "surge_demand",
				Probability: 0.5,
				CostQ:       []float64{10.0, 0.0},
				W:           [][]float64{{1.0, -1.0}},
				H:           []float64{9.0},
				T:           [][]float64{{1.0, 2.0}},
			},
		},
	}
	lshapedRes, err := benders.SolveTwoStageStochasticBenders(stochProb, benders.BendersConfig{
		CutMode:             benders.CutModeMulti,
		UseMagnantiWong:     true,
		VerifyExtensiveForm: true,
	})
	if err != nil || !lshapedRes.AllCutsValidAtOptimumVerified || !lshapedRes.ExtensiveFormVerified || lshapedRes.OptimalityGap > 1e-6 {
		return nil, fmt.Errorf("commerce/wave9: SolveTwoStageStochasticBenders failed: res=%+v err=%v", lshapedRes, err)
	}

	mwCut, err := benders.GenerateMagnantiWongCut(stochProb.Scenarios[1], []float64{1.0, 2.0}, []float64{3.0, 3.0})
	if err != nil || !mwCut.ParetoStrengthened || mwCut.Kind != "optimality" {
		return nil, fmt.Errorf("commerce/wave9: GenerateMagnantiWongCut failed: cut=%+v err=%v", mwCut, err)
	}

	collRes, err := benders.OptimizeStochasticCollateralAllocation(benders.StochasticCollateralRequest{
		BaseCurrency:              "USD",
		TotalCollateralBudgetBase: 150.0,
		Currencies: []benders.CollateralCurrencySpec{
			{
				Currency:              "USD",
				SpotFXToBase:          1.0,
				CashCarryCostRate:     0.015,
				CreditLineFeeRate:     0.005,
				MaxCashCollateral:     120.0,
				MaxCreditLine:         80.0,
				MaxEmergencyLiquidity: 100.0,
				EmergencyPenaltyRate:  0.08,
			},
			{
				Currency:              "EUR",
				SpotFXToBase:          1.10,
				CashCarryCostRate:     0.012,
				CreditLineFeeRate:     0.004,
				MaxCashCollateral:     100.0,
				MaxCreditLine:         70.0,
				MaxEmergencyLiquidity: 100.0,
				EmergencyPenaltyRate:  0.08,
			},
		},
		Scenarios: []benders.CollateralStressScenario{
			{
				Name:                  "baseline_clearing",
				Probability:           0.6,
				MarginObligations:     map[string]float64{"USD": 60.0, "EUR": 45.0},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.01, "EUR": 0.02},
				CreditLineDrawRate:    map[string]float64{"USD": 0.03, "EUR": 0.03},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.01,
			},
			{
				Name:                  "eur_fx_squeeze",
				Probability:           0.4,
				MarginObligations:     map[string]float64{"USD": 85.0, "EUR": 80.0},
				StressedFXToBase:      map[string]float64{"USD": 1.0, "EUR": 1.18},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.02, "EUR": 0.05},
				CreditLineDrawRate:    map[string]float64{"USD": 0.045, "EUR": 0.05},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.015,
			},
		},
	})
	if err != nil || math.Abs(collRes.PrimalDualOptimalityGap) > 1e-6 || collRes.TotalExpectedCost <= 0 {
		return nil, fmt.Errorf("commerce/wave9: OptimizeStochasticCollateralAllocation failed: res=%+v err=%v", collRes, err)
	}

	allOK := irbRep.TotalCreditRWAMinor > 0 &&
		levLexRep.LeverageBufferCompliant &&
		levLexRep.AllLargeExposuresCompliant &&
		herstattSafe &&
		dvpRes.CashTrialBalanceOK &&
		dvpRes.AtomicDvPPrincipalSafeOK &&
		len(pacs010XML) > 0 &&
		lshapedRes.ExtensiveFormVerified &&
		mwCut.ParetoStrengthened &&
		math.Abs(collRes.PrimalDualOptimalityGap) <= 1e-6

	return &IRBLEVLEXDvPBendersReport{
		LedgerVersion:                     ledger.Version,
		BendersVersion:                    "v0.2.0",
		IRBTotalEADMinor:                  irbRep.TotalEADMinor,
		IRBTotalCreditRWAMinor:            irbRep.TotalCreditRWAMinor,
		IRBTotalPillar1CapitalMinor:       irbRep.TotalPillar1CapitalMinor,
		IRBCET1ShortfallDeductionMinor:    irbRep.CET1ShortfallDeductionMinor,
		LeverageRatioBps:                  levLexRep.LeverageRatioBps,
		GSIBLeverageBufferBps:             levLexRep.GSIBLeverageBufferBps,
		LeverageBufferCompliant:           levLexRep.LeverageBufferCompliant,
		LEXConnectedGroupCount:            len(levLexRep.ConnectedGroups),
		AllLargeExposuresCompliant:        levLexRep.AllLargeExposuresCompliant,
		DvPISIN:                           dvpRes.ISIN,
		DvPSettledQuantityUnits:           dvpRes.SettledQuantityUnits,
		DvPSettledAmountMinor:             dvpRes.SettledAmountMinor,
		DvPHerstattRollbackVerified:       herstattSafe,
		DvPConfirmationXMLBytes:           len(dvpRes.ConfirmationXML),
		Pacs010XMLBytes:                   len(pacs010XML),
		BendersLShapedIterations:          lshapedRes.Iterations,
		BendersMagnantiWongStrengthened:   mwCut.ParetoStrengthened,
		BendersExtensiveFormVerified:      lshapedRes.ExtensiveFormVerified,
		CollateralTotalExpectedCost:       collRes.TotalExpectedCost,
		CollateralPrimalDualOptimalityGap: collRes.PrimalDualOptimalityGap,
		AllCertified:                      allOK,
	}, nil
}
