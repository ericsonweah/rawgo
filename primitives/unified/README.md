# `rawgo-unified` (`package unified`)

**Complete, Independent, Zero-Dependency Multiprotocol Server & Client System for Go**

`rawgo-unified` (`module github.com/ericsonweah/rawgo/primitives/unified`, `v0.12.0`) enables a single Go application to serve **HTTP**, **WebSocket**, **Custom TCP**, and **UDP** concurrently on the **exact same configured local IP address and numeric port** (`host:port`).

- **100% Zero Third-Party or Sibling Dependencies**: `go.mod` contains zero `require` or `replace` directives. Built exclusively on Go's standard library (`net`, `net/http`, `crypto/tls`, `crypto/aes`, `crypto/cipher`, `crypto/hmac`, `crypto/sha256`, `compress/flate`) and RawGo-owned code.
- **Coordinated Single-Address Architecture**: Binds one TCP listener (`net.Listener`) and one UDP packet endpoint (`net.PacketConn`) to the identical local IP and port (including coordinated `:0` ephemeral port discovery and atomic rollback).Accepted TCP connections create per-connection OS sockets as normal.
- **Deterministic TCP Protocol Selection & 100% Byte Preservation**: Classifies incoming TCP streams via TLS ALPN (`h2`, `http/1.1`, `rawgo-tcp-v1`, custom ALPN) and bounded byte-prefix inspection (`PrebufferedConn`), preserving every consumed byte across fragmented reads (`1..3` byte drips) and releasing temporary buffers after drain.

---

## Architecture Overview

```
                      Configured Local Address (e.g. 127.0.0.1:8443 or :0)
                     ┌──────────────────────────┴──────────────────────────┐
                     ▼                                                     ▼
        [Single TCP net.Listener]                              [Single UDP net.PacketConn]
                     │                                                     │
        Accept() + Admission Limits                             ReadFrom() + Pooled Buffers
                     │                                                     │
         ┌───────────┴───────────┐                             ┌───────────┴───────────┐
         ▼                       ▼                             ▼                       ▼
   [TLS 1.2/1.3]           [Plaintext]                 [UDPService Match]     [RawGo UDP Engine]
  ALPN / Fallback       Bounded Byte Peek              Custom Selectors /     Envelope v1 ("RU")
         │               (<= 64B, <= 5s)                  Raw Datagrams       Fragmentation / RPC
         └───────────┬───────────┘                                            Cookie + AES-256-GCM
                     │ PrebufferedConn (100% Byte Preservation)
     ┌───────────────┼───────────────────┬───────────────────┐
     ▼               ▼                   ▼                   ▼
[HTTP Engine]   [WS Engine]     [TCP Envelope v1]    [Custom TCPService]
 HTTP/1.1, h2   RFC 6455 +      ("RT\x01" Binary     Prefix / ALPN /
 Radix Router   Envelope v1     Multiplexed RPC,     ServerFirstBanner
 SSE, Static    Rooms & Hub     Codecs, Framing)     Line / Delimiter / Raw
```

---

## Protocol Support Matrix

| Protocol | Transport | Negotiation / Selector | Supported | Notes |
| :--- | :--- | :--- | :---: | :--- |
| **HTTP/1.1** | TCP / TLS | HTTP method prefix (`GET `, `POST `, ...) or ALPN `http/1.1` | **Yes** | Radix router, host/group routing, middleware, SSE, range static files |
| **HTTP/2 (`h2` over TLS)** | TLS over TCP | TLS ALPN `h2` | **Yes** | Unwrapped `*tls.Conn` handed to `TLSNextProto["h2"]` |
| **HTTP/2 (`h2c` prior knowledge)** | TCP | `PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n` preface | **Yes** | Detected by `HTTP2PrefaceMatcher` |
| **WebSocket (RFC 6455)** | HTTP/1.1 Upgrade (`ws://`, `wss://`) | `GET /ws` with `Upgrade: websocket` | **Yes** | Fragmentation, masking, `permessage-deflate`, Envelope v1 RPC, Rooms/Presence |
| **HTTP/2 Extended CONNECT WS (RFC 8441)** | HTTP/2 | `:protocol = websocket` | **No** | WebSocket enters exclusively via HTTP/1.1 `101 Switching Protocols` |
| **RawGo TCP Envelope v1** | TCP / TLS | `RT\x01` magic bytes or ALPN `rawgo-tcp-v1` | **Yes** | Multiplexed request IDs, deadlines, cancellation, streaming, JSON/Gob/Protobuf codecs |
| **Custom TCP Services** | TCP / TLS | `PrefixMatcher`, `ALPNProtos`, or `FallbackTCPService` | **Yes** | Line, delimiter, length-prefixed, fixed-length, or raw `net.Conn` stream |
| **RawGo UDP Envelope v1** | UDP | `RU` (`0x52 0x55`) v1 header or `HybridClassifier` | **Yes** | Correlated RPC, fragmentation, HMAC-SHA256 cookies, AES-256-GCM encryption |
| **Custom UDP Services** | UDP | Registered `UDPService.Matcher` or raw handler | **Yes** | Preserves datagram boundaries, truncation flags, and anti-amplification limits |
| **QUIC / HTTP/3 / DTLS** | UDP | — | **No** | UDP support provides datagram & Envelope v1 routing, not QUIC/HTTP/3/DTLS |

