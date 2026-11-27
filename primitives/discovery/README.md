# rawgo-discovery (`github.com/ericsonweah/rawgo/primitives/discovery`)

**`rawgo-discovery`** is RawGo's zero-dependency service registration, endpoint discovery, lease management, change observation, and endpoint lifecycle primitive (`go 1.27`, 100% Go standard library).

---

## 1. Product Boundary & Responsibilities

### What `rawgo-discovery` Owns
- **Service Catalog & Multi-Endpoint Identity**: Validated and normalized `Namespace`, `Service`, `InstanceID`, `Version`, `Zone`, `Region`, `Weight`, bounded `Metadata`, and multiple named/typed `Endpoint` entries (`http`, `https`, `tcp`, `tls`, `udp`, `ws`, `wss`, `grpc`, `grpcs`).
- **Ownership, Generation Fencing & Idempotency**: Every registration is protected by an `OwnerID`, a server-issued `LeaseID`, and a monotonic `Generation` (`uint64`). Delayed heartbeats, status updates, or late `Deregister` calls from an obsolete process or older generation are rejected (`ErrStaleGeneration` / `ErrStaleLease`) and never modify or remove a replacement registration. Retries after ambiguous network timeouts reconcile idempotently via `IdempotencyKey` or matching `(OwnerID, Generation, Spec)`.
- **Bounded Leases & Elapsed-Time Expiry Authority**: Leases are bounded within `[MinTTL, MaxTTL]` and tracked using Go's monotonic elapsed clock reading (or an injectable `Clock` in deterministic tests). **An expired lease can never be revived through an ordinary late `Renew`** (`ErrLeaseExpired`).
- **Orthogonal Lifecycle, Readiness, Liveness & Lease State**:
  - `LifecycleState`: `LifecycleActive`, `LifecycleDraining`, `LifecycleWithdrawn`
  - `ReadinessStatus`: `ReadinessReady`, `ReadinessUnready`, `ReadinessUnknown`
  - `LivenessStatus`: `LivenessHealthy`, `LivenessUnhealthy`, `LivenessUnknown`
  - `Expired bool` and computed `Eligible bool` (`!Expired && Lifecycle == LifecycleActive && Readiness == ReadinessReady && Liveness == LivenessHealthy`).
  - Renewing a lease (`Renew`) refreshes only lease timestamps and never overwrites `Readiness`, `Liveness`, or `Lifecycle`.
- **Resolution, Filtering, Pagination & Bounded Caching**:
  - `Resolve` filters by namespace, service, version, zone, region, protocol, endpoint name, and metadata keys/values, with deterministic cursor pagination (`Limit`, `Cursor`, `NextCursor`).
  - `CachingResolver` bounds cache size (`MaxEntries` with LRU eviction) and lifetime (`TTL`, `NegativeTTL`, and explicit opt-in `AllowStaleOnError` + `MaxStaleTTL`), exposing `FreshnessInfo` (`SourceAuthoritative`, `SourceCacheFresh`, `SourceCacheStale`) and distinguishing authoritative empty results (`ErrNoEligibleEndpoints`) from authority failures (`ErrAuthorityUnavailable`, `ErrStaleDataExpired`).
- **Gap-Free Change Observation (`Watch`)**:
  - Streams ordered `WatchEvent` notifications (`EventSnapshot`, `EventRegistered`, `EventUpdated`, `EventDraining`, `EventWithdrawn`, `EventExpired`, `EventDeregistered`, `EventRemovedFromFilter`, `EventResyncRequired`).
  - Consumers using filters (`EligibilityOnly: true`, `Zone`, `Version`, `Metadata`) receive `EventRemovedFromFilter` whenever an instance transitions out of their result set (e.g., enters `LifecycleDraining` or `ReadinessUnready`).
  - Slow consumers never block registry mutations; if a watcher's bounded buffer fills, it receives `EventResyncRequired` (`Reason: "slow_consumer_lag"`) and closes with `ErrWatchLagged`.
- **Active Probing & SSRF Defense (`Prober`)**:
  - Optional, explicitly started HTTP/TCP prober with bounded concurrency, per-probe timeouts, anti-flapping thresholds (`FailureThreshold`, `SuccessThreshold`), and `DestinationPolicy` protecting against SSRF (`169.254.169.254`, link-local, multicast, unspecified), dangerous infrastructure ports, HTTP redirects, and DNS rebinding.
- **Authenticated & Authorized Network Control Plane (`Server` & `Client`)**:
  - HTTP/1.1 & HTTP/2 JSON control endpoints and streaming NDJSON/SSE `Watch` endpoint protected by `TokenAuthenticator`, `HMACAuthenticator` (with replay nonce cache), `MTLSAuthenticator`, and `ScopedAuthorizer` (`RoleAdmin`, `RoleRegistrar`, `RoleReader`, `RoleDiagnostics`).
- **Locality-Aware & Allocation-Optimized Rendezvous Sharding (`v0.2.0`, `sharding_router.go`)**:
  - `SelectRendezvousInstances` streams `(shardKey, '|', id)` directly into FNV-1a 64-bit + SplitMix64 with zero heap string concatenation, using an $O(N)$ single-allocation fast path for `topK == 1` and `slices.SortFunc` for `topK > 1`.
  - `SelectZoneAwareRendezvous` and `SelectZoneAwareInstances` perform logarithmic Weighted HRW selection within `localZone` when at least `minLocalHealthyRatio` of local candidates are eligible, gracefully spilling over across all eligible zones during a zone brownout.
