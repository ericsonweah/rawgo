# Changelog — `rawgo-sql`

All notable changes to `rawgo.local/primitives/sql` are documented in this file.

## [v0.1.0] — 2026-11-06 (Local Release Candidate)

### Added
- **Core Handle & `database/sql` Interoperability (`package rawsql`)**:
  - Owned (`Open`, `OpenAndVerify`, `db.Conn`, `db.BeginTx`) and borrowed (`FromSQL`, `FromConn`, `FromTx`) handle wrappers reusing standard `database/sql` pooling without duplicate pool state.
  - Bounded pool defaults (`MaxOpenConns=25`, `MaxIdleConns=5`, `ConnMaxLifetime=30m`, `ConnMaxIdleTime=5m`, `AcquireTimeout=5s`) and reference-counted LRU `boundedStmtCache`.
- **Pure-Go MySQL / MariaDB Protocol v10 Wire Driver (`rawgo.local/primitives/sql/mysql`)**:
  - Verified live against Oracle MySQL `8.4.13` and MariaDB `12.3.3` over TCP and Unix domain sockets.
  - TLS (`disable`, `verify-ca`, `verify-full`, mTLS `REQUIRE X509`) with strict anti-downgrade enforcement.
  - `caching_sha2_password` (TLS, fast-auth cache hit, pinned RSA `ServerPubKeyFile`, explicit `AllowPublicKeyRetrieval`) and `mysql_native_password` (`AuthSwitchRequest`).
  - Binary `COM_STMT_PREPARE` / `COM_STMT_EXECUTE` parameter binding, streaming row iteration, `COM_RESET_CONNECTION`, out-of-band `KILL QUERY`, and replay-safe `driver.ErrBadConn` handling.
- **Experimental Pure-Go PostgreSQL v3.0 Extended Query Wire Driver (`rawgo.local/primitives/sql/postgres`)**:
  - Extended Query (`Parse`/`Bind`/`Describe`/`Execute`/`Sync`), `SCRAM-SHA-256`, MD5, TLS `verify-full`, out-of-band `CancelRequest`, and exact `NUMERIC` preservation (protocol-verified; live-server unverified on hosts without `postgres`).
- **Composable Query API & Dialect Capabilities**:
  - Immutable copy-on-write `Select`, `InsertInto`, `Update`, and `DeleteFrom` builders with dialect-quoted validated identifiers, lexical placeholder `Rebind`, `In` empty-slice `1=0` policy, `*Raw` visible trust boundaries, `AllowUnrestricted()` write safety guard, bounded `ExecBatch`, and dialect-accurate `OnConflict` / `RETURNING`.
- **Strict Type-Safe Mapper & Exact `Decimal`**:
  - Arbitrary-precision `Decimal` (`math/big.Int` base-10 fixed-point), `Null[T]`, `JSONColumn[T]`, bounded struct reflection metadata cache (`MaxStructMetaCacheEntries = 1024`), integer overflow checks (`ErrOverflow`), duplicate/unmapped column checks, defensive `[]byte` copying, and `Stream` / `StreamBuilder`.
- **Transactions, Savepoints, Outcome Certainty, & Opt-In Retries**:
  - `WithTx`, `WithTxValue`, `WithSavepoint`, panic rollback + re-panic, `ErrUncertainCommit` / `IsUncertainOutcome` on ambiguous commit races, and opt-in `WithRetryTx` gated on `IdempotentCallbackConfirmed: true`.
- **Safe Schema Evolution & Standalone CLI (`cmd/rawgo-sql`)**:
  - `Migrator` (`LoadMigrationsFS`, `Status`, `Up`, `Down`, `Baseline`, `ResolveDirty`, `RepairChecksum`) with session-pinned `GET_LOCK` / `pg_try_advisory_lock`, SHA-256 checksum drift protection, and non-transactional DDL pre-intent dirty-state tracking.
- **Redacted Diagnostics**:
  - Panic-safe `Observer` / `ObserverFuncs` and automatic `RedactDSN` / `SanitizeText` credential scrubbing.