---

## Standalone vs. Unified Capability Parity Matrix

| Capability | `rawgo-http` (`v0.2.0`) | `rawgo-ws` (`v0.2.0`) | `rawgo-tcp` (`v0.3.0`) | `rawgo-udp` (`v0.1.0`) | `rawgo-unified` (`v0.1.0`) |
| :--- | :---: | :---: | :---: | :---: | :---: |
| Radix / Pattern Routing & Middleware | Yes | Yes | Yes | Yes | **Yes** (`srv.HTTP()`, `srv.WS()`, `srv.TCP()`, `srv.UDP()`) |
| Correlated Request-Response RPC & Clients | Yes (`HTTPClient`) | Yes (`WSClient`) | Yes (`TCPClient`) | Yes (`UDPClient`) | **Yes** (All 4 clients exported) |
| Server-Sent Events (SSE) & Static Ranges | Yes | — | — | — | **Yes** (`uhttp.SSEHandler`, `ServeStaticFiles`) |
| WebSocket Rooms, Presence & `RawGoWSClient` JS | — | Yes | — | — | **Yes** (`srv.WS().Hub()`, `/rawgo-ws.js`) |
| Custom Framing (Line, Delimiter, LengthPrefix) | — | — | Yes | — | **Yes** (`srv.RegisterTCPService(...)`) |
| TCP Half-Close (`CloseWrite` / `CloseRead`) | — | — | Yes | — | **Yes** (Unwraps `PrebufferedConn`) |
| TLS 1.2/1.3, Hot Cert Reload, mTLS Identity | Yes | Yes | Yes | — | **Yes** (Shared TLS + ALPN + `r.TLS` / `ExtractTLSIdentity`) |
| UDP Fragmentation, Cookie Challenge & AES-GCM | — | — | — | Yes | **Yes** (Includes route-scoped `PacketProtector` reply signing) |
| Single IP + Numeric Port Across All 4 Transports | No | HTTP+WS only | No | No | **Yes** |

---

## Quick Start: All 4 Protocols on One Host and Port

```go
package main

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/unified"
)

func main() {
	srv, err := unified.New(unified.WithAddr("127.0.0.1:0"))
	if err != nil {
		panic(err)
	}

	// 1. HTTP route on the shared port
	srv.HTTP().Get("/api/hello", func(w http.ResponseWriter, r *http.Request) {
		_ = unified.JSON(w, http.StatusOK, map[string]string{"protocol": "http", "addr": srv.Addr()})
	})

	// 2. WebSocket Envelope v1 route on the shared port (upgrade at /ws)
	srv.WS().On("chat.echo", func(c *unified.WSContext) error {
		return c.Reply(200, map[string]any{"protocol": "ws", "echo": c.Envelope().Payload})
	})

	// 3. RawGo TCP Envelope v1 route + Custom Line-Framed TCP Service on the shared port
	srv.TCP().Route("PING", func(c *unified.TCPContext) error {
		return c.ReplyString(200, "PONG:"+string(c.Envelope.Payload))
	})
	lineRouter := unified.NewTCPRouter()
	lineRouter.Route("KV :key", func(c *unified.TCPContext) error {
		return c.Conn.SendFrame([]byte("ACK " + c.Param("key")))
	})
	_ = srv.RegisterTCPService(unified.TCPService{
		Name:       "line-kv",
		Prefix:     []byte("KV "),
		Framer:     unified.NewTCPLineFramer('\n'),
		Classifier: unified.TCPCommandLineClassifier{},
		Router:     lineRouter,
	})

	// 4. RawGo UDP Envelope v1 route on the shared port
	srv.UDP().Route("TELEMETRY", func(c *unified.UDPContext) error {
		return c.ReplyBytes(unified.UDPStatusOK, []byte("UDP_ACK:"+string(c.Payload)))
	})

	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		panic(err)
	}
	defer srv.Shutdown(ctx)

	fmt.Println("Serving HTTP, WS, TCP, and UDP on", srv.Addr())
}
```

---

## Secure Example: TLS (`HTTPS`, `WSS`, ALPN TCP) + Separate UDP Security

