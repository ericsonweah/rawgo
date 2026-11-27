# RawGo engineering outcomes and evidence

Version 1.0 — 5 November 2026

This document makes the engineering direction concrete. It supports the fixed architecture and dependency boundary in the project instructions. It does not prescribe algorithms, a source tree, a module inventory, a reporting format, mandatory approval stages, or release permission gates.

Apply an expectation when the capability actually has the corresponding behavior. Explain unsupported behavior and verification limits. Use evidence to support the scope of the claim.

## 1. State a capability's contract

For a useful public capability, make its purpose and supported behavior discoverable. Cover the relevant parts of:

- Standalone public API, native integration points, defaults, and extension points.
- Supported Go versions, platforms, feature variants, protocol versions, and compatibility limitations.
- Configuration validation, lifecycle, ownership, concurrency safety, cancellation, and cleanup.
- Capacity, limits, overload behavior, errors, retries, and completion semantics.
- Security assumptions, operational dependencies, and data handling.
- Persistence, ordering, durability, consistency, or delivery guarantees when applicable.
- MVC configuration and adaptation when integrated, using the same public implementation.

This is a set of questions the product should answer, not a required file or report template. Antigravity chooses the documentation form.

## 2. Translate Go's strengths into observable behavior

| Strength | Desired outcome | Useful observations |
| --- | --- | --- |
| Concurrency | Concurrent work has clear ownership, appropriate capacity control, cancellation, and cleanup. | Actual useful completions, active work, queue occupancy where present, rejection or timeout behavior, resources remaining after shutdown. |
| Compiled execution | Added capabilities preserve efficient native execution with understood costs. | CPU, allocations, resident memory, throughput, latency distribution, contention, copying, and I/O costs for representative workloads. |
| Simple composition | A consumer can use a substantial capability through a clear public API and native Go contracts. | A small ordinary application, meaningful examples, understandable errors, and integration without MVC internals. |
| Deployment | A documented artifact works in its stated environment with declared operational prerequisites. | Clean build, installed artifact behavior, configuration failure paths, startup, health behavior, and shutdown in a representative environment. |
| Tooling | Developers can build, test, inspect, and diagnose using the supported workflow. | Reproducible commands, actionable diagnostics, supported-toolchain compatibility, and a dependency-compliant canonical path. |

No mechanism is mandatory merely because it is familiar. Channels, mutexes, atomics, goroutines, serial execution, pools, queues, caching, batching, reflection, and code generation each have appropriate uses and costs. Choose them from the problem and evidence.

## 3. Application-domain depth

### Backend applications

Demonstrate representative request-to-result workflows using the relevant public features. Verify validation, authentication and authorization where required, persistence boundaries, useful error responses, and cancellation.

Expose HTTP integration through native contracts where suitable. Check that middleware and response behavior retain the native capabilities the public API promises. Preserve request-scoped cancellation and resource ownership.

Show business behavior reusable outside its HTTP controller. MVC composes the same public primitive APIs rather than reaching through internal packages.

### Cloud infrastructure

Choose useful infrastructure capabilities from actual needs, such as provisioning workflows, infrastructure agents, supervision, and orchestration. For automation or control behavior, define desired and observed state, repeatable actions, reconciliation, interrupted progress, and recovery where relevant. Select boundaries and mechanisms freely within the architecture.

Make startup failures, configuration errors, readiness, liveness where relevant, and graceful shutdown understandable. Health signals should reflect their documented meaning.

Exercise resource-constrained behavior and actual deployment configuration where relevant. State required external services, storage assumptions, credentials, ports, and platform-specific limits without exposing secrets.

Portability claims require the relevant build or execution evidence. A successful cross-compile demonstrates compilation for a target; it does not demonstrate runtime behavior on that target.

### Network services

Define protocol versions, interoperability scope, payload and framing rules, limits, malformed-input behavior, and connection or peer lifecycle where applicable.

Consider idle clients, partial reads and writes, large or fragmented messages where the protocol allows them, slow consumers, abrupt disconnects, cancellation, and shutdown.

Preserve each transport's properties. Raw TCP is a byte stream; UDP datagrams do not acquire reliable ordered delivery merely because an API resembles request-response. A WebSocket connection has its own framing and handshake rules. HTTP methods and statuses belong to HTTP.

Apply browser origin and CORS controls to the protocols where they have meaning. State authentication, authorization, transport encryption, and replay properties independently. Do not describe a generic option named secure as proof of all of them.

### Command-line tools

