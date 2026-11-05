# RawGo

**RawGo** is a cohesive, 100% zero-third-party-dependency, batteries-included full-stack application ecosystem for Go. It provides self-contained standalone primitives and an opinionated MVC framework (`rawgo.local/mvc`) composed directly from those same primitives through their public APIs.

---

## Durable Engineering Progress Record & Documentation

- **[Engineering Progress Record & Capability Ledger](docs/PROGRESS_RECORD.md)** — Canonical record of architecture decisions, module inventory, 25-capability scope ledger, verification evidence, negative-path matrix results, limitations, and continuation state.
- **[RawPress Forge -> RawGo Capability Map & Boundary Architecture](docs/FORGE_CAPABILITY_MAP.md)** — Maps multi-tenant infrastructure provisioning and zero-downtime deployment requirements to general-purpose RawGo primitives (`primitives/queue` `v0.2.0`), MVC operational lifecycle orchestration (`mvc/operations_lifecycle.go`), and the `examples/rawpress-forge` reference application.
- **[Architecture & Module Boundaries](docs/ARCHITECTURE.md)** — Detailed specification of the standalone primitive independence guarantees, native Go contracts, MVC composition model, and local module resolution.
- **[Verification & Qualification Guide](docs/VERIFICATION.md)** — Reproducible commands for isolated primitive verification (`GOWORK=off GOPROXY=off`), race detection, dependency auditing, and end-to-end reference workflow checks.
- **[Standing Project Policy](AGENTS.md)** | **[Active Assignment](RAWGO_ANTIGRAVITY_ASSIGNMENT.md)** | **[Acceptance Criteria](RAWGO_ACCEPTANCE_CRITERIA.md)**

---

## Non-Negotiable Architectural Principles

1. **Zero Third-Party Dependencies**: All RawGo source, runtime, tests, generators, examples, and frontend assets use only the Go standard library/toolchain (`go1.27.3`) and native vanilla HTML, CSS, and JavaScript. No `golang.org/x/...` packages, npm packages, bundlers, or vendored third-party code are used.
2. **Independent, Self-Contained Primitives**: Every standalone primitive under `primitives/<name>` is an independent Go module with zero `require` directives. No primitive imports or depends on another RawGo primitive, a shared RawGo runtime, or MVC infrastructure.
3. **Native Go Interoperability**: Integration boundaries use standard Go contracts (`http.Handler`, `context.Context`, `io.Reader`, `io.Writer`, `log/slog`, `io/fs`) and focused consumer-defined interfaces.
4. **MVC Through Composition**: The `mvc` module (`rawgo.local/mvc`) composes the standalone primitives through their public APIs without forking primitive implementations.
5. **Explicit Resource Lifecycle**: Importing any primitive never starts background goroutines, opens network sockets, or mutates global application state. Resources start and stop explicitly with `context.Context` propagation.

---

## Repository Structure

