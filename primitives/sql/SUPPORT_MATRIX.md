# Database & Platform Support Matrix — `rawgo-sql` (`v0.1.0`)

`rawgo-sql` distinguishes strictly between **Live-Server Verified**, **Protocol-Simulator Verified (Live-Server Unverified)**, and **Unsupported** backends and platforms. Compatible forks and cloud-hosted derivatives are separate compatibility claims requiring independent verification.

## 1. Backend Qualification Summary

| Database Product | Driver Package & Name | Dialect | Qualification Status | Evidence in This Repository |
| :--- | :--- | :--- | :--- | :--- |
| **Oracle MySQL 8.4 LTS** (`8.4.13`) | `rawgo.local/primitives/sql/mysql` (`"rawgo-mysql"`) | `rawsql.MySQL` | **SUPPORTED — Live-Server Verified** | `TestRealMySQL84EndToEnd` & `BenchmarkMySQL84Layers` against disposable `mysqld 8.4.13` |
| **MariaDB 12.3** (`12.3.3-MariaDB`) | `rawgo.local/primitives/sql/mysql` (`"rawgo-mysql"`) | `rawsql.MariaDB` | **SUPPORTED — Live-Server Verified** | `TestRealMariaDB12EndToEnd` & `BenchmarkMariaDB12Layers` against disposable `mariadbd 12.3.3` |
| **PostgreSQL 14–17** (Protocol v3.0) | `rawgo.local/primitives/sql/postgres` (`"rawgo-pg"`) | `rawsql.Postgres` | **EXPERIMENTAL — Protocol-Verified / Live-Server Unverified** | `postgres_test.go` Extended Query + TLS + SCRAM-SHA-256 + `CancelRequest` wire simulator; `postgres` binary absent on build host (`TestLivePostgresIntegration` skips unless `RAWGO_SQL_TEST_POSTGRES_DSN` is set) |
| **SQLite** | *(none built-in)* | *(custom `Dialect`)* | **UNSUPPORTED Built-In Driver** | No CGo or external CLI allowed; external consumer-supplied `database/sql` drivers can wrap `*sql.DB` via `rawsql.FromSQL` |
| **SQL Server / Oracle / CockroachDB / TiDB / Aurora / Vitess** | *(none built-in)* | *(unverified)* | **UNSUPPORTED / UNVERIFIED** | Treated as distinct products; not claimed without dedicated live-server verification |

## 2. Runtime & Platform Matrix

| Dimension | Verified in This Workspace | Unverified / Requires CI Gate Before Public Claim |
| :--- | :--- | :--- |
| **Go Toolchain** | `go1.27.3` (`go 1.27` module directive, `CGO_ENABLED=0`) | Older Go minor toolchains (`1.25.x`, `1.26.x`) |
| **OS / Architecture** | `darwin/amd64` (macOS, Intel Core i9-8950HK) | `linux/amd64`, `linux/arm64`, `darwin/arm64`, `windows/amd64` |

## 3. Transport, Authentication, and TLS Matrix (`rawgo-mysql`)