Exercise independent use, clear help, configuration errors, meaningful exit codes, cancellation, and automation-friendly output. Keep stdout suitable for intended command results and make diagnostic output predictable.

Where machine-readable output is promised, document its schema or stability expectations. Define behavior for interactive and non-interactive input where supported.

Do not start unrelated framework services to perform a simple command. Reuse application business operations through ordinary composition.

### Distributed infrastructure

Develop useful foundations for coordination, replicated state, durable work, or messaging where justified. Define the actual supported capability and its failure assumptions before making broad distributed-system claims.

Document where state lives and what happens before, during, and after partial failure. Define retries, idempotency or duplicate-operation handling, ordering, acknowledgement, recovery, and timeouts where the capability promises them.

Exercise relevant connection loss, interruption, restart, unavailable peers, duplicate requests, lost responses, and concurrent operations. A client timeout can leave an operation's outcome unknown; the public API should make uncertainty understandable.

Differentiate accepted work, completed work, acknowledged work, and durable work where these differ. Make consistency and durability claims match the actual synchronization, storage, and recovery behavior.

If consensus, distributed locking, or exactly-once effects are in scope, demonstrate the concrete promised properties and their assumptions. Do not infer them from naming or a successful single-node example.

### Operations and monitoring

Make significant errors and lifecycle events observable without forcing a sibling logging or telemetry module into a primitive.

Provide appropriate consumer hooks and native contracts. State how correlation information is propagated, how sensitive data is protected, and how consumers control output.

Exercise diagnostic access control and overhead where relevant. Bound or expose the consequences of buffering, high-cardinality dimensions, failing outputs, and slow observers.

Metrics should help explain useful completions, errors, latency, saturation, and resources for the supported workload. Antigravity chooses the actual instrumentation.

## 4. Keep the native-web experience coherent

Server-rendered HTML is the functional baseline. Test an ordinary browser workflow with the relevant server-side validation, permissions, forms, and navigation. Exercise keyboard operation and accessible labels or focus behavior where applicable.

Enhancements use vanilla browser capabilities and preserve understandable behavior when scripts, navigation, assets, connections, or interactive requests fail.

Where navigation, reactivity, and real-time updates are provided, verify asset loading, initialization, cleanup, stale responses, reconnection, duplicate actions, and ordinary history behavior as applicable.

Do not require frontend packages or automation dependencies to perform the canonical build or tests. Appropriate manual browser checks and RawGo-owned test facilities can complement standard-library tests. Describe the actual checks used.

Choose a few useful workflows that collectively demonstrate the capabilities under assessment. There is no requirement to start every subsystem in one demonstration.

## 5. Demonstrate primitive independence

For each primitive under assessment:

1. Identify its actual module boundary, public API, supported feature/platform scope, and source revision.
2. Build and test from a fresh isolated copy containing only that primitive's required RawGo-owned source and assets.
3. Remove access to sibling checkouts, parent workspaces, and external replacements. Disable workspace substitution and control environment settings that could alter module resolution.
4. Use an installed supported Go toolchain. Disable automatic toolchain or module downloads for the offline check; use a fresh module cache so a helpful prior download cannot conceal an import.
5. Demonstrate the canonical pure-Go build and test path with CGo disabled. State any chosen unsupported platform or feature path honestly.
6. Inspect resolved dependencies using Go's own package/module metadata. Classify standard-library packages by toolchain metadata, not by a guessed import-prefix rule.
7. Inspect source and required workflows as well as the active graph: tests, examples, build tags, generators, platform files, embedded assets, dynamic loading, browser code, and provenance can contain hidden dependencies.

These are evidence outcomes; Antigravity selects the concrete commands and implementation. GOWORK=off, GOTOOLCHAIN=local, CGO_ENABLED=0, disabled dependency downloads, clean caches, and controlled Go environment settings are useful tools where supported. Match commands to the actual Go versions and platform.

A source-level consumer test may use a temporary replacement pointing solely to the selected isolated primitive. Label it as source-level use. It does not prove that a published module resolves correctly.

A published consumer check uses the actual version and import path without development-only workspace or filesystem replacements.

## 6. Demonstrate composition without weakening independence

An ordinary Go application should use the primitive through its public API without MVC bootstrap, hidden global registries, or sibling primitives.

When MVC integrates the capability, show the public entry points it uses and any explicit configuration defaults or adapters. Exercise the same underlying operation in both contexts where meaningful.

MVC can import multiple first-party primitives. Provision or resolve those permitted modules explicitly for MVC checks; do not mistake them for an architectural violation. Conversely, a primitive's dependency on another primitive remains a violation even if the MVC application happens to provide it.

