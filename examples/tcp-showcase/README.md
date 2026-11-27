# RawGo TCP Showcase (`examples/tcp-showcase`)

Demonstrates `github.com/ericsonweah/rawgo/primitives/tcp` (`package rawtcp`) as a standalone TCP server and client primitive without importing `mvc` or any sibling RawGo primitive:

1. **Raw-Stream Mode**: `ServerConfig.RawHandler` and `Client.AcquireExclusive` for custom line/byte stream protocols.
2. **Framed & Routed Service**: Multiplexed `EnvelopeFramer` v1 RPCs, tokenized route matching (`KV SET :ns/:key`), server-initiated push (`SendPush`), and structured `TCPError` responses.
3. **Mutual TLS (mTLS) & Role Authorization**: Ephemeral X.509 PKI with `tls.RequireAndVerifyClientCert`, `ExtractTLSIdentity`, `AuthMiddleware`, and `AuthorizeMiddleware` (`required_role: ops-admin`).
4. **Reconnection vs Operation Replay**: Verifies that non-idempotent post-write disconnects return `ErrUncertainOutcome` without replaying, while idempotent requests with `IdempotencyKey` safely reconnect, replay, and receive deduplicated responses via `IdempotencyMiddleware`.
5. **Custom Binary Opcode Protocol**: 2-byte `LengthPrefixedFramer` + `OpcodeClassifier` + `OpcodeRoute(0x0042, ...)`.

## Run & Test

```bash
cd examples/tcp-showcase
GOWORK=off go test -race -v ./...
GOWORK=off go run .
```
