# `rawgo-dotenv` Security & Secret-Safety Engineering

Environment files routinely hold database credentials, signing keys, API tokens, and service URLs. `rawgo-dotenv` enforces strict security boundaries across parsing, variable interpolation, filesystem access, structured logging, and OS process-environment mutation.

> **Honest Threat-Model Boundary**: Plaintext `.env` files and OS environment variables are **not** an encrypted secrets vault or hardware KMS. Any process running under the same OS user (or reading `/proc/<pid>/environ` on Linux) may access OS environment variables. `rawgo-dotenv` prevents accidental disclosure, code execution, injection, and resource exhaustion within the boundaries of the operating system and Go runtime.

---

## 1. Zero Shell Evaluation & Command-Substitution Rejection

- `rawgo-dotenv` **never** invokes `/bin/sh`, `cmd.exe`, `os/exec`, or arbitrary expression evaluators during parsing or variable expansion.
- Unescaped `$(...)` command substitution and backtick-delimited `` `...` `` values fail immediately in `ModeStrict` with `ErrCommandSubstitution`.
- If a credential genuinely contains literal `$(` characters, wrap the value in single quotes (`'...'`) or escape `\$(` inside double quotes.

---

## 2. Second-Order Variable-Injection Immunity

- When `${VAR}` or `$VAR` resolves a value from another key or from `os.LookupEnv`, the resolved string is inserted as **inert literal text** and is **never** re-parsed as a template.
- A secret password containing `$` or `${OTHER_SECRET}` (for example `DB_PASS='p@ss${MASTER_KEY}'` referenced in `DATABASE_URL="postgres://app:${DB_PASS}@db/prod"`) never triggers secondary variable expansion.

---

## 3. Secret-Safe Errors, Diagnostics & Redaction

- **`ParseError`, `ResolutionError`, `PermissionError`, and `ValidationError` never include variable values.**
  - Even if a developer accidentally pastes a raw credential onto a bare line without `=` (e.g., `sk_live_...`), `ParseError` reports only `file:line:column: missing '=' in variable assignment` without echoing the line contents.
- **`RedactedValue`**:
  - Implements `fmt.Stringer`, `fmt.GoStringer` (`%#v`), `encoding.TextMarshaler`, `encoding/json.Marshaler`, and `log/slog.LogValuer`.
  - Sensitive keys automatically emit `[REDACTED]` across logs, fmt strings, and JSON responses. Explicit `.Expose()` is required to read the raw secret string.
  - `DefaultIsSensitiveKey` recognizes `SECRET`, `PASSWORD`, `PASSWD`, `PRIVATE_KEY`, `PRIVKEY`, `API_KEY`, `APIKEY`, `ACCESS_KEY`, `SIGNING_KEY`, `ENCRYPTION_KEY`, `MASTER_KEY`, `SESSION_KEY`, `TOKEN`, `CREDENTIAL`, `BEARER`, `AUTH`, `AUTH_KEY`, `WEBHOOK_KEY`, `CLIENT_KEY`, `DATABASE_URL`, `REDIS_URL`, `SMTP_URL`, `AMQP_URL`, `DSN`, `PWD_*`, and `*_PWD` (while excluding standard POSIX `PWD`).
- **`.env.example` Live-Secret Detection**:
  - `ValidateExample` / `ValidateExampleFile` inspects sensitive keys inside `.env.example` and flags non-placeholder values (such as `sk_live_...`, `ghp_...`, `AKIA...`, or high-diversity secret strings) via `DiagSuspectedLiveSecret` without echoing the suspected secret.
- **Buffer Zeroization**:
  - Mutable `[]byte` buffers allocated when reading `.env` files or `io.Reader` streams are wiped with `Zeroize(buf)` immediately after conversion. Because Go `string` values are immutable and managed by the Go garbage collector, resolved `string` values remain in memory until collected.

---

## 4. Resource-Exhaustion & Adversarial-Input Defenses

- **`MaxFileBytes` (default `4 MiB`)**: Enforced via `Stat().Size()` pre-checks and `io.LimitReader(r, maxBytes+1)` so oversized files or infinite streams fail deterministically with `ErrInputTooLarge`.
- **`MaxValueBytes` (default `1 MiB`)**: Checked prior to every builder append during expansion, halting exponential "Billion Laughs" interpolation bombs (`L0`..`L9` expanding to gigabytes at shallow depth) in microseconds with `ErrInputTooLarge`.
- **`MaxExpandDepth` (default `16`)**: Enforced across the full variable DAG independent of declaration order (`ErrMaxDepthExceeded`).
- **Cycle Detection**: Direct and indirect reference cycles fail immediately with `ErrCircularReference` and exact cycle chains (`[A -> B -> C -> A]`).

---

## 5. Filesystem & Permission Protections

- **Regular-File Verification**: Directories, FIFOs/named pipes, sockets, and device nodes are rejected (`ErrIrregularFile`) before reading so `LoadFiles` can never block indefinitely on a named pipe.
- **POSIX Permission Checks (`0600` baseline)**:
  - `PermissionWarn` (default): Emits `DiagInsecurePermissions` if group or world permissions are set on Unix/macOS/Linux.
  - `PermissionStrict`: Rejects group/world-accessible `.env` files with `*PermissionError` (`ErrInsecurePermissions`).
  - Note: POSIX group/other permission bits are not synthesized meaningfully by `os.Stat` on Windows, so mode-bit checks apply on non-Windows platforms.
- **Optional Symlink Rejection**: Setting `Options.RejectSymlinks = true` rejects symbolic links via `os.Lstat` prior to opening.
- **Profile Path-Traversal Guard**: `LoadLayered` rejects `Environment` profile names containing `/`, `\`, or `..`.

---

## 6. Concurrency & Process-Environment Mutation Boundaries

- `*dotenv.Environment` is **immutable after construction** and safe for lock-free concurrent reads across arbitrary goroutines.
- By contrast, `os.Setenv` / `os.Unsetenv` mutates **process-global state**:
  - Although Go's `syscall` package serializes individual `Setenv`/`Getenv` calls in Go land, multi-key updates are **not atomic** with respect to concurrent goroutines reading `os.Getenv`, and CGo threads reading libc `environ` outside Go's lock are inherently unsafe during concurrent `setenv`.
  - **Best Practice**: Prefer isolated `*dotenv.Environment` instances (`LoadLayered`, `LoadFiles`, `ParseWithOptions`). When `Apply`, `Load`, or `Overload` is needed for legacy libraries reading `os.Getenv`, invoke it once during single-threaded `main()` initialization before starting goroutines or network listeners.
