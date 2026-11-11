# RawGo as a Multiprotocol Server, Cross-Language Network Bridge, and Application Runtime Kernel

## 1. Executive Summary & Architectural Boundaries

This report documents the baseline audit, architecture, implementation, security threat model, failure-matrix proofs, and matched 3-way benchmark & `pprof` qualification advancing RawGo into a zero-third-party-dependency multiprotocol server, cross-language network bridge, and application runtime host capable of serving Go, PHP (`RawPress` / `RawPHP`), Python (`RawPy` / Python reference services), CLI tools, agents, workers, and UDP telemetry collectors concurrently on a **single IP address and numeric port**.

Responsibilities remain strictly separated across four layers:

1. **[`rawgo.local/primitives/unified`](../primitives/unified) (`v0.2.0`) — Multiprotocol Ingress Server**:
   - Owns single-address TCP (`net.Listener`) + UDP (`net.PacketConn`) socket binding, dynamic `:0` port coordination, partial-bind rollback, caller-owned socket preservation (`WithListeners`), TLS/ALPN/mTLS handshake & peer-identity verification, lock-free deterministic protocol selection, pre-read byte preservation (`PrebufferedConn`), single-owner connection handoff, and independent UDP datagram delivery/truncation policy.
   - Zero sibling RawGo imports; zero `mvc` or runtime dependencies.
2. **[`rawgo.local/primitives/bridge`](../primitives/bridge) (`v0.1.0`) — Cross-Language Network Bridge**:
   - Owns destination SSRF & Unix-socket confinement (`DestinationPolicy`), inbound untrusted header stripping & upstream secret injection (`ForwardedHeaderPolicy`), protocol-native stream/datagram/HTTP/SSE/WebSocket relays (`TCPRelay`, `UDPRelay`, `HTTPRelay`), the versioned binary wire contract (`rawgo.bridge/v1`, magic `"RBG1"`), pooled multiplexed client/server framing (`Client`, `ClientPool`, `Server`), cooperative wire cancellation (`FrameCancel`), and 3-stage `StageDispatchedUncertain` non-replay discipline.
   - Zero sibling RawGo imports; zero `mvc`, PHP, or Python build/test prerequisites.
3. **[`rawgo.local/examples/rawgo-runtime/kernel`](../examples/rawgo-runtime/kernel) & [`mvc/bridge_runtime_mvc.go`](../mvc/bridge_runtime_mvc.go) — Application Runtime Kernel & Optional MVC Composition**:
   - Composes `unified` + `bridge` + `pm` + `discovery` strictly through their public APIs.
   - Owns blue/green staged worker generations (`<service>-g<gen>`), `ExecutableTrustPolicy` binary/script SHA-256 pinning and environment allowlisting, `0700` local Unix-socket provisioning, pre-cutover readiness & `rawgo.bridge/v1` contract verification, dynamic route registration without dropping sibling traffic, per-service concurrency budgets (`ErrServiceOverloaded`), crash recovery, and deterministic multi-resource teardown.
   - Operates standalone via `examples/rawgo-runtime/cmd/rawgo-runtime` (`0` `mvc` imports), while `mvc.App` composes the exact same `unified` (`v0.2.0`) and `bridge` (`v0.1.0`) public APIs via `mvc/bridge_runtime_mvc.go`.
4. **Target Language Frameworks (`RawPress`, `RawPHP`, `RawPy`, Go Services)**:
   - Retain full ownership of their native entry points, application routing, hooks/middleware, domain logic, and dependencies. PHP (`8.4.27`) and Python (`3.12.4`) operational profiles live strictly at the integration boundary (`examples/rawgo-runtime/testdata/{php,python}`).

---

## 2. Baseline Audit & Gap Map

### Environment Inspected

- **Workspace**: `/Users/ericsonweah/sites/projects/GoLang/RawGo`
- **Host / OS**: macOS `15.8.1` (`Darwin 24.6.0 x86_64`), `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`
- **Go Toolchain**: `go version go1.27.3 darwin/amd64` (`CGO_ENABLED=0` supported across all standalone primitives)
- **Local Cross-Language Runtimes Available for Operational Profiles**:
  - PHP: `/usr/local/opt/php@8.4/bin/php` (`PHP 8.4.27 (cli)`, `pcntl` + `stream_socket_*` + `stream_select` enabled)
  - Python: `/Library/Frameworks/Python.framework/Versions/3.12/bin/python3` (`Python 3.12.4`)
  - Node.js (frontend verification): `v24.21.0`

### Baseline Findings & Gap Closure Summary

