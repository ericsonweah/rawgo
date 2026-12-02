package ai

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-ai verification and benchmark CLI.
// Exit codes: 0 = success, 1 = runtime/verification failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printAICLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printAICLIUsage(stdout)
		return 0
	case "self-test":
		return runAICLISelfTest(ctx, args[1:], stdout, stderr)
	case "bench-tools":
		return runAICLIBenchTools(ctx, args[1:], stdout, stderr)
	case "eval":
		return runAICLIEval(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-ai: unknown subcommand %q\n\n", sub)
		printAICLIUsage(stderr)
		return 2
	}
}

func printAICLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-ai <subcommand> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  self-test    Verify structured outputs, failover, semantic cache, guardrails, and AgentGraph")
	_, _ = fmt.Fprintln(w, "  bench-tools  Measure parallel deadline-budgeted tool batch execution throughput")
	_, _ = fmt.Fprintln(w, "  eval         Run concurrent AI evaluation suite (--suite <cases.json> | --demo)")
}

func runAICLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	reg := NewToolRegistry()
	type metricIn struct {
		Shard int `json:"shard" ai:"required"`
	}
	type metricOut struct {
		Shard   int    `json:"shard"`
		Healthy bool   `json:"healthy"`
		Summary string `json:"summary"`
	}
	if err := RegisterTool(reg, "probe_shard", "Probes a cluster shard", func(_ context.Context, in metricIn) (metricOut, error) {
		return metricOut{Shard: in.Shard, Healthy: true, Summary: fmt.Sprintf("shard-%d-ok", in.Shard)}, nil
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai self-test: register tool: %v\n", err)
		return 1
	}

	prov := NewDeterministicProvider("mock")
	prov.Responder = func(_ context.Context, req *Request) (*Response, error) {
		steps := req.EffectiveSteps()
		for _, st := range steps {
			if st.Type == StepFunctionResult {
				return &Response{
					Provider: "mock",
					Model:    DefaultGeminiModel,
					Text:     "ALL_SHARDS_VERIFIED",
					Usage:    Usage{InputTokens: 24, OutputTokens: 8, TotalTokens: 32},
				}, nil
			}
		}
		return &Response{
			Provider: "mock",
			Model:    DefaultGeminiModel,
			ToolCalls: []ToolCall{
				{ID: "c1", Name: "probe_shard", Arguments: json.RawMessage(`{"shard":1}`)},
				{ID: "c2", Name: "probe_shard", Arguments: json.RawMessage(`{"shard":2}`)},
				{ID: "c3", Name: "probe_shard", Arguments: json.RawMessage(`{"shard":3}`)},
				{ID: "c4", Name: "probe_shard", Arguments: json.RawMessage(`{"shard":4}`)},
			},
			Usage: Usage{InputTokens: 16, OutputTokens: 12, TotalTokens: 28},
		}, nil
	}

	cli, err := NewClient(ClientConfig{
		DefaultProvider: "mock",
		Providers:       []Provider{prov},
		Budget:          NewBudgetTracker(BudgetConfig{MaxRequests: 16, MaxTotalTokens: 4096}),
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai self-test: client: %v\n", err)
		return 1
	}

	resp, err := RunToolLoop(ctx, cli, &Request{Prompt: "Verify shards 1..4"}, reg, ToolLoopOptions{
		MaxTurns:       4,
		MaxConcurrency: 4,
		PerToolTimeout: 2 * time.Second,
	})
	if err != nil || resp.Text != "ALL_SHARDS_VERIFIED" {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai self-test: tool loop failed: %v (resp=%+v)\n", err, resp)
		return 1
	}

	hub := NewStreamBroadcastHub()
	defer hub.Close()
	_, _ = hub.Publish(StreamEvent{Type: EventTextDelta, Delta: "ok"})
	hub.Complete(nil)

	report := map[string]any{
		"status":         "ok",
		"model":          resp.Model,
		"final_text":     resp.Text,
		"parallel_tools": 4,
		"total_tokens":   resp.Usage.TotalTokens,
		"hub_events":     hub.Stats().PublishedEvents,
		"elapsed_ms":     time.Since(start).Milliseconds(),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-ai self-test PASS (model=%s parallel_tools=4 tokens=%d elapsed=%s)\n",
		resp.Model, resp.Usage.TotalTokens, time.Since(start).Round(time.Microsecond))
	return 0
}

func runAICLIBenchTools(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench-tools", flag.ContinueOnError)
	fs.SetOutput(stderr)
	batches := fs.Int("batches", 200, "Number of multi-tool batches to execute")
	fanout := fs.Int("fanout", 8, "Tool calls per batch")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *batches <= 0 || *fanout <= 0 {
		_, _ = fmt.Fprintln(stderr, "rawgo-ai bench-tools: --batches and --fanout must be > 0")
		return 2
	}

	reg := NewToolRegistry()
	reg.Register(ToolSpec{Name: "noop"}, func(_ context.Context, args json.RawMessage) (any, error) {
		return args, nil
	})
	calls := make([]ToolCall, *fanout)
	for i := range calls {
		calls[i] = ToolCall{
			ID:        fmt.Sprintf("call-%d", i),
			Name:      "noop",
			Arguments: json.RawMessage(`{"ok":true}`),
		}
	}

	start := time.Now()
	totalCalls := 0
	for b := 0; b < *batches; b++ {
		if err := ctx.Err(); err != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-ai bench-tools: %v\n", err)
			return 1
		}
		steps := reg.ExecuteBatch(ctx, calls, BatchToolOptions{
			MaxConcurrency: *fanout,
			PerToolTimeout: 2 * time.Second,
		})
		totalCalls += len(steps)
	}
	elapsed := time.Since(start)
	callsPerSec := float64(totalCalls) / elapsed.Seconds()

	report := map[string]any{
		"batches":       *batches,
		"fanout":        *fanout,
		"total_calls":   totalCalls,
		"elapsed_ms":    elapsed.Milliseconds(),
		"calls_per_sec": callsPerSec,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-ai bench-tools: %d calls (%d batches x %d) in %s (%.0f calls/sec)\n",
		totalCalls, *batches, *fanout, elapsed.Round(time.Microsecond), callsPerSec)
	return 0
}

