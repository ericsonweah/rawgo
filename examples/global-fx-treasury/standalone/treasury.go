// Package standalone implements the Global FX Treasury & Atomic CLS-Style PvP Clearing Desk
// using ONLY RawGo's self-contained primitives (auth, deploy, ledger, router, security, sqlite,
// unified, view) and the Go standard library — with ZERO import of github.com/ericsonweah/rawgo/mvc.
//
// Both standalone.TreasuryServer and the mvc.App showcase in examples/global-fx-treasury/main.go
// execute the exact same deterministic Nostro funding, multi-currency FX quotes, CLS-style atomic
// Payment-versus-Payment (PvP) settlements, ISO 20022 pacs.009.001.08 / camt.053.001.08 / camt.054.001.08
// flows, Nostro statement reconciliation, Basel III BCBS 248 intraday liquidity stress simulation,
// pure-Go SQLite v0.8.0 sqlite_stat4 + AUTOMATIC COVERING INDEX + FTS5 NEAR/UNINDEXED analytics,
// and Blade SSR/hydration templates so standalone↔MVC parity is verified bit-for-bit.
package standalone

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/view"
)

const (
	// InstitutionBIC is the canonical SWIFT BICFI for the Global FX Treasury showcase desk.
	InstitutionBIC = "RAWGUS33XXX"
	// InstitutionName is the legal institution name in ISO 20022 pacs.009 messages.
	InstitutionName = "RawGo Sovereign FX Treasury Bank NA"
	// DeskID identifies the G10 FX desk across ledger, SQLite analytics, and Blade views.
	DeskID = "FX-G10-CLS"
	// CustomTCPMagic4 is the 4-byte wire frame magic ("FXTK") multiplexed on the unified TCP port.
	CustomTCPMagic4 = "FXTK"
)

// TicketView represents one executed or guardrailed FX PvP ticket rendered by <x-fx-ticket>.
type TicketView struct {
	ID              string `json:"id"`
	UETR            string `json:"uetr"`
	Pair            string `json:"pair"`
	Rail            string `json:"rail"`
	Status          string `json:"status"`
	SoldLabel       string `json:"soldLabel"`
	BoughtLabel     string `json:"boughtLabel"`
	RateLabel       string `json:"rateLabel"`
	CounterpartyBIC string `json:"counterpartyBIC"`
}

// CorridorAnalyticsRow captures a SQLite v0.8.0 multi-table join + GROUPS window analytics row.
type CorridorAnalyticsRow struct {
	DealID            int64  `json:"deal_id"`
	Corridor          string `json:"corridor"`
	CounterpartyBIC   string `json:"counterparty_bic"`
	Rail              string `json:"rail"`
	TierBand          int64  `json:"tier_band"`
	SpreadPnLBps      int64  `json:"spread_pnl_bps"`
	PeerBandPnLBpsSum int64  `json:"peer_band_pnl_bps_sum"`
	SettlementCutoff  string `json:"settlement_cutoff,omitempty"`
}

// CommentarySearchHit represents a SQLite v0.8.0 FTS5 NEAR/^ + AUTOMATIC COVERING INDEX search result.
type CommentarySearchHit struct {
	RowID            int64   `json:"rowid"`
	Corridor         string  `json:"corridor"`
	CounterpartyBIC  string  `json:"counterparty_bic"`
	Commentary       string  `json:"commentary"`
	NostroAgent      string  `json:"nostro_agent"`
	SettlementCutoff string  `json:"settlement_cutoff"`
	BM25Score        float64 `json:"bm25_score"`
}

// TreasuryBook holds the deterministic multi-currency FX Treasury state, ISO 20022 pacs.009 / camt.053 / camt.054 payloads,
// Nostro reconciliation report, BCBS 248 intraday liquidity stress report, zero-Herstatt-risk proof, revaluation report,
// and SQLite v0.8.0 analytics snapshot.
type TreasuryBook struct {
	Desk                  *ledger.FXTreasuryDesk          `json:"-"`
	SQLitePath            string                          `json:"-"`
	Snapshot              ledger.FXTreasurySnapshot       `json:"snapshot"`
	Revaluation           *ledger.FXRevaluationReport     `json:"revaluation"`
	EURUSDPvP             *ledger.PvPSettlementResult     `json:"eurusd_pvp"`
	GBPUSDPvP             *ledger.PvPSettlementResult     `json:"gbpusd_pvp"`
	USDJPYPvP             *ledger.PvPSettlementResult     `json:"usdjpy_pvp"`
	AbortedHerstattCheck  *ledger.PvPSettlementResult     `json:"aborted_herstatt_check"`
	SampleOutboundPacs009 string                          `json:"sample_outbound_pacs009"`
	EURCamt053XML         string                          `json:"eur_camt053_xml"`
	EURNostroReconcile    *ledger.NostroReconcileReport   `json:"eur_nostro_reconcile"`
	USDCamt054XML         string                          `json:"usd_camt054_xml"`
	USDCamt054Ingest      *ledger.Camt054IngestResult     `json:"usd_camt054_ingest"`
	EURIntradayStress     *ledger.IntradayLiquidityReport `json:"eur_intraday_stress"`
	ZeroHerstattVerified  bool                            `json:"zero_herstatt_verified"`
	LedgerSequence        int64                           `json:"ledger_sequence"`
	Tickets               []TicketView                    `json:"tickets"`
	AnalyticsRows         []CorridorAnalyticsRow          `json:"analytics_rows"`
	JoinExplainFirstStep  string                          `json:"join_explain_first_step"`
	AutoIndexExplainStep  string                          `json:"auto_index_explain_step"`
	Stat4SampleCount      int                             `json:"stat4_sample_count"`
}

