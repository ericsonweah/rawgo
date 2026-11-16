# `rawgo-config` — Enterprise-Grade Configuration Management for Go

`rawgo-config` (`module github.com/ericsonweah/rawgo/primitives/config`) is a **100% zero-third-party-dependency**, concurrency-safe, hierarchical configuration primitive for Go applications. It extends Go's native `os`, `flag`, `io/fs`, `encoding/json`, and `log/slog` facilities into a unified configuration system with predictable multi-source precedence, typed accessors, struct decoding, pre-activation schema and cross-field validation, taint-propagating variable interpolation, automatic secret redaction, and lock-free atomic hot-reloading.

It operates cleanly as a standalone Go library—requiring no RawGo MVC bootstrap, container, or sibling primitive—and composes directly into RawGo MVC through its supported public API.

---

## Relationship With `rawgo-dotenv`

`rawgo-config` and `rawgo-dotenv` (`github.com/ericsonweah/rawgo/primitives/dotenv`) are **strictly independent standalone primitives**:

- **Neither imports or depends on the other.**
- **`rawgo-dotenv`** specializes in `.env` syntax, multi-file environment profiles (`.env.<env>.local`), `.env.example` schema verification, and reversible `os.Environ()` management.
- **`rawgo-config`** specializes in multi-source layering (`Defaults`, `StructDefaults`, `JSONFile`, `JSONFS`, `JSONReader`, `Env`, `FlagSet`, `CustomSource`), hierarchical resolution, typed access, Go struct decoding, validation, secret redaction, and atomic snapshot reloading.
- Applications using both compose them at the application or MVC boundary via `CustomSource` or `mvc.WithDotEnvSource` / `mvc.WithDotEnv`. (`WithDotEnvFile` and `ParseDotEnv` remain available in `rawgo-config` for lightweight single-file compatibility.)

---

## Installation & Supported Go Versions

- **Supported Go Toolchain**: `go 1.27`+ (`CGO_ENABLED=0` compatible; Go standard library only).
- **Dependencies**: Zero runtime, test, build, generator, or `golang.org/x/*` dependencies.
- **No Import Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/config` executes zero `init()` hooks, reads zero files, mutates zero environment variables, and starts zero background goroutines.

---

## Quick Start (Standalone Go)

```go
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
)

type ServerSettings struct {
	Host        string             `config:"host,default=127.0.0.1"`
	Port        int                `config:"port,required"`
	ReadTimeout time.Duration      `config:"read_timeout,default=5s"`
	SigningKey  config.SecretValue `config:"signing_key,required,sensitive"`
}

