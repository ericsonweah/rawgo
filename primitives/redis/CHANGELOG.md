# Changelog — `rawgo-redis` (`github.com/ericsonweah/rawgo/primitives/redis`)

All notable changes to `rawgo-redis` follow Semantic Versioning (`MAJOR.MINOR.PATCH`).

## [v0.1.0] — Initial Release Candidate (Local Pre-Publication)

### Added
- **RESP2 & RESP3 Wire Protocol (`proto.go`)**:
  - Full RESP2 and RESP3 parser (`Reader.ReadReply`, `ReadFrame`, `ReadCommand`, `ReadBulkTo`) supporting simple strings, bulk strings, verbatim strings, integers, booleans, doubles, big numbers, nulls, arrays, maps, sets, attributes, and out-of-band push frames.
  - Zero-allocation command serializer (`Writer.WriteCommand`, `WriteStringsCommand`, `WriteBulkReader`) with separated header and scalar scratch buffers (`0 B/op`, `0 allocs/op`).
  - Hostile-frame memory and recursion guards (`ProtoLimits`: `MaxLineBytes`, `MaxBulkBytes`, `MaxCollectionLen`, `MaxNestingDepth`).
  - `ParseURL` (`redis://`, `rediss://`, `unix://`), `RedactedURL`, `RedactCommandArgs`, and `Options.String()` / `GoString()` secret masking.
- **Bounded Connection Pool & Lifecycle (`pool.go`, `conncheck_unix.go`, `conncheck_other.go`)**:
  - Permit-bounded LIFO connection pool (`MaxConns`, `MinIdleConns`, `MaxIdleConns`, `MaxConnLifetime`, `MaxConnIdleTime`, `HealthCheckInterval`, `PoolTimeout`).
  - Non-blocking `MSG_PEEK|MSG_DONTWAIT` dead-idle-socket eviction on Unix before reusing pooled connections, with portable non-Unix build fallback.
  - Immediate `context.AfterFunc` deadline interruption and socket taint/close on caller context cancellation.
  - TLS 1.2+ secure defaults, Redis 6+ ACL `Username`/`Password`, `HELLO 3` negotiation with automatic RESP2 fallback, and live `CredentialsProvider` rotation.
  - Lock-free atomic `Metrics` with a 16-bucket latency histogram (`p50`, `p95`, `p99`), `Hook` interceptors, and structured `ObserverFunc` events.
- **Core Client, Streaming, Pipelines, Transactions & Scripts (`client.go`, `commands.go`)**:
  - Conservative idempotency retry policy distinguishing pre-write dial/handshake drops from post-write ambiguous mutations (`*AmbiguousOutcomeError` vs `RetryReadOnlyCommands` / `DoIdempotent`).
  - `SetReader` (`io.Reader`) and `GetWriter` (`io.Writer`) chunked wire streaming for large binary payloads.
  - `Pipeline` batching, `PinnedConn` stateful session affinity, `WatchTx` / `RunTxWithRetry` optimistic transactions (`WATCH`/`MULTI`/`EXEC`), and SHA-1 cached `Script` (`EVALSHA` -> `NOSCRIPT` -> `EVAL`).
  - Comprehensive typed `Commands` across Strings, Keys/`ScanIterator`, Hashes, Lists/`BLPop`, Sets, Sorted Sets (`ZAdd`, `ZRangeWithScores` RESP2 & RESP3), Bitmaps, HyperLogLog, Geospatial (`GEOSEARCH`), Lua, and Redis 7+ Functions (`FUNCTION LOAD`, `FCALL`, `FCALL_RO`).
- **Real-Time Pub/Sub (`pubsub.go`)**:
  - Dedicated-connection `PubSub` supporting `Subscribe`, `PSubscribe`, and Redis 7+ `SSubscribe`, RESP2 & RESP3 push framing, auto-reconnect + resubscription, and configurable `BackpressurePolicy` (`BackpressureBlock`, `BackpressureDropNewest`, `BackpressureDisconnect`).
- **Redis Streams & Consumer Groups (`streams.go`)**:
  - `XAdd` (`MAXLEN`/`MINID`), `XRange`, `XRevRange`, `XRead`, `XGroupCreateMkStream`, `XReadGroup`, `XAck`, `XPending`, `XPendingExt`, `XClaim`, `XAutoClaim` (RESP2 & RESP3), `XInfoGroups`, `XTrimMaxLen`, `XDel`, and `StreamWorker` with Pending Entries List (PEL) recovery.
- **Distributed Coordination (`coordination.go`)**:
  - 128-bit random token `Lock` with atomic Lua unlock (`DEL`) and lease extension (`PEXPIRE`), server-`TIME` Lua sliding-window (`AllowSlidingWindow`) and token-bucket (`AllowTokenBucket`) rate limiters, `CompareAndSwap`, `DeleteIfEquals`, singleflight `RememberBytes`, `ScanDeletePrefix`, and `Namespace`.
- **Sentinel HA & 16384-Slot Redis Cluster (`sentinel.go`, `cluster.go`)**:
  - `SentinelClient` with `SENTINEL get-master-addr-by-name`, `ROLE` primary split-brain verification, replica read routing, and `+switch-master` Pub/Sub failover invalidation.
  - `ClusterClient` with XMODEM CRC16 + `{hashtag}` slot calculation, lock-free `atomic.Pointer` 16384-slot topology table, `-MOVED` refresh, `-ASK` + `ASKING` redirection, `READONLY` replica support, cross-slot detection, `ClusterPipeline` per-node batching, `{hashtag}` `WatchTx`, `MGetSharded`, and `DelSharded`.
- **Deterministic Offline Testing (`miniserver.go`, `miniserver_data.go`)**:
  - In-process TCP/TLS RESP2/RESP3 wire server supporting offline unit, race, fuzz, and benchmark verification without external packages.


## `v0.2.0` (2026-11-16)

### Added
- `XAutoClaimResult` (`COUNT`, `JUSTID`, deleted-PEL cursor) and `SweepStreamDeadLetters` (`tracking_and_dlq.go`).
- `CompareAndSwapTx` & `CompareAndDeleteTx`: Lua-free optimistic `WATCH`/`MULTI`/`EXEC` compare-and-swap and compare-and-delete (`233.9 µs/op` loopback).
- `ClientTrackingCache`: RESP3 Push-invalidated L1 cache (`170.0 ns/op`, `0 B/op`, `0 allocs/op`).

## `v0.3.0` (2026-12-02)

### Added
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-redis`, `RunCLI`) with `self-test [--json]` against an in-process loopback `MiniServer`, and `doc.go`.
- Per-key singleflight miss coalescing in `ClientTrackingCache` with invalidation-epoch protection.

### Changed
- `Reader.readFrame` shares one immutable backing allocation between `Value.Bytes` and `Value.Str` for bulk replies (`BenchmarkReadReplyRESP3`: `128 -> 64 B/op`, `2 -> 1 allocs/op`).
- `Writer.WriteValue` writes prefix, sanitized line and CRLF directly instead of concatenating heap strings; interned `OK`/`PONG`/`QUEUED`.
- `Pipeline` uses an inline 16-slot result slab (`BenchmarkPipeline50Commands`: `259 -> 208 allocs/op`).
- `MiniServer` reuses one persistent AOF writer instead of allocating a 4 KiB writer per mutation.
- Renamed `v020_xautoclaim_cas_and_tracking*.go` -> `tracking_and_dlq*.go` and `v030_snapshot_and_auth_rotation*.go` -> `snapshot_and_auth*.go`.
