// Package discovery provides RawGo's zero-dependency service registration,
// endpoint discovery, lease management, change observation, and endpoint
// lifecycle primitive (github.com/ericsonweah/rawgo/primitives/discovery).
//
// # Product Boundary & Responsibilities
//
// Package discovery owns:
//   - Service catalog organization (namespaces, services, instances, multi-endpoint records, bounded metadata).
//   - Instance registration with ownership tokens, monotonic generation fencing, and idempotent retry reconciliation.
//   - Bounded TTL leases with elapsed-time expiry authority and strict protection against reviving expired leases via late renewals.
//   - Orthogonal lifecycle facts: registration existence, lease validity, liveness, readiness, and administrative lifecycle state (active, draining, withdrawn).
//   - Endpoint resolution with eligibility policy enforcement, multi-attribute filtering, deterministic cursor pagination, and bounded client-side caching with explicit freshness metadata.
//   - Gap-free change observation (Watch) with initial snapshot + revision-ordered delta streaming, filtered removal notifications, slow-consumer eviction, and explicit resynchronization signaling.
//   - Optional active health/readiness probing with bounded concurrency, anti-flapping thresholds, and SSRF / DNS-rebinding destination policy protection.
//   - Authenticated and authorized HTTP/HTTPS network control plane (Token, HMAC-SHA256, and mTLS authentication; namespace/service/owner authorization).
//
// Request routing, load-balancing selection, connection pooling, circuit breaking,
// retries, process supervision, and cluster orchestration remain consumer responsibilities.
//
// # Supported Deployment Modes & Guarantees
//
//  1. Process-Local In-Memory Mode (*Registry with Persistence == nil):
//     Provides linearizable single-process reads and mutations, monotonic catalog
//     revisions, and elapsed-time lease expiration. On process restart, in-memory
//     records are lost and a new RegistryID is generated so watchers and agents
//     immediately detect authority replacement (ErrRegistryRestarted) and re-register.
//
//  2. Single-Authority Networked Mode (*Server + *Client + *Agent):
//     Exposes a single *Registry over HTTP/1.1 or HTTP/2 (JSON control requests and
//     NDJSON/SSE watch streams). Guarantees match the backing *Registry across network
//     processes, subject to network reachability and client timeout ambiguity.
//     Single-authority guarantees are never represented as multi-node cluster guarantees.
//
//  3. Single-Authority Persistent Mode (*Registry with *FileStore):
//     Persists catalog mutations to a CRC-32 framed write-ahead journal and atomic
//     snapshot file. On recovery, records are loaded with an incremented Epoch, and
//     persisted instances do NOT automatically become eligible merely because they were
//     loaded: expired leases remain expired, and When RequireRenewalOnRestore or
//     MarkUnreadyOnRestore is enabled (default), instances require post-restart renewal
//     or readiness confirmation before re-entering eligible resolution results.
package discovery
