# Security & Sensitive-Data Protection Contract — `github.com/ericsonweah/rawgo/primitives/logger`

## 1. Redaction Architecture & Fail-Closed Guarantee

`rawgo-logger` enforces sensitive-data redaction synchronously during `Handler.Handle` and `Handler.WithAttrs` **before** any record enters:
- In-memory asynchronous queues (`managedSink`),
- Diagnostic ring buffers (`RingBuffer`),
- Output formatters (`slog.JSONHandler` / `slog.TextHandler`),
- Fallback frames (`_encoding_fallback`, `_truncated`), or
- Underlying `io.Writer` / `RotatingFileSink` destinations.

### Fail-Closed Invariant
- If a custom `FieldRedactor` returns an error or panics, `Redactor` emits `"[REDACTED:ERROR]"` (`RedactedErrorMask`) and increments `StatsSnapshot.RedactionErrors`. It **never** falls back to emitting the unredacted value.
- If a `slog.LogValuer` panics during `.LogValue()` resolution, `Redactor` recovers and emits `"[REDACTED:PANIC]"` (`RedactedPanicMask`).
- If a `slog.LogValuer` recurses beyond `MaxResolveDepth` (default `8`), resolution stops and emits `"[REDACTED:ERROR]"`.
- For `RedactMaskPartial`, strings shorter than `PrefixKeep + SuffixKeep + 4` runes are replaced completely with `Policy.Mask` (`"[REDACTED]"`) to prevent short secrets (such as 4-digit PINs) from leaking characters.

## 2. Dynamic Policy Updates & Prebound Attributes

- When `WithAttrs` / `Logger.With` binds attributes onto a child logger:
  - Attributes that match an active redaction rule at bind time are scrubbed immediately (`alreadyRedacted = true`) so raw secrets are not retained in memory.
  - Attributes that are permitted at bind time are stored alongside the policy generation number (`Redactor.Generation()`).
- Calling `Redactor.UpdatePolicy(newPolicy)` atomically swaps the compiled policy and increments the generation counter:
  - Previously bound child-logger attributes that were formerly allowed are automatically re-evaluated against `newPolicy` on the next log call.
  - Attributes that were already scrubbed at bind time remain redacted even if `newPolicy` is more permissive.

## 3. Injection, Framing, and Traversal Bounds

- **Control-Character & Log-Injection Defense**: Raw control characters (`\x00`–`\x1f`, `\x7f`), including `\n`, `\r`, and `\x1b` (ANSI terminal escapes), are escaped in strings and messages before formatting so untrusted input cannot forge new log entries or manipulate operator terminals.
- **Bounded Reflection & Cycle Detection**: Deep inspection of `slog.Any` values (`map`, `slice`, `struct`, pointers) tracks visited pointers to break cycles (`"<cycle_detected>"`) and enforces `MaxValueDepth` (default `8`), `MaxCollectionElements` (default `128`), and `MaxStringBytes` (default `32 KiB`).
- **Reserved-Key Collision Prevention**: Setting `PreventKeyCollisions: true` prefixes top-level user attributes named `"time"`, `"level"`, `"msg"`, or `"source"` with `"attr_"` so untrusted attribute maps cannot spoof record timestamps, levels, or messages.

## 4. Documented Protection Boundary

- Key- and path-based redaction rules match structured attribute names and dot-delimited group/map/struct paths.
- Built-in value scrubbers (`ScrubValues: true`) detect standard Bearer tokens, JWTs (`eyJ...`), PEM private key blocks, URL userinfo passwords (`scheme://user:pass@host`), and inline `password=...`/`secret=...`/`token=...`/`api_key=...` patterns.
- Arbitrary application-specific secret formats embedded inside unstructured free-form text or custom binary/string serializers that do not match a configured key, path, or value pattern are not automatically discovered; register domain-specific `RedactRule`s or `slog.LogValuer` implementations for custom secret formats.

## 5. File Permissions & Ownership Safety

- `OpenRotatingFile` creates files with `0600` permissions and parent directories with `0700` permissions by default, and enforces `Chmod(0600)` on open.
- Single-writer ownership is enforced via `<Path>.lock` (`syscall.Flock` on Unix + in-process path registry).
- Retention pruning (`MaxBackups`, `MaxAge`) parses and verifies the exact `<stem>-<timestamp>-<seq><ext>[.gz]` backup naming pattern and skips symlinks, directories, and foreign files.
