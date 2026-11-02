# `rawgo.local/primitives/cache` (`rawgo-cache` & `rawgo-redis`)

Standalone, 100% zero-third-party-dependency **64-Shard Multi-Tier Caching Engine (`rawgo-cache`)** & **Complete Redis Data Structures Engine, Server, and Pooled/Pipelined Client (`rawgo-redis`)** primitive for Go.

## `rawgo-cache` Capabilities (4 Pillars)

### Pillar 1 — 64-Shard Low-Contention Engine, `O(1)` Intrusive Clock-TinyLFU Eviction & `O(1)` Inverted Tag Index
- **64 FNV-1a Shards (`cacheShard`)**: Lock-partitioned concurrency with `0 B/op`, `0 allocs/op` L1 `Get` hits (`~500 ns/op`, `>2M ops/sec`).
- **`O(1)` Intrusive Doubly-Linked Ring + 4-Bit Count-Min TinyLFU Sketch**: Evicts cold tail entries in `O(1)` while granting hot items second-chance promotion; enforces both entry count (`MaxCapacity`) and byte-cost budgets (`MaxBytes`).
- **`O(1)` Inverted Tag Index (`tag -> keys`)**: `InvalidateTag(ctx, tag)` and fluent `c.Tags("incidents", "sev1").Flush(ctx)` execute in `O(K)` (tagged keys only) rather than scanning all entries.

### Pillar 2 — Type-Safe Generics (`TypedCache[T]`), Stale-While-Revalidate (`SWR`) & Laravel-Fluent Operations
- **Compile-Time Generics**: `GetTyped[T]`, `SetTyped[T]`, `RememberTyped[T]`, `RememberTypedSWR[T]`, and namespaced `NewTyped[T](c, prefix)`.
- **Stale-While-Revalidate (`RememberSWR` / `RememberTypedSWR`)**: Serves expired-but-usable entries (`freshTTL` elapsed, within `staleTTL`) immediately in `< 1 µs` while refreshing asynchronously via singleflight (`cache.swr.revalidated`).
- **Fluent Operations**: `RememberForever`, `Add` (`NX`), `Pull` (atomic get-and-delete), `Increment` / `Decrement`, `GetMany` / `SetMany`, `Flush`, and `c.Tags(tags...)`.

### Pillar 3 — Multi-Tier L1 (RAM) + L2 (`rawgo-redis` / `RESPClient`) Read-Through Promotion & Real-Time Pub/Sub Coherence
- **Automatic L2 $\rightarrow$ L1 Promotion**: On an L1 miss, `Get` checks L2 (`WithRedisTier` / `WithRedisEngine` / `WithRESPBackend`) and promotes hits back into L1 RAM with their remaining TTL (`Stats().L2Promotions`).
- **Multi-Node L1 Cache Coherence**: Mutations and invalidations (`Set`, `Delete`, `InvalidatePrefix`, `InvalidateTag`, `Flush`) publish real-time invalidation packets over `rawgo-redis` Pub/Sub (`__rawgo:cache:invalidate`) so peer nodes immediately evict stale L1 copies (`Stats().CoherentEvicts`).

### Pillar 4 — Automatic HTTP Response & `ETag` Caching Middleware (`HTTPMiddleware`)
- Caches `200 OK` `GET`/`HEAD` responses keyed by URI + `Vary` headers, emits `X-RawGo-Cache: HIT | MISS`, computes SHA-256 `ETag` headers, short-circuits `If-None-Match` with `304 Not Modified`, and supports tag-based route invalidation.

---

## `rawgo-redis` Capabilities (4 Pillars)

1. **Pillar 1 — All 6 Core Redis Data Structures + Optional AOF Durability (`RedisEngine`)**: Strings, Hashes, Lists, Sets, Sorted Sets (`ZSET`), and Streams + `SCAN` cursor iteration and `RewriteAOF` compaction.
2. **Pillar 2 — Atomic Transactions (`MULTI`/`EXEC`/`WATCH`), Distributed Locks & Rate Limiter**: `Watch`/`RedisTx` (`ErrWatchConflict`), `AcquireLock`/`RefreshLock`/`ReleaseLock` (`ErrLockNotHeld`), and ZSET-backed sliding-window `AllowRateLimit`.
3. **Pillar 3 — Real-Time Pub/Sub**: `Subscribe`, `PSubscribe` (glob patterns), and `Publish`.
4. **Pillar 4 — TCP RESP Server & Pooled/Pipelined Client**: `NewRedisServer`, `NewRedisClient`, `NewEmbeddedRedisClient`, `Pipeline()`, and `Tx()`.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