TCP `crypto/tls` secures TCP-based protocols (`HTTPS`, `WSS`, and TLS TCP), while UDP datagrams are secured independently using `CookieProtector` (HMAC-SHA256 stateless source verification) and `PacketProtector` (AES-256-GCM AEAD + anti-replay window):

```go
secretKey := []byte("0123456789abcdef0123456789abcdef") // 32-byte AES-256-GCM key
protector, _ := unified.NewUDPPacketProtector(unified.UDPSecurityModeAESGCM, "k1", secretKey, 5*time.Minute, 64)
cookieProtector, _ := unified.NewUDPCookieProtector(secretKey, 30 * time.Second)

cfg := unified.DefaultServerConfig()
cfg.Addr = "127.0.0.1:0"
cfg.TLS = &unified.TLSConfig{
	CertPEM: certPEM,
	KeyPEM:  keyPEM,
}
cfg.TLSMode = unified.TLSModeRequired // Rejects any plaintext TCP connection
cfg.UDPConfig.CookieProtector = cookieProtector
cfg.UDPConfig.Protector = protector

srv, err := unified.NewServer(cfg)
```

---

## Compute Isolation, Preemptive Worker Supervision & Control-Plane Fairness

`primitives/unified` provides two complementary, zero-dependency execution isolation layers so interactive HTTP, WebSocket, TCP, and UDP traffic stays low-latency under heavy compute or untrusted workloads:

### 1. In-Process Cooperative CPU Budget (`CPUExecutionBudget`)
- **`NewCPUExecutionBudget(CPUExecutionConfig)` / `srv.ExecuteCPU(ctx, fn)`**: Enforces bounded concurrency (`MaxConcurrent`, defaulting to `max(GOMAXPROCS-1, 1)`), bounded admission queues (`MaxQueued`), and `QueueTimeout` (`ErrCPUExecutionOverloaded`) without spawning idle goroutines on construction.
- **Scope boundary**: Because the Go runtime does not forcibly terminate arbitrary in-process goroutines mid-instruction, functions inside `CPUExecutionBudget` must check `ctx.Err()` cooperatively at periodic checkpoints.

### 2. Out-of-Process Preemptive Supervision (`SubprocessExecutionPool`)
- **`NewSubprocessExecutionPool(SubprocessPoolConfig)`**: Isolates non-cooperative loops (`for {}`), untrusted inputs, or memory-heavy jobs inside a bounded pool of warm child OS processes (`os/exec.Cmd` with `CGO_ENABLED=0` Go stdlib only). Zero processes or goroutines are spawned on import or construction; workers spawn only after explicit `Start(ctx)` and are deterministically terminated and reaped on `Shutdown(ctx)` / `Close()`.
- **Binary Wire Protocol & Self-Exec Worker Helper (`RunSubprocessWorkerLoop`)**: Communicates over child `stdin`/`stdout` using length-prefixed `RWKP` frames (`[4B "RWKP"][1B msgType][4B big-endian payloadLen][payload]`), enforcing `MaxPayloadBytes` (default `8 MiB`) *before* buffer allocation (`ErrSubprocessPayloadTooLarge`). Any Go binary can act as a warm worker via `RunSubprocessWorkerLoop(os.Stdin, os.Stdout, maxPayload, handler)`.
- **Preemptive OS Kill, Crash Recovery & Deterministic Recycling**:
  - **Preemptive Wall-Clock Kill**: If `TaskTimeout` (default `5s`) or `ctx.Done()` fires while a child is wedged in a 100% non-cooperative loop, `Execute` sends `os.Interrupt` -> waits `GracePeriod` (default `100ms`) -> issues uncatchable `Process.Kill()` (`SIGKILL`), reaps `cmd.Wait()` with zero zombie processes, increments `TimedOutTasks` & `KilledWorkers`, warms a clean replacement worker, and returns `ErrSubprocessTaskTimedOut` (or `ctx.Err()`).
  - **Crash Recovery & Bounded Diagnostics**: Captures up to `4 KiB` of trailing worker `stderr` in a fixed ring buffer (`LastWorkerStderr()`), increments `CrashedWorkers` on unexpected exit, and automatically replaces broken workers.
  - **Heap-Drift Recycling & Secret Isolation**: `MaxTasksPerWorker` cleanly closes worker `stdin`, reaps the child, increments `RecycledWorkers`, and rotates in a fresh process; `MinimalEnv: true` (default in `DefaultSubprocessPoolConfig`) strips inherited host credentials unless allowlisted.
  - **HTTP Ergonomics (`NewSubprocessHandler`, `pool.HTTPMiddleware()`)**: Automatically maps `ErrSubprocessOverloaded` -> `429 Too Many Requests` (`Retry-After: 1`), `ErrSubprocessPayloadTooLarge` -> `413 Request Entity Too Large`, and `ErrSubprocessTaskTimedOut` -> `504 Gateway Timeout`.

