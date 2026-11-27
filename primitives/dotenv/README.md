# `rawgo-dotenv` (`github.com/ericsonweah/rawgo/primitives/dotenv`)

`rawgo-dotenv` is RawGo's zero-dependency, security-hardened, high-throughput Go environment-file parsing, variable-resolution, multi-file layering, and diagnostic primitive.

It works identically in **standalone Go programs** (standard `net/http`, CLI tools, background daemons, or third-party frameworks) and when composed by **RawGo MVC** through its public APIs.

---

## Core Capabilities

- **100% Zero Third-Party Dependencies**: Built exclusively on the Go standard library (`go 1.27`). Zero `golang.org/x/*`, zero CGo, zero sibling RawGo module imports, and zero import-time side effects.
- **Deterministic Linear-Time Parser**: Supports `KEY=VALUE`, `export KEY=VALUE`, empty values, single-quoted raw multiline strings, double-quoted multiline strings with full escapes (`\n`, `\r`, `\t`, `\"`, `\\`, `\$`, `\uXXXX`, `\UXXXXXXXX`, line continuations), unquoted values with inline `#` comments, UTF-8 BOM handling, CRLF/LF normalization, duplicate-key policies, and configurable `ModeStrict` / `ModePermissive` modes.
- **Declarative Variable Interpolation (Zero Shell Execution)**: Supports `${VAR}`, `$VAR`, `${VAR:-default}`, `${VAR-default}`, `${VAR:+alt}`, `${VAR+alt}`, `${VAR:?message}`, `${VAR?message}`, nested expansions, escaped `\$`, cross-file override propagation, layered self-extension (`PATH=${PATH}:./bin`), deterministic cycle detection with exact key chains, and second-order template-injection immunity.
- **Inspectable Multi-File Layering & Provenance**: Loads `.env` cascades (`.env` -> `.env.<env>` -> `.env.local` -> `.env.<env>.local`, automatically skipping `.env.local` in `test`/`testing`) while preserving exact `StateAbsent`, `StateEmpty`, and `StateSet` distinctions alongside `Source`, `File`, `Line`, `Overridden`, and `ProtectedByEnv` metadata.
- **Explicit Separation of Isolated Loading vs. Process Mutation**: `Parse*`, `ReadFile*`, `LoadFiles`, and `LoadLayered` never mutate `os.Environ()`. Process mutation happens only through explicit `Apply`, `Load`, or `Overload` calls, with full rollback via `AppliedChanges.Restore()`.
- **Secret-Safe Diagnostics & `.env.example` Validation**: Structured `ParseError`, `ResolutionError`, `PermissionError`, and `ValidationError` never echo raw secret values. `RedactedValue` protects sensitive keys across `fmt`, `encoding/json`, and `log/slog`. `ValidateExampleFile` checks `.env.example` drift, `# @required` annotations, and accidental live secrets in example files.

---

## Supported Go Versions & Module Import

- **Go Toolchain**: Go `1.27+` (`CGO_ENABLED=0` supported across Linux, macOS, and Windows).
- **Local Pre-Publication Module Path**: `github.com/ericsonweah/rawgo/primitives/dotenv` (until the project owner assigns a public domain/repository module path and SPDX license).

In a local consumer `go.mod`:

```go
require github.com/ericsonweah/rawgo/primitives/dotenv v0.1.0

replace github.com/ericsonweah/rawgo/primitives/dotenv => ../primitives/dotenv
```

---

## Quick Start

### 1. Isolated Loading (Recommended — Zero Global State Mutation)

```go
package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dotenv"
)

func main() {
	env, err := dotenv.LoadLayered(dotenv.LayerOptions{
		Dir:                  ".",
		DetectEnvironmentKey: "APP_ENV",
		EnableLocalOverrides: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "env load error: %v\n", err)
		os.Exit(1)
	}

	if err := env.RequireNonEmpty("HTTP_ADDR", "DATABASE_URL"); err != nil {
		fmt.Fprintf(os.Stderr, "missing config: %v\n", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	logger.Info("environment ready",
		"http_addr", env.Value("HTTP_ADDR"),
		"database_url", env.Redacted("DATABASE_URL"), // Logs "[REDACTED]"
	)
}
```

### 2. Explicit Process Environment Startup (`Apply` / `Restore` or `Load`)

```go
// Apply during single-threaded main() startup before spawning goroutines:
changes, err := dotenv.Apply(env, dotenv.ApplyOptions{OverrideExisting: false})
if err != nil {
	panic(err)
}
defer changes.Restore() // Optional clean rollback for tests or repeatable reloads
```

