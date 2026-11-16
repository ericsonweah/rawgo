# RawGo Redis (`rawgo-redis`)

`rawgo-redis` (`github.com/ericsonweah/rawgo/primitives/redis`) is a zero-third-party-dependency, production-grade Redis primitive for Go. Built exclusively on the Go standard library (`go 1.27`), it delivers full **RESP2 and RESP3** wire framing, zero-allocation command serialization, bounded connection pooling, `io.Reader`/`io.Writer` streaming, Pipelines, `WATCH`/`MULTI`/`EXEC` optimistic transactions, SHA-1 cached Lua scripts & Redis 7+ Functions, dedicated-socket Pub/Sub, Redis Streams & Consumer Groups, distributed locks & server-`TIME` rate limiters, Redis Sentinel failover, and 16384-slot Redis Cluster routing.

- **Architecture & Tradeoffs**: [`ARCHITECTURE.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/ARCHITECTURE.md)
- **Security & Reliability Boundaries**: [`SECURITY.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/SECURITY.md)
- **Benchmarks & Measured `p50`/`p95`/`p99` Latencies**: [`PERFORMANCE.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/PERFORMANCE.md)
- **Publication Checklist & SemVer Policy**: [`PUBLICATION_CHECKLIST.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/PUBLICATION_CHECKLIST.md)
- **Changelog**: [`CHANGELOG.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/CHANGELOG.md)

---

## 1. Operational vs Package Dependency Policy

- **Zero Go Package Dependencies**: `rawgo-redis` imports **only** the Go standard library (`net`, `crypto/tls`, `crypto/x509`, `crypto/rand`, `crypto/sha1`, `bufio`, `context`, `sync/atomic`, etc.). It has zero runtime, test, or build third-party modules (`golang.org/x/...` is not used) andzero cross-primitive imports.
- **Operational Redis Dependency**: Connecting to an external `redis-server` (or Valkey/Redis-compatible server) in production is an **operational infrastructure dependency**, not a Go package dependency. For hermetic offline development and CI, `rawgo-redis` also includes [`NewMiniServer`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/miniserver.go), an in-process wire-level TCP/TLS RESP2/RESP3 server.

---

## 2. Compatibility Matrix

| Dimension | Supported Versions / Modes | Verification Evidence |
|---|---|---|
| **Go Toolchain** | Go `1.27+` (`CGO_ENABLED=0` pure Go; Unix & non-Unix builds) | Verified on `go1.27.3 darwin/amd64` + cross-built `windows/amd64` |
| **Redis Server Versions** | **Redis 6.2.x, 7.0–7.4, 8.x** (and wire-compatible RESP2/RESP3 servers) | Live-tested against **Redis `6.2.18`** and **Redis `8.10.2`** (`integration_redis_test.go`) |
| **Wire Protocols** | **RESP3** (`HELLO 3`, default) with automatic **RESP2** fallback (`Protocol: 2` or legacy server) | Tested across RESP2 & RESP3 maps, sets, doubles, booleans, push frames |
| **Deployment Topologies** | Standalone TCP, Unix Domain Socket (`unix://`), TLS 1.2/1.3 (`rediss://`), **Redis Sentinel**, **Redis Cluster** (16384 slots) | Live-tested Standalone, TLS 1.3, Sentinel `FAILOVER`, and 3-Master Cluster `-MOVED`/`-ASK` |

> **Version-Specific Server Notes**:
> - **Redis 7.0+**: Required for Functions (`FUNCTION LOAD`, `FCALL`, `FCALL_RO`), Sharded Pub/Sub (`SSUBSCRIBE`, `SPUBLISH`), and conditional `EXPIRE ... NX`.
> - **Redis 6.2+**: Supports `HELLO 3`, ACL `Username`/`Password`, `XAUTOCLAIM`, `GEOSEARCH`, `BLMOVE`, `GETDEL`, `GETEX`, and `ZRANGE` with scores.

---

## 3. Standalone Installation & Quickstart (No MVC Required)

Importing `github.com/ericsonweah/rawgo/primitives/redis` or calling `NewClient` opens **zero** network sockets and starts **zero** background goroutines. Connections are established lazily on first command or explicitly via `Connect(ctx)`.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/redis"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts, err := redis.ParseURL("redis://svc-app:secret@127.0.0.1:6379/0?max_conns=32")
	if err != nil {
		panic(err)
	}
	client := redis.NewClient(opts)
	defer client.Close()

	if err := client.Connect(ctx); err != nil {
		panic(err)
	}

	if err := client.Set(ctx, "greeting", "RawGo Extended", 10*time.Minute); err != nil {
		panic(err)
	}
	val, err := client.Get(ctx, "greeting")
	if errors.Is(err, redis.ErrNil) {
		fmt.Println("cache miss")
		return
	}
	fmt.Println("greeting:", val)
}
```

For a complete runnable non-MVC application (HTTP API + Streams worker + distributed lock + rate limiter), see [`examples/redis-showcase`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/examples/redis-showcase).

---

## 4. Configuration, TLS 1.2+, ACLs & Live Credential Rotation

Configure via [`ParseURL`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/proto.go) (`redis://`, `rediss://`, `unix:///path/to/redis.sock?db=1`) or explicit [`Options`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/pool.go):

