# Changelog — `rawgo-console` (`github.com/ericsonweah/rawgo/primitives/console`)

## `v0.1.0` — 2026-11-05

### Added
- **Command Tree Model & Pre-Execution Validation** (`types_and_tree.go`):
  - Hierarchical `Command` and `App` model supporting nested commands, aliases, deprecations, examples, local and inherited (`Persistent: true`) flags, and required/optional/variadic positional arguments.
  - Registration validator (`App.Validate()`) catching malformed identifiers, reserved name collisions, sibling alias collisions, ancestor persistent-flag shadowing (`ErrFlagShadowing`), invalid positional argument ordering, handlerless leaf commands, cyclic trees, and invalid default values.
- **Deterministic Argument & Flag Parser** (`parser.go`):
  - Tokenized `[]string` parser supporting `--flag value`, `--flag=value`, `--flag=` (explicit empty string), negatable boolean flags (`--no-<flag>`), short flags (`-f`), optional POSIX boolean short-flag bundles (`AllowShortBundles`), negative numeric/duration literals (`-42`, `-500ms`), literal `"-"`, and `--` end-of-options delimiter.
  - Injectable `EnvLookup` (`MapEnv`) with strict `CLI Flag > EnvVar > Default > Unset` precedence, distinguishing explicitly empty environment variables from unset variables.
- **Context-Aware Execution, LIFO Cleanup & Non-Interactive Safety** (`execution_and_io.go`):
  - Embeddable `App.Execute(ctx, RunRequest)` and `App.Run` with zero `os.Exit` or global state, `WithSignalContext` (`SIGINT` -> `130`, `SIGTERM` -> `143`), and reverse (LIFO) cleanup execution (`OnCleanup`, `Cleanup`, `PersistentCleanup`) under bounded cleanup timeouts.
  - Explicit interactive prompt helpers (`PromptInput`, `PromptConfirm`, `PromptSecret`) enforcing `ErrNonInteractive`, `ErrInputEOF`, and `ErrSecretInputUnavailable` (never falling back to echoed stdin for secrets).
- **Structured Output, Error Envelopes & Broken-Pipe Detection** (`errors_and_codes.go`, `execution_and_io.go`):
  - Published exit-code mapping (`0`, `1`, `2`, `3`, `4`, `124`, `130`, `143`) and `rawgo.console.v1` JSON (`ResponseEnvelope`) and streaming NDJSON (`StreamRecordEnvelope`) contracts with early `--format` pre-scanning and `checkedWriter` `EPIPE`/write-error detection.
- **Discoverable Help & Eval-Free Shell Completion** (`help_and_completion.go`):
  - Dynamic root and nested command help generation with automatic secret default redaction (`[REDACTED]`) and terminal escape sanitization (`SanitizeTerminalText`).
  - Context-aware completion engine (`App.Complete` and `__complete`) and `bash`, `zsh`, and `fish` completion script generators (`CompletionScript`).