- **OS Resource-Limit, Process-Group & Ephemeral Scratch Isolation (`v0.5.0` `SubprocessResourceProfile`)**:
  - **Process-Group Preemption (`IsolateProcessGroup: true`)**: Places each spawned worker in its own Unix process group (`Setpgid: true`) and signals `-pgid` (`SIGINT` -> `GracePeriod` -> `SIGKILL`) on timeout, cancellation, crash/recycle cleanup, or shutdown so grandchild processes cannot survive as orphans (`ProcessGroupKillsTotal`). Non-Unix platforms fall back gracefully to direct process signaling and report `ProcessGroupSupported: false` in `Snapshot().ResourceTelemetry`.
  - **Confined `0700` Scratch Directory (`IsolateTempDir: true`)**: Provisions a dedicated `0700` temporary directory per worker (under `TempBaseDir` or `os.TempDir()`), overrides `TMPDIR`/`TMP`/`TEMP` in the child environment, and deletes it idempotently on worker recycle, timeout kill, crash, startup failure, or pool `Shutdown` (`CleanedTempDirsTotal`).
  - **Strict Allowlisted Environment (`CleanEnv: true`)**: Starts from an empty environment and copies only keys listed in `AllowedEnvKeys` (case-sensitive on Unix, case-insensitive on Windows), plus explicit `cfg.Env`, internal `RAWGO_RWKP_RLIMITS`, and isolated `TMPDIR`. When `CleanEnv` is `false`, existing `MinimalEnv` / `os.Environ() + cfg.Env` behavior is preserved.
  - **Child OS `RLimit` Ceilings (`ApplySubprocessResourceLimits`)**: Automatically transmits `MaxCPUTimeSeconds` (`RLIMIT_CPU`), `MaxFileSizeBytes` (`RLIMIT_FSIZE`), `MaxOpenFiles` (`RLIMIT_NOFILE`, validated `>= 16`), and `MaxDataSegBytes` (`RLIMIT_DATA`) to `RunSubprocessWorkerLoop` / `RunSubprocessWorkerMain` (and exports `ApplySubprocessResourceLimits(profile)` for standalone callers). Requested values are clamped to unprivileged hard limits (`Getrlimit`) so non-root hosts never fail with `EPERM`.
  - **OS Capability & `rusage` Telemetry Disclosures**:
    - **Darwin vs. Linux `RLimit` semantics**: `RLIMIT_CPU`, `RLIMIT_FSIZE`, and `RLIMIT_NOFILE` enforce cleanly on both Linux and macOS (`darwin`). Modern XNU/macOS kernels reject `RLIMIT_DATA` with `EINVAL`; `ApplySubprocessResourceLimits` handles `EINVAL`/`ENOTSUP` on `RLIMIT_DATA` by recording `"RLIMIT_DATA"` in `SubprocessRLimitReport.SkippedRLimits` rather than failing worker startup. Non-Unix platforms report `RLimitSupported: false` and record requested RLimits in `SkippedRLimits`.
    - **Normalized OS `rusage` Telemetry (`SubprocessResourceTelemetry`)**: Accumulates reaped worker `TotalUserCPUMicros` (`ProcessState.UserTime()`), `TotalSystemCPUMicros` (`ProcessState.SystemTime()`), and `PeakWorkerMaxRSSBytes` from Unix `syscall.Rusage.Maxrss` — normalizing XNU/Darwin `Maxrss` (already in **bytes**) vs. Linux/`*BSD` `Maxrss` (in **KiB**, multiplied by `1024`) into canonical bytes.
  - **Opt-In Linux `cgroup v2` Subprocess Resource Controller, Pressure Telemetry & `cgroup.kill` (`v0.6.0`–`v0.7.0` `SubprocessCgroupV2Config`)**:
    - When `ResourceProfile.CgroupV2 != nil` and `<MountRoot>/cgroup.controllers` exists (default `MountRoot: "/sys/fs/cgroup"`), `SubprocessExecutionPool` performs top-down `+memory +cpu +pids` `cgroup.subtree_control` delegation across intermediate slices before creating a dedicated per-worker leaf cgroup `<MountRoot>/<SlicePath>/worker-<seq>-<pid>`, writes `memory.high` (`MemoryHighBytes`), `memory.max` (`MemoryMaxBytes`), `memory.swap.max` (`"0"` when `MemorySwapMaxZero: true`), `cpu.max` (`"<quota> <period>"`, default period `100000`), and `pids.max` (`PidsMax`), enrolls the child PID into `cgroup.procs`, and removes the leaf directory on worker exit, recycle, or `Close()`.
    - **OOM, CPU-Throttling & `pids.max` Telemetry (`v0.7.0`)**: Parses `memory.peak`/`memory.current`, `memory.events` (`high`, `max`, `oom`, `oom_kill`), `cpu.stat` (`usage_usec`, `nr_throttled`, `throttled_usec`), and `pids.events` (`max`) into both per-worker `SubprocessWorkerResourceStats` and cumulative `SubprocessResourceTelemetry` counters; triggers Linux 5.14+ atomic `<leafDir>/cgroup.kill` (`CgroupKillsTotal`) on timeout/forced kill; and exports `ProbeLinuxCgroupV2Hierarchy(mountRoot)` for host/CI readiness inspection.
    - **`StrictEnforce` Policy**: Setting `StrictEnforce: true` fails closed with `ErrCgroupV2Unavailable` when `<MountRoot>/cgroup.controllers` is absent or unwritable; `StrictEnforce: false` degrades cleanly (`CgroupApplied: false`) while preserving portable `RLimit`, `-pgid`, and `0700` `TMPDIR` isolation.