- **Single-Writer Persistence Fencing & Offline Diagnostics (`v0.2.0`, `persistence.go`, `flock_unix.go`, `flock_other.go`)**:
  - `NewFileStore` acquires an exclusive non-blocking `LOCK` (`syscall.Flock(LOCK_EX|LOCK_NB)` on Unix plus in-process canonical directory fencing), rejecting concurrent writers with `ErrStoreLocked` (`CodePersistenceFailure`) and releasing cleanly on `Close()`.
  - `InspectPersistenceDir` inspects `snapshot.json` CRC32 integrity, epoch/revision metadata, valid WAL frames, and torn crash tail bytes without acquiring `LOCK` or mutating files.

### Consumer Responsibilities (Explicit Non-Goals)
Request routing, load-balancing selection algorithms, connection pooling, circuit breaking, request retries, process supervision, and multi-node distributed consensus (Raft/Paxos/gossip/DNS server) remain consumer responsibilities.

---

## 2. Supported Deployment Modes & Guarantees

| Deployment Mode | Configuration | Guarantees & Restart Semantics |
| --- | --- | --- |
| **1. Process-Local In-Memory** | `NewRegistry()` (`Persistence: nil`) | Linearizable single-process reads/writes, monotonic `Revision`, elapsed-time lease expiration, caller-safe deep copies. In-memory state is lost on process exit; a new `RegistryID` is generated on restart. |
| **2. Single-Authority Networked** | `NewServer(...)` + `NewClient(...)` + `NewAgent(...)` | Exposes a single `Registry` over HTTP/HTTPS. Watchers and `Agent` handles track `RegistryID` and `Epoch`, automatically detecting authority restarts (`ErrRegistryRestarted`) and re-registering owned instances while preserving local `Readiness` and `Lifecycle` state. Single-authority guarantees are never represented as cluster-wide guarantees. |
| **3. Single-Authority Persistent** | `NewRegistry(RegistryConfig{Persistence: fileStore})` | CRC-32 framed WAL (`wal.log`) + atomic snapshot (`snapshot.json`) with configurable `SyncOnWrite` (`fsync`). Truncates incomplete crash tail frames on recovery (`TruncateCorruptTail: true`), increments `Epoch`, caps remaining lease TTL (`RecoveryLeaseCap`), and **marks restored records `ReadinessUnknown` (`MarkUnreadyOnRestore: true`) so persisted records never become eligible merely because they were loaded from disk**. |

---

## 3. Wire Protocol (`/v1/*`)

All POST endpoints enforce `http.MaxBytesReader` (`MaxRequestBodyBytes`, default 64 KiB) and strict JSON decoding (`DisallowUnknownFields()`). Responses include `X-Discovery-Registry-Id` and `X-Discovery-Epoch` headers.

| Method & Path | Operation | Description |
| --- | --- | --- |
| `POST /v1/register` | `OpRegister` | Registers, idempotently replays, or replaces an `Instance`. |
| `POST /v1/renew` | `OpRenew` | Renews an active lease by `(Namespace, Service, InstanceID, LeaseID, Generation)`. |
| `POST /v1/update` | `OpUpdate` | Updates `Lifecycle`, `Readiness`, `Liveness`, `Weight`, `Endpoints`, or `Metadata`. |
| `POST /v1/deregister` | `OpDeregister` | Removes an owned registration matching `LeaseID` and `Generation`. |
| `GET/POST /v1/resolve` | `OpResolve` (`+OpDiagnostics` if `include_ineligible=true`) | Resolves matching instances with cursor pagination and `FreshnessInfo`. |
| `GET /v1/instance` | `OpGet` | Inspects a single instance record (with sensitive metadata redacted). |
| `GET /v1/services` | `OpList` | Lists service summaries in a namespace with cursor pagination. |
| `GET /v1/watch` | `OpWatch` | Streams ordered `WatchEvent` messages as NDJSON (`application/x-ndjson`) or SSE (`text/event-stream`). |
| `GET /v1/metrics` | `OpDiagnostics` | Returns a point-in-time `MetricsSnapshot`. |

---

## 4. Configuration & Default Resource Bounds (`DefaultLimits()`)

| Parameter | Default | Purpose |
| --- | --- | --- |
| `MaxServices` | `1024` | Maximum distinct `(Namespace, Service)` pairs |
| `MaxInstancesPerService` | `256` | Maximum instances per service |
| `MaxTotalInstances` | `10000` | Maximum total instances across the registry |
| `MaxEndpointsPerInstance` | `16` | Maximum endpoints per instance |
| `MaxMetadataKeys` | `32` | Maximum metadata keys (`<= 64B` key, `<= 512B` value, `<= 4096B` total) |
| `MinTTL` / `DefaultTTL` / `MaxTTL` | `1s` / `30s` / `24h` | Allowed lease duration bounds |
| `MaxWatchers` / `WatcherBufferSize` | `256` / `64` | Active watch subscriber and per-subscriber buffer bounds |
| `MaxWatchHistory` | `2048` | Retained transitions in the revision ring buffer for cursor replay |
| `MaxPageSize` | `250` | Maximum items returned per `Resolve` or `ListServices` page |
| `MaxRequestBodyBytes` | `65536` (64 KiB) | Maximum HTTP control-plane request payload size |
| `MaxConcurrentRequests` | `512` | Maximum concurrent non-watch HTTP control-plane requests |
| `RejectSensitiveMetadata` | `true` | Rejects metadata keys matching `secret`, `password`, `token`, `api_key`, `credential`, etc. |
| `AllowUnspecifiedAddr` | `false` | Rejects wildcard listener bindings (`0.0.0.0`, `::`) as advertised endpoint addresses |

---

## 5. Verification Commands

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench=. -benchmem -run=^$ ./...
```
