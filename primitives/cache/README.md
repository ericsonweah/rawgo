# RawGo Cache (`github.com/ericsonweah/rawgo/primitives/cache`) — `v0.3.0`

**100% Zero-Third-Party-Dependency, 64-Shard Multi-Tier L1/L2 Caching Engine, Caffeine-Style Generic `WTinyLFUCache[K, V]`, and Stampede-Coalescing `SingleflightGroup[K, V]` for Go.**

`rawgo-cache` (`cache.Version == "0.3.0"`) is a standalone, self-contained Go caching primitive engineered for sub-100ns L1 reads (`0 B/op`, `0 allocs/op`), segmented **Window-TinyLFU (`PolicyWTinyLFU`, `WTinyLFUCache[K, V]`, & `SWRWTinyLFUCache[K, V]`)** eviction, **Vattani–Chierichetti–Lowenstein `XFetch`** probabilistic early expiration, **4-slot Cuckoo Filter** negative L2 miss short-circuiting, generic stampede-coalescing **`SingleflightGroup[K, V]` & `SWRLoader[K, V]`**, single-lock atomic conditional mutations, crash-safe disk persistence, authenticated AES-GCM envelope encryption, multi-node Pub/Sub L1 coherence, and Web-Cache-Deception-safe `net/http` middleware.

It requires **zero RawGo MVC bootstrap, zero sibling primitives, zero `golang.org/x/...` packages, and zero CGo libraries**. Use it directly in any standard `net/http` service, gRPC server, CLI tool, background worker, third-party framework, or RawGo MVC application.

---

## Core Capabilities

- **Caffeine-Style Generic `SWRWTinyLFUCache[K comparable, V any]` (`NewSWRWTinyLFUCache`)** (`v0.3.0`):
  - `1%` Admission Window LRU + `99%` Segmented LRU (`20%` Probationary + `80%` Protected) + 1-bit Doorkeeper Bloom filter + **4-bit Count-Min Sketch** (`16` 4-bit counters packed per `uint64` with periodic SWAR `(w >> 1) & 0x7777777777777777` `0.5x` sample-window aging), optional per-entry TTL expiration, and `GetOrLoad` / `GetOrLoadSWR`.
- **Generic Stampede-Coalescing `SingleflightGroup[K comparable, V any]` & `SWRLoader[K, V]`** (`v0.3.0`):
  - Coalesces $N$ concurrent callers for the same comparable missing key into **exactly 1** underlying loader invocation, with per-caller context-cancellation isolation (a cancelled waiter returns `ctx.Err()` immediately without aborting healthy peers unless all waiters cancel), panic-safe `*SingleflightPanicError[K]` propagation, and `Forget(key)`.

- **64 Cache-Line-Padded Shards & Zero-Allocation Hot Path**: FNV-1a lock-partitioned segments with per-shard hit counters, `int64` nanosecond deadlines (skipping `time.Now()` on non-expiring hits), and saturating frequency counters (`0` cache-line dirtying `LOCK` writes on hot keys).
- **6 Configurable Eviction Policies + Segmented Window-TinyLFU (`v0.2.0`)**:
  - `PolicyWTinyLFU` (on `*Cache`) & generic sharded `WTinyLFUCache[K comparable, V any]`: **1% Admission Window LRU** + **99% Segmented SLRU** (**20% Probation** + **80% Protected**) backed by a **1-bit Doorkeeper Bloom filter** and a **4-row, 4-bit Count-Min Sketch** with SWAR periodic sample-size halving (`W = 10 * capacity`), delivering >70% relative hit-ratio gains over plain `PolicyLRU` under Zipfian + one-hit scan-burst workloads at `0 B/op`, `0 allocs/op`.
  - `PolicyClockTinyLFU` (default, with `RejectColdAdmissions`), `PolicyLRU`, `PolicyLFU`, `PolicyFIFO`, and `PolicyRandom`, plus `MaxCapacity`, `MaxBytes`, `MaxEntryBytes`, and lock-detached `OnEvict` callbacks.
