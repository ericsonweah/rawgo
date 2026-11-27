# Origin and Provenance Record — `rawgo-assets`

Per `AGENTS.md` ("RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive... Track origins so relevant fixes can be evaluated across copies"):

## Standalone Independence Guarantee

- Module path: `github.com/ericsonweah/rawgo/primitives/assets`
- Go toolchain: `go 1.27`
- External package dependencies: **0** (Go standard library only)
- Sibling RawGo primitive dependencies: **0** (`rawgo-assets` does not import `rawgo-http`, `rawgo-storage`, `rawgo-view`, `rawgo-cache`, `rawgo-config`, `rawgo-logger`, `rawgo-console`, `rawgo-router`, or `github.com/ericsonweah/rawgo/mvc`).

## Provenance of Adapted RawGo Patterns

| Component in `rawgo-assets` | File | Relationship to Other RawGo Primitives | Maintenance & Fix Tracking Notes |
|---|---|---|---|
| `AddVaryHeader` & `sanitizeHeaderValue` | [`http_protocol.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/http_protocol.go), [`types_and_errors.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/types_and_errors.go) | Adapted from header-hygiene patterns in [`primitives/http/response.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/http/response.go#L195-L241). | Maintained natively in `rawgo-assets`. Strips CR/LF/NUL bytes and preserves existing `Vary` tokens when appending `Accept-Encoding` or `Origin`. |
| `EvaluateConditional` | [`http_protocol.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/http_protocol.go) | Expanded from [`primitives/http/response.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/http/response.go#L686-L741). | Hardened in `rawgo-assets` to enforce full RFC 9110 Section 13.2.2 four-step precedence (`If-Match` strong comparison, `If-Unmodified-Since`, `If-None-Match` weak comparison across comma-separated lists, `If-Modified-Since`) and representation-specific ETags. |
| `Source.openOSAsset` | [`security_and_fs.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/security_and_fs.go) | Evolved from canonical-root static serving in [`primitives/http/files_uploads_streaming.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/http/files_uploads_streaming.go#L210-L224) and [`primitives/storage/fs.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go). | Upgraded in `rawgo-assets` with segment-by-segment `os.Lstat` symlink rejection plus post-open `os.SameFile(lstatInfo, f.Stat())` and `IsRegular()` verification to defeat TOCTOU symlink swaps. |
| Content-Hashed Asset Mapping | [`prepare_and_manifest.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/prepare_and_manifest.go), [`server_and_resolver.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/server_and_resolver.go) | Replaces the in-memory-only approach in [`primitives/view/view.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/view/view.go#L42-L185) (`view.AssetManager`). | `rawgo-assets` adds full on-disk/embedded streaming, ES module & CSS lexical reference graph rewriting, W3C SRI digests, deterministic `.gz`/`.zz` precompression, and multi-release retention/rollback. |
