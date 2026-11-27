package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/disruptor"
	"github.com/ericsonweah/rawgo/primitives/geodb"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestMVCTier2DisruptorOrderBookLedgerSettlementSchemaRegCDCStreamAndGeoDBSovereignRouterEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Tier2-Data-FinTech-Suite")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.Disruptor == nil || app.SchemaReg == nil || app.GeoDB == nil {
		t.Fatalf("expected app.Disruptor, app.SchemaReg, and app.GeoDB to be initialized")
	}

	ctx := context.Background()

	// =========================================================================
	// 1. Track 4: LMAX Disruptor LOB Matching + Instant Double-Entry Ledger Settlement
	// =========================================================================
	// Fund maker ("mm-citadel") and taker ("inst-blackrock") in app.Ledger.Engine
	if _, err := app.Ledger.Engine.Mint("mint-mm", "mm-citadel", 10_000_000); err != nil {
		t.Fatalf("Mint mm-citadel: %v", err)
	}
	if _, err := app.Ledger.Engine.Mint("mint-inst", "inst-blackrock", 50_000_000); err != nil {
		t.Fatalf("Mint inst-blackrock: %v", err)
	}

	// Place resting ASK for 4 lots @ 50,000 ($500.00/lot = 50,000 cents)
	askBody, _ := json.Marshal(disruptor.OrderCommand{
		OrderID:      "ask-mvc-1",
		AccountID:    "mm-citadel",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideSell,
		Type:         disruptor.OrderLimit,
		PriceTicks:   50_000,
		QuantityLots: 4,
	})
	askReq := httptest.NewRequest(http.MethodPost, "/api/disruptor/order", bytes.NewReader(askBody))
	askReq.Header.Set("Content-Type", "application/json")
	askRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, askRec, askReq)
	if askRec.Code != http.StatusOK {
		t.Fatalf("POST /api/disruptor/order ask status=%d body=%s", askRec.Code, askRec.Body.String())
	}

	// Submit crossing BUY for 4 lots @ 50,100 via reusable MVC operation -> matches at maker price 50,000 (notional 200,000 cents)
	_, err = app.ExecuteOperation(ctx, "disruptor.submit_order", map[string]any{
		"order_id":      "buy-mvc-1",
		"account_id":    "inst-blackrock",
		"side":          "BUY",
		"type":          "LIMIT",
		"price_ticks":   int64(50_100),
		"quantity_lots": int64(4),
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(disruptor.submit_order) failed: %v", err)
	}

	// Verify automatic double-entry settlement in app.Ledger.Engine:
	// Notional = 200,000 cents; Maker fee (10 bps) = 200 cents; Taker fee (20 bps) = 400 cents
	if len(app.Disruptor.Receipts) != 1 {
		t.Fatalf("expected 1 automatic settlement receipt, got %d", len(app.Disruptor.Receipts))
	}
	rcpt := app.Disruptor.Receipts[0]
	if rcpt.NotionalCents != 200_000 || rcpt.MakerFeeCents != 200 || rcpt.TakerFeeCents != 400 {
		t.Fatalf("unexpected settlement receipt amounts: %+v", rcpt)
	}
	if got := app.Ledger.Engine.Balance("exchange_fee_treasury"); got != 600 {
		t.Fatalf("expected exchange_fee_treasury balance=600, got %d", got)
	}
	mmProof := app.Ledger.Engine.ProveAccount("mm-citadel")
	if !ledger.VerifyProof(mmProof, rcpt.StateRoot) {
		t.Fatalf("expected valid Merkle-Patricia proof for settled maker account")
	}

	// =========================================================================
	// 2. Track 5: Schema Registry, Upcaster & Transactional CDC WAL -> Stream
	// =========================================================================
	// Register v1 and v2 schemas on "trades.value"
	v1SchemaBody, _ := json.Marshal(map[string]any{
		"subject": "trades.value",
		"mode":    "FULL_TRANSITIVE",
		"schema": schemareg.SchemaDef{
			Name:   "TradeSettled",
			Format: schemareg.FormatAvro,
			Fields: []schemareg.FieldDef{
				{Name: "trade_id", Type: schemareg.TypeString, Required: true},
				{Name: "notional_cents", Type: schemareg.TypeInt64, Required: true},
			},
		},
	})
	regReq1 := httptest.NewRequest(http.MethodPost, "/api/schemareg/register", bytes.NewReader(v1SchemaBody))
	regReq1.Header.Set("Content-Type", "application/json")
	regRec1 := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, regRec1, regReq1)
	if regRec1.Code != http.StatusOK {
		t.Fatalf("register v1 status=%d body=%s", regRec1.Code, regRec1.Body.String())
	}

	v2SchemaBody, _ := json.Marshal(map[string]any{
		"subject": "trades.value",
		"schema": schemareg.SchemaDef{
			Name:   "TradeSettled",
			Format: schemareg.FormatAvro,
			Fields: []schemareg.FieldDef{
				{Name: "trade_id", Type: schemareg.TypeString, Required: true},
				{Name: "notional_cents", Type: schemareg.TypeInt64, Required: true},
				{Name: "clearing_venue", Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "RAWGO-LMAX"},
			},
		},
	})
	regReq2 := httptest.NewRequest(http.MethodPost, "/api/schemareg/register", bytes.NewReader(v2SchemaBody))
	regReq2.Header.Set("Content-Type", "application/json")
	regRec2 := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, regRec2, regReq2)
	if regRec2.Code != http.StatusOK {
		t.Fatalf("register v2 status=%d body=%s", regRec2.Code, regRec2.Body.String())
	}

	// Commit a v1 CDC WAL outbox entry in app.DB
	if err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, err := tx.AppendCDCOutboxChange("tx-trade-1", "trades.value", "INSERT", "trd-1", 1, map[string]any{
			"trade_id":       "trd-1",
			"notional_cents": 200000,
		})
		return err
	}); err != nil {
		t.Fatalf("AppendCDCOutboxChange: %v", err)
	}

	// Tail outbox -> upcast v1 to v2 -> publish 5-byte wire frame into app.Streams.Broker
	tailOut, err := app.ExecuteOperation(ctx, "schemareg.tail_outbox", map[string]any{
		"subject":               "trades.value",
		"topic":                 "cdc.trades.v2",
		"target_schema_version": 2,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(schemareg.tail_outbox) failed: %v", err)
	}
	tailMap, _ := tailOut.(map[string]any)
	envelopes, _ := tailMap["envelopes"].([]schemareg.RoutedStreamEnvelope)
	if len(envelopes) != 1 {
		t.Fatalf("expected 1 mined & routed CDC envelope, got %d", len(envelopes))
	}
	schemaID, decodedPayload, err := schemareg.DecodeWirePayload(envelopes[0].WireFrame)
	if err != nil || schemaID == 0 || decodedPayload["clearing_venue"] != "RAWGO-LMAX" {
		t.Fatalf("DecodeWirePayload failed: schemaID=%d payload=%+v err=%v", schemaID, decodedPayload, err)
	}

	// =========================================================================
	// 3. Track 6: Multi-Region GeoDB Sovereignty Pinning & Causal RYOW Router
	// =========================================================================
	app.GeoDB.PinTableSovereignty("eu_settlement_accounts", geodb.ZoneEUOnly)

	// 3a. Cross-border US-ONLY query against EU-ONLY table must fail closed with 403 Forbidden
	badGeoBody, _ := json.Marshal(geodb.QueryIntent{
		SQL:          "SELECT id FROM eu_settlement_accounts",
		Table:        "eu_settlement_accounts",
		RequiredZone: geodb.ZoneUSOnly,
	})
	badGeoReq := httptest.NewRequest(http.MethodPost, "/api/geodb/route", bytes.NewReader(badGeoBody))
	badGeoReq.Header.Set("Content-Type", "application/json")
	badGeoRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, badGeoRec, badGeoReq)
	if badGeoRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-zone sovereignty violation, got %d body=%s", badGeoRec.Code, badGeoRec.Body.String())
	}

	// 3b. Write to EU-ONLY table -> routes to eu-frankfurt-primary and issues CausalToken
	writeGeoBody, _ := json.Marshal(geodb.QueryIntent{
		SQL:          "INSERT INTO eu_settlement_accounts (id, balance) VALUES ('eu-acc-1', 200000)",
		Table:        "eu_settlement_accounts",
		PartitionKey: "eu-acc-1",
	})
	writeGeoReq := httptest.NewRequest(http.MethodPost, "/api/geodb/route", bytes.NewReader(writeGeoBody))
	writeGeoReq.Header.Set("Content-Type", "application/json")
	writeGeoRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, writeGeoRec, writeGeoReq)
	if writeGeoRec.Code != http.StatusOK {
		t.Fatalf("POST /api/geodb/route write status=%d body=%s", writeGeoRec.Code, writeGeoRec.Body.String())
	}
	var writeGeoResp struct {
		Plan         geodb.CompiledRoutePlan `json:"plan"`
		ShardPrimary string                  `json:"shard_primary"`
	}
	_ = json.Unmarshal(writeGeoRec.Body.Bytes(), &writeGeoResp)
	if writeGeoResp.Plan.SelectedNode.NodeID != "eu-frankfurt-primary" || writeGeoResp.Plan.IssuedCausalToken == "" || !strings.HasPrefix(writeGeoResp.ShardPrimary, "eu-") {
		t.Fatalf("unexpected write route response: %+v", writeGeoResp)
	}

	// 3c. Read-Your-Own-Writes SELECT with CausalToken -> fences lagging eu-dublin-replica and falls back to eu-frankfurt-primary
	readGeoBody, _ := json.Marshal(geodb.QueryIntent{
		SQL:          "SELECT id, balance FROM eu_settlement_accounts WHERE id = 'eu-acc-1'",
		Table:        "eu_settlement_accounts",
		PartitionKey: "eu-acc-1",
		CausalToken:  writeGeoResp.Plan.IssuedCausalToken,
	})
	readGeoReq := httptest.NewRequest(http.MethodPost, "/api/geodb/route", bytes.NewReader(readGeoBody))
	readGeoReq.Header.Set("Content-Type", "application/json")
	readGeoRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, readGeoRec, readGeoReq)
	if readGeoRec.Code != http.StatusOK {
		t.Fatalf("POST /api/geodb/route RYOW status=%d body=%s", readGeoRec.Code, readGeoRec.Body.String())
	}
	var readGeoResp struct {
		Plan geodb.CompiledRoutePlan `json:"plan"`
	}
	_ = json.Unmarshal(readGeoRec.Body.Bytes(), &readGeoResp)
	if !readGeoResp.Plan.UsedCausalFallbackToPrimary || readGeoResp.Plan.FencedStaleReplicas != 1 || readGeoResp.Plan.SelectedNode.NodeID != "eu-frankfurt-primary" {
		t.Fatalf("expected RYOW causal fallback to eu-frankfurt-primary with 1 fenced replica, got %+v", readGeoResp.Plan)
	}
}
