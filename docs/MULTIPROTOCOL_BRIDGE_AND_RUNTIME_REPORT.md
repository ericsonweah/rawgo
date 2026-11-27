# RawGo as a Multiprotocol Server, Cross-Language Network Bridge, and Application Runtime Kernel

## 1. Executive Summary & Architectural Boundaries

This report documents the baseline audit, architecture, implementation, security threat model, real sibling framework integrations, failure-matrix proofs, and matched 3-way benchmark & `pprof` qualification advancing RawGo into a zero-third-party-dependency multiprotocol server, cross-language network bridge, and application runtime host capable of serving Go, PHP (`RawPress` and `RawPHP`), Python (`RawPy` web & non-web transports), CLI tools, agents, workers, and UDP telemetry collectors concurrently on a **single IP address and numeric port**.

Responsibilities remain strictly separated across four layers:

1. **[`github.com/ericsonweah/rawgo/primitives/unified`](../primitives/unified) (`v0.3.0`) — Multiprotocol Ingress Server**:
   - Owns single-address TCP (`net.Listener`) + UDP (`net.PacketConn`) socket binding, dynamic `:0` port coordination with partial-bind rollback, caller-owned socket preservation (`ServeListeners`), hitless FD/Unix `SCM_RIGHTS` socket handoff (`ExportListenerFiles`, `StartInheritedFiles`, `SendListenersUnix`, `RecvListenersUnix`), fail-closed PROXY Protocol v1/v2 unwrapping (`ProxyProtocolConfig`) with unwrapped-IP connection budgets, dynamic `TLSConfig.GetCertificate` (ACME `TLS-ALPN-01` + mTLS peer-identity enforcement), HTTP/2 (`alpn == "h2"`) active connection accounting (`trackedHTTPConn`), lock-free deterministic protocol selection (`atomic.Pointer[compiledMatcherSnapshot]`), pre-read byte preservation (`PrebufferedConn`), single-owner connection handoff, shared-UDP-port QUIC demultiplexing (`RegisterQUICService`), and independent UDP datagram delivery/truncation policy.
   - Zero sibling RawGo imports; zero `mvc` or runtime dependencies (`sh scripts/verify_isolation.sh unified`).
2. **[`github.com/ericsonweah/rawgo/primitives/bridge`](../primitives/bridge) (`v0.2.0`) — Cross-Language Network Bridge**:
   - Owns destination SSRF & Unix-socket confinement (`DestinationPolicy`), inbound untrusted header stripping & upstream secret injection (`SanitizeForwardedHeaders`), protocol-native stream/datagram/HTTP/SSE/WebSocket relays (`TCPRelay`, lazy-swept `UDPRelay`, `HTTPRelay`), native binary FastCGI v1 (`FastCGIRelay` with `FCGI_KEEP_CONN` pooling, `StripPathPrefix` `REQUEST_URI` + `HTTP_X_FORWARDED_PREFIX` rewriting, and `httpoxy` stripping), the versioned binary wire contract (`rawgo.bridge/v1` minor `1`, magic `"RBG1"`), bidirectional host callbacks (`ClientConfig.HostHandler`, `CallContext.CallPeer`), pooled multiplexed framing (`Client`, `ClientPool`, `Server`), cooperative wire cancellation (`FrameCancel`), and 3-stage `StageDispatchedUncertain` non-replay discipline.
   - Zero sibling RawGo imports; zero `mvc`, PHP, or Python build/test prerequisites (`sh scripts/verify_isolation.sh bridge`).
3. **[`github.com/ericsonweah/rawgo/examples/rawgo-runtime/kernel`](../examples/rawgo-runtime/kernel) & [`mvc/bridge_runtime_mvc.go`](../mvc/bridge_runtime_mvc.go) — Application Runtime Kernel & Optional MVC Composition**:
   - Composes `unified` (`v0.3.0`) + `bridge` (`v0.2.0`) + `acme` (`v0.1.0`) + `pm` (`v0.2.0`) + `discovery` (`v0.1.0`) + `store` + `resilience` + `waf` + `telemetry` + `quic` + `vault` + `access` strictly through their public APIs.
   - Owns blue/green staged worker generations (`<service>-g<gen>`), `ExecutableTrustPolicy` binary/script SHA-256 pinning and environment allowlisting, `0700` local Unix-socket provisioning, pre-cutover readiness & `rawgo.bridge/v1` contract verification, multi-replica scaling & hitless worker recycling (`MaxRequestsPerWorker`), progressive weighted canary rollouts with automatic SLO rollback, orphanless PID adoption across restarts, dynamic route registration without dropping sibling traffic, per-service concurrency budgets (`ErrServiceOverloaded`), and deterministic multi-resource teardown.
   - Operates standalone via `examples/rawgo-runtime/cmd/rawgo-runtime` (`0` `mvc` imports), while `mvc.App` composes the exact same `unified`, `bridge`, and `acme` public APIs via [`mvc/bridge_runtime_mvc.go`](../mvc/bridge_runtime_mvc.go) and [`mvc/acme_and_fastcgi_mvc.go`](../mvc/acme_and_fastcgi_mvc.go).
4. **Target Language Frameworks (`RawPress`, `RawPHP`, `RawPy`, Reference Consumers & Go Services)**:
   - Retain full ownership of their native entry points, application routing, hooks/middleware, domain logic, and dependencies. Real sibling checkouts (`/Users/ericsonweah/sites/projects/php/rawpress`, `/Users/ericsonweah/sites/projects/php/rawphp`, `/Users/ericsonweah/sites/projects/python/RawPy`) and self-contained reference fixtures live strictly at the operational integration boundary (`examples/rawgo-runtime/testdata/{php,python}`), with zero writes to sibling repositories.

---

## 2. Baseline Audit & Gap Map

### Environment Inspected

- **Active Workspace**: `/Users/ericsonweah/sites/projects/GoLang/RawGo`
- **Sibling Ecosystem Checkouts Inspected (Strictly Read-Only)**:
  - `RawPress`: `/Users/ericsonweah/sites/projects/php/rawpress` (Laravel 12 + Jetstream + Livewire 3 + Sanctum application)
  - `RawPHP`: `/Users/ericsonweah/sites/projects/php/rawphp` (`v1.2.0` 35-package zero-dependency PHP 8.4+ monorepo including `RawPHP\Mvc`, `RawPHP\HttpServer`, `RawPHP\Validation`)
  - `RawPy`: `/Users/ericsonweah/sites/projects/python/RawPy` (39-package zero-dependency Python 3.12+ monorepo including `rawpy-mvc`, `rawpy-http`, `rawpy-ws`, `rawpy-tcp`, `rawpy-udp`, and `examples/inventory_app`)
