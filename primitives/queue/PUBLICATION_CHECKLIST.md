# Publication Checklist (`github.com/ericsonweah/rawgo/primitives/queue`)

- **Module Path (Local Pre-Publication)**: `github.com/ericsonweah/rawgo/primitives/queue`
- **Target Release Version**: `v0.3.0`
- **Go Toolchain**: `go1.27.3` (`go 1.27` in `go.mod`)
- **Third-Party / `golang.org/x` / CGo Dependencies**: `0` (100% Go standard library)
- **Sibling RawGo Primitive Imports**: `0` (verified in isolation with `GOWORK=off`)
- **License**: MIT ([`LICENSE`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/queue/LICENSE))

## Pre-Publication Gates

- [x] Independent `go.mod` with zero `require` directives.
- [x] Zero background goroutines, open files, or global state mutations on package import.
- [x] Explicit delivery contract table and state machine documentation in [`README.md`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/queue/README.md) and [`doc.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/queue/doc.go).
- [x] Security boundaries and resource caps documented in [`SECURITY.md`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/queue/SECURITY.md).
- [x] Benchmark and WAL cost measurements documented in [`PERFORMANCE.md`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/queue/PERFORMANCE.md).
- [x] Provenance recorded in [`ORIGIN_AND_PROVENANCE.md`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/queue/ORIGIN_AND_PROVENANCE.md).
- [x] Standalone ordinary Go consumer verified (`examples/queue-showcase`).
- [x] MVC integration verified (`mvc/operations_lifecycle_test.go`).
- [x] Isolated `GOWORK=off` build, `go vet`, `go test -race`, subprocess `SIGKILL` recovery tests, and native fuzz targets passing.

## Reproducible Isolated Verification Commands

```bash
cd /Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/queue
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -fuzz=FuzzWALRecordDecodeAndRecovery -fuzztime=3s .
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -fuzz=FuzzJobAdmissionAndValidation -fuzztime=3s .
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -fuzz=FuzzParseCron -fuzztime=3s .
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
```

## Remaining External Publication Inputs (User-Controlled)

1. Final public module domain/path replacement (`github.com/ericsonweah/rawgo/primitives/queue` -> owned public domain).
2. Remote repository creation, git release tag (`primitives/queue/v0.3.0`), and pushing (withheld per standing local-only engineering policy).
