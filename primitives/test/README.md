# `rawgo-test` (`github.com/ericsonweah/rawgo/primitives/test`)

**`rawgo-test`** is RawGo's standalone, 100% zero-third-party-dependency testing toolkit for Go (`go 1.27`). It extends Go's native `testing` (`testing.T`, `testing.B`, `testing.F`, `testing.TB`, `testing/synctest`, and `net/http/httptest`) with zero-allocation fast-path assertions, cycle-safe deep structural comparison, goroutine-safe fatal/late-call guards (`SafeTB`), deterministic LIFO resource fixtures and concurrency-safe spies, dual-mode HTTP handler/loopback testing, bounded asynchronous polling, atomic golden-file snapshots, reproducible property-based testing with shrinking, and streaming `go test -json` reporting.

---

## Non-Negotiable Architecture Guarantees

1. **100% Zero Third-Party Dependencies**: Uses only the Go standard library (`go 1.27`). Zero `golang.org/x/...` packages, zero external assertion or mocking libraries, zero CGo requirements (`CGO_ENABLED=0` compatible).
2. **Complete Standalone Independence**: `github.com/ericsonweah/rawgo/primitives/test` imports zero other RawGo primitives and zero MVC packages. Simultaneously, no other RawGo primitive depends on `rawgo-test`.
3. **Zero Side Effects on Import**: Importing `github.com/ericsonweah/rawgo/primitives/test` starts no goroutines, opens no sockets, mutates no global clocks, and writes no files.
4. **Native `go test` First**: Works directly with standard `*_test.go` files, table-driven tests, `t.Run` subtests, `t.Parallel()`, `t.Cleanup()`, `t.Context()`, and `testing/synctest`.

---

## Capability Overview

| Domain | Key Exported Symbols | What `rawgo-test` Adds Beyond Standard Library |
| :--- | :--- | :--- |
| **Assertions & Diagnostics** | `Equal`, `RequireEqual`, `NotEqual`, `DeepEqual`, `RequireDeepEqual`, `DeepCompare`, `Nil`, `NotNil`, `True`, `False`, `InDelta`, `InEpsilon`, `NoError`, `ErrorIs`, `ErrorAs`, `ErrorContains`, `Contains`, `ElementsMatch`, `JSONEqual`, `Panics`, `DiffStrings`, `RecorderTB`, `SafeTB` | `0 allocs/op` (`294.1 ns/op`) generic fast path on pass; explicit typed-nil vs untyped-nil and nil-vs-empty collection diagnostics; cycle-safe structural traversal bounded by `MaxDepth`; secret redaction via `WithRedactor`; bounded unified line diffs; `SafeTB` preventing child-goroutine `FailNow` crashes and post-completion log panics. |
| **Fixtures, Resources & Doubles** | `NewSeededRand`, `ResourceStack`, `NewResourceStack`, `Acquire`, `ValidateSafeRelPath`, `SafeBuffer`, `Spy`, `NewSpy`, `FakeClock`, `NewFakeClock` | Reproducible `math/rand/v2` PCG seeds logged on test runs (`RAWGO_TEST_SEED`); LIFO `ResourceStack` that immediately unwinds acquired resources if a multi-step setup fails mid-way; generic concurrency-safe `Spy[In, Out]` with call recording and `WaitForCalls`; non-global `FakeClock`. |
| **HTTP & Integration Testing** | `HTTPClient`, `NewHandlerClient`, `NewLoopbackServerClient`, `RequestBuilder`, `HTTPResponse`, `ExternalServiceSpec`, `RequireExternalService` | Unified fluent API for both in-process `httptest.NewRecorder()` and real TCP loopback `httptest.NewServer()`; thread-safe cookie jar and CSRF token extraction; bounded body reads (`MaxResponseBodyBytes`); dot-path JSON assertions (`AssertJSONPath`); explicit external-service gating (`RAWGO_REQUIRE_EXTERNAL_SERVICES=1`). |
| **Concurrent & Async Behavior** | `RunSyncBubble`, `WaitBubble`, `Eventually`, `RequireEventually`, `Consistently`, `RecvWithin`, `RequireRecvWithin`, `AssertNoRecv`, `Barrier`, `NewBarrier` | First-class Go 1.27 `testing/synctest` bubble helpers alongside bounded, immediate-first polling (`Eventually`/`Consistently`), channel timeout assertions, and reusable N-party rendezvous `Barrier`s. |
| **Golden Files & Snapshots** | `AssertGolden`, `RequireGolden`, `AssertGoldenJSON`, `CompareOrUpdateGolden`, `WithGoldenDir`, `WithUpdateGolden`, `WithTimestampScrubber`, `WithUUIDScrubber` | Comparison by default; deliberate opt-in updates (`RAWGO_UPDATE_GOLDEN=1` or `WithUpdateGolden(true)`); automatic `CI=true` update refusal; symlink and `..` traversal rejection; CRLF normalization; deterministic UUID/timestamp scrubbers; atomic temp-file + rename writes. |
| **Property Checks, Fuzzing & Benchmarks** | `Generator`, `CheckProperty`, `RunProperty`, `GenIntRange`, `GenStringASCII`, `GenSlice`, `SeedAndFuzzStrings`, `AssertMaxAllocs` | Reproducible property testing with deterministic counterexample shrinking (`MaxShrinkSteps`), native `testing.F` corpus seeding, and `testing.AllocsPerRun` budget verification with parallel-test panic protection. |
| **Reporting & Orchestration** | `ParseTestJSONStream`, `SuiteReport`, `PackageResult`, `TestCaseResult`, `RunGoTest`, `ValidateGoTestArgs` | Streaming `go test -json` parser handling interleaved parallel subtests, build failures, panics, cached runs, and incomplete/interrupted streams; shell-free `exec.CommandContext` runner where diagnostic reruns never convert an initial failure into a pass (`StatusFlakyFailed`). |

---

## Quick Start (Standalone Go Application)

```go
package mypkg_test

import (
	"net/http"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/test"
)

func TestHealthEndpoint(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","workers":4}`))
	})

	client := test.NewHandlerClient(t, mux)
	res := client.GetJSON("/healthz").RequireStatus(http.StatusOK)
	test.RequireTrue(t, res.AssertJSONPath("status", "ok"))
	test.RequireTrue(t, res.AssertJSONPath("workers", 4))
}
```

---

## Verification Commands

```sh
# 1. Vet, race-test (with shuffle), and run examples in complete isolation
cd primitives/test
GOWORK=off GOPROXY=off go vet ./...
GOWORK=off GOPROXY=off go test -race -v -shuffle=on -count=1 ./...

# 2. Run benchmarks with allocation tracking
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
```

---

## Documentation Index

- [Architecture & Lifecycle Contract](ARCHITECTURE.md)
- [Security, Isolation & Resource Bounds](SECURITY.md)
- [Performance & Benchmark Evidence](PERFORMANCE.md)
- [Changelog](CHANGELOG.md)
- [Publication & Release Checklist](PUBLICATION_CHECKLIST.md)
