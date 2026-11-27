package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestMVCAIIntegration_GeminiWire_SSEStream_Operations_AndRedaction(t *testing.T) {
	// 1. Verify github.com/ericsonweah/rawgo/primitives/ai v0.1.0 is registered in IntegratedPrimitives()
	found := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "ai" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/ai" && p.Version == "v0.1.0" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/ai v0.1.0 in mvc.IntegratedPrimitives()")
	}

	const secretKey = "AIzaMVCIntegrationSecretKey_112233"
	geminiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != secretKey {
			t.Errorf("unexpected x-goog-api-key: %q", r.Header.Get("x-goog-api-key"))
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: interaction.created\ndata: {\"type\":\"interaction.created\",\"interaction\":{\"id\":\"int_mvc_sse\",\"model\":\"gemini-3.8-flash\"}}\n\n")
			_, _ = io.WriteString(w, "event: step.delta\ndata: {\"type\":\"step.delta\",\"delta\":{\"type\":\"text\",\"text\":\"MVC SSE ready\"}}\n\n")
			_, _ = io.WriteString(w, "event: interaction.completed\ndata: {\"type\":\"interaction.completed\",\"interaction\":{\"id\":\"int_mvc_sse\",\"usage\":{\"input_tokens\":6,\"output_tokens\":4,\"total_tokens\":10}}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"int_mvc_sync","model":"gemini-3.8-flash","output":{"steps":[{"type":"model_output","content":[{"type":"text","text":"MVC Gemini response"}]}]},"usage":{"input_tokens":8,"output_tokens":5,"total_tokens":13}}`)
	}))
	defer geminiMock.Close()

	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("AI_DEFAULT_PROVIDER", "gemini")
	cfg.Set("GEMINI_API_KEY", secretKey)
	cfg.Set("GEMINI_BASE_URL", geminiMock.URL)
	cfg.Set("AI_MAX_REQUESTS", "10")
	cfg.Set("AI_MAX_TOTAL_TOKENS", "500")

	// Verify GEMINI_API_KEY is automatically redacted in Config snapshots
	snapStr := fmt.Sprintf("%v", cfg.RedactedSnapshot())
	if strings.Contains(snapStr, secretKey) {
		t.Fatalf("GEMINI_API_KEY leaked in RedactedSnapshot: %s", snapStr)
	}

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())

	app.MountAIRoutes("/api/ai")
	app.Router.Get("/csrf", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(security.CSRFTokenFromContext(r.Context())))
	})

	// 2. Execute reusable MVC operation ("ai.generate")
	opOut, err := app.ExecuteOperation(context.Background(), "ai.generate", map[string]any{
		"prompt": "Check deployment readiness",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(ai.generate): %v", err)
	}
	aiResp, ok := opOut.(*ai.Response)
	if !ok || aiResp.Text != "MVC Gemini response" || aiResp.Model != ai.DefaultGeminiModel {
		t.Fatalf("unexpected operation response: %#v", opOut)
	}

	// 3. Test HTTP SSE streaming route (/api/ai/stream) with MVC CSRF protection
	csrfRec := httptest.NewRecorder()
	app.Router.ServeHTTP(csrfRec, httptest.NewRequest(http.MethodGet, "/csrf", nil))
	csrfToken := csrfRec.Body.String()

	reqBody := bytes.NewBufferString(`{"prompt":"Stream status"}`)
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ai/stream", reqBody)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-CSRF-Token", csrfToken)
	for _, ck := range csrfRec.Result().Cookies() {
		httpReq.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/stream status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"MVC SSE ready"`) || !strings.Contains(rec.Body.String(), "event: done\ndata: [DONE]") {
		t.Fatalf("unexpected SSE body:\n%s", rec.Body.String())
	}

	// 4. Test /api/ai/budget & Metrics counters
	bRec := httptest.NewRecorder()
	app.Router.ServeHTTP(bRec, httptest.NewRequest(http.MethodGet, "/api/ai/budget", nil))
	if bRec.Code != http.StatusOK {
		t.Fatalf("GET /api/ai/budget status = %d", bRec.Code)
	}
	var bPayload struct {
		Providers []string          `json:"providers"`
		Budget    ai.BudgetSnapshot `json:"budget"`
	}
	if err := json.Unmarshal(bRec.Body.Bytes(), &bPayload); err != nil {
		t.Fatalf("decode budget JSON: %v", err)
	}
	if bPayload.Budget.RequestsUsed != 2 || bPayload.Budget.TotalTokensUsed != 23 {
		t.Fatalf("unexpected budget snapshot: %+v", bPayload)
	}
	if app.Metrics.Counter("rawgo_ai_requests_total").Value() != 2 || app.Metrics.Counter("rawgo_ai_tokens_total").Value() != 23 {
		t.Fatalf("unexpected observe metrics: reqs=%d tokens=%d",
			app.Metrics.Counter("rawgo_ai_requests_total").Value(),
			app.Metrics.Counter("rawgo_ai_tokens_total").Value())
	}
}

type AgentTicket struct {
	ID         string    `db:"id,primary" json:"id"`
	TenantID   string    `db:"tenant_id,rls,index" json:"tenant_id"`
	Customer   string    `db:"customer,index" json:"customer"`
	Status     string    `db:"status,index" json:"status"`
	RefundUSD  float64   `db:"refund_usd" json:"refund_usd"`
	Resolution string    `db:"resolution" json:"resolution"`
	InternalKey string   `db:"internal_key,hidden" json:"internal_key,omitempty"`
	CreatedAt  time.Time `db:"created_at" json:"created_at"`
	UpdatedAt  time.Time `db:"updated_at" json:"updated_at"`
}

func (AgentTicket) TableName() string { return "agent_tickets" }

type AgentKBArticle struct {
	ID        string    `db:"id,primary" json:"id"`
	TenantID  string    `db:"tenant_id,rls,index" json:"tenant_id"`
	Title     string    `db:"title" json:"title"`
	Body      string    `db:"body" json:"body"`
	Category  string    `db:"category,index" json:"category"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

func (AgentKBArticle) TableName() string { return "agent_kb_articles" }

func (a AgentKBArticle) SearchDocumentID() string { return a.ID }
func (a AgentKBArticle) SearchFields() map[string]string {
	return map[string]string{"title": a.Title, "body": a.Body, "category": a.Category}
}
func (a AgentKBArticle) VectorText() string { return a.Title + "\n" + a.Body }
func (a AgentKBArticle) VectorMetadata() map[string]string {
	return map[string]string{"title": a.Title, "category": a.Category}
}

func TestMVCAutonomousAIAgentWorkflowsCheckpointedMemoryEloquentRAGGraphQLToolsApprovalGatesAndWSLiveStreaming(t *testing.T) {
	ctx := context.Background()
	tenantAlpha := store.WithTenant(ctx, "tenant-alpha")
	tenantBeta := store.WithTenant(ctx, "tenant-beta")

	agentProv := ai.NewDeterministicProvider("workflow-llm")
	agentProv.Responder = func(ctx context.Context, req *ai.Request) (*ai.Response, error) {
		steps := req.EffectiveSteps()
		var hasRAG, hasEloquentQuery, hasGraphQLQuery, hasEloquentUpdate bool
		for _, s := range steps {
			if s.Type == ai.StepFunctionResult && s.FunctionResult != nil {
				switch s.FunctionResult.Name {
				case "rag_hybrid_search":
					hasRAG = true
				case "eloquent_agent_tickets_query":
					hasEloquentQuery = true
				case "graphql_query":
					hasGraphQLQuery = true
				case "eloquent_agent_tickets_update":
					hasEloquentUpdate = true
				}
			}
		}

		if !hasRAG {
			return &ai.Response{
				ID:                "wf_turn_1",
				Provider:          "workflow-llm",
				Model:             ai.DefaultGeminiModel,
				Thoughts:          []string{"Searching the hybrid RAG knowledge base for SLA refund policy."},
				ThoughtSignatures: []string{"sig_wf_1"},
				ToolCalls: []ai.ToolCall{{
					ID:        "call_rag_1",
					Name:      "rag_hybrid_search",
					Arguments: json.RawMessage(`{"query":"SLA outage refund policy","top_k":3}`),
				}},
				Usage: ai.Usage{InputTokens: 25, OutputTokens: 15, ThoughtTokens: 10, TotalTokens: 50},
			}, nil
		}
		if !hasEloquentQuery {
			return &ai.Response{
				ID:                "wf_turn_2",
				Provider:          "workflow-llm",
				Model:             ai.DefaultGeminiModel,
				Thoughts:          []string{"Querying Eloquent agent_tickets table for open tickets."},
				ThoughtSignatures: []string{"sig_wf_2"},
				ToolCalls: []ai.ToolCall{{
					ID:        "call_eloq_q1",
					Name:      "eloquent_agent_tickets_query",
					Arguments: json.RawMessage(`{"where":{"status":"open"},"limit":5}`),
				}},
				Usage: ai.Usage{InputTokens: 30, OutputTokens: 15, ThoughtTokens: 10, TotalTokens: 55},
			}, nil
		}
		if !hasGraphQLQuery {
			return &ai.Response{
				ID:                "wf_turn_3",
				Provider:          "workflow-llm",
				Model:             ai.DefaultGeminiModel,
				Thoughts:          []string{"Verifying ticket tkt-101 via GraphQL query."},
				ThoughtSignatures: []string{"sig_wf_3"},
				ToolCalls: []ai.ToolCall{{
					ID:        "call_gql_1",
					Name:      "graphql_query",
					Arguments: json.RawMessage(`{"query":"query { agentTicket(id: \"tkt-101\") { id customer status } }"}`),
				}},
				Usage: ai.Usage{InputTokens: 35, OutputTokens: 15, ThoughtTokens: 10, TotalTokens: 60},
			}, nil
		}
		if !hasEloquentUpdate {
			return &ai.Response{
				ID:                "wf_turn_4",
				Provider:          "workflow-llm",
				Model:             ai.DefaultGeminiModel,
				Thoughts:          []string{"Proposing $150 SLA credit update on ticket tkt-101 (requires human approval gate)."},
				ThoughtSignatures: []string{"sig_wf_4"},
				ToolCalls: []ai.ToolCall{{
					ID:        "call_eloq_upd1",
					Name:      "eloquent_agent_tickets_update",
					Arguments: json.RawMessage(`{"id":"tkt-101","attributes":{"status":"resolved","refund_usd":150,"resolution":"Approved $150 SLA credit per KB policy"}}`),
				}},
				Usage: ai.Usage{InputTokens: 40, OutputTokens: 20, ThoughtTokens: 12, TotalTokens: 72},
			}, nil
		}
		return &ai.Response{
			ID:                "wf_turn_5",
			Provider:          "workflow-llm",
			Model:             ai.DefaultGeminiModel,
			Thoughts:          []string{"Ticket tkt-101 has been updated; producing final summary."},
			ThoughtSignatures: []string{"sig_wf_5"},
			Text:              "Ticket tkt-101 resolved with $150 SLA credit following human supervisor approval.",
			Usage:             ai.Usage{InputTokens: 45, OutputTokens: 25, ThoughtTokens: 8, TotalTokens: 78},
		}, nil
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
		AIConfig: &ai.ClientConfig{
			DefaultProvider: "workflow-llm",
			Providers:       []ai.Provider{agentProv},
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	if err := mvc.AutoMigrate[AgentTicket](ctx, app); err != nil {
		t.Fatalf("AutoMigrate AgentTicket: %v", err)
	}
	if err := mvc.AutoMigrate[AgentKBArticle](ctx, app); err != nil {
		t.Fatalf("AutoMigrate AgentKBArticle: %v", err)
	}
	if obj := mvc.RegisterGraphQLModel[AgentTicket](app, mvc.GraphQLModelConfig[AgentTicket]{
		Singular: "agentTicket",
		Plural:   "agentTickets",
	}); obj == nil {
		t.Fatal("RegisterGraphQLModel AgentTicket returned nil")
	}
	unsubRAG := mvc.ObserveHybridRAG[AgentKBArticle](app)
	defer unsubRAG()

	// Seed KB article and ticket under tenant-alpha
	kb := AgentKBArticle{
		ID:       "kb-sla-1",
		Title:    "Enterprise SLA Outage Refund Policy",
		Body:     "Enterprise customers experiencing an SLA outage qualify for a $150 SLA credit.",
		Category: "billing",
	}
	if err := mvc.Model[AgentKBArticle](app).Create(tenantAlpha, &kb); err != nil {
		t.Fatalf("Create KB: %v", err)
	}
	ticket := AgentTicket{
		ID:          "tkt-101",
		Customer:    "Acme Corp",
		Status:      "open",
		RefundUSD:   0,
		InternalKey: "super-secret-internal-key",
	}
	if err := mvc.Model[AgentTicket](app).Create(tenantAlpha, &ticket); err != nil {
		t.Fatalf("Create Ticket: %v", err)
	}

	// Build tool registry with automatic Eloquent, Hybrid RAG, and GraphQL tools
	tools := ai.NewToolRegistry()
	if err := mvc.BindEloquentAgentTools[AgentTicket](app, tools,
		mvc.WithEloquentMutationApprovalGate(true, "Ticket mutations require human supervisor approval"),
	); err != nil {
		t.Fatalf("BindEloquentAgentTools: %v", err)
	}
	if err := app.BindRAGAgentTools(tools); err != nil {
		t.Fatalf("BindRAGAgentTools: %v", err)
	}
	if err := app.BindGraphQLAgentTools(tools, true, true); err != nil {
		t.Fatalf("BindGraphQLAgentTools: %v", err)
	}

	// Build multi-step AgentGraph
	graph := ai.NewAgentGraph("autonomous-triage-agent").
		SetDescription("Multi-step Eloquent + RAG + GraphQL support agent with approval gate").
		SetDefaults("workflow-llm", ai.DefaultGeminiModel, "You resolve customer tickets using RAG, Eloquent, and GraphQL.").
		SetTools(tools)

	graph.AddNode(ai.AgentNode{
		ID:   "intake_context",
		Kind: ai.NodeKindCustom,
		Handler: func(ctx context.Context, state *ai.AgentRunState, emit func(ai.AgentTraceEvent)) (string, error) {
			state.Memory["workflow_stage"] = "triaging"
			return "autonomous_reasoning", nil
		},
	})
	graph.AddNode(ai.AgentNode{
		ID:             "autonomous_reasoning",
		Kind:           ai.NodeKindLLM,
		StoreOutputKey: "resolution_note",
	})
	graph.AddNode(ai.AgentNode{
		ID:   "post_resolution_hook",
		Kind: ai.NodeKindCustom,
		Handler: func(ctx context.Context, state *ai.AgentRunState, emit func(ai.AgentTraceEvent)) (string, error) {
			state.Memory["workflow_stage"] = "completed"
			return ai.AgentEndNode, nil
		},
	})
	graph.AddEdge("intake_context", "autonomous_reasoning")
	graph.AddEdge("autonomous_reasoning", "post_resolution_hook")

	app.Agents.RegisterGraph(graph)

	// Start UnifiedServer so we can connect a real /ws/live WebSocket client as well as TCP/UDP clients
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer app.UnifiedServer.Shutdown(ctx)
	addr := app.UnifiedServer.Addr()

	// Connect a WebSocket client to /ws/live and subscribe to traces
	wsLiveURL := fmt.Sprintf("ws://%s/ws/live", addr)
	liveConn, err := realtime.DialWebSocket(ctx, wsLiveURL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket(/ws/live): %v", err)
	}
	defer liveConn.Close()

	// Subscribe to agent traces over /ws/live
	if err := liveConn.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "sub_1",
		AckID:   "sub_1",
		Type:    "agent_subscribe",
		Payload: map[string]any{
			"run_id":   "run_tkt_101",
			"graph_id": "autonomous-triage-agent",
		},
	}); err != nil {
		t.Fatalf("WriteJSON agent_subscribe: %v", err)
	}

	var wsMu sync.Mutex
	var wsStreamFrames int
	var wsTraceEvents int
	var wsApprovalEvents int
	wsDone := make(chan struct{})
	go func() {
		defer close(wsDone)
		for {
			var env map[string]any
			if err := liveConn.ReadJSON(&env); err != nil {
				return
			}
			tStr, _ := env["type"].(string)
			wsMu.Lock()
			switch tStr {
			case "stream":
				wsStreamFrames++
			case "event":
				wsTraceEvents++
				if pm, ok := env["payload"].(map[string]any); ok {
					if pm["type"] == "approval.required" {
						wsApprovalEvents++
					}
				}
			}
			wsMu.Unlock()
		}
	}()

	// 1. Enqueue the agent workflow onto app.Queue ("ai.agent.run")
	initState, job, err := app.Agents.EnqueueRun(tenantAlpha, ai.AgentRunRequest{
		RunID:         "run_tkt_101",
		GraphID:       "autonomous-triage-agent",
		Prompt:        "Resolve open ticket tkt-101 using the SLA outage refund policy.",
		InitialMemory: map[string]any{"requested_by": "ops-bot"},
	})
	if err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}
	if initState.Status != ai.AgentStatusPending || job.Type != mvc.QueueJobAgentRun {
		t.Fatalf("unexpected EnqueueRun state=%+v job=%+v", initState, job)
	}

	// Process the queued agent run job on app.Queue; it should run RAG + Eloquent query + GraphQL query and pause at the Eloquent update approval gate!
	processed, err := app.Queue.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("Queue.ProcessNext(ai.agent.run): processed=%v err=%v", processed, err)
	}

	pausedState, err := app.Agents.LoadRunState(tenantAlpha, "run_tkt_101")
	if err != nil {
		t.Fatalf("LoadRunState(paused): %v", err)
	}
	if pausedState.Status != ai.AgentStatusWaitingApproval || len(pausedState.PendingApprovals) != 1 {
		t.Fatalf("expected waiting_approval with 1 pending approval, got status=%s approvals=%+v",
			pausedState.Status, pausedState.PendingApprovals)
	}
	approvalID := pausedState.PendingApprovals[0].ApprovalID

	// Verify ticket tkt-101 has NOT been updated in store.DB before human approval
	unchangedTkt, err := mvc.Model[AgentTicket](app).Find(tenantAlpha, "tkt-101")
	if err != nil || unchangedTkt.Status != "open" || unchangedTkt.RefundUSD != 0 {
		t.Fatalf("ticket must remain unmodified before approval, got %+v (err=%v)", unchangedTkt, err)
	}

	// Verify tenant-beta is blocked from loading tenant-alpha's checkpointed run state
	if _, err := app.Agents.LoadRunState(tenantBeta, "run_tkt_101"); !errors.Is(err, store.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when tenant-beta loads tenant-alpha run, got %v", err)
	}

	// 2. Enqueue human-in-the-loop approval onto app.Queue ("ai.agent.resume") and process it
	resumeJob, err := app.Agents.EnqueueApproval(tenantAlpha, ai.ApprovalDecision{
		RunID:      "run_tkt_101",
		ApprovalID: approvalID,
		Approved:   true,
		Reviewer:   "supervisor@acme.example",
		Comment:    "Approved $150 SLA credit",
	})
	if err != nil || resumeJob.Type != mvc.QueueJobAgentResume {
		t.Fatalf("EnqueueApproval: job=%+v err=%v", resumeJob, err)
	}
	processed, err = app.Queue.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("Queue.ProcessNext(ai.agent.resume): processed=%v err=%v", processed, err)
	}

	// 3. Verify final completed state, updated Eloquent record, and durable checkpoints in store.DB
	completedState, err := app.Agents.LoadRunState(tenantAlpha, "run_tkt_101")
	if err != nil {
		t.Fatalf("LoadRunState(completed): %v", err)
	}
	if completedState.Status != ai.AgentStatusCompleted {
		t.Fatalf("completedState.Status = %q, want completed (error=%s)", completedState.Status, completedState.Error)
	}
	if completedState.Memory["workflow_stage"] != "completed" {
		t.Fatalf("expected workflow_stage=completed in checkpointed memory, got %+v", completedState.Memory)
	}

	resolvedTkt, err := mvc.Model[AgentTicket](app).Find(tenantAlpha, "tkt-101")
	if err != nil || resolvedTkt.Status != "resolved" || resolvedTkt.RefundUSD != 150 {
		t.Fatalf("expected ticket tkt-101 to be updated to resolved/$150 after approval, got %+v (err=%v)", resolvedTkt, err)
	}

	checkpoints, err := app.Agents.ListCheckpoints(tenantAlpha, "run_tkt_101")
	if err != nil || len(checkpoints) < 6 {
		t.Fatalf("expected >=6 durable checkpoints in store.DB, got len=%d err=%v", len(checkpoints), err)
	}

	// 4. Verify live streaming thought/tool traces arrived over /ws/live
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		wsMu.Lock()
		sf, te, ae := wsStreamFrames, wsTraceEvents, wsApprovalEvents
		wsMu.Unlock()
		if sf >= 4 && te >= 6 && ae >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	wsMu.Lock()
	sf, te, ae := wsStreamFrames, wsTraceEvents, wsApprovalEvents
	wsMu.Unlock()
	if sf < 4 || te < 6 || ae < 1 {
		t.Fatalf("expected live /ws/live stream frames>=4, trace events>=6, approval events>=1; got stream=%d trace=%d approval=%d",
			sf, te, ae)
	}

	// 5. Verify TCP Envelope v1 and UDP Envelope v1 AI.AGENT.STATE on UnifiedServer
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer tcpClient.Close()

	var tcpRes map[string]any
	if _, err := tcpClient.CallJSON(ctx, "AI.AGENT.STATE", map[string]any{
		"run_id":    "run_tkt_101",
		"tenant_id": "tenant-alpha",
	}, &tcpRes); err != nil {
		t.Fatalf("TCP AI.AGENT.STATE failed: %v", err)
	}
	tcpJSON, _ := json.Marshal(tcpRes)
	if !strings.Contains(string(tcpJSON), `"completed"`) {
		t.Fatalf("unexpected TCP AI.AGENT.STATE payload: %s", string(tcpJSON))
	}

	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer udpClient.Close()

	var udpRes map[string]any
	if _, err := udpClient.CallJSON(ctx, "AI.AGENT.STATE", map[string]any{
		"run_id":    "run_tkt_101",
		"tenant_id": "tenant-alpha",
	}, &udpRes); err != nil {
		t.Fatalf("UDP AI.AGENT.STATE failed: %v", err)
	}
	udpJSON, _ := json.Marshal(udpRes)
	if !strings.Contains(string(udpJSON), `"completed"`) {
		t.Fatalf("unexpected UDP AI.AGENT.STATE payload: %s", string(udpJSON))
	}
}

