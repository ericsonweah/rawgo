# RawGo Cache (`github.com/ericsonweah/rawgo/primitives/cache`)

**100% Zero-Third-Party-Dependency, 64-Shard Multi-Tier L1/L2 Caching Engine for Go.**

`rawgo-cache` is a standalone, self-contained Go caching primitive engineered for sub-100ns L1 reads (`75.7 ns/op` single-threaded, `23.7 ns/op` / `~42M ops/sec` parallel across 12 cores, `0 B/op`, `0 allocs/op`), scan-resistant eviction, single-lock atomic conditional mutations, stampede-safe Stale-While-Revalidate (`SWR`), crash-safe disk persistence, authenticated AES-GCM envelope encryption, multi-node Pub/Sub L1 coherence, and Web-Cache-Deception-safe `net/http` middleware.

It requires **zero RawGo MVC bootstrap, zero sibling primitives, zero `golang.org/x/...` packages, and zero CGo libraries**. Use it directly in any standard `net/http` service, gRPC server, CLI tool, background worker, third-party framework, or RawGo MVC application.

---

## Core Capabilities

- **64 Cache-Line-Padded Shards & Zero-Allocation Hot Path**: FNV-1a lock-partitioned segments with per-shard hit counters, `int64` nanosecond deadlines (skipping `time.Now()` on non-expiring hits), and saturating frequency counters (`0` cache-line dirtying `LOCK` writes on hot keys).
- **5 Configurable Eviction Policies + TinyLFU Scan Resistance**: `PolicyClockTinyLFU` (default, with `RejectColdAdmissions` to block one-hit-wonder scans from evicting hot working sets), `PolicyLRU`, `PolicyLFU`, `PolicyFIFO`, and `PolicyRandom`, plus `MaxCapacity`, `MaxBytes`, `MaxEntryBytes`, and lock-detached `OnEvict` callbacks.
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
