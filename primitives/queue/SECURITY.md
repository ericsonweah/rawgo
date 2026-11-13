# Security & Operational Boundaries (`github.com/ericsonweah/rawgo/primitives/queue`)

## 1. Threat Model & Resource Exhaustion Controls

`rawgo-queue` enforces explicit, configurable resource bounds so untrusted or high-volume producers cannot exhaust memory, disk, or goroutines:

| Vector | Control Option | Default | Rejection / Backpressure Behavior |
|---|---|---|---|
| Oversized job payload (`Data` + `Payload`) | `Options.MaxPayloadBytes` | `4 MiB` | `ErrPayloadTooLarge` (definite pre-commit rejection) |
| Unbounded metadata keys or values | `Options.MaxMetadataEntries`, `MaxMetadataKeyBytes`, `MaxMetadataValueBytes` | `64` entries, `256 B` key, `64 KiB` value | `ErrMetadataLimitExceeded` (definite pre-commit rejection) |
| Oversized WAL frame during recovery | `Options.MaxWALRecordBytes` | `16 MiB` | `ErrRecordTooLarge` (bounded `bufio.Reader` chunk accumulation; no OOM) |
| Unbounded disk growth | `Options.MaxStorageBytes` + `PurgeTerminal` | Unlimited unless set | `ErrStorageQuotaExceeded` when `StoragePath` reaches `MaxStorageBytes` |
| Pending backlog flood | `Options.MaxPending` + `Options.AdmissionPolicy` | `1000`, `AdmissionReject` | `AdmissionReject` returns `ErrQueueCapacityExceeded`; `AdmissionBlock` blocks up to `MaxPendingProducers` (`128`), then returns `ErrProducerBackpressureExceeded` |
| Unbounded worker/in-flight concurrency | `Options.MaxInFlight`, `MaxConcurrentPerQueue`, `MaxConcurrentPerTenant`, `MaxPrefetch` | Explicit | Bounds simultaneous handler execution and pull reservations |
| Uncooperative / runaway handler goroutines | `inFlightHandlers` + `uncooperativeHandlers` | Enforced | Stalled handlers that ignore context cancellation continue to occupy execution capacity and never trigger unbounded replacement goroutine spawning |
| Per-job event log growth | `Options.MaxEventsPerJob`, `MaxEventBytesPerJob` | `128` events, `64 KiB` | Ring-buffer eviction with explicit `Truncated`/`GapAfterSeq` reporting |
| Panicking job handlers or observer hooks | `invokeJobSafe`, `emitEvent` | Enforced | Recovered; handler panics convert to job attempt errors, observer panics increment `QueueStats.ObserverPanics` |

## 2. Storage Ownership & Single-Writer Enforcement

- Durable WAL and snapshot files are created with `0600` permissions (and parent directories with `0700` / `0755`).
- Single-writer ownership is enforced both in-process (`activeStorageWriters`) and across OS processes via non-blocking `syscall.Flock(LOCK_EX | LOCK_NB)` on `<StoragePath>.lock`.
- Concurrent writers attempting to open or `RestoreBackup` onto an active `StoragePath` fail immediately with `ErrStorageLocked`.

## 3. Cryptographic Randomness & Payload Fingerprinting

- Job IDs (`job_<24-hex>`), lease tokens (`lease_<24-hex>`), and retry backoff jitter use `crypto/rand`.
- Producer idempotency keys (`IdempotencyKey`) compute a canonical SHA-256 payload fingerprint (`crypto/sha256`) over `(Type, PayloadVersion, sorted Payload, Data)` to detect conflicting payload reuse (`ErrIdempotencyConflict`).