```go
poolCfg := unified.DefaultSubprocessPoolConfig(os.Args[0], "--worker")
poolCfg.MaxWorkers = 2
poolCfg.TaskTimeout = 2 * time.Second
poolCfg.MaxTasksPerWorker = 1000
poolCfg.ResourceProfile = unified.SubprocessResourceProfile{
	IsolateProcessGroup: true,
	IsolateTempDir:      true,
	CleanEnv:            true,
	AllowedEnvKeys:      []string{"PATH"},
	MaxCPUTimeSeconds:   10,
	MaxFileSizeBytes:    16 << 20, // 16 MiB
	MaxOpenFiles:        128,
	CgroupV2: &unified.SubprocessCgroupV2Config{
		SlicePath:         "rawgo.slice/workers",
		MemoryMaxBytes:    128 << 20, // 128 MiB
		MemorySwapMaxZero: true,
		CPUQuotaMicros:    50000,     // 50% of 1 core (100ms period)
		PidsMax:           64,
		StrictEnforce:     false,     // degrades gracefully on non-Linux hosts
	},
}

pool, err := unified.NewSubprocessExecutionPool(poolCfg) // 0 processes spawned here
if err != nil {
	panic(err)
}
if err := pool.Start(ctx); err != nil { // spawns warm worker(s) explicitly
	panic(err)
}
defer pool.Shutdown(ctx)

srv.HTTP().Post("/compute/transform", unified.NewSubprocessHandler(pool, "transform"))
```

### 3. RTT-Driven Adaptive Concurrency Control (`v0.6.0` `AdaptiveConcurrencyLimiter`)
- **`NewAdaptiveConcurrencyLimiter(AdaptiveConcurrencyConfig)`**: Adjusts `CurrentLimit` within `[MinLimit, MaxLimit]` dynamically from observed request RTTs and downstream overload events while spawning **zero background goroutines**.
- **Selectable Control Laws (`AdaptiveAlgorithm`)**:
  - **`AlgorithmVegas` (`"vegas"`, default)**: Tracks calibrated no-load `minRTT` (with slow low-concurrency upward decay and periodic `RTTResetSamples` recalibration), estimates `queueSize = limit * (1 - minRTT/sampleRTT)`, increments `CurrentLimit` when `queueSize < VegasAlpha` and utilization `>= 50%`, and decrements `CurrentLimit` when `queueSize > VegasBeta`.
  - **`AlgorithmGradient2` (`"gradient2"`)**: Maintains fast `shortRTT` and slow `longRTT` EWMAs (`gradient = clamp(longRTT/shortRTT, 0.5, 1.0)`), adapting smoothly to steady baseline latency shifts without collapsing to `MinLimit` while shedding rapidly on sudden congestion spikes.
  - **Multiplicative Overload Backoff**: Downstream `5xx`/`429`/timeout signals (`overloadedOrErr == true`) apply immediate `0.85x` backoff (`DroppedOverloadEvents`).
- **Admission & `WrapHTTP` Middleware**:
  - `Acquire(ctx)` enforces lock-free atomic admission (`MaxWaitQueue == 0` immediate shedding or bounded FIFO wait queue up to `QueueTimeout`), returning `ErrAdaptiveConcurrencyOverloaded` when saturated and an idempotent `release(rtt, overloadedOrErr)` callback.
  - `limiter.WrapHTTP(next)` sheds excess load with `429 Too Many Requests` (`Retry-After: 1`), ignores fast client `4xx` (`400..499` except `429`) from skewing `minRTT` while still releasing slots, and treats `5xx`/`429` as `overloadedOrErr = true`.

```go
limiter := unified.NewAdaptiveConcurrencyLimiter(unified.AdaptiveConcurrencyConfig{
	Algorithm:    unified.AlgorithmGradient2,
	InitialLimit: 32,
	MinLimit:     4,
	MaxLimit:     512,
})
srv.HandleHTTP("/api/orders", limiter.WrapHTTP(ordersHandler))
```