// BuildDeterministicTreasuryBook constructs the canonical 4-currency (USD, EUR, GBP, JPY) Nostro book,
// executes 3 settled CLS-style atomic PvP deals (EUR/USD, GBP/USD, USD/JPY) + 1 simulated counterparty
// pay-in failure proving HerstattExposureMinor == 0, computes USD mark-to-market revaluation, and populates
// + queries a pure-Go SQLite v0.7.0 WAL analytics database using ANALYZE cost-based join reordering,
// INDEXED BY verification, and GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING EXCLUDE TIES window frames.
func BuildDeterministicTreasuryBook(ctx context.Context, sqlitePath string) (*TreasuryBook, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	desk, err := ledger.NewFXTreasuryDesk(ledger.FXTreasuryConfig{
		DeskID:              DeskID,
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "GBP", "JPY"},
		InstitutionBIC:      InstitutionBIC,
		InstitutionName:     InstitutionName,
	})
	if err != nil {
		return nil, fmt.Errorf("NewFXTreasuryDesk: %w", err)
	}

	t0 := time.Date(2026, 11, 14, 13, 30, 0, 0, time.UTC)

	// 1. Seed G10 Nostro reserves (note JPY uses 0 minor digits per ISO 4217!).
	nostroSeeds := []struct {
		ccy string
		amt int64
		ref string
	}{
		{"USD", 25_000_000_00, "NOSTRO-OPEN-FEDNOW-USD"},
		{"EUR", 18_000_000_00, "NOSTRO-OPEN-TARGET2-EUR"},
		{"GBP", 12_000_000_00, "NOSTRO-OPEN-CHAPS-GBP"},
		{"JPY", 3_200_000_000, "NOSTRO-OPEN-BOJNET-JPY"},
	}
	for _, s := range nostroSeeds {
		if err := desk.FundNostro(s.ccy, s.amt, s.ref, t0); err != nil {
			return nil, fmt.Errorf("FundNostro(%s): %w", s.ccy, err)
		}
	}

	// 2. Issue single-use institutional quotes.
	quotes := []ledger.FXQuote{
		{
			QuoteID:       "QT-G10-EURUSD-01",
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			BidScaled:     108_500_000, // 1.08500000
			MidScaled:     108_520_000,
			AskScaled:     108_540_000,
			SpreadBps:     4,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
		{
			QuoteID:       "QT-G10-GBPUSD-02",
			BaseCurrency:  "GBP",
			QuoteCurrency: "USD",
			BidScaled:     126_800_000, // 1.26800000
			MidScaled:     126_825_000,
			AskScaled:     126_850_000,
			SpreadBps:     4,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
		{
			QuoteID:       "QT-G10-USDJPY-03",
			BaseCurrency:  "USD",
			QuoteCurrency: "JPY",
			BidScaled:     154_200_000_00, // 154.20000000 JPY per USD
			MidScaled:     154_220_000_00,
			AskScaled:     154_240_000_00,
			SpreadBps:     3,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
		{
			QuoteID:       "QT-G10-EURUSD-ABORT-04",
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			BidScaled:     108_550_000,
			MidScaled:     108_570_000,
			AskScaled:     108_590_000,
			SpreadBps:     4,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
	}
	for _, q := range quotes {
		if _, err := desk.CreateQuote(q); err != nil {
			return nil, fmt.Errorf("CreateQuote(%s): %w", q.QuoteID, err)
		}
	}

	// 3. Execute 3 atomic CLS-style PvP settlements + 1 counterparty shortfall abort (proving 0 Herstatt exposure).
	eurusdRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:        "FX-PVP-2026-0001",
		UETR:                "a18f4b62-3d19-4c9a-9f11-7102c81a4001",
		QuoteID:             "QT-G10-EURUSD-01",
		SellCurrency:        "EUR",
		SellAmountMinor:     2_500_000_00,
		BuyCurrency:         "USD",
		ExpectedBuyMinMinor: 2_710_000_00,
		CounterpartyBIC:     "DEUTDEFFXXX",
		CounterpartyName:    "Deutsche Bank AG Frankfurt",
		SettledAt:           t0.Add(1 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(EURUSD): %w", err)
	}

	gbpusdRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:        "FX-PVP-2026-0002",
		UETR:                "b29e5c73-4e20-4d8b-8a22-8213d92b5002",
		QuoteID:             "QT-G10-GBPUSD-02",
		SellCurrency:        "GBP",
		SellAmountMinor:     1_500_000_00,
		BuyCurrency:         "USD",
		ExpectedBuyMinMinor: 1_900_000_00,
		CounterpartyBIC:     "BARCGB22XXX",
		CounterpartyName:    "Barclays Bank PLC London",
		SettledAt:           t0.Add(2 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(GBPUSD): %w", err)
	}

	usdjpyRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:        "FX-PVP-2026-0003",
		UETR:                "c30f6d84-5f31-4e7c-9b33-9324ea3c6003",
		QuoteID:             "QT-G10-USDJPY-03",
		SellCurrency:        "USD",
		SellAmountMinor:     3_000_000_00,
		BuyCurrency:         "JPY",
		ExpectedBuyMinMinor: 462_000_000,
		CounterpartyBIC:     "BOTKJPJTXXX",
		CounterpartyName:    "MUFG Bank Ltd Tokyo",
		SettledAt:           t0.Add(3 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(USDJPY): %w", err)
	}

	abortRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:           "FX-PVP-2026-0004-GUARD",
		UETR:                   "d41a7e95-6a42-4f6d-ac44-0435fb4d7004",
		QuoteID:                "QT-G10-EURUSD-ABORT-04",
		SellCurrency:           "EUR",
		SellAmountMinor:        4_000_000_00,
		BuyCurrency:            "USD",
		ExpectedBuyMinMinor:    4_340_000_00,
		CounterpartyBIC:        "BNPAFRPPXXX",
		CounterpartyName:       "BNP Paribas SA Paris",
		CounterpartyFailReason: "CLS_PAY_IN_TIMED_OUT_COUNTERPARTY",
		SettledAt:              t0.Add(4 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(ABORT): %w", err)
	}

	// Verify outbound ISO 20022 pacs.009.001.08 parses cleanly.
	if _, err := ledger.ParseISO20022Pacs009(eurusdRes.OutboundPacs009XML); err != nil {
		return nil, fmt.Errorf("ParseISO20022Pacs009 verification: %w", err)
	}

	// 4. Reconcile EUR TARGET2 Nostro statement via ISO 20022 camt.053.001.08 (matching the settled
	//    2,500,000.00 EUR PvP pay-in + booking a 25.00 EUR correspondent clearing fee), and ingest
	//    a real-time USD FedNow camt.054.001.08 pending intraday credit notification.
	eurCamt053Msg := &ledger.Camt053Message{
		MessageID:        "MSG-CAMT053-TARGET2-20261114",
		CreationDateTime: t0.Add(4*time.Minute + 30*time.Second),
		Statements: []ledger.Camt053Statement{
			{
				StatementID:         "STMT-EUR-TARGET2-20261114-01",
				CreationDateTime:    t0.Add(4*time.Minute + 30*time.Second),
				AccountOtherID:      "TARGET2-NOSTRO-RAWGUS33-EUR",
				ServicerBIC:         "MARKDEFFXXX",
				Currency:            "EUR",
				OpeningBalanceMinor: 18_000_000_00,
				OpeningBalanceDate:  t0,
				ClosingBalanceMinor: 15_499_975_00, // 18,000,000.00 - 2,500,000.00 - 25.00
				ClosingBalanceDate:  t0.Add(4*time.Minute + 30*time.Second),
				Entries: []ledger.Camt053Entry{
					{
						EntryRef:         "T2-NTRY-0001",
						Currency:         "EUR",
						AmountMinor:      2_500_000_00,
						CreditDebitInd:   "DBIT",
						Status:           "BOOK",
						BookingDate:      t0.Add(1 * time.Minute),
						ValueDate:        t0.Add(1 * time.Minute),
						EndToEndID:       "E2E-SELL-FX-PVP-2026-0001",
						UETR:             eurusdRes.UETR,
						DebtorAgentBIC:   InstitutionBIC,
						CreditorAgentBIC: "DEUTDEFFXXX",
						UnstructuredInfo: "CLS EUR/USD PvP Pay-In FX-PVP-2026-0001",
					},
					{
						EntryRef:         "T2-NTRY-0002-FEE",
						Currency:         "EUR",
						AmountMinor:      2_500, // 25.00 EUR correspondent fee
						CreditDebitInd:   "DBIT",
						Status:           "BOOK",
						BookingDate:      t0.Add(4 * time.Minute),
						ValueDate:        t0.Add(4 * time.Minute),
						AcctSvcrRef:      "TARGET2-FEE-20261114-01",
						UnstructuredInfo: "TARGET2 CORRESPONDENT CLEARING FEE",
					},
				},
			},
		},
	}
	eurCamt053Bytes, err := ledger.EncodeISO20022Camt053(eurCamt053Msg)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Camt053: %w", err)
	}
	parsedCamt053, err := ledger.ParseISO20022Camt053Message(eurCamt053Bytes)
	if err != nil {
		return nil, fmt.Errorf("ParseISO20022Camt053Message: %w", err)
	}
	eurRecon, err := desk.ReconcileNostroStatement(&parsedCamt053.Statements[0], ledger.NostroReconcileOptions{
		PostSuspenseAdjustments: true,
		ReconciledAt:            t0.Add(4*time.Minute + 30*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("ReconcileNostroStatement(EUR): %w", err)
	}

	usdCamt054Ntf := &ledger.Camt054Notification{
		MessageID:        "MSG-CAMT054-FED-20261114-01",
		NotificationID:   "NTF-USD-FED-20261114-01",
		CreationDateTime: t0.Add(4*time.Minute + 45*time.Second),
		AccountOtherID:   "FEDNOW-NOSTRO-RAWGUS33-USD",
		ServicerBIC:      "FRNYUS33XXX",
		Currency:         "USD",
		Entries: []ledger.Camt054Entry{
			{
				EntryRef:         "FED-INTRADAY-PDNG-01",
				Currency:         "USD",
				AmountMinor:      1_250_000_00,
				CreditDebitInd:   "CRDT",
				Status:           "PDNG",
				BookingDate:      t0.Add(4*time.Minute + 45*time.Second),
				ValueDate:        t0.Add(45 * time.Minute),
				UETR:             "91a2b3c4-5d6e-4f7a-8b9c-0d1e2f3a4b5c",
				DebtorAgentBIC:   "CITIUS33XXX",
				CreditorAgentBIC: InstitutionBIC,
				RemittanceUstrd:  "Scheduled CLS USD Pay-Out Sweep Advice",
			},
		},
	}
	usdCamt054Bytes, err := ledger.EncodeISO20022Camt054(usdCamt054Ntf)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Camt054: %w", err)
	}
	parsedCamt054, err := ledger.ParseISO20022Camt054(usdCamt054Bytes)
	if err != nil {
		return nil, fmt.Errorf("ParseISO20022Camt054: %w", err)
	}
	usdCamt054Res, err := desk.IngestIntradayCamt054(parsedCamt054)
	if err != nil {
		return nil, fmt.Errorf("IngestIntradayCamt054(USD): %w", err)
	}

	// 5. Execute Basel III BCBS 248 Intraday Liquidity Stress Simulation on EUR Nostro.
	eurStress, err := desk.SimulateNostroIntradayStress(ledger.IntradayLiquidityRequest{
		Currency:                 "EUR",
		WindowStart:              t0,
		WindowEnd:                t0.Add(6 * time.Hour),
		BucketMinutes:            15,
		CommittedCreditLineMinor: 5_000_000_00,
		ReserveFloorMinor:        10_000_000_00,
		Scenario: ledger.IntradayStressScenario{
			ScenarioID:             "BCBS248-EUR-COMBINED-STRESS",
			CreditLineHaircutBps:   1500, // 15% committed line haircut
			InboundDelayMinutes:    30,   // +30m non-central-bank inflow delay
			CounterpartyDefaultIDs: []string{"BNPAFRPPXXX"},
			OutflowStressBps:       500, // +5% discretionary outflow stress
		},
		Events: []ledger.IntradayCashflowEvent{
			{
				EventID:                    "CLS-EUR-PAYIN-WINDOW-1",
				Timestamp:                  t0.Add(30 * time.Minute),
				Currency:                   "EUR",
				AmountMinor:                3_000_000_00,
				Direction:                  "DBIT",
				CounterpartyID:             "DEUTDEFFXXX",
				TimeSpecificObligationFlag: true,
				ExemptFromOutflowStress:    true,
				Description:                "CLS CET 14:00 Time-Specific EUR Pay-In Obligation",
			},
			{
				EventID:         "BNP-DEFAULTED-PVP-OUT",
				Timestamp:       t0.Add(45 * time.Minute),
				Currency:        "EUR",
				AmountMinor:     4_000_000_00,
				Direction:       "DBIT",
				CounterpartyID:  "BNPAFRPPXXX",
				PvPProtected:    true,
				ExemptFromOutflowStress: true,
				UETR:            abortRes.UETR,
				Description:     "CLS PvP-Protected Outbound Leg (Withheld on Counterparty Default)",
			},
			{
				EventID:        "BNP-DEFAULTED-CORR-IN",
				Timestamp:      t0.Add(45 * time.Minute),
				Currency:       "EUR",
				AmountMinor:    3_600_000_00,
				Direction:      "CRDT",
				CounterpartyID: "BNPAFRPPXXX",
				Description:    "Defaulted Counterparty Inbound Sweep",
			},
			{
				EventID:        "BARC-CORR-EUR-INFLOW",
				Timestamp:      t0.Add(60 * time.Minute),
				Currency:       "EUR",
				AmountMinor:    2_200_000_00,
				Direction:      "CRDT",
				CounterpartyID: "BARCGB22XXX",
				Description:    "Barclays Frankfurt Correspondent EUR Funding",
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("SimulateNostroIntradayStress(EUR): %w", err)
	}

	// 6. Mark-to-market revaluation in USD reporting currency.
	reval, err := desk.RevaluePositions(map[string]int64{
		"USD": ledger.FXRateScale,
		"EUR": 109_150_000, // 1.09150000 USD per EUR
		"GBP": 127_400_000, // 1.27400000 USD per GBP
		"JPY": 652_000,     // 0.00652000 USD per JPY
	}, t0.Add(5*time.Minute))
	if err != nil {
		return nil, fmt.Errorf("RevaluePositions: %w", err)
	}

	snap := desk.Snapshot()
	zeroHerstatt := snap.AllTrialBalancesOK &&
		eurRecon.ClosingReconciled &&
		eurRecon.TrialBalanceOK &&
		eurStress.HerstattExposureMinor == 0 &&
		eurStress.PvPProtectedOutflowsSavedMinor == 4_000_000_00 &&
		abortRes.Status == ledger.PvPStatusAborted &&
		abortRes.HerstattExposureMinor == 0 &&
		snap.Balances["EUR"].NostroPvPHoldMinor == 0

	tickets := []TicketView{
		{
			ID:              eurusdRes.SettlementID,
			UETR:            eurusdRes.UETR,
			Pair:            "EUR/USD",
			Rail:            "CLS_PVP_PACS009",
			Status:          eurusdRes.Status,
			SoldLabel:       "EUR 2,500,000.00",
			BoughtLabel:     fmt.Sprintf("USD %.2f", float64(eurusdRes.BuyAmountMinor)/100.0),
			RateLabel:       "1.08500000",
			CounterpartyBIC: "DEUTDEFFXXX",
		},
		{
			ID:              gbpusdRes.SettlementID,
			UETR:            gbpusdRes.UETR,
			Pair:            "GBP/USD",
			Rail:            "CLS_PVP_PACS009",
			Status:          gbpusdRes.Status,
			SoldLabel:       "GBP 1,500,000.00",
			BoughtLabel:     fmt.Sprintf("USD %.2f", float64(gbpusdRes.BuyAmountMinor)/100.0),
			RateLabel:       "1.26800000",
			CounterpartyBIC: "BARCGB22XXX",
		},
		{
			ID:              usdjpyRes.SettlementID,
			UETR:            usdjpyRes.UETR,
			Pair:            "USD/JPY",
			Rail:            "CLS_PVP_PACS009",
			Status:          usdjpyRes.Status,
			SoldLabel:       "USD 3,000,000.00",
			BoughtLabel:     fmt.Sprintf("JPY %d", usdjpyRes.BuyAmountMinor),
			RateLabel:       "154.20000000",
			CounterpartyBIC: "BOTKJPJTXXX",
		},
		{
			ID:              abortRes.SettlementID,
			UETR:            abortRes.UETR,
			Pair:            "EUR/USD",
			Rail:            "CLS_PVP_GUARD",
			Status:          abortRes.Status,
			SoldLabel:       "EUR 4,000,000.00 (Hold Released)",
			BoughtLabel:     "USD 0.00 (0 Herstatt Exposure)",
			RateLabel:       "1.08550000",
			CounterpartyBIC: "BNPAFRPPXXX",
		},
	}

	// 7. Persist & analyze FX blotter in pure-Go SQLite v0.8.0 (WAL + sqlite_stat4 + AUTOMATIC COVERING INDEX + GROUPS window + FTS5 NEAR/UNINDEXED).
	analyticsRows, firstEQP, autoEQP, stat4Count, err := populateAndQuerySQLiteAnalytics(ctx, sqlitePath)
	if err != nil {
		return nil, err
	}

	return &TreasuryBook{
		Desk:                  desk,
		SQLitePath:            sqlitePath,
		Snapshot:              snap,
		Revaluation:           reval,
		EURUSDPvP:             eurusdRes,
		GBPUSDPvP:             gbpusdRes,
		USDJPYPvP:             usdjpyRes,
		AbortedHerstattCheck:  abortRes,
		SampleOutboundPacs009: string(eurusdRes.OutboundPacs009XML),
		EURCamt053XML:         string(eurCamt053Bytes),
		EURNostroReconcile:    eurRecon,
		USDCamt054XML:         string(usdCamt054Bytes),
		USDCamt054Ingest:      usdCamt054Res,
		EURIntradayStress:     eurStress,
		ZeroHerstattVerified:  zeroHerstatt,
		LedgerSequence:        int64(snap.SettledPvPCount + snap.AbortedPvPCount + 5),
		Tickets:               tickets,
		AnalyticsRows:         analyticsRows,
		JoinExplainFirstStep:  firstEQP,
		AutoIndexExplainStep:  autoEQP,
		Stat4SampleCount:      stat4Count,
	}, nil
}

func populateAndQuerySQLiteAnalytics(ctx context.Context, sqlitePath string) ([]CorridorAnalyticsRow, string, string, int, error) {
	if sqlitePath != "" && sqlitePath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); err != nil {
			return nil, "", "", 0, fmt.Errorf("mkdir sqlite dir: %w", err)
		}
	}
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return nil, "", "", 0, fmt.Errorf("sqlite.OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		DROP TABLE IF EXISTS deal_commentary_fts;
		DROP TABLE IF EXISTS correspondent_directory;
		DROP TABLE IF EXISTS deal_audit_log;
		DROP TABLE IF EXISTS fx_deals;
		DROP TABLE IF EXISTS nostro_corridors;
		DROP TABLE IF EXISTS counterparties;

		CREATE TABLE counterparties (
			bic TEXT PRIMARY KEY,
			legal_name TEXT NOT NULL,
			tier_band INTEGER NOT NULL
		) WITHOUT ROWID;

		CREATE TABLE nostro_corridors (
			corridor TEXT PRIMARY KEY,
			clearing_rail TEXT NOT NULL
		);

		CREATE TABLE fx_deals (
			id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			counterparty_bic TEXT NOT NULL,
			status TEXT NOT NULL,
			spread_pnl_bps INTEGER NOT NULL
		);
		CREATE INDEX idx_fx_deals_status ON fx_deals(status);
		CREATE INDEX idx_fx_deals_corridor ON fx_deals(corridor);
		CREATE INDEX idx_fx_deals_status_corridor ON fx_deals(status, corridor);

		CREATE TABLE deal_audit_log (
			id INTEGER PRIMARY KEY,
			deal_id INTEGER NOT NULL,
			uetr TEXT NOT NULL
		);
		CREATE INDEX idx_deal_audit_deal_id ON deal_audit_log(deal_id);

		-- Unindexed >= 64-row reference table exercised by SQLite v0.8.0 AUTOMATIC COVERING INDEX joins.
		CREATE TABLE correspondent_directory (
			bic TEXT NOT NULL,
			nostro_agent TEXT NOT NULL,
			settlement_cutoff_utc TEXT NOT NULL
		);

		-- FTS5 virtual table with UNINDEXED internal_audit_tag for NEAR(...) and ^ initial-token queries.
		CREATE VIRTUAL TABLE deal_commentary_fts USING fts5(
			corridor,
			bic,
			commentary,
			internal_audit_tag UNINDEXED
		);
	`); err != nil {
		return nil, "", "", 0, fmt.Errorf("sqlite schema setup: %w", err)
	}

	if _, err := eng.Exec(ctx, `
		INSERT INTO counterparties (bic, legal_name, tier_band) VALUES
			('DEUTDEFFXXX', 'Deutsche Bank AG Frankfurt', 10),
			('BARCGB22XXX', 'Barclays Bank PLC London', 10),
			('BOTKJPJTXXX', 'MUFG Bank Ltd Tokyo', 20),
			('BNPAFRPPXXX', 'BNP Paribas SA Paris', 30);

		INSERT INTO nostro_corridors (corridor, clearing_rail) VALUES
			('EUR/USD', 'CLS_PVP_PACS009'),
			('GBP/USD', 'CLS_PVP_PACS009'),
			('USD/JPY', 'CLS_PVP_PACS009');

		INSERT INTO correspondent_directory (bic, nostro_agent, settlement_cutoff_utc) VALUES
			('DEUTDEFFXXX', 'TARGET2-FRANKFURT-CLM', '16:00Z'),
			('BARCGB22XXX', 'BOE-CHAPS-LONDON-RTGS', '15:30Z'),
			('BOTKJPJTXXX', 'BOJ-NET-TOKYO-PVP', '06:00Z'),
			('BNPAFRPPXXX', 'TARGET2-PARIS-CLM', '16:00Z');
	`); err != nil {
		return nil, "", "", 0, fmt.Errorf("seed counterparties/corridors: %w", err)
	}

	for i := 1; i <= 68; i++ {
		if i <= 20 {
			if _, err := eng.Exec(ctx,
				`INSERT INTO counterparties (bic, legal_name, tier_band) VALUES (?, ?, 40)`,
				fmt.Sprintf("REGIONAL%02dXX", i), fmt.Sprintf("Regional Correspondent Bank %02d", i),
			); err != nil {
				return nil, "", "", 0, err
			}
			if _, err := eng.Exec(ctx,
				`INSERT INTO nostro_corridors (corridor, clearing_rail) VALUES (?, 'SWIFT_PACS009')`,
				fmt.Sprintf("CCY%02d/USD", i),
			); err != nil {
				return nil, "", "", 0, err
			}
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO correspondent_directory (bic, nostro_agent, settlement_cutoff_utc) VALUES (?, ?, '17:00Z')`,
			fmt.Sprintf("REGIONAL%02dXX", i), fmt.Sprintf("REGIONAL-RTGS-%02d", i),
		); err != nil {
			return nil, "", "", 0, err
		}
	}

	// Insert 60 historical deal batches (distinct status tags so sqlite_stat1 avgEq == 2)
	// while deal_audit_log is listed FIRST in FROM with 63 rows.
	for i := 100; i < 160; i++ {
		if _, err := eng.Exec(ctx,
			`INSERT INTO fx_deals (id, corridor, counterparty_bic, status, spread_pnl_bps) VALUES (?, 'EUR/USD', 'DEUTDEFFXXX', ?, 4)`,
			i, fmt.Sprintf("ARCHIVED_BATCH_%03d", i),
		); err != nil {
			return nil, "", "", 0, err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_audit_log (id, deal_id, uetr) VALUES (?, ?, ?)`,
			i, i, fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
		); err != nil {
			return nil, "", "", 0, err
		}
	}

	settledDeals := []struct {
		id      int64
		corr    string
		bic     string
		bps     int64
		uetr    string
		comment string
		audit   string
	}{
		{1, "EUR/USD", "DEUTDEFFXXX", 14, "a18f4b62-3d19-4c9a-9f11-7102c81a4001", "CLS atomic PvP settlement confirmed against TARGET2 Frankfurt Nostro", "INTERNAL_AUDIT_ONLY_DEUT_01"},
		{2, "GBP/USD", "BARCGB22XXX", 18, "b29e5c73-4e20-4d8b-8a22-8213d92b5002", "CLS atomic PvP liquidity window cleared via CHAPS London", "INTERNAL_AUDIT_ONLY_BARC_02"},
		{3, "USD/JPY", "BOTKJPJTXXX", 11, "c30f6d84-5f31-4e7c-9b33-9324ea3c6003", "CLS atomic PvP BOJ-NET Tokyo zero-decimal JPY finality verified", "INTERNAL_AUDIT_ONLY_BOTK_03"},
	}
	for _, d := range settledDeals {
		if _, err := eng.Exec(ctx,
			`INSERT INTO fx_deals (id, corridor, counterparty_bic, status, spread_pnl_bps) VALUES (?, ?, ?, 'SETTLED', ?)`,
			d.id, d.corr, d.bic, d.bps,
		); err != nil {
			return nil, "", "", 0, err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_audit_log (id, deal_id, uetr) VALUES (?, ?, ?)`,
			d.id, d.id, d.uetr,
		); err != nil {
			return nil, "", "", 0, err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_commentary_fts (rowid, corridor, bic, commentary, internal_audit_tag) VALUES (?, ?, ?, ?, ?)`,
			d.id, d.corr, d.bic, d.comment, d.audit,
		); err != nil {
			return nil, "", "", 0, err
		}
	}
	if _, err := eng.Exec(ctx, `
		INSERT INTO deal_commentary_fts (rowid, corridor, bic, commentary, internal_audit_tag) VALUES
			(4, 'EUR/USD', 'BNPAFRPPXXX', 'Guardrailed Herstatt pay-in timeout aborted with zero principal exposure', 'INTERNAL_AUDIT_ONLY_BNPA_04');
		INSERT INTO deal_commentary_fts(deal_commentary_fts) VALUES ('integrity-check');
		INSERT INTO deal_commentary_fts(deal_commentary_fts) VALUES ('optimize');
		ANALYZE;
	`); err != nil {
		return nil, "", "", 0, fmt.Errorf("FTS5 control + ANALYZE: %w", err)
	}

	stat4QR, err := eng.Query(ctx, `SELECT COUNT(*) FROM sqlite_stat4`)
	if err != nil || len(stat4QR.Rows) == 0 {
		return nil, "", "", 0, fmt.Errorf("query sqlite_stat4 count: %w", err)
	}
	stat4Count := int(stat4QR.Rows[0][0].Int64())

	// Verify cost-based join reordering + AUTOMATIC COVERING INDEX on unindexed correspondent_directory!
	eqp, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT d.id, d.corridor, d.counterparty_bic, c.clearing_rail, cp.tier_band, d.spread_pnl_bps, cd.settlement_cutoff_utc
		FROM deal_audit_log a
		INNER JOIN fx_deals d ON d.id = a.deal_id
		INNER JOIN nostro_corridors c ON c.corridor = d.corridor
		INNER JOIN counterparties cp ON cp.bic = d.counterparty_bic
		INNER JOIN correspondent_directory cd ON cd.bic = d.counterparty_bic
		WHERE d.status = 'SETTLED'
	`)
	if err != nil || len(eqp.Rows) == 0 {
		return nil, "", "", 0, fmt.Errorf("EXPLAIN QUERY PLAN join failed: %w", err)
	}
	firstStep := eqp.Rows[0][3].AsString()
	var autoStep string
	for _, r := range eqp.Rows {
		stepText := r[3].AsString()
		if strings.Contains(stepText, "AUTOMATIC COVERING INDEX") {
			autoStep = stepText
			break
		}
	}

	// Execute multi-table join + explicit INDEXED BY + AUTOMATIC COVERING INDEX + SQL:2011 GROUPS window peer-band analytics.
	qr, err := eng.Query(ctx, `
		WITH joined AS (
			SELECT
				d.id AS deal_id,
				d.corridor AS corridor,
				d.counterparty_bic AS counterparty_bic,
				c.clearing_rail AS rail,
				cp.tier_band AS tier_band,
				d.spread_pnl_bps AS spread_pnl_bps,
				cd.settlement_cutoff_utc AS settlement_cutoff
			FROM deal_audit_log a
			INNER JOIN fx_deals d INDEXED BY idx_fx_deals_status ON d.id = a.deal_id
			INNER JOIN nostro_corridors c ON c.corridor = d.corridor
			INNER JOIN counterparties cp ON cp.bic = d.counterparty_bic
			INNER JOIN correspondent_directory cd ON cd.bic = d.counterparty_bic
			WHERE d.status = 'SETTLED'
		)
		SELECT
			deal_id,
			corridor,
			counterparty_bic,
			rail,
			tier_band,
			spread_pnl_bps,
			SUM(spread_pnl_bps) OVER (
				ORDER BY tier_band
				GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING
				EXCLUDE TIES
			) AS peer_band_pnl_sum,
			settlement_cutoff
		FROM joined
		ORDER BY deal_id
	`)
	if err != nil {
		return nil, "", "", 0, fmt.Errorf("SQLite v0.8.0 join + GROUPS window query: %w", err)
	}

	rows := make([]CorridorAnalyticsRow, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		rows = append(rows, CorridorAnalyticsRow{
			DealID:            r[0].Int64(),
			Corridor:          r[1].AsString(),
			CounterpartyBIC:   r[2].AsString(),
			Rail:              r[3].AsString(),
			TierBand:          r[4].Int64(),
			SpreadPnLBps:      r[5].Int64(),
			PeerBandPnLBpsSum: r[6].Int64(),
			SettlementCutoff:  r[7].AsString(),
		})
	}

	if _, err := eng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return nil, "", "", 0, fmt.Errorf("wal_checkpoint: %w", err)
	}
	return rows, firstStep, autoStep, stat4Count, nil
}

// SearchDealCommentary executes a SQLite v0.8.0 FTS5 MATCH query (supporting NEAR(...) proximity
// and '^' initial-token anchors while keeping UNINDEXED audit tags non-searchable) joined against
// correspondent_directory via an AUTOMATIC COVERING INDEX.
func SearchDealCommentary(ctx context.Context, sqlitePath, rawQuery string) ([]CommentarySearchHit, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		q = "NEAR(atomic settlement, 3)"
	}
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = eng.Close() }()

	sqlText := `
		SELECT
			deal_commentary_fts.rowid,
			deal_commentary_fts.corridor,
			deal_commentary_fts.bic,
			deal_commentary_fts.commentary,
			cd.nostro_agent,
			cd.settlement_cutoff_utc,
			bm25(deal_commentary_fts) AS score
		FROM deal_commentary_fts
		CROSS JOIN correspondent_directory cd
		WHERE deal_commentary_fts MATCH ? AND cd.bic = deal_commentary_fts.bic
		ORDER BY deal_commentary_fts.rowid
	`
	eqp, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+sqlText, q)
	if err != nil {
		return nil, "", err
	}
	var autoPlan string
	for _, r := range eqp.Rows {
		if strings.Contains(r[3].AsString(), "AUTOMATIC COVERING INDEX") {
			autoPlan = r[3].AsString()
			break
		}
	}

	qr, err := eng.Query(ctx, sqlText, q)
	if err != nil {
		return nil, "", err
	}
	hits := make([]CommentarySearchHit, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		hits = append(hits, CommentarySearchHit{
			RowID:            r[0].Int64(),
			Corridor:         r[1].AsString(),
			CounterpartyBIC:  r[2].AsString(),
			Commentary:       r[3].AsString(),
			NostroAgent:      r[4].AsString(),
			SettlementCutoff: r[5].AsString(),
			BM25Score:        r[6].Float64(),
		})
	}
	return hits, autoPlan, nil
}

