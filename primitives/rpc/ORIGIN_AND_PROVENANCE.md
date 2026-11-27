# `rawgo-rpc` Origin & Provenance Record

In accordance with RawGo's standing engineering policy (`AGENTS.md`), this file records the origin and lineage of all implementation in `github.com/ericsonweah/rawgo/primitives/rpc`.

1. **100% Native RawGo Ownership**:
   - Every file in `primitives/rpc` is written natively against Go's standard library (`go 1.27`). Zero third-party code is copied, vendored, or adapted.
2. **Relationship to Sibling RawGo Primitives (`primitives/tcp` & `primitives/microservice`)**:
   - `rawgo-rpc` imports **zero** sibling primitives and compiles in complete isolation.
   - Architectural patterns informed by sibling RawGo primitives and independently realized for RPC contracts in `primitives/rpc`:
     - Binary frame header alignment, partial-write connection tainting, and `Peek(1)` + non-resetting `FrameReadTimeout` slowloris protection were informed by [`primitives/tcp/wire_and_framing.go`](../tcp/wire_and_framing.go) and [`primitives/tcp/server.go`](../tcp/server.go), and extended in `primitives/rpc` with 36-byte naturally aligned headers (`Magic` `"RR"`, `TimeoutMicros`, `HeaderBlockLen`, `FrameCRC32C` Castagnoli checksum, and lexicographically sorted `HeaderBlock` metadata).
     - Structured error classification, token-bucket retry budgets, and HMAC request signing were informed by [`primitives/microservice/service.go`](../microservice/service.go) and [`primitives/microservice/security_and_telemetry.go`](../microservice/security_and_telemetry.go), and evolved in `primitives/rpc` to add monotonic relative deadline propagation (`TimeoutMicros`), explicit 3-state execution outcomes (`OutcomeNotDispatched`, `OutcomeAcknowledged`, `OutcomeUncertain`), payload-hashed idempotency conflict detection (`ErrIdempotencyConflict`), and concurrent in-flight duplicate coalescing.
