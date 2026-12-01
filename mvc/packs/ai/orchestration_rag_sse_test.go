package ai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mcp"
)

type parallelAgentProvider struct {
	turns atomic.Int32
}

func (p *parallelAgentProvider) Name() string { return "parallel-agent" }

func (p *parallelAgentProvider) Generate(_ context.Context, req *rawai.Request) (*rawai.Response, error) {
	turn := p.turns.Add(1)
	if turn == 1 {
		return &rawai.Response{
			Provider: p.Name(),
			Model:    "agent-v1",
			ToolCalls: []rawai.ToolCall{
				{
					ID:        "tc_1",
					Name:      "ops.node_a",
					Arguments: json.RawMessage(`{"region":"us-east"}`),
				},
				{
					ID:        "tc_2",
					Name:      "ops.node_b",
					Arguments: json.RawMessage(`{"region":"eu-west"}`),
				},
				{
					ID:        "tc_3",
					Name:      "ai.rag.search",
					Arguments: json.RawMessage(`{"query":"ERR_RAFT_7712 quorum","top_k":2}`),
				},
			},
			Usage: rawai.Usage{InputTokens: 30, OutputTokens: 18, TotalTokens: 48},
		}, nil
	}
	var ragVerified bool
	for _, st := range req.Steps {
		if st.Type == rawai.StepFunctionResult && st.FunctionResult != nil {
			if strings.Contains(string(st.FunctionResult.Content), "doc-raft-7712") {
				ragVerified = true
			}
		}
	}
	ans := "SYNTHESIS_WITHOUT_RAG"
	if ragVerified {
		ans = "SYNTHESIS_COMPLETE_WITH_HYBRID_RAG_AND_PARALLEL_OPS"
	}
	return &rawai.Response{
		Provider:     p.Name(),
		Model:        "agent-v1",
		Text:         ans,
		FinishReason: "stop",
		Usage:        rawai.Usage{InputTokens: 64, OutputTokens: 22, TotalTokens: 86},
	}, nil
}

func (p *parallelAgentProvider) Stream(_ context.Context, _ *rawai.Request) (rawai.Stream, error) {
	return nil, rawai.ErrInvalidRequest
}

func (p *parallelAgentProvider) Embed(_ context.Context, _ *rawai.EmbedRequest) (*rawai.EmbedResponse, error) {
	return &rawai.EmbedResponse{Provider: p.Name()}, nil
}

