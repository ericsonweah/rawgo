# Changelog — `rawgo-tcp` (`rawgo.local/primitives/tcp`)

## `v0.2.0` (2026-11-04)

### Added
- Created standalone zero-dependency module `rawgo.local/primitives/tcp` (`package rawtcp`).
- Implemented the 28-byte binary `Envelope` v1 wire protocol (`EnvelopeFramer`, `EncodeEnvelope`, `DecodeEnvelope`) with pre-allocation frame size enforcement, gzip compression + zip-bomb protection, correlation IDs, stream IDs, route/metadata encoding, and strict version/flag validation.
- Implemented hardened `LengthPrefixedFramer` (2/4-byte big-endian) and `LineFramer` (with embedded-delimiter injection rejection and unterminated-EOF `ErrTruncatedFrame` detection), plus `WriteStreamChunks` / `Client.SendStream` for bounded large-payload streaming.
- Implemented deterministic application-level `Router` with `O(1)` static lookup, specificity-sorted tokenized patterns (`:param`, `{param}`, `:ns/:key`, `*rest`), route conflict detection (`ErrRouteConflict`), route groups, metadata, connection/message middlewares, and `Freeze()` safety.
- Implemented `Server` supporting both raw-stream handlers (`RawHandler`) and framed/routed dispatch, per-IP connection limits (`MaxConnsPerIP`), bounded pending handshakes (`MaxPendingHandshakes`), non-resetting `FrameReadTimeout` slowloris protection, serialized outbound writes with `MaxQueuedWriteBytes`, and cooperative graceful `Shutdown` that drains in-flight handlers before closing sockets.
- Implemented `Client` supporting both exclusive pooled connection checkouts (`AcquireExclusive`) and shared multiplexed `Envelope` connections (`Call`, `CallJSON`, `SendOneWay`, `SendStream`, `Ping`, `PushHandler`), with isolated per-request cancellation (`LateResponsesDiscarded`), partial-write tainting (`CorruptedConnsEvicted`), and strict separation of pre-write reconnection (`StageNotSent`) from post-write uncertain outcomes (`ErrUncertainOutcome` / `IdempotencyMiddleware`).
- Implemented `TLSConfig`, `DynamicCertReloader`, `ExtractTLSIdentity`, `AuthMiddleware`, `AuthorizeMiddleware`, `RateLimiter`, `MetricsCollector`, and `RedactSensitiveMeta`.
