# Changelog — `rawgo-sql`

All notable changes to `github.com/ericsonweah/rawgo/primitives/sql` are documented in this file.

## [v0.4.0] — 2026-11-16 (PostgreSQL v3 Pipeline Mode, `pgoutput` v1/v2 CDC Codec & Causal Replica Router)

### Added
- **PostgreSQL 14+ Wire Protocol v3 Extended-Query Pipeline Mode (`postgres/pipeline_and_pgoutput.go`)**:
  - Added `*Pipeline`, `PipelineResult`, `PipelineOp`, `DialPipeline`, `DialPipelineConfig`, `NewPipeline` (for `Conn.Raw`), `WithPipeline`, `ExecutePipeline`, `ExecutePipelineOps`, and `FirstPipelineError`.
  - Queues `K` Extended-Query operations (`QueueExec`, `QueueQuery`, optional `QueueFlush`) onto a buffered writer (reusing cached prepared statements and binary `formatCode = 1` codecs) with a single terminal `Sync` (`'S'`) round-trip, draining FIFO results up to `ReadyForQuery` (`'Z'`) and implementing PostgreSQL pipeline-abort (`ErrPipelineAborted`) recovery without polluting cached statement state.
- **PostgreSQL Logical Replication `pgoutput` v1/v2 Binary Stream Codec (`postgres/pipeline_and_pgoutput.go`)**:
  - Added pure-Go encoders and decoders for `PGOutputBegin` (`'B'`), `PGOutputRelation` (`'R'`), `PGOutputInsert` (`'I'`), `PGOutputUpdate` (`'U'` with optional `'K'`/`'O'` old tuple + `'N'` new tuple), `PGOutputDelete` (`'D'`), `PGOutputTruncate` (`'T'`), `PGOutputCommit` (`'C'`), v2 streamed-transaction frames (`'S'`, `'E'`, `'c'`, `'A'`), `TupleData` (`'n'`, `'u'`, `'t'`, `'b'`), `XLogDataFrame` (`'w'`), `StandbyStatusUpdate` (`'r'`), `PrimaryKeepaliveMessage` (`'k'`), and `FormatLSN` / `ParseLSN`.
  - Added stateful `PGOutputStreamDecoder` maintaining a bounded LRU `RelationID -> PGOutputRelation` schema map (`DecodedChangeEvent`).
- **Causal Read-Your-Writes Primary/Replica Router (`replica_router_and_causal.go`)**:
  - Added `*ReplicaRouter` implementing `Executor` and `TxStarter` (`NewReplicaRouter`, `WithForcePrimary`, `WithCausalToken`, `AdvancePrimaryToken`, `AdvancePrimaryTokenTo`, `LastPrimaryWriteToken`, `UpdateReplicaToken`, `Snapshot`).
  - Enforces Primary routing for `Exec`, `BeginTx`, `WithForcePrimary`, locking `SELECT ... FOR UPDATE`/`FOR SHARE`, and write CTEs; enforces causal `AppliedToken >= tok` Read-Your-Writes fencing with automatic Primary fallback (`FallbackToPrimaryCount`), smooth WRR + lowest weighted in-flight selection, and per-replica circuit breakers (`FailureThreshold`, `Cooldown`, `FallbackOnReplicaError`).

## [v0.2.0] — 2026-11-12 (PostgreSQL v3 Graduation & Parity Release)

