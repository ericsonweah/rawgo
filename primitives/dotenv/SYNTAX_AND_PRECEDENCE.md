# `rawgo-dotenv` Syntax, Interpolation & Precedence Specification

This document defines the exact, deterministic grammar and resolution semantics implemented by `github.com/ericsonweah/rawgo/primitives/dotenv`.

---

## 1. Character Encoding & Line Endings

- **UTF-8 Required**: Inputs must be valid UTF-8. An optional leading UTF-8 BOM (`0xEF 0xBB 0xBF`) is stripped automatically without shifting line 1 column offsets.
- **UTF-16 / UTF-32 Rejection**: Leading UTF-16 (`0xFE 0xFF` or `0xFF 0xFE`) byte-order marks fail immediately with `ErrInvalidEncoding`.
- **NUL Bytes**: `0x00` bytes are rejected in all modes with `ErrInvalidEncoding` at the exact `(line, column)`.
- **Invalid UTF-8**: Fails in `ModeStrict` (`ErrInvalidEncoding`); replaced with `U+FFFD` in `ModePermissive` with a `DiagInvalidUTF8Replaced` diagnostic.
- **Line Endings**: Both Unix (`\n`) and Windows (`\r\n`) line endings are supported. Inside multiline quoted values, `\r\n` is normalized to `\n` unless `Options.PreserveCRLF` is `true` (or `\r` is explicitly written as an escape sequence in double quotes).

---

## 2. Comments, Whitespace & Declarations

- Blank lines (containing only `' '` or `'\t'`) and full-line comments (first non-whitespace byte is `'#'`) are ignored.
- Optional `export` prefix: `export KEY=VALUE` (where `export` is followed by one or more spaces/tabs) sets `Variable.Exported = true`. Identifiers starting with `export` without whitespace (e.g., `export_path=/tmp`) are parsed as ordinary keys.
- Horizontal whitespace (`' '`, `'\t'`) around `=` is permitted (`KEY = VALUE`).
- **Key Identifier Grammar**:
  - Default (`ModeStrict`): POSIX `[A-Za-z_][A-Za-z0-9_]*`.
  - Opt-in extensions on `Options`: `AllowDotsInKeys` (`.`), `AllowHyphensInKeys` (`-`), `AllowLeadingDigitsInKeys` (`0-9`), and `UppercaseKeys`.

---

## 3. Value Quoting & Escaping Rules

