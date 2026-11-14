// Package standalone implements the Global FX Treasury & Atomic CLS-Style PvP Clearing Desk
// using ONLY RawGo's self-contained primitives (auth, deploy, ledger, router, security, sqlite,
// unified, view) and the Go standard library — with ZERO import of github.com/ericsonweah/rawgo/mvc.
//
// Both standalone.TreasuryServer and the mvc.App showcase in examples/global-fx-treasury/main.go
// execute the exact same deterministic Nostro funding, multi-currency FX quotes, CLS-style atomic
// Payment-versus-Payment (PvP) settlements, ISO 20022 pacs.009.001.08 XML generation, Herstatt
// failure guardrails, mark-to-market revaluation, pure-Go SQLite v0.7.0 ANALYZE cost-based join
// reordering + GROUPS window analytics, and Blade SSR/hydration templates so standalone↔MVC parity
// is verified bit-for-bit.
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

// CorridorAnalyticsRow captures a SQLite v0.7.0 multi-table join + GROUPS window analytics row.
type CorridorAnalyticsRow struct {
	DealID            int64  `json:"deal_id"`
	Corridor          string `json:"corridor"`
	CounterpartyBIC   string `json:"counterparty_bic"`
	Rail              string `json:"rail"`
	TierBand          int64  `json:"tier_band"`
	SpreadPnLBps      int64  `json:"spread_pnl_bps"`
	PeerBandPnLBpsSum int64  `json:"peer_band_pnl_bps_sum"`
}

// TreasuryBook holds the deterministic multi-currency FX Treasury state, ISO 20022 pacs.009 payloads,
// zero-Herstatt-risk proof, revaluation report, and SQLite v0.7.0 analytics snapshot.
type TreasuryBook struct {
	Desk                  *ledger.FXTreasuryDesk       `json:"-"`
	Snapshot              ledger.FXTreasurySnapshot    `json:"snapshot"`
	Revaluation           *ledger.FXRevaluationReport  `json:"revaluation"`
	EURUSDPvP             *ledger.PvPSettlementResult  `json:"eurusd_pvp"`
	GBPUSDPvP             *ledger.PvPSettlementResult  `json:"gbpusd_pvp"`
	USDJPYPvP             *ledger.PvPSettlementResult  `json:"usdjpy_pvp"`
	AbortedHerstattCheck  *ledger.PvPSettlementResult  `json:"aborted_herstatt_check"`
	SampleOutboundPacs009 string                       `json:"sample_outbound_pacs009"`
	ZeroHerstattVerified  bool                         `json:"zero_herstatt_verified"`
	LedgerSequence        int64                        `json:"ledger_sequence"`
	Tickets               []TicketView                 `json:"tickets"`
	AnalyticsRows         []CorridorAnalyticsRow       `json:"analytics_rows"`
	JoinExplainFirstStep  string                       `json:"join_explain_first_step"`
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

	// 4. Mark-to-market revaluation in USD reporting currency.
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

	// 5. Persist & analyze FX blotter in pure-Go SQLite v0.7.0 (WAL + ANALYZE join reordering + GROUPS window).
	analyticsRows, firstEQP, err := populateAndQuerySQLiteAnalytics(ctx, sqlitePath)
	if err != nil {
		return nil, err
	}

	return &TreasuryBook{
		Desk:                  desk,
		Snapshot:              snap,
		Revaluation:           reval,
		EURUSDPvP:             eurusdRes,
		GBPUSDPvP:             gbpusdRes,
		USDJPYPvP:             usdjpyRes,
		AbortedHerstattCheck:  abortRes,
		SampleOutboundPacs009: string(eurusdRes.OutboundPacs009XML),
		ZeroHerstattVerified:  zeroHerstatt,
		LedgerSequence:        int64(snap.SettledPvPCount + snap.AbortedPvPCount + 4),
		Tickets:               tickets,
		AnalyticsRows:         analyticsRows,
		JoinExplainFirstStep:  firstEQP,
	}, nil
}