| Component / Capability | Baseline Status | Audit Finding | Closing Change |
| :--- | :--- | :--- | :--- |
| `primitives/unified` (`v0.1.0` -> `v0.2.0`) | **Present, Needed Upgrade** | Shared `:0` TCP+UDP binding could fail on transient UDP port collision without retry; `WithListeners` closed caller-supplied sockets during `Shutdown`; protocol selection used a mutex around mutable prefix maps; post-TLS custom ALPN / post-TLS custom TCP prefix selection, silent-client server-first fallback, explicit UDP truncation policy (`Drop` vs `Deliver`), structured `DiagnosticsConfig`, and `Shutdown` safety when `parentCtx` cancels concurrently needed hardening. | Upgraded `primitives/unified` to **`v0.2.0`**: immutable lock-free `compiledClassifier`, `:0` TCP+UDP retry loop with rollback, caller-owned socket preservation, TLS `ClientHello` SNI/ALPN inspector + post-TLS ALPN/prefix dispatch + mTLS peer-identity preservation (`TLSConnectionStateFromContext`), `TruncatePolicyDrop`/`TruncatePolicyDeliver`, `DiagnosticsConfig`, and fuzz/benchmark suite. |
| Cross-Language Network Bridge (`primitives/bridge` `v0.1.0`) | **Missing Primitive** | `primitives/proxy` handled HTTP-only reverse proxying and `primitives/rpc` handled Go-centric `RawGo-RPC v1`, leaving no standalone, zero-dependency protocol-native TCP/UDP/HTTP/WS relay + compact cross-language binary IPC frame contract (`rawgo.bridge/v1`) with SSRF/Unix-socket confinement and uncertain-outcome non-replay guarantees. | Created standalone [`primitives/bridge`](../primitives/bridge) (`v0.1.0`) with `DestinationPolicy`, `ForwardedHeaderPolicy`, `TCPRelay`, `UDPRelay`, `HTTPRelay` (HTTP/1.1 + SSE + RFC 6455 WS upgrade), and 24-byte `"RBG1"` `rawgo.bridge/v1` `Client`/`ClientPool`/`Server` + [`WIRE_SPECIFICATION.md`](../primitives/bridge/WIRE_SPECIFICATION.md). |
| `RawPress`, `RawPHP`, `RawPy` External Repositories | **Inaccessible / Out of Workspace** | Standalone `RawPress`, `RawPHP`, and `RawPy` product repositories are not checked out inside `/Users/ericsonweah/sites/projects/GoLang/RawGo` (only `examples/rawpress-forge`, a Go control-plane simulation, existed in-tree). | Recorded explicitly in the separate framework support ledger below; implemented real, stdlib-only `PHP 8.4.27` `RawPress`-style front-controller (`rawpress_front.php`), `PHP 8.4.27` `RawPHP` multiplexed `rawgo.bridge/v1` worker (`rawphp_bridge_worker.php`), and `Python 3.12.4` `rawgo.bridge/v1` + UDP collectors (`bridge_worker.py`, `udp_collector.py`) in `examples/rawgo-runtime/testdata`. |
| Application Runtime Kernel (`examples/rawgo-runtime`) | **Missing Host Layer** | `primitives/pm` supervised OS processes and `primitives/discovery` tracked leases, but no cohesive non-MVC runtime kernel composed `unified` + `bridge` + `pm` + `discovery` with `ExecutableTrustPolicy` digest pinning, blue/green staged worker cutover, `0700` IPC socket management, and unified single-port routing. | Built [`examples/rawgo-runtime/kernel`](../examples/rawgo-runtime/kernel/kernel.go) and runnable CLI [`examples/rawgo-runtime/cmd/rawgo-runtime`](../examples/rawgo-runtime/cmd/rawgo-runtime/main.go) (`matrix`, `selfcheck`, `serve`), plus MVC helpers in [`mvc/bridge_runtime_mvc.go`](../mvc/bridge_runtime_mvc.go). |

---

## 3. Gate 1 Evidence — `rawgo-unified` (`v0.2.0`)

### 3.1 Deterministic Protocol Selection & Non-Downgrade Rules

`unified.Server` compiles all enabled protocol selectors at `Start(ctx)` into an immutable, lock-free `compiledClassifier` snapshot (`atomic.Pointer[compiledClassifier]`):

1. **Configuration Validation Before Bind**:
   - Rejects empty custom prefixes, prefixes exceeding `MaxInspectionBytes` (`64` bytes default, `4096` cap), duplicate TCP or UDP prefixes (`ErrDuplicateServicePrefix`), prefixes colliding with HTTP/1.1 method tokens or HTTP/2 connection preface `"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"` when HTTP/WS is enabled (`ErrAmbiguousProtocolConfig`), and prefixes starting with TLS Handshake byte `0x16` when TLS is enabled.
2. **Plaintext TCP Listener Profile**:
   - Reads up to `MaxPrefixLen` bytes under `ClassificationTimeout` (`3s` default) and `MaxPendingClassifications` semaphore admission (`1024` default).
   - **Precedence**:
     1. TLS record `0x16 0x03 0x01..0x04` on a plaintext server -> **rejected immediately** (`ReasonUnexpectedTLSOnPlaintext`) without reclassifying into HTTP or custom TCP.
     2. Longest-prefix match against registered custom TCP services (`Envelope v1` `"RGTP"`, `"RBG1"`, or user prefixes) -> handed off via `PrebufferedConn` preserving 100% of pre-read bytes.
     3. HTTP/1.1 method token (`GET `, `POST `, `PUT `, `DELETE `, `HEAD `, `OPTIONS `, `PATCH `, `CONNECT `, `TRACE `) or HTTP/2 preface -> handed to internal `chanListener` (`uhttp` + `/ws` RFC 6455 WebSocket upgrade).
     4. Silent client timeout (`0` bytes read before `ClassificationTimeout`) -> routed to `ServerFirstFallbackTCPService` **only** when explicitly configured; otherwise closed deterministically (`ReasonClassificationTimeout`).
     5. Unmatched/malformed bytes -> closed immediately (`ReasonUnknownProtocol`) with **zero fallback** to any less restrictive route.
3. **TLS / mTLS Listener Profile**:
   - Inspects the raw TLS `ClientHello` (`inspectTLSClientHello`) within `ClassificationTimeout` to verify record framing before invoking `crypto/tls.Server` under `TLSHandshakeTimeout`.
   - Failed TLS handshakes or missing/invalid client certificates under mTLS terminate immediately (`ReasonTLSHandshakeFailed`) and are **never downgraded** to plaintext HTTP or custom TCP.
   - Post-handshake selection checks negotiated ALPN first (`RegisterTLSALPNService` -> `"h2"` / `"http/1.1"` -> post-TLS custom prefix inspection when ALPN is empty) while attaching verified `tls.ConnectionState` to both `http.Request.TLS` and `unified.TLSConnectionStateFromContext(ctx)`.

### 3.2 Protocol, TLS & Platform Support Matrix

