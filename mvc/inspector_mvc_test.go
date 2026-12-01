package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

type inspectorInvoice struct {
	ID          string    `db:"id,primary,outbox=billing.invoices" json:"id"`
	TenantID    string    `db:"tenant_id,rls,index" json:"tenant_id"`
	Customer    string    `db:"customer,index" json:"customer"`
	TaxID       string    `db:"tax_id,encrypted,blind_index" json:"tax_id"`
	Status      string    `db:"status,index" json:"status"`
	AmountCents int       `db:"amount_cents" json:"amount_cents"`
	Notes       string    `db:"notes" json:"notes"`
	CreatedAt   time.Time `db:"created_at,auto_now_add" json:"created_at"`
	UpdatedAt   time.Time `db:"updated_at,auto_now" json:"updated_at"`
}

func (inspectorInvoice) TableName() string {
	return "inspector_invoices"
}

func TestMVCLiveHotReloadDevOverlayInteractiveQueryOutboxAgentInspectorAndTimeTravelDebugger(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Configure deterministic AI provider for the interactive agent approval workflow
	agentProv := ai.NewDeterministicProvider("inspector-llm")
	agentProv.Responder = func(ctx context.Context, req *ai.Request) (*ai.Response, error) {
		steps := req.EffectiveSteps()
		var queried, updated bool
		for _, s := range steps {
			if s.Type == ai.StepFunctionResult && s.FunctionResult != nil {
				switch s.FunctionResult.Name {
				case "eloquent_inspector_invoices_query":
					queried = true
				case "eloquent_inspector_invoices_update":
					updated = true
				}
			}
		}
		if !queried {
			return &ai.Response{
				ID:                "insp_turn_1",
				Provider:          "inspector-llm",
				Model:             ai.DefaultGeminiModel,
				Thoughts:          []string{"Inspecting open invoice inv_500 before issuing credit adjustment."},
				ThoughtSignatures: []string{"sig_insp_1"},
				ToolCalls: []ai.ToolCall{{
					ID:        "call_q_1",
					Name:      "eloquent_inspector_invoices_query",
					Arguments: json.RawMessage(`{"where":{"id":"inv_500"},"limit":1}`),
				}},
				Usage: ai.Usage{InputTokens: 20, OutputTokens: 12, ThoughtTokens: 8, TotalTokens: 40},
			}, nil
		}
		if !updated {
			return &ai.Response{
				ID:                "insp_turn_2",
				Provider:          "inspector-llm",
				Model:             ai.DefaultGeminiModel,
				Thoughts:          []string{"Applying credit adjustment to invoice inv_500 (requires human approval gate)."},
				ThoughtSignatures: []string{"sig_insp_2"},
				ToolCalls: []ai.ToolCall{{
					ID:        "call_u_1",
					Name:      "eloquent_inspector_invoices_update",
					Arguments: json.RawMessage(`{"id":"inv_500","attributes":{"status":"credited","notes":"Approved via /_rawgo/inspector"}}`),
				}},
				Usage: ai.Usage{InputTokens: 25, OutputTokens: 15, ThoughtTokens: 10, TotalTokens: 50},
			}, nil
		}
		return &ai.Response{
			ID:                "insp_turn_3",
			Provider:          "inspector-llm",
			Model:             ai.DefaultGeminiModel,
			Thoughts:          []string{"Invoice inv_500 credit adjustment completed."},
			ThoughtSignatures: []string{"sig_insp_3"},
			Text:              "Invoice inv_500 has been credited after inspector approval.",
			Usage:             ai.Usage{InputTokens: 30, OutputTokens: 18, ThoughtTokens: 6, TotalTokens: 54},
		}, nil
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoInspectorApp")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
		AIConfig: &ai.ClientConfig{
			DefaultProvider: "inspector-llm",
			Providers:       []ai.Provider{agentProv},
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.Inspector == nil {
		t.Fatal("expected app.Inspector to be initialized")
	}

	if err := mvc.AutoMigrate[inspectorInvoice](ctx, app); err != nil {
		t.Fatalf("AutoMigrate inspectorInvoice: %v", err)
	}

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(ctx) }()
	addr := app.UnifiedServer.Addr()

	// -------------------------------------------------------------------------
	// 1. Verify Injectable Blade Dev Toolbar (@devtoolbar, <x-dev-toolbar />, Auto-Inject)
	//    and Built-in /_rawgo/inspector Developer Console
	// -------------------------------------------------------------------------
	renderedDirective, err := app.Views.RenderBladeString(`<div class="page"><h1>Billing</h1>@devtoolbar</div>`, nil)
	if err != nil {
		t.Fatalf("RenderBladeString(@devtoolbar): %v", err)
	}
	if !strings.Contains(renderedDirective, `id="rawgo-dev-toolbar"`) ||
		!strings.Contains(renderedDirective, `commandfor="rawgo-dev-drawer"`) ||
		!strings.Contains(renderedDirective, `command="toggle-popover"`) ||
		!strings.Contains(renderedDirective, `command="show-modal"`) {
		t.Fatalf("expected @devtoolbar to render RawGo dev toolbar with popover and dialog controls, got: %s", renderedDirective)
	}

	renderedComponent, err := app.Views.RenderBladeString(`<main><x-dev-toolbar /></main>`, nil)
	if err != nil {
		t.Fatalf("RenderBladeString(<x-dev-toolbar />): %v", err)
	}
	if !strings.Contains(renderedComponent, `id="rawgo-dev-toolbar"`) {
		t.Fatalf("expected <x-dev-toolbar /> to render RawGo dev toolbar")
	}

	app.Views.SetAutoInjectDevToolbar(true)
	renderedAuto, err := app.Views.RenderBladeString(`<!DOCTYPE html><html><body><h1>Auto Injected</h1></body></html>`, nil)
	if err != nil {
		t.Fatalf("RenderBladeString(auto-inject): %v", err)
	}
	if !strings.Contains(renderedAuto, `id="rawgo-dev-toolbar"`) {
		t.Fatalf("expected auto-injected dev toolbar before </body>")
	}
	app.Views.SetAutoInjectDevToolbar(false)

	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		return &security.Principal{ID: userID, Roles: []string{"admin"}}, nil
	})
	inspectorToken, err := app.TokenSigner.Sign("inspector-admin", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	doAdminReq := func(method, url string, body io.Reader) (*http.Response, error) {
		req, rerr := http.NewRequestWithContext(ctx, method, url, body)
		if rerr != nil {
			return nil, rerr
		}
		req.Header.Set("Authorization", "Bearer "+inspectorToken)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return http.DefaultClient.Do(req)
	}

	consoleResp, err := doAdminReq(http.MethodGet, "http://"+addr+"/_rawgo/inspector", nil)
	if err != nil {
		t.Fatalf("GET /_rawgo/inspector: %v", err)
	}
	consoleHTMLBytes, _ := io.ReadAll(consoleResp.Body)
	_ = consoleResp.Body.Close()
	consoleHTML := string(consoleHTMLBytes)
	if consoleResp.StatusCode != http.StatusOK ||
		!strings.Contains(consoleHTML, "RawGo Inspector") ||
		!strings.Contains(consoleHTML, "color-scheme: light dark") ||
		!strings.Contains(consoleHTML, `command="show-modal"`) {
		t.Fatalf("unexpected /_rawgo/inspector console HTML (status=%d)", consoleResp.StatusCode)
	}

	// -------------------------------------------------------------------------
	// 2. Connect Real-Time /ws/live Client to Receive Live Inspector Events
	// -------------------------------------------------------------------------
	wsLiveURL := fmt.Sprintf("ws://%s/ws/live", addr)
	liveConn, err := realtime.DialWebSocket(ctx, wsLiveURL, http.Header{"Authorization": {"Bearer " + inspectorToken}})
	if err != nil {
		t.Fatalf("DialWebSocket(/ws/live): %v", err)
	}
	defer func() { _ = liveConn.Close() }()
	for _, room := range []string{"events", "queries", "timetravel", "outbox", "agents", "traces", "hot_reload"} {
		if err := liveConn.WriteJSON(realtime.LiveEnvelope{Type: "join", AckID: room, Payload: map[string]any{"room": "inspector:" + room}}); err != nil {
			t.Fatal(err)
		}
		for {
			var joined realtime.LiveEnvelope
			if err := liveConn.ReadJSON(&joined); err != nil {
				t.Fatal(err)
			}
			if joined.Type == "ack" && joined.AckID == room {
				if ok, _ := joined.Payload.(map[string]any)["ok"].(bool); !ok {
					t.Fatalf("inspector room denied: %+v", joined)
				}
				break
			}
		}
	}

	var liveEventsMu sync.Mutex
	liveCategories := make(map[string]int)
	go func() {
		for {
			var env map[string]any
			if err := liveConn.ReadJSON(&env); err != nil {
				return
			}
			evName, _ := env["event"].(string)
			if typ, _ := env["type"].(string); strings.HasPrefix(typ, "inspector.") {
				evName = typ
			}
			if evName == "" {
				if pm, ok := env["payload"].(map[string]any); ok {
					evName, _ = pm["event"].(string)
				}
			}
			if strings.HasPrefix(evName, "inspector.") {
				liveEventsMu.Lock()
				liveCategories[evName]++
				liveEventsMu.Unlock()
			}
		}
	}()

	// -------------------------------------------------------------------------
	// 3. Configure Flaky Webhook Endpoint for CDC Outbox Inspection & DLQ Replay
	// -------------------------------------------------------------------------
	var webhookFailMode atomic.Int32
	webhookFailMode.Store(1)
	var webhookDeliveredHits atomic.Int32

	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sig := r.Header.Get(resilience.HeaderWebhookSignature)
		if err := resilience.VerifyWebhookSignature(raw, sig, "inspector-webhook-secret", 5*time.Minute); err != nil {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
		if webhookFailMode.Load() == 1 {
			http.Error(w, `{"error":"downstream temporarily offline"}`, http.StatusServiceUnavailable)
			return
		}
		webhookDeliveredHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer webhookSrv.Close()

	if _, err := app.Outbox.RegisterEndpoint(ctx, resilience.WebhookEndpoint{
		ID:          "ep_inspector_billing",
		Name:        "Billing Inspector Webhook",
		URL:         webhookSrv.URL,
		Secret:      "inspector-webhook-secret",
		Patterns:    []string{"billing.invoices.*"},
		TenantID:    "tenant-acme",
		Active:      true,
		MaxAttempts: 1,
	}); err != nil {
		t.Fatalf("Outbox.RegisterEndpoint: %v", err)
	}

	// -------------------------------------------------------------------------
	// 4. Execute Traced Eloquent Queries, Blind Index Lookups, & MVCC Mutations
	// -------------------------------------------------------------------------
	tenantCtx := store.WithTenant(ctx, "tenant-acme")
	traceCtx, rootSpan := app.Telemetry.Start(tenantCtx, "HTTP POST /billing/invoices",
		telemetry.WithSpanKind(telemetry.SpanKindServer),
		telemetry.WithTransport("http"),
	)
	_, childSpan := app.Telemetry.Start(traceCtx, "Eloquent.CreateInvoice",
		telemetry.WithSpanKind(telemetry.SpanKindInternal),
		telemetry.WithTransport("store"),
	)

	inv := inspectorInvoice{
		ID:          "inv_500",
		Customer:    "Grace Hopper",
		TaxID:       "TAX-998877",
		Status:      "open",
		AmountCents: 24000,
		Notes:       "Initial invoice v1",
	}
	if err := mvc.Model[inspectorInvoice](app).Create(traceCtx, &inv); err != nil {
		t.Fatalf("Create inv_500: %v", err)
	}
	txAfterCreate := app.DB.LastTxID()
	childSpan.End()

	// Update invoice to create a 2nd MVCC version
	if _, err := mvc.Model[inspectorInvoice](app).Update(traceCtx, "inv_500", map[string]any{
		"amount_cents": 48000,
		"notes":        "Updated invoice v2",
	}); err != nil {
		t.Fatalf("Update inv_500: %v", err)
	}
	txAfterUpdate := app.DB.LastTxID()

	// Query with blind index and time-travel AsOfTx
	foundByTax, err := mvc.Model[inspectorInvoice](app).
		Where("tax_id", "=", "TAX-998877").
		First(traceCtx)
	if err != nil || foundByTax.AmountCents != 48000 {
		t.Fatalf("Where(tax_id) First failed: err=%v model=%+v", err, foundByTax)
	}

	historicalV1, err := mvc.Model[inspectorInvoice](app).
		AsOfTx(txAfterCreate).
		Find(traceCtx, "inv_500")
	if err != nil || historicalV1.AmountCents != 24000 {
		t.Fatalf("AsOfTx(%d) Find failed: err=%v model=%+v", txAfterCreate, err, historicalV1)
	}
	rootSpan.End()
	traceID := rootSpan.SpanContext().TraceID

	// Verify live Eloquent queries & MVCC diffs in app.Inspector.Snapshot()
	snap := app.Inspector.Snapshot()
	if snap.Summary.TotalQueries < 4 {
		t.Fatalf("expected at least 4 queries recorded in InspectorHub, got %d", snap.Summary.TotalQueries)
	}
	var sawBlindIndex, sawTimeTravelQuery, sawRLS bool
	for _, q := range snap.Queries {
		if q.BlindIndexUsed {
			sawBlindIndex = true
		}
		if q.AsOfTx == txAfterCreate {
			sawTimeTravelQuery = true
		}
		if q.RLSEnforced && q.TenantID == "tenant-acme" {
			sawRLS = true
		}
	}
	if !sawBlindIndex || !sawTimeTravelQuery || !sawRLS {
		t.Fatalf("expected blind_index=%v, time_travel=%v, rls=%v in recorded queries: %+v",
			sawBlindIndex, sawTimeTravelQuery, sawRLS, snap.Queries)
	}
	if len(snap.TimeTravelDiffs) < 2 {
		t.Fatalf("expected at least 2 MVCC time-travel diffs (INSERT + UPDATE), got %d", len(snap.TimeTravelDiffs))
	}

	// -------------------------------------------------------------------------
	// 5. Interactive Two-Transaction MVCC Diff & Point-in-Time Recovery via HTTP
	// -------------------------------------------------------------------------
	diffURL := fmt.Sprintf("http://%s/_rawgo/inspector/timetravel/diff?table=inspector_invoices&model_id=inv_500&from_tx=%d&to_tx=%d",
		addr, txAfterCreate, txAfterUpdate)
	diffResp, err := doAdminReq(http.MethodGet, diffURL, nil)
	if err != nil {
		t.Fatalf("GET /_rawgo/inspector/timetravel/diff: %v", err)
	}
	var diffPayload struct {
		OK   bool                              `json:"ok"`
		Diff observe.TimeTravelInspectorRecord `json:"diff"`
	}
	_ = json.NewDecoder(diffResp.Body).Decode(&diffPayload)
	_ = diffResp.Body.Close()
	if !diffPayload.OK || len(diffPayload.Diff.ColumnDiffs) == 0 {
		t.Fatalf("expected interactive MVCC diff changes between tx %d and %d, got %+v",
			txAfterCreate, txAfterUpdate, diffPayload)
	}

	// Recover inv_500 back to txAfterCreate (amount_cents = 24000) via POST /_rawgo/inspector/timetravel/recover
	recReqBody, _ := json.Marshal(map[string]any{
		"table":     "inspector_invoices",
		"model_id":  "inv_500",
		"target_tx": txAfterCreate,
	})
	recResp, err := doAdminReq(http.MethodPost, "http://"+addr+"/_rawgo/inspector/timetravel/recover", bytes.NewReader(recReqBody))
	if err != nil {
		t.Fatalf("POST /_rawgo/inspector/timetravel/recover: %v", err)
	}
	var recPayload map[string]any
	_ = json.NewDecoder(recResp.Body).Decode(&recPayload)
	_ = recResp.Body.Close()
	if recResp.StatusCode != http.StatusOK || recPayload["ok"] != true {
		t.Fatalf("expected 200 OK from /_rawgo/inspector/timetravel/recover, got status=%d body=%+v", recResp.StatusCode, recPayload)
	}

	restoredInv, err := mvc.Model[inspectorInvoice](app).Find(tenantCtx, "inv_500")
	if err != nil || restoredInv.AmountCents != 24000 || restoredInv.Notes != "Initial invoice v1" {
		t.Fatalf("expected inv_500 to be restored to tx1 state (24000, 'Initial invoice v1'), got err=%v inv=%+v", err, restoredInv)
	}

	// -------------------------------------------------------------------------
	// 6. Interactive CDC Outbox Dead-Letter Replay via /_rawgo/inspector/outbox/replay
	// -------------------------------------------------------------------------
	snapAfterOutbox := app.Inspector.Snapshot()
	var dlqDeliveryID string
	for _, ob := range snapAfterOutbox.OutboxEvents {
		if ob.Status == "dead_letter" && ob.DeliveryID != "" {
			dlqDeliveryID = ob.DeliveryID
			break
		}
	}
	if dlqDeliveryID == "" {
		t.Fatalf("expected dead_letter webhook delivery in Inspector snapshot, got %+v", snapAfterOutbox.OutboxEvents)
	}

	// Flip webhook server to healthy and replay directly through the inspector endpoint
	webhookFailMode.Store(0)
	replayBody, _ := json.Marshal(map[string]any{"delivery_id": dlqDeliveryID})
	replayResp, err := doAdminReq(http.MethodPost, "http://"+addr+"/_rawgo/inspector/outbox/replay", bytes.NewReader(replayBody))
	if err != nil {
		t.Fatalf("POST /_rawgo/inspector/outbox/replay: %v", err)
	}
	var replayPayload struct {
		OK          bool                          `json:"ok"`
		OutboxEvent observe.OutboxInspectorRecord `json:"outbox_event"`
	}
	_ = json.NewDecoder(replayResp.Body).Decode(&replayPayload)
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusOK || !replayPayload.OK || replayPayload.OutboxEvent.Status != "delivered" {
		t.Fatalf("expected replayed delivery status=delivered, got status=%d payload=%+v", replayResp.StatusCode, replayPayload)
	}
	if webhookDeliveredHits.Load() < 1 {
		t.Fatalf("expected healthy webhook hit on replay, got %d", webhookDeliveredHits.Load())
	}

	// -------------------------------------------------------------------------
	// 7. Live AI Agent Execution Graph & Interactive Approval via /_rawgo/inspector/agents/approve
	// -------------------------------------------------------------------------
	tools := ai.NewToolRegistry()
	if err := mvc.BindEloquentAgentTools[inspectorInvoice](app, tools,
		mvc.WithEloquentMutationApprovalGate(true, "Invoice credit adjustments require supervisor approval"),
	); err != nil {
		t.Fatalf("BindEloquentAgentTools: %v", err)
	}

	graph := ai.NewAgentGraph("inspector-credit-agent").
		SetDescription("Credits open invoices with human-in-the-loop approval").
		SetDefaults("inspector-llm", ai.DefaultGeminiModel, "Credit invoice inv_500.").
		SetTools(tools)
	graph.AddNode(ai.AgentNode{
		ID:   "reason_and_credit",
		Kind: ai.NodeKindLLM,
	})
	app.Agents.RegisterGraph(graph)

	pausedRun, err := app.Agents.Run(tenantCtx, ai.AgentRunRequest{
		RunID:   "run_inv_500",
		GraphID: "inspector-credit-agent",
		Prompt:  "Credit invoice inv_500",
	})
	if err != nil {
		t.Fatalf("Agents.Run: %v", err)
	}
	if pausedRun.Status != ai.AgentStatusWaitingApproval {
		t.Fatalf("expected agent run to pause at waiting_approval, got %s", pausedRun.Status)
	}

	// Verify /_rawgo/inspector/agents lists the paused run
	agentsResp, err := doAdminReq(http.MethodGet, "http://"+addr+"/_rawgo/inspector/agents", nil)
	if err != nil {
		t.Fatalf("GET /_rawgo/inspector/agents: %v", err)
	}
	var agentsPayload struct {
		AgentRuns []observe.AgentInspectorRecord `json:"agent_runs"`
	}
	_ = json.NewDecoder(agentsResp.Body).Decode(&agentsPayload)
	_ = agentsResp.Body.Close()
	if len(agentsPayload.AgentRuns) == 0 || agentsPayload.AgentRuns[0].Status != string(ai.AgentStatusWaitingApproval) {
		t.Fatalf("expected waiting_approval agent run in /_rawgo/inspector/agents, got %+v", agentsPayload.AgentRuns)
	}

	// Approve the agent gate interactively via POST /_rawgo/inspector/agents/approve
	approveBody, _ := json.Marshal(map[string]any{
		"run_id":   "run_inv_500",
		"approved": true,
		"reviewer": "inspector-admin",
		"reason":   "Approved in live dev overlay",
	})
	approveResp, err := doAdminReq(http.MethodPost, "http://"+addr+"/_rawgo/inspector/agents/approve", bytes.NewReader(approveBody))
	if err != nil {
		t.Fatalf("POST /_rawgo/inspector/agents/approve: %v", err)
	}
	var approvePayload struct {
		OK       bool                         `json:"ok"`
		AgentRun observe.AgentInspectorRecord `json:"agent_run"`
	}
	_ = json.NewDecoder(approveResp.Body).Decode(&approvePayload)
	_ = approveResp.Body.Close()
	if approveResp.StatusCode != http.StatusOK || !approvePayload.OK || approvePayload.AgentRun.Status != string(ai.AgentStatusCompleted) {
		t.Fatalf("expected completed agent run after interactive approval, got status=%d payload=%+v", approveResp.StatusCode, approvePayload)
	}

	creditedInv, err := mvc.Model[inspectorInvoice](app).Find(tenantCtx, "inv_500")
	if err != nil || creditedInv.Status != "credited" {
		t.Fatalf("expected invoice inv_500 status=credited after agent completion, got err=%v inv=%+v", err, creditedInv)
	}

	// -------------------------------------------------------------------------
	// 8. Live W3C Distributed Trace Waterfall & SVG Flamegraph
	// -------------------------------------------------------------------------
	fgResp, err := doAdminReq(http.MethodGet, "http://"+addr+"/api/inspector/flamegraph/"+traceID, nil)
	if err != nil {
		t.Fatalf("GET /api/inspector/flamegraph/%s: %v", traceID, err)
	}
	fgBytes, _ := io.ReadAll(fgResp.Body)
	_ = fgResp.Body.Close()
	fgSVG := string(fgBytes)
	if fgResp.StatusCode != http.StatusOK || !strings.Contains(fgSVG, "<svg") || !strings.Contains(fgSVG, "HTTP POST /billing/invoices") {
		t.Fatalf("expected valid W3C trace flamegraph SVG containing span name, got status=%d svg=%s", fgResp.StatusCode, fgSVG)
	}

	// -------------------------------------------------------------------------
	// 9. Multiprotocol Parity: WebSocket, TCP Envelope v1, and UDP Envelope v1
	// -------------------------------------------------------------------------
	// WebSocket (inspector.snapshot, inspector.flamegraph, inspector.hot_reload)
	wsCli, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer func() { _ = wsCli.Close(rawunified.CloseNormalClosure, "bye") }()

	wsFgEnv, err := wsCli.Call(ctx, "inspector.flamegraph", map[string]any{"auth_token": inspectorToken, "trace_id": traceID})
	if err != nil || wsFgEnv.Status != 200 {
		t.Fatalf("WS inspector.flamegraph failed: env=%+v err=%v", wsFgEnv, err)
	}

	revBefore := app.Views.ReloadRevision()
	wsReloadEnv, err := wsCli.Call(ctx, "inspector.hot_reload", map[string]any{
		"auth_token": inspectorToken,
		"kind":       "blade",
		"path":       "resources/views/billing/index.blade.html",
		"view_name":  "billing.index",
		"message":    "Blade template updated",
	})
	if err != nil || wsReloadEnv.Status != 200 {
		t.Fatalf("WS inspector.hot_reload failed: env=%+v err=%v", wsReloadEnv, err)
	}
	if app.Views.ReloadRevision() <= revBefore {
		t.Fatalf("expected app.Views.ReloadRevision() to increment on hot reload")
	}

	// TCP Envelope v1 (INSPECTOR.SNAPSHOT & INSPECTOR.TIMETRAVEL.DIFF)
	tcpCli, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer func() { _ = tcpCli.Close() }()

	var tcpSnap map[string]any
	if _, err := tcpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{"auth_token": inspectorToken}, &tcpSnap); err != nil {
		t.Fatalf("TCP INSPECTOR.SNAPSHOT: %v", err)
	}
	if tcpSnap["service_name"] != "RawGoInspectorApp" {
		t.Fatalf("unexpected TCP INSPECTOR.SNAPSHOT: %+v", tcpSnap)
	}

	var tcpDiff map[string]any
	if _, err := tcpCli.CallJSON(ctx, "INSPECTOR.TIMETRAVEL.DIFF", map[string]any{
		"auth_token": inspectorToken,
		"table":      "inspector_invoices",
		"model_id":   "inv_500",
		"from_tx":    txAfterCreate,
		"to_tx":      txAfterUpdate,
	}, &tcpDiff); err != nil || tcpDiff["ok"] != true {
		t.Fatalf("TCP INSPECTOR.TIMETRAVEL.DIFF failed: err=%v res=%+v", err, tcpDiff)
	}

	// UDP Envelope v1 (INSPECTOR.SNAPSHOT & INSPECTOR.HOT_RELOAD)
	udpCli, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = udpCli.Close() }()

	var udpSnap map[string]any
	if _, err := udpCli.CallJSON(ctx, "INSPECTOR.SNAPSHOT", map[string]any{"auth_token": inspectorToken}, &udpSnap); err != nil || udpSnap["ok"] != true {
		t.Fatalf("UDP INSPECTOR.SNAPSHOT failed: err=%v res=%+v", err, udpSnap)
	}

	var udpReload map[string]any
	if _, err := udpCli.CallJSON(ctx, "INSPECTOR.HOT_RELOAD", map[string]any{
		"auth_token": inspectorToken,
		"kind":       "css",
		"path":       "resources/css/app.css",
		"message":    "CSS bundle refreshed",
	}, &udpReload); err != nil || udpReload["ok"] != true {
		t.Fatalf("UDP INSPECTOR.HOT_RELOAD failed: err=%v res=%+v", err, udpReload)
	}

	// Wait briefly for asynchronous /ws/live broadcast goroutine to flush
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		liveEventsMu.Lock()
		total := liveCategories["inspector.event"]
		hasQuery := liveCategories["inspector.query"] > 0
		hasTT := liveCategories["inspector.timetravel"] > 0
		hasOutbox := liveCategories["inspector.outbox"] > 0
		hasAgent := liveCategories["inspector.agent"] > 0
		hasTrace := liveCategories["inspector.trace"] > 0
		hasReload := liveCategories["inspector.hot_reload"] > 0
		liveEventsMu.Unlock()
		if total >= 6 && hasQuery && hasTT && hasOutbox && hasAgent && hasTrace && hasReload {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	liveEventsMu.Lock()
	defer liveEventsMu.Unlock()
	for _, cat := range []string{
		"inspector.event",
		"inspector.query",
		"inspector.timetravel",
		"inspector.outbox",
		"inspector.agent",
		"inspector.trace",
		"inspector.hot_reload",
	} {
		if liveCategories[cat] == 0 {
			t.Fatalf("expected /ws/live to receive real-time %s events, got categories=%+v", cat, liveCategories)
		}
	}
}

