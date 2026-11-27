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
