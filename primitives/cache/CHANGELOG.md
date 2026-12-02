# Changelog — `rawgo-cache`

## `v0.4.0` (2026-12-02)

### Added
- RFC 5861 HTTP caching: zero-alloc `ParseCacheControl`, `ExtractSurrogateTags`, `If-Modified-Since` 304 handling, `stale-if-error` 5xx fallback, pooled HTTP recorders, and `FileBackend` torn-tail recovery and inspection.
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-cache`, `RunCLI`: `self-test`, `inspect-file`, `bench`) and `doc.go`.

### Changed
- `SingleflightGroup.Do` runs the loader inline on the leader goroutine when `ctx.Done() == nil`, avoiding a goroutine and two context allocations per uncancelled miss.
- L1-only caches skip `tierMu.RLock()` on every miss via an `atomic.Bool` L2-tier flag.
- `FlushWriteBehind` reuses one timer instead of allocating `time.After` per poll.

## v0.2.0 (Local Publication Candidate)

### Added
- **Configurable Eviction Policies**: `PolicyClockTinyLFU` (with `RejectColdAdmissions` scan-resistance), `PolicyLRU`, `PolicyLFU`, `PolicyFIFO`, and `PolicyRandom`, plus `MaxEntryBytes`, `MaxKeyBytes`, and lock-detached `OnEvict` callbacks (`EvictReason`).
- **Single-Lock Atomic Conditional Operations**: `Replace` (`XX`), `CompareAndSwap` (monotonic `Version`), `CompareAndSwapValue`, `IncrementWithTTL`, `GetWithMeta`, `Has`, `TTL`, `Touch`, `DeleteMany`, `DeleteExpired`, and bounded concurrent `Warm`.
- **Advanced Stampede & Expiration Controls**: `NegativeTTL` (`ErrNotFound` caching), `TTLJitterRatio` (avalanche prevention), `RefreshAheadRatio` (proactive background refresh), `DefaultLoader` (read-through `Get`), and optional `CleanupInterval` active expiration sweep.
- **Persistent Disk L2 & Snapshots**: `FileBackend` (`NewFileBackend`, CRC32-IEEE record framing, atomic `Compact()`) and `SaveSnapshot` / `LoadSnapshot`.
- **Codecs, Compression & Authenticated Encryption**: `Codec` (`JSONCodec`, `GobCodec`), pooled Gzip compression (`CompressThresholdBytes`, `MaxDecompressedBytes` zip-bomb guard), key-bound AES-128/192/256-GCM encryption (`EncryptionKey`), `NewChecked`, and `ZeroizeBytes`.
- **Write-Behind & Operational Resilience**: `WriteModeBehind` (`WriteBehindBufferSize`, `WriteBehindWorkers`, `WriteBehindOverflow`, `FlushWriteBehind`), `FailOpenL2`, `CheckHealth`, and `HealthCheck`.
- **Hierarchical Namespaces**: `c.Namespace(prefix)` and `ns.Sub(sub)` with prefix-isolated `Flush`.

### Fixed & Optimized
- Eliminated TOCTOU races in `Add`, `Increment`, and `Pull` by executing each under a single shard lock.
- Eliminated nested lock hazard (`sh.mu` -> `tagMu`) and partitioned the inverted tag index into 32 `tagShard`s.
- Replaced global `flightMu` and per-waiter goroutine spawns with 64 `flightShard`s, `done` channel broadcast (`0` waiter goroutines), and `context.WithoutCancel` leader contexts so a cancelled caller never aborts healthy peers.
- Hardened `HTTPMiddleware` against Web Cache Deception (`Authorization`, `Cookie`, `Set-Cookie`, `Cache-Control: private|no-store`, `MaxBodyBytes` streaming spillover, RFC 9110 weak/multi-ETag `If-None-Match`, and concurrent GET miss coalescing).
- Upgraded `RESPClient` with a 16-connection idle socket pool (`8.9x` faster, `393x` less memory per call), `PTTL`, `Close()`, and a `64 MiB` bulk frame cap.

## v0.1.0

- Initial 64-shard L1 cache, `TypedCache[T]`, `RememberSWR`, `TaggedCache`, `HTTPMiddleware`, `RESPClient`, and embedded `RedisEngine`.
