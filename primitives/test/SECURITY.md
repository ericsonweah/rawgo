# `rawgo-test` Security, Isolation & Resource Bounds

## 1. File-Writing & Golden Snapshot Boundaries

- **Path Traversal Prevention (`ValidateSafeRelPath`)**:
  - Rejects empty paths, absolute paths, leading `/` or `\`, NUL bytes, and any path that resolves to `.` or `..` or starts with `../`.
- **Symlink Protection (`rejectSymlinkComponents`)**:
  - By default (`AllowSymlinks: false`), `CompareOrUpdateGolden` inspects `os.Lstat` across the golden base directory and every path component down to the target snapshot file, returning `ErrUnsafeSnapshotPath` if any component is a symbolic link.
- **Deliberate Update Opt-In & CI Guard**:
  - Golden comparisons are read-only by default.
  - Updating requires explicit opt-in (`WithUpdateGolden(true)` or `RAWGO_UPDATE_GOLDEN=1`).
  - When `CI=true` or `CI=1`, snapshot updates fail with `ErrSnapshotUpdateForbiddenInCI` unless `WithAllowUpdateInCI(true)` is explicitly supplied.
- **Atomic Temp-File + Rename Persistence**:
  - Updates write to `os.CreateTemp` in the destination directory, `Sync()`, `Close()`, and `os.Rename()`, guarded by an in-process per-path mutex so concurrent subtests or interrupted writes never leave half-written golden files.

---

## 2. Subprocess & Toolchain Execution Safety (`RunGoTest`)

- **Zero Shell Interpolation**:
  - `RunGoTest` invokes the `go` binary directly via `exec.CommandContext(ctx, goBin, args...)`.
- **Argument Validation (`ValidateGoTestArgs`)**:
  - Rejects NUL bytes in patterns and blocks package patterns starting with `-` (preventing flag injection such as `-exec=...`).
- **Diagnostic Reruns Preserve Initial Failures**:
  - When `RerunFailedCount > 0`, any test that failed on the initial run and passes on a subsequent rerun is marked `StatusFlakyFailed` (`RerunPassed: true`), and `SuiteReport.OverallPassed` remains `false` (`ProcessExitCode != 0`).

---

## 3. Memory & Recursion Bounds

| Guard | Default Limit | Option / Override | Behavior on Exceeding |
| :--- | :--- | :--- | :--- |
| Recursive struct/slice/map comparison depth | `64` levels | `WithMaxDepth(n)` | Emits `<max depth N reached>` and fails comparison without stack overflow |
| Failure diff output size | `16 KiB` | `WithMaxDiffBytes(n)` | Appends `... [truncated N bytes]` |
| Captured HTTP response body | `4 MiB` | `WithMaxResponseBodyBytes(n)` | Stops reading via `io.LimitReader` and sets `HTTPResponse.Truncated = true` |
| Retained `Spy` call history | `1,024` calls | `Spy.WithMaxRetainedCalls(n)` | Increments `Count()` while capping retained `Calls()` slice |
| Golden snapshot file size | `2 MiB` | `WithMaxSnapshotBytes(n)` | Fails with `ErrSnapshotTooLarge` |
| Retained `go test -json` output per test | `64 KiB` | `ReportParseOptions.MaxOutputBytesPerTest` | Appends `... [truncated]` and sets `OutputTruncated = true` |
