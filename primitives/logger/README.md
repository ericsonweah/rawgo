# `github.com/ericsonweah/rawgo/primitives/logger` (`rawgo-logger`)

`rawgo-logger` is a 100% zero-third-party-dependency, production-hardened structured logging primitive for Go built on `log/slog`.

It extends native Go logging with configurable path/key/value redaction, dynamic runtime policy updates, level-range filtering, multi-sink fan-out, window sampling with explicit loss accounting, bounded asynchronous buffering with backpressure policies, single-writer size- and time-based log file rotation with gzip compression and strict ownership retention, and explicit resource lifecycle management.

---

## Key Capabilities

1. **Native `log/slog` Interoperability (`slog.Handler` & `*slog.Logger`)**
   - Full `slog.Handler` compliance verified by `testing/slogtest.TestHandler` across both `FormatJSON` and `FormatText`.
   - Extended severity levels (`LevelTrace`, `LevelDebug`, `LevelInfo`, `LevelNotice`, `LevelWarn`, `LevelError`, `LevelCritical`) and runtime-mutable `DynamicLevel`. Severity levels never call `os.Exit` or `panic`.
   - Canceled log-call `context.Context` values never abort record processing or correlation extraction; lifecycle deadlines apply only to `Flush(ctx)` and `Close(ctx)`.
   - Opt-in synchronous context correlation extraction (`correlation_id`, `trace_id`, `span_id`, `parent_span_id`, `request_id`, `tenant_id`, `WithContextAttrs`, and custom `ContextExtractor`s) without retaining request contexts in background queues.
   - Explicit standard-library `log.Logger` bridging (`NewStdLogger`) and reversible global default installation (`SetDefault`).

2. **Fail-Closed Sensitive-Data Redaction (`Redactor` & `RedactPolicy`)**
   - Supports `RedactReplace` (`[REDACTED]`), `RedactRemove` (attribute elision), `RedactMaskPartial` (bounded prefix/suffix preservation with short-secret fallback), `RedactHash` (`sha256:<16hex>` correlation hash), and `RedactCustom` (`FieldRedactor`).
   - Deterministic rule precedence:
     1. `PathPattern` rules (`"auth.credentials.token"`, `"*.secret"`, `"headers.**"`, longest/most specific first)
     2. `AllowPaths` exemptions (`"public.api_key_id"`)
     3. `ExactKey` rules
     4. `AllowKeys` exemptions (`"token_count"`)
     5. `KeyFragment` rules + `ExtraKeyFragments` + built-in default sensitive fragments
     6. Value-level credential pattern scrubbers (Bearer tokens, JWTs, PEM private keys, `scheme://user:pass@host` URLs, and inline `key=value` secrets in strings, messages, and errors).
   - Deeply traverses prebound child attributes, nested `slog.Group`s, `slog.LogValuer`s (bounded to `MaxResolveDepth` with panic recovery), `map`s, `slice`s, exported `struct` fields, and structured errors (`StructureErrors: true`).
   - Atomic runtime policy updates via `Redactor.UpdatePolicy` take immediate effect on previously bound child-logger attributes without un-redacting secrets scrubbed at bind time.
   - Fail-closed guarantee: redaction errors, panics, or depth violations emit `[REDACTED:ERROR]` or `[REDACTED:PANIC]` and never fall back to emitting raw protected values.

3. **Output Framing, Sanitization, and Routing**
   - Single-line `\n`-delimited JSON (`FormatJSON`) and key=value text (`FormatText`).
   - Escapes untrusted control characters (`\n`, `\r`, `\t`, `\x00`, `\x1b` ANSI escape sequences) to prevent log line forging and terminal injection.
   - Converts `NaN`, `+Inf`, and `-Inf` floats to safe string tokens (`"NaN"`, `"+Inf"`, `"-Inf"`), breaks pointer/map/slice cycles (`"<cycle_detected>"`), and handles `func`/`chan` values safely so JSON encoding never fails.
   - Optional `DedupeAttributes` (last-wins within each group) and `PreventKeyCollisions` (renames top-level user attributes colliding with `"time"`, `"level"`, `"msg"`, `"source"` to `"attr_<key>"`).
   - Composable `FilterHandler` (`LevelRangeFilter`), `MultiHandler` fan-out with per-sink error isolation, and `SamplingHandler` with `_suppressed_count` and `DroppedSampled` metrics.

4. **Buffering, Asynchronous Execution, and Completion Watermarks**
   - Synchronous mode (default) and bounded asynchronous mode (`AsyncConfig{Enabled: true}`).
   - Bounded simultaneously by `MaxQueuedRecords` (default `4096`), `MaxQueuedBytes` (default `8 MiB`), and `MaxRecordBytes` (default `256 KiB`).
   - Pre-enqueue immutable byte framing: caller mutations to `[]byte`, `map`, or `struct` arguments after `Info(...)` returns cannot race with the background worker, and pooled formatting buffers (`sync.Pool`) are never aliased in the queue.
   - Backpressure policies: `OverflowBlock` (with `BlockTimeout`), `OverflowDropNewest`, `OverflowDropOldest`, and `OverflowReject`.
   - Explicit monotonic watermarks in `StatsSnapshot`: `AcceptedSeq`, `WrittenSeq`, `FlushedSeq`, and `SyncedSeq` (with `SupportsSync` distinguishing OS storage `fsync` from userspace buffer flush).

