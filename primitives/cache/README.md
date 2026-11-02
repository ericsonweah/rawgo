# `rawgo.local/primitives/cache` (`rawgo-redis`)

Standalone, 100% zero-third-party-dependency Cache & full **Redis Data Structures Engine, Server, and Pooled/Pipelined Client (`rawgo-redis`)** primitive for Go.

## Capabilities

### Core L1/L2 Cache (`Cache`)
- **TTL Expiration & Capacity Eviction**: Per-entry TTLs and bounded entry counts.
- **Selective Invalidation**: `Delete`, `InvalidatePrefix`, and `InvalidateTag`.
- **Stampede-Coalesced `Remember`**: Coalesces concurrent misses for the same key into a single loader execution while ensuring failed loader calls are never cached.

### Pillar 1 — All 6 Core Redis Data Structures + Optional AOF Durability (`RedisEngine`)
- **Strings & Atomic Counters**: `GET`, `GETDEL`, `SET` (`NX`, `XX`, `EX`, `PX`, `KEEPTTL`, `GET`), `MGET`, `MSET`, `APPEND`, `INCR`, `DECR`, `INCRBY`, `DECRBY`.
- **Hashes**: `HSET`, `HMSET`, `HGET`, `HMGET`, `HGETALL`, `HDEL`, `HEXISTS`, `HINCRBY`, `HLEN`, `HKEYS`, `HVALS`.
- **Lists / Deques**: `LPUSH`, `RPUSH`, `LPOP`, `RPOP`, `LLEN`, `LINDEX`, `LRANGE` (including negative slice offsets).
- **Sets**: `SADD`, `SREM`, `SISMEMBER`, `SCARD`, `SMEMBERS`, `SINTER`, `SUNION`, `SDIFF`.
- **Sorted Sets (`ZSET`)**: `ZADD` (`NX`/`XX`), `ZINCRBY`, `ZREM`, `ZSCORE`, `ZCARD`, `ZRANK`, `ZREVRANK`, `ZRANGE`/`ZREVRANGE` (`WITHSCORES`), `ZRANGEBYSCORE`, `ZCOUNT`.
- **Redis Streams**: `XADD` (auto `<ms>-<seq>` `*` IDs or explicit IDs), `XLEN`, `XRANGE`.
- **Keyspace & Cursor Iteration**: `PING`, `ECHO`, `INFO`, `DBSIZE`, `FLUSHDB`, `FLUSHALL`, `TYPE`, `EXISTS`, `DEL`, `UNLINK`, `EXPIRE`, `PEXPIRE`, `TTL`, `PTTL`, `PERSIST`, `RENAME`, `KEYS`, `SCAN` (`MATCH`, `COUNT`), `SELECT`.
- **Append-Only File (`AOF`) Persistence & Compaction**: Crash-safe command logging (`RedisOptions.AOFPath`) and online compaction (`RewriteAOF` / `BGREWRITEAOF`).

### Pillar 2 — Atomic Transactions (`MULTI`/`EXEC`/`WATCH`), Distributed Locks & Sliding-Window Rate Limiter
- **Optimistic Transactions**: `engine.Watch(keys...).Queue(...).Exec(ctx)` and wire-protocol `WATCH`/`UNWATCH`/`MULTI`/`EXEC`/`DISCARD`, aborting with `ErrWatchConflict` if any watched key changes before `EXEC`.
- **Distributed Locks**: `AcquireLock` (`SET key token NX PX ttl`), `RefreshLock`, and atomic Compare-And-Delete `ReleaseLock` (returning `ErrLockNotHeld` on token mismatch).
- **Sliding-Window Rate Limiter**: Atomic ZSET-backed `AllowRateLimit(ctx, key, limit, window)` returning `RateLimitResult{Allowed, Remaining, TotalInWindow, ResetAfter}`.

### Pillar 3 — Real-Time Pub/Sub (`PUBLISH` / `SUBSCRIBE` / `PSUBSCRIBE`)
- Exact channel (`Subscribe`) and glob-pattern (`PSubscribe`, e.g. `"incidents:*"`) real-time fanout (`Publish`).

### Pillar 4 — TCP RESP Wire-Protocol Server & Pooled/Pipelined Client (`RedisServer`, `RedisClient`, `RedisPipeline`)
- **`RedisServer`**: Exposes any `*RedisEngine` over TCP speaking the standard Redis RESP wire protocol (`AUTH`, `SELECT`, `WATCH`/`MULTI`/`EXEC`/`DISCARD`, inline & multibulk commands).
- **`RedisClient` & `RedisPipeline`**: Connection-pooled TCP client (`NewRedisClient`) and zero-copy in-process client (`NewEmbeddedRedisClient`) with `Pipeline()` batching multiple commands into a single network round-trip and `Tx()` executing `WATCH` + `MULTI`/`EXEC` transactions over a pinned connection.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
