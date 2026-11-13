# `github.com/ericsonweah/rawgo/primitives/observe`

Standalone, zero-dependency observability primitive for Go providing secret-redacting structured logging (`log/slog`), request correlation IDs, in-process metrics (`Counter`, `Gauge`, `Histogram`), and health probes.

## Capabilities

- **Automatic Secret Redaction**: Redacts sensitive attribute keys (`password`, `secret`, `token`, `authorization`, `cookie`, `api_key`, `dsn`, `csrf`, etc.) across flat and nested `slog.Group` attributes.
- **Bounded Diagnostic Ring Buffer**: Retains recent redacted log entries in-memory (`RecentEntries`) for operator diagnostics without exposing credentials.
- **Correlation IDs & HTTP Telemetry**: Generates/propagates `X-Request-ID`, tracks in-flight requests, status counters, and latency histograms.
- **Health Checks**: Executes component checks with per-probe context timeouts and serves `/healthz` without leaking internal connection errors.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