```go
client := redis.NewClient(redis.Options{
	Addr:                  "redis.prod.internal:6380",
	ClientName:            "checkout-api",
	Protocol:              3, // Negotiates HELLO 3; falls back to RESP2 if unsupported
	MaxConns:              64,
	MinIdleConns:          8,
	MaxIdleConns:          32,
	MaxConnLifetime:       30 * time.Minute,
	MaxConnIdleTime:       5 * time.Minute,
	DialTimeout:           3 * time.Second,
	ReadTimeout:           2 * time.Second,
	WriteTimeout:          2 * time.Second,
	PoolTimeout:           2 * time.Second,
	RetryReadOnlyCommands: true,
	TLSConfig: &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: "redis.prod.internal",
		RootCAs:    customCertPool,
	},
	// Dynamic short-lived credential rotation on every new socket handshake:
	CredentialsProvider: func(ctx context.Context) (string, string, error) {
		return vault.CurrentRedisACL(ctx)
	},
})
```

- `Options.String()`, `Options.GoString()`, and `RedactedURL(raw)` automatically mask passwords so secrets never leak into logs.

---

## 5. Typed Commands, Raw `Do` Escape Hatch & `io.Reader`/`io.Writer` Streaming

Every topology client (`*Client`, `*SentinelClient`, `*ClusterClient`, `*PinnedConn`) implements `Executor` and embeds [`Commands`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/commands.go):

- **Strings & Counters**: `Get`, `GetBytes`, `GetFound`, `GetInt64`, `Set`, `SetBytes`, `SetArgs` (`NX`/`XX`/`GET`/`KEEPTTL`/`EXAT`), `SetNX`, `GetDel`, `GetEx`, `MGet`, `MSet`, `Incr`, `IncrBy`, `IncrByFloat`, `Decr`, `DecrBy`, `Append`, `StrLen`
- **Keys & Safe Iteration**: `Del`, `Unlink`, `Exists`, `Touch`, `Expire`, `ExpireNX`, `ExpireAt`, `TTL`, `PTTL`, `Persist`, `KeyType`, `Rename`, `RenameNX`, `Scan`, `NewScanIterator` (`HScan`, `SScan`, `ZScan`)
- **Hashes**: `HSet`, `HSetNX`, `HGet`, `HGetFound`, `HMGet`, `HGetAll`, `HDel`, `HExists`, `HLen`, `HIncrBy`, `HIncrByFloat`, `HKeys`, `HVals`
- **Lists**: `LPush`, `RPush`, `LPop`, `RPop`, `LPopCount`, `BLPop`, `BRPop`, `BLMove`, `LRange`, `LLen`, `LRem`, `LTrim`, `LIndex`
- **Sets**: `SAdd`, `SRem`, `SMembers`, `SIsMember`, `SMIsMember`, `SCard`, `SPop`, `SInter`, `SUnion`, `SDiff`
- **Sorted Sets**: `ZAdd` (`NX`/`XX`/`GT`/`LT`/`CH`), `ZRem`, `ZScore`, `ZIncrBy`, `ZCard`, `ZCount`, `ZRank`, `ZRevRank`, `ZRange`, `ZRevRange`, `ZRangeWithScores`, `ZRangeByScore`, `ZPopMin`, `ZPopMax`
- **Bitmaps, HyperLogLog & Geo**: `SetBit`, `GetBit`, `BitCount`, `PFAdd`, `PFCount`, `PFMerge`, `GeoAdd`, `GeoPos`, `GeoDist`, `GeoSearch`
- **Raw Escape Hatch (`Do`)**: Execute any custom, future, or module command without waiting for library updates:
  ```go
  reply, err := client.Do(ctx, "OBJECT", "ENCODING", "greeting")
  fmt.Println(reply.String(), err)
  ```
- **Zero-Buffer Streaming (`SetReader` / `GetWriter`)**: Stream multi-megabyte blobs directly between `io.Reader` / `io.Writer` and the wire socket (**5x lower memory**, **590+ MB/s**):
  ```go
  err := client.SetReader(ctx, "artifact:tar", fileReader, fileStat.Size(), time.Hour)
  n, err := client.GetWriter(ctx, "artifact:tar", responseWriter)
  ```

---

