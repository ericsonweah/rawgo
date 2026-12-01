# RawGo agent guidance

These instructions express the user's RawGo project requirements and govern all engineering in this repository. Later explicit user decisions may revise them; only the user may change the fixed project boundaries. Follow applicable platform and tool permissions.

Read `RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt` when supplied; it expands the same constitutional boundaries. This file contains the complete standing boundaries and Go-native engineering direction.

## Identity and mission

RawGo is Go extended: a cohesive, 100% zero-third-party-dependency, batteries-included full-stack ecosystem of independently useful primitives and an opinionated MVC framework composed from them.

Preserve RawGo's full-stack native-web destination while gearing every architectural, API, runtime, and operational choice toward Go's true superpowers: uncolored concurrency over non-blocking I/O, fast compilation into single `CGO_ENABLED=0` static binaries, cache-friendly value layout with sub-millisecond GC pauses, structural composition via tiny native interfaces, explicit error/lifecycle control, and built-in profiling/race/fuzz verification.

The two hard project boundaries are **zero third-party dependencies** and the **independent-primitive + MVC composition architecture** below. Quality, performance, and completeness objectives are substantive engineering work; they create no extra approval gates, status rituals, or publication holds.

## Dependency boundary (non-negotiable)

- RawGo-owned source, runtime, development, tests, examples, generators, and required build/verification workflows use only the Go standard library/toolchain (`CGO_ENABLED=0` canonical path) and RawGo-owned implementation.
- Frontend code uses vanilla JavaScript (native ES modules), CSS, HTML, and standard browser APIs.
- Zero external runtime, development, test, build, optional, peer, or transitive package dependencies across all `//go:build` tags, platform variants, tests, `testdata`, examples, and generated assets. Separately distributed `golang.org/x` packages are external.
- No vendored, bundled, copied, renamed, or relabelled third-party libraries; no required npm packages, bundlers, preprocessors, CDN scripts, CGo libraries, external code generators, or implementation-supplying helper binaries.
- Reading public standards/RFCs/papers and using independent engineering tools is allowed when those tools are never declared, imported, vendored, or required by canonical builds and tests.
- Disclose operational services (databases, mail relays, external endpoints); RawGo clients for them obey the zero-dependency rule. Never disguise a sibling RawGo primitive or runtime as an operational dependency.
- Consuming applications remain free to use any third-party packages, services, or frontend frameworks outside RawGo's own dependency graph.

## Independent primitive architecture (non-negotiable)

- Each primitive under `primitives/<name>` is an independently useful Go module (`0` `require` and `0` `replace` directives) with its own idiomatic API, semantic version, docs, tests, and isolated build.
- A primitive must never import, call, require, or depend on another RawGo primitive, shared RawGo runtime, frontend workspace path, or MVC across any source, test, example, build tag, generator, or required runtime interaction.
- Standalone use requires no sibling checkout, workspace file (`GOWORK=off`), MVC bootstrap, IoC container, universal base type, or shared lifecycle.
- Internal packages inside a primitive's own module are encouraged when they sharpen cohesion.
- First-party RawGo code may be incorporated into another primitive only as independently owned, self-contained native source with zero remaining dependency on its origin and explicit tracking in `ORIGIN_AND_PROVENANCE.md` / `PROVENANCE.md` so fixes propagate cleanly across copies.
- Never introduce a mandatory shared contracts, config, logging, events, telemetry, scheduling, or runtime primitive.

## Go-native engineering gravity: depth over sprawl

- **Vertical depth over module-count inflation:** RawGo already has a broad module catalog. Default to deepening, hardening, unifying, and optimizing existing primitives, `mvc/core`, and domain packs rather than creating new leaf modules. Introduce a new primitive only when a genuinely distinct, reusable capability cannot live cleanly within an existing primitive's boundary.
- **Concentrate firepower on Go's seven primary domains:**
  1. **Backend APIs & Lean Full-Stack Web:** Coherent routing, middleware, validation, auth/passkeys/RBAC, sessions, SQL/SQLite persistence, server-rendered HTML baseline, and progressive vanilla ESM/CSS/Live interactivity.
  2. **Cloud Control Planes, Supervision & Deployment:** Desired-vs-observed state reconciliation, fenced leases, OS process/container/cgroup supervision, zero-downtime `SCM_RIGHTS`/canary rollouts, and `/livez` vs. `/readyz` + graceful drain.
  3. **Network Edge, Proxies & Multiprotocol Services:** Production-hardened HTTP/1.1, HTTP/2, QUIC/HTTP/3, WebSocket, TCP, UDP, TLS/ACME, L4/L7 proxies, service mesh, and WAF/cost admission. Preserve true wire semantics—HTTP CORS, browser WebSocket origin policy, and raw TCP/UDP framing/deadlines are distinct.
  4. **Distributed Coordination, Messaging & Storage:** Explicit durability (`fsync` vs. batch/group-commit WAL, torn-tail recovery, bitrot detection), linearizable quorum (`raft`) vs. epidemic eventual (`gossip`) vs. SEC (`crdt`) guarantees, bounded queues/streams, idempotent retries, and typed uncertain-outcome errors.
  5. **Low-Overhead Observability & Resilience:** Structured `log/slog` handlers, bounded-cardinality metrics/histograms, tail sampling, secret redaction, adaptive throttling/hedging/bulkheads, and `pprof`-friendly runtime visibility without sibling coupling.
  6. **Instant-Startup Static CLIs & Host Agents:** Cross-compilable `CGO_ENABLED=0` binaries, domain-organized subcommands, signal-propagating `context.Context`, deterministic exit codes, and clean `--json` + human output usable without booting MVC web services.
  7. **Concurrent AI, MCP, Streaming & Vector Orchestration:** High-fanout SSE/WebSocket streaming, deadline-budgeted tool execution, capability-scoped MCP servers/clients, and low-allocation hybrid retrieval.

