# Changelog — `rawgo-udp` (`github.com/ericsonweah/rawgo/primitives/udp`)

## `v0.1.0` (2026-11-04)

### Added
- **Transport Foundation**:
  - `Server` and `Client` supporting `"udp"`, `"udp4"`, and `"udp6"`, socket buffer tuning (`ReadBufferBytes`, `WriteBufferBytes`), caller-provided `net.PacketConn` ownership control (`ServePacketConn(ctx, pc, ownConn)`), and truncation detection via `ReadMsgUDP` `syscall.MSG_TRUNC` + sentinel byte inspection.
- **Wire Protocol & Fragmentation**:
  - 28-byte binary `Envelope` v1 with Castagnoli CRC32C checksum, `FlagCompressed` (`compress/flate` with `io.LimitReader` zip-bomb defense), `MsgDatagram`, `MsgRequest`, `MsgResponse`, `MsgError`, `MsgAck`, `MsgPing`, `MsgPong`, `MsgFragment`, and `MsgCancel`.
  - Bounded `FragmentAssembler` (`FragmentEnvelope`, `FragmentAssemblerMiddleware`, `Client.CallFragmented`) with overlap detection (`ErrFragmentOverlap`), per-peer limits, and TTL eviction.
- **Routing & Middleware**:
  - `Router` with `O(1)` static route table, `O(1)` binary `OpcodeRoute`, specificity-sorted `:param`/`*wildcard` patterns, `ErrRouteConflict` detection, `HybridClassifier`, `PrefixClassifier`, `OpcodeClassifier`, and `JSONFieldClassifier`.
  - Built-in `RecoveryMiddleware`, `LoggingMiddleware`, `DeadlineMiddleware`, `RateLimitMiddleware`, `CookieChallengeMiddleware`, `AuthMiddleware`, `IdempotencyMiddleware`, and `FragmentAssemblerMiddleware`.
- **Request–Response & Reliability**:
  - `Client.Call`, `Client.Send`, `Client.SendWithAck`, `Client.CallRaw`, `Client.SendRaw`, `Client.CallFragmented`, `Client.CallMulti`, and `Client.Ping`.
  - Explicit `DeliveryStage` (`StageNotSent`, `StageDatagramSent`, `StageAckReceived`, `StageResponseReceived`) and `ErrUncertainOutcome` protection for non-idempotent timeouts.
  - Cooperative wire-level `MsgCancel` server context cancellation.
- **Security & Observability**:
  - `CookieProtector` (stateless HMAC-SHA256 source-address verification), `MaxAmplificationFactor` (default 3x for unverified peers), `PacketProtector` (`AES-256-GCM` & `HMAC-SHA256` with `ReplayProtector`), `PerIPRateLimiter`, `PeerTable`, and `MetricsCollector`.