Or use the one-line startup helpers:

```go
_ = dotenv.Load()               // Loads .env; preserves existing OS env variables
_ = dotenv.Overload(".env.dev") // Loads .env.dev; overwrites existing OS env variables
```

---

## Public API Reference

### Pure Content Parsers (Never Read or Mutate `os.Environ()`)
- `Parse(r io.Reader) (map[string]string, error)`
- `ParseBytes(data []byte) (map[string]string, error)`
- `ParseString(src string) (map[string]string, error)`
- `ParseWithOptions(r io.Reader, opts Options) (*Environment, error)`

### File & Layered Cascade Loaders (Never Mutate `os.Environ()`)
- `ReadFile(path string) (map[string]string, error)`
- `ReadFiles(paths ...string) (*Environment, error)`
- `LoadFiles(specs []FileSpec, opts Options) (*Environment, error)`
- `PlannedFiles(opts LayerOptions) []FileSpec`
- `LoadLayered(opts LayerOptions) (*Environment, error)`

### Explicit Process-Environment Mutators
- `Apply(env *Environment, opts ApplyOptions) (*AppliedChanges, error)`
- `(c *AppliedChanges) Restore() error`
- `Load(paths ...string) error`
- `Overload(paths ...string) error`

### Validation, Inspection, Formatting & Redaction
- `(e *Environment) Get(key string) (string, bool)` / `Value(key string) string` / `ValueOr(key, fallback string) string` / `ValueOrDefault(key, fallback string) string`
- `(e *Environment) State(key string) VariableState` (`StateAbsent`, `StateEmpty`, `StateSet`)
- `(e *Environment) Lookup(key string) (Variable, bool)` / `Entries() []Variable`
- `(e *Environment) Redacted(key string) RedactedValue` / `RedactedMap() map[string]string`
- `(e *Environment) RequireKeys(keys ...string) error` / `RequireNonEmpty(keys ...string) error`
- `ValidateExample(env *Environment, r io.Reader, opts ExampleCheckOptions) (*ExampleReport, error)`
- `ValidateExampleFile(env *Environment, examplePath string, opts ExampleCheckOptions) (*ExampleReport, error)`
- `(e *Environment) Format(opts FormatOptions) string` / `FormatMap(values map[string]string, opts FormatOptions) string`
- `CheckFilePermissions(path string, maxPerm fs.FileMode, rejectSymlinks bool) (fs.FileMode, error)`
- `Zeroize(b []byte)`

---

## Separation From `rawgo-config` & Migration Guidance

| Responsibility | `rawgo-dotenv` | `rawgo-config` |
| --- | --- | --- |
| `.env` syntax, quoting, escapes, multiline, BOM | Primary owner | Legacy minimal `ParseDotEnv` preserved for backward compatibility |
| `${VAR}` interpolation, cycle detection, `.env*` cascade | Primary owner | Not owned |
| `.env.example` drift & `0600` file-permission diagnostics | Primary owner | Not owned |
| Typed getters (`Int`, `Bool`, `Duration`), JSON flattening, domain `Rule` schema validation | Not owned | Primary owner |

### Feeding `rawgo-dotenv` Into `rawgo-config` or RawGo MVC

Standalone composition without MVC:

```go
env, err := dotenv.LoadLayered(dotenv.LayerOptions{Dir: ".", EnableLocalOverrides: true})
if err != nil {
	return err
}
cfg, err := config.Load(
	config.WithMap(env.Map()),
	config.WithJSONFile("config.json", true),
)
```

RawGo MVC integration:

```go
app, err := mvc.New(mvc.Options{
	DotEnvDir:         ".",
	DotEnvExampleFile: ".env.example",
	DataDir:           "./var/data",
})
// app.DotEnv exposes full provenance; app.Config holds validated typed MVC settings.
```

Existing callers using `config.WithDotEnvFile` continue to work without breaking changes. Upgrading to `dotenv.LoadLayered` + `config.WithMap(env.Map())` (or `mvc.WithDotEnv(env)`) unlocks multiline quoting, `${...}` interpolation, `.env*` cascades, case preservation, and exact line/column secret-safe errors.

---

## Companion Documentation

- [Syntax, Interpolation & Precedence Specification](./SYNTAX_AND_PRECEDENCE.md)
- [Security & Secret-Safety Engineering](./SECURITY.md)
- [Performance & Benchmark Evidence](./PERFORMANCE.md)
- [Changelog](./CHANGELOG.md)
- [Publication Checklist](./PUBLICATION_CHECKLIST.md)
