# RawGo `primitives/mcp` (`v0.1.0`)

Zero-dependency Model Context Protocol (`2025-03-26` & `2024-11-05`) JSON-RPC 2.0 Server & Client runtime over Stdio, Streamable HTTP + SSE (`Mcp-Session-Id`), and in-memory duplex pipes — built 100% on the Go standard library.

## Capabilities

- **Full MCP Protocol Surface (`protocol.go`, `server.go`, `client.go`)**:
  - Capability negotiation (`initialize` / `notifications/initialized`, protocol version negotiation `2025-03-26` & `2024-11-05`, pre-initialization guard).
  - Typed generic tools (`RegisterTypedTool[In, Out]`, `CallTypedTool[Out]`) with automatic JSON Schema 2020-12 derivation & input validation (`required`, `enum`, `min`, `max`, `minLen`, `maxLen`) plus dynamic map-based `RegisterTool`.
  - Resources & RFC 6570 URI Templates (`RegisterResource`, `RegisterResourceTemplate` e.g. `db://tables/{table}/rows/{id}`, `resources/subscribe`, `notifications/resources/updated`).
  - Prompts (`RegisterPrompt`, `prompts/list`, `prompts/get`), `completion/complete`, `logging/setLevel`, cursor pagination, progress notifications (`notifications/progress`), and real in-flight `context.Context` cancellation (`notifications/cancelled`).
  - Bidirectional Server-to-Client `sampling/createMessage` and `roots/list`.
- **Hardened Transports (`transport_stdio.go`, `transport_http.go`, `transport_memory.go`)**:
  - `ServeIO` / `DialIO` newline-delimited JSON-RPC 2.0 with bounded line sizes (`MaxMessageBytes`).
  - `NewHTTPHandler` / `DialHTTP` Streamable HTTP + SSE (`POST` JSON/SSE, `GET` server-push SSE, `DELETE` session termination) with `Origin` allowlisting, `null` origin rejection, DNS-rebinding `Host` guard, and `BearerTokenAuthenticator`.
  - `NewMemoryPipePair` zero-socket in-process full-duplex stream.

## Isolation Verification

```sh
cd primitives/mcp
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -race -count=1 ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -fuzz=FuzzProtocol -fuzztime=2s .
```