## 6. Pooling, Concurrency, Pipelines, Pinned Connections & Transactions

- **Concurrency Guarantee**: `*Client`, `*SentinelClient`, and `*ClusterClient` are 100% goroutine-safe. `*Pipeline`, `*Tx`, `*PinnedConn`, and `*PubSub` represent single-stream stateful flows (`PubSub` guards subscribe/close safely across goroutines).
- **Pipelines (`NewPipeline` / `Pipelined`)**: Batch dozens of commands into one socket flush and read all replies in order (~`134,893 cmds/sec`):
  ```go
  pipe := client.NewPipeline()
  c1 := pipe.Incr("metrics:hits")
  c2 := pipe.Get("config:banner")
  _, err := pipe.Exec(ctx)
  hits, _ := c1.Val().AsInt64()
  banner := c2.Val().String()
  ```
- **Optimistic Transactions (`WatchTx` / `RunTxWithRetry`)**: Pins a dedicated connection, issues `WATCH`, runs user inspection logic, executes queued commands inside `MULTI`/`EXEC`, and returns `ErrTxConflict` if any watched key mutated concurrently:
  ```go
  err := client.RunTxWithRetry(ctx, 5, func(ctx context.Context, tx *redis.Tx) error {
      bal, err := tx.GetInt64(ctx, "acct:1:cents")
      if err != nil && !errors.Is(err, redis.ErrNil) {
          return err
      }
      if bal < 500 {
          return errors.New("insufficient funds")
      }
      _, err = tx.TxPipelined(ctx, func(p *redis.Pipeline) error {
          p.IncrBy("acct:1:cents", -500)
          p.IncrBy("acct:2:cents", 500)
          return nil
      })
      return err
  }, "acct:1:cents")
  ```
- **Lua `Script` & Redis 7+ Functions**:
  ```go
  script := redis.NewScript(`return redis.call('INCRBY', KEYS[1], ARGV[1])`)
  res, err := script.Run(ctx, client, []string{"counter:x"}, 10) // Optimistic EVALSHA -> fallback EVAL on NOSCRIPT
  ```

---

## 7. Pub/Sub & Redis Streams (Delivery Guarantees & Backpressure)

### Dedicated-Socket Pub/Sub (At-Most-Once Broadcast)
`NewPubSub` allocates an isolated connection outside the command pool, supports `Subscribe`, `PSubscribe`, and Redis 7+ `SSubscribe`, decodes both RESP2 arrays and RESP3 `>` push frames, automatically reconnects + resubscribes after transient network drops, and enforces explicit slow-consumer policies (`BackpressureBlock`, `BackpressureDropNewest`, `BackpressureDisconnect`):

```go
ps, err := client.NewPubSub(ctx, redis.PubSubOptions{
	ChannelBufferSize: 256,
	Backpressure:      redis.BackpressureDropNewest,
})
defer ps.Close()
_ = ps.Subscribe(ctx, "cache:invalidate")

for msg := range ps.Channel() {
	fmt.Println(msg.Channel, msg.Payload)
}
```

### Redis Streams & Consumer Groups (At-Least-Once Durable Log)
Supports `XAdd`, `XRange`, `XRevRange`, `XRead`, `XGroupCreateMkStream`, `XReadGroup`, `XAck`, `XPending`, `XPendingExt`, `XClaim`, `XAutoClaim`, and high-level [`NewStreamWorker`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/streams.go) which automatically reclaims stalled Pending Entries List (PEL) messages via `XAUTOCLAIM` before reading new `>` entries:

```go
worker := redis.NewStreamWorker(client, redis.StreamWorkerOptions{
	Stream:          "orders:events",
	Group:           "fulfillment",
	Consumer:        "worker-1",
	Count:           32,
	Block:           2 * time.Second,
	MinIdleForClaim: 30 * time.Second,
}, func(ctx context.Context, entry redis.StreamEntry) error {
	// Return nil to XACK; return an error to leave in PEL for retry/claim.
	return processOrder(ctx, entry.Fields)
})
go worker.Run(ctx)
```

---

## 8. Sentinel HA & 16384-Slot Redis Cluster

- **`SentinelClient`**: Queries `SENTINEL get-master-addr-by-name`, verifies `ROLE == master` before returning primary connections (preventing stale split-brain writes), optionally routes read-only commands to replicas (`SENTINEL replicas`), and listens to `+switch-master` Pub/Sub notifications for sub-second failover eviction.
- **`ClusterClient`**: Computes XMODEM CRC16 (`ClusterSlot("user:{42}:cart")`), caches the 16384-slot map in a lock-free `atomic.Pointer`, follows `-MOVED` (with debounced `CLUSTER SLOTS` refresh) and `-ASK` (sending `ASKING` on the target node), detects cross-slot multi-key errors upfront (`ErrCrossSlot`), supports per-shard `ClusterPipeline`, `{hashtag}` `WatchTx`, and explicit cross-shard helpers (`MGetSharded`, `DelSharded`).