| Dimension | Supported Behavior in `primitives/unified` `v0.2.0` |
| :--- | :--- |
| **Single-Address Port Sharing** | Concurrent Custom TCP, HTTP/1.1 (+ HTTP/2 over TLS ALPN `h2`), RFC 6455 WebSocket (`/ws`), and Custom UDP on the **exact same IP and numeric port** (`1` TCP `net.Listener` + `1` UDP `net.PacketConn`). Dynamic `:0` resolves a single numeric port across TCP and UDP with up to 8 collision retries and full partial-bind rollback on failure. |
| **Address Families** | `127.0.0.1:<port>` (IPv4), `[::1]:<port>` (IPv6), `0.0.0.0:<port>` / `:<port>` (wildcard). |
| **Caller-Owned Sockets** | `WithListeners(tcpLn, udpPC)` uses caller sockets directly without closing them during `Server.Shutdown` (`TestCallerSuppliedListenersPreservedAcrossShutdown`). |
| **Custom TCP Stream Semantics** | Arbitrary byte-prefix services + built-in `RGTP` Envelope v1; 1-byte fragmented prefix reassembly; `PrebufferedConn` preserves `CloseWrite()` half-close (`halfCloseWriter`) and `SetDeadline`/`LocalAddr`/`RemoteAddr`. |
| **HTTP & WebSocket Semantics** | Streaming `http.Flusher` / SSE responses; RFC 6455 WebSocket upgrade over HTTP with `prebufferedRWC` preserving frames pipelined immediately behind the HTTP `Upgrade` request (`TestWebSocketUpgradePreservesBufferedPostHandshakeFrames`). |
| **UDP Delivery & Security Semantics (Independent of TCP)** | UDP does **not** inherit TCP's connection state, ordering, retransmission, or TLS session. Each datagram is dispatched 1-to-1 with preserved boundaries; oversized datagrams obey `UDPTruncatePolicy` (`TruncatePolicyDrop` default vs. `TruncatePolicyDeliver` with `UDPTruncatedFromContext(ctx) == true`); optional `RGUP` Envelope v1 adds stateless HMAC cookie anti-spoofing and AES-256-GCM / ChaCha20-Poly1305 AEAD payload encryption. |
| **Platforms Verified** | Verified live on `darwin/amd64` (`macOS 15.8.1`, Go `1.27.3`); pure-Go standard-library socket implementation compiles cleanly across `darwin/*` and `linux/*` with `CGO_ENABLED=0`. |

---

## 4. Gate 2 Evidence — `rawgo-bridge` (`v0.1.0`) & Cross-Language Workloads

### 4.1 Why `primitives/bridge` Is a Separate Standalone Primitive

`primitives/bridge` is useful independently of both `primitives/unified` and `mvc`: any ordinary Go CLI, daemon, API gateway, or worker can embed `bridge.ClientPool`, `bridge.Server`, `bridge.TCPRelay`, `bridge.UDPRelay`, or `bridge.HTTPRelay` directly over `net.Conn` / `net.PacketConn` / `http.Handler` with zero sibling dependencies (verified via `sh scripts/verify_isolation.sh bridge`).

### 4.2 Binary Wire Contract (`rawgo.bridge/v1`, Magic `"RBG1"`)

Full wire specification: [`primitives/bridge/WIRE_SPECIFICATION.md`](../primitives/bridge/WIRE_SPECIFICATION.md).

- **Fixed 24-Byte Big-Endian Frame Header**:
  - `[0:4]` Magic `"RBG1"` (`0x52 0x42 0x47 0x31`)
  - `[4]` Major `1`, `[5]` Minor `0`, `[6]` `FrameType` (`0x01` `HELLO` .. `0x0B` `GOAWAY`), `[7]` `Flags` (`EndStream`, `Uncertain`, `StreamOpen`, `NeedsAck`)
  - `[8:16]` `CorrelationID` (`uint64`, multiplexing concurrent calls/streams per socket)
  - `[16:20]` `MetaLen` (`uint32`, bounded `<= 64 KiB` default), `[20:24]` `PayloadLen` (`uint32`, bounded `<= 4 MiB` default)
- **Handshake & Version Negotiation**: Every connection begins with `HELLO` -> `HELLO_ACK` verifying `contract == "rawgo.bridge/v1"`, negotiated frame size limits, and required capabilities (`unary`, `streaming`, `cancel`, `goaway`) before dispatching application frames. Incompatible versions (e.g., `rawgo.bridge/v99`) fail deterministically with `CategoryIncompatibleContract` (`TestFailureMatrix_StalledConsumerUncertainOutcomeZeroReplayAndIncompatibleVersion`).
- **Uncertain-Outcome Non-Replay Discipline**:
  - `Client.Call`, `ClientPool.Call`, and `HTTPRelay.ServeHTTP` track explicit `OperationStage`:
    1. `StageBeforeWrite` — failed before bytes left the bridge (`Retryable: true` only when policy permits).
    2. `StageDispatchedUncertain` — request bytes were written to the PHP/Python socket, then the upstream worker crashed, closed EOF, or timed out before a complete response arrived (`Retryable: false`, `IsUncertain(err) == true`, HTTP `502` with `X-Rawgo-Bridge-Uncertain: true`). **Never replayed automatically.**
    3. `StageResponseReceived` — explicit upstream response or structured `FrameError` decoded.
  - Verified live against both Python (`py.record_once` with `abort_after_record: true`) and PHP (`POST /rawpress/actions/publish` with `abort_after_commit: true`): persistent side-effect files recorded **exact count `1`** with zero duplicate execution.

### 4.3 Separate Cross-Language Framework & Workload Support Ledger

Per assignment policy, `RawPress`, `RawPHP`, `RawPy`, and reference consumers are reported separately:

