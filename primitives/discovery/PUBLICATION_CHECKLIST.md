# Publication & Qualification Checklist — `rawgo-discovery` (`v0.1.0`)

- [x] **Zero Third-Party Dependencies**: Uses only the Go standard library (`go 1.27`). Zero `require` or `replace` directives in `go.mod`.
- [x] **Standalone Isolation Verified**: Builds, vets, and passes all tests from a clean temporary directory copy with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Explicit Resource Ownership**: Importing `github.com/ericsonweah/rawgo/primitives/discovery` or constructing `Registry`, `Server`, `Client`, `CachingResolver`, `Prober`, or `Agent` starts zero background goroutines and opens zero sockets until explicitly invoked.
- [x] **Caller-Safe Immutability**: All inputs and returned `Instance`, `[]Endpoint`, `Metadata`, `ResolveResult`, and `WatchEvent` values are deep-cloned.
- [x] **Race, Fuzz & Benchmark Qualification**: Passed `go test -race ./...`, bounded fuzzing across 3 fuzz targets, and allocation/latency benchmarks.
- [x] **Publication Blockers (External Metadata Only)**:
  - Final public module path (currently provisional `github.com/ericsonweah/rawgo/primitives/discovery`), remote Git repository URL, and publishing credentials have not been supplied by the user. Per `AGENTS.md`, no remote repository or external publication has been performed.