func populateAndQuerySQLiteAnalytics(ctx context.Context, sqlitePath string) ([]CorridorAnalyticsRow, string, error) {
	if sqlitePath != "" && sqlitePath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); err != nil {
			return nil, "", fmt.Errorf("mkdir sqlite dir: %w", err)
		}
	}
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return nil, "", fmt.Errorf("sqlite.OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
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

		CREATE TABLE deal_audit_log (
			id INTEGER PRIMARY KEY,
			deal_id INTEGER NOT NULL,
			uetr TEXT NOT NULL
		);
		CREATE INDEX idx_deal_audit_deal_id ON deal_audit_log(deal_id);
	`); err != nil {
		return nil, "", fmt.Errorf("sqlite schema setup: %w", err)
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
	`); err != nil {
		return nil, "", fmt.Errorf("seed counterparties/corridors: %w", err)
	}

	for i := 1; i <= 20; i++ {
		if _, err := eng.Exec(ctx,
			`INSERT INTO counterparties (bic, legal_name, tier_band) VALUES (?, ?, 40)`,
			fmt.Sprintf("REGIONAL%02dXX", i), fmt.Sprintf("Regional Correspondent Bank %02d", i),
		); err != nil {
			return nil, "", err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO nostro_corridors (corridor, clearing_rail) VALUES (?, 'SWIFT_PACS009')`,
			fmt.Sprintf("CCY%02d/USD", i),
		); err != nil {
			return nil, "", err
		}
	}

	// Insert 60 historical deal batches (distinct status tags so sqlite_stat1 avgEq == 2)
	// while deal_audit_log is listed FIRST in FROM with 63 rows.
	for i := 100; i < 160; i++ {
		if _, err := eng.Exec(ctx,
			`INSERT INTO fx_deals (id, corridor, counterparty_bic, status, spread_pnl_bps) VALUES (?, 'EUR/USD', 'DEUTDEFFXXX', ?, 4)`,
			i, fmt.Sprintf("ARCHIVED_BATCH_%03d", i),
		); err != nil {
			return nil, "", err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_audit_log (id, deal_id, uetr) VALUES (?, ?, ?)`,
			i, i, fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
		); err != nil {
			return nil, "", err
		}
	}

	settledDeals := []struct {
		id   int64
		corr string
		bic  string
		bps  int64
		uetr string
	}{
		{1, "EUR/USD", "DEUTDEFFXXX", 14, "a18f4b62-3d19-4c9a-9f11-7102c81a4001"},
		{2, "GBP/USD", "BARCGB22XXX", 18, "b29e5c73-4e20-4d8b-8a22-8213d92b5002"},
		{3, "USD/JPY", "BOTKJPJTXXX", 11, "c30f6d84-5f31-4e7c-9b33-9324ea3c6003"},
	}
	for _, d := range settledDeals {
		if _, err := eng.Exec(ctx,
			`INSERT INTO fx_deals (id, corridor, counterparty_bic, status, spread_pnl_bps) VALUES (?, ?, ?, 'SETTLED', ?)`,
			d.id, d.corr, d.bic, d.bps,
		); err != nil {
			return nil, "", err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_audit_log (id, deal_id, uetr) VALUES (?, ?, ?)`,
			d.id, d.id, d.uetr,
		); err != nil {
			return nil, "", err
		}
	}

	if _, err := eng.Exec(ctx, `ANALYZE`); err != nil {
		return nil, "", fmt.Errorf("ANALYZE: %w", err)
	}

	// Verify cost-based join reordering: even though unselective deal_audit_log is listed FIRST in FROM,
	// sqlite_stat1 drives from selective fx_deals (status = 'SETTLED') first!
	eqp, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT d.id, d.corridor, d.counterparty_bic, c.clearing_rail, cp.tier_band, d.spread_pnl_bps
		FROM deal_audit_log a
		INNER JOIN fx_deals d ON d.id = a.deal_id
		INNER JOIN nostro_corridors c ON c.corridor = d.corridor
		INNER JOIN counterparties cp ON cp.bic = d.counterparty_bic
		WHERE d.status = 'SETTLED'
	`)
	if err != nil || len(eqp.Rows) == 0 {
		return nil, "", fmt.Errorf("EXPLAIN QUERY PLAN join failed: %w", err)
	}
	firstStep := eqp.Rows[0][3].AsString()

	// Execute multi-table join + explicit INDEXED BY + SQL:2011 GROUPS window peer-band analytics.
	qr, err := eng.Query(ctx, `
		WITH joined AS (
			SELECT
				d.id AS deal_id,
				d.corridor AS corridor,
				d.counterparty_bic AS counterparty_bic,
				c.clearing_rail AS rail,
				cp.tier_band AS tier_band,
				d.spread_pnl_bps AS spread_pnl_bps
			FROM deal_audit_log a
			INNER JOIN fx_deals d INDEXED BY idx_fx_deals_status ON d.id = a.deal_id
			INNER JOIN nostro_corridors c ON c.corridor = d.corridor
			INNER JOIN counterparties cp ON cp.bic = d.counterparty_bic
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
			) AS peer_band_pnl_sum
		FROM joined
		ORDER BY deal_id
	`)
	if err != nil {
		return nil, "", fmt.Errorf("SQLite v0.7.0 join + GROUPS window query: %w", err)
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
		})
	}

	if _, err := eng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return nil, "", fmt.Errorf("wal_checkpoint: %w", err)
	}
	return rows, firstStep, nil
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
		"analytics_rows":           book.AnalyticsRows,
		"join_explain_first_step":  book.JoinExplainFirstStep,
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