| Capability | Oracle MySQL 8.4.13 | MariaDB 12.3.3 | Notes & Security Enforcement |
| :--- | :--- | :--- | :--- |
| **TCP (`127.0.0.1` / host:port)** | Verified | Verified | Bounded `ConnectTimeout` (default `10s`), `ReadTimeout`, `WriteTimeout` |
| **Unix Domain Socket (`unix(/path/s.sock)`)** | Verified | Verified | Note macOS 104-byte `sun_path` kernel limit |
| **TLS `disable`** | Verified | Verified | Explicit opt-in for local socket/loopback; blocks cleartext RSA fallback unless permitted |
| **TLS `verify-ca`** | Verified | Verified | Validates X.509 chain against `TLSCAFile` or system roots; rejects untrusted CAs |
| **TLS `verify-full`** | Verified | Verified | Enforces CA chain + SAN DNS/IP hostname verification; default for TCP when `tls=` is omitted |
| **Mutual TLS (`TLSCertFile` + `TLSKeyFile`)** | Verified (`REQUIRE X509`) | Verified (`REQUIRE X509`) | Full client certificate authentication verified |
| **Silent TLS Downgrade (`prefer`)** | Rejected (`KindTLS`) | Rejected (`KindTLS`) | If TLS is requested and server lacks `CLIENT_SSL`, handshake aborts immediately |
| **`caching_sha2_password` (TLS)** | Verified | N/A | Full password over verified TLS stream after fast-auth cache miss (`0x04`) |
| **`caching_sha2_password` (Fast Auth)** | Verified | N/A | Warm server cache hit (`0x03`) without extra round-trips |
| **`caching_sha2_password` (Plain TCP + RSA)** | Verified | N/A | RSA-OAEP-SHA1 via pinned `ServerPubKeyFile` (recommended) or explicit `AllowPublicKeyRetrieval=true`; rejected by default over plain TCP to prevent MITM key substitution |
| **`mysql_native_password`** | Verified (`--mysql-native-password=ON`) | Verified | Initial greeting & `AuthSwitchRequest` (`0xfe`) SHA-1 challenge-response |
| **`mysql_old_password` / `mysql_clear_password`** | Rejected (`KindAuth`) | Rejected (`KindAuth`) | Explicitly refused as insecure legacy mechanisms |

## 4. Data Types & Encoding Fidelity (`rawgo-mysql` + `rawsql` Mapper)

| SQL Type | Go Target Type(s) | Exact Behavior & Edge Cases Verified |
| :--- | :--- | :--- |
| `TINYINT(1)` / `BOOLEAN` | `bool`, `int8`..`int64`, `Null[bool]` | Binary `0`/`1` mapped losslessly |
| `TINYINT`..`BIGINT` (Signed) | `int8`, `int16`, `int32`, `int64`, `int` | Range-checked per target width; out-of-range fails with `ErrOverflow` (never wraps) |
| `BIGINT UNSIGNED` | `uint64` (up to `math.MaxUint64`), `int64` (<= `MaxInt64`) | `18446744073709551615` (`MaxUint64`) round-tripped via unsigned binary flag (`0x8000`); scanning `> MaxInt64` into `int64` fails with `ErrOverflow` |
| `FLOAT` / `DOUBLE` | `float32`, `float64` | IEEE-754 binary encoding; `NaN`/`±Inf` rejected before wire bind (`ErrNonFiniteFloat`); scanning into `Decimal` rejected to prevent binary float imprecision |
| `DECIMAL(p, s)` / `NUMERIC` | `rawsql.Decimal`, `string` | Exact base-10 `math/big.Int` fixed-point (`DECIMAL(38,18)` verified); zero float64 intermediate |
| `VARCHAR` / `TEXT` / `CHAR` | `string`, `Null[string]` | Full UTF-8 (`utf8mb4`) fidelity including 4-byte emoji & NUL bytes |
| `VARBINARY` / `BLOB` / `LONGBLOB` | `[]byte` | Multi-megabyte binary payload (`2 MiB`) verified; mapper defensively copies `[]byte` so row buffer reuse never mutates scanned structs |
| `JSON` | `rawsql.JSONColumn[T]`, `string`, `[]byte` | Typed JSON encode/decode via `driver.Valuer` / `sql.Scanner` |
| `DATETIME(6)` / `TIMESTAMP(6)` / `DATE` | `time.Time`, `Null[time.Time]` | Microsecond precision preserved in configured `Loc` (default `time.UTC`); zero implicit local-timezone drift |

## 5. Dialect Capabilities & Known Limitations