func TestMVCLowercaseTraceparentAndDynamicInspectorSubscription(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	app.Router.Get("/ping-trace", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
	})
	handler := app.Router

	// 1. Lowercase W3C "traceparent" map key in http.Header must propagate upstream TraceID!
	wantTraceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	req1 := httptest.NewRequest(http.MethodGet, "/ping-trace", nil)
	req1.Header["traceparent"] = []string{"00-" + wantTraceID + "-00f067aa0ba902b7-01"}
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if got := rec1.Header().Get("X-Trace-Id"); got != wantTraceID {
		t.Fatalf("lowercase traceparent header was dropped: got X-Trace-Id=%q, want %q", got, wantTraceID)
	}

	// 2. Alternate "X-Trace-ID" map key must also propagate upstream TraceID!
	wantAltTraceID := "99999999888888887777777766666666"
	req2 := httptest.NewRequest(http.MethodGet, "/ping-trace", nil)
	req2.Header["X-Trace-ID"] = []string{wantAltTraceID}
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if got := rec2.Header().Get("X-Trace-Id"); got != wantAltTraceID {
		t.Fatalf("X-Trace-ID header was dropped: got X-Trace-Id=%q, want %q", got, wantAltTraceID)
	}

	// 3. Dynamic mid-flight inspector.trace subscription switchover under concurrent HTTP traffic + Snapshot()
	var liveTraceEvents atomic.Int64
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopCh:
					return
				default:
					r := httptest.NewRequest(http.MethodGet, "/ping-trace", nil)
					w := httptest.NewRecorder()
					handler.ServeHTTP(w, r)
					_ = app.Inspector.Snapshot()
				}
			}
		}()
	}

	sub := app.Events.Subscribe("inspector.trace", func(_ context.Context, _ event.Event) error {
		liveTraceEvents.Add(1)
		return nil
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && liveTraceEvents.Load() == 0 {
		r := httptest.NewRequest(http.MethodGet, "/ping-trace", nil)
		handler.ServeHTTP(httptest.NewRecorder(), r)
		time.Sleep(10 * time.Millisecond)
	}
	sub.Unsubscribe()
	close(stopCh)
	wg.Wait()

	if liveTraceEvents.Load() == 0 {
		t.Fatalf("expected dynamic mid-flight Subscribe(inspector.trace) to switch from RecordSpanStoreOnly to live event emission")
	}
}
