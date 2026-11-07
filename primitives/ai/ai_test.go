package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rawgo.local/primitives/ai"
)

type IncidentReport struct {
	Service    string   `json:"service" ai:"description=Affected service slug,required"`
	Severity   string   `json:"severity" ai:"enum=sev1|sev2|sev3,required"`
	ActionPlan []string `json:"action_plan" ai:"description=Ordered remediation steps"`
	Note       string   `json:"note,omitempty"`
}

func TestValidateGeminiModel_RejectsLegacyAndDefaultsTo38Flash(t *testing.T) {
	got, err := ai.ValidateGeminiModel("")
	if err != nil || got != ai.DefaultGeminiModel {
		t.Fatalf("empty model got (%q, %v), want (%q, nil)", got, err, ai.DefaultGeminiModel)
	}
	for _, valid := range []string{ai.DefaultGeminiModel, ai.GeminiProModel, ai.GeminiFlashLiteModel} {
		if m, err := ai.ValidateGeminiModel(valid); err != nil || m != valid {
			t.Fatalf("ValidateGeminiModel(%q) = (%q, %v)", valid, m, err)
		}
	}
	for _, retired := range []string{"gemini-2.5-flash", "gemini-2.5-pro", "gemini-2.0-flash", "gemini-1.5-pro", "gemini-pro"} {
		_, err := ai.ValidateGeminiModel(retired)
		if !errors.Is(err, ai.ErrDeprecatedModel) {
			t.Fatalf("ValidateGeminiModel(%q) err = %v, want ErrDeprecatedModel", retired, err)
		}
	}
}

