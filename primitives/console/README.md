# `rawgo-console` (`github.com/ericsonweah/rawgo/primitives/console`) — Zero-Dependency Command-Line Foundation

`rawgo-console` (`v0.1.0`) is RawGo's standalone, 100% zero-third-party-dependency command-line primitive. It provides hierarchical command trees, deterministic argument and flag parsing, discoverable help generation, shell completion (`bash`, `zsh`, `fish`), context-aware execution with LIFO cleanup guarantees, predictable exit codes, non-interactive safety, and structured JSON/NDJSON output contracts.

It works directly in any ordinary Go application without MVC (`examples/console-showcase`) and integrates into `github.com/ericsonweah/rawgo/mvc` (`app.Console` and `mvc.NewLazyConsoleKernel`) through its supported public API.

---

## 1. Installation & Quick Start

```go
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/ericsonweah/rawgo/primitives/console"
)

func main() {
	root := console.NewCommand("deployctl", "Zero-dependency deployment CLI")
	root.Version = "0.1.0"
	root.PersistentStringFlag("env", 'e', "production", "Target deployment environment")

	rollout := console.NewCommand("rollout", "Roll out a service version")
	rollout.Aliases = []string{"deploy"}
	rollout.IntFlag("replicas", 'r', 3, "Target replica count")
	rollout.AddArg(console.ArgSpec{
		Name:        "service",
		Type:        console.TypeString,
		Required:    true,
		Description: "Service identifier",
	})
	rollout.Handler = func(c *console.CommandContext) error {
		payload := map[string]any{
			"service":  c.ArgString("service"),
			"env":      c.String("env"),
			"replicas": c.Int("replicas"),
		}
		return c.Render(payload, func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "rolled out %s to %s (%d replicas)\n",
				c.ArgString("service"), c.String("env"), c.Int("replicas"))
			return err
		})
	}
	root.AddCommand(rollout)

	app := console.NewApp(root)
	ctx, stop := console.WithSignalContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	os.Exit(app.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
```

---

## 2. Public API & Parsing Reference

### Supported Grammar & Edge-Case Rules
- **Tokenized Slice Input**: `Execute` / `Run` parses an already-tokenized `[]string` slice. It never evaluates shell quotes, globs, variable expansions, or subshells.
- **Long Flags**:
  - `--flag value` and `--flag=value` for non-boolean flags.
  - `--flag=` or `--flag ""` sets an explicit empty string (`""`) with `IsSet("flag") == true` and `ValueSourceFlag`.
  - Boolean flags (`TypeBool`): `--flag` sets `true` without consuming the next token (implicit boolean value tokens such as `--flag false` are not consumed as flag values; explicit boolean assignments use `--flag=true`, `--flag=false`, `--flag=1`, `--flag=0`, or `--no-<flag>` when `Negatable: true`).
- **Short Flags & Bundles**:
  - `-f value`, `-f=value`, and `-b` (for boolean short flags).
  - By default (`AllowShortBundles: false`), multi-character single-hyphen tokens (e.g. `-verbose`) are rejected clearly with `CodeInvalidFlagSyntax` (`ExitUsage = 2`) and a `did you mean "--verbose"?` hint.
  - When `AllowShortBundles: true`, POSIX boolean short-flag bundles (e.g. `-vft prod` where `-v` and `-f` are boolean and `-t` takes `prod`) are accepted; non-boolean flags in non-final bundle positions are rejected with `CodeInvalidShortBundle`.
- **Flags Before or After Subcommands**:
  - Inherited (`Persistent: true`) flags declared on root or ancestor commands may appear either before subcommands (`app --env=staging rollout api`) or after subcommands (`app rollout api --env=staging`).
- **Negative Numbers, Leading Hyphens & Literal `-`**:
  - Numeric/duration flags (`TypeInt`, `TypeInt64`, `TypeFloat64`, `TypeDuration`, `TypeIntSlice`) accept negative numbers (`--quota -1`, `--delta -2.5`, `--offset -500ms`) directly.
  - Positional negative numbers (`-42`, `-3.14`) are treated as positional arguments when the leading digit is not registered as a short flag.
  - If a non-boolean flag expects a value and the next token begins with `-` (and is neither literal `"-"` nor a valid negative literal for a numeric flag), the parser rejects it with `CodeMissingFlagValue` (`flag --role requires a value; got flag-like token "--verbose"; use --role=--verbose to pass a value beginning with '-'`).
  - A standalone `"-"` is always treated as a literal positional argument or flag value (stdin/stdout convention).
  - The end-of-options delimiter `--` terminates all flag and subcommand scanning; all tokens after `--` are treated strictly as positional arguments (including `-- --help` or `-- -v`).
- **Duplicate Scalar Flags**:
  - Repeating a non-repeatable scalar flag (`--role admin --role viewer`) fails with `CodeDuplicateFlag` (`ExitUsage = 2`) unless `AllowDuplicateScalarLastWins: true` is configured.
- **Environment Variable Precedence (`CLI Flag > EnvVar > Default > Unset`)**:
  - Flags with `EnvVar: "VAR_NAME"` resolve values from the injectable `EnvLookup` (`RunRequest.Env` or `AppConfig.EnvLookup`, e.g., `console.MapEnv(...)` or `os.LookupEnv`).
  - Explicitly empty environment variables (`VAR_NAME=""`, `ok == true`) are distinguished from unset variables (`ok == false`): an explicitly empty environment variable sets `IsSet == true` (`ValueSourceEnv`) with `""` for string flags, overriding any `Default`.

---

## 3. Output Schema, Error Identifiers & Exit-Code Contract

### Published Exit-Code Mapping

