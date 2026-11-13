# Standalone `rawgo-config` Showcase

Demonstrates an ordinary Go HTTP service consuming `github.com/ericsonweah/rawgo/primitives/config` directly with **zero RawGo MVC, `rawgo-dotenv`, sibling primitive, or third-party dependencies**.

## Demonstrated Workflows

1. **Layered Sources & Precedence**: `StructDefaults` -> `Defaults` -> `JSONFile` -> `Env("BILLING_")` -> `FlagSet` (`*flag.FlagSet` applying only explicitly passed CLI flags).
2. **Taint-Propagating Interpolation**: Builds `database.dsn` from `${database.password}`, automatically marking `DATABASE_DSN` sensitive.
3. **Pre-Startup Validation**: Enforces environment-conditional rules (`http.public_url` required in `production`) and cross-field constraints (`database.min_conns <= database.max_conns`).
4. **Point-in-Time Snapshots & Atomic Reload**: `GET /healthz`, `GET /config/redacted`, and `POST /config/reload` preserve the last valid snapshot whenever a reload fails validation.
5. **Deterministic Cleanup**: `svc.Close()` stops any owned file watchers cleanly.

## Run & Test

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