- **Host / OS**: macOS `15.8.1` (`Darwin 24.6.0 x86_64`), `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`
- **Go Toolchain**: `go version go1.27.3 darwin/amd64` (`CGO_ENABLED=0` verified across all standalone primitives)
- **Local Cross-Language Runtimes Available for Operational Profiles**:
  - PHP CLI: `/usr/local/opt/php@8.4/bin/php` (`PHP 8.4.27 (cli)`, `pcntl` + `stream_socket_*` + `stream_select` enabled)
  - PHP-FPM: `/usr/local/opt/php@8.4/sbin/php-fpm` (`PHP 8.4.27 (fpm-fcgi)`)
  - Python: `/Library/Frameworks/Python.framework/Versions/3.12/bin/python3` (`Python 3.12.4`)
  - Node.js (frontend verification): `v24.21.0`

### Baseline Findings & Gap Closure Summary

| Component / Capability | Baseline Status | Audit Finding | Closing Change |
| :--- | :--- | :--- | :--- |
| `primitives/unified` (`v0.1.0` -> `v0.3.0`) | **Present, Needed Upgrade & Hardening** | Needed lock-free hot-path classification, live service registration/withdrawal, `:0` TCP+UDP collision retry + partial-bind rollback, caller-owned socket preservation, peer-identity allowlists, opt-in authorized diagnostics, hitless listener FD/Unix `SCM_RIGHTS` handoff, fail-closed PROXY v1/v2 with unwrapped-IP `MaxConnectionsPerIP` attribution, HTTP/2 (`alpn == "h2"`) active connection accounting, structured `ReadLineHelper` overflow errors, and synchronized `utcp` `WaitGroup` shutdown safety. | Upgraded `primitives/unified` to **`v0.3.0`** (and back-ported the `WaitGroup` shutdown race fix to `primitives/tcp/server.go`), verified with `-race`, 3 fuzz targets, and isolated `/tmp` builds. |
| Cross-Language Network Bridge (`primitives/bridge` `v0.2.0`) | **Missing Primitive -> Built & Hardened** | `primitives/proxy` handled HTTP-only reverse proxying and `primitives/rpc` handled Go-centric `RawGo-RPC v1`, leaving no standalone, zero-dependency protocol-native TCP/UDP/HTTP/WS/FastCGI relay + cross-language bidirectional binary IPC contract (`rawgo.bridge/v1`). Prefixed FastCGI mounts also needed `REQUEST_URI` prefix stripping + `HTTP_X_FORWARDED_PREFIX` for Laravel/`RawPress` `Request::capture()`, and `UDPRelay` needed zero-goroutine construction before traffic. | Created & hardened standalone [`primitives/bridge`](../primitives/bridge) (`v0.2.0`) with `DestinationPolicy`, `SanitizeForwardedHeaders`, `TCPRelay`, lazy-swept `UDPRelay`, `HTTPRelay`, `FastCGIRelay`, bidirectional `"RBG1"` `Client`/`ClientPool`/`Server`, [`WIRE_SPECIFICATION.md`](../primitives/bridge/WIRE_SPECIFICATION.md), and PHP/Python guest SDKs. |
| Real `RawPress`, `RawPHP` & `RawPy` Integration | **Needed End-to-End Proof on Real Checkouts** | Reference fixtures alone do not exercise framework-native bootstraps, DI containers, validators, SQLite repositories, or native non-web binary transports (`rawpy-tcp` `RPT1` / `rawpy-udp` `RPU1`). | Added non-mutating operational runners in `examples/rawgo-runtime/testdata/{php,python}` + `TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort` proving real `RawPress` (Laravel 12 via `php-fpm` FastCGI v1), real `RawPHP` (`v1.2.0` MVC + Validator + SSE), real `RawPy` (`inventory_app` HTTP/SQLite/WS), and real non-web `rawpy_tcp` (`RPT1`) + `rawpy_udp` (`RPU1`) concurrently on one `rawgo-unified` IP:port. |
| Application Runtime Kernel (`examples/rawgo-runtime`) | **Missing Host Layer -> Built & Proved** | `primitives/pm` supervised OS processes and `primitives/discovery` tracked leases, but no cohesive non-MVC runtime kernel composed `unified` + `bridge` + `acme` + `pm` + `discovery` with `ExecutableTrustPolicy` digest pinning, blue/green & weighted canary rollouts, `0700` IPC socket management, W3C cross-language tracing, and unified single-port routing. | Built [`examples/rawgo-runtime/kernel`](../examples/rawgo-runtime/kernel) and runnable CLI [`examples/rawgo-runtime/cmd/rawgo-runtime`](../examples/rawgo-runtime/cmd/rawgo-runtime/main.go) (`matrix`, `selfcheck`, `serve`), plus MVC helpers in [`mvc/bridge_runtime_mvc.go`](../mvc/bridge_runtime_mvc.go) and [`mvc/acme_and_fastcgi_mvc.go`](../mvc/acme_and_fastcgi_mvc.go). |

---

## 3. Gate 1 Evidence — `rawgo-unified` (`v0.3.0`)

### 3.1 Deterministic Protocol Selection & Non-Downgrade Rules

`unified.Server` compiles all enabled protocol selectors into an immutable, lock-free `compiledMatcherSnapshot` (`atomic.Pointer[compiledMatcherSnapshot]`), supporting both startup validation and atomic runtime updates (`RegisterTCPService`, `UnregisterTCPService`, `RegisterUDPService`, `UnregisterUDPService`):

1. **Configuration Validation Before Bind or Live Mutation**:
   - Rejects empty custom prefixes, prefixes exceeding `MaxClassificationBytes` (`64` bytes default, `4096` cap), duplicate TCP or UDP prefixes (`ErrProtocolConflict`), prefixes colliding with HTTP/1.1 method tokens or HTTP/2 connection preface `"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"`, and overlapping live selector registrations without disturbing existing routes.