- **`XFetch` Optimal Probabilistic Early Expiration (`v0.2.0`)**: `RememberXFetch` and `RememberTypedXFetch[T]` implement Vattani–Chierichetti–Lowenstein (VLDB 2015) early recomputation ($\text{now} - \delta \cdot \beta \cdot \ln(u) \ge \text{expiresAt}$), measuring per-entry loader wall-clock duration $\delta$ (`computeNanos`) and triggering singleflight background refresh before hard expiry while serving cached values at `0 B/op`, `0 allocs/op` (`0` TTL-boundary cache-miss stampedes).
- **Compact 4-Slot Bucket Cuckoo Filter (`v0.2.0`)**: `NewCuckooFilter(capacity)` implements Fan–Andersen–Kaminsky–Mitzenmacher (CoNEXT 2014) partial-key cuckoo hashing (`i2 = i1 ^ hash(tag)`) with 4 `uint16` fingerprints per bucket, bounded displacement kicks, victim cache, `0 allocs/op` `Lookup` / `LookupString`, safe `Delete`, and `c.AttachCuckooFilter` / `c.CheckNegativeCuckoo` to short-circuit definite misses before querying slow L2 tiers.
- **Single-Lock Atomic Conditional Operations**: `Add` (`NX`), `Replace` (`XX`), `CompareAndSwap` (monotonic `Version` via `GetWithMeta`), `CompareAndSwapValue`, `Increment` / `IncrementWithTTL` / `Decrement`, and `Pull` (atomic get-and-delete).
- **Stampede-Safe `Remember`, `SWR`, Refresh-Ahead & Negative Caching**: 64-shard singleflight channel broadcast (`0` extra goroutines per waiter) running loaders under `context.WithoutCancel` so a cancelled caller returns immediately without aborting healthy peers; `RememberSWR` serves stale data while refreshing asynchronously; `RefreshAheadRatio` refreshes hot keys before expiry; `NegativeTTL` caches `ErrNotFound` misses; `TTLJitterRatio` prevents synchronized TTL avalanches.
- **Compile-Time Go Generics & Hierarchical Namespaces**: `GetTyped[T]`, `SetTyped[T]`, `RememberTyped[T]`, `RememberTypedSWR[T]`, `NewTyped[T](c, prefix)`, `c.Tags(...)` (`O(K)` 32-shard inverted tag index), and `c.Namespace("tenant:a").Sub("billing")`.
- **Multi-Tier L1 + L2 Architecture (Write-Through & Write-Behind)**:
  - Pluggable `DistributedBackend` contract (consumable with `rawgo-redis` or custom stores).
  - Built-in crash-safe, CRC32-IEEE checksummed **`FileBackend`** (`Compact()`, `SaveSnapshot`, `LoadSnapshot`) for durable local disk L2 survival across restarts.
  - Built-in pooled TCP **`RESPClient`** (16-socket pool, automatic stale-socket retry, `64 MiB` frame guard) and embedded **`RedisEngine`**.
  - Automatic L2 $\rightarrow$ L1 read-through promotion (`PTTL`-preserving) and real-time Pub/Sub cross-node L1 invalidation (`__rawgo:cache:invalidate`).
  - `WriteModeThrough` (default) or bounded async `WriteModeBehind` (`FlushWriteBehind`) + `FailOpenL2` graceful degradation.
