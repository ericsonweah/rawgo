# `rawgo-test` Architecture & Lifecycle Contract

## 1. Module Independence & Composition Model

- **Standalone Module**: `github.com/ericsonweah/rawgo/primitives/test` (`primitives/test`) is an independent Go module (`go 1.27`) with zero `require` and zero `replace` directives.
- **No Inter-Primitive Dependencies**: `rawgo-test` does not import any sibling RawGo primitive, and no sibling RawGo primitive imports `rawgo-test`.
- **Consumer & MVC Composition**:
  - Standalone applications (such as [examples/test-showcase](../../examples/test-showcase/showcase_test.go)) import `github.com/ericsonweah/rawgo/primitives/test` directly in `*_test.go` files.
  - The MVC framework (`github.com/ericsonweah/rawgo/mvc`) composes `github.com/ericsonweah/rawgo/primitives/test` in [mvc/test_mvc.go](../../mvc/test_mvc.go) (`NewTestHarness`, `App.NewTestHTTPClient`, `App.NewTestLoopbackClient`, `test.parse_json_report`) and delegates [mvc/testkit/testkit.go](../../mvc/testkit/testkit.go) directly to `*test.HTTPClient` while preserving 100% backward compatibility.

---

## 2. Continuing vs. Stopping Assertions & Goroutine Lifecycle

- **Continuing Checks (`Equal`, `DeepEqual`, `True`, `NoError`, `ErrorIs`, ...)**:
  - Call `tb.Helper()`, report diagnostics via `tb.Errorf`, and return `bool` (`true` on pass, `false` on fail) so table-driven loops can continue or branch cleanly.
- **Stopping Checks (`RequireEqual`, `RequireDeepEqual`, `RequireTrue`, `RequireNoError`, ...)**:
  - Call `tb.Helper()`, report diagnostics, and immediately terminate the current test function via `tb.FailNow()`.
- **Goroutine-Safe Child Execution (`SafeTB`)**:
  - Standard `testing.TB.FailNow()` calls `runtime.Goexit()`, which is only valid on the main test goroutine.
  - `NewSafeTB(tb)` records the owning goroutine ID. When `SafeTB.Go(fn)` runs a child goroutine that calls a `Require*` / `FailNow` helper, `SafeTB` records the failure message, cancels `SafeTB.Context()`, and unwinds the child goroutine via an internal sentinel panic caught by `SafeTB.Go`. When the parent goroutine calls `SafeTB.Wait()` (or during `tb.Cleanup`), the recorded failure is reported on the owning test goroutine.
  - Once `tb.Cleanup` completes (or `SafeTB.MarkCompleted()` is called), any late `Logf`/`Errorf` from an uncooperative goroutine is captured in `SafeTB.LateCalls()` rather than panicking the Go test runner.

---

## 3. Fake Time & Concurrency Boundaries

- **Go 1.27 `testing/synctest` (`RunSyncBubble` & `WaitBubble`)**:
  - Uses Go's native isolated concurrency bubble where time starts at `2000-01-01T00:00:00Z` and advances instantaneously when all bubble goroutines are durably blocked (`chan`, `select`, `time.Sleep`, `sync.Cond.Wait`, `sync.WaitGroup.Wait`).
  - **Documented Scope Restriction**: Do not perform real socket I/O (`net.Listen` / loopback HTTP) or spawn external OS processes inside `RunSyncBubble`; use `net.Pipe()` or in-process `NewHandlerClient` inside bubbles, and use `Eventually` / `NewLoopbackServerClient` outside bubbles.
- **Explicit Clock Injection (`FakeClock`)**:
  - For code that accepts a `func() time.Time` clock outside `synctest` bubbles, `NewFakeClock` provides concurrency-safe `Now()`, `Advance(d)`, and `After(d)` without touching global state.
