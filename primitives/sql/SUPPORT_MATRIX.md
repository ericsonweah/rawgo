# Database & Platform Support Matrix — `rawgo-sql` (`v0.2.0`)

`rawgo-sql` distinguishes strictly between **Live-Server Verified**, **Protocol-Simulator Verified (Live-Server Unverified)**, and **Unsupported** backends and platforms. Compatible forks and cloud-hosted derivatives are separate compatibility claims requiring independent verification.

## 1. Backend Qualification Summary

| Database Product | Driver Package & Name | Dialect | Qualification Status | Evidence in This Repository |
| :--- | :--- | :--- | :--- | :--- |
| **Oracle MySQL 8.4 LTS** (`8.4.13`) | `github.com/ericsonweah/rawgo/primitives/sql/mysql` (`"rawgo-mysql"`) | `rawsql.MySQL` | **SUPPORTED — Live-Server Verified** | `TestRealMySQL84EndToEnd` & `BenchmarkMySQL84Layers` against disposable `mysqld 8.4.13` |
| **MariaDB 12.3** (`12.3.3-MariaDB`) | `github.com/ericsonweah/rawgo/primitives/sql/mysql` (`"rawgo-mysql"`) | `rawsql.MariaDB` | **SUPPORTED — Live-Server Verified** | `TestRealMariaDB12EndToEnd` & `BenchmarkMariaDB12Layers` against disposable `mariadbd 12.3.3` |
| **PostgreSQL 14–18** (`18.6`, Protocol v3.0) | `github.com/ericsonweah/rawgo/primitives/sql/postgres` (`"rawgo-pg"`) | `rawsql.Postgres` | **SUPPORTED — Live-Server Verified** | `TestLivePostgres18EndToEndGraduationSuite`, `TestLivePostgresIntegration`, deterministic wire fixture suite (`wire_server_test.go`), and fuzz targets (`fuzz_test.go`) verified live against disposable `PostgreSQL 18.6` |
| **SQLite 3.35+** (including `rawgo-sqlite`) | Caller-supplied `*sql.DB` via `rawsql.OpenDB(db, rawsql.SQLite)` / `rawsql.FromSQL` | `rawsql.SQLite` | **SUPPORTED Native Dialect (`database/sql` Interop)** | `TestUpgrade6_SQLiteDialectCompilationORMChangesetAndPreload` (`?` placeholders, `"ident"` quoting, `AUTOINCREMENT`, `RETURNING`, `ON CONFLICT`, `SAVEPOINT`, `LIMIT ? OFFSET ?`); `primitives/sql` stays independent and does not import `primitives/sqlite` |
| **SQL Server / Oracle / CockroachDB / TiDB / Aurora / Vitess** | *(none built-in)* | *(unverified)* | **UNSUPPORTED / UNVERIFIED** | Treated as distinct products; not claimed without dedicated live-server verification |

## 2. Runtime & Platform Matrix

| Dimension | Verified in This Workspace | Unverified / Requires CI Gate Before Public Claim |
| :--- | :--- | :--- |
| **Go Toolchain** | `go1.27.3` (`go 1.27` module directive, `CGO_ENABLED=0`) | Older Go minor toolchains (`1.25.x`, `1.26.x`) |
| **OS / Architecture** | `darwin/amd64` (macOS, Intel Core i9-8950HK) | `linux/amd64`, `linux/arm64`, `darwin/arm64`, `windows/amd64` |

## 3a. Transport, Authentication, and TLS Matrix (`rawgo-mysql`)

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

## 3b. Transport, Authentication, TLS, and Wire Protocol Matrix (`rawgo-pg`)