A consuming application's third-party adapter can demonstrate interoperability outside RawGo's distribution. RawGo-owned required examples and tests still follow the dependency boundary. Do not make an external application adapter part of the primitive's required build or test path.

## 7. Evaluate concurrency and resource management

Select relevant cases:

- Normal work finishes and releases owned resources.
- Cancellation before admission and during execution has defined effects.
- Deadlines and timeouts do not silently become unlimited work.
- Demand beyond configured capacity follows documented admission, waiting, rejection, dropping, or coalescing behavior.
- Slow producers, consumers, clients, or outputs do not cause unexplained resource growth.
- Error paths and partial initialization clean up what was acquired.
- Shutdown has defined behavior for accepted work, pending work, listeners, and in-flight I/O.
- Repeated lifecycle calls and concurrent close/use follow the documented contract.
- Retry attempts have defined limits, timing, cancellation, and duplicate-effect considerations where relevant.

Do not choose an arbitrary global goroutine-count assertion as proof of leak freedom. Use controlled scenarios, allow for legitimate runtime activity, observe ownership, and explain measurement limits.

Do not invent one numeric timeout or queue size for all products. Choose defaults from the workload, safety goals, and evidence, and make important limits discoverable.

## 8. Measure useful performance

Choose representative workloads and justify why they matter. Compare equivalent features, validation, security settings, payloads, connection reuse, persistence guarantees, and error behavior.

Use direct standard-library behavior as a baseline where the operations are genuinely comparable. Also compare against RawGo's earlier implementation when evaluating a change. An extension with additional behavior may have justified overhead.

Useful measurements include completed useful operations, errors and rejections, throughput, latency percentiles such as p50/p95/p99, CPU, allocations per operation, memory, contention, startup cost, and sustained behavior under load. Choose what the claim requires.

Record enough context to reproduce and interpret the result: actual source revision, Go version, operating system, architecture, resource constraints, workload, relevant configuration, run duration, repetitions, client/load method, and measurement limits.

Consider warmup, garbage collection, cache state, saturation, client bottlenecks, and latency measurement bias. Avoid a load method that hides overloaded behavior behind its own limitations.

Use Go's supported benchmark, profiling, and tracing facilities where useful. Build any required RawGo-owned harness with the allowed toolchain. Do not require external benchmark executables or packages.

Report measured results and their uncertainty. No fixed speedup, universal fastest claim, zero-allocation claim, or guaranteed tail latency is established by ambition alone.

## 9. Verification tools and honest limits

The canonical build and test workflow uses only permitted code and the supported Go toolchain. Independent supplemental analysis must remain outside the project's dependency graph and required workflow.

In particular, Go's race-detector documentation states that its use requires CGo and, on non-Darwin systems, an installed C compiler. Do not make that analysis mode the canonical CGo-free test path. If independently used as supplemental analysis, disclose prerequisites and the paths actually exercised.

Fuzzing, concurrency stress tests, failure injection, protocol checks, and resource observations can provide useful evidence within a compliant workflow. No single method proves every property.

Unavailable external services, target platforms, credentials, or independent tools limit the observation. Say what was and was not exercised. Continue other useful work. Do not substitute an invented successful result.

## 10. Completion and delivery claims

Assess completeness against the declared supported contract and actual application workflows. Make unsupported features, known defects, operational requirements, and compatibility limits visible.

For a release claim, inspect the distributed source and artifacts, version metadata, imports, documentation, and clean consumer behavior that are relevant to that release. Confirm actual publication or deployment through the available destination when claiming it happened.

Antigravity chooses coherent increments, evidence selection, release timing, and communication form under the existing authority. These expectations create no mandatory approval stages, review rounds, status labels, or publication holds.

## Official technical references

These references inform mechanisms and verification. They do not alter RawGo's architecture or authorize importing external packages.

- Effective Go: https://go.dev/doc/effective_go
- Concurrency, pipelines, and cancellation: https://go.dev/blog/pipelines
- Native contexts: https://pkg.go.dev/context
- Native HTTP contracts: https://pkg.go.dev/net/http
- Standard library: https://pkg.go.dev/std
- Go command: https://pkg.go.dev/cmd/go
- Go modules reference: https://go.dev/ref/mod
- Diagnostics: https://go.dev/doc/diagnostics
- Garbage collector guide: https://go.dev/doc/gc-guide
- Race detector and its prerequisites: https://go.dev/doc/articles/race_detector
- Source compatibility policy: https://go.dev/doc/go1compat

Check version-specific behavior against the Go versions actually supported by the implementation.