### 4. Streaming Body & Frame Bounds
- HTTP uploads (`uhttp`), WebSocket messages (`uws`), framed TCP streams (`utcp`), and reassembled UDP datagrams (`uudp`) enforce strict byte and buffer ceilings without buffering multi-megabyte streams unboundedly in RAM. Shared `host:port` operation binds one `net.Listener` (TCP) and one `net.PacketConn` (UDP) on the same numeric port—never a single physical OS socket.

### 5. Authenticated Hitless Unix-Domain `SCM_RIGHTS` Handoff Coordinator (`v0.8.0`)
- **`srv.StartHitlessHandoffCoordinator(ctx, HitlessHandoffConfig)` & `InheritHitlessListeners(...)`**: Coordinates zero-downtime generation-to-generation binary upgrades over a `0600` Unix-domain socket using kernel `SCM_RIGHTS` file-descriptor passing.
- **Mutual-Nonce HMAC-SHA-256 Challenge-Response**: Requires `AuthSecret` (`>= 16` bytes) and verifies `HMAC-SHA256(AuthSecret, "rawgo-hitless-v1" || serverNonce || clientNonce || SuccessorGeneration)` in constant time (`hmac.Equal`) *before* any TCP or UDP listener FD is duplicated or exported (`RejectedAuthAttempts`).
- **Explicit Two-Phase Cutover & Safe Canary Rollback**:
  - `sess.StartServer(ctx, srv2)` reconstructs the inherited TCP `net.Listener` and UDP `net.PacketConn` on the exact same `host:port` and releases intermediate `*os.File` handles so zero FDs leak.
  - `sess.SignalReady()` sends `"READY\n"`, receives `"DRAINING\n"`, increments `CompletedHandoffs`, and (when `AutoDrainOnReadyAck: true`) triggers graceful `srv1.Drain(drainCtx)` so in-flight HTTP, WebSocket, and framed TCP requests complete with zero dropped connections.
  - `sess.Abort(reason)` (or successor crash/timeout before `"READY\n"`) closes inherited FDs, increments `AbortedHandoffs`, and leaves the predecessor generation running undisturbed.

### 6. Drain-Aware Backpressure & Hitless Keep-Alive Load-Shedding (`v0.9.0` `DrainController`)
- **`srv.EnableDrainBackpressure(DrainBackpressurePolicy)` & `NewDrainController(policy)`**: Coordinates lock-free steady-state admission (`DrainPhaseNormal`), bounded drain-window load shedding (`DrainPhaseDraining`), terminal rejection (`DrainPhaseClosed`), and predecessor HTTP/1.1 keep-alive connection cycling with **zero steady-state heap allocations** (`0 B/op`, `0 allocs/op` in `NORMAL`).
- **Keep-Alive Cycling & Bounded Drain Shedding**:
  - When `EmitDrainHeaders: true` (default via `DefaultDrainBackpressurePolicy()`), every HTTP response served during `DRAINING` emits `Connection: close` and `X-RawGo-Drain-State: draining` so upstream load balancers and HTTP/1.1 keep-alive pools immediately cycle connections to the `SCM_RIGHTS` successor generation.
  - When `MaxInFlightDuringDrain == 0`, all newly arriving HTTP requests after `BeginDrain()` shed immediately with `503 Service Unavailable`, `Retry-After: <sec>`, `Connection: close`, `X-RawGo-Drain-State: draining`, and JSON body `{"error":"server_draining","retry_after_seconds":...}` while already-admitted in-flight requests complete cleanly. When `MaxInFlightDuringDrain > 0`, up to `MaxInFlightDuringDrain` concurrent requests are admitted during `DRAINING`.
- **Event-Driven Zero-In-Flight Completion & Automatic `SCM_RIGHTS` Wiring**:
  - `dc.WaitZeroInFlight(ctx)` blocks via event-driven channel wakeup (zero polling loops) until `InFlight` reaches `0` or `GracePeriod` / `ctx` expires.
  - `srv.Drain(ctx)`, `srv.Shutdown(ctx)`, and `HitlessHandoffCoordinator` (`AutoDrainOnReadyAck: true`) automatically transition the attached `DrainController` to `DRAINING` before waiting on active connections, exposing live counters via `srv.DrainSnapshot()`.

```go
dc := srv.EnableDrainBackpressure(unified.DrainBackpressurePolicy{
	MaxInFlightDuringDrain: 0,
	RetryAfterSeconds:      1,
	GracePeriod:            10 * time.Second,
	EmitDrainHeaders:       true,
})
_ = dc // Snapshot available via srv.DrainSnapshot() or dc.Snapshot()
```

