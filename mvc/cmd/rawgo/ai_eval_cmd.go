package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func cmdAIEval(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ai-eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	suitePath := fs.String("suite", "", "Path to JSON array of EvalCase definitions")
	selfTest := fs.Bool("self-test", false, "Run end-to-end MVC AI failover, semantic cache, guardrails & eval self-test")
	minPassRate := fs.Float64("min-pass-rate", 1.0, "Minimum pass rate [0..1] before exiting with code 1")
	concurrency := fs.Int("concurrency", 4, "Concurrent evaluation workers")
	jsonOut := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if strings.TrimSpace(*suitePath) != "" {
		var forward []string
		forward = append(forward, "eval", "--suite", *suitePath, fmt.Sprintf("--min-pass-rate=%v", *minPassRate), fmt.Sprintf("--concurrency=%d", *concurrency))
		if *jsonOut {
			forward = append(forward, "--json")
		}
		return rawai.RunCLI(context.Background(), forward, stdout, stderr)
	}

	if !*selfTest {
		fmt.Fprintln(stderr, `Usage:
  rawgo ai-eval --self-test [--json]
  rawgo ai-eval --suite <cases.json> [--min-pass-rate 1.0] [--concurrency 4] [--json]`)
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-ai-eval-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo ai-eval: temp dir error: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	primary := rawai.NewDeterministicProvider("primary-flaky")
	primary.Responder = func(_ context.Context, _ *rawai.Request) (*rawai.Response, error) {
		return nil, &rawai.APIError{Provider: "primary-flaky", StatusCode: 429, Retryable: true, Message: "rate limit", Err: rawai.ErrRateLimited}
	}
	backup := rawai.NewDeterministicProvider("backup")
	backup.Responder = func(_ context.Context, req *rawai.Request) (*rawai.Response, error) {
		return &rawai.Response{
			Provider: "backup",
			Model:    rawai.DefaultGeminiModel,
			Text:     "Processed safely: " + req.Prompt,
			Usage:    rawai.Usage{InputTokens: 20, OutputTokens: 12, TotalTokens: 32},
		}, nil
	}

	pack := aipack.New(aipack.Options{
		FailoverTargets: []rawai.ModelTarget{
			{Provider: primary, Model: rawai.GeminiFlashLiteModel, Tier: "fast", InputMicrosPer1M: 100_000, OutputMicrosPer1M: 300_000},
			{Provider: backup, Model: rawai.DefaultGeminiModel, Tier: "frontier", InputMicrosPer1M: 300_000, OutputMicrosPer1M: 900_000},
		},
		MaxCostMicros:       50_000,
		EnableGuardrails:    true,
		EnableSemanticCache: true,
	})
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-ai-eval")
	cfg.Set("APP_SECRET", "rawgo-ai-eval-secret-key-0123456789")

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo ai-eval: core.New failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	rep, err := rawai.RunEvalSuite(context.Background(), rawai.EvalSuiteConfig{
		SuiteName:      "mvc-ai-gateway-selftest",
		Client:         pack.Client,
		MaxConcurrency: *concurrency,
		Cases: []rawai.EvalCase{
			{
				ID:               "pii-rehydration-and-failover",
				Prompt:           "Notify ops@example.com about deployment",
				ExpectedContains: []string{"Processed safely", "ops@example.com"},
			},
		},
	})
	if err != nil || rep.PassRate < 1.0 {
		fmt.Fprintf(stderr, "rawgo ai-eval: suite failed: err=%v rep=%+v\n", err, rep)
		return 1
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":                true,
			"pass_rate":         rep.PassRate,
			"failover_count":    pack.FailoverProvider.FailoverCount(),
			"cost_spent_micros": pack.CostLedger.SpentMicros(),
			"model":             rawai.DefaultGeminiModel,
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo ai-eval self-test: PASS (pass_rate=%.0f%% failovers=%d spend=%d micros)\n",
		rep.PassRate*100, pack.FailoverProvider.FailoverCount(), pack.CostLedger.SpentMicros())
	return 0
}
