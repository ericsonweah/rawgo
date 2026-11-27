# `examples/test-showcase` — Standalone `rawgo-test` Reference Application

`examples/test-showcase` is an ordinary Go module (`github.com/ericsonweah/rawgo/examples/test-showcase`) that consumes [`github.com/ericsonweah/rawgo/primitives/test`](../../primitives/test/README.md) directly with native `go test` and zero dependency on `github.com/ericsonweah/rawgo/mvc` or any sibling RawGo primitive.

---

## What It Demonstrates

1. **Table-Driven Assertions & `ErrorIs` (`showcase_test.go`)**:
   - Exercises `InventoryService.PlaceOrder` across valid orders, duplicate order IDs (`ErrDuplicateOrder`), and insufficient stock (`ErrInsufficientStock`) using `test.RequireErrorIs`, `test.RequireNoError`, and `test.RequireEqual`.
2. **Concurrency-Safe `Spy[In, Out]` & `FakeClock`**:
   - Verifies asynchronous `AuditNotifier` delivery deterministically via `auditSpy.WaitForCalls(t.Context(), 1)` without arbitrary `time.Sleep` calls, and controls order commit timestamps via `test.NewFakeClock`.
3. **Dual-Mode HTTP Testing (`NewHandlerClient` & `NewLoopbackServerClient`)**:
   - Exercises the same `http.Handler` both in-process (`httptest.ResponseRecorder`) and over a real TCP loopback server (`httptest.Server`), verifying cookie persistence, automatic CSRF extraction, and JSON dot-path assertions (`AssertJSONPath`).
4. **Golden JSON Snapshots with Scrubbers (`AssertGoldenJSON`)**:
   - Normalizes and scrubs dynamic ISO-8601 timestamps (`WithTimestampScrubber()`) so golden comparisons remain deterministic when the clock advances.
5. **Go 1.27 `testing/synctest` Bubble (`RunSyncBubble`)**:
   - Executes a 5-second timer wait (`WaitReady`) inside an isolated `synctest` bubble in sub-millisecond wall-clock time.
6. **Reproducible Property Testing (`CheckProperty`)**:
   - Verifies the inventory stock conservation invariant across generated order sequences with a logged seed (`20261106`).

---

## Verification Commands

```sh
cd examples/test-showcase
GOWORK=off GOPROXY=off go vet ./...
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go run ./cmd/test-showcase
```
