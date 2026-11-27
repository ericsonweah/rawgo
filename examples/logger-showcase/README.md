# `github.com/ericsonweah/rawgo/examples/logger-showcase` — Standalone `rawgo-logger` Showcase

Demonstrates direct consumption of `github.com/ericsonweah/rawgo/primitives/logger` in an ordinary Go application without `github.com/ericsonweah/rawgo/mvc`:

- Native `log/slog` interoperability (`WithGroup`, `With`, `InfoContext`, `WarnContext`).
- Multi-mode redaction (`RedactRemove`, `RedactMaskPartial`, `RedactHash`, `RedactReplace`, URL credential scrubbing) and dynamic policy updates (`Redactor().UpdatePolicy`) affecting prebound child loggers.
- Asynchronous buffered execution with rotating file sink (`0600` permissions, `MaxBytes`, `MaxBackups`, `Compress: true`) and graceful `Flush` / `Close`.

## Verification

```sh
cd examples/logger-showcase
GOWORK=off GOPROXY=off GOSUMDB=off go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go run .
```
