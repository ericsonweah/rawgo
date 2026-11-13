# Publication Readiness Checklist (`rawgo-session`)

## 1. Zero-Dependency & Standalone Isolation
- [x] `go.mod` contains zero `require` and zero `replace` directives.
- [x] Zero third-party, `golang.org/x`, CGo, or sibling RawGo primitive imports.
- [x] Verified in complete isolation via:
  ```sh
  GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
  ```

## 2. Concurrency, Security & Storage Conformance
- [x] Unified conformance suite (`TestStoreConformanceSuite`) passes across `MemoryStore`, `BoundedMemoryStore`, `FileStore`, `KVStore` (`KVBackend`), and `ContextKVStore` (`ContextKVBackend`).
- [x] Stale concurrent requests cannot resurrect destroyed or regenerated sessions (`ErrSessionRevoked`).
- [x] `Regenerate` preserves `CreatedAt` and `AbsoluteExpiresAt` ceiling and rotates session-bound `CSRFSecret`.
- [x] `ConcurrencyLastWriteWins` rebases concurrent key/flash deltas without losing `AuthAt`/`UserID` or resurrecting consumed flashes; `ConcurrencyStrictVersion` returns `ErrSessionConflict`.
- [x] Fuzz targets (`FuzzCookieVerification`, `FuzzEncryptedCookieCodec`, `FuzzCSRFVerification`) pass without panics or forgeries.

## 3. Standalone & MVC Composition
- [x] Standalone application verified in [`examples/session-showcase`](../../examples/session-showcase).
- [x] MVC integration verified in [`mvc/session_mvc.go`](../../mvc/session_mvc.go), [`mvc/redis_integration.go`](../../mvc/redis_integration.go), and [`mvc/session_mvc_test.go`](../../mvc/session_mvc_test.go) using the exact same `github.com/ericsonweah/rawgo/primitives/session` package via its public API.

## 4. Remaining External Metadata Required Before Public Hosting
- **Public Module Path**: Currently `github.com/ericsonweah/rawgo/primitives/session` for local workspace-free resolution; update to final public repository path (e.g. `github.com/<owner>/rawgo-session`) once repository owner/hosting is designated.