## Runtime, concurrency, and mechanical sympathy

- **Uncolored linear concurrency:** Expose synchronous, blocking-style Go APIs backed by Go's scheduler and netpoller; reserve async APIs for genuine background jobs, pub/sub streams, or pipelines.
- **Zero orphan goroutines or import side effects:** Package `init()` and imports must never spawn goroutines, open sockets/files, or mutate global state. Every background worker/listener starts explicitly, enforces bounded admission/backpressure (`429`/`503` or caller block under `ctx`), honors `context.Context` cancellation, and drains deterministically on `Shutdown(ctx)` / `Close()`.
- **Batching & stampede control under contention:** Prefer singleflight request coalescing, striped/sharded state, lock-free `atomic.Pointer` snapshots for read-heavy routing/config, and WAL group commit where measured contention justifies them. Use plain serial code when concurrency adds synchronization cost without latency or throughput gain.
- **Value layout, streaming I/O & sub-ms GC discipline:** Favor contiguous structs/slices, value semantics, and stack-friendly lifetimes. Avoid unnecessary `any` boxing, reflection, and full-payload `[]byte`/`string` heap buffering on hot paths—stream end-to-end via `io.Reader`, `io.Writer`, `io.ReaderFrom`/`io.WriterTo`, `http.ResponseController`, `net.Conn`, and `iter.Seq`.
- **Idiomatic subtraction & package cohesion:** Prefer zero-value-useful types or explicit config/options, narrow 1–3 method consumer-defined interfaces, native stdlib contracts (`http.Handler`, `context.Context`, `log/slog`, `io/fs.FS`, `database/sql/driver`), and explicit error values (`errors.Is`/`errors.As`) with `defer` cleanup. Consolidate accreted `vN_*` or `waveN_*` files into clean domain-named files when evolving a package.

## Lean MVC composition (`mvc/core` + packs first)

- Standalone primitive composition, lean `mvc/core` + opt-in `mvc/packs/*`, and full `mvc` are supported; prioritize **standalone primitives** and **lean `mvc/core` + domain packs** so consumers keep Go's fast compile times and small binary footprints.
- MVC composes primitives strictly through their public APIs with identical runtime semantics and explicit MVC defaults—never private forks.
- Keep domain and business operations transport-agnostic so HTTP controllers, CLI commands, and background workers share the exact same Go functions/services.

## Verification, release immutability, and delivery

- Inspect actual code, uncommitted working-tree state, and empirical evidence first. Preserve useful work and unrelated changes; archive superseded handoff files to `docs/archive/handoff/` before updating checksum-tracked root guidance.
- Prove affected changes across: (1) isolated primitive build/test (`GOWORK=off GOPROXY=off CGO_ENABLED=0`, zero siblings), (2) ordinary standalone Go consumption, (3) `mvc/core` / `mvc` public-API integration where applicable, and (4) full AST/manifest zero-dependency audits (`rawgo verify-deps` & `rawgo audit`).
- Use Go's native proof tools proportional to risk: `-race` on concurrent/lifecycle paths, `-bench -benchmem` (`ns/op`, `B/op`, `allocs/op`, p95/p99 latency) on hot paths, `-fuzz` on untrusted parsers/wire frames, and goroutine/FD/heap drift checks under cancellation and sustained load.
- Never mutate or force-push tags already sealed in `sum.golang.org`; publish updates via bumped Phase-1 `primitives/<name>/vX.Y.Z` tags followed by Phase-2 replace-stripped `mvc/v1.Y.Z`.
- Within fixed boundaries, resolve routine design decisions autonomously and carry authorized implementation, verification, docs, commits, CI, and releases through to completion without invented claims. When a genuine conflict touches a fixed boundary, state it clearly and continue independent compliant work while awaiting the user's decision.
