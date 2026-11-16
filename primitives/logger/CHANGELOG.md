# Changelog — `github.com/ericsonweah/rawgo/primitives/logger`

## `v0.1.0` (2026-11-05)

- Initial release of `github.com/ericsonweah/rawgo/primitives/logger` (`rawgo-logger`).
- Full `log/slog.Handler` conformance verified by `testing/slogtest.TestHandler` for both `FormatJSON` and `FormatText`.
- Extended severity levels (`LevelTrace`, `LevelDebug`, `LevelInfo`, `LevelNotice`, `LevelWarn`, `LevelError`, `LevelCritical`) and runtime-mutable `DynamicLevel`.
- Fail-closed sensitive-data `Redactor` supporting `RedactReplace`, `RedactRemove`, `RedactMaskPartial`, `RedactHash`, and `RedactCustom` across path rules, exact keys, key fragments, `AllowPaths`/`AllowKeys`, `LogValuer` resolution, deep composite values (`map`, `slice`, `struct`), and credential value patterns, plus atomic `UpdatePolicy` re-evaluating prebound child-logger attributes.
- Composable `FilterHandler` (`LevelRangeFilter`), `MultiHandler` fan-out with error isolation, and `SamplingHandler` with `_suppressed_count` and `DroppedSampled` metrics.
- Synchronous and bounded asynchronous execution (`MaxQueuedRecords`, `MaxQueuedBytes`, `MaxRecordBytes`) with `OverflowBlock`, `OverflowDropNewest`, `OverflowDropOldest`, and `OverflowReject`, pre-enqueue immutable framing, and `AcceptedSeq`/`WrittenSeq`/`FlushedSeq`/`SyncedSeq` watermarks.
- Single-writer `RotatingFileSink` with size and time rotation, collision-free backup naming, `0600` permissions, `Reopen(ctx)`, strict ownership-scoped retention (`MaxBackups`, `MaxAge`), and stdlib gzip compression.
- Explicit resource ownership (`OwnWriter`), derived child logger close protection, and recursion-safe `OnError`/`OnDrop` hooks.


## `v0.2.0` (2026-11-16)

### Added
- `TailSamplingHandler` (`tailsampling_pii_and_audit_chain.go`): trace-aware adaptive tail sampling (`608.2 ns/op`, `0 B/op`, `0 allocs/op` healthy drop) with retroactive trace promotion on `Error` or `SlowThreshold`.
- `StructuralPIIRedactor`: zero-regex linear-time Luhn PAN, JWT, bearer token, and email redactor (`877.2 ns/op`, `1 alloc/op`).
- `TamperEvidentAuditLog` & `VerifyAuditLogChain`: HMAC-SHA256 hash-chained NDJSON audit logs.
