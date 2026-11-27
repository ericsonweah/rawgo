# RawGo Cross-Language Application Runtime (`examples/rawgo-runtime`)

Production-grade Application Runtime Kernel (`kernel.Kernel`) and runnable non-web CLI (`rawgo-runtime`) composing standalone RawGo primitives strictly through their public APIs without requiring MVC:

- **`github.com/ericsonweah/rawgo/primitives/unified` (`v0.3.0`)**: Single-address TCP + UDP listener coordination, TLS/mTLS identity enforcement, automated ACME `TLS-ALPN-01` hook, fail-closed PROXY protocol v1/v2 parsing, hitless listener FD export/inheritance (`ExportListenerFiles` / `StartInheritedFiles` / `SCM_RIGHTS`), shared-UDP-port QUIC demultiplexing, and dynamic live service registration/withdrawal.
- **`github.com/ericsonweah/rawgo/primitives/acme` (`v0.1.0`)**: RFC 8555 ACME v2 `ES256` JWS client, `HTTP-01`, RFC 8737 `TLS-ALPN-01` (`"acme-tls/1"` critical OID `1.3.6.1.5.5.7.1.31`), `DNS-01`, AES-256-GCM at-rest `FileCertStore`, and singleflight renewal `Manager`.
- **`github.com/ericsonweah/rawgo/primitives/bridge` (`v0.2.0`)**: Destination SSRF/socket confinement (`DestinationPolicy`), header sanitization, full-duplex TCP/UDP/HTTP/SSE/WebSocket relays, native FastCGI v1 (`FastCGIRelay` with `FCGI_KEEP_CONN` pooling for `php-fpm`), bidirectional `"RBG1"` (`rawgo.bridge/v1` minor `1`) host callbacks, and 3-stage `StageDispatchedUncertain` non-replay.
- **`github.com/ericsonweah/rawgo/primitives/pm` (`v0.2.0`)**: OS subprocess supervision (`ShellMode=false`), `-pgid` process-group reaping, orphanless `Detach` + `RecoverAndReconcileWithSecrets` PID adoption across Kernel restarts, bounded restart backoff, and ring-buffered log capture.
- **`github.com/ericsonweah/rawgo/primitives/discovery` (`v0.1.0`)**, **`store` (`v0.2.0`)**, **`resilience` (`v0.1.0`)**, **`waf` (`v0.1.0`)**, **`telemetry` (`v0.1.0`)**, **`quic` (`v0.1.0`)**, **`vault` (`v0.2.0`)**, and **`access` (`v0.3.0`)**: Desired-state crash recovery, weighted canary splitting with automatic SLO circuit-breaker rollback, Edge WAF ingress shield, cross-language W3C distributed trace waterfalls/SVG flamegraphs/OTLP export, and scoped-token Admin API (`/_runtime/admin/*`).

## Reusable Zero-Dependency Guest SDKs

- **PHP 8.4+ (`sdk/php/RawGoBridge.php`)**: Single-file stdlib-only `RawGoBridge` SDK with `stream_select()` connection multiplexing, unary & streaming handlers, cooperative wire `CANCEL`, W3C `traceparent` child span emission, and bidirectional `$ctx->callHost(...)` callbacks into Go host services (`host.kv.*`, `host.discovery.resolve`, `host.telemetry.span`, plus custom registered handlers).
- **Python 3.12+ (`sdk/python/rawgo_bridge.py`)**: Single-file stdlib-only sync (`BridgeWorker`, `ThreadingMixIn`) and `asyncio` (`AsyncBridgeWorker`) SDK with unary & streaming handlers, cooperative wire `CANCEL`, W3C `traceparent` propagation, and bidirectional `ctx.call_host(...)` / `await ctx.call_host(...)`.

## Separate Workload Support Status

| Target Ecosystem | Status | Exercised Profile |
|---|---|---|
| **RawPress (`/Users/ericsonweah/sites/projects/php/rawpress` + `php-fpm` FastCGI v1)** | **Verified (Real Checkout + Reference Fixture)** | Real Laravel 12 + Jetstream + Livewire 3 `RawPress` application booted through `bootstrap/app.php` under supervised `php-fpm` (`PHP 8.4.27 (fpm-fcgi)`, `ServiceModeFastCGI`, `StripHTTPPrefix`, ephemeral `/tmp` storage & cache overrides with zero writes to checkout via `testdata/php/real_rawpress_runner.php`) + standalone `testdata/php/rawpress_fcgi_index.php` & `testdata/php/rawpress_front.php` |
| **RawPHP (`/Users/ericsonweah/sites/projects/php/rawphp` `v1.2.0` + `RawGoBridge.php` SDK)** | **Verified (Real Checkout + `"RBG1"` SDK)** | Real `RawPHP\Mvc\Application` + `RawPHP\Validation\Validator` + `RawPHP\Mvc\Bridge\HttpServerKernelBridge` running on `RawPHP\HttpServer\HttpServer` (`testdata/php/real_rawphp_mvc_daemon.php`: JSON API, HTTP `422` validation errors, SSE `/events`, fault-isolated `250.5 ms` crash recovery) + multi-replica `sdk/php/RawGoBridge.php` (`testdata/php/rbg1_sdk_worker.php` bidirectional `host.kv.*` callbacks) |
| **RawPy (`/Users/ericsonweah/sites/projects/python/RawPy` Web/WS + Non-Web `RPT1`/`RPU1` + SDK)** | **Verified (Real Checkout Web & Non-Web + `"RBG1"` SDK)** | Real `RawPy` `examples/inventory_app` (`RawPyMVCApp` + `rawpy-http` + ephemeral seeded SQLite `ProductRepository` + RFC 6455 `/ws/inventory` via `testdata/python/real_rawpy_mvc_runner.py`), real non-web `rawpy_tcp` (`AsyncTCPServer`/`AsyncTCPClient` `"RPT1"` framed RPC) & `rawpy_udp` (`AsyncUDPServer`/`AsyncUDPClient` `"RPU1"` HMAC-SHA256 telemetry) on the same unified IP:port (`testdata/python/real_rawpy_nonweb_workers.py`), plus `sdk/python/rawgo_bridge.py` |
| **Standalone Reference Consumers & Native Go CLI** | **Verified** | Self-contained stdlib-only PHP/Python workers (`testdata/{php,python}`) runnable when sibling checkouts are absent, plus `cmd/rawgo-runtime` (`selfcheck`, `matrix`, `serve`), automated ACME `TLS-ALPN-01`, Edge WAF, shared-UDP-port QUIC, and scoped-token Admin API |

## Verification Commands

```sh
cd examples/rawgo-runtime
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo-runtime matrix
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo-runtime selfcheck
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -count=1 -run TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort .
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
```