| Capability | PostgreSQL 18.6 | Wire Fixture Suite | Notes & Security Enforcement |
| :--- | :--- | :--- | :--- |
| **TCP (`127.0.0.1` / host:port)** | Verified | Verified | Bounded `ConnectTimeout` (default `10s`), `ReadTimeout`, `WriteTimeout`, `MaxMessageBytes` (`32 MiB`) |
| **TLS `verify-ca` & `verify-full` (`SSLRequest` `80877103`)** | Verified (TLS 1.3) | Verified | Default `verify-full` when `sslmode=` omitted; `prefer`/`allow` silent TLS downgrade rejected (`KindTLS`); mTLS (`CertFile`+`KeyFile`) supported |
| **`SCRAM-SHA-256` (RFC 5802 / RFC 7677)** | Verified | Verified | Constant-time `hmac.Equal` check on server's final `v=` `ServerSignature`; rejects invalid iteration counts/salts/nonces |
| **`SCRAM-SHA-256-PLUS` (`p=tls-server-end-point`, RFC 5929 §4.1)** | Verified (ECDSA-SHA384) | Verified (RSA-SHA256, ECDSA-SHA384, ECDSA-SHA512, Ed25519) | Selected automatically over `*tls.Conn` when advertised (`channel_binding=prefer` default); enforced strictly when `channel_binding=require` |
| **Cleartext (`R=3`) & MD5 (`R=5`) Password Guards** | N/A | Verified | Refused unless `AllowCleartextPassword` / `AllowLegacyMD5` is explicitly enabled (`KindAuth`); incompatible with `channel_binding=require` |
| **Extended Query (`'P'`, `'B'`, `'D'`, `'E'`, `'C'`, `'H'`, `'S'`) + LRU Cache** | Verified | Verified | Per-connection bounded LRU statement cache (`MaxCachedStatements = 128`, evicting via `'C'` `Close`); automatic invalidation on `0A000`/`26000` |
| **Simple Query (`'Q'`)** | Verified | Verified | Used automatically for zero-arg transaction/savepoint/session/DDL/multi-statement SQL (allowing `ROLLBACK TO SAVEPOINT` in `'E'` state) or `prefer_simple_protocol=true` |
| **Out-of-Band `CancelRequest` (`80877102`)** | Verified (TLS) | Verified (TLS + TCP) | Dials short-lived TLS/TCP socket with `BackendKeyData` (`processID`, `secretKey`), drains `57014` + `ReadyForQuery` (`'Z'`) within `500ms` keeping pooled connection healthy, or poisons (`driver.ErrBadConn`) if unresponsive |
| **Asynchronous `LISTEN` / `NOTIFY` (`*postgres.Listener`)** | Verified | Verified | Real-time idle `NotificationResponse` (`'A'`) delivery via `WaitForNotification` / `Notifications()` + mid-query `'A'` buffering (`DrainNotifications`) with zero leaked goroutines |
| **Streaming `COPY IN` & `COPY OUT` (`postgres.CopyIn` / `CopyOut`)** | Verified | Verified | Chunked `CopyData` (`'d'`) streaming over `*rawsql.DB` / `*sql.DB` / `*sql.Conn`, `CopyFail` (`'f'`) rollback recovery keeping connection healthy, plus pure-Go `PGCOPY` binary `EncodeBinaryCopyRows` / `DecodeBinaryCopyRows` |

## 4. Data Types & Encoding Fidelity (`rawgo-mysql`, `rawgo-pg` Binary/Text OIDs, & `rawsql` Mapper)

