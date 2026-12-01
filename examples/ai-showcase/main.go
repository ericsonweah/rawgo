// Command ai-showcase demonstrates standalone consumption of github.com/ericsonweah/rawgo/primitives/ai
// directly on Go's standard net/http without importing github.com/ericsonweah/rawgo/mvc.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ai"
)

// TriageDecision demonstrates reflection-derived JSON Schema structured output (`ai.GenerateStructured`).
type TriageDecision struct {
	Category string   `json:"category" ai:"enum=security|performance|reliability,required"`
	Priority int      `json:"priority" ai:"description=1 (highest) to 5 (lowest),required"`
	Summary  string   `json:"summary" ai:"description=One-sentence summary,required"`
	Actions  []string `json:"actions" ai:"description=Concrete next steps"`
}

// NewShowcaseHandler wires standalone `primitives/ai` endpoints onto standard `http.ServeMux`.
func NewShowcaseHandler(customProviders ...ai.Provider) (http.Handler, *ai.Client) {
	budget := ai.NewBudgetTracker(ai.BudgetConfig{
		MaxRequests:    500,
		MaxTotalTokens: 1_000_000,
	})

	providers := append([]ai.Provider{}, customProviders...)
	if geminiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); geminiKey != "" {
		providers = append(providers, ai.NewGeminiProvider(ai.GeminiConfig{
			APIKey:       geminiKey,
			DefaultModel: ai.DefaultGeminiModel,
		}))
	}
	if openAIKey := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); openAIKey != "" {
		providers = append(providers, ai.NewOpenAIProvider(ai.OpenAIConfig{APIKey: openAIKey}))
	}
	if anthropicKey := strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")); anthropicKey != "" {
		providers = append(providers, ai.NewAnthropicProvider(ai.AnthropicConfig{APIKey: anthropicKey}))
	}

	mock := ai.NewDeterministicProvider("mock")
	mock.Responder = func(ctx context.Context, req *ai.Request) (*ai.Response, error) {
		steps := req.EffectiveSteps()
		// If structured output schema is requested, return schema-valid JSON deterministically!
		if len(req.ResponseSchema) > 0 {
			structuredJSON := `{"category":"security","priority":1,"summary":"Enforce WebAuthn AAL2 and strict token budgets.","actions":["verify passkeys","cap SSE line bytes"]}`
			return &ai.Response{
				ID:       "int_showcase_struct",
				Provider: "mock",
				Model:    ai.DefaultGeminiModel,
				Text:     structuredJSON,
				Usage:    ai.Usage{InputTokens: 18, OutputTokens: 24, TotalTokens: 42},
			}, nil
		}
		// If tools are supplied and no function_result has been recorded yet, invoke the tool!
		if len(req.Tools) > 0 {
			hasResult := false
			for _, st := range steps {
				if st.Type == ai.StepFunctionResult {
					hasResult = true
					break
				}
			}
			if !hasResult {
				return &ai.Response{
					ID:                "int_showcase_tool_1",
					Provider:          "mock",
					Model:             ai.DefaultGeminiModel,
					Thoughts:          []string{"Inspecting subsystem telemetry via tool."},
					ThoughtSignatures: []string{"sig_showcase_1"},
					ToolCalls: []ai.ToolCall{{
						ID:        "call_sys_1",
						Name:      req.Tools[0].Name,
						Arguments: json.RawMessage(`{"subsystem":"auth"}`),
					}},
					Usage: ai.Usage{InputTokens: 14, OutputTokens: 10, ThoughtTokens: 4, TotalTokens: 28},
				}, nil
			}
		}
		prompt := ""
		for i := len(steps) - 1; i >= 0; i-- {
			if steps[i].Type == ai.StepUserInput {
				prompt = steps[i].Text
				break
			}
		}
		reply := "RawGo AI (" + ai.DefaultGeminiModel + "): " + strings.TrimSpace(prompt)
		return &ai.Response{
			ID:       "int_showcase_text",
			Provider: "mock",
			Model:    ai.DefaultGeminiModel,
			Text:     reply,
			Usage:    ai.Usage{InputTokens: 12, OutputTokens: 16, TotalTokens: 28},
		}, nil
	}
	providers = append(providers, mock)

	defaultProv := strings.TrimSpace(os.Getenv("AI_DEFAULT_PROVIDER"))
	if defaultProv == "" {
		if len(customProviders) > 0 && customProviders[0] != nil {
			defaultProv = customProviders[0].Name()
		} else {
			defaultProv = "mock"
		}
	}

	client, _ := ai.NewClient(ai.ClientConfig{
		DefaultProvider: defaultProv,
		Providers:       providers,
		Budget:          budget,
	})

	tools := ai.NewToolRegistry()
	tools.Register(ai.ToolSpec{
		Name:        "inspect_subsystem",
		Description: "Returns live status for a RawGo subsystem",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"subsystem": map[string]any{"type": "string"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		var in struct {
			Subsystem string `json:"subsystem"`
		}
		_ = json.Unmarshal(args, &in)
		return map[string]any{
			"subsystem": in.Subsystem,
			"status":    "healthy",
			"deps":      0,
		}, nil
	})

	// Standalone stateful AgentGraph with checkpointed memory and human-in-the-loop approval gate
	agentRunner := ai.NewAgentRunner(client, ai.NewMemoryCheckpointStore())
	agentGraph := ai.NewAgentGraph("showcase-ops-graph").
		SetDescription("Standalone multi-step ops remediation graph").
		SetDefaults(defaultProv, ai.DefaultGeminiModel, "Inspect subsystem health and remediate.").
		SetTools(tools)
	agentGraph.AddNode(ai.AgentNode{
		ID:                 "diagnose",
		Kind:               ai.NodeKindLLM,
		MaxToolConcurrency: 4,
		DeadlineReserve:    100 * time.Millisecond,
		StoreOutputKey:     "diagnosis",
	})
	agentGraph.AddNode(ai.AgentNode{
		ID:             "approval_gate",
		Kind:           ai.NodeKindApprovalGate,
		ApprovalReason: "Approve production subsystem remediation",
	})
	agentGraph.AddNode(ai.AgentNode{
		ID:   "finalize",
		Kind: ai.NodeKindCustom,
		Handler: func(ctx context.Context, state *ai.AgentRunState, emit func(ai.AgentTraceEvent)) (string, error) {
			state.FinalOutput = fmt.Sprintf("Remediation finalized after approval (diagnosis: %v)", state.Memory["diagnosis"])
			return ai.AgentEndNode, nil
		},
	})
	agentGraph.AddEdge("diagnose", "approval_gate")
	agentGraph.AddEdge("approval_gate", "finalize")
	agentRunner.RegisterGraph(agentGraph)

	mux := http.NewServeMux()

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		provList := html.EscapeString(strings.Join(client.ProviderNames(), ", "))
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>RawGo Standalone AI Showcase</title></head>
<body>
  <main>
    <h1>RawGo Standalone AI Showcase (<code>github.com/ericsonweah/rawgo/primitives/ai</code>)</h1>
    <p>Active Providers: <strong>%s</strong> | Default Gemini Model: <code>%s</code></p>
    <form id="ai-form" method="post" action="/api/ai/generate">
      <label for="prompt">Prompt</label>
      <input id="prompt" name="prompt" type="text" value="Explain zero-dependency SSE streaming" required>
      <button type="submit">Stream Response</button>
    </form>
    <pre id="ai-output" aria-live="polite"></pre>
  </main>
</body>
</html>`, provList, ai.DefaultGeminiModel)
	})

	mux.HandleFunc("POST /api/ai/generate", func(w http.ResponseWriter, r *http.Request) {
		var req ai.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := client.Generate(r.Context(), &req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("POST /api/ai/stream", func(w http.ResponseWriter, r *http.Request) {
		var req ai.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		stream, err := client.Stream(r.Context(), &req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = ai.WriteSSEResponse(w, r, stream)
	})

	mux.HandleFunc("POST /api/ai/triage", func(w http.ResponseWriter, r *http.Request) {
		var req ai.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		decision, resp, err := ai.GenerateStructured[TriageDecision](r.Context(), client, &req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"decision": decision,
			"model":    resp.Model,
			"usage":    resp.Usage,
		})
	})

	mux.HandleFunc("POST /api/ai/agent", func(w http.ResponseWriter, r *http.Request) {
		var req ai.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := ai.RunToolLoop(r.Context(), client, &req, tools, ai.ToolLoopOptions{
			MaxTurns:        4,
			MaxConcurrency:  4,
			PerToolTimeout:  5 * time.Second,
			DeadlineReserve: 100 * time.Millisecond,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("POST /api/ai/agent/graph", func(w http.ResponseWriter, r *http.Request) {
		var req ai.AgentRunRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.GraphID == "" {
			req.GraphID = "showcase-ops-graph"
		}
		st, err := agentRunner.Run(r.Context(), req)
		if err != nil && st == nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(st)
	})

	mux.HandleFunc("POST /api/ai/agent/approve", func(w http.ResponseWriter, r *http.Request) {
		var dec ai.ApprovalDecision
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&dec); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		st, err := agentRunner.SubmitApproval(r.Context(), dec, nil)
		if err != nil && st == nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(st)
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"providers": client.ProviderNames(),
			"budget":    budget.Snapshot(),
		})
	})

	return mux, client
}

func main() {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8094"
	}
	h, _ := NewShowcaseHandler()
	_ = http.ListenAndServe(addr, h)
}
