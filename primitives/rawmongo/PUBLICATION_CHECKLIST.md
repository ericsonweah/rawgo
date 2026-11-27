# Publication Checklist (`rawgo-rawmongo` `v0.1.0`)

## 1. Local Readiness Status

- [x] **Independent Go Module**: `primitives/rawmongo/go.mod` declares `module github.com/ericsonweah/rawgo/primitives/rawmongo` (`go 1.27`) with **zero** `require` and **zero** `replace` directives.
- [x] **100% Zero Third-Party Dependencies**: Verified via `GOWORK=off GOPROXY=off GOSUMDB=off go list -deps -test ./...` — only Go standard library packages are imported.
- [x] **Zero Inter-Primitive Dependencies**: Does not import `github.com/ericsonweah/rawgo/primitives/bson` or `github.com/ericsonweah/rawgo/mvc`. First-party BSON code provenance and sync workflow are documented in [`ORIGIN_AND_PROVENANCE.md`](./ORIGIN_AND_PROVENANCE.md).
- [x] **Isolated Unit, Race, Fuzz, Benchmark & Live `mongod v7.0.34` Verification**:
  - `GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...` passes 100% (including `TestLiveMongoServerIntegration` against `mongod v7.0.34`).
  - Benchmarks recorded in [`PERFORMANCE.md`](./PERFORMANCE.md).
- [x] **Standalone Consumer Showcase**: Verified in `examples/rawmongo-showcase` without importing `github.com/ericsonweah/rawgo/mvc`.
- [x] **MVC Composition**: Verified in `mvc/rawmongo_mvc.go` and `mvc/rawmongo_mvc_test.go` using `rawmongo`'s public API.
- [x] **Documentation & License**: `README.md`, `ARCHITECTURE.md`, `ORIGIN_AND_PROVENANCE.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`, `PUBLICATION_CHECKLIST.md`, `LICENSE`, and `doc.go` are complete.

---

## 2. Unresolved Public Metadata (Required from User Before External Publication)

Per `AGENTS.md`, no remote repository, public module path, or publishing credentials have been supplied, and no remote push or tag publication has been performed. Before publishing externally:

1. **Canonical Public Module Path**: Confirm the target public module path (e.g. `github.com/<org>/rawgo-rawmongo`) to replace `github.com/ericsonweah/rawgo/primitives/rawmongo` in `go.mod`.
2. **Copyright Holder & License Confirmation**: Confirm the copyright owner string in [`LICENSE`](./LICENSE).
3. **Remote Git Repository & Release Signing Key**: Supply the authorized remote Git URL and tag-signing policy for `v0.1.0`.
