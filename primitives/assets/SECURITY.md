# Security Policy & Trust Boundaries — `rawgo-assets`

## 1. Distinct Trust Boundaries

`rawgo-assets` treats the following inputs as separate trust boundaries with dedicated validation:

1. **HTTP Request Paths & Headers (`r.URL.Path`, `r.URL.EscapedPath()`, `Range`, `Accept-Encoding`, `If-*`, `Origin`)**:
   - Untrusted external caller input.
   - [`ValidateHTTPRequestPath`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/security_and_fs.go#L198-L265) inspects both `r.URL.Path` and `r.URL.EscapedPath()`. It rejects null bytes (`\x00`, `%00`), backslashes (`\`, `%5c`), encoded forward slashes (`%2f`), double-encoded dot/separator sequences (`%252e`, `%252f`, `%255c`), dot segments (`.`, `..`), empty interior segments (`//`), Windows volume/stream colons (`:`), and prefix confusion (e.g. `/assets-other/file.js` when mounted at `/assets`).
   - All header values emitted by `rawgo-assets` pass through CR/LF/NUL stripping (`sanitizeHeaderValue`). Error responses never include local filesystem paths (`osRoot`), stack traces, or internal configuration.
2. **Source Trees (`NewDirSource`, `NewFSSource`)**:
   -Trusted deployment or build inputs, confined against accidental exposure and symlink traversal.
   - **OS Directory Confinement (`NewDirSource`)**:
     - Resolves the canonical root directory at construction time via `filepath.Abs` and `filepath.EvalSymlinks`.
     - By default (`AllowInTreeSymlinks: false`, `AllowOutsideSymlinks: false`), [`openOSAsset`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/security_and_fs.go#L359-L460) walks every path segment from `osRoot` using `os.Lstat`, rejecting any symlink (`ErrSymlinkDenied`). After `os.Open`, it compares `os.SameFile(lstatInfo, f.Stat())` to defeat TOCTOU symlink replacement races between `Lstat` and `Open`, and enforces `f.Stat().Mode().IsRegular()` (`ErrNotRegularFile`) to block FIFOs, sockets, and device nodes.
     - When `AllowInTreeSymlinks: true` is explicitly configured, `filepath.EvalSymlinks` resolves the target and verifies via `filepath.Rel` that it remains strictly inside `osRoot`, followed by `os.SameFile` and `IsRegular()` verification.
   - **Generic `io/fs.FS` Caveat (`NewFSSource`)**:
     - `rawgo-assets` validates all logical paths via `CleanLogicalPath` and `fs.ValidPath` before calling `fsys.Open(relPath)`.
     - Generic `fs.FS` compatibility is **not** an OS-level security sandbox if a custom user-supplied `fs.FS` implementation intentionally maps valid relative names to arbitrary host files. Use `NewDirSource` for OS directories requiring symlink and inode confinement.
3. **Exposure Defaults & Blocked Files (`IsBlockedAssetPath`)**:
   - Directory listing is **never** enabled.
   - By default, [`IsBlockedAssetPath`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/security_and_fs.go#L279-L334) blocks:
     - Dotfiles and hidden directories (`.env`, `.git`, `.svn`, `.hg`, `.DS_Store`, `.staging-*`, `.rawgo-assets-managed.json`).
     - Internal manifests (`manifest.json`, `manifests/*`).
     - Precompressed sidecar files (`.gz`, `.zz`, `.deflate`, `.br`) from direct URL access (sidecars are only served via `Accept-Encoding` negotiation with representation-specific `ETag` and `Content-Encoding` headers).
     - Source maps (`.map`) in `ModeProduction` unless `AllowSourceMaps: true`.
     - Go source and module files (`*.go`, `go.mod`, `go.sum`, `go.work`), private keys/certificates (`*.key`, `*.pem`, `*.p12`, `*.pfx`, `id_rsa*`, `id_ed25519*`), and backup/swap files (`*.bak`, `*.swp`, `*.orig`, `*~`).
4. **Manifests & Output Directories (`Prepare`, `ParseManifest`, `PruneReleases`)**:
   - [`ParseManifest`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/prepare_and_manifest.go#L676-L693) bounds manifest size (`DefaultMaxManifestBytes = 8 MiB`), rejects unknown JSON fields, rejects duplicate JSON keys (`ErrManifestCollision`), verifies `schema_version == "rawgo-assets.v1"`, validates every path with `CleanLogicalPath`, and verifies the aggregate `content_hash`.
   - [`validateAndPrepareOutputDir`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/prepare_and_manifest.go#L461-L511) refuses to write to `/`, the user home directory, or any directory that equals, contains, or is inside a `Source` root (`ErrUnsafeOutputDir`).
   - Non-empty output directories are rejected by both `Prepare` and `PruneReleases` unless they contain a valid `.rawgo-assets-managed.json` ownership marker (`ErrUnmanagedOutputDir`).
5. **URL Resolution & HTML Template Escaping (`Resolver`)**:
   - [`NewResolver`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/assets/server_and_resolver.go#L943-L993) never reads `Host`, `X-Forwarded-Host`, or `X-Forwarded-Proto` from incoming HTTP requests. `AssetOrigin` must be an explicitly configured `http://` or `https://` origin without credentials, path, query, or fragment (`ErrInvalidOrigin`).
   - `ScriptTag`, `StyleTag`, `PreloadTag`, and `ImportMapTag` HTML-escape all URLs and attribute values and validate extra attributes against an explicit allowlist (`nonce`, `defer`, `async`, `media`, `fetchpriority`, `referrerpolicy`, `id`, `title`, `data-*`), rejecting any `on*` event handlers or injection characters (`ErrInvalidAttribute`).

## 2. Active Content, Caching, and Resource Bounds

- **MIME Sniffing & SVG Hardening**: Every response carries `X-Content-Type-Options: nosniff`. Responses with `Content-Type: image/svg+xml` carry `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox` by default.
- **Authorization-Aware Caching**: Requests carrying an `Authorization` header (or when `ProtectedAssets: true`) never receive `public` or `immutable` `Cache-Control` directives; they receive `private, no-cache, must-revalidate`.
- **Anti-Amplification & Bounded Memory**:
  - Byte-range requests are capped at `MaxRangeParts` (default 8) and reject range sets whose sum of lengths exceeds the representation size (`416 Range Not Satisfiable`).
  - Non-manifest ETag metadata caching is bounded by `MaxMetadataCacheEntries` (default 1024) with LRU eviction; `404 Not Found` misses are never cached.