| Target / Workload | Repository Availability in Workspace | Verified Integration Mode & Entry Point | Evidence |
| :--- | :--- | :--- | :--- |
| **`RawPress` (PHP Web / WordPress-Compatible Profile)** | External `RawPress` product repo is outside this workspace; verified via stdlib-only `RawPress`-compatible front controller [`testdata/php/rawpress_front.php`](../examples/rawgo-runtime/testdata/php/rawpress_front.php) (`PHP 8.4.27`). | Preserves native front-controller HTTP entry (`php -S 127.0.0.1:<port> rawpress_front.php`), `add_action`/`apply_filters` hook pipeline, SSE chunked streaming (`/events`), constant-time `X-Raw-Secret` socket authentication, and untrusted `X-Forwarded-*` stripping via `bridge.HTTPRelay`. | `TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition`, `TestFailureMatrix_StalledConsumerUncertainOutcomeZeroReplayAndIncompatibleVersion` |
| **`RawPHP` (PHP Native Binary Worker Profile)** | External `RawPHP` product repo is outside this workspace; verified via stdlib-only `stream_select` multiplexed binary worker [`testdata/php/rawphp_bridge_worker.php`](../examples/rawgo-runtime/testdata/php/rawphp_bridge_worker.php) (`PHP 8.4.27`). | Native 24-byte `rawgo.bridge/v1` (`"RBG1"`) over `0600` Unix domain socket (`--unix`), multiplexing concurrent persistent `bridge.ClientPool` connections via `stream_select` for unary (`php.render_block`, `php.hmac_sign`) and streaming (`php.stream_blocks`) operations (`3,306.7 req/s`, `94.2 µs/op` in Go bench). | `TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition`, `Benchmark3Way_CustomTCPAndBridgeV1/3B_Bridged_PHP84_RBG1_Unix` |
| **`RawPy` (Target Python Framework Contract)** | **Inaccessible / Not Present in Workspace** (no `RawPy` repository exists in `/Users/ericsonweah/sites/projects/GoLang/RawGo`). | Supported integration paths ready for `RawPy` without modifying `unified` or `bridge`: (a) `ServiceModeHTTPWS` (`bridge.HTTPRelay` to ASGI/WSGI loopback/Unix socket) for web/SSE/WS apps, and (b) `ServiceModeBridgeV1` (`"RBG1"` Unix/TCP worker) for high-throughput RPC, streaming, and cooperative `FrameCancel` tasks. | Reference Python `3.12.4` worker contract verified in [`testdata/python/bridge_worker.py`](../examples/rawgo-runtime/testdata/python/bridge_worker.py). |
| **Python `3.12.4` Non-Web Compute & UDP Telemetry Reference Services** | Present & verified in [`testdata/python/bridge_worker.py`](../examples/rawgo-runtime/testdata/python/bridge_worker.py) and [`testdata/python/udp_collector.py`](../examples/rawgo-runtime/testdata/python/udp_collector.py) (`0` pip packages). | Multithreaded `rawgo.bridge/v1` Unix worker (`py.compute_stats`, `py.record_once`, `py.stall`, `py.stream_stages` with cooperative `FrameCancel` `threading.Event` stop) + non-web UDP datagram collector (`UTEL:` prefix on shared unified port) + dynamic `PYD1` TCP service addition at runtime. | `rawgo-runtime selfcheck`, `TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition` |
| **Go Native Services & Non-Web CLI (`rawgo-runtime`)** | Present & verified in [`examples/rawgo-runtime`](../examples/rawgo-runtime) and [`mvc/bridge_runtime_mvc.go`](../mvc/bridge_runtime_mvc.go). | Native HTTP, WebSocket (`/ws`), `RGTP` TCP Envelope v1, `RGUP` UDP Envelope v1, multiplexed `"RBG1"` gateway over the shared TCP port, and standalone operator CLI (`rawgo-runtime matrix`, `selfcheck`, `serve`). | `go run ./cmd/rawgo-runtime selfcheck`, `TestMVCBridgeUnifiedCompositionThroughPublicAPIs` |

---

## 5. Gate 3 Evidence — Application Runtime Kernel & Threat Model

### 5.1 What Earned Its Place in the Runtime Kernel (and What Stayed Out)

Working integrations across Go, PHP `8.4.27`, and Python `3.12.4` demonstrated that five cross-cutting responsibilities genuinely belong in a shared runtime host ([`examples/rawgo-runtime/kernel/kernel.go`](../examples/rawgo-runtime/kernel/kernel.go)):

