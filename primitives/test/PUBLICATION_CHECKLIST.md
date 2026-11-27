# `rawgo-test` Publication & Release Checklist

## 1. Readiness Assessment

| Capability Area | Status | Concrete Evidence |
| :--- | :--- | :--- |
| Standalone module isolation (`GOWORK=off GOPROXY=off`) | **Complete** | [go.mod](go.mod), `sh scripts/verify_isolation.sh` |
| Assertions, equality semantics & bounded diffs | **Complete** | [assert.go](assert.go), `TestAssertionsEqualityAndDiagnostics` in [test_test.go](test_test.go) |
| Goroutine fatal safety (`SafeTB`) & subprocess fatal fixture | **Complete** | [assert.go](assert.go), `TestSafeTBGoroutinesAndSubprocessFatalFixture` & `TestSubprocessHelperFixture` in [test_test.go](test_test.go) |
| Fixtures, LIFO partial-setup rollback, `Spy[In, Out]` & `FakeClock` | **Complete** | [fixtures.go](fixtures.go), `TestFixturesResourceStackSpiesAndFakeClock` in [test_test.go](test_test.go) |
| Dual-mode HTTP testing (in-process & loopback) + external service gate | **Complete** | [http_kit.go](http_kit.go), `TestHTTPClientInProcessAndLoopbackModes` in [test_test.go](test_test.go) |
| Go 1.27 `testing/synctest` bubbles, `Eventually`/`Consistently` & `Barrier` | **Complete** | [async.go](async.go), `TestAsyncSynctestEventuallyAndBarrier` in [test_test.go](test_test.go) |
| Golden files & snapshots (opt-in updates, CI guard, symlink guard, scrubbers) | **Complete** | [golden.go](golden.go), `TestGoldenSnapshotsSafetyAndScrubbers` in [test_test.go](test_test.go) |
| Reproducible property testing with shrinking, fuzzing & alloc budgets | **Complete** | [property.go](property.go), `TestPropertyShrinkingAndAllocBudgets`, `Fuzz*` in [test_test.go](test_test.go) |
| Streaming `go test -json` parser, reporters & shell-free `RunGoTest` | **Complete** | [report.go](report.go), `TestParseTestJSONStreamAndReportIntegrity` in [test_test.go](test_test.go) |
| Standalone consumer application (`examples/test-showcase`) | **Complete** | [showcase_test.go](../../examples/test-showcase/showcase_test.go) |
| MVC integration (`mvc/test_mvc.go` & `mvc/testkit/testkit.go`) & CLI (`rawgo test-inspect`) | **Complete** | [test_mvc.go](../../mvc/test_mvc.go), [testkit.go](../../mvc/testkit/testkit.go), [test_mvc_test.go](../../mvc/test_mvc_test.go) |

---

## 2. Pre-Publication Metadata Blockers (Per `AGENTS.md`)

- **Provisional Module Path**: `github.com/ericsonweah/rawgo/primitives/test` is used for local offline development. Replace with the final owned public domain before external tagging/publishing.
- **License Grant**: Confirm the repository-wide SPDX license identifier with the project owner before external publication.
- **Platform Verification Matrix**:
  - `darwin/amd64` (`go1.27.3`, both `CGO_ENABLED=0` and `-race` with CGo): **Verified**.
  - `linux/amd64`, `linux/arm64`, `windows/amd64`: **Unverified in this local macOS session**.