// BuildBlotterTemplateData constructs the deterministic Blade template context and lossless
// PortableMoney + int64 JSON hydration state shared identically by Go view.Engine and JS IsomorphicBladeEngine.
func BuildBlotterTemplateData(book *TreasuryBook, chiefDealerName string) (map[string]any, []byte, error) {
	if book == nil {
		return nil, nil, errors.New("standalone: nil TreasuryBook")
	}

	var chiefDealer any
	if strings.TrimSpace(chiefDealerName) != "" {
		chiefDealer = map[string]any{
			"name":     strings.TrimSpace(chiefDealerName),
			"deskCode": DeskID,
		}
	}

	usdNostro := view.NewPortableMoney(book.Snapshot.Balances["USD"].NostroReserveMinor, "USD", 2)
	eurNostro := view.NewPortableMoney(book.Snapshot.Balances["EUR"].NostroReserveMinor, "EUR", 2)
	gbpNostro := view.NewPortableMoney(book.Snapshot.Balances["GBP"].NostroReserveMinor, "GBP", 2)
	jpyNostro := view.NewPortableMoney(book.Snapshot.Balances["JPY"].NostroReserveMinor, "JPY", 0)
	unrealizedPnL := view.NewPortableMoney(book.Revaluation.TotalUnrealizedPnLReportingMinor, "USD", 2)

	portableRaw, err := view.EncodePortableState(map[string]any{
		"usd_nostro":           usdNostro,
		"eur_nostro":           eurNostro,
		"gbp_nostro":           gbpNostro,
		"jpy_nostro":           jpyNostro,
		"unrealized_pnl_usd":   unrealizedPnL,
		"treasury_epoch_i64":   int64(9_007_199_254_742_999),
		"herstatt_exposure":    book.AbortedHerstattCheck.HerstattExposureMinor,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("EncodePortableState: %w", err)
	}

	ticketMaps := make([]map[string]any, len(book.Tickets))
	for i, t := range book.Tickets {
		ticketMaps[i] = map[string]any{
			"id":              t.ID,
			"pair":            t.Pair,
			"rail":            t.Rail,
			"status":          t.Status,
			"soldLabel":       t.SoldLabel,
			"boughtLabel":     t.BoughtLabel,
			"rateLabel":       t.RateLabel,
			"counterpartyBIC": t.CounterpartyBIC,
		}
	}

	data := map[string]any{
		"desk": map[string]any{
			"chiefDealer": chiefDealer,
		},
		"institutionBIC":       InstitutionBIC,
		"ledgerSequence":       book.LedgerSequence,
		"usdNostro":            usdNostro,
		"eurNostro":            eurNostro,
		"gbpNostro":            gbpNostro,
		"jpyNostro":            jpyNostro,
		"unrealizedPnLUSD":     unrealizedPnL,
		"zeroHerstattVerified": book.ZeroHerstattVerified,
		"dealerCommentary":     "**G10 Liquidity Normal** — Review [CLS Settlement Schedule](https://cls.treasury.rawgo.example/windows) and block [Untrusted Script](javascript:alert(1)).",
		"tickets":              ticketMaps,
		"portableStateJSON":    string(portableRaw),
	}
	return data, portableRaw, nil
}

// RenderBlotter renders resources/views/treasury/blotter.blade.html through viewEng.
func RenderBlotter(viewEng *view.Engine, templateName string, book *TreasuryBook, chiefDealerName string) (string, []byte, error) {
	if viewEng == nil {
		return "", nil, errors.New("standalone: nil view.Engine")
	}
	data, portableRaw, err := BuildBlotterTemplateData(book, chiefDealerName)
	if err != nil {
		return "", nil, err
	}
	rendered, err := viewEng.RenderBladeFragment(templateName, data)
	if err != nil {
		return "", nil, err
	}
	return rendered, portableRaw, nil
}

// SummaryPayload returns the canonical JSON summary exposed identically over HTTP, WS, TCP ("FXTK"), and UDP.
func SummaryPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":                  DeskID,
		"institution_bic":          InstitutionBIC,
		"zero_herstatt_verified":   book.ZeroHerstattVerified,
		"all_trial_balances_ok":    book.Snapshot.AllTrialBalancesOK,
		"settled_pvp_count":        book.Snapshot.SettledPvPCount,
		"aborted_pvp_count":        book.Snapshot.AbortedPvPCount,
		"balances":                 book.Snapshot.Balances,
		"revaluation":              book.Revaluation,
		"eur_nostro_reconciled":    book.EURNostroReconcile.ClosingReconciled,
		"usd_intraday_pending":     book.USDCamt054Ingest.IntradayPendingNetMinor,
		"bcbs248_pvp_saved_minor":  book.EURIntradayStress.PvPProtectedOutflowsSavedMinor,
		"analytics_rows":           book.AnalyticsRows,
		"join_explain_first_step":  book.JoinExplainFirstStep,
		"auto_index_explain_step":  book.AutoIndexExplainStep,
		"stat4_sample_count":       book.Stat4SampleCount,
	}
}

