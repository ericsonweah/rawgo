# Origin, Provenance, and Dependency Compliance — `rawgo-sql`

## 1. Module Identity & Zero-Dependency Attestation

- **Local Module Path**: `github.com/ericsonweah/rawgo/primitives/sql` (`go 1.27`)
- **Packages**:
  - `github.com/ericsonweah/rawgo/primitives/sql` (`package rawsql`) — handles, dialects, composable query builders, struct/scalar/decimal/JSON mapping, scoped transactions & savepoints, bounded retries, schema migrations, and redacted diagnostics.
  - `github.com/ericsonweah/rawgo/primitives/sql/mysql` (`package mysql`) — pure-Go MySQL/MariaDB Protocol v10 wire driver (`driver.Driver`, `driver.DriverContext`, `driver.Connector`, binary `COM_STMT_PREPARE`/`COM_STMT_EXECUTE`, out-of-band `KILL QUERY`).
  - `github.com/ericsonweah/rawgo/primitives/sql/postgres` (`package postgres`) — pure-Go PostgreSQL v3.0 Extended Query Protocol (`196608`) wire driver (`Parse`/`Bind`/`Describe`/`Execute`/`Sync`, `SCRAM-SHA-256`, out-of-band `CancelRequest`).
  - `github.com/ericsonweah/rawgo/primitives/sql/cmd/rawgo-sql` (`package main`) — standalone schema migration CLI built exclusively on Go's standard `flag` package and `github.com/ericsonweah/rawgo/primitives/sql`.

All production, CLI, test, fuzz, and benchmark code in `primitives/sql` uses **100% Go standard library packages only** (`CGO_ENABLED=0`, zero `require` directives in `go.mod`, zero `golang.org/x/...` imports, zero vendored or copied third-party driver code, and zero client CLI subprocesses).

## 2. Authoritative Protocol Specifications Consulted

All wire framing, authentication handshakes, binary value encodings, and error codes were implemented natively from authoritative public specifications and Go standard-library cryptographic/network primitives:

1. **MySQL / MariaDB Client-Server Protocol v10**:
   - Oracle MySQL Internals Manual: Connection Lifecycle (`Protocol::HandshakeV10`, `Protocol::SSLRequest`, `Protocol::HandshakeResponse41`, `Protocol::AuthSwitchRequest`, `Protocol::AuthMoreData`), `caching_sha2_password` fast-auth (`0x03`) & RSA-OAEP-SHA1 public-key exchange (`0x02`), `mysql_native_password` SHA-1 challenge-response, Command Phase (`COM_PING`, `COM_QUERY`, `COM_STMT_PREPARE`, `COM_STMT_EXECUTE`, `COM_STMT_CLOSE`, `COM_RESET_CONNECTION`), Binary Protocol Resultset Row encoding, and `ERR_Packet` / `OK_Packet`.
   - MariaDB Server Documentation: Protocol differences, `RETURNING` resultset responses on `INSERT`/`DELETE`, and `ON DUPLICATE KEY UPDATE ... VALUES(col)` compatibility.
2. **PostgreSQL Frontend/Backend Protocol v3.0 (`196608`)**:
   - PostgreSQL Documentation Chapter 55 (Frontend/Backend Protocol): `SSLRequest` (`80877103`), `StartupMessage` (`196608`), Extended Query pipeline (`Parse` `'P'`, `Bind` `'B'`, `Describe` `'D'`, `Execute` `'E'`, `Sync` `'S'`), `CancelRequest` (`80877102`), `DataRow` (`'D'`), `ErrorResponse` (`'E'`), and `ReadyForQuery` (`'Z'`).
   - IETF RFC 5802 & RFC 7677: Salted Challenge Response Authentication Mechanism (`SCRAM-SHA-256`).

## 3. Relationship to Pre-Existing Repository Code (`primitives/store`)

Prior to `rawgo-sql`, `primitives/store` (`github.com/ericsonweah/rawgo/primitives/store`) contained:
- `primitives/store/sql.go`: an in-memory/JSON toy SQL evaluator (`"rawgo"` driver) for key/document demos.
- `primitives/store/pgwire.go`: a minimal PostgreSQL Simple Query (`'Q'`) adapter registering `"rawgo-postgres"` that interpolated parameters into SQL string literals, coerced `NUMERIC` (`OID 1700`) to `float64`, buffered entire result sets in memory, ignored context cancellation and `TxOptions`, and set `InsecureSkipVerify: true` on `sslmode=require`.

**Provenance & Isolation Boundary**:
- `primitives/sql` does **not** import, copy, or call `primitives/store` or any other RawGo primitive.
- `primitives/store` was preserved intact so existing `mvc` and store tests remain backward-compatible.
- `primitives/sql/postgres` registers `"rawgo-pg"` (avoiding any `database/sql` registration collision with `"rawgo-postgres"` when both modules are linked into `mvc`).