5. **Single-Writer File Rotation and Retention (`RotatingFileSink`)**
   - Size-based (`MaxBytes`) and time-based (`Interval`) rotation coordinated under the sink mutex so records are never split mid-line.
   - Collision-free backup naming (`<stem>-<YYYYMMDDTHHMMSS.uuuuuuZ0700>-<seq><ext>[.gz]`).
   - Advisory single-writer file locking (`<Path>.lock` + in-process registry) returning `ErrFileLocked` on dual-writer conflicts.
   - Restrictive `0600` default file mode and `0700` directory mode.
   - Strict ownership-only retention pruning (`MaxBackups`, `MaxAge` with backward clock-skew protection): foreign files, symlinks, and directories in the same directory are never deleted.
   - Standard-library `compress/gzip` compression via atomic `.gz.tmp` rename and startup cleanup of interrupted `.gz.tmp` artifacts.
   - Explicit `Reopen(ctx)` for external `logrotate` / `SIGHUP` workflows.

6. **Explicit Resource Ownership and Lifecycle (`Flush`, `Close`)**
   - Caller-supplied `io.Writer`s and standard streams (`os.Stdout`, `os.Stderr`) default to `OwnWriter: false` and are never closed on `Logger.Close`. Module-managed rotating files are owned and closed on `Logger.Close`.
   - Closing a derived child logger (`child := root.With(...)`) flushes buffered records and deactivates only `child` without closing or invalidating `root` or sibling derived loggers.
   - Recursion-safe `OnError` and `OnDrop` callbacks suppress accidental self-logging loops (`DroppedRecursive`).

---

## Configuration Defaults Summary

| Setting | Default | Notes |
| :--- | :--- | :--- |
| `Writer` | `os.Stderr` (when `File == nil`) | Caller-owned (`OwnWriter: false`); `os.Stdout`/`os.Stderr` are never closed. |
| `Format` | `FormatJSON` | Single-line NDJSON (`\n`-terminated). |
| `Level` | `LevelInfo` (`0`) | Accepts static `slog.Level`, `*DynamicLevel`, or `*slog.LevelVar`. |
| `Redact` | `DefaultRedactPolicy()` | Mask `"[REDACTED]"`, 23 sensitive key fragments, value-pattern scrubbing enabled, `MaxResolveDepth: 8`, `MaxValueDepth: 8`, `MaxCollectionElements: 128`, `MaxStringBytes: 32 KiB`. |
| `MaxRecordBytes` | `256 KiB` | Rejects with `ErrRecordTooLarge` unless `TruncateOversize: true`. |
| `Async.Enabled` | `false` | Synchronous execution by default; when enabled, defaults to `MaxQueuedRecords: 4096`, `MaxQueuedBytes: 8 MiB`, `OverflowBlock` (`BlockTimeout: 100ms`). |
| `File.FileMode` / `DirMode` | `0600` / `0700` | Single-writer lock (`<Path>.lock`) enabled by default; `MaxBytes` defaults to `100 MiB` if `Interval <= 0`. |

---

## Standalone Usage Example

```go
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/ericsonweah/rawgo/primitives/logger"
)

func main() {
	log, err := logger.New(logger.Config{
		Writer:         os.Stdout,
		Format:         logger.FormatJSON,
		Level:          logger.LevelInfo,
		ExtractContext: true,
	})
	if err != nil {
		panic(err)
	}
	defer func() { _ = log.Close(context.Background()) }()

	ctx := logger.WithCorrelationID(context.Background(), "req-1001")
	log.InfoContext(ctx, "user authenticated",
		slog.String("username", "alice"),
		slog.String("password", "s3cr3t"), // emitted as "[REDACTED]"
	)
}
```

---

## Verification Commands

```sh
cd primitives/logger
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=1 go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -fuzz=FuzzRedactorAndJSONFraming -fuzztime=5s ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -fuzz=FuzzBackupFilenameOwnershipParser -fuzztime=5s ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=BenchmarkCompare -benchmem ./...
```


## v0.2.0 Capabilities

- **Adaptive Trace-Aware Tail Sampling (`TailSamplingHandler`)**: Zero-allocation healthy trace dropping (`608.2 ns/op`, `0 B/op`, `0 allocs/op`) with retroactive full-trace promotion on `Error` or `SlowThreshold`.
- **Zero-Regex Structural PII Redactor (`StructuralPIIRedactor`)**: Linear-time Luhn PAN, JWT, bearer token, and email scrubbing (`877.2 ns/op`, `1 alloc/op`).
- **HMAC-SHA256 Tamper-Evident Audit Chain (`TamperEvidentAuditLog`, `VerifyAuditLogChain`)**: Cryptographically chained NDJSON audit logs detecting modification, reordering, or deletion.
