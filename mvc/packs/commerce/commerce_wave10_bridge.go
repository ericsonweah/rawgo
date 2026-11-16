package commerce

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/networksimplex"
)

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
	LedgerVersion                       string   `json:"ledger_version"`
	NetworkSimplexVersion               string   `json:"network_simplex_version"`
	SecIRBEquityRiskWeightBps           int64    `json:"sec_irb_equity_risk_weight_bps"`
	SecIRBMezzRiskWeightBps             int64    `json:"sec_irb_mezz_risk_weight_bps"`
	SecIRBSeniorNonSTCRiskWeightBps     int64    `json:"sec_irb_senior_non_stc_risk_weight_bps"`
	SecIRBSeniorSTCRiskWeightBps        int64    `json:"sec_irb_senior_stc_risk_weight_bps"`
	SecIRBSeniorSupervisoryP            float64  `json:"sec_irb_senior_supervisory_p"`
	SecIRBSubordinationMonotone         bool     `json:"sec_irb_subordination_monotone"`
	SecIRBSTCReliefVerified             bool     `json:"sec_irb_stc_relief_verified"`
	SecSAFirstLossRiskWeightBps         int64    `json:"sec_sa_first_loss_risk_weight_bps"`
	SecSACapitalThresholdKA             float64  `json:"sec_sa_capital_threshold_ka"`
	OutputFloorRate                     float64  `json:"output_floor_rate"`
	OutputFloorUnflooredRWAMinor        int64    `json:"output_floor_unfloored_rwa_minor"`
	OutputFloorStandardizedRWAMinor     int64    `json:"output_floor_standardized_rwa_minor"`
	OutputFloorFlooredRWAMinor          int64    `json:"output_floor_floored_rwa_minor"`
	OutputFloorAddOnMinor               int64    `json:"output_floor_add_on_minor"`
	OutputFloorBinding                  bool     `json:"output_floor_binding"`
	CET1RatioBps                        int64    `json:"cet1_ratio_bps"`
	MDATriggerHeadroomBps               int64    `json:"mda_trigger_headroom_bps"`
	MDADistributableFactorPct           int      `json:"mda_distributable_factor_pct"`
	SimplexOptimalCost                  int64    `json:"simplex_optimal_cost"`
	SimplexPivots                       int      `json:"simplex_pivots"`
	SimplexDegeneratePivots             int      `json:"simplex_degenerate_pivots"`
	SimplexComplementarySlacknessOK     bool     `json:"simplex_complementary_slackness_ok"`
	SimplexFlows                        []int64  `json:"simplex_flows"`
	Colr016XMLBytes                     int      `json:"colr016_xml_bytes"`
	Colr016PostHaircutMinor             int64    `json:"colr016_post_haircut_minor"`
	Colr016SurplusDeficitMinor          int64    `json:"colr016_surplus_deficit_minor"`
	Colr016Status                       string   `json:"colr016_status"`
	Semt002XMLBytes                     int      `json:"semt002_xml_bytes"`
	Semt002TotalHoldingsMinor           int64    `json:"semt002_total_holdings_minor"`
	CustodyMatchedISINCount             int      `json:"custody_matched_isin_count"`
	CustodyTimingDiffISINCount          int      `json:"custody_timing_diff_isin_count"`
	CustodyBreakISINCount               int      `json:"custody_break_isin_count"`
	CustodyBreakStatusesVerified        []string `json:"custody_break_statuses_verified"`
	AllCertified                        bool     `json:"all_certified"`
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
