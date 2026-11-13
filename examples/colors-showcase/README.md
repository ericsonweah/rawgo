# `colors-showcase` — Standalone `rawgo-colors` Consumer Application

This example is an ordinary Go application that imports **only** `github.com/ericsonweah/rawgo/primitives/colors` and the Go standard library (`bytes`, `encoding/json`, `fmt`, `io`, `os`).

## Demonstrated Capabilities

1. **Colors & Attributes**: Standard 8 ANSI colors, bright 8 ANSI variants, 256-color indexed values, and 24-bit RGB hex colors (`#ff5500`) with `Bold`, `Dim`, `Italic`, and `Underline`.
2. **Nested Style Composition**: Enclosing `Bold` + `Green` style wrapping an inner `Dim` + `Italic` + `RGB` span, restoring the outer `Bold` + `Green` state upon inner span completion.
3. **Custom & Synchronized Writer**: Uses `colors.NewSyncWriter` to serialize complete styled line records to `stderr`.
4. **Safe External-Text Handling**: Sanitizes untrusted filenames containing screen-erasure CSI (`\x1b[2J`), OSC 8 hyperlinks, and bare carriage-return (`\r`) line-overwrite payloads.
5. **Explicit Capabilities & Downgrading**: Downgrades 24-bit TrueColor `#ff5500` to 16-color basic ANSI (`DepthBasic16`).
6. **Disabled Styling & `NO_COLOR`**: Honors `NO_COLOR=1` and `PolicyPlain` while preserving non-color textual badges (`[OK]`, `[WARN]`).
7. **Separate `stdout` / `stderr` Policies**: Emits styled human diagnostics to `stderr` while keeping `stdout` strictly plain machine-parseable JSON.

## Running and Testing

```sh
cd examples/colors-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -v -race ./...
```
