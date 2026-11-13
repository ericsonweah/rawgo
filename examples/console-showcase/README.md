# `console-showcase` — Standalone `rawgo-console` Reference Application

`examples/console-showcase` demonstrates an ordinary Go application importing **only** `github.com/ericsonweah/rawgo/primitives/console` and the Go standard library (`0` MVC or sibling primitive dependencies).

## Demonstrated Capabilities

1. **Nested Commands & Aliases**: `relctl releases create` (`rel deploy`), `releases list` (`ls`), `releases stream`, and `releases rollback`.
2. **Reusable Business Logic**: `ReleaseCatalogService` is decoupled from CLI presentation so the same domain operations can be called directly in Go code, HTTP handlers, background jobs, and CLI commands.
3. **Typed Flags, Positional Arguments & Validation**:
   - Persistent flags (`--tenant` / `-t` with `RELCTL_TENANT`, `--signing-token` marked `Sensitive: true`).
   - Local flags (`--channel` with choices, `--replicas`, repeatable CSV `--tags`, repeatable `key=value` `--labels`).
   - Positional arguments (`<version>` required, `[region]` optional with choices, `[targets...]` variadic with dynamic `CompletionProvider`).
4. **LIFO Resource Cleanup**: `PreRun` acquires a scoped session lock and registers `c.OnCleanup(...)`, guaranteeing release on both success and validation failure.
5. **Structured JSON & Streaming NDJSON Output**: `--format=text`, `--format=json`, and `--format=ndjson`.
6. **Non-Interactive Safety & Explicit Confirmation**: `PromptConfirm` with injected `Stdin` and `ErrNonInteractive` enforcement.
7. **Shell Completion**: `relctl completion bash|zsh|fish` and `relctl __complete -- ...`.

## Verification Commands

```bash
cd examples/console-showcase
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go run .
GOWORK=off GOPROXY=off go run . --tenant=acme releases create v1.4.0 us-east edge-1 --format=json
GOWORK=off GOPROXY=off go run . releases create --help
GOWORK=off GOPROXY=off go run . completion zsh
```
