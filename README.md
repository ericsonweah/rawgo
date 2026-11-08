# RawGo

**RawGo** is a cohesive, 100% zero-third-party-dependency, batteries-included full-stack application ecosystem for Go. It provides self-contained standalone primitives and an opinionated MVC framework (`rawgo.local/mvc`) composed directly from those same primitives through their public APIs.

---

## Durable Engineering Progress Record & Documentation

- **[Engineering Progress Record & Capability Ledger](docs/PROGRESS_RECORD.md)** — Canonical record of architecture decisions, module inventory, 25-capability scope ledger, verification evidence, negative-path matrix results, limitations, and continuation state.
- **[MVC Authenticated Edit Workflow Implementation & Verification Report](docs/MVC_WORKFLOW_REPORT.md)** — Complete implementation and Prompt 2 acceptance report for the Laravel-inspired, Go-native RawGo MVC authenticated edit workflow (`incidents.edit` / `incidents.update`, shared Blade partial `partials/incident-preview-card`, CLI `update-incident`, and `net/http` interoperability).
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
│   ├── console/      # Standalone CLI foundation: command trees, deterministic parser, help, bash/zsh/fish completion, LIFO cleanup & JSON/NDJSON
│   ├── css/          # Standalone native CSS system: @layer cascade, --raw-* light-dark() tokens, coexistence scopes, theme generator, minifier & HTTP handler
│   ├── assets/       # Standalone asset system: symlink-safe Dir/FS sources, ES module/CSS graph rewriter, W3C SRI, RFC 9110/9111 ETag/Range/gzip & rollback
│   ├── highlight/    # Standalone syntax highlighter: 8 languages (Go/HTML+JS+CSS+Blade/CSS/JS/JSON/Shell/SQL/Text), byte-exact spans, accessible HTML & light-dark() CSS/JS
│   ├── observe/      # Redacting slog logger, correlation IDs, metrics & health checks
│   ├── logger/       # Standalone structured logging primitive: slog.Handler, 100% recursive redaction,RotatingFileSink & RingSink
│   ├── monitor/      # Dimensional APM, W3C tracing, runtime/metrics, multi-tier probes, SLOs, alerts & dashboard
│   ├── telemetry/    # Standalone OTel-compatible distributed tracing, W3C traceparent/tracestate, Envelope v1 carriers, OTLP/JSON, waterfall & cluster flamegraphs
│   ├── validation/   # High-performance struct/schema/fluent validation engine, 0-alloc formats, cross-field & i18n
│   ├── support/      # Generic collections, 0-alloc iter.Seq, acronym case/slug, dot-path maps, Optional, Pipeline & concurrency
│   ├── helpers/      # Ergonomic strings/tokenization, overflow-safe math & Welford stats, business-day time, slice diff & URL/path helpers
│   ├── cicd/         # CI/CD DAG planner, matrix builds, approval gates, SHA-256 artifacts, SLSA provenance & Canary/Blue-Green rollback
│   ├── html/         # Standalone HTML5 document/fragment/element builder, accessible forms/tables, context-aware escaping, allowlist sanitizer & html/template interop
│   ├── mime/         # Standalone MIME & media-type system: RFC 6838/9110 types, IANA registry, ZIP/container sniffing, i18n headers, Accept negotiation, multipart & MIME bodies
│   ├── http/         # Standalone HTTP/1.1 & HTTP/2 server, dynamic TLS/mTLS, radix routing, strict JSON, CORS, uploads, SSE & metrics
│   ├── tcp/          # Standalone TCP server & pooled multiplexed client, Envelope v1 wire protocol, TLS/mTLS, slow-peer defense & replay safety
│   ├── udp/          # Standalone UDP server & client, Envelope v1 wire protocol, stateless cookie challenge, anti-amplification, AEAD & fragmentation
│   ├── ws/           # Standalone RFC 6455 & RFC 7692 WebSocket server, Go client & vanilla JS browser client, bidirectional RPC, rooms & presence
│   ├── unified/      # Standalone multiprotocol server & client serving HTTP, WebSocket, Custom TCP & UDP concurrently on the exact same IP and port
│   ├── security/     # Browser/HTTP security, BREACH CSRF, CSP nonces, CORS, 32-shard rate/concurrency limits, webhooks, SSRF guard & crypto
│   ├── session/      # 32-shard bounded MemoryStore, cross-process FileStore, ContextKVStore, AES-GCM cookies, tombstones & CSRF
│   ├── router/       # Standalone HTTP router & message dispatcher (v0.2.0): ServeMux/PathValue interop, groups/constraints, TrustedHostPolicy & zero-I/O Dispatcher[M]
│   ├── store/        # Durable ACID WAL transactional document/table store & schema migrations
│   ├── sql/          # Standalone SQL persistence: pure-Go MySQL 8.4/MariaDB 12.3 wire driver, exp PG v3, query builder, Decimal mapper, tx/savepoints & Migrator
│   ├── journal/      # Standalone append-only durable journal: segmented CRC32C Format v1, atomic batches, recovery, checkpoints & retention
│   ├── bson/         # BSON 1.1 & Extended JSON v2 engine: all 21 types, Decimal128, ObjectID, 0-alloc Raw & codecs
│   ├── hash/         # Cryptographic digests, BLAKE2b, Argon2id/PBKDF2 passwords, HMAC/MACRing, HKDF & FS manifests
│   ├── crypto/       # Standalone cryptographic vault: AES-256-GCM, RFC 8439 ChaCha20-Poly1305, XChaCha20-Poly1305, HKDF-SHA256, KeyRing & HMAC blind indexing
│   ├── jwt/          # Standalone JWT/JWS/JWK/JWKS primitive: 14 algs, RFC 8725/9068/9864 policy, PEM/JWK, rotation & RemoteJWKS
│   ├── auth/         # Standalone AuthN/AuthZ primitive (v0.3.0): FIDO2/WebAuthn Passkeys, OAuth2+PKCE SSO, Argon2id/PBKDF2, MFA TOTP, API keys, OIDC & Gate
│   ├── access/       # Standalone AuthZ engine: scoped RBAC DAG, ABAC, ownership, ReBAC hierarchies, delegation & 16-shard epoch cache
│   ├── faker/        # Standalone deterministic synthetic data, 6-locale catalog, Factory[T], struct tags, relational dataset & streaming
│   ├── rawmongo/     # Standalone MongoDB OP_MSG driver, SCRAM-SHA-256, pooling, SDAM, ACID txns & generic ORM
│   ├── cache/        # 64-shard L1/L2 cache: TinyLFU/LRU/LFU/FIFO, CAS, SWR, FileBackend, AES-GCM & HTTP ETag
│   ├── redis/        # Standalone RESP2/RESP3 Redis client: pooling, TLS/ACL, Streams, Pub/Sub, Sentinel & 16384-slot Cluster
│   ├── view/         # Isomorphic Laravel Blade & html/template engine, @live directives & @rawgo/reactive bridge
│   ├── js/           # Standalone browser JS foundation: signals/computed/effects, CSP-safe DOM bindings, allowlist HTML/URL sanitizer, bounded fetch pool, 422 forms & partial swaps
│   ├── sdspa/        # Standalone Server-Driven SPA primitive: multi-outlet partial HTML, forms, prefetch & SSE OOB
│   ├── queue/        # Durable background job queue (v0.3.0): Reserve/RenewLease/Ack/Nack, IdempotencyKey, ReplayJob, Backup & WAL
│   ├── scheduler/    # Standalone scheduling primitive: one-time/delayed/fixed-rate/fixed-delay/cron, IANA TZ + DST, overlap/misfire & WAL
│   ├── event/        # Priority-ordered sync/async event bus with lifecycle management
│   ├── realtime/     # Native SSE broker, RFC 6455 WebSockets & legacy LiveHub compatibility
│   ├── live/         # Standalone server-driven Live Components, vanilla JS/CSS morpher, WS/SSE/HTTP/Form transports
│   ├── mail/         # RFC 5322/MIME composer, DKIM Ed25519/RSA, pooled ESMTP+STARTTLS/AUTH, MailQueue & DSN bounces
│   ├── notify/       # Notification orchestration (v0.2.0): preferences, quiet hours, fallback, uncertainty safety, outbox & inbox
│   ├── push/         # Standalone Web Push primitive (RFC 8030, RFC 8188, RFC 8291 aes128gcm, RFC 8292 VAPID ES256 & SSRF guard)
│   ├── pwa/          # Standalone PWA primitive: W3C manifest, PNG/SVG icons, SW lifecycle/recovery, bounded caching, IndexedDB outbox & Web Push
│   ├── storage/      # Multi-disk VFS, symlink-safe LocalDisk, CAS, AES-GCM, QuotaDisk, VersionedDisk, SyncDisk & S3 SigV4
│   ├── microservice/ # Distributed services: contracts, discovery, LB, circuit breaker, bulkhead, mTLS/HMAC, EventBroker & Sagas
│   ├── discovery/    # Standalone service registration, lease/generation fencing, readiness/liveness/draining lifecycle, Prober, Watch & CachingResolver
│   ├── phone/        # International E.164/numbering-plan intelligence (52 regions), validation, formatting, OTP & SMS/Voice
│   ├── payment/      # Standalone payment & billing engine: exact Money (28 ISO currencies), Stripe/PayPal/Deterministic, webhooks, subscriptions & reconciliation
│   ├── pm/           # Standalone OS process manager & supervisor: 11-state lifecycle, DAG startup, probes, backoff/crash-loop guard, log rotation & control plane
│   ├── rpc/          # Standalone RPC primitive: RawGo-RPC v1 multiplexed binary framing + net/http, contract versions, deadlines/cancel, idempotency & mTLS/HMAC
│   ├── proxy/        # Standalone HTTP/1.1, HTTPS & HTTP/2 reverse proxy: backend pools, routing/rewrites, active/passive health, draining, SSRF guard & SSE/WS upgrades
│   ├── reconcile/    # Standalone state-convergence control loops: per-key single-flight, coalescing, incarnation fencing, backoff/budgets, uncertainty ledger & resync
│   ├── concurrency/  # Standalone bounded task execution, task groups, concurrent pipelines, cancellation, admission control & resource budgets
│   ├── resilience/   # Standalone fault-tolerance policies: context-aware retries, 3-axis uncertain-outcome/replay safety, generation-fenced circuit breakers, bulkheads, rate limiters & HTTP integration
│   ├── colors/       # Standalone terminal color, text styling, nested SGR composition, NO_COLOR/capability policy & terminal-control sanitizer
│   ├── editor/       # Standalone browser & server editing system: Code/Text, CommonMark+GFM Markdown, RichDocument v1 AST, HTML sanitizer, HTTP store & vanilla JS/CSS
│   ├── ai/           # Standalone multi-provider AI interactions (Gemini 3.8 Flash Interactions API, OpenAI Responses, Anthropic Messages), SSE streaming, structured JSON & tool loops
│   ├── search/       # Standalone Okapi BM25F full-text search engine: Unicode analyzer, Porter stemmer, boolean/phrase/prefix/fuzzy queries, facets, XSS-safe <mark> & CRC32 WAL
│   ├── i18n/         # Standalone BCP 47 negotiation, CLDR cardinal/ordinal plurals, ICU MessageFormat, currency/unit/relative-time formatting, RTL/LTR & browser bundles
│   ├── feature/      # Standalone feature flags, SHA-256 progressive rollouts (0..10000 bps), attribute targeting rules, multivariate A/B/n variants & CRC32 WAL
│   ├── vector/       # Standalone HNSW approximate nearest-neighbor vector index, Cosine/Dot/L2 metrics, SQ8 scalar quantization, metadata filters & CRC32 WAL
│   ├── pdf/          # Standalone ISO 32000-1 PDF 1.7 document, invoice & report engine: multi-page layout, Standard 14 Type1 fonts, tables, PNG/JPEG XObject & FlateDecode
│   ├── image/        # Standalone pure-Go image pipeline: bomb guard, Lanczos-3/Bilinear/Nearest resize, crop, EXIF orientation & APP1..APP15 privacy strip, LQIP & LCP markup
│   └── test/         # Standalone testing toolkit: 0-alloc assertions, cycle-safe diffs, SafeTB, ResourceStack, Spy, dual-mode HTTP, synctest/Eventually, golden snapshots, property shrinking & go test -json reporter
├── frontend/         # @rawgo/frontend v1.2.0: 16-package zero-dependency ESM browser runtime (reactive, view, live, events, editor, highlighter, ws-client, pwa, push, helpers, components, sdspa, auth, ai, i18n, feature)
│   └── reactive/     # @rawgo/reactive v2.1.0: 100% zero-dependency isomorphic JS reactivity, SSR, hydration & Live v2
├── mvc/              # Integrated MVC framework & CLI tooling (cmd/rawgo) composed from primitives
└── examples/
    ├── isomorphic-studio/    # Flagship full-stack isomorphic studio: Universal Views, Editor Studio, SchemaValidator, UniversalEventFabric & SQL+NoSQL in Headless Chrome
    ├── standalone-showcase/  # Ordinary Go app consuming primitives directly without MVC
    ├── live-showcase/        # All standalone rawgo-live interactive demonstrations (zero MVC/sibling deps)
    ├── js-showcase/          # Standalone rawgo-js browser foundation (static HTML + ordinary Go net/http showcase)
    ├── css-showcase/         # Standalone rawgo-css native CSS design system, theme scopes, @container table & coexistence showcase
    ├── assets-showcase/      # Standalone rawgo-assets preparation, ES module/CSS rewriting, SRI, ETag/Range/gzip & multi-release rollback showcase
    ├── highlight-showcase/   # Standalone rawgo-code-highlighter multi-language code blocks, HTML+JS+CSS+Blade embedding, line diffs & JSON token inspector showcase
    ├── sdspa-showcase/       # Standalone rawgo-sdspa ordinary Go net/http showcase (zero MVC/sibling deps)
    ├── routes-showcase/      # Standalone rawgo-routes HTTP routing & stdlib WS/TCP/UDP message dispatch showcase (zero MVC/sibling deps)
    ├── redis-showcase/       # Standalone rawgo-redis ordinary Go checkout, Streams worker, lock & rate-limit showcase
    ├── cache-showcase/       # Standalone rawgo-cache ordinary Go net/http catalog, FileBackend & AES-GCM showcase
    ├── dotenv-showcase/      # Standalone rawgo-dotenv layered .env, .env.example & redacted slog/HTTP showcase
    ├── config-showcase/      # Standalone rawgo-config layered JSON/Env/FlagSet, struct decode, taint & hot-reload showcase
    ├── console-showcase/     # Standalone rawgo-console nested command tree, typed flags/args, JSON/NDJSON, LIFO cleanup & completion showcase
    ├── colors-showcase/      # Standalone rawgo-colors terminal colors/attributes, nested SGR restoration, sanitizer & separate stdout/stderr policies showcase
    ├── bson-showcase/        # Standalone rawgo-bson BSON 1.1, Decimal128, 0-alloc Raw, ExtJSON v2 & stream showcase
    ├── rawmongo-showcase/    # Standalone rawgo-rawmongo MongoDB wire driver, ORM, relations, aggregation & ACID txns showcase
    ├── sql-showcase/         # Standalone rawgo-sql pure-Go MySQL/MariaDB driver, FromSQL, Decimal ACID ledger txns, dirty migration recovery & KILL QUERY showcase
    ├── hash-showcase/        # Standalone rawgo-hash Argon2id upgrade, W3C SRI, MACRing, HKDF & FS manifest showcase
    ├── crypto-showcase/      # Standalone rawgo-crypto AES-256-GCM/ChaCha20-Poly1305/XChaCha20-Poly1305 vault, zero-knowledge HMAC blind index & key rotation showcase
    ├── jwt-showcase/         # Standalone rawgo-jwt Ed25519 rotation, JWKS, RemoteJWKSSource, token pairs & middleware showcase
    ├── session-showcase/     # Standalone rawgo-session bounded sharded store, regeneration, BREACH CSRF & step-up auth showcase
    ├── auth-showcase/        # Standalone rawgo-auth browser login, MFA enrollment/AAL2, opaque API keys & multi-tenant Gate showcase
    ├── access-showcase/      # Standalone rawgo-access scoped RBAC, ownership, ReBAC folder hierarchy, collection filtering & job guards
    ├── faker-showcase/       # Standalone rawgo-faker deterministic profiles, parallel Factory[T], relational dataset & CSV/JSONL streaming
    ├── fs-showcase/          # Standalone rawgo-fs LocalDisk, CASDisk, EncryptedDisk, QuotaDisk, VersionedDisk, SyncDisk & S3 SigV4 showcase
    ├── mail-showcase/        # Standalone rawgo-mail templates, DKIM Ed25519, pooled STARTTLS ESMTP, MailQueue & DSN bounces showcase
    ├── notify-showcase/      # Standalone rawgo-notification preferences, quiet hours, fallback, uncertainty safety, batch & outbox showcase
    ├── push-showcase/        # Standalone rawgo-push RFC 8030/8188/8291/8292 Web Push, Service Worker, VAPID rotation & CSRF showcase
    ├── pwa-showcase/         # Standalone rawgo-pwa W3C manifest, SW update/recovery, representation caching, IndexedDB outbox & Web Push showcase
    ├── events-showcase/      # Standalone rawgo-events priority pub/sub, wildcards, typed topics, bounded async & shutdown showcase
    ├── microservice-showcase/# Standalone rawgo-microservice discovery, mTLS/HMAC, circuit breaker, EventBroker & Saga showcase
    ├── discovery-showcase/   # Standalone rawgo-discovery networked control plane, Agent, Watch, Prober, CachingResolver & WAL crash recovery showcase
    ├── phone-showcase/       # Standalone rawgo-phone 52-region E.164 parsing, disambiguation, OTP verification & HTML form showcase
    ├── monitor-showcase/     # Standalone rawgo-monitor dimensional metrics, W3C tracing, runtime/health, SLOs, alerts & dashboard
    ├── telemetry-showcase/   # Standalone rawgo-telemetry W3C traceparent, multi-node waterfall, Brendan Gregg flamegraph SVG & OTLP/JSON showcase
    ├── logger-showcase/      # Standalone rawgo-logger structured JSON/text logging, recursive redaction, rotation & HTTP middleware showcase
    ├── journal-showcase/     # Standalone rawgo-journal event-sourced ledger, checkpoint resume, io.ReadCloser streaming, live follow & retention showcase
    ├── queue-showcase/       # Standalone rawgo-queue durable WAL, Reserve/Ack/RenewLease, IdempotencyKey, ReplayJob & online backup showcase
    ├── scheduler-showcase/   # Standalone rawgo-scheduler cron/interval/one-time, IANA DST gap/fold, overlap/misfire & WAL crash recovery showcase
    ├── validator-showcase/   # Standalone rawgo-validator compiled struct/map schemas, cross-field, dive & context rules showcase
    ├── support-showcase/     # Standalone rawgo-support generic collections, 0-alloc iter.Seq, Pipeline & concurrency showcase
    ├── helpers-showcase/     # Standalone rawgo-helpers checked math, Welford stats, business days, URL redaction & safe paths showcase
    ├── cicd-showcase/        # Standalone rawgo-cicd matrix DAG, webhook HMAC verification, SHA-256 artifacts & SLSA provenance showcase
    ├── html-showcase/        # Standalone rawgo-html HTML5 documents, accessible forms, data tables, fragment context validation & sanitizer showcase
    ├── mime-showcase/        # Standalone rawgo-mime HTTP Accept negotiation, bounded multipart upload inspection, EPUB/ZIP refinement & nested MIME message showcase
    ├── http-showcase/        # Standalone rawgo-http server, strict JSON API, safe HTML, CORS, multipart uploads, SSE & graceful drain showcase
    ├── tcp-showcase/         # Standalone rawgo-tcp raw stream, Envelope v1 multiplexed RPC, mTLS authz, uncertain outcome & binary opcode showcase
    ├── udp-showcase/         # Standalone rawgo-udp raw & Envelope v1 datagrams, cookie challenge, anti-amplification, fragmentation & discovery showcase
    ├── ws-showcase/          # Standalone rawgo-ws RFC 6455 & RFC 7692 server/client, bidirectional RPC, rooms, presence & browser JS client showcase
    ├── unified-showcase/     # Standalone rawgo-unified single-port HTTP + WebSocket + Custom TCP + UDP server, TLS + UDP AES-GCM security & browser showcase
    ├── security-showcase/    # Standalone rawgo-security CSP nonces, BREACH CSRF, CORS, sharded rate/concurrency limits, webhooks, SSRF & upload guards
    ├── payment-showcase/     # Standalone rawgo-payment exact Money allocation, manual/partial capture, uncertain outcome reconciliation, webhooks & subscriptions
    ├── pm-showcase/          # Standalone rawgo-pm multi-wave dependency DAG, dynamic scaling, rolling restart, live SIGHUP reload & authenticated control plane
    ├── rpc-showcase/         # Standalone rawgo-rpc mTLS binary multiplexed framing, HTTP handler interop, contract version negotiation, idempotency & cancel showcase
    ├── proxy-showcase/       # Standalone rawgo-proxy weighted/least-in-flight pools, host/path rewrites, active/passive health, SSE/WebSocket upgrades & live draining showcase
    ├── reconcile-showcase/   # Standalone rawgo-reconcile state convergence, prerequisite wait, uncertain effect healing, drift resync & incarnation fencing showcase
    ├── concurrency-showcase/ # Standalone rawgo-concurrency bounded executor, task groups, ordered/unordered pipelines, resource budgets & stubborn-task fencing showcase
    ├── resilience-showcase/  # Standalone rawgo-resilience uncertain-outcome refusal, verified deduplication replay, generation-fenced breaker, bulkhead, rate limiter & HTTP Retry-After showcase
    ├── editor-showcase/      # Standalone rawgo-editor browser & net/http showcase: Code, CommonMark+GFM Markdown, RichDocument v1, progressive <textarea> form baseline, 409 conflicts & extensions
    ├── ai-showcase/          # Standalone rawgo-ai multi-provider generation, SSE streaming, structured JSON Schema triage & multi-turn tool loop showcase
    ├── search-showcase/      # Standalone rawgo-search Okapi BM25F ranking, boolean/phrase/prefix/fuzzy queries, facets, XSS-safe <mark> & durable WAL showcase
    ├── i18n-showcase/        # Standalone rawgo-i18n BCP 47 negotiation, CLDR plurals, ICU MessageFormat, RTL/LTR & browser bundle showcase
    ├── feature-showcase/     # Standalone rawgo-feature SHA-256 rollout bucketing, targeting rules, multivariate variants & WAL showcase
    ├── vector-showcase/      # Standalone rawgo-vector HNSW nearest-neighbor search, SQ8 quantization, metadata filters & WAL showcase
    ├── pdf-showcase/         # Standalone rawgo-pdf ISO 32000-1 PDF 1.7 invoice/report generation, FlateDecode & stream inspection showcase
    ├── image-showcase/       # Standalone rawgo-image Lanczos-3 resize, LQIP data URI & Core Web Vitals priority <img>/<picture> markup showcase
    ├── test-showcase/        # Standalone rawgo-test assertions, Spy, FakeClock, dual-mode HTTP, golden snapshots, synctest & property shrinking showcase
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

# 5. Run the flagship MVC application (OpsBoard) or the Isomorphic Studio
cd examples/opsboard && GOWORK=off go run ./cmd/opsboard
cd examples/isomorphic-studio && GOWORK=off go run .

# 6. Isomorphic Developer CLI generators, schema exporter, AI/Search inspectors & release rehearsal
cd mvc && GOWORK=off go run ./cmd/rawgo make:universal-view --dir /tmp/uv-demo --name studio.workspace
cd mvc && GOWORK=off go run ./cmd/rawgo make:live --dir /tmp/live-demo --name ProposalCounter
cd mvc && GOWORK=off go run ./cmd/rawgo export:schemas --preset proposal --name articleProposal
cd mvc && GOWORK=off go run ./cmd/rawgo studio --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo ai-inspect --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo search-inspect --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo i18n-inspect --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo feature-inspect --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo vector-inspect --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo pdf-inspect --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo image-inspect --self-test
cd mvc && GOWORK=off go run ./cmd/rawgo release-prepare --self-test
```