---

## 9. Distributed Locks, Rate Limiters & Error Semantics

- **Distributed `Lock`**: `client.AcquireLock(ctx, "job:invoice:99", 15*time.Second)` uses a 128-bit cryptographic random owner token (`SET key token NX PX 15000`) and Lua scripts to ensure only the token owner can `Extend` or `Unlock`. *(See [`SECURITY.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/SECURITY.md) for asynchronous replication fencing caveats.)*
- **Server-`TIME` Rate Limiters**: `AllowSlidingWindow` and `AllowTokenBucket` compute windows using Redis server `TIME` inside atomic Lua scripts, avoiding clock-skew bugs across application hosts.
- **Error Classification & Safe Retries**:
  - `errors.Is(err, redis.ErrNil)`: Missing key / null reply.
  - `errors.Is(err, redis.ErrPoolExhausted)`: Pool at `MaxConns` past `PoolTimeout`.
  - `errors.Is(err, redis.ErrCrossSlot)`: Multi-key Cluster command spanned slots without `{hashtag}`.
  - `errors.Is(err, redis.ErrAmbiguousOutcome)` (`*AmbiguousOutcomeError`): Socket dropped *after* writing a non-idempotent command; never blindly retried by the client.

---

## 10. Optional RawGo MVC Integration

When using `github.com/ericsonweah/rawgo/mvc`, `rawgo-redis` integrates cleanly through its public API ([`mvc/redis_integration.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/mvc/redis_integration.go)) without creating any dependency from `primitives/cache` or `primitives/session` onto `primitives/redis`:

```go
app, err := mvc.New(mvc.Options{
	Config: cfg, // Reads REDIS_URL automatically if RedisOptions is nil
	RedisOptions: &redis.Options{
		Addr:     "127.0.0.1:6379",
		MaxConns: 32,
	},
	EnableRedisCacheTier:    true, // Wires L2 Redis cache + wire Pub/Sub L1 invalidation coherence
	EnableRedisSessionStore: true, // Persists HTTP sessions in Redis via RedisSessionBackend
})
```

 MVC automatically registers `"redis_pool"` on `/healthz`, forwards command/pool lifecycle telemetry into `app.Events` and `app.Metrics`, and drains `app.RedisPool.Close()` during `app.Shutdown(ctx)`.

---

## 11. Troubleshooting Common Issues

| Symptom | Cause | Resolution |
|---|---|---|
| `redis: connection outcome ambiguous after write` | Peer/firewall dropped TCP socket while reading response to a mutating command | Check Redis server logs/`timeout` setting; use `DoIdempotent` only if your mutation carries an application idempotency key |
| `redis: connection pool exhausted` | All `MaxConns` permits are held longer than `PoolTimeout` | Inspect slow Lua/blocking commands via `Client.Metrics()` (`LatencyP99`), increase `MaxConns`, or separate blocking `XREAD`/`BLPOP` workloads |
| `WRONGTYPE Operation against a key holding the wrong kind of value` | Key already holds a different Redis data structure | Inspect via `client.KeyType(ctx, key)` or isolate domains with `redis.NewNamespace(client, "billing")` |
| `redis: keys do not hash to the same cluster slot` | Multi-key command (`MGET`, `DEL`, `WatchTx`) passed keys in different CRC16 slots on `ClusterClient` | Co-locate related keys with `{hashtag}` (e.g. `order:{1001}:hdr`, `order:{1001}:items`) or use `cluster.MGetSharded` / `cluster.DelSharded` |
| TLS `x509: certificate signed by unknown authority` | Internal or self-signed Redis TLS certificate | Load your CA PEM into an `x509.CertPool` and assign `TLSConfig.RootCAs` (never enable `InsecureSkipVerify` in production) |


## v0.2.0 Capabilities

- **`XAUTOCLAIM` `JUSTID` & Dead-Letter PEL Sweeper (`XAutoClaimResult`, `SweepStreamDeadLetters`)**: Full Redis 7 `COUNT`/`JUSTID`/deleted-PEL cursor support and automated poison-message routing to `<stream>:dlq`.
- **Lua-Free Optimistic Transactions (`CompareAndSwapTx`, `CompareAndDeleteTx`)**: Atomic `WATCH`/`MULTI`/`EXEC` compare-and-swap and compare-and-delete (`233.9 µs/op` loopback).
- **RESP3 Push Client-Side Tracking Cache (`ClientTrackingCache`)**: Zero-allocation L1 hits (`170.0 ns/op`, `0 B/op`, `0 allocs/op`) invalidated by RESP3 `invalidate` push frames.