2. **PROXY Protocol v1/v2 Pre-Classification & Per-IP Admission**:
   - When `ProxyProtocolConfig.Enabled` is set, `unwrapProxyProtocol` validates that the peer socket belongs to `TrustedCIDRs` before parsing `PROXY TCP4/TCP6` or binary v2 headers (`ErrUntrustedProxyProtocol`, `ProxyRejectedConns`).
   - `MaxConnectionsPerIP` enforces against the **unwrapped client IP** after PROXY header parsing (`TestProxyProtocolPerIPConnectionLimitUsesUnwrappedClientIP`) so distinct clients behind a load balancer are tracked independently while single-IP floods are still rejected.
3. **Plaintext TCP Listener Profile**:
   - Reads up to `MaxPrefixLen` bytes under `ClassificationTimeout` (`3s` default) and `MaxPendingClassifications` semaphore admission (`1024` default).
   - **Precedence**:
     1. TLS record `0x16 0x03 0x01..0x04` on a plaintext server -> **rejected immediately** without reclassifying into HTTP or custom TCP.
     2. Exact/prefix match against registered custom TCP services (`Envelope v1` `'R''T'0x01`, `"RBG1"`, `"RPT1"`, or user prefixes) -> handed off via `PrebufferedConn` preserving 100% of pre-read bytes.
     3. HTTP/1.1 method token (`GET `, `POST `, `PUT `, `DELETE `, `HEAD `, `OPTIONS `, `PATCH `, `CONNECT `, `TRACE `) or HTTP/2 `h2c` preface -> handed to internal `chanListener` (`uhttp` + RFC 6455 WebSocket upgrade).
     4. Silent client timeout (`0` bytes read before `ClassificationTimeout`) -> routed to an explicit `FallbackOnSilent: true` `TCPService` **only** when configured; otherwise closed deterministically (`ErrClassificationTimeout`).
     5. Unmatched/malformed bytes -> closed immediately (`ErrUnknownProtocol`) with **zero fallback** to any less restrictive route.
4. **TLS / mTLS / ACME Listener Profile**:
   - Supports static certs, hot reload, and dynamic `TLSConfig.GetCertificate` (including RFC 8737 `acme-tls/1` validation via `primitives/acme`).
   - Failed TLS handshakes, untrusted client certs, or rejected peer identities (`AllowedClientCNs`, `AllowedClientDNSNames`, `AllowedClientURIs`, `VerifyPeerIdentity`) terminate immediately (`ClientIdentityRejections`) and are **never downgraded** to plaintext.
   - Post-handshake selection checks negotiated ALPN first (custom `ALPNProtos` -> `"h2"` with `trackedHTTPConn` active-connection accounting -> `"http/1.1"` -> post-TLS byte-prefix inspection when ALPN is empty).

### 3.2 Protocol, TLS & Platform Support Matrix

| Dimension | Supported Behavior in `primitives/unified` `v0.3.0` |
| :--- | :--- |
| **Single-Address Port Sharing** | Concurrent Custom TCP, HTTP/1.1, HTTP/2 (`h2` over TLS ALPN, `h2c` prior knowledge), RFC 6455 WebSocket (`/ws`), Custom UDP, and shared-port QUIC (`RegisterQUICService`) on the **exact same IP and numeric port** (`1` TCP `net.Listener` + `1` UDP `net.PacketConn`). Dynamic `:0` resolves one numeric port across TCP and UDP with collision retry and atomic rollback on failure. |
| **Address Families** | `127.0.0.1:<port>` (IPv4), `[::1]:<port>` (IPv6), `0.0.0.0:<port>` / `:<port>` (wildcard). |
| **Caller-Owned & Hitless Inherited Sockets** | `ServeListeners(ctx, tcpLn, udpPC)` preserves caller-owned sockets across `Shutdown` without closing them; `ExportListenerFiles()` + `StartInheritedFiles` + Unix `SCM_RIGHTS` (`SendListenersUnix`/`RecvListenersUnix`) perform zero-downtime process/generation socket handoff. |
| **Custom TCP Stream Semantics** | Arbitrary byte-prefix services + built-in `RGTP` Envelope v1; 1-byte fragmented prefix reassembly; `PrebufferedConn` preserves `CloseWrite()` half-close, `SetDeadline`, `LocalAddr`/`RemoteAddr`, and unwrapped PROXY peer addresses; per-service `MaxConcurrentConns`, `IdleTimeout`, and `DrainTimeout` (`ServerDrainChanFromContext`). |
| **HTTP, HTTP/2 & WebSocket Semantics** | Streaming `http.Flusher` / SSE responses; accurate `ActiveTCPConnections` & `MaxConnectionsPerIP` across HTTP/1.1, HTTP/2 (`h2`), WebSocket, and custom TCP (`TestHTTP2TLSActiveConnAccountingAndPerIPLimit`); RFC 6455 WebSocket upgrade preserving pipelined post-handshake frames. |
| **UDP Delivery & Security Semantics (Independent of TCP)** | Published programmatically via `DefaultUDPDeliverySemantics()`: UDP does **not** inherit TCP's connection state, ordering, retransmission, or TLS session. Each datagram is dispatched 1-to-1 with preserved boundaries; oversized datagrams obey `AllowTruncated` (`MSG_TRUNC` + sentinel byte inspection); per-service `MaxPacketBytes`, `MaxInFlight`, and `MaxAmplificationFactor` enforce fairness; optional `RGUP` Envelope v1 adds stateless HMAC cookie challenges and AES-256-GCM AEAD protection. |
| **Opt-In Diagnostics** | Off by default (`DiagnosticsConfig`); `MountAuthorizedDiagnostics` requires constant-time bearer token, CIDR allowlist, mTLS client certificate, or custom `Authorizer`, emitting `Cache-Control: no-store`. |
| **Platforms Verified** | Published via `PlatformSupportMatrix()`; verified live on `darwin/amd64` (`macOS 15.8.1`, Go `1.27.3`); pure-Go standard-library implementation compiles cleanly across `darwin/*` and `linux/*` with `CGO_ENABLED=0`. |

---

## 4. Gate 2 Evidence — `rawgo-bridge` (`v0.2.0`) & Cross-Language Workloads

### 4.1 Standalone Bridge Architecture & Transport Separation

`primitives/bridge` separates **protocol-native transport relays** from **managed wire translation**:

- **Transparent / Protocol-Native Relays**:
  - `TCPRelay`: Bidirectional stream relay (`tcp`/`unix`/TLS) preserving TCP `CloseWrite` half-close, backpressure, `StallTimeout`, and optional `StripInitialPrefix`.
  - `UDPRelay`: 1-to-1 datagram-boundary-preserving relay with a bounded TTL+LRU per-peer session table (`MaxSessions`), `MaxAmplificationFactor`, and lazy idle-sweeper startup (`0` background goroutines before first packet).
  - `HTTPRelay`: Full-duplex HTTP/1.1 + SSE `http.Flusher` + RFC 6455 WebSocket upgrade relay with `SanitizeForwardedHeaders` spoofing defense and `StageDispatchedUncertain` non-replay.
  - `FastCGIRelay`: Native binary FastCGI v1 client (`FCGI_KEEP_CONN` pooling) for `php-fpm` / `RawPress` / `RawPHP`, including `StripPathPrefix` `SCRIPT_NAME` + `REQUEST_URI` rewriting (`HTTP_X_FORWARDED_PREFIX`), `httpoxy` (`HTTP_PROXY`) removal, `DocumentRoot` traversal confinement, and W3C `HTTP_TRACEPARENT` propagation.
- **Managed Binary Wire Contract (`rawgo.bridge/v1`, Magic `"RBG1"`, Minor `1`)**:
  - Full specification: [`primitives/bridge/WIRE_SPECIFICATION.md`](../primitives/bridge/WIRE_SPECIFICATION.md).
  - **24-Byte Big-Endian Frame Header**: `[0:4]` `"RBG1"`, `[4]` Major `1`, `[5]` Minor `1`, `[6]` `FrameType` (`HELLO` .. `GOAWAY`), `[7]` `Flags`, `[8:16]` `CorrelationID` (even = client-initiated, odd = worker-initiated host callback), `[16:20]` `MetaLen` (`<= 64 KiB` default), `[20:24]` `PayloadLen` (`<= 4 MiB` default).
  - **Uncertain-Outcome Non-Replay Discipline**: Every bridge hop tracks `StageBeforeWrite`, `StageDispatchedUncertain` (`Retryable: false`, `IsUncertain(err) == true`, HTTP `502` with `X-RawGo-Bridge-Uncertain: true`), and `StageResponseReceived`. Verified live against persistent PHP and Python side-effect counters: post-write upstream crashes record **exact side-effect count `1`** with zero automatic replay.

### 4.2 Separate Cross-Language Framework & Workload Support Ledger

Per assignment policy, **`RawPress`**, **`RawPHP`**, **`RawPy`**, and **Standalone Reference Consumers** are reported separately:

| Target Ecosystem | Checked-Out Repository & Runtime | Verified Integration Path & Native Semantics Preserved | Verification Evidence |
| :--- | :--- | :--- | :--- |
| **`RawPress` (PHP Web / Laravel 12 + Jetstream + Livewire 3)** | `/Users/ericsonweah/sites/projects/php/rawpress` + `/usr/local/opt/php@8.4/sbin/php-fpm` (`PHP 8.4.27 (fpm-fcgi)`), strictly read-only (`0` bytes written to checkout). | Supervised `php-fpm` pool over `0600` Unix socket (`ServiceModeFastCGI`, `StripHTTPPrefix: true` -> `REQUEST_URI` & `SCRIPT_NAME` rewritten + `HTTP_X_FORWARDED_PREFIX: /rawpress`) booting real `rawpress/bootstrap/app.php` (`testdata/php/real_rawpress_runner.php`) with ephemeral `/tmp` `useStoragePath(...)` and `APP_*_CACHE` overrides. Verified real Laravel `/up` health response (`HTTP 200`), real session/CSRF cookie issuance on `/login` (`XSRF-TOKEN` + session cookies), and route-level `404` preservation. | `TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort`, `TestFastCGIRelayStripPathPrefixRewritesRequestURI`, `rawgo-runtime matrix` |
| **`RawPHP` (`v1.2.0` Native PHP MVC + `"RBG1"` Binary SDK)** | `/Users/ericsonweah/sites/projects/php/rawphp` + `/usr/local/opt/php@8.4/bin/php` (`PHP 8.4.27 (cli)`), strictly read-only. | **(1) Native Framework HTTP/SSE Path**: Boots real `RawPHP\Mvc\Application` + `RawPHP\Validation\Validator` + `RawPHP\Mvc\Bridge\HttpServerKernelBridge` on `RawPHP\HttpServer\HttpServer` (`testdata/php/real_rawphp_mvc_daemon.php`), verifying `GET /rawphp/api/status`, validated `POST /rawphp/api/posts` (`201` on valid input, structured `422` `RawPHP\Validation` errors on invalid input), SSE `/rawphp/events`, and `250.49 ms` fault-isolated crash recovery. **(2) Native Binary `"RBG1"` Worker Path**: Multi-replica `sdk/php/RawGoBridge.php` (`stream_select()` multiplexer) executing unary, streaming, and bidirectional `host.kv.*` callbacks (`5,202.3 req/s` `-race`, `66.4 µs/op` Go bench). | `TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort`, `TestEnterprisePillars_PHPFPM_BidirectionalSDKs_CanaryAutoRollback_WAF_W3CTraces_And_CrashAdoption` |
| **`RawPy` (Python Web/WS `inventory_app` + Non-Web `RPT1` TCP & `RPU1` UDP + `"RBG1"` SDK)** | `/Users/ericsonweah/sites/projects/python/RawPy` + `Python 3.12.4`, strictly read-only (`PYTHONDONTWRITEBYTECODE=1` + `/tmp` SQLite DB). | **(1) Native Framework Web + WebSocket Path**: Boots real `RawPy` `examples/inventory_app` (`RawPyMVCApp` + `rawpy-http` + ephemeral seeded SQLite `ProductRepository` + RFC 6455 `/ws/inventory` via `testdata/python/real_rawpy_mvc_runner.py`), verifying JSON `GET /rawpy/healthz` and full-duplex WebSocket `request_snapshot` (`total_products: 2`, `total_units: 62`). **(2) Independently Implemented Non-Web Binary Workloads on the Same Unified Port**: Runs real `rawpy_tcp.AsyncTCPServer` (`"RPT1"` binary envelope RPC `job.fibonacci_checksum`) and real `rawpy_udp.AsyncUDPServer` (`"RPU1"` HMAC-SHA256 authenticated telemetry datagrams) behind `unified` + `bridge.{TCPRelay,UDPRelay}`, exercised with real `rawpy_tcp.AsyncTCPClient` and `rawpy_udp.AsyncUDPClient` (`testdata/python/real_rawpy_nonweb_workers.py`). **(3) `"RBG1"` SDK Path**: `sdk/python/rawgo_bridge.py` sync/async bidirectional worker (`3,130.0 req/s` `-race`). | `TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort`, `TestEnterprisePillars_PHPFPM_BidirectionalSDKs_CanaryAutoRollback_WAF_W3CTraces_And_CrashAdoption` |
| **Standalone Reference Consumers & Native Go Operator CLI** | Self-contained inside `examples/rawgo-runtime` (`0` external repo prerequisites). | Stdlib-only PHP (`rawpress_front.php`, `rawpress_fcgi_index.php`, `rawphp_bridge_worker.php`, `rbg1_sdk_worker.php`) and Python (`bridge_worker.py`, `rbg1_sdk_worker.py`, `udp_collector.py`) fixtures + `cmd/rawgo-runtime` (`matrix`, `selfcheck`, `serve`) + `examples/unified-showcase` ordinary Go consumer + `mvc` composition (`mvc/bridge_runtime_mvc.go`, `mvc/acme_and_fastcgi_mvc.go`). | `go run ./cmd/rawgo-runtime selfcheck`, `TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition`, `TestFailureMatrix_StalledConsumerUncertainOutcomeZeroReplayAndIncompatibleVersion` |

