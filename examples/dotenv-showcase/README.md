# `dotenv-showcase` (`github.com/ericsonweah/rawgo/examples/dotenv-showcase`)

Standalone reference service demonstrating `rawgo-dotenv` (`github.com/ericsonweah/rawgo/primitives/dotenv`) inside an ordinary Go `net/http` + `log/slog` application **without** RawGo MVC, `rawgo-config`, or any sibling RawGo primitive.

## Demonstrated Workflows

- Multi-file layered `.env` cascade (`.env` -> `.env.development` -> `.env.local` + OS process-environment precedence) via `dotenv.LoadLayered`.
- Nested `${VAR:-default}` variable interpolation across layers without mutating `os.Environ()`.
- `.env.example` consistency and `# @required` enforcement via `dotenv.ValidateExampleFile`.
- Secret-safe `log/slog` structured JSON logging and `/env/summary` provenance inspection using `dotenv.RedactedValue`.

## Verify

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
