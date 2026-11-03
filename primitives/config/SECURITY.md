# Security Policy & Secret-Handling Guarantees (`rawgo-config`)

Configuration routinely carries credentials, signing keys, tokens, and connection strings. `rawgo-config` treats secret protection and input boundary safety as first-class architectural invariants.

## 1. Secret Identification & Propagation

A configuration entry is marked `sensitive = true` when any of the following hold:

1. **Key-Name Heuristics (`IsSensitiveKey`)**: Zero-allocation case-insensitive matching across flat, dot, and hyphenated paths for `SECRET`, `PASSWORD`, `PASSWD`, `TOKEN`, `PRIVATE_KEY`, `API_KEY`, `CREDENTIAL`, `DSN`, `COOKIE_KEY`, `SIGNING_KEY`, `AUTH_KEY`, `ENCRYPTION_KEY`, and `SMTP_PASS`.
2. **Explicit API Metadata**:
   - `SecretValue` / `NewSecret(raw)` values passed to `LayerBuilder.Set`, `SetValue`, or `MapSource`.
   - `LayerBuilder.SetSensitive(key, value)` in custom secret-manager adapters.
   - `cfg.MarkSensitive(keys...)` or `cfg.Secret(key)` / `cfg.RequireSecret(key)`.
   - `Rule{Sensitive: true}` in `Schema` / `Validate`.
   - Struct field tag `` `config:"...,sensitive"` `` or `SecretValue` field types.
3. **Automatic Interpolation Taint Propagation**: If key `PRIMARY_ENDPOINT` (`"postgres://app:${db.password}@${db.host}/app"`) interpolates any sensitive key (`db.password`), `PRIMARY_ENDPOINT` automatically inherits `sensitive = true`—even when its own key name does not match `IsSensitiveKey`.

## 2. Redaction Guarantees

- `SecretValue` implements `fmt.Stringer`, `fmt.GoStringer`, `slog.LogValuer`, and `json.Marshaler`, emitting `"[REDACTED]"` (or `""` when empty). Raw secret bytes are accessible **only** via explicit `.Expose()`.
- `*Config` and `Value` implement `slog.LogValuer`; `cfg.RedactedSnapshot()` and `Value.Raw()` never emit plaintext secrets.
- `*AccessError`, `*DecodeError`, `*InterpolationError`, and `*ValidationError` redact sensitive values (including suppressing raw `encoding.TextUnmarshaler` errors on sensitive struct fields so custom unmarshalers cannot echo secret inputs into logs).

## 3. Safe Interpolation & Resource Boundaries

- **Cycle & Depth Protection**: Interpolation uses tri-color DFS graph traversal with `DefaultMaxInterpolationDepth = 32`, returning `*InterpolationError` (`ErrCodeCycle` / `ErrCodeMaxDepth`) without echoing secret values.
- **Regular-File & Size Enforcement**: `JSONFile`, `JSONFS`, `WithJSONFile`, and `WithDotEnvFile` verify `info.Mode().IsRegular()` (rejecting directories, FIFOs, sockets, and device nodes while permitting standard symlinked regular files such as Kubernetes ConfigMaps/Secrets) and cap reads at `DefaultMaxFileBytes` (`4 MiB`, configurable via `WithMaxFileBytes`).
- **Environment Variable Trust**: Ambient OS environment variables can be restricted by prefix (`Env("APP_")`) and explicit key allowlists (`WithEnvAllowlist(...)`) so untrusted ambient variables cannot override internal namespaces.

## 4. Explicit Non-Guarantees

- **No Custom Cryptography**: `rawgo-config` does not invent custom encryption schemes. External secret managers (Vault, AWS Secrets Manager, GCP Secret Manager, KMS) integrate via `CustomSource` in the consuming application.
- **No Guaranteed Go Heap Erasure**: Because Go `string` values are immutable and garbage-collected, `rawgo-config` does **not** claim guaranteed physical RAM zeroing of loaded strings.
- **Authorized Caller Responsibility**: Once an application calls `SecretValue.Expose()`, protecting that plaintext string is the caller's responsibility.

## 5. Reporting Security Issues

Until a public repository security advisory endpoint is designated by the project owner, document and report security defects directly to the repository maintainers in private channels without committing real credentials or exploit payloads.