```text
RawGo/
├── primitives/
│   ├── dotenv/       # Environment-file parser, ${VAR} resolver, .env* layering, .env.example & redaction
│   ├── config/       # Lock-free hierarchical config: JSON/FS/Env/Flags, struct decode, validation, taint & atomic reload
│   ├── observe/      # Redacting slog logger, correlation IDs, metrics & health checks
│   ├── monitor/      # Dimensional APM, W3C tracing, runtime/metrics, multi-tier probes, SLOs, alerts & dashboard
│   ├── validation/   # High-performance struct/schema/fluent validation engine, 0-alloc formats, cross-field & i18n
│   ├── support/      # Generic collections, 0-alloc iter.Seq, acronym case/slug, dot-path maps, Optional, Pipeline & concurrency
│   ├── helpers/      # Ergonomic strings/tokenization, overflow-safe math & Welford stats, business-day time, slice diff & URL/path helpers
│   ├── cicd/         # CI/CD DAG planner, matrix builds, approval gates, SHA-256 artifacts, SLSA provenance & Canary/Blue-Green rollback
│   ├── http/         # Standalone HTTP/1.1 & HTTP/2 server, dynamic TLS/mTLS, radix routing, strict JSON, CORS, uploads, SSE & metrics
│   ├── tcp/          # Standalone TCP server & pooled multiplexed client, Envelope v1 wire protocol, TLS/mTLS, slow-peer defense & replay safety
│   ├── udp/          # Standalone UDP server & client, Envelope v1 wire protocol, stateless cookie challenge, anti-amplification, AEAD & fragmentation
│   ├── ws/           # Standalone RFC 6455 & RFC 7692 WebSocket server, Go client & vanilla JS browser client, bidirectional RPC, rooms & presence
│   ├── security/     # Browser/HTTP security, BREACH CSRF, CSP nonces, CORS, 32-shard rate/concurrency limits, webhooks, SSRF guard & crypto
│   ├── session/      # 32-shard bounded MemoryStore, cross-process FileStore, ContextKVStore, AES-GCM cookies, tombstones & CSRF
│   ├── router/       # Polymorphic HTTP/WS/TCP/UDP router: ServeMux interop, Laravel MVC, RFC 6455 WS, framed TCP & pooled UDP
│   ├── store/        # Durable ACID WAL transactional document/table store & schema migrations
│   ├── bson/         # BSON 1.1 & Extended JSON v2 engine: all 21 types, Decimal128, ObjectID, 0-alloc Raw & codecs
│   ├── hash/         # Cryptographic digests, BLAKE2b, Argon2id/PBKDF2 passwords, HMAC/MACRing, HKDF & FS manifests
│   ├── jwt/          # Standalone JWT/JWS/JWK/JWKS primitive: 14 algs, RFC 8725/9068/9864 policy, PEM/JWK, rotation & RemoteJWKS
│   ├── auth/         # Standalone AuthN/AuthZ primitive: Argon2id/PBKDF2, MFA TOTP + recovery codes, challenges, API keys, OIDC & Gate
│   ├── access/       # Standalone AuthZ engine: scoped RBAC DAG, ABAC, ownership, ReBAC hierarchies, delegation & 16-shard epoch cache
│   ├── faker/        # Standalone deterministic synthetic data, 6-locale catalog, Factory[T], struct tags, relational dataset & streaming
│   ├── rawmongo/     # Standalone MongoDB OP_MSG driver, SCRAM-SHA-256, pooling, SDAM, ACID txns & generic ORM
│   ├── cache/        # 64-shard L1/L2 cache: TinyLFU/LRU/LFU/FIFO, CAS, SWR, FileBackend, AES-GCM & HTTP ETag
│   ├── redis/        # Standalone RESP2/RESP3 Redis client: pooling, TLS/ACL, Streams, Pub/Sub, Sentinel & 16384-slot Cluster
│   ├── view/         # Isomorphic Laravel Blade & html/template engine, @live directives & @rawgo/reactive bridge
│   ├── sdspa/        # Standalone Server-Driven SPA primitive: multi-outlet partial HTML, forms, prefetch & SSE OOB
│   ├── queue/        # Durable background job queue (v0.2.0): fenced leases, active cancellation, external effect reconciliation & event replay
│   ├── event/        # Priority-ordered sync/async event bus with lifecycle management
│   ├── realtime/     # Native SSE broker, RFC 6455 WebSockets & legacy LiveHub compatibility
│   ├── live/         # Standalone server-driven Live Components, vanilla JS/CSS morpher, WS/SSE/HTTP/Form transports
│   ├── mail/         # RFC 5322/MIME composer, DKIM Ed25519/RSA, pooled ESMTP+STARTTLS/AUTH, MailQueue & DSN bounces
│   ├── notify/       # Multi-channel notification dispatcher & durable per-user notification inbox
│   ├── storage/      # Multi-disk VFS, symlink-safe LocalDisk, CAS, AES-GCM, QuotaDisk, VersionedDisk, SyncDisk & S3 SigV4
│   ├── microservice/ # Distributed services: contracts, discovery, LB, circuit breaker, bulkhead, mTLS/HMAC, EventBroker & Sagas
│   ├── phone/        # International E.164/numbering-plan intelligence (52 regions), validation, formatting, OTP & SMS/Voice
│   ├── payment/      # Standalone payment & billing engine: exact Money (28 ISO currencies), Stripe/PayPal/Deterministic, webhooks, subscriptions & reconciliation
│   └── pm/           # Standalone OS process manager & supervisor: 11-state lifecycle, DAG startup, probes, backoff/crash-loop guard, log rotation & control plane
├── frontend/
│   └── reactive/     # @rawgo/reactive v2.1.0: 100% zero-dependency isomorphic JS reactivity, SSR, hydration & Live v2
├── mvc/              # Integrated MVC framework & CLI tooling (cmd/rawgo) composed from primitives
└── examples/
    ├── standalone-showcase/  # Ordinary Go app consuming primitives directly without MVC
    ├── live-showcase/        # All standalone rawgo-live interactive demonstrations (zero MVC/sibling deps)
    ├── sdspa-showcase/       # Standalone rawgo-sdspa ordinary Go net/http showcase (zero MVC/sibling deps)
    ├── routes-showcase/      # Standalone rawgo-routes polymorphic HTTP/WS/TCP/UDP showcase (zero MVC/sibling deps)
    ├── redis-showcase/       # Standalone rawgo-redis ordinary Go checkout, Streams worker, lock & rate-limit showcase
    ├── cache-showcase/       # Standalone rawgo-cache ordinary Go net/http catalog, FileBackend & AES-GCM showcase
    ├── dotenv-showcase/      # Standalone rawgo-dotenv layered .env, .env.example & redacted slog/HTTP showcase
    ├── config-showcase/      # Standalone rawgo-config layered JSON/Env/FlagSet, struct decode, taint & hot-reload showcase
    ├── bson-showcase/        # Standalone rawgo-bson BSON 1.1, Decimal128, 0-alloc Raw, ExtJSON v2 & stream showcase
    ├── rawmongo-showcase/    # Standalone rawgo-rawmongo MongoDB wire driver, ORM, relations, aggregation & ACID txns showcase
    ├── hash-showcase/        # Standalone rawgo-hash Argon2id upgrade, W3C SRI, MACRing, HKDF & FS manifest showcase
    ├── jwt-showcase/         # Standalone rawgo-jwt Ed25519 rotation, JWKS, RemoteJWKSSource, token pairs & middleware showcase
    ├── session-showcase/     # Standalone rawgo-session bounded sharded store, regeneration, BREACH CSRF & step-up auth showcase
    ├── auth-showcase/        # Standalone rawgo-auth browser login, MFA enrollment/AAL2, opaque API keys & multi-tenant Gate showcase
    ├── access-showcase/      # Standalone rawgo-access scoped RBAC, ownership, ReBAC folder hierarchy, collection filtering & job guards
    ├── faker-showcase/       # Standalone rawgo-faker deterministic profiles, parallel Factory[T], relational dataset & CSV/JSONL streaming
    ├── fs-showcase/          # Standalone rawgo-fs LocalDisk, CASDisk, EncryptedDisk, QuotaDisk, VersionedDisk, SyncDisk & S3 SigV4 showcase
    ├── mail-showcase/        # Standalone rawgo-mail templates, DKIM Ed25519, pooled STARTTLS ESMTP, MailQueue & DSN bounces showcase
    ├── microservice-showcase/# Standalone rawgo-microservice discovery, mTLS/HMAC, circuit breaker, EventBroker & Saga showcase
    ├── phone-showcase/       # Standalone rawgo-phone 52-region E.164 parsing, disambiguation, OTP verification & HTML form showcase
    ├── monitor-showcase/     # Standalone rawgo-monitor dimensional metrics, W3C tracing, runtime/health, SLOs, alerts & dashboard
    ├── validator-showcase/   # Standalone rawgo-validator compiled struct/map schemas, cross-field, dive & context rules showcase
    ├── support-showcase/     # Standalone rawgo-support generic collections, 0-alloc iter.Seq, Pipeline & concurrency showcase
    ├── helpers-showcase/     # Standalone rawgo-helpers checked math, Welford stats, business days, URL redaction & safe paths showcase
    ├── cicd-showcase/        # Standalone rawgo-cicd matrix DAG, webhook HMAC verification, SHA-256 artifacts & SLSA provenance showcase
    ├── http-showcase/        # Standalone rawgo-http server, strict JSON API, safe HTML, CORS, multipart uploads, SSE & graceful drain showcase
    ├── tcp-showcase/         # Standalone rawgo-tcp raw stream, Envelope v1 multiplexed RPC, mTLS authz, uncertain outcome & binary opcode showcase
    ├── udp-showcase/         # Standalone rawgo-udp raw & Envelope v1 datagrams, cookie challenge, anti-amplification, fragmentation & discovery showcase
    ├── ws-showcase/          # Standalone rawgo-ws RFC 6455 & RFC 7692 server/client, bidirectional RPC, rooms, presence & browser JS client showcase
    ├── security-showcase/    # Standalone rawgo-security CSP nonces, BREACH CSRF, CORS, sharded rate/concurrency limits, webhooks, SSRF & upload guards
    ├── payment-showcase/     # Standalone rawgo-payment exact Money allocation, manual/partial capture, uncertain outcome reconciliation, webhooks & subscriptions
    ├── pm-showcase/          # Standalone rawgo-pm multi-wave dependency DAG, dynamic scaling, rolling restart, live SIGHUP reload & authenticated control plane
    ├── rawpress-forge/       # First-party multi-tenant server provisioning & zero-downtime site release orchestration reference app
    └── opsboard/             # Full-stack MVC reference application (Incident & Project Operations)
```

---

## Quick Verification Commands

```sh
# 1. Verify every standalone primitive in complete isolation (no workspace, no proxy, temp copy)
sh scripts/verify_isolation.sh

# 2. Run all unit, integration, concurrency (-race), and negative-path tests across all modules
sh scripts/verify_all.sh

# 3. Run the RawGo CLI enterprise security, dependency, redaction & handoff auditor
cd mvc && GOWORK=off go run ./cmd/rawgo audit --root ..

# 4. Inspect built-in MVC routes or OpsBoard application routes
cd mvc && GOWORK=off go run ./cmd/rawgo routes
cd examples/opsboard && GOWORK=off go run ./cmd/opsboard routes

# 5. Run the flagship MVC application (OpsBoard)
cd examples/opsboard && GOWORK=off go run ./cmd/opsboard
```