| Exit Code | Constant | Meaning |
|---:|---|---|
| `0` | `ExitOK` | Successful execution, `--help`, `--version`, or completion output |
| `1` | `ExitError` | Operational/handler execution failure, non-interactive prompt failure, or cleanup failure |
| `2` | `ExitUsage` | Usage, syntax, unknown command/flag, missing required input, or validation failure |
| `3` | `ExitConfigError` | Malformed command tree registration or invalid environment variable binding |
| `4` | `ExitOutputError` | Output encoding or stream write failure (including `syscall.EPIPE` broken pipe) |
| `124` | `ExitDeadlineExceeded` | Context deadline exceeded (`context.DeadlineExceeded`) |
| `130` | `ExitCancelled` | Cooperative context cancellation (`context.Canceled`) or `SIGINT` |
| `143` | `ExitTerminated` | Cooperative `SIGTERM` termination |

### Stream Routing & Structured JSON (`rawgo.console.v1`)
- **`FormatText` (default)**:
  - Primary output, `--help`, `--version`, and completion candidates/scripts write to `stdout`.
  - Errors, deprecation warnings, usage hints, and `ctx.Diagf(...)` diagnostics write to `stderr`.
- **`FormatJSON` (`--format=json`, `--json`, or `RAWGO_OUTPUT_FORMAT=json`)**:
  - `stdout` is strictly reserved for machine-parseable JSON with zero banners, debug logs, or ANSI escape sequences.
  - On success, `stdout` receives one complete `ResponseEnvelope`:
    ```json
    {
      "schema_version": "rawgo.console.v1",
      "ok": true,
      "command": "deployctl rollout",
      "exit_code": 0,
      "data": { "service": "api", "env": "production", "replicas": 3 }
    }
    ```
  - On failure (including early unknown-command or flag-syntax errors detected via pre-scanning), `stderr` (or `stdout` if `JSONErrorsToStdout: true`) receives a `ResponseEnvelope` with `"ok": false` and `"error": { "code", "category", "message", "hint", "details" }`.
- **`FormatNDJSON` (`--format=ndjson`)**:
  - `ctx.EmitRecord(v)` writes one `StreamRecordEnvelope` (`{"schema_version":"rawgo.console.v1","type":"record","seq":1,"command":"...","data":...}`) per line to `stdout`.
- **Broken Pipe & Write Verification**:
  - `Stdout` and `Stderr` are wrapped in a write-tracking proxy (`checkedWriter`) that never closes caller-owned streams. Any write error (including `syscall.EPIPE`) transitions the result to `ExitOutputError (4)` (`ErrOutputWrite` / `ErrBrokenPipe`).

---

## 4. Help, Completion, Lifecycle & Security Contracts

- **Help & Version Short-Circuiting**:
  - `--help` / `-h` (anywhere before `--`) and `help [subcommand...]` render generated help and exit `0` **without** invoking `PersistentPreRun`, `PreRun`, or `Handler`.
  - If `--help` appears before `--` alongside unknown or incomplete flags, help takes precedence for the deepest resolved command. If `help <unknown>` is invoked with a non-existent subcommand, it fails with `CodeUnknownCommand` (`ExitUsage = 2`).
- **Deterministic LIFO Cleanup**:
  - Execution order: `PersistentPreRun` (top-down root -> leaf) -> `PreRun` -> `Handler` -> `PostRun` -> `PersistentPostRun` (bottom-up leaf -> root).
  - Cleanup callbacks (`ctx.OnCleanup`, `Command.Cleanup`, `Command.PersistentCleanup`) for all stages that started run in strict **reverse (LIFO)** order using a bounded cleanup context (`CleanupTimeout`, default `5s`), even when a handler or hook fails or the parent context is cancelled.
- **Eval-Free Shell Completion (`bash`, `zsh`, `fish`)**:
  - `<app> completion bash|zsh|fish` generates shell scripts that query `<app> __complete -- "${args[@]}"` and parse `<value>\t<description>` lines as pure data without `eval`.
  - Dynamic `CompletionProvider` callbacks execute under a bounded context timeout (`CompletionTimeout`, default `500ms`) and never run command handlers.
- **Secret Redaction & Terminal Escape Sanitization**:
  - Flags and arguments with `Sensitive: true` (or matching secret naming patterns via `IsSensitiveName`) mask defaults in `--help`, mask values in validation error details and `RedactedFlagsSnapshot()`, and never emit completion candidates.
  - `SanitizeTerminalText` and `SanitizeSingleLine` strip ANSI CSI/OSC escape sequences, BEL, backspace, carriage returns, and control characters from untrusted input echoed in errors, help, and completion output.
  - `PromptSecret` requires an explicit non-echoing `SecretReader` and refuses (`ErrSecretInputUnavailable`) to fall back to echoed `Stdin`.

---

## 5. Platform & Shell Support Matrix

| Environment / Capability | Verified Support | Notes & Operational Disclosures |
|---|---|---|
| Go Toolchain | `go1.27+` (`go1.27.3` tested) | 100% Go standard library; zero external or `golang.org/x` packages |
| Operating Systems | `darwin/amd64` (runtime + subprocess signal tested); `linux/amd64`, `windows/amd64` (cross-compiled) | Cooperative `SIGINT`/`SIGTERM` tested on Darwin/Unix |
| Shell Completion | `bash`, `zsh`, `fish` | Operational shell environments; building and running Go tests does not require installed shell runtimes |
| Concurrency | Goroutine-safe `App.Execute` & `App.Complete` | Verified with `go test -race` across 32 concurrent workers |

---

## 6. Reproducible Verification Commands

```bash
cd primitives/console
GOWORK=off GOPROXY=off go vet ./...
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -fuzz=FuzzParseAndExecute -fuzztime=3s ./...
GOWORK=off GOPROXY=off go test -fuzz=FuzzCompletionAndSanitize -fuzztime=3s ./...
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
```
