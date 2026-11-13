# Changelog — `rawgo-tcp` (`github.com/ericsonweah/rawgo/primitives/tcp`)

## `v0.3.0` (2026-11-04)

### Added
- **Cooperative Wire-Level Request Cancellation (`MsgCancel`):** When a caller cancels its `context.Context` during a multiplexed `Client.Call`, the client transmits a `MsgCancel` frame over the wire (`RemoteCancelsSent`), and the server's frame read loop immediately cancels the corresponding in-flight request handler's `context.Context` (`Conn.CancelInFlight`, `RemoteCancelsReceived`) without blocking on worker semaphores or disturbing sibling multiplexed requests.
- **Protocol-Level Receipt Acknowledgement (`FlagAckRequired` / `MsgAck` / `StageRemoteAcknowledged`):** Added `Client.SendWithAck(ctx, req)` and `Request.AckRequired` so callers can distinguish local socket write (`StageWriteCommitted`) from remote protocol receipt (`StageRemoteAcknowledged`, `AcksSent`, `AcksReceived`) and full application handler completion (`StageApplicationProcessed`).
- **Bounded Multi-Chunk Stream Reassembly (`StreamAssembler` & `StreamAssemblerMiddleware`) and Bidirectional `Conn.SendStream`:** Added `StreamAssembler` with `maxActiveStreams`, `maxStreamBytes`, monotonic sequence verification, and `streamTTL` eviction, plus server-to-client `Conn.SendStream` and client `StreamHandler`.
- **`FixedLengthFramer` & 1-Byte `LengthPrefixedFramer`:** Added `NewFixedLengthFramer(frameBytes)` (and `FuzzFixedLengthFramer`) plus 1-byte (`uint8`) support in `NewLengthPrefixedFramer(1)`.
- **Pool Health Probing & On-Demand Eviction:** Added `ClientConfig.HealthCheck`, `Client.CleanupIdleConnections()`, and immediate eviction of draining `MsgGoAway` multiplexed connections once their last in-flight request finishes.
- **Head-to-Head Native `net.Conn` Large-Payload Baseline Benchmark:** Added `BenchmarkEndToEndNativeNetBaseline_Large64KiB` alongside `BenchmarkEndToEndNativeNetBaseline_SmallPayload`.

## `v0.2.0` (2026-11-04)

### Added
- Created standalone zero-dependency module `github.com/ericsonweah/rawgo/primitives/tcp` (`package rawtcp`).
- Implemented the 28-byte binary `Envelope` v1 wire protocol (`EnvelopeFramer`, `EncodeEnvelope`, `DecodeEnvelope`) with pre-allocation frame size enforcement, gzip compression + zip-bomb protection, correlation IDs, stream IDs, route/metadata encoding, and strict version/flag validation.
- Implemented hardened `LengthPrefixedFramer` (2/4-byte big-endian) and `LineFramer` (with embedded-delimiter injection rejection and unterminated-EOF `ErrTruncatedFrame` detection), plus `WriteStreamChunks` / `Client.SendStream` for bounded large-payload streaming.
- Implemented deterministic application-level `Router` with `O(1)` static lookup, specificity-sorted tokenized patterns (`:param`, `{param}`, `:ns/:key`, `*rest`), route conflict detection (`ErrRouteConflict`), route groups, metadata, connection/message middlewares, and `Freeze()` safety.
- Implemented `Server` supporting both raw-stream handlers (`RawHandler`) and framed/routed dispatch, per-IP connection limits (`MaxConnsPerIP`), bounded pending handshakes (`MaxPendingHandshakes`), non-resetting `FrameReadTimeout` slowloris protection, serialized outbound writes with `MaxQueuedWriteBytes`, and cooperative graceful `Shutdown` that drains in-flight handlers before closing sockets.
- Implemented `Client` supporting both exclusive pooled connection checkouts (`AcquireExclusive`) and shared multiplexed `Envelope` connections (`Call`, `CallJSON`, `SendOneWay`, `SendStream`, `Ping`, `PushHandler`), with isolated per-request cancellation (`LateResponsesDiscarded`), partial-write tainting (`CorruptedConnsEvicted`), and strict separation of pre-write reconnection (`StageNotSent`) from post-write uncertain outcomes (`ErrUncertainOutcome` / `IdempotencyMiddleware`).
- Implemented `TLSConfig`, `DynamicCertReloader`, `ExtractTLSIdentity`, `AuthMiddleware`, `AuthorizeMiddleware`, `RateLimiter`, `MetricsCollector`, and `RedactSensitiveMeta`.
