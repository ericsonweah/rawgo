package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ai"
)

type aiInspectStructuredProbe struct {
	Component string   `json:"component" ai:"description=Subsystem name,required"`
	Status    string   `json:"status" ai:"enum=PASS|FAIL,required"`
	Checks    []string `json:"checks"`
}

func cmdAIInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ai-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run deterministic rawgo-ai schema, concurrent tool-batch, SSE fanout hub, and model-validation self-test")
	modelFlag := fs.String("model", ai.DefaultGeminiModel, "Validate a Gemini model identifier")
	asJSON := fs.Bool("json", true, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	validModel, err := ai.ValidateGeminiModel(*modelFlag)
	if err != nil {
		fmt.Fprintf(stderr, "ai-inspect model validation FAILED: %v\n", err)
		return 1
	}

	if !*selfTest {
		payload := map[string]any{
			"validated_gemini_model": validModel,
			"default_gemini_model":   ai.DefaultGeminiModel,
			"gemini_pro_model":       ai.GeminiProModel,
			"gemini_embedding_model": ai.DefaultGeminiEmbeddingModel,
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(payload)
			return 0
		}
		fmt.Fprintf(stdout, "ai-inspect OK: model=%s default=%s\n", validModel, ai.DefaultGeminiModel)
		return 0
	}

	// 1. Verify retired model rejection.
	if _, err := ai.ValidateGeminiModel("gemini-2.5-flash"); !errors.Is(err, ai.ErrDeprecatedModel) {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED: expected ErrDeprecatedModel for gemini-2.5-flash, got %v\n", err)
		return 1
	}

	schema, err := ai.SchemaFor[aiInspectStructuredProbe]()
	if err != nil || schema["type"] != "object" {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED SchemaFor: %v\n", err)
		return 1
	}

	budget := ai.NewBudgetTracker(ai.BudgetConfig{MaxRequests: 10, MaxTotalTokens: 10000})
	mock := ai.NewDeterministicProvider("mock")
	client, err := ai.NewClient(ai.ClientConfig{
		DefaultProvider: "mock",
		Budget:          budget,
		Providers:       []ai.Provider{mock},
	})
	if err != nil {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED NewClient: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := client.Generate(ctx, &ai.Request{Prompt: "verify rawgo-ai"})
	if err != nil || resp.Text == "" {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED Generate: %v\n", err)
		return 1
	}

	// 2. Verify concurrent ExecuteBatch order preservation & deadline-reserve budgeting.
	reg := ai.NewToolRegistry()
	reg.Register(ai.ToolSpec{Name: "probe"}, func(_ context.Context, raw json.RawMessage) (any, error) {
		return map[string]any{"echo": string(raw)}, nil
	})
	batchSteps := reg.ExecuteBatch(ctx, []ai.ToolCall{
		{ID: "c1", Name: "probe", Arguments: json.RawMessage(`{"idx":1}`)},
		{ID: "c2", Name: "probe", Arguments: json.RawMessage(`{"idx":2}`)},
	}, ai.BatchToolOptions{MaxConcurrency: 2, DeadlineReserve: 10 * time.Millisecond})
	if len(batchSteps) != 2 ||
		batchSteps[0].FunctionResult == nil || batchSteps[0].FunctionResult.CallID != "c1" ||
		batchSteps[1].FunctionResult == nil || batchSteps[1].FunctionResult.CallID != "c2" {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED ExecuteBatch: %+v\n", batchSteps)
		return 1
	}

	// 3. Verify StreamBroadcastHub PumpStream + Last-Event-ID SSE replay.
	stream, err := client.Stream(ctx, &ai.Request{Prompt: "stream probe"})
	if err != nil {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED Stream: %v\n", err)
		return 1
	}
	hub := ai.NewStreamBroadcastHub(ai.StreamHubOptions{ReplayCapacity: 32, SubscriberBuffer: 16})
	if err := hub.PumpStream(ctx, stream); err != nil {
		_ = hub.Close()
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED PumpStream: %v\n", err)
		return 1
	}
	defer hub.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	req.Header.Set("Last-Event-ID", "0")
	if err := hub.ServeSSE(rec, req); err != nil {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED ServeSSE: %v\n", err)
		return 1
	}
	sseBody := rec.Body.String()
	deltas := strings.Count(sseBody, "event: text.delta")
	replayEvents := strings.Count(sseBody, "\nid: ") + strings.Count(sseBody, "id: 1\n")
	if deltas == 0 || !strings.Contains(sseBody, "data: [DONE]") {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED ServeSSE replay output:\n%s\n", sseBody)
		return 1
	}

	emb, err := client.Embed(ctx, &ai.EmbedRequest{Inputs: []string{"rawgo"}, OutputDimensionality: 4})
	if err != nil || len(emb.Embeddings) != 1 || len(emb.Embeddings[0]) != 4 {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED Embed: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"self_test":             "PASS",
		"default_gemini_model":  ai.DefaultGeminiModel,
		"stream_deltas":         deltas,
		"sse_replay_events":     replayEvents,
		"concurrent_tool_batch": len(batchSteps),
		"embedding_dims":        len(emb.Embeddings[0]),
		"budget":                budget.Snapshot(),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "ai-inspect self-test PASS: model=%s deltas=%d replay=%d batch=%d\n",
		ai.DefaultGeminiModel, deltas, replayEvents, len(batchSteps))
	return 0
}
