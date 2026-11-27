# Changelog — `rawgo-assets`

## v0.1.0 (2026-11-06)

### Added
- **Standalone Zero-Dependency Module (`github.com/ericsonweah/rawgo/primitives/assets`)**:
  - Built exclusively on the Go standard library (`go 1.27`) with zero third-party or sibling RawGo primitive dependencies and zero import-time side effects.
- **Safe Sources and Streaming HTTP Server (`Source`, `Server`)**:
  - `NewDirSource` with canonical root resolution (`filepath.EvalSymlinks`), default segment-by-segment `os.Lstat` symlink rejection, open-file `os.SameFile` TOCTOU verification, and regular-file enforcement (`ErrSymlinkDenied`, `ErrNotRegularFile`).
  - `NewFSSource` supporting `embed.FS`, `os.DirFS`, `fstest.MapFS`, and custom `io/fs.FS` implementations (with direct streaming for non-seekable `fs.File` on full `GET` and bounded `MaxNonSeekableBufferBytes` buffering for `Range` requests).
  - Multi-source composition with explicit `CollisionReject` (default) and `CollisionFirstWins` policies.
  - Strict `GET` and `HEAD` handling, `405 Method Not Allowed` (`Allow: GET, HEAD`), disabled directory listing, deterministic MIME table, SVG sandbox CSP header (`Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox`), and explicit `CrossOriginPolicy`.
- **Reproducible Preparation Pipeline & Manifest Contract (`Prepare`, `Manifest`)**:
  - Versioned `rawgo-assets.v1` manifest schema separating content fingerprints, representation-specific HTTP `ETag`s (`"<hash>"` vs `"<hash>-gzip"` vs `"<hash>-deflate"`), W3C Subresource Integrity digests (`sha256-...`, `sha384-...`), and snapshot `ReleaseID`s.
  - True lexical state-machine scanners (`scanJSReferences`, `scanCSSReferences`) for ES module static `import`/`export ... from`, literal dynamic `import(...)`, and CSS `@import`/`url(...)` references, preserving `?query` and `#fragment` suffixes while ignoring comments, strings, and regex literals.
  - Tarjan Strongly Connected Components (SCC) dependency ordering with configurable `CycleDeterministicHash` / `CycleReject`, `MissingReferenceReject` / `MissingReferenceLeaveIntact`, and `DynamicImportLeaveIntact` / `DynamicImportReject` policies.
  - Pre/post-read source mutation detection (`ErrSourceMutatedDuringPrepare`), managed output directory marker (`.rawgo-assets-managed.json`), and crash-safe staging.
- **RFC 9110 / RFC 9111 HTTP Caching, Conditionals, Ranges, and Negotiation**:
  - `Cache-Control` separation across immutable fingerprinted URLs (`public, max-age=31536000, immutable`), mutable logical URLs (`public, max-age=300, must-revalidate`), development mode (`no-cache, max-age=0, must-revalidate`), `Authorization`-bearing / protected requests (`private, no-cache, must-revalidate`), and error responses (`no-store`).
  - `Accept-Encoding` negotiation with quality values (`q=`), wildcards, `identity`, `406 Not Acceptable`, and `Vary: Accept-Encoding` preservation.
  - Four-step conditional precedence (`If-Match` strong comparison, `If-Unmodified-Since`, `If-None-Match` weak comparison, `If-Modified-Since`) and `Range` / `If-Range` (`206 Partial Content`, `416 Range Not Satisfiable`, anti-amplification and `MaxRangeParts` bounds).
- **URL Resolution, `html/template` Helpers, and Multi-Release Deployment/Rollback**:
  - `Resolver` with `URL`, `Integrity`, `ScriptTag`, `StyleTag`, `PreloadTag`, `ImportMapTag`, and `FuncMap()` under root paths, subpaths (`BasePath`), and validated `AssetOrigin`s.
  - Atomic in-memory `Server.ActivateSnapshot` and `Server.Rollback`, plus on-disk `VerifyRelease`, `RollbackReleaseOnDisk`, and `PruneReleases`.