- **Codecs, Pooled Gzip Compression & Key-Bound AES-GCM Encryption**: Pluggable `Codec` (`JSONCodec`, `GobCodec`), `CompressThresholdBytes` with `MaxDecompressedBytes` zip-bomb defense, and 128/192/256-bit `EncryptionKey` binding the cache key into AES-GCM Additional Authenticated Data (`AAD`) to defeat cross-key ciphertext substitution and plaintext downgrade attacks.
- **Hardened `net/http` Response & ETag Middleware**: `c.HTTPMiddleware` caches `200 OK` `GET`/`HEAD` responses, emits `ETag` + `X-RawGo-Cache`, handles RFC 9110 weak/strong `If-None-Match` lists with `304 Not Modified`, coalesces concurrent GET misses, streams bodies exceeding `MaxBodyBytes`, and blocks Web Cache Deception by automatically bypassing `Authorization`, `Cookie`, `Set-Cookie`, and `Cache-Control: private|no-store` traffic.

---

## Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
)

type UserProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func main() {
	ctx := context.Background()

	c, err := cache.NewChecked(cache.Options{
		MaxCapacity:          10_000,
		MaxBytes:             64 << 20, // 64 MiB budget
		DefaultTTL:           5 * time.Minute,
		NegativeTTL:          15 * time.Second,
		TTLJitterRatio:       0.05,
		RefreshAheadRatio:    0.20,
		Policy:               cache.PolicyClockTinyLFU,
		RejectColdAdmissions: true,
	})
	if err != nil {
		panic(err)
	}
	defer c.Close()

	// Compile-time type-safe Stale-While-Revalidate with singleflight coalescing
	u, err := cache.RememberTypedSWR[UserProfile](
		ctx, c, "user:42",
		2*time.Minute, 30*time.Second,
		func(ctx context.Context) (UserProfile, error) {
			return UserProfile{ID: "42", Name: "Ada Lovelace"}, nil
		},
		"users", "org:eng",
	)
	fmt.Printf("User: %+v (err=%v)\n", u, err)

	// O(K) tag invalidation across all 64 shards (and L2 + peer nodes if attached)
	_, _ = c.InvalidateTag(ctx, "org:eng")
}
```

---

## Persistent Encrypted Disk L2 (`FileBackend`)

```go
encKey := []byte("0123456789abcdef0123456789abcdef") // 32-byte AES-256-GCM key
defer cache.ZeroizeBytes(encKey)

diskL2, err := cache.NewFileBackend(cache.FileBackendOptions{
	Path:       "./var/cache/app.rcdb",
	SyncWrites: true,
})
if err != nil {
	panic(err)
}
defer diskL2.Close()

c, err := cache.NewChecked(cache.Options{
	MaxCapacity:            4096,
	CompressThresholdBytes: 256,
	EncryptionKey:          encKey,
})
if err != nil {
	panic(err)
}
c.WithDistributedBackend(diskL2)
defer c.Close()
```

---

## Hardened `net/http` Caching Middleware

```go
mux := http.NewServeMux()
mux.Handle("GET /api/catalog", c.HTTPMiddleware(cache.HTTPCacheOptions{
	TTL:          time.Minute,
	StaleTTL:     30 * time.Second,
	MaxBodyBytes: 2 << 20, // 2 MiB; larger bodies stream directly with X-RawGo-Cache: BYPASS-LARGE
	Tags:         []string{"catalog"},
})(catalogHandler))
```

---

## Documentation Index

- [ARCHITECTURE.md](./ARCHITECTURE.md) — Sharding, lock hierarchy, singleflight lifecycle, Wire Envelope v2, and `FileBackend` framing.
- [SECURITY.md](./SECURITY.md) — Threat model, Web Cache Deception safeguards, key-bound AES-GCM AAD, and zip-bomb / RESP limits.
- [PERFORMANCE.md](./PERFORMANCE.md) — Reproducible single-core, 12-core parallel, Zipf, bulk, TCP RESP, and disk benchmarks.
- [CHANGELOG.md](./CHANGELOG.md) — Release history and upgrade notes.
- [PUBLICATION_CHECKLIST.md](./PUBLICATION_CHECKLIST.md) — Standalone isolation evidence and external publication checklist.

---

## Isolated Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench . -benchmem -run=^$ ./...
```
