# Prompt 1 — Continue RawGo with RawPress Forge as a reference application

You are continuing development of the existing RawGo project in the currently
open workspace. Work from its actual implementation, not from an assumed empty
repository or an imagined architecture.

## Strategic direction

RawGo has been selected as the implementation foundation for RawPress Forge,
a proposed RawPress-aware server provisioning, deployment, and application
operations platform.

Use this product to sharpen RawGo's priorities, validate its APIs, and expose
integration gaps. RawGo remains “Go Extended”: a general-purpose ecosystem of
independent Go primitives plus a cohesive, opinionated MVC framework.

The assignment is to advance RawGo through implementation, integration,
testing, documentation, and publication preparation. It is not merely an audit,
and it is not a request to replace RawGo with a Forge-specific framework or
build the entire commercial Forge service immediately.

Completeness means useful end-to-end capability, architectural coherence,
developer productivity, adaptability, and dependable behavior—not feature count.

## Two fixed architectural constraints

1. RawGo is 100% zero third-party dependencies. RawGo-owned source, runtime,
   tests, generators, examples, and required development/build workflows use
   the Go standard library/toolchain and RawGo-owned implementation. This
   excludes golang.org/x packages and third-party code hidden through vendoring,
   copying, bundling, relabeling, or required helper tooling. Make external
   executable and service prerequisites explicit; wrappers must not conceal
   violations. Applications consuming RawGo remain free to use third-party
   packages. That freedom does not weaken RawGo's own dependency boundary.

2. Preserve the agreed architecture. Each primitive is an independent,
   self-contained Go module, with its own public API, tests, documentation,
   versioning, and isolated build. It must work in an ordinary Go application
   without MVC, sibling primitives, a shared RawGo runtime, sibling checkouts,
   or a workspace-only bootstrap. MVC and consuming applications compose the
   primitives through their public APIs. Primitive-to-primitive orchestration
   belongs at that composition boundary, not in hidden sibling imports.

Preserve native Go contracts and explicit lifecycle/resource ownership.
Use interfaces such as http.Handler, context.Context, io.Reader, and io.Writer
where they fit. No mandatory universal RawGo base type or application bootstrap
should be necessary to use an independent primitive.

Preserve native-web foundations and RawGo's suitability for monoliths,
modular monoliths, distributed systems, and hybrid applications. Microservices
are an option, not an architectural prerequisite.

Within these constraints, exercise engineering judgment. Choose implementation
details, repository organization, module boundaries, storage approaches,
transports, and sequencing from evidence. Do not add arbitrary feature limits,
mandatory approval stages, or a prescribed infrastructure stack.

## Establish the actual starting point

Inspect the active workspace, Git root, branch, current commit, working-tree
changes, applicable project instructions, Go toolchain, module manifests,
workspace configuration,
public APIs, tests, examples, documentation, and existing release conventions.
Determine which relevant capabilities actually exist and which are unfinished.
Do not assume a monorepo, module names, published versions, or earlier test
results. Preserve unrelated work and useful existing implementations.

Produce a concise Forge-to-RawGo capability map. For each important workflow,
identify the existing modules/public APIs, available evidence, integration
friction, missing guarantees, and appropriate ownership: primitive, MVC,
reference application, or future Forge-specific integration.

Use that map to select and implement the highest-value coherent increment.
Do not stop after inventorying the repository or recommending future work.

## Use Forge to examine the right capabilities

Evaluate how the current implementation supports an authorized user submitting
an operation, durable acceptance, bounded execution, observable progress,
reconnection, cancellation, restart, and recovery.

Give particular attention to application composition, background work,
scheduling, persistence, process execution, filesystem/storage, authentication,
resource-scoped authorization, events, live updates, observability,
configuration, secrets, and application lifecycle.

This is a capability assessment, not an instruction to create a new package
for every item. Improve existing primitives wherever that is the sound design.
Keep RawGo's wider full-stack development goals intact.

## Keep mechanisms separate from product policy

RawGo should provide reusable mechanisms for execution, persistence,
authorization, streaming, scheduling, and lifecycle management.

Forge should own organizations, managed servers, environments, deployment
policies, provider-specific behavior, and RawPress/WordPress runtime knowledge.
Do not put WordPress installation rules, PHP/Node release coordination, cloud
provider assumptions, or Forge database entities into general-purpose primitives.

Let MVC or the application connect independently usable primitives through
public APIs, ordinary values, callbacks, or appropriate interfaces. Reuse the
same primitive implementations for direct Go usage and MVC usage; do not create
parallel engines that only appear to offer the same functionality.