func TestConfigRedactionAndSecretScrubbing(t *testing.T) {
	secret := "AIzaSySuperSecretKeyValue9999"
	gCfg := ai.GeminiConfig{APIKey: secret, BaseURL: "https://example.test", DefaultModel: ai.DefaultGeminiModel}
	oCfg := ai.OpenAIConfig{APIKey: "sk-proj-secret123456", BaseURL: "https://example.test"}
	aCfg := ai.AnthropicConfig{APIKey: "sk-ant-secret123456", BaseURL: "https://example.test"}

	for _, rendered := range []string{
		fmt.Sprintf("%v", gCfg),
		fmt.Sprintf("%#v", gCfg),
		fmt.Sprintf("%v", oCfg),
		fmt.Sprintf("%v", aCfg),
	} {
		if strings.Contains(rendered, secret) || strings.Contains(rendered, "sk-proj-") || strings.Contains(rendered, "sk-ant-") {
			t.Fatalf("secret leaked in config formatting: %s", rendered)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"Quota exceeded for key %s"}}`, secret)
	}))
	defer srv.Close()

	client, err := ai.NewClient(ai.ClientConfig{
		Providers: []ai.Provider{
			ai.NewGeminiProvider(ai.GeminiConfig{
				APIKey:  secret,
				BaseURL: srv.URL,
			}),
		},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.Generate(context.Background(), &ai.Request{Prompt: "ping"})
	if !errors.Is(err, ai.ErrRateLimited) || !ai.IsRetryable(err) {
		t.Fatalf("expected retryable ErrRateLimited, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("secret leaked in APIError: %v", err)
	}
	var apiErr *ai.APIError
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != 3*time.Second {
		t.Fatalf("expected RetryAfter=3s, got %+v", apiErr)
	}
}

func TestGeminiInteractions_StructuredOutput_ToolLoopWithThoughtSignatures_AndEmbeddings(t *testing.T) {
	const testKey = "AIzaTestKey_NoLeak_778899"
	var toolTurnCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-goog-api-key"); got != testKey {
			t.Errorf("x-goog-api-key = %q, want %q", got, testKey)
		}
		if strings.Contains(r.URL.RawQuery, testKey) {
			t.Errorf("API key must not appear in URL query: %s", r.URL.RawQuery)
		}

		if strings.HasSuffix(r.URL.Path, ":embedContent") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"embedding":{"values":[0.25,0.5,0.75]}}`)
			return
		}

		if r.URL.Path != "/v1beta/interactions" {
			http.NotFound(w, r)
			return
		}
		if rev := r.Header.Get("Api-Revision"); rev != "2026-05-20" {
			t.Errorf("Api-Revision = %q, want 2026-05-20", rev)
		}

		bodyBytes, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(bodyBytes, &payload); err != nil {
			t.Fatalf("decode request JSON: %v", err)
		}
		if payload["model"] != ai.DefaultGeminiModel {
			t.Errorf("model = %v, want %s", payload["model"], ai.DefaultGeminiModel)
		}

		// Structured JSON Schema branch
		if rf, ok := payload["response_format"].(map[string]any); ok {
			if rf["type"] != "text" || rf["mime_type"] != "application/json" || rf["schema"] == nil {
				t.Errorf("invalid May 2026 response_format contract: %#v", rf)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "int_struct_1",
				"model": "gemini-3.8-flash",
				"finish_reason": "STOP",
				"output": {
					"steps": [
						{"type": "model_output", "content": [{"type": "text", "text": "{\"service\":\"auth-gateway\",\"severity\":\"sev2\",\"action_plan\":[\"rotate keys\",\"verify audit\"]}"}]}
					]
				},
				"usage": {"input_tokens": 22, "output_tokens": 18, "total_tokens": 40}
			}`)
			return
		}

		// Multi-turn tool loop branch
		turn := toolTurnCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if turn == 1 {
			_, _ = io.WriteString(w, `{
				"id": "int_tool_1",
				"model": "gemini-3.8-flash",
				"output": {
					"steps": [
						{"type": "thought", "summary": "Checking cluster health first.", "signature": "sig_opaque_gemini_turn_1"},
						{"type": "function_call", "id": "call_health_1", "name": "lookup_cluster_status", "args": {"region": "us-east"}}
					]
				},
				"usage": {"input_tokens": 15, "output_tokens": 12, "thought_tokens": 5, "total_tokens": 32}
			}`)
			return
		}

		// Turn 2: verify thought signature and function_result were preserved on wire!
		rawBodyStr := string(bodyBytes)
		if !strings.Contains(rawBodyStr, `"signature":"sig_opaque_gemini_turn_1"`) {
			t.Errorf("expected preserved thought signature in turn 2 wire body: %s", rawBodyStr)
		}
		if !strings.Contains(rawBodyStr, `"type":"function_result"`) || !strings.Contains(rawBodyStr, `"healthy"`) {
			t.Errorf("expected function_result in turn 2 wire body: %s", rawBodyStr)
		}
		_, _ = io.WriteString(w, `{
			"id": "int_tool_2",
			"model": "gemini-3.8-flash",
			"finish_reason": "STOP",
			"output": {
				"steps": [
					{"type": "model_output", "content": [{"type": "text", "text": "Cluster us-east is healthy (99.99% uptime)."}]}
				]
			},
			"usage": {"input_tokens": 30, "output_tokens": 14, "total_tokens": 44}
		}`)
	}))
	defer srv.Close()

	budget := ai.NewBudgetTracker(ai.BudgetConfig{MaxRequests: 10, MaxTotalTokens: 1000})
	var telemetryEvents int
	client, err := ai.NewClient(ai.ClientConfig{
		DefaultProvider: "gemini",
		Budget:          budget,
		Providers: []ai.Provider{
			ai.NewGeminiProvider(ai.GeminiConfig{
				APIKey:  testKey,
				BaseURL: srv.URL,
			}),
		},
		OnInteraction: func(ev ai.InteractionTelemetry) {
			telemetryEvents++
		},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// 1. Structured output test
	report, _, err := ai.GenerateStructured[IncidentReport](context.Background(), client, &ai.Request{
		Prompt:        "Classify auth gateway alert",
		ThinkingLevel: "low",
	})
	if err != nil {
		t.Fatalf("GenerateStructured: %v", err)
	}
	if report.Service != "auth-gateway" || report.Severity != "sev2" || len(report.ActionPlan) != 2 {
		t.Fatalf("unexpected structured report: %+v", report)
	}

	// 2. Multi-turn tool loop test (plus panic recovery on a second tool)
	reg := ai.NewToolRegistry()
	reg.Register(ai.ToolSpec{
		Name:        "lookup_cluster_status",
		Description: "Looks up regional cluster status",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"region": map[string]any{"type": "string"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		return map[string]any{"status": "healthy", "uptime": "99.99%"}, nil
	})

	finalResp, err := ai.RunToolLoop(context.Background(), client, &ai.Request{
		Prompt: "Check us-east cluster health",
	}, reg, ai.ToolLoopOptions{MaxTurns: 4, PerToolTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}
	if !strings.Contains(finalResp.Text, "healthy") {
		t.Fatalf("unexpected finalResp.Text = %q", finalResp.Text)
	}
	if finalResp.Usage.TotalTokens != 76 {
		t.Fatalf("cumulative tool loop TotalTokens = %d, want 76", finalResp.Usage.TotalTokens)
	}

	// 3. Embeddings test (gemini-embedding-2)
	embResp, err := client.Embed(context.Background(), &ai.EmbedRequest{
		Inputs:               []string{"passkey authentication", "bm25 search"},
		TaskType:             "RETRIEVAL_DOCUMENT",
		OutputDimensionality: 3,
	})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if embResp.Model != ai.DefaultGeminiEmbeddingModel || len(embResp.Embeddings) != 2 || len(embResp.Embeddings[0]) != 3 {
		t.Fatalf("unexpected EmbedResponse: %+v", embResp)
	}

	snap := budget.Snapshot()
	if snap.RequestsUsed != 4 || snap.TotalTokensUsed != 116 || telemetryEvents != 3 {
		t.Fatalf("unexpected budget/telemetry snapshot: %+v (telemetry=%d)", snap, telemetryEvents)
	}
}

func TestGeminiStreaming_FragmentedSSE_WriteSSEResponse_AndUncertainMidStreamDisconnect(t *testing.T) {
	mode := "complete"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			"event: interaction.created\ndata: {\"type\":\"interaction.created\",\"interaction\":{\"id\":\"int_stream_99\",\"model\":\"gemini-3.8-flash\"}}\n\n",
			"event: step.delta\ndata: {\"type\":\"step.delta\",\"delta\":{\"type\":\"thought_summary\",\"summary\":\"Planning...\"}}\n\n",
			"event: step.delta\ndata: {\"type\":\"step.de",
			"lta\",\"delta\":{\"type\":\"text\",\"text\":\"Hello \"}}\n\n",
		}
		for _, c := range chunks {
			_, _ = io.WriteString(w, c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		if mode == "disconnect" {
			// Close handler without sending interaction.completed!
			return
		}
		_, _ = io.WriteString(w, "event: step.delta\ndata: {\"type\":\"step.delta\",\"delta\":{\"type\":\"text\",\"text\":\"RawGo!\"}}\n\n")
		_, _ = io.WriteString(w, "event: interaction.completed\ndata: {\"type\":\"interaction.completed\",\"interaction\":{\"id\":\"int_stream_99\",\"usage\":{\"input_tokens\":10,\"output_tokens\":6,\"total_tokens\":16}}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	budget := ai.NewBudgetTracker(ai.BudgetConfig{MaxRequests: 5, MaxTotalTokens: 20})
	client, _ := ai.NewClient(ai.ClientConfig{
		Budget: budget,
		Providers: []ai.Provider{
			ai.NewGeminiProvider(ai.GeminiConfig{APIKey: "k-stream", BaseURL: srv.URL}),
		},
	})

	stream, err := client.Stream(context.Background(), &ai.Request{Prompt: "Stream greeting"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	rec := httptest.NewRecorder()
	if err := ai.WriteSSEResponse(rec, httptest.NewRequest(http.MethodGet, "/stream", nil), stream); err != nil {
		t.Fatalf("WriteSSEResponse: %v", err)
	}
	sseOut := rec.Body.String()
	if !strings.Contains(sseOut, `"Hello "`) || !strings.Contains(sseOut, `"RawGo!"`) || !strings.Contains(sseOut, "event: done\ndata: [DONE]") {
		t.Fatalf("unexpected SSE relay output:\n%s", sseOut)
	}
	if budget.Snapshot().TotalTokensUsed != 16 {
		t.Fatalf("expected metered stream to record 16 tokens, got %d", budget.Snapshot().TotalTokensUsed)
	}

	// Mid-stream disconnect must return ErrUncertainOutcome and IsRetryable == false!
	mode = "disconnect"
	stream2, err := client.Stream(context.Background(), &ai.Request{Prompt: "Stream disconnect"})
	if err != nil {
		t.Fatalf("Stream2: %v", err)
	}
	defer stream2.Close()
	var walkErr error
	for {
		_, err := stream2.Next()
		if err != nil {
			walkErr = err
			break
		}
	}
	if !errors.Is(walkErr, ai.ErrUncertainOutcome) {
		t.Fatalf("mid-stream disconnect err = %v, want ErrUncertainOutcome", walkErr)
	}
	if ai.IsRetryable(walkErr) {
		t.Fatalf("ErrUncertainOutcome must NEVER be marked retryable")
	}

	// Next call exceeds MaxTotalTokens (20) -> ErrBudgetExceeded? Wait: TotalTokensUsed is 16 < 20; let's record 5 tokens to cross 20.
	budget.RecordUsage(ai.Usage{TotalTokens: 5})
	if _, err := client.Generate(context.Background(), &ai.Request{Prompt: "over budget"}); !errors.Is(err, ai.ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}
}

func TestOpenAIAndAnthropicProviders_GenerateAndStream(t *testing.T) {
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-openai-test" {
			t.Errorf("unexpected OpenAI auth header: %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path == "/v1/embeddings" {
			_, _ = io.WriteString(w, `{"data":[{"embedding":[0.1,0.9]}],"usage":{"prompt_tokens":4,"total_tokens":4}}`)
			return
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"model\":\"gpt-5-mini\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"OpenAI stream ok\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"usage\":{\"input_tokens\":5,\"output_tokens\":3,\"total_tokens\":8}}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, `{"id":"resp_sync","model":"gpt-5-mini","output":[{"type":"message","content":[{"type":"output_text","text":"OpenAI sync ok"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`)
	}))
	defer openAISrv.Close()

	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "sk-ant-test" || r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Errorf("unexpected Anthropic headers: %v", r.Header)
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":7}}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Anthropic stream ok\"}}\n\n")
			_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":4}}\n\n")
			_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		_, _ = io.WriteString(w, `{"id":"msg_sync","model":"claude-sonnet-4-6","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"Reasoning","signature":"sig_ant_1"},{"type":"text","text":"Anthropic sync ok"}],"usage":{"input_tokens":7,"output_tokens":4}}`)
	}))
	defer anthropicSrv.Close()

	client, _ := ai.NewClient(ai.ClientConfig{
		DefaultProvider: "openai",
		Providers: []ai.Provider{
			ai.NewOpenAIProvider(ai.OpenAIConfig{APIKey: "sk-openai-test", BaseURL: openAISrv.URL}),
			ai.NewAnthropicProvider(ai.AnthropicConfig{APIKey: "sk-ant-test", BaseURL: anthropicSrv.URL}),
			ai.NewDeterministicProvider("mock"),
		},
	})

	// OpenAI sync + stream + embed
	oResp, err := client.Generate(context.Background(), &ai.Request{Provider: "openai", Prompt: "hi"})
	if err != nil || oResp.Text != "OpenAI sync ok" {
		t.Fatalf("OpenAI Generate = (%+v, %v)", oResp, err)
	}
	oStream, err := client.Stream(context.Background(), &ai.Request{Provider: "openai", Prompt: "hi"})
	if err != nil {
		t.Fatalf("OpenAI Stream: %v", err)
	}
	var oDelta strings.Builder
	for {
		ev, err := oStream.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("OpenAI Next: %v", err)
		}
		oDelta.WriteString(ev.Delta)
	}
	_ = oStream.Close()
	if oDelta.String() != "OpenAI stream ok" {
		t.Fatalf("OpenAI stream text = %q", oDelta.String())
	}
	oEmb, err := client.Embed(context.Background(), &ai.EmbedRequest{Provider: "openai", Inputs: []string{"vec"}})
	if err != nil || len(oEmb.Embeddings) != 1 {
		t.Fatalf("OpenAI Embed = (%+v, %v)", oEmb, err)
	}

	// Anthropic sync + stream
	aResp, err := client.Generate(context.Background(), &ai.Request{Provider: "anthropic", Prompt: "hi"})
	if err != nil || aResp.Text != "Anthropic sync ok" || len(aResp.ThoughtSignatures) != 1 {
		t.Fatalf("Anthropic Generate = (%+v, %v)", aResp, err)
	}
	aStream, err := client.Stream(context.Background(), &ai.Request{Provider: "anthropic", Prompt: "hi"})
	if err != nil {
		t.Fatalf("Anthropic Stream: %v", err)
	}
	var aDelta strings.Builder
	for {
		ev, err := aStream.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Anthropic Next: %v", err)
		}
		aDelta.WriteString(ev.Delta)
	}
	_ = aStream.Close()
	if aDelta.String() != "Anthropic stream ok" {
		t.Fatalf("Anthropic stream text = %q", aDelta.String())
	}

	// Deterministic mock provider + tool panic recovery + MaxTurns bound
	mEmb, err := client.Embed(context.Background(), &ai.EmbedRequest{Provider: "mock", Inputs: []string{"alpha", "beta"}, OutputDimensionality: 4})
	if err != nil || len(mEmb.Embeddings) != 2 || len(mEmb.Embeddings[0]) != 4 {
		t.Fatalf("Mock Embed = (%+v, %v)", mEmb, err)
	}

	loopProvider := ai.NewDeterministicProvider("looptest")
	loopProvider.Responder = func(ctx context.Context, req *ai.Request) (*ai.Response, error) {
		return &ai.Response{
			ID:        "loop_1",
			Provider:  "looptest",
			Model:     ai.DefaultGeminiModel,
			ToolCalls: []ai.ToolCall{{ID: "c1", Name: "panic_tool", Arguments: json.RawMessage(`{}`)}},
		}, nil
	}
	client.RegisterProvider(loopProvider)
	panicReg := ai.NewToolRegistry()
	panicReg.Register(ai.ToolSpec{Name: "panic_tool"}, func(ctx context.Context, args json.RawMessage) (any, error) {
		panic("boom inside tool handler")
	})
	_, err = ai.RunToolLoop(context.Background(), client, &ai.Request{Provider: "looptest", Prompt: "run"}, panicReg, ai.ToolLoopOptions{MaxTurns: 2})
	if !errors.Is(err, ai.ErrToolLoopMaxTurns) {
		t.Fatalf("expected panic recovery followed by ErrToolLoopMaxTurns, got %v", err)
	}
}