// ReconcilePayload returns the canonical ISO 20022 camt.053 Nostro reconciliation + camt.054 intraday advice payload.
func ReconcilePayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":             DeskID,
		"eur_nostro_reconcile": book.EURNostroReconcile,
		"eur_camt053_xml":     book.EURCamt053XML,
		"usd_camt054_ingest":  book.USDCamt054Ingest,
		"usd_camt054_xml":     book.USDCamt054XML,
	}
}

// LiquidityStressPayload returns the canonical Basel III BCBS 248 intraday liquidity stress report.
func LiquidityStressPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":        DeskID,
		"eur_stress":     book.EURIntradayStress,
		"zero_herstatt":  book.EURIntradayStress.HerstattExposureMinor == 0,
		"pvp_saved_eur":  book.EURIntradayStress.PvPProtectedOutflowsSavedMinor,
	}
}

// TreasuryServer runs a standalone single-port unified server (HTTP + WS + "FXTK" TCP + UDP)
// protected by unified.AdaptiveConcurrencyLimiter (AlgorithmVegas) with zero mvc import.
type TreasuryServer struct {
	Book    *TreasuryBook
	Views   *view.Engine
	Limiter *unified.AdaptiveConcurrencyLimiter
	Server  *unified.Server
}

// NewTreasuryServer constructs an unstarted standalone TreasuryServer bound to listenAddr.
func NewTreasuryServer(ctx context.Context, listenAddr, dataDir, viewsDir string) (*TreasuryServer, error) {
	if strings.TrimSpace(listenAddr) == "" {
		listenAddr = "127.0.0.1:0"
	}
	book, err := BuildDeterministicTreasuryBook(ctx, filepath.Join(dataDir, "standalone_fx_blotter.sqlite"))
	if err != nil {
		return nil, err
	}

	viewEng := view.NewEngine(view.NewAssetManager("/assets"), nil)
	if strings.TrimSpace(viewsDir) != "" {
		if absDir, absErr := filepath.Abs(viewsDir); absErr == nil {
			if st, stErr := os.Stat(absDir); stErr == nil && st.IsDir() {
				viewEng.SetRoot(absDir)
			}
		}
	}
	limiter := unified.NewAdaptiveConcurrencyLimiter(unified.AdaptiveConcurrencyConfig{
		Algorithm:    unified.AlgorithmVegas,
		InitialLimit: 16,
		MinLimit:     4,
		MaxLimit:     128,
		Smoothing:    0.25,
	})

	srvCfg := unified.DefaultServerConfig()
	srvCfg.Addr = listenAddr
	srvCfg.ShutdownTimeout = 5 * time.Second
	srv, err := unified.NewServer(srvCfg)
	if err != nil {
		return nil, fmt.Errorf("unified.NewServer: %w", err)
	}

	rt := router.New()
	rt.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":             true,
			"mode":           "standalone",
			"desk_id":        DeskID,
			"port":           srv.Port(),
			"adaptive_limit": limiter.Snapshot().CurrentLimit,
		})
	})
	rt.Get("/treasury/summary", func(w http.ResponseWriter, r *http.Request) {
		limiter.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(SummaryPayload(book))
		})).ServeHTTP(w, r)
	})
	rt.Get("/treasury/reconcile", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ReconcilePayload(book))
	})
	rt.Get("/treasury/liquidity-stress", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(LiquidityStressPayload(book))
	})
	rt.Get("/treasury/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		hits, autoPlan, sErr := SearchDealCommentary(r.Context(), book.SQLitePath, q)
		if sErr != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": sErr.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"query":                   q,
			"hits":                    hits,
			"auto_index_explain_step": autoPlan,
		})
	})
	rt.Get("/treasury/blotter", func(w http.ResponseWriter, r *http.Request) {
		dealer := "Elena Vance"
		if r.URL.Query().Get("anonymous") == "1" {
			dealer = ""
		}
		htmlOut, _, rErr := RenderBlotter(viewEng, "treasury.blotter", book, dealer)
		if rErr != nil {
			http.Error(w, rErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, htmlOut)
	})

	if err := srv.SetHTTPHandler(rt); err != nil {
		return nil, fmt.Errorf("SetHTTPHandler: %w", err)
	}

	srv.WS().On("treasury.summary", func(c *unified.WSContext) error {
		return c.Reply(200, SummaryPayload(book))
	})

	if err := srv.RegisterTCPService(unified.TCPService{
		Name:        "fxtk-wire",
		Prefix:      []byte("FXTK "),
		IdleTimeout: 5 * time.Second,
		ConnHandler: func(connCtx context.Context, conn net.Conn) error {
			defer conn.Close()
			scanner := bufio.NewScanner(conn)
			for scanner.Scan() {
				if err := connCtx.Err(); err != nil {
					return err
				}
				line := strings.TrimSpace(scanner.Text())
				var resp map[string]any
				switch line {
				case "FXTK QUOTES":
					resp = map[string]any{
						"desk_id":           DeskID,
						"wire_magic":        CustomTCPMagic4,
						"settled_pvp_count": book.Snapshot.SettledPvPCount,
						"eurusd_rate":       book.EURUSDPvP.RateScaled,
						"usdjpy_rate":       book.USDJPYPvP.RateScaled,
						"zero_herstatt":     book.ZeroHerstattVerified,
					}
				default:
					resp = map[string]any{"error": "unknown_command", "line": line}
				}
				raw, _ := json.Marshal(resp)
				raw = append(raw, '\n')
				if _, wErr := conn.Write(raw); wErr != nil {
					return wErr
				}
			}
			return scanner.Err()
		},
	}); err != nil {
		return nil, fmt.Errorf("RegisterTCPService: %w", err)
	}

	if err := srv.RegisterUDPService(unified.UDPService{
		Name:                   "fxudp-wire",
		Prefix:                 []byte("FXUDP:"),
		MaxAmplificationFactor: 16,
		Handler: func(_ context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
			cmd := strings.TrimSpace(string(packet[len("FXUDP:"):]))
			reply := fmt.Sprintf("FXUDP:OK cmd=%s port=%d balanced=%t herstatt=0", cmd, srv.Port(), book.Snapshot.AllTrialBalancesOK)
			_, wErr := pc.WriteTo([]byte(reply), remoteAddr)
			return wErr
		},
	}); err != nil {
		return nil, fmt.Errorf("RegisterUDPService: %w", err)
	}

	return &TreasuryServer{
		Book:    book,
		Views:   viewEng,
		Limiter: limiter,
		Server:  srv,
	}, nil
}

// Start binds and starts the single-port HTTP + WS + "FXTK " TCP + "FXUDP:" UDP server.
func (s *TreasuryServer) Start(ctx context.Context) error {
	return s.Server.Start(ctx)
}

// Addr returns the bound host:port address shared by TCP and UDP.
func (s *TreasuryServer) Addr() string {
	return s.Server.Addr()
}

// Port returns the bound numeric port shared by TCP and UDP.
func (s *TreasuryServer) Port() int {
	return s.Server.Port()
}

// Shutdown cleanly drains and stops all listeners.
func (s *TreasuryServer) Shutdown(ctx context.Context) error {
	return s.Server.Shutdown(ctx)
}