## Engineer the operational contracts

Define who owns long-running work and what acceptance means. Separate an HTTP
request or live subscription lifetime from an accepted operation's lifetime.
A client disconnect should not accidentally cancel accepted background work.
Explicit cancellation, cancellation acknowledgement, termination, and completion
need distinguishable semantics.

Define concurrency limits, backpressure, shutdown, timeouts, retry eligibility,
retry budgets, conflicting-operation behavior, and resource cleanup. Keep
retries and idempotency explicit. Do not claim exactly-once external effects
without an implementation and evidence that support that precise claim.

Make operation state authoritative and durable where durability is promised.
Identify the gap between recording intent, dispatching work, performing an
external effect, and recording its result. An interrupted connection may leave
an unknown outcome; reconcile observed state before repeating a potentially
non-idempotent action. A database rollback is not a remote-operation rollback.

Evaluate real persistence behavior rather than treating a storage interface
or in-memory test implementation as proof of crash recovery. Choose storage
from existing capabilities and demonstrated requirements. Document durability,
atomicity, concurrency, corruption handling, and recovery limitations honestly.

Give process execution explicit argument, environment, working-directory,
output, exit-status, and cancellation contracts. Address subprocess cleanup
and supported-platform differences. Define the privilege boundary rather than
assuming that an execution wrapper provides isolation.

Keep tenant/resource authorization consistent across submission, inspection,
cancellation, logs, and live subscriptions. Address credential handling,
redaction, path and command input, and relevant network boundaries. Use
standard-library cryptographic primitives and verified protocol specifications
where security-sensitive work is necessary.

Keep progress streaming bounded. Define replay/reconnection behavior and
retention. A slow subscriber must not silently make operation execution unsafe.
Keep authoritative state, transient notifications, diagnostics, and audit
records conceptually distinct, with useful correlation between them.

Where multi-process coordination is supported, validate ownership loss,
concurrent executors, and stale workers at the effect boundary. Do not impose
distributed coordination on applications that do not need it.

## Implement and prove a coherent increment

Improve the relevant public APIs and implementations, connect them through
MVC/application composition, and add executable evidence. Preserve compatible
behavior where practical; explain necessary breaking changes and provide
migration guidance rather than freezing a defective design.

Use a first-party reference workflow to expose integration problems. Build
only the application functionality needed to prove the selected RawGo increment,
not a collection of disconnected mocks or a full hosting dashboard by default.

Verify affected primitives in isolation, their use by an ordinary Go consumer,
and MVC reuse of those same public APIs. Add a small unrelated usage example,
such as data import or report generation, when needed to check that the APIs
have not become Forge-specific.

Inspect dependency graphs and replacements. Test isolated primitive copies
with workspace resolution disabled, unavailable sibling checkouts, and no
third-party dependency resolution. A passing workspace build alone is not
proof of independence. Distinguish legitimate MVC composition from forbidden
primitive-to-primitive dependencies.

Use the standard Go toolchain for formatting, builds, tests, vet, applicable
race detection, focused fuzzing, and benchmarks. Execute checks against the
actual module graph and supported configurations; do not assume a root command
covers nested modules. Label unavailable and unexecuted checks accurately.

Measure relevant behavior: operation latency, queue delay, cancellation and
recovery latency, allocations, memory, goroutine growth, slow subscribers, and
cleanup under repeated execution. Establish comparable workloads before making
performance claims. Optimize observed bottlenecks, not imagined rankings.

For any actual UI work, use the project's native-web conventions and available
browser tooling to verify behavior. Separate real browser evidence from code
inspection or simulated tests.

## Documentation, continuity, and delivery

Update public API documentation, runnable examples, lifecycle and failure
semantics, compatibility notes, and publication artifacts for changed modules.
Follow the existing repository's release conventions and declared licensing;
do not invent version, licensing, publication, or remote deployment results.

Merge this strategic direction into the existing project guidance where
appropriate. Preserve valid instructions and avoid competing copies. Keep
large task-specific checklists in task documentation rather than permanent
always-loaded instructions.

Proceed with implementation using the environment's configured permissions.
Do not introduce routine approval checkpoints or stop at a plan. Where a real
blocker exists, identify it precisely and continue independent work that can be
completed. Protect secrets and existing user work.

Finish with the actual starting point, implemented changes, public API impact,
checks and commands run, observed results, remaining limitations, and the next
highest-value increment. Point to concrete files and evidence. Report facts,
not unsupported production claims or binary readiness labels.

Begin by inspecting the current RawGo workspace, then implement and validate
the first coherent improvement that best advances this direction.
