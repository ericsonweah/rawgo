# RawGo agent guidance

These instructions express the user's RawGo project requirements. They apply to work governed by this repository guidance. Later explicit user decisions may revise them; only the user may change the fixed project boundaries. Follow applicable platform and tool permissions.

Read RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt when supplied. It expands the same requirements. This file contains the essential boundaries and remains usable on its own.

## Identity and mission

RawGo is Go extended: a cohesive, 100% zero-third-party-dependency, batteries-included full-stack ecosystem of independent primitives and an opinionated MVC framework composed from them.

Preserve its original full-stack objectives. Add engineering depth around Go's concurrency, compiled execution, simple composition, backend applications, cloud infrastructure, networking, command-line tooling, distributed infrastructure, and operations.

The two hard project boundaries are zero third-party dependencies and the agreed architecture below. Quality and completeness objectives are substantive engineering work; they create no additional project-specific approval gates.

## Dependency boundary

- RawGo-owned source, runtime, development, tests, examples, generators, and required build workflow use only the Go standard library/toolchain and RawGo-owned implementation.
- Frontend code uses vanilla JavaScript, CSS, HTML, and native browser APIs.
- No external runtime, development, test, build, optional, peer, or transitive package dependencies. Separately distributed golang.org/x packages are external packages.
- No vendored, bundled, copied, renamed, or relabelled third-party libraries; no required frontend packages, bundlers, preprocessors, CDN libraries, external generators, CGo libraries, or implementation-supplying helper binaries.
- Reading standards and documentation and using independent engineering tools is compatible with this rule when those tools are not declared, imported, vendored, or required project dependencies. Canonical builds and tests work without them.
- Disclose operational services and accounts. RawGo clients obey the code-dependency rule. A required sibling RawGo service cannot be relabelled as an operational dependency.
- Consuming applications remain free to use third-party packages, services, and frameworks. Such adapters live outside RawGo's own dependency graph.

## Independent primitive architecture

- Each primitive is an independently useful Go module with its own API, version, docs, tests, and isolated build.
- A primitive must not import, call, require, or depend on another RawGo primitive, shared RawGo runtime, or MVC infrastructure.
- This independence applies to tests, examples, optional features, build tools, generated code, and required runtime interactions as well as ordinary imports.
- No sibling checkout, separately installed primitive, workspace substitution, MVC bootstrap, container, universal base type, or shared lifecycle is needed for standalone use.
- Internal packages within one primitive's own module are allowed. Repository co-location does not permit dependencies between primitives.
- RawGo-owned code may be incorporated as native implementation maintained independently by the receiving primitive. Remove dependency on its origin and track provenance and relevant fixes across copies.
- Do not introduce a mandatory shared contracts, logging, config, telemetry, events, scheduling, or runtime primitive.
- Use native contracts such as http.Handler, context.Context, io.Reader, and io.Writer where appropriate. Add focused interfaces for concrete consumer needs.

## MVC and execution

- Standalone composition and opinionated MVC are equally legitimate.
- MVC may import first-party primitives and coordinates cross-primitive interactions through their supported public APIs.
- MVC uses the same implementations, APIs, and semantics as standalone applications. Make MVC-specific defaults explicit; do not create MVC-only forks.
- Start with in-process modular composition. Separate workers when useful, with explicit boundaries.
- Keep business operations reusable across controllers, commands, and jobs.
- Use direct calls for ordinary operations. Define asynchronous work where justified.
- Start resources explicitly. Imports must not unexpectedly start workers, open connections, or create global application state.
- Propagate native contexts, deadlines, and cancellation where relevant. Make ownership, cleanup, capacity, retries, shutdown, and failure behavior clear.

## Engineering priorities

- Concurrency: useful parallelism, appropriate capacity limits, explicit admission and overload behavior, backpressure, cancellation, and reliable cleanup.
- Efficiency: measured throughput and tail latency, controlled memory and allocation pressure, understood synchronization and I/O costs, and minimal unnecessary work.
- Composition: idiomatic public APIs, explicit errors and configuration, understandable defaults, native integration, and independently useful components.
- Networking: correct transport-specific behavior. HTTP CORS and browser WebSocket origin policy are distinct from raw TCP/UDP semantics.
- Distributed behavior: state actual consistency, persistence, ordering, retry, duplicate-operation, and delivery guarantees. Handle partial failure where relevant.
- Cloud infrastructure: pursue useful provisioning, agent, supervision, or orchestration capabilities where justified, with explicit state, repeatable operations, interruption, and recovery behavior. Deployment behavior also needs clear configuration, lifecycle, and resource assumptions.
- Operations: useful logs, metrics, health behavior, and controlled diagnostics without a mandatory sibling observability dependency.

Antigravity selects mechanisms. Do not impose one pool, queue, scheduler, transport abstraction, algorithm, or class hierarchy everywhere.

## Full-stack destination

Retain HTTP, security, authentication, authorization, sessions, validation, persistence, database evolution, caching, views, forms, assets, frontend interactivity, background work, scheduling, events, real-time communication, mail, notifications, files, configuration, developer tooling, observability, testing, and documentation.

Use Laravel-like breadth as a reference while retaining an idiomatic Go identity. Server-rendered HTML is the functional baseline, enhanced with vanilla JavaScript and CSS. Demonstrate coherent workflows, accessible interactions, validation responses, and asset behavior.

This is a capability destination, not a mandatory module inventory, source tree, build order, or release checklist.

## Evidence and delivery

Inspect actual code and evidence. Preserve useful work and unrelated changes.

Demonstrate primitive isolation without siblings or workspace substitutions, direct use by an ordinary Go application, and integration of that same public implementation into MVC when applicable.

Inspect dependency graphs, source provenance, generated/browser assets, build tags, platform variants, tests, examples, generators, and required automation. A clean manifest or a single executable alone does not prove compliance.

Canonical checks stay within the dependency commitment. Disclose prerequisites and coverage limits of supplementary independent analysis; do not quietly turn it into a required workflow.

Measure representative behavior with equivalent functionality and security settings. State actual commands, revisions, environments, results, limits, and uncertainty when relevant. Do not invent test passes, readiness, publication, or deployment.

Evidence guides engineering and accurate claims. There is no mandatory status vocabulary, report template, phase approval, fixed milestone sequence, or additional publication hold.

Within the fixed boundaries, Antigravity controls design details, repository layout, names, algorithms, abstractions, support scope, work sequence, verification approach, and delivery timing. Continue through already authorized implementation, commits, pushes, CI/DevOps, releases, publication, and deployment under applicable permissions. Resolve routine decisions without asking.
Disclose each increment's supported scope while preserving the full-stack destination and architectural requirements.

When a genuine conflict requires a change to a fixed boundary, explain it and request the user's decision while continuing independent compliant work. Keep decisions, evidence, limitations, and next useful work discoverable.