### 7. Multi-Tenant Weighted Fair-Queue (`WFQ`) Admission & Cross-Transport Deadline-Budget Propagation (`v0.10.0`)
- **`NewTenantFairQueueScheduler(TenantFairQueueConfig)` & `srv.EnableTenantFairQueue(cfg)`**: Prevents noisy-neighbor starvation across shared bounded concurrency pools (`MaxGlobalInFlight`) while spawning **zero background goroutines**:
  - **Uncontended Fast Path**: Admits immediately when `globalInFlight < MaxGlobalInFlight`, zero waiters are queued, and `tenantInFlight < MaxInFlightPerTenant`.
  - **Virtual-Finish-Time WFQ Min-Heap**: Maintains monotonic virtual time $V(t)$ and per-tenant virtual finish tags $F_i = \max(V(t), F_i^{\text{prev}}) + \text{cost} / w_i$, waking the eligible waiter (`inFlight < MaxInFlightPerTenant`) with the smallest $F_i$ on every slot release so flooding tenants absorb their own `MaxQueuedPerTenant` `429 Too Many Requests` (`Retry-After: 1`, `X-RawGo-FairQueue-Rejected: tenant_cap|global_queue_full|queue_timeout`, `ErrTenantFairQueueOverloaded`) while quiet tenants keep tiny wait latencies.
  - **Bounded Idle Eviction**: Intrusive LRU idle eviction caps tracked per-tenant state at `MaxTrackedTenants` so ephemeral/random tenant headers never leak memory (`srv.TenantFairQueueSnapshot()`).
- **`DeadlineBudgetPolicy`, `DeadlineBudgetMiddleware` & `srv.EnableDeadlineBudget(policy)`**:
  - Parses inbound remaining timeout budgets from `X-RawGo-Timeout-Ms`, gRPC-compatible `Grpc-Timeout` (`<N>H|M|S|m|u|n`), and RFC 3339 / Unix-ms `X-Request-Deadline`, applying `DefaultTimeout` when absent and clamping untrusted client requests to `MaxTimeout`.
  - **Pre-Execution Budget Guard (`MinRemainingBudget`)**: Sheds requests arriving already expired or with remaining budget `< MinRemainingBudget` (after subtracting `NetworkOverheadReserve`) immediately with `504 Gateway Timeout` (`X-RawGo-Deadline-Shed: insufficient_budget`, incrementing `ExpiredOnArrivalTotal`) *before* invoking downstream handlers, SQL queries, or subprocess workers.
  - **Cross-Transport Propagation**: Attaches `context.WithTimeout(ctx, effectiveBudget)` and provides `InjectOutboundDeadlineHeaders(ctx, h, reserve)`, `PropagateDeadlineHeaders(ctx, h)`, `DeadlineRemainingMillis(ctx)`, and `InjectDeadlineEnvelopeMeta(ctx, meta, reserve)` for HTTP, TCP, WebSocket, and UDP hops.

```go
srv.EnableTenantFairQueue(unified.TenantFairQueueConfig{
	MaxGlobalInFlight:    64,
	MaxTotalQueued:       256,
	MaxQueuedPerTenant:   16,
	MaxInFlightPerTenant: 32,
	TenantWeights:        map[string]int{"enterprise": 4, "standard": 1},
})
srv.EnableDeadlineBudget(unified.DefaultDeadlineBudgetPolicy())
```

### 8. Tail-Tolerant Outbound Hedging & Concurrency-Aware Adaptive Circuit Breaker (`v0.11.0`)
- **`HedgedExecutor[T]` & `HedgedRoundTripper`** (`hedged_client_circuit_breaker.go`):
  - **Zero Idle Goroutines**: Spawns zero background goroutines at construction or idle time.
  - **Idempotency Guard**: Automatically hedges `GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE`, `TRACE`, and `POST`/`PATCH` carrying `Idempotency-Key` or `X-Idempotency-Key` (with replayable `GetBody != nil` when a body is present); unkeyed non-idempotent `POST` never hedges unless explicitly opted in.
  - **Lock-Free `HedgeBudgetBucket` & Rolling `P95` Estimator**: Enforces a lock-free token-bucket hedge ratio (default `10%` max hedge ratio) so brownouts never trigger retry storms, supports fixed `HedgeDelay` or rolling `P95` quantile estimation (`RollingLatencyTracker`), stamps secondary attempts with `X-RawGo-Hedge-Attempt: 2`, cancels the losing attempt's `context.Context` immediately on winner selection, drains/closes losing `*http.Response` bodies with zero FD/goroutine leaks, and exposes `HedgedStats` (`PrimaryWins`, `HedgeWins`, `BudgetSuppressed`, `TailP99Ns`).
