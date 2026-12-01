# `github.com/ericsonweah/rawgo/primitives/ai` (`v0.1.0`)

Zero-dependency multi-provider AI interactions, SSE streaming, reflection-driven structured JSON outputs, multi-turn tool execution loops, vector embeddings, and atomic token/request budget governance for Go 1.27+.

## Architectural Guarantees

- **100% Zero Third-Party Dependencies**: Built exclusively on the Go 1.27 standard library (`net/http`, `encoding/json`, `reflect`, `bufio`, `crypto/sha256`, `sync/atomic`). Zero sibling `github.com/ericsonweah/rawgo/primitives/*` imports and zero `golang.org/x/*` dependencies.
- **Inert Package Import & Construction**: Importing `github.com/ericsonweah/rawgo/primitives/ai` or calling `ai.NewClient(...)` starts zero background goroutines and opens zero network sockets. Outbound HTTP calls occur only when `Generate`, `Stream`, or `Embed` is invoked with a `context.Context`.
- **Modern Google Gemini Interactions API (`v1beta/interactions`)**:
  - Defaults to `gemini-3.8-flash` (`DefaultGeminiModel`), with constants for `gemini-4-argon` (`GeminiProModel`), `gemini-3.5-flash-lite` (`GeminiFlashLiteModel`), and `gemini-embedding-2` (`DefaultGeminiEmbeddingModel`).
  - Rejects retired legacy models (`gemini-2.5-*`, `gemini-2.0-*`, `gemini-1.5-*`) via `ValidateGeminiModel` (`ErrDeprecatedModel`).
  - Sends `Api-Revision: 2026-05-20` and the May 2026+ structured output wire contract (`response_format: {"type": "text", "mime_type": "application/json", "schema": ...}`).
  - Preserves opaque `thought` `signature` tokens across multi-turn `RunToolLoop` calls.
- **Multi-Provider Support**:
  - `GeminiInteractionsProvider` (`POST /v1beta/interactions` + `:embedContent`)
  - `OpenAIResponsesProvider` (`POST /v1/responses` + `POST /v1/embeddings`, compatible with OpenAI and local OpenAI-compatible gateways)
  - `AnthropicMessagesProvider` (`POST /v1/messages` with `anthropic-version: 2023-06-01`)
  - `DeterministicProvider` (`NewDeterministicProvider("mock")` for offline development and deterministic CI tests)
- **Fail-Closed Mid-Stream Safety & High-Fanout SSE**: Incremental SSE decoding caps per-line allocations at `1 MiB` and wraps mid-stream disconnects after partial output in `*UncertainStreamOutcomeError` (`errors.Is(err, ErrUncertainOutcome)`), where `IsRetryable(err)` returns `false` so callers never blindly duplicate partial side effects. `WriteSSEResponse` flushes through standard middleware wrappers via `http.ResponseController` using pooled frame buffers, and `StreamBroadcastHub` fans out a single stream to concurrent HTTP/channel subscribers with `Last-Event-ID` ring-buffer catch-up.
- **Deadline-Budgeted Parallel Tool Fan-Out & Leak-Free Registries**: `ToolRegistry.ExecuteBatch`, `RunToolLoop`, and `AgentGraph` execute approval-free multi-tool batches concurrently (`MaxConcurrency`, `PerToolTimeout`, `DeadlineReserve`) while preserving deterministic result ordering, human-in-the-loop approval gates, and zero global registry retention.
- **Standalone Static CLI (`cmd/rawgo-ai`)**: `CGO_ENABLED=0` diagnostic and parallel tool benchmark binary (`rawgo-ai self-test`, `rawgo-ai bench-tools`).

## Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/ai"
)

type ReleaseSummary struct {
	Title      string   `json:"title" ai:"description=Concise release title,required"`
	RiskLevel  string   `json:"risk_level" ai:"enum=low|medium|high,required"`
	Highlights []string `json:"highlights" ai:"description=Key engineering highlights"`
}

func main() {
	budget := ai.NewBudgetTracker(ai.BudgetConfig{
		MaxRequests:    100,
		MaxTotalTokens: 250_000,
	})
	client, _ := ai.NewClient(ai.ClientConfig{
		DefaultProvider: "gemini",
		Budget:          budget,
		Providers: []ai.Provider{
			ai.NewGeminiProvider(ai.GeminiConfig{
				APIKey:       os.Getenv("GEMINI_API_KEY"),
				DefaultModel: ai.DefaultGeminiModel, // gemini-3.8-flash
			}),
		},
	})

	summary, resp, err := ai.GenerateStructured[ReleaseSummary](context.Background(), client, &ai.Request{
		Prompt:        "Summarize a zero-dependency WebAuthn + AI primitive release.",
		ThinkingLevel: "low",
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("Model=%s Title=%q Risk=%s Tokens=%d\n",
		resp.Model, summary.Title, summary.RiskLevel, resp.Usage.TotalTokens)
}
```

## Isolated Verification

```sh
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -fuzz=FuzzSSEDecoder -fuzztime=3s .
```
