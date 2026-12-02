# Changelog — `rawgo-rpc` (`github.com/ericsonweah/rawgo/primitives/rpc`)

All notable changes to `rawgo-rpc` are documented in this file.

## [`v0.1.0`] — 2026-11-06 (Initial Release Candidate)

### Added
- **Service, Method & Versioned Contract Registry (`Registry`, `RegisterMethod[Req, Resp]`, `RegisterServerMethod`, `RegisterRawMethod`)**:
  - Pre-serve contract type validation (`ValidateContractType` rejecting `chan`, `func`, `unsafe.Pointer`).
  - Automatic request/response `Validator` execution.
  - Duplicate registration detection (`ErrDuplicateMethod`) and registry freezing (`Freeze()`).
  - Exact and compatible minor-version resolution (`MinCompatibleVersion`, `CompatibleAliases`), side-by-side major versions, deprecation notices (`Deprecated`, `DeprecationNotice`), and deterministic `CodeUnsupportedVersion` with `SupportedVersions`.
- **Multiplexed Binary Wire Protocol v1 (`WireFrame`, `EncodeWireFrame`, `ReadWireFrame`)**:
  - 36-byte big-endian header (`Magic` `"RR"`, `WireVersion1`, `FrameType`, `Flags`, `CodecID`, `StatusCode`, `CallID`, `TimeoutMicros`, `HeaderBlockLen`, `PayloadLen`, `FrameCRC32C` Castagnoli checksum).
  - Pre-allocation length checks and bounded gzip compression/decompression (`DecompressGzipBounded`).
  - Cooperative wire cancellation (`FrameCancel`), admission acknowledgements (`FrameAck`), keepalives (`FramePing`/`FramePong`), and graceful drain notices (`FrameGoAway`).
- **Standard `net/http` Integration (`Server.ServeHTTP`, `TransportMode: "http"`) & In-Process Execution (`CallLocal`, `NewInProcessClient`)**.
- **Precise Deadlines, Cancellation & Uncertain Outcomes**:
  - Monotonic remaining budget propagation (`TimeoutMicros`), dial/queue budget deduction, `OutcomeNotDispatched` vs. `OutcomeAcknowledged` vs. `OutcomeUncertain` (`ErrUncertainOutcome`), and stubborn handler admission slot retention (`IgnoredCancelHandlers`).
- **Replay-Safe Retries & Idempotency Engine**:
  - Disabled-by-default `RetryPolicy` that never replays uncertain non-idempotent operations; `MemoryIdempotencyStore` with SHA-256 payload conflict detection (`ErrIdempotencyConflict`) and concurrent in-flight coalescing.
- **Security & Observability**:
  - TLS 1.2+/mTLS `VerifiedPeerIdentity` separation, `BearerTokenAuthenticator`, `HMACAuthenticator` (with nonce replay defense), `MTLSAuthenticator`, `OriginPolicy`, panic containment, and cardinality-bounded `MetricsCollector`.

## `v0.2.0` (2026-12-02)

### Added
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-rpc`, `RunCLI`) with `self-test [--json]` over loopback TCP.

### Fixed
- `Server.serveWithOwnership` no longer leaks a context-watcher goroutine (`context.AfterFunc`); unowned listeners are woken via deadline on `Shutdown` without being closed. Covered by a 20-cycle zero-leak test.

### Changed
- Single-pass exact-length wire-frame encoding, stack metadata sorting, pooled `bufio.Reader` and frame buffers on client and server (`BenchmarkEncodeDecodeWireFrame_64B`: `13 -> 7 allocs/op`; `BenchmarkRPC_BinaryFrame_TCP_64B_Parallel`: `110 -> 67 allocs/op`; `BenchmarkRPC_InProcess_64B`: `71 -> 46 allocs/op`).
- `Registry` resolves by `service -> method -> version` without string concatenation; `MetricsCollector` keys by value struct.