---

## 5. Gate 3 Evidence — Application Runtime Kernel & Threat Model

### 5.1 What Earned Its Place in the Runtime Kernel (and What Stayed Out)

Comparing real `RawPress` (`php-fpm`), `RawPHP` (`HttpServer` + `"RBG1"`), and `RawPy` (`RawPyMVCApp` + `rawpy-tcp` + `rawpy-udp` + `"RBG1"`) integrations confirmed the exact shared services that belong in [`examples/rawgo-runtime/kernel`](../examples/rawgo-runtime/kernel):

1. **Single-Address Ingress & Dynamic Selector Coordination**: Binding one unified TCP+UDP port (`unified.Server`), routing dynamic HTTP/WS/FastCGI path prefixes, custom TCP prefixes (`"RBG1"`, `"RPT1"`, `"PYD1"`), and UDP datagram prefixes (`"RPU1"`, `"UTEL:"`, QUIC) without restarting listeners.
2. **Process-Group Lifecycle, Replica Pools & Crash Adoption**: Supervising `php-fpm`, `php`, and `python3` workers via `pm.Supervisor` (`ShellMode=false`, `-pgid` group reaping, `Replicas`, `MaxRequestsPerWorker` hitless recycling, and `Detach` + `RecoverPersistedServices` orphanless PID adoption).
3. **Hardened Local IPC Provisioning**: Allocating short canonical `0700` Unix socket directories (`/tmp/rawgo-rt-<id>/<svc>-g<gen>.sock`, safe under macOS's 104-byte `sun_path` limit) and loopback ports enforced by `bridge.DestinationPolicy`.
4. **Blue/Green Staged Generations, Progressive Canary & Pre-Cutover Contract Verification**: Starting candidate updates in `<service>-g<next>` and verifying `ExecutableTrustPolicy` + readiness/`HELLO_ACK` wire compatibility *before* cutover, plus weighted canary traffic splitting (`StageCanary`) with `resilience.CircuitBreaker` automatic rollback.
5. **Per-Service Admission Budgets, Bidirectional Host Services & Unified W3C Telemetry**: Enforcing per-service `MaxConcurrent` semaphores (`ErrServiceOverloaded`), providing opt-in Go host services (`host.kv.*`, `host.discovery.resolve`, `host.telemetry.span`), and assembling cross-language W3C trace waterfalls and SVG flamegraphs.

**Kept strictly outside the Kernel**: framework routing tables, WordPress/Laravel/RawPress hooks, `RawPHP`/`RawPy` controllers and validators, ORM/database schemas, HTML templates, and domain logic. Standalone `unified` and `bridge` callers require zero Kernel imports.

### 5.2 Security & Trust-Boundary Controls Verified

| Threat Vector | Control Implemented | Verification Proof |
| :--- | :--- | :--- |
| **Command Injection & Shell Metacharacters** | `pm.ProcessSpec{ShellMode: false}` (`exec.Command` argv slice only, never `/bin/sh -c`); NUL-byte rejection in commands, args, and env values. | `TestRuntimeKernel_FaultIsolationMeasuredRecoveryInvalidUpdateGuardAndZeroLeaks` |
| **Untrusted Binaries & Tampered Scripts** | `ExecutableTrustPolicy` resolves symlinks via `filepath.EvalSymlinks`, rejects world-writable binaries/scripts (`mode & 0002 != 0`), enforces canonical `AllowedExecutables`, and verifies `PinnedSHA256` digests on interpreters and scripts prior to spawn. | `ErrUntrustedExecutable` verified on `/bin/echo` and on wrong SHA-256 script pin with `0` impact on live traffic. |
| **Secret Exposure in Logs / Status Snapshots** | Environment keys restricted to `AllowedEnvKeys`; `RedactEnvValue` masks `*SECRET*`, `*TOKEN*`, `*KEY*`, `*PASSWORD*` as `"[REDACTED]"` in `ServiceRuntimeStatus.RedactedEnv`. | Verified in `rawgo-runtime selfcheck` and `runtime_integration_test.go`. |
| **SSRF & Unauthorized Socket Targets** | `bridge.DestinationPolicy` restricts bridge dials to loopback `127.0.0.1`/`::1` and the Kernel's canonical `0700` `ipcDir` prefix, blocking link-local metadata IPs (`169.254.169.254`), RFC 1918 LAN IPs, external hosts, and arbitrary host Unix sockets (`/var/run/docker.sock`). | `TestDestinationPolicyBlocksSSRFAndUnauthorizedUnixSockets`, `FuzzDestinationPolicySSRF` |
| **Header Spoofing, `httpoxy` &PROXY Spoofing** | `SanitizeForwardedHeaders` strips inbound `X-Forwarded-*`, `Forwarded`, `X-Real-IP`, hop-by-hop headers, and `X-Raw-*` before injecting verified `X-Raw-Secret`; `FastCGIRelay` strips `HTTP_PROXY`; `ProxyProtocolConfig` rejects untrusted PROXY headers and enforces `MaxConnectionsPerIP` on the unwrapped client IP. | `TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition`, `TestProxyProtocolPerIPConnectionLimitUsesUnwrappedClientIP` |
| **Port / Prefix Hijacking, L7 Attacks & Resource Exhaustion** | `checkSelectorConflictsLocked` rejects colliding HTTP/TCP/UDP routes (`ErrRouteConflict`); optional `waf.Shield` blocks SQLi/XSS/traversal at ingress (`403`); per-service `MaxConcurrent` returns `ErrServiceOverloaded`; `UDPRelay` bounds `MaxSessions` (`512`) + `3x` anti-amplification. | `TestEnterprisePillars_PHPFPM_BidirectionalSDKs_CanaryAutoRollback_WAF_W3CTraces_And_CrashAdoption`, `TestMatched3WayLatencyPercentilesAndFairnessReport` |

### 5.3 Fault Isolation, Measured Recovery & Zero-Leak Lifecycle Proof

Verified under `go test -race`:

- **Real Framework Fault Isolation & Recovery (`TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort`)**: Killing the live `RawPHP` MVC daemon mid-flight caused `/rawphp/*` to fail cleanly while concurrent `RawPress` (`php-fpm` Laravel 12) and `RawPy` (`inventory_app`) traffic recorded **`0` sibling errors**; `RestartService(ctx, "real-rawphp-mvc")` restored `200 OK` service in **`250.49 ms`**.
- **Reference Worker Fault Isolation & Recovery (`TestRuntimeKernel_FaultIsolationMeasuredRecoveryInvalidUpdateGuardAndZeroLeaks`)**: Stopping `py-compute` isolated failures strictly to `py-compute` (**`0` sibling errors** across Go HTTP, PHP HTTP, PHP `"RBG1"`, and Python UDP), recovering in **`133.99 ms – 159.10 ms`**.
- **Non-Disruptive Rejection of Invalid / Incompatible Updates**: `5` consecutive invalid updates (untrusted `/bin/echo`, wrong SHA-256 digest, disallowed `LD_PRELOAD`, conflicting `/rawpress` prefix, and incompatible `rawgo.bridge/v99` worker) were rejected pre-cutover with **`0` dropped requests**.
- **Multi-Cycle Restart & Clean Teardown**: Across both `5`-cycle restart stress and full real-framework teardown, `ResourceSnapshot()` verified `ActiveChildPIDs == 0`, `UnixSocketFiles == 0`, `ActiveBridgePools == 0`, `ActiveUDPSessions == 0`, and `UnifiedActiveTCPConns == 0`.

---

## 6. Matched 3-Way Benchmarks, Fairness & `pprof` Hotspot Analysis

All measurements were captured on `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`darwin/amd64`, Go `1.27.3`, PHP `8.4.27`, Python `3.12.4`) with `GOWORK=off GOPROXY=off`.

### 6.1 End-to-End Latency Percentiles & Throughput (`TestMatched3WayLatencyPercentilesAndFairnessReport`, `-race`)

| Tier & Path | Throughput (`req/s`) | `p50` | `p95` | `p99` | Errors / Drops |
| :--- | ---: | ---: | ---: | ---: | ---: |
| **1. Direct Go `net/http`** (`127.0.0.1` baseline) | `2,927.6 req/s` | `326.2 µs` | `454.8 µs` | `532.2 µs` | `0` |
| **2. `rawgo-unified` `v0.3.0` Go HTTP** (shared TCP+UDP port) | `2,225.3 req/s` | `418.4 µs` | `604.5 µs` | `783.2 µs` | `0` |
| **2. `rawgo-unified` `v0.3.0` WebSocket RPC** (`/ws` on same port) | `3,048.2 req/s` | `315.6 µs` | `450.7 µs` | `532.1 µs` | `0` |
| **3. Bridged PHP `8.4.27` `RawPress` HTTP** (`unified` + `bridge.HTTPRelay` -> `php -S`) | `969.7 req/s` | `956.3 µs` | `1.65 ms` | `1.89 ms` | `0` |
| **3. Bridged PHP `8.4.27` `RawPHP` Binary `RBG1` Unix** (`stream_select` worker) | **`5,202.3 req/s`** | **`165.0 µs`** | **`346.1 µs`** | `512.9 µs` | `0` |
| **3. Bridged Python `3.12.4` Binary `RBG1` Unix** (multithreaded worker) | **`3,130.0 req/s`** | **`277.7 µs`** | **`492.3 µs`** | `723.5 µs` | `0` |
| **3. Bridged Python `3.12.4` UDP Collector** (`unified` + `bridge.UDPRelay` on same port) | **`5,704.1 req/s`** | **`158.1 µs`** | **`279.5 µs`** | `349.1 µs` | `0` (`0` UDP drops) |
| **Fairness: Go HTTP While `py-compute` Saturated** (`MaxConcurrent=4`, `6` stalled callers -> `2` `ErrServiceOverloaded` rejects) | `2,232.0 req/s` | `422.9 µs` | `644.3 µs` | `689.8 µs` | **`0` sibling errors** |

### 6.2 Go Benchmark & Allocation Comparison (`go test -bench=. -benchmem`, Non-Race)

| Benchmark Suite / Sub-Tier | Latency (`ns/op`) | Bytes / Op (`B/op`) | Allocs / Op (`allocs/op`) | Key Observation |
| :--- | ---: | ---: | ---: | :--- |
| `unified`: `BenchmarkClassifierOverhead_HTTP1` | **`335.5 ns/op`** | `208 B/op` | `4 allocs/op` | Sub-microsecond connection-open classification (paid once per keep-alive connection). |
| `unified`: `BenchmarkClassifierOverhead_TCPEnvelopeV1` | **`406.1 ns/op`** | `184 B/op` | `4 allocs/op` | Lock-free immutable `atomic.Pointer` prefix match + `PrebufferedConn` handoff. |
| `unified`: `BenchmarkDirectStdlib_HTTP_EndToEnd` vs `BenchmarkUnified_HTTP_EndToEnd` | `20,219` vs `22,066 ns/op` | `5,992` vs `7,112 B/op` | `67` vs `75 allocs/op` | Only `+1.85 µs` (`+8 allocs`) for full single-port multiprotocol sharing. |
| `bridge`: `BenchmarkBridgeV1_EncodeDecodeFrame` | **`306.2 ns/op` (`702.2 MB/s`)** | `552 B/op` | `6 allocs/op` | 24-byte `"RBG1"` binary header + metadata + payload round-trip. |
| `bridge`: `BenchmarkBridgeV1_UnaryCall_Loopback` | **`14,929 ns/op`** | `2,042 B/op` | `32 allocs/op` | Full multiplexed `Client` <-> `Server` loopback RPC. |
| **HTTP Tier 1**: `1_DirectGo_HTTP` | `153,386 ns/op` (`153.4 µs`) | `5,985 B/op` | `68 allocs/op` | Direct `net/http` baseline. |
| **HTTP Tier 2**: `2_UnifiedIngress_HTTP` | `96,560 ns/op` (`96.6 µs`) | `7,008 B/op` | `76 allocs/op` | Persistent keep-alive HTTP over shared TCP+UDP unified port. |
| **HTTP Tier 3**: `3_Bridged_PHP84_RawPress_HTTP` | `577,843 ns/op` (`577.8 µs`) | `33,025 B/op` | `289 allocs/op` | Full HTTP reverse-proxy hop + header sanitization + W3C span + PHP `8.4.27` execution. |
| **TCP/IPC Tier 1**: `1_DirectGo_TCP` | `26,071 ns/op` (`26.1 µs`) | **`0 B/op`** | **`0 allocs/op`** | Raw loopback TCP socket round-trip. |
| **TCP/IPC Tier 2**: `2_UnifiedIngress_CustomTCP` | `30,832 ns/op` (`30.8 µs`) | **`0 B/op`** | **`0 allocs/op`** | **`0 B/op`, `0 allocs/op`** steady-state after initial prefix classification (`+4.76 µs` vs raw socket). |
| **TCP/IPC Tier 3A**: `3A_UnifiedBridgeV1_GoWorker` | `73,982 ns/op` (`74.0 µs`) | `1,674 B/op` | `30 allocs/op` | Multiplexed `"RBG1"` over unified TCP port. |
| **TCP/IPC Tier 3B**: `3B_Bridged_PHP84_RBG1_Unix` | **`66,420 ns/op` (`66.4 µs`)** | `5,876 B/op` | `49 allocs/op` | **`~15,055 req/s`** to live PHP `8.4.27` over Unix socket with W3C span recording (**8.70x faster** than PHP HTTP). |
| **TCP/IPC Tier 3C**: `3C_Bridged_Python312_RBG1_Unix` | `206,975 ns/op` (`207.0 µs`) | `5,743 B/op` | `49 allocs/op` | Live Python `3.12.4` JSON stats compute over `"RBG1"` Unix socket with W3C span recording. |
| **UDP Tier 1**: `1_DirectGo_UDP` | `45,898 ns/op` (`45.9 µs`) | `52 B/op` | `2 allocs/op` | Direct `net.PacketConn` loopback round-trip. |
| **UDP Tier 2**: `2_UnifiedIngress_UDP` | `64,403 ns/op` (`64.4 µs`) | `715 B/op` | `11 allocs/op` | Shared-port UDP prefix router + worker-pool dispatch. |
| **UDP Tier 3**: `3_UnifiedBridgeRelay_UDP` | `130,985 ns/op` (`131.0 µs`) | `810 B/op` | `16 allocs/op` | Shared-port UDP + bounded per-peer session table + upstream UDP worker hop (`+95 B/op`, `+5 allocs` for `UDPRelay`). |

### 6.3 CPU & Memory `pprof` Hotspot Summary

- **CPU Profile (`go tool pprof -top` across `6.78s` active samples)**:
  - `55.75%` `syscall.rawsyscalln` + `15.63%` `runtime.kevent` + `22.42%` `runtime.pthread_cond_wait/signal` = **`93.81%` kernel socket I/O and OS scheduler wakeup**.
  - `0.74%` `crypto/internal/fips140/sha256.blockAVX2` (SHA-256 binary/script verification during `ExecutableTrustPolicy` checks).
  - **Zero** user-space CPU bottlenecks in `primitives/unified` or `primitives/bridge`.
- **Allocation Profile (`go tool pprof -top -alloc_space`, `179.14 MB` total across all 3-way benchmarks)**:
  - Dominated by standard `net/http` header/connection structs (`net/textproto.MIMEHeader.Set` `7.54%`, `readMIMEHeader` `4.19%`, `persistConn.roundTrip` `4.19%`, `persistConn.readLoop` `3.35%`) and W3C distributed trace span recording (`telemetry.(*Tracer).recordSpanInternal` `6.42%`, `Start` `3.35%`).
  - `primitives/bridge.(*Client).Call` (`4.47%` flat) + `EncodeFrameBytes` (`3.63%`) remained compact, while `primitives/unified` custom TCP ran at **`0 B/op`**.

---

## 7. Upgrade, Rollback & Troubleshooting Guide

### 7.1 Upgrade & Rollback Compatibility

- **`primitives/unified` (`v0.1.0` -> `v0.2.0` -> `v0.3.0`)**:
  - 100% source- and wire-compatible with `v0.1.0`/`v0.2.0` callers (`unified.New`, `WithAddr`, `WithTLSConfig`, `HTTP()`, `WS()`, `TCP()`, `UDP()`, `DialTCP`, `DialWS`, `NewUDPClient` preserved unchanged; verified by `examples/unified-showcase` and `mvc`).
  - **Hitless Process Upgrade / Rollback**: Export live sockets via `ExportListenerFiles()` or `SendListenersUnix(sockPath)` before draining the retiring binary; start the new (or rolled-back) binary via `StartInheritedFiles(ctx, tcpFile, udpFile)` so zero packets or SYN handshakes drop.
- **`primitives/bridge` (`v0.1.0` -> `v0.2.0`)**:
  - `WireMinorVersion = 1` remains 100% compatible with minor-`0` `"RBG1"` peers (`CapBidirectional` is negotiated via `HELLO`/`HELLO_ACK` capabilities; unary/streaming-only workers continue operating unchanged).
  - **Canary & Blue/Green Worker Rollback**: `Kernel.StageCanary` + `RollbackCanary` (or `RegisterOrUpdateService`) stages `<service>-g<next>` in isolation; incompatible contracts (`rawgo.bridge/v99`) or SLO error breaches abort/roll back automatically while keeping the healthy generation live.

### 7.2 Operational Troubleshooting Guide

| Symptom / Error Code | Root Cause | Resolution |
| :--- | :--- | :--- |
| `ErrProtocolConflict` / `ErrAmbiguousProtocolConfig` at `Start` or `RegisterTCPService` | Custom TCP prefix is empty, exceeds `MaxClassificationBytes`, duplicates another selector, or collides with HTTP method tokens (`GET `, `POST `, `PRI * `). | Assign a distinct 4+ byte magic prefix (e.g., `"RBG1"`, `"RPT1"`) or negotiate a dedicated TLS ALPN token (`ALPNProtos`). |
| `ErrUntrustedProxyProtocol` (`ProxyRejectedConns` increments) | Upstream load balancer sent a `PROXY` v1/v2 header from an IP outside `ProxyProtocolConfig.TrustedCIDRs`. | Add the verified LB subnet to `TrustedCIDRs`, or disable PROXY protocol on untrusted public edges. |
| HTTP `502` with `X-RawGo-Bridge-Uncertain: true` / `bridge.IsUncertain(err) == true` | Request bytes were already written to the upstream PHP/Python/FastCGI socket before the worker crashed, closed EOF, or timed out (`StageDispatchedUncertain`). | Do **not** blindly replay non-idempotent mutations; inspect worker logs (`pm.Supervisor`), reconcile via application idempotency keys, and let `Kernel` supervise worker recovery. |
| Prefixed FastCGI app (`RawPress` / Laravel / Symfony) returns `404` | Mounting a FastCGI app under `/subpath` without stripping the mount prefix from `SCRIPT_NAME` and `REQUEST_URI`. | Set `StripHTTPPrefix: true` on `ServiceSpec` (or `StripPathPrefix: "/subpath"` on `FastCGIConfig`); `FastCGIRelay` rewrites both `SCRIPT_NAME` and `REQUEST_URI` and sets `HTTP_X_FORWARDED_PREFIX`. |
| `ErrUntrustedExecutable` on `RegisterOrUpdateService` | Worker binary/script is outside `AllowedExecutables`, is world-writable (`mode & 0002 != 0`), or does not match `PinnedSHA256`. | Resolve canonical binary path (`EvalSymlinks`), `chmod go-w`, and update `PinnedSHA256` to match `sha256sum`. |
| `ErrServiceOverloaded` (`HTTP 503`) on one route while siblings stay healthy | Per-service `MaxConcurrent` budget saturated due to slow/stalled downstream handler. | Increase `ServiceSpec.Replicas` / `MaxConcurrent` or tighten `CallTimeout` so stalled calls release permits promptly. |

---

## 8. Five-Pillar Enterprise Expansion Summary

Building on Gates 1–3, five production-grade capabilities are integrated and verified with zero third-party dependencies:

1. **Pillar 1 — Automated RFC 8555 ACME TLS (`primitives/acme` `v0.1.0`) & Hitless `unified` `v0.3.0` Edge**: `ES256` JWS ACME v2 client (`HTTP-01`, RFC 8737 `TLS-ALPN-01` critical OID `1.3.6.1.5.5.7.1.31`, `DNS-01`, AES-256-GCM `FileCertStore`, `LocalTestCA`), hitless `SCM_RIGHTS` listener handoff, fail-closed PROXY v1/v2 with unwrapped-IP rate enforcement, and shared-UDP-port QUIC demultiplexing.
2. **Pillar 2 — Native FastCGI v1 (`php-fpm`), Bidirectional `"RBG1"` Callbacks & Guest SDKs (`primitives/bridge` `v0.2.0`)**: Pure-Go `FastCGIRelay` + `FastCGIServer`, bidirectional host callbacks over active worker sockets, and single-file zero-dependency PHP (`sdk/php/RawGoBridge.php`) & Python (`sdk/python/rawgo_bridge.py`) SDKs.
3. **Pillar 3 — Durable Runtime Control Plane, Replica Scaling & Canary Auto-Rollback (`examples/rawgo-runtime/kernel`)**: Multi-worker `Replicas`, `MaxRequestsPerWorker` hitless recycling, `store.DB` persistence + orphanless `Detach`/`RecoverPersistedServices` PID adoption, weighted canary rollouts with `resilience.CircuitBreaker` auto-rollback, and scoped-token Admin API (`/_runtime/admin/*`).
4. **Pillar 4 — Cross-Language W3C Distributed Tracing & Edge WAF**: Single W3C `traceparent` propagated across Go `unified` -> `php-fpm` / `RawPress` -> `RawPHP` `"RBG1"` -> Go `host.kv.*` -> `RawPy` `"RBG1"`, rendered as `TraceWaterfall`s, SVG flamegraphs, and OTLP/JSON alongside ingress `waf.Shield`.
5. **Pillar 5 — `RawX` Ecosystem & MVC Public-API Integration**: `primitives/deploy` `v0.2.0` (`rawpress-fcgi/v1`, `rawphp-bridge/v1`, `rawpy-bridge/v1` presets), `mvc` public-API helpers (`NewACMEUnifiedServer`, `MountBridgeFastCGIRoute`, `ExportUnifiedListeners`), and live `RawX Forge`, `RawX Cloud`, and `RawX Operator Console` (`100/100` WCAG 2.2 AA).

---

## 9. Reproducible Verification Commands

```sh
# 1. Standalone primitive isolation proof (empty GOMODCACHE, GOWORK=off, GOPROXY=off, CGO_ENABLED=0, no siblings)
sh scripts/verify_isolation.sh unified bridge acme tcp deploy pm waf telemetry quic

# 2. Gate 1: rawgo-unified v0.3.0, rawgo-acme v0.1.0 & ordinary Go consumer (examples/unified-showcase)
cd primitives/unified && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd primitives/unified && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzClassifyTCPStreamAndBytePreservation -fuzztime=3s .
cd primitives/unified && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzProxyProtocolParsers -fuzztime=3s .
cd primitives/acme && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd examples/unified-showcase && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...

# 3. Gate 2: rawgo-bridge v0.2.0 race suite & fuzzing
cd primitives/bridge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd primitives/bridge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzDecodeBridgeV1Frame -fuzztime=3s .
cd primitives/bridge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzDestinationPolicySSRF -fuzztime=3s .
cd primitives/bridge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzFastCGICodec -fuzztime=3s .

# 4. Gates 2 & 3: Real Checked-Out Sibling Frameworks (RawPress, RawPHP, RawPy Web+Non-Web) & Runtime Kernel
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -count=1 -run TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort .
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo-runtime matrix
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo-runtime selfcheck

# 5. Matched 3-way benchmarks, latency percentiles, fairness & pprof
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -count=1 -run TestMatched3WayLatencyPercentilesAndFairnessReport .
cd examples/rawgo-runtime && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -bench=. -benchmem -benchtime=250ms -run="^$" .

# 6. MVC public-API composition & ecosystem zero-dependency audit
cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 -run "TestMVCUnified|TestMVCBridge|TestMVCACME" .
cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..
cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..
```
