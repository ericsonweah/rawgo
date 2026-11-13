# Changelog — `github.com/ericsonweah/rawgo/primitives/ai`

## `v0.1.0` (2026-11-07)

- Initial standalone zero-dependency release of `github.com/ericsonweah/rawgo/primitives/ai`.
- Added provider-agnostic `Client`, `Provider`, `Request`, `Response`, `Step`, `Stream`, `EmbedRequest`, `EmbedResponse`, and atomic `BudgetTracker`.
- Added `GeminiInteractionsProvider` targeting Google Gemini `POST /v1beta/interactions` (`Api-Revision: 2026-05-20`), `gemini-3.8-flash` default, `ValidateGeminiModel` legacy-model rejection, May 2026 `response_format` structured JSON schema, `thought` `signature` preservation, SSE streaming, and `gemini-embedding-2` embeddings.
- Added `OpenAIResponsesProvider` (`POST /v1/responses` + `POST /v1/embeddings`), `AnthropicMessagesProvider` (`POST /v1/messages`), and offline `DeterministicProvider`.
- Added generic `SchemaFor[T]`, `GenerateStructured[T]`, `ToolRegistry`, `RunToolLoop` with panic recovery and `MaxTurns`/`PerToolTimeout` bounds, bounded `sseDecoder`, and `WriteSSEResponse` HTTP SSE handler helper.