### Added & Graduated
- **Graduated Production PostgreSQL v3.0 Wire Driver (`github.com/ericsonweah/rawgo/primitives/sql/postgres`)**:
  - Verified live end-to-end against `PostgreSQL 18.6` (`TestLivePostgres18EndToEndGraduationSuite`, `TestLivePostgresIntegration`, and `examples/sql-showcase` `-dialect postgres`), graduating `rawsql.Postgres` (`LiveServerVerified: true`) to full parity alongside MySQL 8.4 and MariaDB 12.3.
  - **`SCRAM-SHA-256` & `SCRAM-SHA-256-PLUS` Channel Binding (`scram.go`)**: Full RFC 5802 / RFC 7677 SASL exchange plus `p=tls-server-end-point` channel binding (RFC 5929 §4.1 across RSA/ECDSA SHA-256, SHA-384, SHA-512, and Ed25519 X.509 certificates), `ChannelBindingPrefer`/`Require`/`Disable`, constant-time `hmac.Equal` `ServerSignature` verification, and redacted DSN/error hygiene (`Config.RedactedDSN()`, `Config.Redacted()`).
  - **Extended Query Binary Wire Codec & LRU Statement Cache (`codec.go`, `postgres.go`)**: Native network-byte-order `formatCode = 1` parameter encoding and column decoding for `BOOL` (`16`), `BYTEA` (`17`), `INT8` (`20`), `INT2` (`21`), `INT4` (`23`), `TEXT`/`VARCHAR`/`BPCHAR` (`25`/`1043`/`1042`), `OID` (`26`), `FLOAT4` (`700`), `FLOAT8` (`701`), `DATE` (`1082`), `TIMESTAMP`/`TIMESTAMPTZ` (`1114`/`1184`), exact base-10000 `NUMERIC` (`1700` <-> `rawsql.Decimal` without `float64` loss), `UUID` (`2950`, `postgres.UUID`), `JSON` (`114`), `JSONB` (`3802`), and 1D arrays (`_BOOL` `1000`, `_INT2` `1005`, `_INT4` `1007`, `_TEXT` `1009`, `_INT8` `1016`, `_FLOAT8` `1022` with `-1` `NULL` support), plus per-connection LRU statement cache (`MaxCachedStatements = 128`, evicting via `'C'` `Close`).
  - **TLS/TCP Out-of-Band `CancelRequest` (`80877102`) & Savepoint Parity**: Graceful `57014` + `ReadyForQuery` (`'Z'`) drain on `QueryContext`, `ExecContext`, `Rows.Next`, `BeginTx`, `CopyIn`, and `CopyOut` preserving pooled connection health, plus Simple Query `SAVEPOINT` / `ROLLBACK TO SAVEPOINT` recovery from PostgreSQL `'E'` (`25P02`) aborted transaction state.
  - **Asynchronous `LISTEN` / `NOTIFY` Pub/Sub (`notify.go`)**: Exported `Notification` and `*Listener` (`DialListener`, `NewListenerFromConfig`, `Listen`, `Unlisten`, `UnlistenAll`, `Notify`, `WaitForNotification`, `Notifications`, `Ping`, `Close`) plus `DrainNotifications` for mid-query `'A'` frames with zero leaked goroutines.
  - **Streaming `COPY IN` & `COPY OUT` + Binary `PGCOPY` (`copy.go`)**: Exported `CopyIn`, `CopyOut` (supporting `*rawsql.DB`, `*rawsql.Conn`, `*sql.DB`, `*sql.Conn`, `driver.Conn` with `CopyFail` `'f'` rollback recovery), and pure-Go `EncodeBinaryCopyRows` / `DecodeBinaryCopyRows`.
  - **Mapper Enhancements (`mapper.go`, `errors.go`)**: Native scanning of `[16]byte` (`postgres.UUID`), 1D PostgreSQL arrays into Go slices (`[]T`, `[]*T`, `[]Null[T]`), and complete PostgreSQL SQLSTATE error classification parity (`23505`, `23503`, `40001`, `40P01`, `55P03`, `57014`, `08*`, `57P*`, `0A*`).

## [v0.1.0] — 2026-11-06 (Local Release Candidate)

### Added
- **Core Handle & `database/sql` Interoperability (`package rawsql`)**:
  - Owned (`Open`, `OpenAndVerify`, `db.Conn`, `db.BeginTx`) and borrowed (`FromSQL`, `FromConn`, `FromTx`) handle wrappers reusing standard `database/sql` pooling without duplicate pool state.
  - Bounded pool defaults (`MaxOpenConns=25`, `MaxIdleConns=5`, `ConnMaxLifetime=30m`, `ConnMaxIdleTime=5m`, `AcquireTimeout=5s`) and reference-counted LRU `boundedStmtCache`.
- **Pure-Go MySQL / MariaDB Protocol v10 Wire Driver (`github.com/ericsonweah/rawgo/primitives/sql/mysql`)**:
  - Verified live against Oracle MySQL `8.4.13` and MariaDB `12.3.3` over TCP and Unix domain sockets.
  - TLS (`disable`, `verify-ca`, `verify-full`, mTLS `REQUIRE X509`) with strict anti-downgrade enforcement.
  - `caching_sha2_password` (TLS, fast-auth cache hit, pinned RSA `ServerPubKeyFile`, explicit `AllowPublicKeyRetrieval`) and `mysql_native_password` (`AuthSwitchRequest`).
  - Binary `COM_STMT_PREPARE` / `COM_STMT_EXECUTE` parameter binding, streaming row iteration, `COM_RESET_CONNECTION`, out-of-band `KILL QUERY`, and replay-safe `driver.ErrBadConn` handling.
- **Experimental Pure-Go PostgreSQL v3.0 Extended Query Wire Driver (`github.com/ericsonweah/rawgo/primitives/sql/postgres`)**:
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
