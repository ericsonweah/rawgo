# `rawgo-cache` Architecture

## 1. Design Principles

1. **Zero Third-Party Dependencies & Complete Primitive Isolation**: Implemented 100% with the Go standard library (`go.mod` contains zero `require` and zero `replace` directives). `rawgo-cache` never imports `rawgo-redis`, `mvc`, or any sibling module.
2. **Explicit Resource Ownership**: `cache.New` / `cache.NewWithOptions` starts **zero background goroutines** and opens **zero sockets/files** unless the caller explicitly configures `CleanupInterval > 0` or `WriteMode == WriteModeBehind`. `Close()` deterministically stops tickers, drains write-behind channels, closes Pub/Sub subscriptions, and waits on `bgWG`.
3. **Cache-Line Sympathy & Lock Partitioning**: Hot-path reads scale linearly across CPU cores by eliminating shared global atomic writes and avoiding false sharing.

---

## 2. Internal Topology

```
                       *cache.Cache
                             │
     ┌───────────────────────┼───────────────────────┐
     ▼                       ▼                       ▼
[64 cacheShards]      [32 tagShards]         [64 flightShards]
 64B-padded RWMutex    Inverted tag->keys     Channel broadcast
 Intrusive ring        Locked ONLY outside    Detached leader ctx
 Per-shard hits        cacheShard.mu          Zero waiter goroutines
     │
     ▼ (Optional L2 Tier: WriteModeThrough | WriteModeBehind)
envelopeTransformer (Codec -> Gzip Pool -> Key-Bound AES-GCM v2)
     │
     ├── DistributedBackend (FileBackend disk log | rawgo-redis adapter | custom)
     ├── *RedisClient / *RedisEngine (embedded or TCP RESP + Pub/Sub coherence)
     └── *RESPClient (16-socket idle TCP RESP2 pool)
```

---

## 3. Lock Ordering & Deadlock Freedom

A strict one-way lock hierarchy prevents deadlocks under arbitrary concurrency:

1. **`cacheShard.mu` is always a leaf lock**:
   - While holding `sh.mu`, `rawgo-cache` **never** acquires `tagShard.mu`, `tierMu`, `observerMu`, or `flightShard.mu`, and **never** invokes user callbacks (`OnEvict`, `ObserverFunc`, `loader`).
   - Entry removals (`detachShardEntryLocked`) append detached `unindexPair` and `evictedNotice` records to stack-local slices and execute `unindexTags` and `fireEvicted` strictly **after** `sh.mu.Unlock()`.
2. **`flightShard.mu` -> `cacheShard.mu.RLock()`**:
   - Double-checked L1 read inside `rememberSWRInternal` acquires `sh.mu.RLock()` briefly under `flightShard.mu` and unlocks `sh.mu.RUnlock()` before releasing `flightShard.mu`. `cacheShard` never acquires `flightShard.mu`.
3. **Single-Lock Atomic Conditional Mutations**:
   - `Add`, `Replace`, `CompareAndSwap`, `CompareAndSwapValue`, `IncrementWithTTL`, `Pull`, and `Touch` validate precondition and mutate the entry inside **one** `sh.mu.Lock()` critical section, eliminating TOCTOU windows.

---

## 4. Stampede Control & Detached Leader Cancellation

When $N$ concurrent callers miss on key $K$ in `Remember` / `RememberSWR`:
- Caller 1 registers a `flightCall` in `flightShards[hash(K)&63]` with `done: make(chan struct{})` and `waiters: 1`.
- Callers $2..N$ increment `cl.waiters` and block on `select { case <-cl.done: case <-ctx.Done(): }` with **zero extra goroutines spawned**.
- The leader runs `loader(ldrCtx)` where `ldrCtx` derives from `context.WithoutCancel(ctx)` bounded by `Options.LoaderTimeout`.
  - If Caller 1 cancels early while Callers $2..N$ are still waiting (`cl.waiters > 0`), Caller 1 returns `ctx.Err()` immediately while `ldrCtx` continues uninterrupted for the remaining waiters.
  - If **all** callers cancel (`cl.waiters == 0`), `cl.cancelLdr()` fires immediately to abort wasted upstream work.

---

## 5. Wire Envelope v2 & `FileBackend` Format

### L2 Envelope (`__rawgo_l2_v2__:`)
Format: `__rawgo_l2_v2__:<flags>:<base64(payload)>`
- `flags`: `<kind><codec><compression><encryption>` (e.g., `sjge` = string, JSON, gzipped, AES-GCM encrypted).
- When `EncryptionKey` is set, a random 96-bit CSPRNG nonce precedes the AES-GCM ciphertext, with `AAD = "rawgo-cache:v2:" + kind + ":" + codec + ":" + comp + ":" + cacheKey`.
- Legacy `__rawgo_l2_v1__:` JSON envelopes remain readable when encryption is disabled.

### `FileBackend` Append-Only Log (`RCFB1\n`)
Each record after the 6-byte magic header `"RCFB1\n"` is framed as:
```
[crc32:4B IEEE][op:1B (1=Set,2=Del)][expiresAtNano:8B][keyLen:4B][valLen:4B][key][val]
```
Startup replays records sequentially, verifying `crc32` before mutating the in-memory index (`ErrIntegrityFailure` on bit rot). `Compact()` writes live non-expired entries to `<path>.compact.tmp`, `fsync`s, and atomically `os.Rename`s over `<path>`.
