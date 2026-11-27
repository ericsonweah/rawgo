# primitives/actor (`v0.2.0`)

Standalone zero-dependency Actor Model & Virtual Grains runtime for Go.

## Capabilities
- **GC-Safe Ring-Buffer Mailboxes**: Power-of-two circular high-priority (system) and bounded normal-priority (user) mailboxes that zero popped slots immediately so message payloads are never pinned in backing slices, returning `ErrMailboxFull` on overload.
- **Pooled Epoch-Guarded `Ask`**: Zero-leak request/reply `Ask(ctx, pid, msg, timeout)` using pooled epoch-stamped waiters and timers so late replies after timeout can never contaminate reused channels.
- **Hierarchical Supervision & Lifecycle**: `StrategyOneForOne` and `StrategyAllForOne` supervisors with `DirectiveResume`, `DirectiveRestart`, `DirectiveStop`, and `DirectiveEscalate` (`EscalatedFailure`), recursive bottom-up child termination on `Stop`, and deterministic `System.Shutdown(ctx)` (`ErrSystemShuttingDown`).
- **Virtual Grains (`GrainPID`)**: Single-flight on-demand grain activation plus configurable `GrainOptions{IdleTimeout}` passivation (`Passivating{}` + `SweepIdleGrains`).
- **Bounded Dead-Letter Ring**: Fixed-capacity circular dead-letter office (`SystemOptions{MaxDeadLetters}`) with eviction telemetry (`SystemStats`).
- **`"RACT1"` Framed TCP Remoting (`TCPTransport`)**: Pooled outbound TCP connections, cross-node `Ask` correlation IDs, remote `ErrMailboxFull` backpressure propagation, optional constant-time HMAC-SHA256 authentication, and explicit `*UncertainDeliveryError` (`ErrUncertainDelivery`) when a socket drops after bytes are written.

## Delivery Guarantees
- Local delivery is FIFO per sender-actor pair within priority class when accepted (`nil` error).
- Remote `"RACT1"` TCP delivery is **at-most-once per call** with synchronous transport ACK; if a connection breaks after frame bytes are written, `*UncertainDeliveryError` is returned so callers can deduplicate before retrying non-idempotent operations.
