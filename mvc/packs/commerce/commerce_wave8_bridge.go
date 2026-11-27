package commerce

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
)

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
	LedgerVersion                  string                               `json:"ledger_version"`
	MinCostFlowVersion             string                               `json:"mincostflow_version"`
	SACVAUnhedgedCapitalMinor      int64                                `json:"sacva_unhedged_capital_minor"`
	SACVAHedgedCapitalMinor        int64                                `json:"sacva_hedged_capital_minor"`
	SACVAHedgedRWAMinor            int64                                `json:"sacva_hedged_rwa_minor"`
	SACVAHedgeReliefVerified       bool                                 `json:"sacva_hedge_relief_verified"`
	SMABusinessIndicatorBucket     int                                  `json:"sma_business_indicator_bucket"`
	SMAORCMinor                    int64                                `json:"sma_orc_minor"`
	SMAOpRiskRWAMinor              int64                                `json:"sma_op_risk_rwa_minor"`
	CirculationMinCost             int64                                `json:"circulation_min_cost"`
	CirculationStrongDualityZero   bool                                 `json:"circulation_strong_duality_zero"`
	NettingPlan                    mincostflow.MultilateralNettingPlan  `json:"netting_plan"`
	Camt053V10XMLBytes             int                                  `json:"camt053_v10_xml_bytes"`
	Camt053V10Reconciliation       *ledger.Camt053V10ReconcileReport    `json:"camt053_v10_reconciliation"`
	AllCertified                   bool                                 `json:"all_certified"`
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
		EntityID:                  entityID,
		ReportingCurrency:         "USD",
		InterestIncomeMinor:       240_000_000_00,
		InterestExpenseMinor:      110_000_000_00,
		InterestEarningAssetsMinor: 4_500_000_000_00,
		DividendIncomeMinor:       15_000_000_00,
		FeeIncomeMinor:            195_000_000_00,
		FeeExpenseMinor:           45_000_000_00,
		OtherOperatingIncomeMinor: 30_000_000_00,
		OtherOperatingExpenseMinor: 20_000_000_00,
		NetPnLTradingBookMinor:    85_000_000_00,
		NetPnLBankingBookMinor:    40_000_000_00,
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
