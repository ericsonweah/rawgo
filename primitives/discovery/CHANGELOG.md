# Changelog — `rawgo-discovery`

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