- **`AdaptiveCircuitBreaker`, `CircuitBreakerRoundTripper` & `NewResilientOutboundTransport`**:
  - Concurrency-aware `CLOSED -> OPEN -> HALF_OPEN` state machine with ring-buffer sliding failure ratio + `MinSamples`, bounded/single-flight `HalfOpenMaxProbes` gating, fast-fail `ErrCircuitOpen` (`503 Service Unavailable` via `WrapHTTP` with `X-RawGo-Circuit-State: OPEN`), neutral handling of local hedge cancellations (`context.Canceled`), and seamless composition with `DeadlineBudgetController`.

```go
transport, breaker := unified.NewResilientOutboundTransport(
	http.DefaultTransport,
	unified.DefaultHedgeConfig(),          // 10% max hedge budget + dynamic rolling P95 delay
	unified.DefaultCircuitBreakerConfig(), // Closed -> Open -> single-flight Half-Open
	unified.NewDeadlineBudgetController(unified.DefaultDeadlineBudgetPolicy()),
)
httpClient := &http.Client{Transport: transport}
_, _ = httpClient, breaker
```

### 9. Nichols–Jacobson `CoDel` Adaptive FIFO/LIFO Burst Queue & Cost-Weighted Token Admission (`v0.12.0`)
- **`CoDelLifoAdmissionController` (`codel_lifo_and_cost_admission.go`)**:
  - Bounded concurrency bulkhead (`MaxConcurrency`) + bounded O(1) intrusive doubly-linked burst queue (`MaxQueueDepth`) with an injectable `Now` clock and **zero idle goroutines**:
    - **Normal Regime (`FIFO`)**: When queue sojourn delay `now - enqueuedAt` stays below `TargetDelay` (default `5ms`), waiters are served in fair `FIFO` order.
    - **Standing-Queue Congestion Regime (`CoDel + Adaptive LIFO`)**: When minimum sojourn remains `>= TargetDelay` continuously across `Interval` (default `100ms`), switches handoff order to **LIFO** (serving the freshest arrival with intact deadline budget first) while actively shedding stale head-of-queue waiters according to CoDel's inverse-sqrt schedule (`Interval / sqrt(count)`), failing shed waiters fast with `ErrCoDelQueueShed` (`503 Service Unavailable` + `Retry-After` in `Middleware`).
- **`CostWeightedTokenLimiter`**:
  - Admits heterogeneous requests by integer `cost >= 1` (`AcquireCost(ctx, tenantID, cost)` / `ReleaseCost(cost)`), combining per-tenant cost-rate token buckets (`TokensPerSecond`, `BurstTokens`) with a global `MaxInFlightCost` ceiling (and optional `InteractiveReserveCost` headroom) so expensive `cost=50` analytical/export requests cannot starve `cost=1` interactive traffic, plus HTTP `Middleware(costClassifier)` honoring `X-RawGo-Cost` when `HonorCostHeader: true`.

```go
codel := unified.NewCoDelLifoAdmissionController(unified.DefaultCoDelLifoConfig())
costLimiter := unified.NewCostWeightedTokenLimiter(unified.CostWeightedLimiterConfig{
	TokensPerSecond:        100,
	BurstTokens:            200,
	MaxInFlightCost:        500,
	InteractiveReserveCost: 100,
	HonorCostHeader:        true,
})
srv.HandleHTTP("/api/", codel.Middleware(costLimiter.WrapHTTP(apiHandler, func(r *http.Request) int {
	if r.URL.Path == "/api/export" {
		return 50
	}
	return 1
})))
```

---

## Native Go Interoperability & Extension Points

- **Mount any `http.Handler`**:
  - `srv.HandleHTTP("/legacy/", myStdlibHandler)` or `srv.MountHTTPHandler("/v1", mux)`
- **Caller-Supplied Endpoints**:
  - `srv.ServeListeners(ctx, tcpListener, udpPacketConn)` verifies matching numeric ports (`ErrPortMismatch` on mismatch) and leaves socket close ownership with the caller on `Shutdown`.
- **Direct Raw `net.Conn` and `net.PacketConn` Services**:
  - `TCPService.ConnHandler` provides the byte-preserved `net.Conn` directly.
  - `UDPService.Handler` provides `(ctx, net.PacketConn, net.Addr, []byte)` directly.

---

## Isolated Verification Commands

`rawgo-unified` builds and passes all tests, race checks, fuzz targets, and benchmarks in complete isolation with workspaces and network proxies disabled:

```bash
cd primitives/unified
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzClassifyTCPStreamAndBytePreservation -fuzztime=3s .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzTLSClientHelloInspector -fuzztime=3s .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -benchtime=500ms .
```

See also:
- [SECURITY.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/unified/SECURITY.md)
- [PERFORMANCE.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/unified/PERFORMANCE.md)
- [PROVENANCE.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/unified/PROVENANCE.md)
- [CHANGELOG.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/unified/CHANGELOG.md)
- [PUBLICATION_CHECKLIST.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/unified/PUBLICATION_CHECKLIST.md)
