# Security Policy & Hardening — `rawgo-support` (`v0.2.0`)

## 1. Zero Supply-Chain Surface
`github.com/ericsonweah/rawgo/primitives/support` uses exclusively the Go standard library (`CGO_ENABLED=0`, zero `require`/`replace` directives). There are no third-party transitive dependencies.

## 2. Defensive Boundaries & Resource Safety
- **Recursion Depth Limits (`MaxNestingDepth = 32`)**: `GetPath`, `SetPath`, `FlattenMap`, and `UnflattenMap` enforce an explicit maximum nesting depth (`32`) and return `ErrMaxDepthExceeded` on deeply nested payloads to prevent stack exhaustion.
- **Overflow-Checked Coercion**: `CoerceInt64` rejects `uint64 > math.MaxInt64` and non-integral or out-of-range `float64` values with `ErrNumericOverflow` rather than silently wrapping.
- **UTF-8 Rune-Safe Masking & Truncation**: `MaskSensitive` and `TruncateRunes` operate on UTF-8 rune boundaries so multi-byte characters are never split into invalid UTF-8 sequences, and short secrets (`runeLen <= visiblePrefix + visibleSuffix`) are fully masked (`"****"`).
- **Bounded Concurrency & Panic Isolation**: `ParallelMap` and `ParallelMapSettled` bound active worker goroutines (`maxConcurrency`), respect `context.Context` cancellation, and recover worker panics into structured `*PanicError` errors rather than crashing the host process.
- **Cryptographic Retry Jitter**: `Retry[T]` derives backoff jitter using `crypto/rand` rather than predictable pseudo-random seeds.
