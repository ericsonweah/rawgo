// Package logger provides rawgo-logger: a standalone, 100% zero-dependency,
// production-hardened structured logging primitive for Go built on log/slog.
//
// # Architecture & Interoperability
//
// Package logger extends the Go standard library's log/slog package with:
//   - Full slog.Handler semantics (Enabled, Handle, WithAttrs, WithGroup,
//     LogValuer resolution, empty-group elision, inline-group flattening,
//     caller source capture, and concurrent derived loggers), verified by
//     testing/slogtest.
//   - Configurable fail-closed sensitive data redaction (removal, replacement,
//     partial masking, SHA-256 pseudonymization, and custom field redactors)
//     by exact key, key fragment, dot-delimited attribute path, and value
//     pattern across prebound attributes, nested groups, resolved LogValuers,
//     deep maps/slices/structs, enriched context metadata, and errors.
//   - Dynamic redaction policy updates (Redactor.UpdatePolicy) that take
//     immediate effect across both new records and previously bound child-logger
//     attributes without un-redacting values scrubbed at bind time.
//   - Composable level-range filtering, predicate routing, multi-sink fan-out
//     with independent error isolation, and deterministic window sampling with
//     explicit loss accounting.
//   - Synchronous and bounded asynchronous/buffered execution with dual record
//     count and byte capacity limits, pre-enqueue immutable framing (eliminating
//     caller mutation races and request context retention), configurable
//     overflow policies (Block, DropNewest, DropOldest, Reject), and explicit
//     Accepted, Queued, Written, Flushed, and Synced watermarks.
//   - Single-writer size- and time-based log file rotation with collision-free
//     naming, 0600 default permissions, SIGHUP/external Reopen support, strict
//     ownership-scoped backup retention (MaxBackups, MaxAge, clock-skew guard),
//     and bounded standard-library gzip compression.
//   - Explicit resource ownership and lifecycle barriers (Flush, Close/Shutdown)
//     that protect caller-owned streams and prevent derived child loggers from
//     invalidating shared parent sinks.
//
// # Zero Side Effects on Import
//
// Importing github.com/ericsonweah/rawgo/primitives/logger starts zero goroutines, opens zero
// files, and does not modify log.Default() or slog.Default(). All workers,
// file descriptors, locks, and global bridges are activated explicitly.
//
// # First-Party Code Provenance
//
// Package logger is completely self-contained and imports only the Go standard
// library. Two small mechanisms were adapted from RawGo first-party primitives
// and are owned and maintained independently within this module:
//   - Unix advisory file locking (flock_unix.go / flock_other.go) adapted from
//     github.com/ericsonweah/rawgo/primitives/queue (v0.2.0).
//   - Default sensitive key fragment baseline and W3C traceparent / correlation
//     context extraction conventions adapted from github.com/ericsonweah/rawgo/primitives/observe (v0.1.0).
package logger
