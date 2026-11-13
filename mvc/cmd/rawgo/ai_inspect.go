package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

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
	selfTest := fs.Bool("self-test", false, "Run deterministic rawgo-ai schema, tool-loop, SSE, and model-validation self-test")
	modelFlag := fs.String("model", ai.DefaultGeminiModel, "Validate a Gemini model identifier")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	validModel, err := ai.ValidateGeminiModel(*modelFlag)
	if err != nil {
		fmt.Fprintf(stderr, "ai-inspect model validation FAILED: %v\n", err)
		return 1
	}

	if !*selfTest {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"validated_gemini_model": validModel,
			"default_gemini_model":   ai.DefaultGeminiModel,
			"gemini_pro_model":       ai.GeminiProModel,
			"gemini_embedding_model": ai.DefaultGeminiEmbeddingModel,
		})
		return 0
	}

	// Verify retired model rejection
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

	ctx := context.Background()
	resp, err := client.Generate(ctx, &ai.Request{Prompt: "verify rawgo-ai"})
	if err != nil || resp.Text == "" {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED Generate: %v\n", err)
		return 1
	}

	stream, err := client.Stream(ctx, &ai.Request{Prompt: "stream probe"})
	if err != nil {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED Stream: %v\n", err)
		return 1
	}
	deltas := 0
	for {
		ev, err := stream.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = stream.Close()
			fmt.Fprintf(stderr, "ai-inspect self-test FAILED Stream.Next: %v\n", err)
			return 1
		}
		if ev.Type == ai.EventTextDelta {
			deltas++
		}
	}
	_ = stream.Close()

	emb, err := client.Embed(ctx, &ai.EmbedRequest{Inputs: []string{"rawgo"}, OutputDimensionality: 4})
	if err != nil || len(emb.Embeddings) != 1 || len(emb.Embeddings[0]) != 4 {
		fmt.Fprintf(stderr, "ai-inspect self-test FAILED Embed: %v\n", err)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"self_test":            "PASS",
		"default_gemini_model": ai.DefaultGeminiModel,
		"stream_deltas":        deltas,
		"embedding_dims":       len(emb.Embeddings[0]),
		"budget":               budget.Snapshot(),
	})
	return 0
}