1. **Single-Address Ingress & Dynamic Selector Coordination**: Binding one unified TCP+UDP port (`unified.Server`), routing dynamic HTTP/WS path prefixes, custom TCP prefixes (including multiplexed `"RBG1"`), and UDP datagram prefixes without restarting listeners.
2. **Process-Group Lifecycle & Crash Recovery**: Supervising PHP and Python workers via `pm.Supervisor` (`-pgid` group signals, bounded backoff, readiness re-verification) while keeping each language runtime in its own native OS process.
3. **Hardened Local IPC Provisioning**: Allocating short canonical `0700` Unix socket directories (`/tmp/rawgo-rt-<id>/<svc>-g<gen>.sock`, safe under Darwin's 104-byte `sun_path` limit) and loopback ports enforced by `bridge.DestinationPolicy`.
4. **Blue/Green Staged Generations & Pre-Cutover Contract Verification**: Starting candidate updates in `<service>-g<next>` and verifying `ExecutableTrustPolicy` + `HELLO`/`HELLO_ACK` wire compatibility *before* swapping `Kernel.services[name]`, guaranteeing `0` dropped requests when bad configs or incompatible `rawgo.bridge/v99` workers are rejected.
5. **Per-Service Admission Budgets & Unified Telemetry**: Enforcing per-service `MaxConcurrent` semaphores (`ErrServiceOverloaded`) so a stalled Python service cannot starve Go, PHP, or UDP siblings, alongside redacted `ListServices()` and `ResourceSnapshot()` views.

**Kept strictly outside the Kernel**: framework routing tables, WordPress/RawPress hooks, ORM/database state, HTML templating, and application business logic.

### 5.2 Security & Trust-Boundary Controls Verified

| Threat Vector | Control Implemented | Verification Proof |
| :--- | :--- | :--- |
| **Command Injection & Shell Metacharacters** | `pm.ProcessSpec{ShellMode: false}` (`exec.Command` argv array only, never `/bin/sh -c`); NUL-byte rejection in commands, args, and env values. | `TestRuntimeKernel_FaultIsolationMeasuredRecoveryInvalidUpdateGuardAndZeroLeaks` |
| **Untrusted Binaries & Tampered Scripts** | `ExecutableTrustPolicy` resolves symlinks via `filepath.EvalSymlinks`, rejects world-writable binaries/scripts (`mode & 0002 != 0`), enforces canonical `AllowedExecutables` allowlist, and verifies `PinnedSHA256` digests on both interpreters (`php`, `python3`) and worker scripts before spawn. | `ErrUntrustedExecutable` verified on `/bin/echo` and on wrong SHA-256 script pin with `0` impact on live traffic. |
| **Secret Exposure in Logs / Status Snapshots** | Environment keys restricted to `AllowedEnvKeys`; `RedactEnvValue` masks `*SECRET*`, `*TOKEN*`, `*KEY*`, `*PASSWORD*` as `"[REDACTED]"` in `ServiceRuntimeStatus.RedactedEnv`. | Verified in `rawgo-runtime selfcheck` and `runtime_integration_test.go`. |
| **SSRF & Unauthorized Socket Targets** | `bridge.DestinationPolicy` restricts bridge dials to loopback `127.0.0.1`/`::1` and the Kernel's canonical `0700` `ipcDir` prefix, blocking link-local metadata IPs (`169.254.169.254`), RFC 1918 LAN IPs, external hosts, and arbitrary host Unix sockets (`/var/run/docker.sock`), plus `FuzzDestinationPolicySSRF`. | `TestDestinationPolicyBlocksSSRFAndUnauthorizedUnixSockets`, `FuzzDestinationPolicySSRF` |
| **Header Spoofing & Downstream Bypass** | `bridge.ForwardedHeaderPolicy` strips inbound `X-Forwarded-*`, `Forwarded`, `X-Real-IP`, hop-by-hop headers, and `X-Raw-*` internal headers before injecting verified `X-Raw-Secret` upstream; workers bind `0600` Unix sockets or `127.0.0.1` ephemeral ports. | Client spoofing `X-Raw-Secret: forged` verified unable to override bridge-injected secret in `TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition`. |
| **Port / Prefix Hijacking & Resource Exhaustion** | `checkSelectorConflictsLocked` rejects colliding HTTP/TCP/UDP routes (`ErrRouteConflict`); per-service `MaxConcurrent` returns `ErrServiceOverloaded` immediately; `UDPRelay` enforces `MaxSessions` (`512`) + `3x` anti-amplification. | Verified in `TestRuntimeKernel_FaultIsolationMeasuredRecoveryInvalidUpdateGuardAndZeroLeaks` and `TestMatched3WayLatencyPercentilesAndFairnessReport`. |

### 5.3 Fault Isolation, Measured Recovery & Zero-Leak Lifecycle Proof

Verified under `go test -race` in `TestRuntimeKernel_FaultIsolationMeasuredRecoveryInvalidUpdateGuardAndZeroLeaks`:

- **Sibling Fault Isolation**: Stopping `py-compute` caused `py-compute` calls to fail deterministically (`ErrServiceUnavailable`) while continuous concurrent Go HTTP, PHP `RawPress` HTTP, PHP `rawgo.bridge/v1`, and Python UDP traffic recorded **`0` sibling errors**.
- **Measured Recovery Latency**: `RestartService(ctx, "py-compute")` spawned a fresh supervised PID, passed `HELLO`/`HELLO_ACK` readiness on a fresh generation socket, and restored traffic in **`133.99 ms – 159.10 ms`**.
- **Non-Disruptive Rejection of Invalid / Incompatible Updates**: `5` consecutive invalid updates (untrusted `/bin/echo`, wrong SHA-256 digest, disallowed env var `LD_PRELOAD`, conflicting `/rawpress` prefix, and incompatible `rawgo.bridge/v99` worker) were all rejected pre-cutover with **`0` errors** on continuous `py-compute` traffic.
- **5-Cycle Restart & Clean Teardown**: After `5` full restart cycles + `Kernel.Shutdown(ctx)`, `ResourceSnapshot()` verified:
  - `ActiveChildPIDs`: `0` (`null`)
  - `UnixSocketFiles`: `0` (`null`)
  - `ActiveBridgePools`: `0`
  - `ActiveUDPSessions`: `0`
  - `UnifiedActiveTCPConns`: `0`

---

## 6. Matched 3-Way Benchmarks, Fairness & `pprof` Hotspot Analysis

All measurements were captured on the same machine (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, `darwin/amd64`, Go `1.27.3`, PHP `8.4.27`, Python `3.12.4`) with `GOWORK=off GOPROXY=off`.

### 6.1 End-to-End Latency Percentiles & Throughput (`TestMatched3WayLatencyPercentilesAndFairnessReport`, `-race`)

| Tier & Path | Throughput (`req/s`) | `p50` | `p95` | `p99` | Errors / Drops |
| :--- | ---: | ---: | ---: | ---: | ---: |
| **1. Direct Go `net/http`** (`127.0.0.1` baseline) | `1,697.9 req/s` | `513.9 µs` | `698.9 µs` | `3.68 ms` | `0` |
| **2. `rawgo-unified` `v0.2.0` Go HTTP** (shared TCP+UDP port) | `1,866.0 req/s` | `491.8 µs` | `728.7 µs` | `1.25 ms` | `0` |
| **2. `rawgo-unified` `v0.2.0` WebSocket RPC** (`/ws` on same port) | `1,646.1 req/s` | `566.8 µs` | `795.6 µs` | `867.1 µs` | `0` |
| **3. Bridged PHP `8.4.27` `RawPress` HTTP** (`unified` + `bridge.HTTPRelay` -> `php -S`) | `559.6 req/s` | `1.71 ms` | `2.57 ms` | `2.95 ms` | `0` |
| **3. Bridged PHP `8.4.27` `RawPHP` Binary `RBG1` Unix** (`stream_select` worker) | **`3,306.7 req/s`** | **`225.0 µs`** | **`381.4 µs`** | `1.47 ms` | `0` |
| **3. Bridged Python `3.12.4` Binary `RBG1` Unix** (multithreaded worker) | `1,992.4 req/s` | `480.4 µs` | `598.2 µs` | `1.13 ms` | `0` |
| **3. Bridged Python `3.12.4` UDP Collector** (`unified` + `bridge.UDPRelay` on same port) | **`3,808.4 req/s`** | **`239.9 µs`** | **`373.5 µs`** | `417.7 µs` | `0` (`0` UDP drops) |
| **Fairness: Go HTTP While `py-compute` Saturated** (`MaxConcurrent=4`, `6` stalled callers -> `2` `ErrServiceOverloaded` rejects) | `1,509.1 req/s` | `558.9 µs` | `694.6 µs` | `1.76 ms` | **`0` sibling errors** |

### 6.2 Go Benchmark & Allocation Comparison (`go test -bench=. -benchmem`, Non-Race)

| Benchmark Suite / Sub-Tier | Latency (`ns/op`) | Bytes / Op (`B/op`) | Allocs / Op (`allocs/op`) | Key Observation |
| :--- | ---: | ---: | ---: | :--- |
| `unified`: `BenchmarkClassifierOverhead_HTTP1` | `479.7 ns/op` | `208 B/op` | `4 allocs/op` | Sub-microsecond connection-open classification (paid once per keep-alive connection). |
| `unified`: `BenchmarkClassifierOverhead_TCPEnvelopeV1` | `705.1 ns/op` | `184 B/op` | `4 allocs/op` | Lock-free immutable prefix match + `PrebufferedConn` handoff. |
| `bridge`: `BenchmarkBridgeV1_EncodeDecodeFrame` | `492.1 ns/op` (`436.9 MB/s`) | `552 B/op` | `6 allocs/op` | 24-byte `"RBG1"` binary header + metadata + payload round-trip. |
| **HTTP Tier 1**: `1_DirectGo_HTTP` | `149,553 ns/op` (`149.6 µs`) | `6,017 B/op` | `68 allocs/op` | Direct `net/http` loopback baseline. |
| **HTTP Tier 2**: `2_UnifiedIngress_HTTP` | `174,959 ns/op` (`175.0 µs`) | `7,031 B/op` | `76 allocs/op` | `+25.4 µs` / `+8 allocs` over direct `net/http` while sharing port with WS, TCP, and UDP. |
| **HTTP Tier 3**: `3_Bridged_PHP84_RawPress_HTTP` | `694,956 ns/op` (`695.0 µs`) | `26,089 B/op` | `203 allocs/op` | Full HTTP reverse-proxy hop + header sanitization + PHP `8.4.27` `-S` execution. |
| **TCP/IPC Tier 1**: `1_DirectGo_TCP` | `39,457 ns/op` (`39.5 µs`) | **`0 B/op`** | **`0 allocs/op`** | Raw loopback TCP socket round-trip. |
| **TCP/IPC Tier 2**: `2_UnifiedIngress_CustomTCP` | `42,687 ns/op` (`42.7 µs`) | **`0 B/op`** | **`0 allocs/op`** | **`0 B/op`, `0 allocs/op`** steady-state after initial prefix classification (`+3.2 µs` vs raw socket). |
| **TCP/IPC Tier 3A**: `3A_UnifiedBridgeV1_GoWorker` | `112,228 ns/op` (`112.2 µs`) | `1,663 B/op` | `30 allocs/op` | Multiplexed `"RBG1"` over unified TCP port. |
| **TCP/IPC Tier 3B**: `3B_Bridged_PHP84_RBG1_Unix` | **`94,227 ns/op` (`94.2 µs`)** | **`1,023 B/op`** | **`16 allocs/op`** | **`~10,612 req/s`** to live PHP `8.4.27` over Unix socket (**7.37x faster** & **25.5x less memory** than PHP HTTP!). |
| **TCP/IPC Tier 3C**: `3C_Bridged_Python312_RBG1_Unix` | `290,023 ns/op` (`290.0 µs`) | `1,239 B/op` | `16 allocs/op` | Live Python `3.12.4` JSON stats compute over `"RBG1"` Unix socket. |
| **UDP Tier 1**: `1_DirectGo_UDP` | `66,410 ns/op` (`66.4 µs`) | `52 B/op` | `2 allocs/op` | Direct `net.PacketConn` loopback round-trip. |
| **UDP Tier 2**: `2_UnifiedIngress_UDP` | `115,355 ns/op` (`115.4 µs`) | `717 B/op` | `11 allocs/op` | Shared-port UDP prefix router + worker-pool dispatch. |
| **UDP Tier 3**: `3_UnifiedBridgeRelay_UDP` | `209,929 ns/op` (`209.9 µs`) | `815 B/op` | `16 allocs/op` | Shared-port UDP + bounded per-peer session table + upstream UDP worker hop (`+98 B/op`, `+5 allocs` for `UDPRelay`). |

### 6.3 CPU & Memory `pprof` Hotspot Summary

- **CPU Profile (`go tool pprof -top` across `4.96s` active samples)**:
  - `58.47%` `syscall.rawsyscalln` + `15.93%` `runtime.kevent` + `20.16%` `runtime.pthread_cond_signal/wait` = **`94.56%` kernel socket I/O and OS scheduler wakeup**.
  - `2.22%` `crypto/internal/fips140/sha256.blockAVX2` (SHA-256 binary/script verification during `ExecutableTrustPolicy` checks).
  - **Zero** user-space CPU bottlenecks in `primitives/unified` or `primitives/bridge`.
- **Allocation Profile (`go tool pprof -top -alloc_space`, `81.19 MB` total across all benchmarks)**:
  - Dominated by standard `net/http` header parsing (`net/textproto.readMIMEHeader` `9.86%`, `MIMEHeader.Set` `8.62%`, `bufio.NewReaderSize` `5.01%`, `net/url.parse` `4.93%`, `net/http.ReadResponse` `3.70%`).
  - `primitives/bridge.(*Client).Call` accounted for only **`3.70%`** (`1,023–1,239 B/op`, `16 allocs/op` per cross-language IPC call), and `primitives/unified` custom TCP ran with **`0 B/op`**.

---

## 7. Upgrade & Rollback Compatibility Path

- **`primitives/unified` (`v0.1.0` -> `v0.2.0`)**:
  - 100% source- and wire-compatible with `v0.1.0` callers (`unified.New`, `WithAddr`, `WithTLSConfig`, `HTTP()`, `WS()`, `TCP()`, `UDP()`, `DialTCP`, `DialWS`, `NewUDPClient` all preserved unchanged, verified by `examples/unified-showcase` and `mvc/unified_mvc_test.go`).
  - **Upgrade**: Update `require rawgo.local/primitives/unified v0.2.0` in `go.mod`; opt into `DiagnosticsConfig`, `ServerFirstFallbackTCPService`, `RegisterTLSALPNService`, or `UDPTruncatePolicy` only where needed.
  - **Rollback**: Consumers not calling new `v0.2.0` options can pin `v0.1.0` in `go.mod` without changing handler signatures or `RGTP`/`RGUP` wire envelopes.
- **`rawgo.bridge/v1` Wire Evolution & Rollback**:
  - Workers and hosts negotiate `contract: "rawgo.bridge/v1"` and explicit `capabilities` in `HELLO`/`HELLO_ACK`. Rolling back or upgrading a worker generation in `Kernel.RegisterOrUpdateService` stages `<service>-g<next>` in parallel; if the candidate speaks an incompatible major contract (`rawgo.bridge/v99`), `Kernel` aborts cutover and keeps the active `v1` generation serving with zero interruption.

---

## 8. Reproducible Verification Commands

```sh
# 1. Standalone primitive isolation proof (empty GOMODCACHE, GOWORK=off, GOPROXY=off, CGO_ENABLED=0, no siblings)
sh scripts/verify_isolation.sh acme unified bridge deploy pm waf telemetry quic

# 2. Pillar 1: rawgo-acme v0.1.0 + rawgo-unified v0.3.0 race suites & fuzzing
cd primitives/acme && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd primitives/unified && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd primitives/unified && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzClassifyTCPStreamAndBytePreservation -fuzztime=3s .

# 3. Pillar 2: rawgo-bridge v0.2.0 (Bidirectional RBG1 + FastCGI v1) race suite & fuzzing
cd primitives/bridge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd primitives/bridge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzFastCGICodec -fuzztime=3s .

# 4. Pillars 3 & 4: Enterprise Runtime Kernel (php-fpm, PHP/Python SDKs, Canary, WAF, ACME, QUIC, W3C Traces & Crash Recovery)
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 -v ./...
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo-runtime matrix
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo-runtime selfcheck

# 5. Pillar 5: deploy v0.2.0 (9 presets), MVC public-API composition & RawX Forge / Cloud / Console
cd primitives/deploy && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -run "TestMVCACMEAutoTLSFastCGIRelayAndHitlessExport|TestMVCBridgeUnifiedCompositionThroughPublicAPIs" .
cd examples/rawx-forge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd examples/rawx-cloud && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd examples/rawx-console && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...

# 6. Ecosystem zero-dependency & handoff audit
cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..
cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..
```

---

## 9. Five-Pillar Enterprise & Production-Grade Expansion

Building directly on the verified Gates 1–3 foundation above, five production-grade pillars were engineered and verified end-to-end with zero third-party dependencies:

### Pillar 1 — Automated RFC 8555 ACME TLS, Hitless Binary Upgrades & PROXY/QUIC Edge
- **[`rawgo.local/primitives/acme`](../primitives/acme) (`v0.1.0` — 289th Standalone Primitive)**:
  - Complete RFC 8555 ACME v2 client (`ES256` P-256 JWS `kid`/JWK signing, replay-nonce pool, directory discovery, account registration, order/authorization polling, CSR finalization, certificate chain download).
  - Supports **HTTP-01** (`HTTP01Handler`), **RFC 8737 TLS-ALPN-01** (`ALPNProtocol = "acme-tls/1"` with critical `id-pe-acmeIdentifier` `1.3.6.1.5.5.7.1.31` ASN.1 DER extension via `HandleTLSALPNConn`), and **DNS-01** (`DNS01Provider`).
  - Includes AES-256-GCM encrypted-at-rest `FileCertStore`, singleflight `Manager.GetCertificate(*tls.ClientHelloInfo)` with background renewal (`RenewBefore`), strict domain allowlisting, and an in-process RFC 8555 `LocalTestCA` for offline verification.
- **[`rawgo.local/primitives/unified`](../primitives/unified) (`v0.3.0`)**:
  - **Hitless Zero-Downtime Socket Handoff**: `ExportListenerFiles()` (`dup(2)` clear-`FD_CLOEXEC`), `StartInheritedFiles` / `ServeInheritedFiles`, and Unix domain socket `SCM_RIGHTS` descriptor passing (`SendListenersUnix` / `RecvListenersUnix`) so a replacement binary inherits live TCP + UDP sockets with `0` dropped packets or connections.
  - **Fail-Closed PROXY Protocol v1 & v2**: `ProxyProtocolConfig` (`TrustedCIDRs`, `RequireHeader`) parses HAProxy/NLB `PROXY TCP4/TCP6` text headers and `\r\n\r\n\x00\r\nQUIT\n` binary v2 headers prior to TLS/protocol classification while rejecting untrusted spoofed PROXY prefixes (`ReasonProxyProtocolRejected`).
  - **Dynamic `TLSConfig.GetCertificate` & Shared-Port QUIC Demultiplexing**: `TLSConfig.GetCertificate` wires `acme.Manager.GetCertificate` directly into unified TLS Listeners, while `RegisterQUICService` demultiplexes RFC 9000 QUIC Long/Short Header datagrams (`0x40` fixed bit, non-collision with `"RGUP"`/`"UTEL"`) on the exact same UDP port.

### Pillar 2 — Native FastCGI v1 (`php-fpm`), Bidirectional `"RBG1"` Callbacks & Guest SDKs
- **[`rawgo.local/primitives/bridge`](../primitives/bridge) (`v0.2.0`)**:
  - **Bidirectional `"RBG1"` (`WireMinorVersion = 1`, `CapBidirectional = "bidirectional"`)**: Guest workers (`PHP`, `Python`, `Go`) invoke Go host services (`CallContext.CallPeer(ctx, op, headers, payload)`) over the **same active socket** using odd server-initiated correlation IDs while the Go request is still in flight (`ClientConfig.HostHandler`, `HostCallbacksHandled` metric).
  - **Native FastCGI v1 (`FastCGIRelay` & `FastCGIServer`)**: Pure-Go binary FastCGI record engine (`FCGI_BEGIN_REQUEST`, `FCGI_PARAMS`, `FCGI_STDIN`, `FCGI_STDOUT`, `FCGI_STDERR`, `FCGI_END_REQUEST`) with `FCGI_KEEP_CONN` connection pooling, `HTTP_PROXY` (`httpoxy`) stripping, path-traversal confinement, W3C `HTTP_TRACEPARENT` propagation, streaming flush support, and `StageDispatchedUncertain` non-replay discipline.
- **Reusable Zero-Dependency Guest SDKs**:
  - **PHP SDK** ([`examples/rawgo-runtime/sdk/php/RawGoBridge.php`](../examples/rawgo-runtime/sdk/php/RawGoBridge.php)): `stream_select()` multi-connection multiplexer supporting concurrent pooled `ClientPool` sockets, unary + streaming handlers, W3C `traceparent`, and `$ctx->callHost(...)` callbacks into Go.
  - **Python SDK** ([`examples/rawgo-runtime/sdk/python/rawgo_bridge.py`](../examples/rawgo-runtime/sdk/python/rawgo_bridge.py)): Synchronous threaded + `asyncio` servers, cooperative `FrameCancel`, W3C `traceparent` child span reporting, and `ctx.call_host(...)` / `await ctx.call_host(...)`.

### Pillar 3 — Durable Runtime Control Plane, Worker Pool Scaling & Progressive Canary Rollouts
- **[`examples/rawgo-runtime/kernel/enterprise.go`](../examples/rawgo-runtime/kernel/enterprise.go)**:
  - **Multi-Worker Replica Pools & Hitless Recycling**: `ServiceSpec.Replicas` (`N` supervised sockets/ports with round-robin `atomic.Pointer[bridge.ClientPool]` dispatch) and `MaxRequestsPerWorker` hitless background worker replacement eliminating PHP/Python long-lived memory drift.
  - **Real `php-fpm` Supervision (`ServiceModeFastCGI`)**: Verified live against `/usr/local/opt/php@8.4/sbin/php-fpm` (`sapi: "fpm-fcgi"`) over `0600` Unix sockets alongside `RawPHP` and `RawPy` `"RBG1"` SDK workers.
  - **Bidirectional Go Host Service Registry**: `RegisterHostService` + built-in `host.kv.put`/`get`/`delete` (backed by `primitives/store`), `host.discovery.resolve`, and `host.telemetry.span`.
  - **Crash-Surviving State & Orphanless PID Adoption**: `Kernel.Detach(ctx)` + `RecoverPersistedServices(ctx, ...)` persists specs in `store.DB` and adopts surviving worker PIDs via `pm.Supervisor.RecoverAndReconcileWithSecrets` without restarting healthy child processes.
  - **Weighted Canary Rollouts & Auto-Rollback**: `StageCanary`, `SetCanaryWeight`, `PromoteCanary`, and `RollbackCanary` using golden-ratio coprime stride routing (`(seq * 6183) % 10000 < weightBps`) and `resilience.CircuitBreaker` automatic rollback on SLO error-rate or `StageDispatchedUncertain` breaches.
  - **Scoped-Token Control Plane Admin API**: Mounted under `/_runtime/v1/*` with Shamir-unsealed `primitives/vault` tokens and `primitives/access` RBAC (`runtime:read`, `runtime:write`, `runtime:canary`).

### Pillar 4 — Cross-Language W3C Distributed Tracing, Edge L7 WAF & ACME/QUIC Runtime Wiring
- Propagates a single W3C `traceparent` across Go `unified` ingress -> PHP-FPM (`HTTP_TRACEPARENT`) -> PHP `"RBG1"` SDK -> Go `host.kv.*` callback -> Python `"RBG1"` SDK, assembling unified `TraceWaterfall`s (`BuildTraceWaterfall`), interactive SVG flamegraphs (`RenderTraceFlamegraphSVG`), and OTLP/JSON exports (`ExportTraceOTLPJSON`).
- Integrates `primitives/waf` (`EnableWAF`) at the unified HTTP ingress (blocking SQLi/XSS/path-traversal with `403` before reaching PHP/Python), `acme.Manager` (`TLS-ALPN-01` + `HTTP-01`), and `quic.Multiplexer` (`EnableQUIC`) on the shared UDP port.

### Pillar 5 — End-to-End `RawX` Ecosystem & MVC Integration
- **`primitives/deploy` (`v0.2.0`)**: Expanded `BuiltinProfileCatalog()` to **9 versioned `rawx.profile/v1` presets**, adding `rawpress-fcgi/v1`, `rawphp-bridge/v1`, and `rawpy-bridge/v1`, plus `"php-fpm"` and `"python3"` host toolchain probing (`ProbeHostCapabilities`).
- **`mvc` (`mvc/acme_and_fastcgi_mvc.go`)**: Integrated all **289** standalone primitives (`mvc.IntegratedPrimitives()`), adding `NewACMEUnifiedServer`, `MountBridgeFastCGIRoute`, and `ExportUnifiedListeners` (`TestMVCACMEAutoTLSFastCGIRelayAndHitlessExport`).
- **`examples/rawx-forge`, `examples/rawx-cloud` & `examples/rawx-console`**: Verified attested `rawpress-fcgi/v1` and `rawpy-bridge/v1` builds/bundles in Forge and Cloud, and added the live **Polyglot Runtime & W3C Traces** tab, SVG flamegraph, progressive canary controls, and edge WAF telemetry to the WCAG 2.2 AA `RawX Operator Console` (`100/100` `AuditComponentHTML`, `0` violations).

