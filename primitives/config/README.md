# `rawgo.local/primitives/config`

Standalone, zero-dependency layered configuration loader, schema validator, and secret-redaction primitive for Go applications.

## Capabilities

- **Layered Loading**: Compose configuration from explicit defaults (`WithDefaults`), `.env` files (`WithDotEnvFile`), JSON files with automatic nested-key flattening (`WithJSONFile`), and environment variables (`WithEnv`).
- **Typed Accessors**: `String`, `Int`, `Bool`, `Duration`, `Strings`, and `Secret`.
- **Schema Validation**: Validate required keys, types (`TypeString`, `TypeInt`, `TypeBool`, `TypeDuration`, `TypePort`), numeric bounds, allowed enums, and custom validators.
- **Secret Redaction**: `SecretValue` and `Config` implement `fmt.Stringer`, `fmt.GoStringer`, `json.Marshaler`, and `slog.LogValuer` so sensitive values (`SECRET`, `PASSWORD`, `TOKEN`, `KEY`, `DSN`, etc.) never leak in logs or error messages.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
