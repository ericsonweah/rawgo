# RawGo × RawPress Forge — Antigravity prompt pack

Prepared November 3, 2026.

## Use

Paste `01-master-prompt.md` into the existing RawGo conversation/workspace in
Google Antigravity. It asks for inspection followed by implementation—not just
an audit or a plan. It does not assume a repository path or an empty project.

`02-reference-workflow.md` and `03-hardening-publication.md` are focused follow-up
assignments. They are not mandatory approval gates or a fixed development
waterfall. Use `04-continuation.md` to advance the next increment from saved
repository evidence.

`workspace-context-addendum.md` contains compact standing context. Merge it
with existing applicable project instructions; do not overwrite an existing
AGENTS.md, GEMINI.md, or other project guidance with it.

The prompt pack does not assert that the current RawGo repository has been
inspected or that its modules are production-ready. Discovery and verification
are explicitly part of Antigravity's assignment.

## Intended ownership

RawGo supplies reusable native Go mechanisms. MVC and applications compose
independent primitives. Forge owns infrastructure product policy and
RawPress-specific integration. The reference workflow proves useful behavior;
it does not redefine the framework's domain or authorize a complete commercial
hosting-platform build by default.

## Verified documentation references

Antigravity rules and skills are separate mechanisms. Existing project rules
can carry persistent architecture; task prompts or skills can carry detailed
work. The plain prompts in this pack do not require new editor configuration.

Official references consulted:

- Google Antigravity rules: `https://antigravity.google/docs/rules/`
- Google Antigravity skills: `https://antigravity.google/docs/skills/`
- Go modules reference: `https://go.dev/ref/mod`
- Go race detector: `https://go.dev/doc/articles/race_detector`
- Go context: `https://pkg.go.dev/context`
- Go process execution: `https://pkg.go.dev/os/exec`

No claim about a specific installed Antigravity or Go version is made. The
prompts require discovery of the actual environment and project conventions.


---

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


---

# Prompt 2 — Prove the architecture through a Forge-oriented reference workflow

Continue from the actual RawGo implementation and the established Forge-informed
direction. Read the current project instructions, capability map, recent changes,
and evidence before changing code. Do not restart earlier work unnecessarily.

Preserve RawGo's zero-third-party-dependency rule, independent primitives,
native Go contracts, and MVC composition through public APIs. RawGo remains
general-purpose; Forge is the reference application, not the framework's domain.

Implement or complete one end-to-end operation workflow using existing RawGo
capabilities wherever possible:

An authorized user submits work, receives an operation identifier, watches
progress, disconnects, reconnects, and retrieves the authoritative outcome.
The coordinator can restart during execution and reconcile what happened
without blindly repeating an external effect.

Use the project's application/example conventions. Put application entities and
policies at the application boundary. Let an HTTP endpoint, CLI command, and
background execution path reuse application logic where those entry points
already exist or materially improve the proof.

Begin with a controlled executor that performs observable real work in a
disposable test environment. Include actual persistence and subprocess/process
restart tests where durability or cleanup is claimed. A fake executor may help
unit tests, but is not the only evidence for recovery.

Then connect a real RawPress test integration when the relevant source,
runtime, credentials, and authorized environment are available. Otherwise,
state exactly what the controlled integration proves and what remains
unverified. Do not invent RawPress hooks, health endpoints, or runtime contracts.

Exercise duplicate submission, conflicting changes to the same resource,
independent concurrent operations, slow subscribers, explicit cancellation,
shutdown, restart, lost acknowledgements, and output/resource limits.

Verify recovery after an effect succeeds but its success acknowledgement is
lost. Use observable executor evidence to distinguish succeeded, failed,
still-running, and unresolved outcomes. Handle unresolved cases honestly;
never convert uncertainty into success or automatic retry of unsafe effects.

Test authorization for operation submission, inspection, cancellation, progress,
and logs across separate users and tenants. Reconnection must not bypass
resource permissions. Check secret redaction in both normal and failure paths.

Keep the same underlying primitives usable by an ordinary Go consumer and MVC.
Add a compact non-Forge example that exercises the relevant APIs without
managed-server or deployment concepts. Fix abstractions that require those
concepts unnecessarily.

For every change, distinguish a reusable primitive improvement from composition
code and reference-application policy. Move logic to the appropriate boundary
rather than solving integration problems through forbidden sibling imports.

Run the relevant tests, actual restart experiments, and applicable race checks.
Verify any reference UI through available browser tooling. Document exact
reproduction steps, cleanup, platform assumptions, and observed outcomes.

Deliver a working reference workflow, accompanying reusable RawGo improvements,
updated public examples, and concrete evidence. Do not stop at a diagram, mock
screenshots, or a list of proposed modules. Select implementation details from
the repository and the behavior being proven.


---

# Prompt 3 — Harden the implementation and prepare independent publication

Review and strengthen the actual RawGo changes and Forge-oriented reference
workflow produced so far. Read current code and evidence rather than treating
previous summaries as proof. Preserve the two fixed constraints: zero
third-party dependencies and the agreed independent-primitives/MVC architecture.

This is an implementation and verification assignment. Identify defects,
reproduce them, fix them, and rerun the affected checks. Use the following areas
as a risk-based guide, not a requirement to introduce every possible subsystem.