| Form | Example | Multiline | Interpolation | Escape Sequences | Inline `#` Comment |
| --- | --- | --- | --- | --- | --- |
| Empty | `KEY=` or `KEY= # note` | No | N/A | N/A | Allowed after whitespace |
| Unquoted | `KEY=val # note` | No | Yes (unless `DisableExpand`) | `\#`, `\$`, `\ `, `\t` (other `\` kept literal for Windows/UNC paths) | Starts at `#` when preceded by `' '` or `'\t'` |
| Single-quoted | `KEY='raw $VAR'` | Yes | **Never** | None (100% literal up to closing `'`) | Allowed after closing `'` |
| Double-quoted | `KEY="line1\n${VAR}"` | Yes | Yes (unless `DisableExpand`) | `\n`, `\r`, `\t`, `\"`, `\'`, `\\`, `\$`, `\a`, `\b`, `\f`, `\v`, `\uXXXX`, `\UXXXXXXXX`, `\<LF>` continuation | Allowed after closing `"` |
| Backtick-quoted | ``KEY=`raw` `` | Yes | **Never** | None (rejected in `ModeStrict` unless `AllowBacktickQuotes: true`) | Allowed after closing `` ` `` |

### Strict vs. Permissive Parsing (`Options.Mode`)

- **`ModeStrict` (default)**: Fails fast on missing `=`, invalid key syntax, unclosed quotes, unexpected non-comment characters after a closing quote, unknown escape sequences, invalid UTF-8, unescaped `$(...)`, and backtick quotes.
- **`ModePermissive`**: Skips malformed lines (`DiagSkippedMalformedLine`), preserves unknown escapes (`DiagPermissiveEscape`), replaces invalid UTF-8 (`DiagInvalidUTF8Replaced`), and treats backticks or `$(...)` as inert literal text. **Shell commands are never executed in either mode.**

### Duplicate Keys Within a Single File (`Options.DuplicatePolicy`)

- **`DuplicateLastWins` (default)**: Later assignment in the same file wins and records `DiagDuplicateKey`.
- **`DuplicateFirstWins`**: First assignment wins and records `DiagDuplicateKey`.
- **`DuplicateError`**: Fails immediately with `*ParseError` (`ErrDuplicateKey`).

---

## 4. Variable Interpolation & Parameter Expansion

Interpolation applies to **unquoted** and **double-quoted** values when `Options.DisableExpand` is `false`. Escaped `\$VAR` and `\${VAR}` emit literal `$VAR` and `${VAR}` without expansion.

### Supported Operators

| Expression | Variable `SET="abc"` | Variable `EMPTY=""` | Variable `UNSET` (absent) |
| --- | --- | --- | --- |
| `${VAR}` / `$VAR` | `"abc"` | `""` | Controlled by `UnresolvedPolicy` (default `ErrUnresolvedVariable`) |
| `${VAR:-fallback}` | `"abc"` | `"fallback"` | `"fallback"` |
| `${VAR-fallback}` | `"abc"` | `""` | `"fallback"` |
| `${VAR:+alt}` | `"alt"` | `""` | `""` |
| `${VAR+alt}` | `"alt"` | `"alt"` | `""` |
| `${VAR:?message}` | `"abc"` | Fails (`ErrRequiredVariableEmpty`) | Fails (`ErrRequiredVariableEmpty`) |
| `${VAR?message}` | `"abc"` | `""` | Fails (`ErrUnresolvedVariable`) |

### Resolution Ordering, Cycles & Resource Bounds

1. All layers are parsed and merged according to precedence before interpolation runs, so overriding `DB_HOST` in `.env.local` or `os.Environ()` updates `DATABASE_URL="postgres://${DB_HOST}/app"` declared in base `.env`.
2. Direct self-extension (`PATH=${PATH}:/opt/rawgo/bin`) resolves `${PATH}` against the immediately preceding layer or process environment. Self-reference without any prior layer fails with `ErrCircularReference`.
3. Indirect cycles (`A=${B}`, `B=${A}`) fail deterministically with `*ResolutionError` (`Code: ErrCircularReference`, `Chain: ["A", "B", "A"]`).
4. Resolved string values from other variables or `os.LookupEnv` are inserted as literal text and **never** re-parsed for `${...}`, preventing second-order variable injection.
5. DAG expansion depth is bounded by `MaxExpandDepth` (default `16`) and expanded output size is bounded by `MaxValueBytes` (default `1 MiB`).

---

## 5. Multi-File Precedence Contract (`LoadLayered`)

From **lowest** to **highest** precedence:

1. `<Dir>/<BaseFile>` (default `.env`)
2. `<Dir>/<BaseFile>.<Environment>` (e.g., `.env.development`, `.env.production`, `.env.testing`)
3. `<Dir>/<BaseFile>.local` (when `EnableLocalOverrides: true`; **automatically skipped** when `Environment` is `"test"` or `"testing"` unless `IncludeLocalInTesting: true`)
4. `<Dir>/<BaseFile>.<Environment>.local` (when `EnableLocalOverrides: true` and `Environment != ""`)
5. `LayerOptions.ExtraFiles` (in slice order)
6. `Options.Overrides` (programmatic map)
7. Existing OS process environment (`os.LookupEnv`), unless `LayerOptions.OverrideProcessEnv` is `true`

Use `dotenv.PlannedFiles(layerOpts)` to inspect the exact file list prior to loading.

### Absent vs. Empty vs. Overridden Provenance

- **Absent**: `env.State(k) == StateAbsent`, `env.Has(k) == false`, `env.Get(k) == ("", false)`.
- **Empty**: `env.State(k) == StateEmpty`, `env.Has(k) == true`, `env.Get(k) == ("", true)`, `v.IsEmpty == true`.
- **Overridden**: `v.Overridden == true`, `v.OverrodeSource` records the superseded file/line (e.g., `".env:4"`), and `v.ProtectedByEnv == true` when an existing OS process variable superseded a file declaration.
