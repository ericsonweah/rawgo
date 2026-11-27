# Changelog (`rawgo-rawmongo`)

## `v0.1.0` — Initial Release Candidate (2026-11-03)

### Added
- **Self-Contained BSON 1.1 & Extended JSON v2 Engine**:
  - Full support for all 21 BSON 1.1 element types, `ObjectID`, IEEE 754-2008 `Decimal128` (`BID`), `UUID` (`0x04`), `DateTime`, `Timestamp`, `Regex`, `Binary`, `MinKey`, `MaxKey`, `D`, `M`, `A`, and zero-copy `Raw` / `RawValue`.
  - Canonical and Relaxed Extended JSON v2 marshaling and parsing (`MarshalExtJSON`, `UnmarshalExtJSON`, `Raw.ToExtJSON`).
  - Streaming `.bson` `Encoder` and `Decoder` with configurable security `Limits`.
- **Native MongoDB Wire Protocol, URI, Auth, Pool & SDAM Topology**:
  - `OP_MSG` (`2013` kind `0` body & kind `1` document sequences, CRC-32C checksums), `OP_COMPRESSED` (`2012` zlib), and legacy `OP_QUERY` (`2004`) handshake fallback.
  - `mongodb://` and `mongodb+srv://` URI parser, validator, password redaction, and DNS SRV/TXT discovery (`SRVResolver`).
  - `SCRAM-SHA-256`, `SCRAM-SHA-1`, `MONGODB-X509`, and `PLAIN` authentication with speculative handshake auth and TLS 1.2+ support.
  - Per-server connection pool (`MaxPoolSize`, `MinPoolSize`, `MaxConnecting`, `MaxIdleTime`, `WaitQueueTimeout`, generation-based `ClearPool`) and SDAM server selection (`Primary`, `PrimaryPreferred`, `Secondary`, `SecondaryPreferred`, `Nearest`, tag sets, max staleness).
- **Sessions, Causal Consistency, Retryable Operations & Multi-Document ACID Transactions**:
  - Logical session pool (`lsid`), `$clusterTime` tracking, causal consistency `afterClusterTime`, retryable reads/writes (`txnNumber`), and `WithTransaction` automatic retry on `TransientTransactionError` and `UnknownTransactionCommitResult`.
- **CRUD, BulkWrite, Aggregation, Indexing, Migrations & Change Streams**:
  - Full collection CRUD, atomic `FindOneAndUpdate`/`Replace`/`Delete`, ordered & unordered `BulkWrite`, fluent `PipelineBuilder`, `Watch` (`ChangeStream` with automatic resume), `IndexView.Reconcile`, `$jsonSchema` builder, and lock-protected checksum-verified `Migrator`.
- **Generic ORM & Persistence System**:
  - `Model[T]`, `Repository[T]`, `ModelQuery[T]`, `FilterBuilder` (`WhereSafeEq` NoSQL injection protection), `UpdateBuilder`, `Scope[T]`, `Paginate`, `CursorPaginate`, `Chunk`, lifecycle hooks, `ModelObserver[T]`, `TrackModel[T]` dirty-field tracking, and `HasOne`/`HasMany`/`BelongsTo`/`ManyToMany` relationships (`With` batch preloading & `WithLookup` server-side `$lookup`).
- **In-Process Protocol Fixture (`MiniMongoServer`) & Live `mongod v7.0.34` Integration Suite**:
  - `StartMiniMongo()` wire-protocol server for deterministic offline tests and fault injection, plus `TestLiveMongoServerIntegration` verified against live `mongod v7.0.34`.
