# Changelog — `rawgo-dotenv`

All notable changes to `github.com/ericsonweah/rawgo/primitives/dotenv` are documented in this file.

## [v0.1.0] — Local Release Candidate

### Added
- **Standalone Zero-Dependency Module**: Created `primitives/dotenv` (`module github.com/ericsonweah/rawgo/primitives/dotenv`, `go 1.27`) with zero third-party, `golang.org/x/*`, CGo, or sibling RawGo dependencies and zero import-time side effects.
- **Linear-Time Single-Pass Parser**:
  - Support for `KEY=VALUE`, `export KEY=VALUE`, empty values, unquoted values with inline `#` comments and `\#`/`\$`/`\ ` escapes, single-quoted multiline raw strings, double-quoted multiline strings with full escape sequences (`\n`, `\r`, `\t`, `\"`, `\'`, `\\`, `\$`, `\a`, `\b`, `\f`, `\v`, `\uXXXX`, `\UXXXXXXXX`, line continuations), and optional literal backtick strings.
  - Automatic UTF-8 BOM stripping, UTF-16 BOM & NUL-byte rejection, SIMD/word-accelerated UTF-8 validation, `ModeStrict` and `ModePermissive` modes, and `DuplicateLastWins`, `DuplicateFirstWins`, and `DuplicateError` policies.
- **Deterministic Variable Resolver**:
  - Support for `${VAR}`, `$VAR`, `${VAR:-default}`, `${VAR-default}`, `${VAR:+alt}`, `${VAR+alt}`, `${VAR:?err}`, and `${VAR?err}`, nested expansions, escaped `\$`, cross-layer override propagation, layered self-extension (`PATH=${PATH}:...`), DAG depth tracking (`MaxExpandDepth`), Billion-Laughs output capping (`MaxValueBytes`), cycle chain reporting, and second-order variable-injection immunity.
- **Multi-File Layering & Provenance**:
  - `LoadFiles`, `PlannedFiles`, and `LoadLayered` supporting `.env`, `.env.<env>`, `.env.local` (automatically skipped in `test`/`testing`), and `.env.<env>.local` cascades with `StateAbsent` / `StateEmpty` / `StateSet` and `Variable` provenance metadata.
- **Explicit Process Mutation & Rollback**:
  - `Apply`, `AppliedChanges.Restore()`, `Load`, and `Overload` cleanly separated from hermetic/isolated parsing and loading functions.
- **Validation, Formatting & Secret-Safe Diagnostics**:
  - `RequireKeys`, `RequireNonEmpty`, `ValidateExample`, `ValidateExampleFile` (including `# @required` annotations and accidental live-secret detection in `.env.example`), `Format`, `FormatMap`, `RedactedValue`, `CheckFilePermissions`, and `Zeroize`.
