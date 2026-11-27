# Security Policy & Controls — `github.com/ericsonweah/rawgo/primitives/ai`

## Secret Redaction

- `GeminiConfig`, `OpenAIConfig`, and `AnthropicConfig` implement `String()` and `GoString()` with `APIKey: "[REDACTED]"` so accidental `fmt.Printf("%v", cfg)` or `%#v` logging never leaks provider credentials.
- `RedactSecrets` and `classifyHTTPError` scrub configured API keys from upstream HTTP error payloads and network transport errors before returning `*APIError`.
- `GeminiInteractionsProvider` sends credentials via the `x-goog-api-key` HTTP header (never query-string `?key=`), preventing credential leakage into access logs or proxy URLs.

## Bounded Resource & Memory Controls

- **SSE Line Cap**: `sseDecoder` enforces `maxSSELineBytes = 1 MiB` per line, rejecting malformed or adversarial unbounded streams without exhausting heap memory.
- **HTTP Body Caps**: Synchronous response readers cap upstream JSON bodies with `io.LimitReader` (`8 MiB` for interactions/messages, `4 MiB` for embeddings, `1 MiB` for error bodies).
- **Tool Execution Isolation**: `RunToolLoop` enforces `MaxTurns` (default `8`) and per-call `context.WithTimeout` (`PerToolTimeout`, default `15s`), and recovers panics inside registered `ToolHandler` callbacks into structured `is_error: true` tool results.
- **Budget Governance**: `BudgetTracker` atomically enforces `MaxRequests` and `MaxTotalTokens` ceilings across concurrent `Generate`, `Stream`, and `Embed` operations (`ErrBudgetExceeded`).

## Streaming Retry Safety

- Pre-output HTTP `429` (`ErrRateLimited`) and `502`/`503`/`504` responses are marked `IsRetryable(err) == true` with parsed `Retry-After` durations.
- Mid-stream disconnects after emitting partial deltas or tool calls return `*UncertainStreamOutcomeError` (`errors.Is(err, ErrUncertainOutcome)`), where `IsRetryable(err) == false` to prevent unsafe automatic replay.