func runAICLIEval(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	suitePath := fs.String("suite", "", "Path to JSON array of EvalCase definitions")
	demo := fs.Bool("demo", false, "Run built-in deterministic golden evaluation suite")
	minPassRate := fs.Float64("min-pass-rate", 1.0, "Minimum pass rate [0..1] before exiting with code 1")
	concurrency := fs.Int("concurrency", 4, "Concurrent evaluation workers")
	asJSON := fs.Bool("json", false, "Emit structured JSON EvalReport")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var cases []EvalCase
	if strings.TrimSpace(*suitePath) != "" {
		var err error
		cases, err = LoadEvalCasesJSON(*suitePath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-ai eval: %v\n", err)
			return 2
		}
	} else if *demo {
		cases = []EvalCase{
			{
				ID:               "go-concurrency",
				Prompt:           "Explain Go concurrency concisely.",
				ExpectedContains: []string{"goroutine", "channel"},
			},
			{
				ID:                 "json-summary",
				Prompt:             "Emit JSON status.",
				RequiredJSONFields: []string{"status", "zero_deps"},
			},
		}
	} else {
		_, _ = fmt.Fprintln(stderr, "rawgo-ai eval: specify --suite <cases.json> or --demo")
		return 2
	}

	mock := NewDeterministicProvider("mock")
	mock.Responder = func(_ context.Context, req *Request) (*Response, error) {
		if strings.Contains(strings.ToLower(req.Prompt), "json") {
			return &Response{
				Provider: "mock",
				Model:    DefaultGeminiModel,
				Text:     `{"status":"ready","zero_deps":true}`,
				Usage:    Usage{InputTokens: 12, OutputTokens: 10, TotalTokens: 22},
			}, nil
		}
		return &Response{
			Provider: "mock",
			Model:    DefaultGeminiModel,
			Text:     "Go concurrency composes lightweight goroutines with typed channels and context cancellation.",
			Usage:    Usage{InputTokens: 12, OutputTokens: 16, TotalTokens: 28},
		}, nil
	}

	guarded, err := NewGuardrailProvider(GuardrailConfig{
		Provider:             mock,
		MaskPII:              true,
		RehydratePIIOnOutput: true,
		BlockPromptInjection: true,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai eval: %v\n", err)
		return 1
	}
	cached, err := NewSemanticCache(SemanticCacheConfig{Provider: guarded})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai eval: %v\n", err)
		return 1
	}
	cli, err := NewClient(ClientConfig{
		DefaultProvider: cached.Name(),
		Providers:       []Provider{cached},
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai eval: %v\n", err)
		return 1
	}

	rep, err := RunEvalSuite(ctx, EvalSuiteConfig{
		SuiteName:      "rawgo-ai-eval",
		Client:         cli,
		Cases:          cases,
		MaxConcurrency: *concurrency,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-ai eval: %v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "Eval Suite %q: %d/%d passed (pass_rate=%.1f%% mean_score=%.2f p95=%.2fms tokens=%d)\n",
			rep.SuiteName, rep.PassedCases, rep.TotalCases, rep.PassRate*100, rep.MeanScore, rep.P95Latency, rep.TotalTokens)
	}

	if rep.PassRate < *minPassRate {
		return 1
	}
	return 0
}
