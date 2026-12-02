# Changelog — `rawgo-discovery`

## `v0.3.0` (2026-12-02)

### Added
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-discovery`, `RunCLI`) with `self-test [--json]`.
- `Registry.Close()`.

### Changed
- `Registry.Resolve` reads a copy-on-write `atomic.Pointer` catalog snapshot and runs lock-free until the earliest lease expiry, falling back to a locked sweep only when a lease has expired.
- `GeoPoolRegistry.EvaluateClientRoute` uses a lock-free policy pointer, stack score buffers for up to 16 endpoints, and a fixed decision ring buffer.
- `CachingResolver` uses `sync.RWMutex`, atomic LRU ticks and per-query singleflight miss coalescing.
- Renamed `v030_drain_evacuation_and_circuit_pool*.go` -> `drain_and_circuit_pool*.go` and `v040_geodns_anycast_router*.go` -> `geodns_anycast_router*.go`.

## v0.2.0 (2026-11-13)

- **Zero-Concat Rendezvous & Locality-Aware Brownout Spillover (`sharding_router.go`)**:
  - Eliminated heap string concatenation and `sort.Slice` closure escapes in `SelectRendezvousInstances`, adding an $O(N)$ single-allocation `topK == 1` fast path and `slices.SortFunc` for `topK > 1`.
  - Added `ZoneEndpointCandidate`, `SelectZoneAwareRendezvous`, and `SelectZoneAwareInstances` with weighted Rendezvous hashing within `localZone` above `minLocalHealthyRatio` and automatic cross-zone spillover during zone brownouts.
- **Single-Writer `LOCK` Fencing & Offline Persistence Inspection (`persistence.go`, `flock_unix.go`, `flock_other.go`, `errors.go`)**:
  - Added `ErrStoreLocked` and non-blocking `LOCK` acquisition (`syscall.Flock(LOCK_EX|LOCK_NB)` on Unix + in-process directory fencing) in `NewFileStore` with release on `Close()`.
  - Added read-only `InspectPersistenceDir` and `PersistenceInspection` reporting snapshot CRC32 health, epoch/revision, instance count, valid WAL record count, and torn WAL tail byte count.

## v0.1.0 (2026-11-05)

- **Core Service Catalog & Lease Authority (`registry.go`, `model.go`, `errors.go`)**:
  - Implemented `Registry` with validated namespaces, service names, instance IDs, multi-endpoint descriptors, and bounded metadata.
  - Added ownership protection (`OwnerID`), server-issued `LeaseID`, monotonic `Generation` fencing, and `IdempotencyKey` retry reconciliation.
  - Implemented orthogonal `LifecycleState` (`active`, `draining`, `withdrawn`), `ReadinessStatus` (`ready`, `unready`, `unknown`), `LivenessStatus` (`healthy`, `unhealthy`, `unknown`), and elapsed-time lease expiration.
  - Enforced caller-safe deep cloning across all inputs and outputs (`Clone()`, `RedactedClone()`).
- **Dependable Change Observation (`watch.go`)**:
  - Implemented `Watch` with atomic `EventSnapshot` + gap-free delta streaming, bounded history ring-buffer cursor replay, `EventRemovedFromFilter` notifications for filtered consumers, slow-consumer eviction (`ErrWatchLagged`), and authority restart detection (`ErrRegistryRestarted`).
- **Resolution & Bounded Caching (`cache.go`)**:
  - Implemented `CachingResolver` with LRU capacity bounds, `TTL`, `NegativeTTL` for authoritative empty results, and opt-in bounded `AllowStaleOnError` / `MaxStaleTTL` with explicit `FreshnessInfo`.
- **Single-Authority Crash-Safe Persistence (`persistence.go`)**:
  - Implemented `FileStore` with CRC-32 framed WAL + atomic snapshot compaction, corrupt tail truncation recovery, `Epoch` advancement, `RecoveryLeaseCap`, and `MarkUnreadyOnRestore` protection.
- **Security & Active Probing (`security.go`, `prober.go`, `http.go`, `agent.go`)**:
  - Implemented `TokenAuthenticator`, `HMACAuthenticator` (with replay nonce cache), `MTLSAuthenticator`, and `ScopedAuthorizer`.
  - Implemented `Prober` with bounded concurrency, anti-flapping thresholds, and `DestinationPolicy` SSRF/redirect/DNS-rebinding protection.
  - Implemented `Server`, `Client`, and `Agent` (`RegistrationHandle`) with coordinated drain-and-deregister graceful shutdown.
