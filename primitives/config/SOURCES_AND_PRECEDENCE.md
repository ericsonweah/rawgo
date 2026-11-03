# Sources, Precedence, and Hierarchical Resolution (`rawgo-config`)

This document specifies how `rawgo-config` loads, normalizes, merges, and resolves configuration across flat and hierarchical sources.

## 1. Source Evaluation Order & Precedence

Both `Load(loaders...)` and `LoadSources(ctx, opts, sources...)` evaluate sources **strictly in the order provided**. Later sources override earlier sources:

```text
Lowest Precedence                                               Highest Precedence
┌──────────────────┐   ┌────────────────┐   ┌──────────────┐   ┌──────────┐   ┌───────────┐
│ StructDefaults / │ → │ JSONFS /       │ → │ Profile JSON │ → │ OS Env   │ → │ CLI Flags │
│ Defaults         │   │ Base JSONFile  │   │ (.prod.json) │   │ (Env)    │   │ (FlagSet) │
└──────────────────┘   └────────────────┘   └──────────────┘   └──────────┘   └───────────┘
```

### Supported Source Constructors

| Source | Type | Description |
| :--- | :--- | :--- |
| `StructDefaults(v)` | `Source` | Extracts non-zero field values and `config:"...,default=..."` tags from a Go struct |
| `Defaults(map[string]any)` | `Source` | Structured in-memory defaults (nested maps, slices, scalars) |
| `FlatDefaults(map[string]string)` | `Source` | Flat string defaults (`WithDefaults` returns a compatible `LoaderFunc`) |
| `JSONFile(path, opts...)` | `Source` | Bounded, regular-file-verified OS JSON file (`WithOptional()`, `WithMaxFileBytes(n)`) |
| `JSONFS(fsys, path, opts...)` | `Source` | Loads JSON from any `io/fs.FS` (`embed.FS`, `os.DirFS`, `fstest.MapFS`) |
| `JSONReader(r, opts...)` | `Source` | Bounded JSON stream reader |
| `JSONBytes(data, opts...)` | `Source` | In-memory JSON payload |
| `Env(prefix, opts...)` | `Source` | OS or explicit environment slice with prefix stripping, mapper, and allowlist |
| `FlagSet(fs, opts...)` | `Source` | Standard `*flag.FlagSet` (applies **only** explicitly visited CLI flags by default) |
| `CustomSource(name, fn)` | `Source` | Context-aware adapter for databases, HTTP endpoints, or secret managers |
| `WithDotEnvFile(path, optional)` | `LoaderFunc` | Basic single-file `.env` loader; compose `rawgo-dotenv` at the app/MVC layer for full multi-file dotenv workflows |

## 2. `flag.FlagSet` Precedence Semantics

A common pitfall in Go configuration libraries is allowing a CLI flag's *unset default* to overwrite values set in JSON or environment variables.

- By default, `config.FlagSet(fs)` uses `fs.Visit(...)`, which visits **only flags explicitly supplied on the command line**. Unset flags do not overwrite JSON or environment layers.
- Passing `config.WithIncludeFlagDefaults()` additionally inspects `fs.VisitAll(...)` and populates unset non-empty flag `DefValue`s **only when no earlier layer has already set that key**.

## 3. Hierarchical Paths, Case Sensitivity, and Escaping

`rawgo-config` maintains a synchronized dual index inside every immutable `Snapshot`:

1. **Canonical Hierarchical Dot-Path** (`database.primary.host`): lowercase segments separated by `.`.
2. **Canonical Flat Key** (`DATABASE_PRIMARY_HOST`): uppercase segments separated by `_`.

### Key Resolution Rules

- **Case-Insensitive ASCII Keys**: `"http.port"`, `"HTTP.PORT"`, `"http_port"`, and `"HTTP_PORT"` resolve to the same entry in standard configurations.
- **Flat Override of Structured Keys**: If `JSONFile` defines `{"http": {"read_timeout": "5s"}}` (dot-path `http.read_timeout`, flat key `HTTP_READ_TIMEOUT`), and a later `Env("APP_")` layer sets `APP_HTTP_READ_TIMEOUT=10s`, both `cfg.Duration("http.read_timeout", 0)` and `cfg.Duration("HTTP_READ_TIMEOUT", 0)`—as well as struct `Unmarshal`—observe `10s`.
- **Escaping Literal Dots (`\.`)**: When a key segment itself contains a literal dot (such as `v1.2`), escape it with `\.` or `config.EscapePathSegment("v1.2")`:
  - `"feature.flags." + config.EscapePathSegment("v1.2")` -> segments `["feature", "flags", "v1.2"]`.
- **Underscore-vs-Dot Disambiguation**: If a structured source defines both `{"a_b": {"c": "left"}}` (`a_b.c`) and `{"a": {"b_c": "right"}}` (`a.b_c`), the `Snapshot` automatically detects the flat-key collision (`A_B_C`) and disambiguates dot-path lookups via the exact path index so `cfg.String("a_b.c", "") == "left"` and `cfg.String("a.b_c", "") == "right"`.

## 4. Merge Strategies and Conflict Handling

Configured via `LoadOptions`:

- **Nested Maps (`MapMerge`)**:
  - `MapMergeDeep` *(default)*: Recursively merges nested keys; overriding `http.port` preserves sibling `http.read_timeout`.
  - `MapMergeReplace`: Replaces an entire sub-map namespace wholesale when overridden by a later structured map.
- **Slices / Arrays (`SliceMerge`)**:
  - `SliceReplace` *(default)*: Higher-precedence slices replace earlier slices completely (so production `allowed_hosts` never retains `localhost` from defaults).
  - `SliceAppend`: Appends higher-precedence slice elements onto earlier slice elements.
- **Scalar-vs-Map Conflicts (`StrictHierarchy`)**:
  - `StrictHierarchy: false` *(default)*: Last writer wins deterministically, pruning obsolete scalar or sub-tree nodes cleanly.
  - `StrictHierarchy: true`: Returns a structured `*ConflictError` (`ErrCodeHierarchyConflict`) identifying the conflicting path, kinds, and source names.