| SQL Type | Go Target Type(s) | Exact Behavior & Edge Cases Verified |
| :--- | :--- | :--- |
| `BOOLEAN` / `BOOL` (`OID 16`) / `TINYINT(1)` | `bool`, `int8`..`int64`, `Null[bool]` | Binary `0`/`1` mapped losslessly |
| `SMALLINT` / `INTEGER` / `BIGINT` (`OID 21, 23, 20`) / `OID` (`26`) | `int8`, `int16`, `int32`, `int64`, `int`, `uint32` | Network-byte-order (`rawgo-pg`) & little-endian (`rawgo-mysql`) binary codecs; range-checked (`ErrOverflow`) |
| `BIGINT UNSIGNED` (MySQL/MariaDB) | `uint64` (up to `math.MaxUint64`), `int64` (<= `MaxInt64`) | `18446744073709551615` (`MaxUint64`) round-tripped via unsigned binary flag (`0x8000`) |
| `REAL` / `DOUBLE PRECISION` (`OID 700, 701`) / `FLOAT` / `DOUBLE` | `float32`, `float64` | IEEE-754 4B/8B binary encoding; `NaN`/`±Inf` rejected before wire bind (`ErrNonFiniteFloat`); scanning into `Decimal` rejected |
| `DECIMAL(p, s)` / `NUMERIC` (`OID 1700`) | `rawsql.Decimal`, `string` | Exact base-10000 (`rawgo-pg` binary `ndigits`/`weight`/`sign`/`dscale`) and base-10 (`math/big.Int`) fixed-point (`NUMERIC(38,18)` verified live); PostgreSQL `NUMERIC NaN` (`0xC000`) rejected explicitly; zero `float64` precision loss |
| `UUID` (`OID 2950`) | `postgres.UUID`, `[16]byte`, `string`, `Null[string]` | Native 16-byte binary `UUID` (`formatCode = 1`) <-> canonical 36-char RFC 4122 string and `[16]byte` |
| `VARCHAR` / `TEXT` / `BPCHAR` (`OID 25, 1043, 1042`) | `string`, `Null[string]` | Full UTF-8 fidelity including 4-byte emoji; NUL bytes rejected cleanly on PostgreSQL (`22021`) |
| `BYTEA` (`OID 17`) / `VARBINARY` / `BLOB` | `[]byte` | Raw binary bytes in `formatCode = 1` (and `\x` hex in text mode); mapper defensively copies `[]byte` |
| `JSON` (`OID 114`) / `JSONB` (`OID 3802`) | `rawsql.JSONColumn[T]`, `string`, `[]byte` | Binary `JSONB` version byte `0x01` prefix handled natively alongside typed `JSONColumn[T]` |
| `DATE` (`OID 1082`), `TIMESTAMP` (`1114`), `TIMESTAMPTZ` (`1184`), `DATETIME(6)` | `time.Time`, `Null[time.Time]` | Binary int32 days / int64 microseconds since `2000-01-01 00:00:00 UTC` (including negative pre-2000 epochs) & MySQL binary temporal frames |
| **PostgreSQL 1D Arrays** (`_BOOL` `1000`, `_INT2` `1005`, `_INT4` `1007`, `_TEXT` `1009`, `_INT8` `1016`, `_FLOAT8` `1022`) | `[]T`, `[]*T`, `[]Null[T]`, `postgres.Array[T]` | Native 20-byte binary array header (`ndim`, `flags`, `elemOID`, `dimLen`, `lbound`) + length-prefixed elements including `-1` `NULL` elements, plus `{...}` text array parser |

## 5. Dialect Capabilities & Known Limitations