## Dependency and distribution integrity

Inspect source imports, go.mod/go.work files, replacements, generated code,
build scripts, tests, examples, and release contents. Verify each changed
primitive from its own distributable contents with GOWORK=off, no accessible
sibling modules, and no hidden third-party module cache or download dependency.
Account explicitly for the already-installed supported Go toolchain.

Compile and test a fresh ordinary Go consumer of the primitive. Verify MVC
consumes the same public implementation. Check real module paths, version/tag
conventions, documentation, license files, compatibility notes, and required
assets against the repository's release arrangements. Distinguish local package
verification, remote fetch verification, and actual publication.

## Failure and security behavior

Exercise interruptions around durable acceptance, dispatch, ownership,
external effects, and result recording. Check restart, duplicate delivery,
corrupted/truncated records, concurrent updates, unavailable persistence, and
resource exhaustion where those behaviors apply. Distinguish process-crash
recovery evidence from guarantees about machine or power failure.

Verify retry safety and unresolved-outcome handling. Where leases, locks, or
fencing are used, test stale ownership and actual enforcement rather than merely
checking that a token exists. Test cancellation races and subprocess cleanup.

Review tenant/resource permissions, credential exposure, dangerous path or
command inputs, unsafe network targets, and authentication or replay protections
for implemented callbacks. Review browser-specific concerns when browser
interfaces exist. Keep checks connected to real attack surfaces and implemented
features rather than inventing a speculative security architecture.

Use controlled, authorized test targets and disposable test data. Ensure tests
clean up their processes and resources without affecting unrelated user work.

## Performance, maintainability, and evidence

Establish reproducible workloads and record toolchain, platform, configuration,
and data size. Inspect operation latency, throughput, allocations, memory,
goroutines, queueing, streaming backpressure, and recovery cost as appropriate.
Compare before and after on equivalent conditions. Retain correctness under
optimization and explain material tradeoffs.

Use standard-library testing and the Go toolchain for relevant tests, vet,
race detection, focused fuzzing, and benchmarks. Distinguish executed tests
from compilation-only checks, simulated integrations, browser checks, and
unavailable environments. Record useful commands and failure reproduction.

Improve API ergonomics where real examples expose unnecessary work. Prefer
clear native contracts, explicit ownership, and cohesive application composition
over extra abstractions or package proliferation.

Update documentation to match actual behavior, including concurrency safety,
shutdown, persistence guarantees, supported platforms, known limitations,
upgrade behavior, and runnable standalone/MVC examples. Prepare publication
artifacts using existing conventions and permissions; do not invent release
policies or claim actions that did not happen.

Deliver the fixes and verification evidence, then summarize remaining issues
by concrete user impact and the next useful action. Avoid unsupported claims
that the whole framework is production-ready because a subset of checks passed.


---

# Continuation prompt — Advance the next useful increment

Continue the Forge-informed RawGo development program from the actual repository
state. Read the existing project guidance, capability map, recent changes, and
verification evidence. Reuse completed work; do not repeat the initial audit
unless new evidence requires it.

Choose the next highest-value coherent increment that improves RawGo's
production capability or independent publication while helping prove the Forge
reference workflow. Implement it, integrate it through public APIs, test it,
and update examples and documentation.

Preserve zero third-party dependencies, independent self-contained primitives,
native Go contracts, and MVC composition. Keep Forge-specific policy outside
RawGo primitives. Choose the implementation and sequencing from evidence.

Use the environment's existing permissions without adding routine approval
gates. Report actual changes, commands, observed results, limitations, and the
next useful increment. Do not stop with recommendations alone.


---

# Workspace context addendum — RawGo and RawPress Forge

Merge this context into the existing applicable workspace instructions rather
than replacing them or creating conflicting copies. This is a context addition,
not a new repository layout or a mandatory implementation sequence.

RawGo is “Go Extended”: a general-purpose ecosystem of independent,
self-contained Go primitives and an opinionated MVC framework that composes
their public APIs. Its architecture supports native Go use outside MVC as well
as monolith, modular-monolith, distributed, and hybrid applications.

RawGo-owned implementation and required build/development/test workflows remain
100% zero third-party dependencies. Use the Go standard library/toolchain and
RawGo-owned implementation. Consuming applications remain free to add packages.

Each primitive is independently buildable, testable, documented, versioned, and
publishable. It does not depend on sibling primitives, MVC, a shared runtime,
or workspace-only wiring. MVC and applications own cross-primitive composition.
Preserve native Go contracts and explicit lifecycle/resource ownership.

RawGo has been selected to build RawPress Forge. Use Forge as a demanding
first-party reference application to guide priorities and prove integrated
behavior. Keep deployment policies, cloud-provider details, WordPress knowledge,
and Forge domain entities in the application/integration layer.

Continue from actual repository evidence. Prefer implemented, tested,
documented end-to-end capability over feature inventories. Strengthen existing
work before inventing replacements, but allow justified improvements and explain
compatibility effects. Antigravity chooses implementation details and sequencing
within the established architecture and dependency constraints.

Prove relevant behavior through isolated primitives, ordinary Go consumers,
and MVC reuse. Report executed checks and real limitations rather than
unsupported readiness claims. Respect existing execution permissions, secrets,
and unrelated work. No additional routine approval gates are introduced.
