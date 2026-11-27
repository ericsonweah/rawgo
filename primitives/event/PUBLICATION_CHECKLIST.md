# Publication Checklist — `github.com/ericsonweah/rawgo/primitives/event` (`v0.2.0`)

## Architectural & Dependency Verification
- [x] **Independent Module Boundary**: `primitives/event/go.mod` declares `module github.com/ericsonweah/rawgo/primitives/event` (`go 1.27`) with zero `require` or `replace` directives.
- [x] **Zero Third-Party or Sibling Dependencies**: Verified via `go list -deps -test -json ./...` and `scripts/verify_isolation.sh` (`GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` in an isolated temporary directory with an empty `GOMODCACHE`).
- [x] **Zero Import Side Effects**: Package initialization starts zero goroutines, opens zero sockets, and creates zero global mutable state.

## Quality & Concurrency Gates
- [x] `gofmt` clean across all `.go` files.
- [x] `GOWORK=off GOPROXY=off go vet ./...` passes with zero warnings.
- [x] `GOWORK=off GOPROXY=off go test -race -v ./...` passes all unit, concurrency, race, fuzz seed, and GoDoc `Example` tests.
- [x] Standalone application showcase (`examples/events-showcase`) and MVC composition (`mvc/events_mvc.go`, `mvc/events_mvc_test.go`) verified with `-race`.

## Remaining Release Blockers Before External Publication
1. **Final Public Module Path**: Currently uses provisional local namespace `github.com/ericsonweah/rawgo/primitives/event`. Replace with owned public domain/repository path once authorized by the user.
2. **SPDX License File**: Attach the user-authorized `LICENSE` file prior to public tagging.
