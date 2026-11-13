# Changelog — `rawgo-test` (`github.com/ericsonweah/rawgo/primitives/test`)

## `v0.1.0` (2026-11-06) — Release Candidate

### Added
- **Standalone Module (`github.com/ericsonweah/rawgo/primitives/test`)**: Extracted and expanded testing capabilities from the internal `mvc/testkit` helper into an independent, zero-dependency Go primitive (`go 1.27`).
- **Assertions & Diagnostics (`assert.go`)**:
  - Generic fast-path assertions (`Equal`, `RequireEqual`, `NotEqual`, `RequireNotEqual`) with `0 allocs/op` on passing checks.
  - Reflective cycle-safe `DeepCompare`, `DeepEqual`, and `RequireDeepEqual` with explicit typed-nil vs untyped-nil diagnostics, configurable nil-vs-empty collection handling (`WithEquateEmpty`), float tolerances (`WithFloatDelta`, `WithEquateNaNs`), field exclusions (`WithIgnoreStructFields`), custom comparers (`WithCustomComparer`), and secret redaction (`WithRedactor`).
  - Error chain assertions (`NoError`, `Error`, `ErrorIs`, `ErrorAs`, `ErrorContains`), collection assertions (`Len`, `Empty`, `NotEmpty`, `Contains`, `NotContains`, `ElementsMatch`), string/byte/JSON assertions (`JSONEqual`, `CanonicalizeJSON`, `DiffStrings`), and panic assertions (`Panics`, `NotPanics`).
  - `RecorderTB` for deterministic testing of failure paths and `SafeTB` for goroutine-safe child fatal assertions (`SafeTB.Go`) and post-completion log/error interception (`SafeTB.LateCalls`).
- **Fixtures, Resources & Test Doubles (`fixtures.go`)**:
  - Reproducible PRNG seeding (`NewSeededRand`, `RAWGO_TEST_SEED`).
  - LIFO `ResourceStack` (`Acquire`, `Defer`, `TempDir`, `WriteTempFile`) with immediate rollback on partial setup failure and path-traversal guards (`ValidateSafeRelPath`).
  - Concurrency-safe generic `Spy[In, Out]` call recorder (`StubNext`, `WaitForCalls`), `SafeBuffer`, and `FakeClock`.
- **HTTP & Integration Testing (`http_kit.go`)**:
  - Dual-mode `HTTPClient` (`NewHandlerClient` for in-process `httptest.ResponseRecorder` and `NewLoopbackServerClient` for real TCP `httptest.Server`).
  - Concurrency-safe cookie jar, CSRF token extraction, fluent `RequestBuilder`, bounded response body reads (`MaxResponseBodyBytes`), dot-path JSON assertions (`AssertJSONPath`), and `RequireExternalService`.
- **Concurrent & Asynchronous Helpers (`async.go`)**:
  - Native Go 1.27 `testing/synctest` bubble helpers (`RunSyncBubble`, `WaitBubble`).
  - Immediate-first bounded polling (`Eventually`, `RequireEventually`, `Consistently`), channel helpers (`RecvWithin`, `AssertNoRecv`), and reusable N-party `Barrier`.
- **Golden Files & Snapshots (`golden.go`)**:
  - Read-only comparison by default (`AssertGolden`, `RequireGolden`, `AssertGoldenJSON`), explicit opt-in updates (`WithUpdateGolden`, `RAWGO_UPDATE_GOLDEN=1`), `CI=true` update refusal, symlink and path-traversal guards, CRLF normalization, UUID/timestamp scrubbers, and atomic temp-file rename updates.
- **Property Testing, Fuzzing & Allocation Helpers (`property.go`)**:
  - `CheckProperty` and `RunProperty` with composable generators (`GenIntRange`, `GenStringASCII`, `GenSlice`) and deterministic counterexample shrinking (`MaxShrinkSteps`).
  - `SeedAndFuzzStrings` and `AssertMaxAllocs` (with parallel-test panic guard).
- **Reporting & Toolchain Orchestration (`report.go`)**:
  - `ParseTestJSONStream` handling interleaved parallel subtests, build failures, panics, cached runs, and incomplete/interrupted streams.
  - `RunGoTest` direct `exec.CommandContext` runner without shell interpolation and with diagnostic reruns (`StatusFlakyFailed`) that never mask initial failures.

### Compatibility & Migration Notes
- Existing callers of `github.com/ericsonweah/rawgo/mvc/testkit` (`testkit.NewClient`, `Client.Get`, `Client.PostForm`, `Client.UploadMultipart`, `Client.LastCSRFToken`, `Client.ClearCookies`) continue to work with zero breaking changes; `mvc/testkit` now delegates directly to `github.com/ericsonweah/rawgo/primitives/test.HTTPClient` and exposes `Client.Underlying()` and `Response.Raw`.