| Feature | Oracle MySQL 8.4 (`rawsql.MySQL`) | MariaDB 12.3 (`rawsql.MariaDB`) | PostgreSQL (`rawsql.Postgres` — Protocol-Verified) |
| :--- | :--- | :--- | :--- |
| **Identifier Quoting** | `` `ident` `` | `` `ident` `` | `"ident"` |
| **Wire Placeholders** | `?` (`COM_STMT_PREPARE`) | `?` (`COM_STMT_PREPARE`) | `$1, $2, ...` (`Rebind` lexical scanner) |
| **Upsert (`InsertQuery.OnConflict`)** | `AS _rawgo_new ON DUPLICATE KEY UPDATE col = _rawgo_new.col` | `ON DUPLICATE KEY UPDATE col = VALUES(col)` | `ON CONFLICT (cols) DO UPDATE SET col = EXCLUDED.col` |
| **`INSERT/DELETE ... RETURNING`** | **Unsupported** (fails fast with `ErrUnsupportedFeature`; use `LastInsertId()` or follow-up `SELECT`) | **Supported & Verified Live** | Supported in dialect/protocol |
| **Transactional DDL in Migrations** | **No** (server implicitly commits DDL; `Migrator` uses pre-intent `applying` / `failed_uncertain` dirty tracking) | **No** (implicit DDL commit; pre-intent dirty tracking) | **Yes** (except `CONCURRENTLY` / `DisableTransaction: true`) |
| **Migration Concurrency Lock** | Session-pinned `GET_LOCK(name, timeout)` | Session-pinned `GET_LOCK(name, timeout)` | Session-pinned `pg_try_advisory_lock(key)` |
| **Savepoints (`WithSavepoint`)** | Supported (`SAVEPOINT` / `ROLLBACK TO` / `RELEASE`) | Supported | Supported |
| **Query Cancellation** | Out-of-band TCP/Unix `KILL QUERY <conn_id>` | Out-of-band TCP/Unix `KILL QUERY <conn_id>` | Out-of-band `CancelRequest` (`80877102`) |
| **ORM Batch Preloading (`With` / `WithConstrained`)** | Verified Live (`WHERE fk IN (...)` chunked by `MaxBatchKeys`) | Verified Live (`WHERE fk IN (...)` chunked by `MaxBatchKeys`) | Verified in unit/protocol suite (`$1, $2, ...`) |
| **ORM `PerParentLimit(k)` Window Preloading** | Verified Live (`ROW_NUMBER() OVER (PARTITION BY fk ORDER BY ...)`) | Verified Live (`ROW_NUMBER() OVER (PARTITION BY fk ORDER BY ...)`) | Verified in unit/protocol suite |
| **ORM `WhereHas` / `WhereDoesntHave` / `WithCount`** | Verified Live (`EXISTS` / `NOT EXISTS` / scalar `SELECT COUNT(*)`) | Verified Live | Verified in unit/protocol suite |
| **ORM Composite Keyset `CursorPaginate`** | Verified Live (`(col > ? OR (col = ? AND pk > ?))`) | Verified Live | Verified in unit/protocol suite |
| **ORM `Changeset[T]` (`0`, `false`, `""`, `NULL`, `DEFAULT`)** | Verified Live (`TestLiveMySQL84AndMariaDB12_ORMFullWorkflow`) | Verified Live (`TestLiveMySQL84AndMariaDB12_ORMFullWorkflow`) | Verified in unit/protocol suite |
| **ORM `OnAfterCommit` Transaction Callbacks** | Verified Live (savepoint-aware; skipped on rollback or `ErrUncertainCommit`) | Verified Live | Verified in unit/protocol suite |
| **ORM `Explain(ctx)`** | Verified (`EXPLAIN <SELECT>`) | Verified (`EXPLAIN <SELECT>`) | Verified (`EXPLAIN <SELECT>`) |

### Additional Explicit Limitations
- **Multi-Resultset Stored Procedures**: Queries returning multiple sequential result sets are not mapped into heterogeneous struct slices; execute single-resultset queries per call.
- **Distributed / Cross-Database Transactions (XA / 2PC)**: Not implemented or claimed; transactions apply strictly to a single `*rawsql.DB` connection.
- **MySQL Packet Cap**: Payloads exceeding `MaxAllowedPacket` (default `16 MiB`, configurable up to `64 MiB`) are rejected before allocation to protect process memory.