| Feature | Oracle MySQL 8.4 (`rawsql.MySQL`) | MariaDB 12.3 (`rawsql.MariaDB`) | PostgreSQL 14–18 (`rawsql.Postgres`) | SQLite 3.35+ (`rawsql.SQLite`) |
| :--- | :--- | :--- | :--- | :--- |
| **Identifier Quoting** | `` `ident` `` | `` `ident` `` | `"ident"` | `"ident"` |
| **Wire Placeholders** | `?` (`COM_STMT_PREPARE`) | `?` (`COM_STMT_PREPARE`) | `$1, $2, ...` (`Rebind` lexical scanner) | `?` (ANSI `''` string rules; `Rebind` preserves `??`) |
| **Auto-Increment PK DDL** | `BIGINT AUTO_INCREMENT PRIMARY KEY` | `BIGINT AUTO_INCREMENT PRIMARY KEY` | `BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY` | `INTEGER PRIMARY KEY AUTOINCREMENT` |
| **Upsert (`InsertQuery.OnConflict`)** | `AS _rawgo_new ON DUPLICATE KEY UPDATE col = _rawgo_new.col` | `ON DUPLICATE KEY UPDATE col = VALUES(col)` | **Supported & Verified Live** (`ON CONFLICT (cols) DO UPDATE SET col = EXCLUDED.col`) | **Supported** (`ON CONFLICT (cols) DO UPDATE SET col = EXCLUDED.col` / `DO NOTHING`) |
| **`INSERT/DELETE ... RETURNING`** | **Unsupported** (fails fast with `ErrUnsupportedFeature`; use `LastInsertId()` or follow-up `SELECT`) | **Supported & Verified Live** | **Supported & Verified Live** (plus `UPDATE ... RETURNING`) | **Supported** (`INSERT` / `UPDATE` / `DELETE ... RETURNING`) |
| **Transactional DDL in Migrations** | **No** (server implicitly commits DDL; `Migrator` uses pre-intent `applying` / `failed_uncertain` dirty tracking) | **No** (implicit DDL commit; pre-intent dirty tracking) | **Yes** (except `CONCURRENTLY` / `DisableTransaction: true`) | **Yes** |
| **Migration Concurrency Lock** | Session-pinned `GET_LOCK(name, timeout)` | Session-pinned `GET_LOCK(name, timeout)` | Session-pinned `pg_try_advisory_lock(key)` | Handle-scoped serialization semaphore + SQLite single-writer lock |
| **Savepoints (`WithSavepoint` / `NestedTx`)** | Supported (`SAVEPOINT` / `ROLLBACK TO` / `RELEASE`) | Supported | **Supported & Verified Live** (recovers `'E'`/`25P02` aborted transaction block via Simple Query `ROLLBACK TO SAVEPOINT`) | Supported (`SAVEPOINT` / `ROLLBACK TO SAVEPOINT` / `RELEASE SAVEPOINT`) |
| **Query Cancellation** | Out-of-band TCP/Unix `KILL QUERY <conn_id>` | Out-of-band TCP/Unix `KILL QUERY <conn_id>` | **Verified Live**: Out-of-band TLS/TCP `CancelRequest` (`80877102`) + graceful `ReadyForQuery` drain | Delegated to caller's `database/sql` driver context handling |
| **Pub/Sub & Bulk Streaming** | N/A | N/A | **Verified Live**: `LISTEN` / `NOTIFY` (`*postgres.Listener`) & `COPY IN` / `COPY OUT` (`PGCOPY` binary + CSV/text) | N/A |
| **ORM Batch Preloading (`With` / `WithConstrained`)** | Verified Live (`WHERE fk IN (...)` chunked by `MaxBatchKeys`) | Verified Live (`WHERE fk IN (...)` chunked by `MaxBatchKeys`) | Verified (`$1, $2, ...`) | Verified (`?` placeholders, `"ident"` quoting) |
| **ORM `PerParentLimit(k)` Window Preloading** | Verified Live (`ROW_NUMBER() OVER (PARTITION BY fk ORDER BY ...)`) | Verified Live (`ROW_NUMBER() OVER (PARTITION BY fk ORDER BY ...)`) | Verified | Verified |
| **ORM `WhereHas` / `WhereDoesntHave` / `WithCount`** | Verified Live (`EXISTS` / `NOT EXISTS` / scalar `SELECT COUNT(*)`) | Verified Live | Verified | Verified |
| **ORM Composite Keyset `CursorPaginate`** | Verified Live (`(col > ? OR (col = ? AND pk > ?))`) | Verified Live | Verified | Verified (`LIMIT ? OFFSET ?` & `LIMIT -1 OFFSET ?`) |
| **ORM `Changeset[T]` (`0`, `false`, `""`, `NULL`, `DEFAULT`)** | Verified Live (`TestLiveMySQL84AndMariaDB12_ORMFullWorkflow`) | Verified Live (`TestLiveMySQL84AndMariaDB12_ORMFullWorkflow`) | Verified | Verified |
| **ORM `OnAfterCommit` & Model `AfterCommit*` Observers** | Verified Live (savepoint-aware; skipped on rollback or `ErrUncertainCommit`) | Verified Live | Verified | Verified (`AfterCommitCreate`/`Update`/`Delete`/`Save` via `RegisterAfterCommit` across `*Tx` & `*NestedTx`) |
| **ORM `Explain(ctx)`** | Verified (`EXPLAIN <SELECT>`) | Verified (`EXPLAIN <SELECT>`) | Verified (`EXPLAIN <SELECT>`) | Verified (`EXPLAIN <SELECT>`) |

### Additional Explicit Limitations
- **Multi-Resultset Stored Procedures**: Queries returning multiple sequential result sets are not mapped into heterogeneous struct slices; execute single-resultset queries per call.
- **Multi-Dimensional PostgreSQL Arrays (`ndim > 1`)**: Native binary/text array codecs target 1D arrays (`ndim <= 1`); multi-dimensional (`ndim >= 2`) binary arrays return an explicit protocol error rather than flattening dimensions silently.
- **Distributed / Cross-Database Transactions (XA / 2PC)**: Not implemented or claimed; transactions apply strictly to a single `*rawsql.DB` connection.
- **Wire Frame Caps**: Payloads exceeding `MaxAllowedPacket` (`16 MiB` default, `64 MiB` cap on `rawgo-mysql`) or `MaxMessageBytes` (`32 MiB` default, `256 MiB` cap on `rawgo-pg`) are rejected before allocation to protect process memory.
