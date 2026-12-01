# RawGo `primitives/mcp` (`v0.2.0`)

Zero-dependency Model Context Protocol (`2025-06-18`, `2025-03-26` & `2024-11-05`) JSON-RPC 2.0 Server & Client runtime over Stdio, Streamable HTTP + SSE (`Mcp-Session-Id`), and in-memory duplex pipes — built 100% on the Go standard library.

## Capabilities (`v0.2.0`)

- **MCP `2025-06-18` Structured Tool Outputs (`outputSchema` + `structuredContent`)**:
  - Typed generic tools (`RegisterTypedTool[In, Out]`, `CallTypedTool[Out]`) and dynamic tools (`Tool.OutputSchema`, `NewStructuredResult`, `ValidateStructuredOutput`) automatically validate `structuredContent` against `OutputSchema` prior to returning `CallToolResult`, while populating `Content` JSON text fallbacks for backwards-compatible clients.
- **Bidirectional `elicitation/create`, `sampling/createMessage` & `roots/list`**:
  - Server handlers (`CallContext.Elicit`, `Elicit(ctx, ...)`, `Server.ElicitSession`) invoke interactive `elicitation/create` over active `MemoryPipe`, `Stdio`, and `Streamable HTTP + SSE` sessions, validating `accept` payloads against `RequestedSchema` alongside `decline` and `cancel` user actions, plus `ListRoots` and `CreateSamplingMessage`.
- **Live Resource Subscriptions (`SubscriptionRegistry`)**:
  - Thread-safe subscription registry (`resources/subscribe`, `resources/unsubscribe`, `notifications/resources/updated`, `notifications/resources/list_changed`, `Subscriptions().Watch`) with bounded non-blocking subscriber delivery, overflow drop counters, and deterministic session teardown.
- **Cryptographic Capability-Attenuated Tool Sandbox (`CapabilityToken` / `WithCapabilityGuard`)**:
  - HMAC-SHA256 signed capability tokens attenuating `AllowedTools`, `AllowedResourceURIPrefixes`, `MaxCalls` (with signed ancestor lineage budgets), and `ExpiresAtUnix`. `AttenuateCapabilityToken` strictly enforces monotonic permission narrowing and rejects privilege escalation.
- **Hardened Transports (`transport_stdio.go`, `transport_http.go`, `transport_memory.go`)**:
  - `ServeIO` / `DialIO` newline-delimited JSON-RPC 2.0 with pooled frame writers, bounded line sizes (`MaxMessageBytes`), and bounded batch admission (`MaxBatchSize`, `MaxConcurrentBatchCalls`).
  - `NewHTTPHandler` / `DialHTTP` Streamable HTTP + SSE with pooled SSE frame buffers, middleware-compatible `http.ResponseController` flushing, lock-free atomic session activity tracking, opt-in background idle reaping (`StartIdleReaper`, `ReapIdleSessions`), `Origin` allowlisting, `null` origin rejection, DNS-rebinding `Host` guard, `BearerTokenAuthenticator`, and `CapabilityAuthenticator`.
- **Standalone Static CLI (`cmd/rawgo-mcp`)**:
  - `CGO_ENABLED=0` diagnostic and capability utility (`rawgo-mcp self-test`, `rawgo-mcp bench-rpc`, `rawgo-mcp mint-capability`) with `--json` and human-readable output.

## Isolation Verification

```sh
cd primitives/mcp
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
```
