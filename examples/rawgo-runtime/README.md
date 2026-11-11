# RawGo Cross-Language Application Runtime (`examples/rawgo-runtime`)

Reference Application Runtime Kernel and runnable non-web CLI (`rawgo-runtime`) composing four standalone RawGo primitives strictly through their public APIs without requiring MVC:

- **`rawgo.local/primitives/unified` (`v0.2.0`)**: Single-address TCP + UDP listener coordination, TLS/mTLS identity enforcement, deterministic lock-free protocol selection, and dynamic live service registration/withdrawal.
- **`rawgo.local/primitives/bridge` (`v0.1.0`)**: Destination SSRF/socket confinement (`DestinationPolicy`), header sanitization, full-duplex TCP/UDP/HTTP/SSE/WebSocket relays, the versioned binary cross-language wire contract (`rawgo.bridge/v1`, magic `"RBG1"`), and 3-stage `StageDispatchedUncertain` non-replay.
- **`rawgo.local/primitives/pm` (`v0.1.0`)**: OS subprocess supervision (`ShellMode=false`), `-pgid` process-group reaping, bounded restart backoff, crash-loop budgets, and ring-buffered log capture.
- **`rawgo.local/primitives/discovery` (`v0.1.0`)**: Capability catalog, generation-fenced leases, and live readiness/liveness/draining transitions.

## Explicit Architectural Ownership

1. **`rawgo-unified`**: Owns listeners, protocol classification, and connection handoff.
2. **`rawgo-bridge`**: Owns forwarding, wire framing (`rawgo.bridge/v1`), and uncertain-outcome error discipline.
3. **`kernel.Kernel`**: Composes `unified` + `bridge` + `pm` + `discovery`, enforces `ExecutableTrustPolicy` (canonical symlink resolution, non-world-writable permissions, SHA-256 binary/script digest pinning, explicit argv, environment allowlist + secret redaction), provisions `0700` Unix-socket IPC per staged generation, and guarantees non-disruptive atomic service updates.
4. **Target Frameworks (`RawPress`, `RawPHP`, `RawPy`, Go services)**: Retain 100% ownership of their native entry points, application semantics, and dependencies.

## Separate Workload Support Status

| Target Ecosystem | Status | Exercised Profile |
|---|---|---|
| **RawPress** | Verified | `testdata/php/rawpress_front.php` (PHP `8.4.27` WordPress/RawPress hooks, constant-time `X-Raw-Secret` `/__rawpress/status`, JSON actions, SSE streaming) + `examples/rawpress-forge` |
| **RawPHP** | Verified (reference worker) | `testdata/php/rawphp_bridge_worker.php` (PHP `8.4.27` native stream-socket `rawgo.bridge/v1` unary + streaming worker; external `RawPHP` repo outside workspace not accessed) |
| **RawPy** | Verified (reference workers) | `testdata/python/bridge_worker.py` (`Python 3.12.4` native `rawgo.bridge/v1` compute, streaming & cooperative wire `CANCEL`) + `testdata/python/udp_collector.py` (UDP datagram collector on shared unified port; external `RawPy` repo outside workspace not accessed) |
| **Native Go / Non-Web CLI** | Verified | `cmd/rawgo-runtime` (`selfcheck`, `matrix`, `serve`) + native HTTP, WebSocket, RawGo TCP Envelope v1, and RawGo UDP Envelope v1 |

## Verification Commands

```sh
cd examples/rawgo-runtime
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo-runtime selfcheck
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
```