func main() {
	fs := flag.NewFlagSet("api", flag.ContinueOnError)
	fs.Int("http.port", 8080, "HTTP port")
	_ = fs.Parse(os.Args[1:])

	schema := config.Schema{
		Rules: []config.Rule{
			{Key: "http.port", Type: config.TypePort, Required: true},
			{Key: "http.signing_key", Type: config.TypeString, Required: true, Sensitive: true},
		},
	}

	cfg, err := config.LoadSources(
		context.Background(),
		config.LoadOptions{
			Schema: &schema,
			Interpolation: config.InterpolationOptions{
				Enabled:          true,
				StrictUnresolved: true,
			},
		},
		config.Defaults(map[string]any{"http": map[string]any{"port": 8080}}),
		config.JSONFile("config.json", config.WithOptional()),
		config.Env("API_"),
		config.FlagSet(fs), // Applies ONLY flags explicitly passed on CLI
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		os.Exit(1)
	}
	defer cfg.Close()

	srv, err := config.Decode[ServerSettings](cfg, "http")
	if err != nil {
		os.Exit(1)
	}

	// SecretValue automatically redacts in fmt, slog, and json output:
	fmt.Printf("listening on %s:%d (key=%s)\n", srv.Host, srv.Port, srv.SigningKey)
	// Authorize raw secret access explicitly only where required:
	_ = srv.SigningKey.Expose()
}
```

---

## Public API Overview

### Initialization & Sources
- `config.New() *Config` — Empty in-memory configuration without ambient reads.
- `config.Load(loaders ...LoaderFunc) (*Config, error)` — Classic flat loader pipeline (`WithDefaults`, `WithMap`, `WithEnv`, `WithDotEnvFile`, `WithJSONFile`).
- `config.LoadSources(ctx context.Context, opts LoadOptions, sources ...Source) (*Config, error)` — Full hierarchical & pre-validated source pipeline:
  - `StructDefaults(v any)` / `Defaults(map[string]any)` / `FlatDefaults(map[string]string)`
  - `MapSource(map[string]any)` / `FlatMapSource(map[string]string)`
  - `JSONFile(path, opts...)`, `JSONFS(fsys, path, opts...)`, `JSONReader(r, opts...)`, `JSONBytes(data, opts...)` (`WithOptional()`, `WithMaxFileBytes(n)`)
  - `Env(prefix, opts...)` (`WithStripPrefix`, `WithEnvKeyMapper`, `WithEnviron`, `WithEnvAllowlist`)
  - `FlagSet(fs *flag.FlagSet, opts...)` (`WithIncludeFlagDefaults`, `WithFlagKeyMapper`)
  - `CustomSource(name, func(ctx, *LayerBuilder) error)`

### Typed Accessors & Inspection (Available on both `*Config` and `*Snapshot`)
- **Presence & Metadata**: `Has(key)`, `IsNull(key)`, `IsSensitive(key)`, `Lookup(key) (Value, bool)`, `Get(key) (string, bool)`
- **Optional Scalars (with fallback)**: `String`, `Bool`, `Int`, `Int64`, `Uint64`, `Float64`, `Duration`, `Secret`, `GetTyped[T](cfg, key, fallback)`
- **Required Scalars (returning `*AccessError`)**: `RequireString`, `RequireBool`, `RequireInt`, `RequireInt64`, `RequireUint64`, `RequireFloat64`, `RequireDuration`, `RequireSecret`
- **Collections & Hierarchy**: `Strings(key, sep)`, `StringSlice(key)`, `IntSlice(key)`, `Float64Slice(key)`, `DurationSlice(key)`, `StringMap(prefix)`, `Children(prefix)`, `Sub(prefix) *Config`
- **Struct Decoding**: `cfg.Unmarshal(&target, opts...)`, `cfg.UnmarshalKey(prefix, &target, opts...)`, `config.Decode[T](cfg, prefix, opts...)`, `config.DecodeSnapshot[T](snap, prefix, opts...)` (`WithErrorUnused()`, `WithTagName(tag)`)

### Struct Tag Reference (`config:"..."`)
```go
type DatabaseConfig struct {
	Host     string             `config:"host,default=127.0.0.1"`
	Port     int                `config:"port,default=5432,required"`
	Password config.SecretValue `config:"password,env=DB_PASSWORD,required,sensitive"`
	Origins  []string           `config:"origins,default=https://a.local\\,https://b.local"`
	TLS      *TLSConfig         `config:"tls"` // Remains nil when no tls.* keys exist
}
```
Supported field types: `string`, `bool`, `int`/`int8`/`int16`/`int32`/`int64`, `uint`..`uint64` (rejecting negatives), `float32`/`float64` (rejecting `NaN`/`Inf`), `time.Duration`, `time.Time` (RFC3339), `config.SecretValue`, any `encoding.TextUnmarshaler`, nested/embedded structs, pointers, slices (`[]T` including `[]SubStruct`), and `map[string]T`.

### Validation & Diagnostics
- `Rule` types: `TypeString`, `TypeInt`, `TypeFloat`, `TypeBool`, `TypeDuration`, `TypePort`, `TypeURL`, `TypeHostPort`, `TypeStrings`.
- Constraints: `Required`, `RequiredIf`, `Environments`, `Default`, `Sensitive`, `AllowedValues`, `MinInt`/`MaxInt`, `MinFloat`/`MaxFloat`, `MinDuration`/`MaxDuration`, `MinLen`/`MaxLen`, `Pattern`, `Validator`.
- Cross-field validation: `Schema{Rules: ..., CrossValidators: []CrossValidator{...}}`.
- Errors: `*ValidationError` exposes both human-readable `Problems []string` and structured `Issues []ValidationIssue`.

### Concurrency, Immutable Snapshots & Dynamic Reloading
- **Lock-Free Reads**: `Config` stores resolved state in an `atomic.Pointer[Snapshot]`. All steady-state scalar and `Secret()` reads execute with **zero mutex locks and zero heap allocations (`0 B/op, 0 allocs/op`)**.
- **Point-in-Time Consistency**: Capture `snap := cfg.Snapshot()` at the start of an HTTP request or job to guarantee multiple reads observe the exact same atomic configuration generation even during concurrent reloads.
- **Validated Reload & Rollback**: `cfg.Reload(ctx)` and `cfg.Replace(ctx, sources...)` build and validate the candidate `Snapshot` off-line. If any source, interpolation, or schema check fails, **the active valid `Snapshot` remains untouched**.
- **Change Notifications & File Watching**:
  - `unsubscribe := cfg.OnChange(func(ev config.ChangeEvent) { ... })`
  - `watcher, err := cfg.Watch(ctx, 250*time.Millisecond, onError)` (explicit opt-in polling using SHA-256 content fingerprints; `MinWatchInterval = 10ms`).
  - `cfg.Close()` deterministically stops all owned watchers and releases listeners.

---

## Standalone & RawGo MVC Examples

- **Standalone Service**: [`examples/config-showcase`](../../examples/config-showcase/main.go) demonstrates a complete `net/http` microservice using layered defaults, JSON, OS env, `flag.FlagSet`, taint-propagating DSN interpolation, cross-field validation, and live reload without MVC.
- **RawGo MVC Composition**: [`mvc/config_mvc.go`](../../mvc/config_mvc.go) (`FrameworkConfig`, `EnvironmentDefaults`, `EnterpriseSchema`, `LoadFrameworkConfig`, `app.Settings()`, `app.ReloadConfig(ctx)`, and `rawgo config-check`) composes `rawgo-config` and `rawgo-dotenv` through their public APIs across HTTP, database, auth/session, mail, storage, cache, queue, and observability subsystems.

---

## Companion Guides

- [Sources, Precedence & Hierarchical Resolution](./SOURCES_AND_PRECEDENCE.md)
- [Security & Secret-Handling Policy](./SECURITY.md)
- [Performance & Benchmark Report](./PERFORMANCE.md)
- [Changelog](./CHANGELOG.md)
- [Publication Readiness Checklist](./PUBLICATION_CHECKLIST.md)

---

## Known Limitations & Compatibility Guarantees

1. **Built-in File Formats**: Built-in structured file loaders support JSON (`JSONFile`, `JSONFS`, `JSONReader`, `JSONBytes`) and basic `.env` (`WithDotEnvFile`). YAML/TOML parsers are intentionally omitted to avoid incomplete subsets or external dependencies; consumers needing custom formats can supply a 10-line `CustomSource`.
2. **File Watching Mechanism**: `Config.Watch` uses portable, bounded `os.Stat` + SHA-256 polling rather than OS-specific `kqueue`/`inotify` CGo/syscall bindings so `CGO_ENABLED=0` cross-platform builds remain 100% dependency-free.
3. **Compatibility**: All `v0.1.0` public symbols and semantics remain 100% preserved in `v0.2.0`.


## v0.2.0 Capabilities

- **Secret-Redacting Structural Diff (`DiffSnapshots`)**: Deterministic added/modified/removed snapshot diffs automatically masking sensitive keys with `[REDACTED]`.
- **Pre-Activation Guarded Reloader & Atomic Rollback (`GuardedReloader`)**: Evaluates `AdmissionHook`s prior to swapping active snapshots, dispatches prefix-scoped notifications (`SubscribePrefix`), and supports multi-version `Rollback()`.
- **Zero-Allocation Hot-Path Typed View (`LiveStruct[T]`)**: Lock-free `atomic.Pointer` cached struct view (`6.34 ns/op`, `0 B/op`, `0 allocs/op`) automatically refreshing when `Snapshot.Version()` advances.