func TestCapabilityScopedMCPHybridRAGAndStreamingAgentRunSSE(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	prov := &parallelAgentProvider{}
	pack := aipack.New(aipack.Options{
		AIConfig: &rawai.ClientConfig{
			DefaultProvider: prov.Name(),
			Providers:       []rawai.Provider{prov},
		},
		RequireMCPCapabilities: true,
		AllowedMCPOperations:   []string{"ops.node_a", "ops.node_b"},
		DefaultToolConcurrency: 4,
		MaxConcurrentRuns:      4,
	})

	cfg := config.New()
	cfg.Set("APP_SECRET", "ai-pack-capability-sse-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}

	var activeOps atomic.Int32
	var maxConcurrentOps atomic.Int32
	registerTimedOp := func(name string) {
		app.RegisterOperation(name, func(opCtx context.Context, _ *core.App, input map[string]any) (any, error) {
			cur := activeOps.Add(1)
			for {
				prev := maxConcurrentOps.Load()
				if cur <= prev || maxConcurrentOps.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer activeOps.Add(-1)
			select {
			case <-time.After(25 * time.Millisecond):
			case <-opCtx.Done():
				return nil, opCtx.Err()
			}
			return map[string]any{"op": name, "region": input["region"]}, nil
		})
	}
	registerTimedOp("ops.node_a")
	registerTimedOp("ops.node_b")
	app.RegisterOperation("ops.forbidden_secret", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return map[string]any{"leaked": true}, nil
	})

	httpSrv := httptest.NewServer(app.Handler())
	defer httpSrv.Close()

	// 1. Unauthenticated /_mcp request is rejected fail-closed when RequireMCPCapabilities=true.
	if _, err := mcp.DialHTTP(ctx, httpSrv.URL+"/_mcp", mcp.HTTPClientConfig{}); err == nil {
		t.Fatalf("expected unauthenticated MCP DialHTTP to fail when RequireMCPCapabilities=true")
	}

	// 2. Mint root capability token & attenuate worker token via Pack API.
	rootTok, _, err := pack.MintCapabilityToken(aipack.MintCapabilityRequest{
		Principal:    "orchestrator",
		AllowedTools: []string{"ai.rag.upsert", "ai.rag.search", "core.execute_operation"},
		MaxCalls:     10,
		TTLSeconds:   300,
	})
	if err != nil {
		t.Fatalf("MintCapabilityToken: %v", err)
	}
	childTok, childBearer, err := pack.AttenuateCapabilityToken(rootTok, mcp.CapabilityToken{
		Principal:     "rag-worker",
		ExpiresAtUnix: rootTok.ExpiresAtUnix - 60,
		AllowedTools:  []string{"ai.rag.upsert", "ai.rag.search", "core.execute_operation"},
		MaxCalls:      6,
	})
	if err != nil {
		t.Fatalf("AttenuateCapabilityToken: %v", err)
	}
	_ = childTok

	mcpCli, err := mcp.DialHTTP(ctx, httpSrv.URL+"/_mcp", mcp.HTTPClientConfig{
		BearerToken:       childBearer,
		DisablePushStream: true,
	})
	if err != nil {
		t.Fatalf("DialHTTP with attenuated capability token: %v", err)
	}
	defer mcpCli.Close()

	// 3. Index tenant-isolated documents via typed MCP tool ai.rag.upsert and verify hybrid RRF search.
	if _, err := mcp.CallTypedTool[aipack.RAGUpsertResult](ctx, mcpCli, "ai.rag.upsert", aipack.RAGUpsertRequest{
		ID:     "doc-raft-7712",
		Tenant: "acme",
		Text:   "Incident ERR_RAFT_7712 resolved via fenced leader lease quorum and WAL group commit",
	}); err != nil {
		t.Fatalf("MCP ai.rag.upsert acme failed: %v", err)
	}
	if _, err := mcp.CallTypedTool[aipack.RAGUpsertResult](ctx, mcpCli, "ai.rag.upsert", aipack.RAGUpsertRequest{
		ID:     "doc-other-tenant",
		Tenant: "globex",
		Text:   "Confidential Globex ERR_RAFT_7712 report",
	}); err != nil {
		t.Fatalf("MCP ai.rag.upsert globex failed: %v", err)
	}

	ragOut, err := mcp.CallTypedTool[aipack.RAGSearchResult](ctx, mcpCli, "ai.rag.search", aipack.RAGSearchRequest{
		Query:  "ERR_RAFT_7712 quorum",
		Tenant: "acme",
		TopK:   3,
	})
	if err != nil {
		t.Fatalf("MCP ai.rag.search failed: %v", err)
	}
	if ragOut.Count != 1 || ragOut.Hits[0].ID != "doc-raft-7712" {
		t.Fatalf("expected strict acme tenant hit doc-raft-7712, got %+v", ragOut)
	}

	// 4. Verify AllowedMCPOperations blocks unlisted core operations even with valid capability token!
	forbidRes, err := mcpCli.CallTool(ctx, "core.execute_operation", map[string]any{
		"operation": "ops.forbidden_secret",
	})
	if err != nil || !forbidRes.IsError {
		t.Fatalf("expected unlisted ops.forbidden_secret to fail closed, res=%+v err=%v", forbidRes, err)
	}
	allowRes, err := mcpCli.CallTool(ctx, "core.execute_operation", map[string]any{
		"operation": "ops.node_a",
		"input":     map[string]any{"region": "us-east"},
	})
	if err != nil || allowRes.IsError {
		t.Fatalf("expected allowlisted ops.node_a to succeed, res=%+v err=%v", allowRes, err)
	}

	// 5. Revoking rootTok immediately revokes childBearer over HTTP!
	pack.RevokeCapabilityToken(rootTok.TokenID)
	if _, err := mcpCli.CallTool(ctx, "ai.rag.search", map[string]any{"query": "raft"}); err == nil {
		t.Fatalf("expected revoked root lineage to block child MCP calls immediately")
	}

	// 6. Launch concurrent agent run via POST /_packs/ai/runs and stream/replay SSE via GET /_packs/ai/runs/:id/events!
	runPayload, _ := json.Marshal(aipack.AgentRunRequest{
		RunID:             "run-demo-1",
		Prompt:            "Diagnose ERR_RAFT_7712 across regions",
		AllowedOperations: []string{"ops.node_a", "ops.node_b"},
		IncludeRAGTool:    true,
		Tenant:            "acme",
	})
	startRec := httptest.NewRecorder()
	startReq := httptest.NewRequest(http.MethodPost, "/_packs/ai/runs", bytes.NewReader(runPayload))
	startReq.Header.Set("Content-Type", "application/json")
	requesttest.AddCSRF(t, app.CSRF, startReq)
	app.Handler().ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusAccepted {
		t.Fatalf("POST /_packs/ai/runs status=%d body=%s", startRec.Code, startRec.Body.String())
	}

	handle, ok := pack.GetAgentRun("run-demo-1")
	if !ok {
		t.Fatalf("expected GetAgentRun(run-demo-1) to exist")
	}
	finalSnap, err := handle.Wait(ctx)
	if err != nil || finalSnap.Status != "completed" || finalSnap.Text != "SYNTHESIS_COMPLETE_WITH_HYBRID_RAG_AND_PARALLEL_OPS" {
		t.Fatalf("unexpected agent run terminal status: %+v err=%v", finalSnap, err)
	}
	if peak := maxConcurrentOps.Load(); peak < 2 {
		t.Fatalf("expected parallel tool execution across ops.node_a & ops.node_b (peak >= 2), got %d", peak)
	}

	// Late subscriber connecting with Last-Event-ID=1 replays all missed tool/text/done SSE frames!
	sseRec := httptest.NewRecorder()
	sseReq := httptest.NewRequest(http.MethodGet, "/_packs/ai/runs/run-demo-1/events", nil)
	sseReq.Header.Set("Last-Event-ID", "1")
	app.Handler().ServeHTTP(sseRec, sseReq)
	if sseRec.Code != http.StatusOK {
		t.Fatalf("GET /_packs/ai/runs/run-demo-1/events status=%d", sseRec.Code)
	}
	bodyStr := sseRec.Body.String()
	if !strings.Contains(bodyStr, "SYNTHESIS_COMPLETE_WITH_HYBRID_RAG_AND_PARALLEL_OPS") ||
		!strings.Contains(bodyStr, "event: text.delta") ||
		!strings.Contains(bodyStr, "data: [DONE]") {
		t.Fatalf("expected replayed SSE stream to include final synthesis delta & [DONE], got body:\n%s", bodyStr)
	}
	if strings.Contains(bodyStr, "id: 1\n") {
		t.Fatalf("expected Last-Event-ID=1 to skip seq 1, got body:\n%s", bodyStr)
	}

	// 7. Deterministic Shutdown drains all background resources without goroutine leaks.
	_ = mcpCli.Close()
	httpSrv.Close()
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}
	time.Sleep(25 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > baseGoroutines+6 {
		t.Fatalf("goroutine leak check: before=%d after=%d", baseGoroutines, after)
	}
}
