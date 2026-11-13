# `rawgo-console` Publication & Release Readiness Checklist (`v0.1.0`)

## 1. Architectural & Dependency Compliance
- [x] **Zero Third-Party Dependencies**: `primitives/console/go.mod` contains zero `require` and zero `replace` directives (`go list -deps ./...` resolves solely to the Go standard library and `github.com/ericsonweah/rawgo/primitives/console`).
- [x] **Complete Standalone Isolation**: Builds, vets, tests (`-race`), fuzzes, and benchmarks in isolation with `GOWORK=off GOPROXY=off CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Zero Side Effects on Import**: Package initialization performs zero I/O, does not inspect `os.Args` or `os.Environ`, does not register signal handlers, and starts zero goroutines.
- [x] **Cross-Platform Compilation**: Verified clean compilation across `GOOS=darwin GOARCH=amd64`, `GOOS=linux GOARCH=amd64`, and `GOOS=windows GOARCH=amd64`.
- [x] **Three-Way Proof**:
  1. Standalone isolated module (`primitives/console`).
  2. Standalone consumer application without MVC (`examples/console-showcase`).
  3. MVC composition through public APIs (`mvc/console_mvc.go`, `mvc/console_mvc_test.go`, and `mvc/cmd/rawgo`).

## 2. Security, Reliability & Automation Contract Verification
- [x] **No Shell Evaluation**: Parses pre-tokenized `[]string` slices directly; generated `bash`, `zsh`, and `fish` completion scripts read `__complete` output as data without `eval`.
- [x] **Secret Redaction**: Sensitive flags, arguments, and environment variables are masked as `[REDACTED]` in generated help, error details, `RedactedFlagsSnapshot()`, and excluded from shell completion.
- [x] **Terminal Escape Sanitization**: `SanitizeTerminalText` and `SanitizeSingleLine` strip ANSI CSI/OSC sequences and control characters from untrusted values in help, errors, and completion output.
- [x] **No Silent Secret Echo Fallback**: `PromptSecret` fails with `ErrSecretInputUnavailable` when no non-echoing `SecretReader` is supplied.
- [x] **Broken Pipe & Output Error Detection**: Stream write failures (`syscall.EPIPE`, etc.) return `ExitOutputError (4)` rather than exiting `0`.

## 3. Unresolved Public Release Metadata
- Local module path `github.com/ericsonweah/rawgo/primitives/console` (`v0.1.0`) is ready for tag/publication once public module namespace and license metadata are supplied by the repository owner.
