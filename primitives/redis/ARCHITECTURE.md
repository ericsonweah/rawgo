# RawGo Redis (`rawgo-redis`) — Architecture & Engineering Tradeoffs

`rawgo-redis` (`github.com/ericsonweah/rawgo/primitives/redis`) is a standalone, zero-third-party-dependency Go primitive providing wire-native RESP2 and RESP3 client networking, connection pooling, Pipelines, `WATCH`/`MULTI`/`EXEC` transactions, Lua/Function evaluation, dedicated-socket Pub/Sub, Redis Streams & Consumer Groups, distributed coordination, Redis Sentinel failover, and 16384-slot Redis Cluster routing.

It imports **only the Go standard library** (`go 1.27`), opens **zero background sockets or goroutines on package import or client construction**, and builds/tests in complete isolation (`GOWORK=off GOPROXY=off CGO_ENABLED=0`).

---

## 1. Layered Package Design

All files live in a single cohesive, flat `package redis` (matching Go standard-library ergonomics like `net/http` and `database/sql`) while maintaining strict internal separation of concerns:

| Layer | Source Files | Responsibility |
|---|---|---|
| **Wire Framing & Value Model** | [`proto.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/proto.go) | RESP2 + full RESP3 parser (`Reader`) & zero-alloc serializer (`Writer`), bounded `ProtoLimits`, `Value` tagged union, `RedisError`, `AmbiguousOutcomeError`, URL parser, credential redaction |
| **Connection Pool & Telemetry** | [`pool.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/pool.go), [`conncheck_unix.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/conncheck_unix.go), [`conncheck_other.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/conncheck_other.go) | Permit-bounded LIFO connection pool, `HELLO 3`/`AUTH`/`SELECT` handshake, TLS 1.2+, `CredentialsProvider`, `MSG_PEEK` dead-socket check, `context.AfterFunc` cancellation interrupt, lock-free `Metrics` + 16-bucket latency histogram |
| **Core Execution, Streaming, Pipelines & Tx** | [`client.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/client.go) | `Client`, `Executor` interface, idempotency-aware retry classifier, `SetReader`/`GetWriter` `io.Reader`/`io.Writer` streaming, `Pipeline`, `PinnedConn`, `Tx` (`WATCH`/`MULTI`/`EXEC`), `Script` (`EVALSHA` -> `NOSCRIPT` -> `EVAL`) |
| **Typed Data-Structure Commands** | [`commands.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/commands.go) | `Commands` value struct embedded across `Client`, `SentinelClient`, `ClusterClient`, and `PinnedConn` covering Strings, Keys/`SCAN`, Hashes, Lists, Sets, ZSets, Bitmaps, HyperLogLog, Geo, Lua, and Redis 7+ Functions |
| **Real-Time Pub/Sub** | [`pubsub.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/pubsub.go) | Dedicated connection ownership, classic/pattern/sharded subscriptions, RESP2 array + RESP3 `>` push framing, bounded subscriber channels, explicit `BackpressurePolicy`, auto-reconnect + resubscribe |
| **Streams & Consumer Groups** | [`streams.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/streams.go) | `XADD` (`MAXLEN`/`MINID`), `XRANGE`/`XREVRANGE`, `XREAD`, `XGROUP`, `XREADGROUP`, `XACK`, `XPENDING`, `XCLAIM`, `XAUTOCLAIM` (RESP2 & RESP3), `StreamWorker` at-least-once consumer loop |
| **Distributed Coordination** | [`coordination.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/coordination.go) | 128-bit random token `Lock` with atomic Lua release/extend, server-`TIME` Lua sliding-window & token-bucket rate limiters, `CompareAndSwap`, singleflight `RememberBytes`, `Namespace` |
| **High-Availability Topologies** | [`sentinel.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/sentinel.go), [`cluster.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/cluster.go) | `SentinelClient` (`SENTINEL get-master-addr-by-name`, `ROLE` verification, `+switch-master` watcher); `ClusterClient` (XMODEM CRC16 + `{hashtag}`, lock-free `atomic.Pointer[clusterState]` 16384-slot table, `MOVED`, `ASK`+`ASKING`, `ClusterPipeline`, `{hashtag}` `Tx`) |
| **Deterministic Offline Server** | [`miniserver.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/miniserver.go), [`miniserver_data.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/miniserver_data.go) | Wire-level TCP/TLS RESP2/RESP3 server for hermetic unit, race, hostile-frame, and benchmark testing when external `redis-server` is unavailable |

---

## 2. Key Architectural Decisions & Tradeoffs

### 2.1 Single-Struct `Value` Tagged Union vs Interface Boxing per Reply
- **Decision**: Wire replies decode into a value-typed `Value` struct (`Kind`, `Int`, `Float`, `Bool`, `Str []byte`, `Array []Value`, `Map []KeyValue`) rather than `any` (`interface{}`) boxing for scalars.
- **Why**: Integer, boolean, double, and null replies require **zero heap allocations**; bulk strings allocate a single exact-sized `[]byte` slice bounded by `ProtoLimits.MaxBulkBytes`.
- **Tradeoff**: `Value` is slightly wider on the stack than a 16-byte interface header, which pays off substantially by eliminating per-scalar heap escapes under concurrent load (`193.8 ns/op`, `3 allocs/op` for nested RESP3 replies).

### 2.2 Separated Scratch Buffers in Zero-Allocation `Writer`
- **Decision**: `Writer` maintains two stack/struct-inline arrays (`hdrScratch [32]byte` for `*\r\n` / `$\r\n` prefixes and `scratch [64]byte` for `strconv.AppendInt` / `strconv.AppendFloat` scalar argument formatting) on top of `bufio.Writer`.
- **Why**: Formatting numeric arguments directly into `scratch` while `writeHeader` formats length headers into `hdrScratch` avoids buffer aliasing and achieves **`0 B/op, 0 allocs/op`** (`166 ns/op`) for both `WriteStringsCommand` and `WriteCommand` with mixed typed arguments.

### 2.3 Bounded LIFO Pool + Non-Blocking `MSG_PEEK` Stale-Peer Check + `context.AfterFunc`
- **Decision**:
  1. Concurrency is bounded by a buffered permit channel (`sem chan struct{}` of capacity `MaxConns`), while idle connections are stored in a LIFO slice (`idle []*pooledConn`).
  2. Before reusing an idle connection that sat unused for >1ms, Unix builds execute a non-blocking `syscall.Recvfrom(fd, buf[:1], MSG_PEEK|MSG_DONTWAIT)` (`conncheck_unix.go`).
  3. In-flight commands attach `context.AfterFunc(ctx, ...)` to immediately set a past deadline on the underlying `net.Conn` if the caller cancels `ctx`, tainting and closing that socket rather than blocking until socket read timeout or leaking mismatched replies to the next borrower.
- **Tradeoffs**:
  - **LIFO vs FIFO**: LIFO keeps hot connections warm in OS/TLS caches while allowing cold tail connections to age out via `MaxConnIdleTime` reaper.
  - **`MSG_PEEK` check**: Costs ~1 syscall only when reusing non-hot idle sockets on Unix, preventing false `AmbiguousOutcomeError` failures when Redis closes idle connections (`timeout` config or server restart) before a non-idempotent write. Non-Unix platforms fall back cleanly via `conncheck_other.go` (`//go:build !unix`).
  - **Socket close on `ctx` cancellation**: Once bytes have been written or awaited on a TCP stream, framing synchronization cannot be recovered safely without draining; closing the cancelled socket trades a fresh dial on reconnect for strict zero-cross-talk correctness.

### 2.4 Conservative Idempotency Classification & `AmbiguousOutcomeError`
- **Decision**: Automatic retries distinguish **pre-write failures** (dial/pool/handshake errors before any command byte reaches the socket — safe for any command) from **post-write I/O drops** (`wroteBytes == true`). After bytes are written, automatic retry occurs **only** when `Options.RetryReadOnlyCommands` is true and the command is verified read-only (`GET`, `MGET`, `HGET`, `ZRANGE`, `PING`, etc.), or when the caller explicitly invokes `DoIdempotent`. Otherwise, the client wraps the failure in `*AmbiguousOutcomeError`.
- **Why**: Retrying `INCR`, `LPUSH`, `XADD`, or `PUBLISH` after a half-open TCP read reset silently duplicates mutations in production. Surfacing `errors.As(err, &ambig)` gives callers deterministic truth.

### 2.5 Streaming Bulk Payloads (`io.Reader` / `io.Writer`) vs In-Memory Buffering
- **Decision**: `SetReader(ctx, key, r, size, ttl)` and `GetWriter(ctx, key, w)` stream bulk payloads in chunks directly between `io.Reader`/`io.Writer` and the socket buffer (`io.CopyN` / bounded chunk buffer) rather than materializing multi-megabyte `[]byte` buffers on the Go heap.
- **Tradeoff**: Redis's wire protocol requires knowing exact byte length (`$<size>\r\n`) up front on writes, so `SetReader` requires an explicit `size int64`. Measured 64 KiB round-trip allocations drop by **5x** (`131 KB/op` vs `656 KB/op`) and throughput rises **2.6x** (`590.59 MB/s` vs `228.02 MB/s`).

### 2.6 Topology-Shared `Commands` via `Executor` Composition
- **Decision**: `Client`, `SentinelClient`, `ClusterClient`, and `PinnedConn` all implement `Executor` (`Do(ctx, args...)`) and embed `Commands`.
- **Why**: Developers learn one strongly-typed command surface (`GET`, `HSET`, `ZADD`, `XREADGROUP`, `EVALSHA`, `FCALL`) that works identically across standalone, Sentinel HA, and 16384-slot Cluster deployments without reflection or code generation.
- **Tradeoff**: Multi-key operations in Redis Cluster must either hash to the same `{hashtag}` slot (`MGet`, `WatchTx`) or explicitly opt into cross-shard fan-out (`MGetSharded`, `DelSharded`), keeping single-slot atomicity vs cross-slot best-effort fan-out explicit in the type and method names.

### 2.7 Decoupled Ecosystem Composition (`primitives/cache`, `primitives/session`, `mvc`)
- **Decision**: Neither `primitives/cache` nor `primitives/session` imports `primitives/redis`, and `primitives/redis` imports no sibling RawGo module. Instead, `primitives/cache` defines `DistributedBackend`, `primitives/session` defines `KVBackend`, and `mvc` (`mvc/redis_integration.go`) composes them via thin standard-library adapters (`NewRedisCacheBackend`, `NewRedisSessionBackend`).
- **Why**: Preserves 100% standalone primitive isolation (`verify_isolation.sh` copies each primitive into an empty temporary directory with `GOWORK=off GOPROXY=off`) while giving MVC applications zero-boilerplate distributed L2 cache coherence and Redis session storage.
