# RawGo × RawPress Forge — Consolidation and publication preparation

Continue in the existing RawGo workspace:
`/Users/ericsonweah/sites/projects/GoLang/RawGo`

Build on the completed assignments `01-master-prompt.md`,
`01b-evidence-driven-hardening.md`,
`02-real-rawpress-integration-and-runtime-validation.md`, and
`03-linux-runtime-and-wal-recovery-validation.md`.

## Objective and scope

Consolidate the reusable RawGo capabilities produced by the Forge reference
application into coherent public APIs, ordinary-Go and MVC examples, accurate
operational contracts, and locally verified publication contents. Implement
any concrete fixes this bounded closeout exposes.

Treat the reported Darwin and Linux-container integration, WAL/compaction
crash tests, runtime retirement, component recovery, and disposable database
restore as completed evidence within their documented scope. Read the actual
code and evidence before relying on them, but do not restart those assignments
or replace them with another open-ended audit.

The goal of this increment is to return the benefits to general-purpose RawGo
development. It is not to finish the commercial Forge service, implement
multiple hosting providers, invent distributed consensus, or make bare-metal
systemd/cgroup/reboot validation a prerequisite for unrelated primitives.
Keep those unexecuted host-specific capabilities explicit for future work.

Focus on the modules actually changed by the Forge program and their affected
consumers. Passing dependency checks for 38 primitives is not proof that all
38 have received the same operational validation.

## Preserve the established boundaries

RawGo remains 100% zero third-party dependencies under the agreed policy.
Primitives remain independent, self-contained Go modules usable without MVC,
sibling primitives, sibling checkouts, or a workspace bootstrap. MVC and
applications compose public APIs. Keep native Go contracts and explicit
resource/lifecycle ownership; do not introduce a shared mandatory base runtime.

Keep provider, server, release, WordPress, PHP, Node.js, and hosting policies
in Forge. WordPress and its runtime, MariaDB, container tooling, and declared
host executables are managed software or integration prerequisites, not new
RawGo package dependencies. Do not conceal third-party source behind wrappers
or remove legitimate dependencies from the managed application.

Preserve unrelated edits, existing project guidance, licensing decisions,
module layout, and useful implementations. Do not overwrite the external
RawPress source checkout. Do not publish, push, create release tags, select a
new license, purchase infrastructure, or change production/customer systems.
Use existing permissions and authorized disposable environments without
introducing routine approval checkpoints.

## 1. Establish a traceable consolidation baseline

Read `FORGE_CAPABILITY_MAP.md`, `PROGRESS_RECORD.md`, applicable instructions,
current changes, and the relevant command output. Record the current revision
and the working-tree changes included in this increment. Use a patch/content
manifest or the repository's equivalent to identify uncommitted source; a base
commit alone does not identify the tested implementation.

Reuse the existing claim-to-evidence record. Separate independent primitives,
MVC composition, Forge application code, integration fixtures, and operational
prerequisites. Distinguish executed Darwin tests, executed Linux-container
tests, cross-compilation, and unexecuted full-host behavior.

Keep closed findings closed unless changed code or new evidence reopens them.
Do not infer missing functionality from its omission in a summary.

## 2. Consolidate public APIs and developer experience

Review the added queue lifecycle, external-effect, reconciliation, resource
ownership, event replay, persistence, and MVC operation APIs as a developer
would use them. Preserve compatible working behavior where practical. Correct
awkward or conflicting contracts when demonstrated, with migration guidance
for meaningful changes rather than aliases that conceal different semantics.

Make the ordinary background-job path straightforward. Advanced fencing,
manual reconciliation, and Forge deployment concepts must not become mandatory
for a simple task. Keep advanced controls available without creating a second
implementation or bypassing guarantees when they are selected.

Update or complete executable examples for:

- An ordinary Go consumer importing only the affected independent primitive,
  with bounded execution, cancellation, explicit cleanup, and useful errors.
- An MVC application using the same public primitive implementation for a
  non-Forge workflow such as a data import or report job.
- The existing Forge example as the advanced integration, reusing its working
  deployment and recovery paths rather than building a second application.

Prefer improving existing examples over adding redundant ones. Compile and
run the examples; do not present pseudocode as tested usage. Keep package tests
usable independently of PHP, Node.js, WordPress, or container availability.
Classify integration tests and prerequisites explicitly; skipped integrations
must not be reported as executed passes.

Document state transitions, retry and cancellation semantics, resource
ownership, error handling, stream cursor/gap behavior, retention, lifecycle,
and supported platform behavior where users encounter the APIs.

## 3. Finish the storage contract, using existing evidence first

Document the supported single-writer topology: one durable-store owner can
coordinate concurrent jobs, but separate coordinators cannot concurrently
open and write the same store. Explain ownership, conflict errors, shutdown,
and recovery without presenting this as multi-writer or highly available
shared storage. Identify which files must be kept together during recovery.

Explain the current WAL/snapshot format, its version and sequence relationship,
resource-generation preservation, supported filesystem assumptions, and the
actual corruption/torn-tail policy. State when repair is allowed and what it
can affect. CRC checks are integrity checks, not authorization or encryption.

Verify two precise contract boundaries. Reuse an existing test when it already
proves the behavior; otherwise add the smallest regression test and necessary
fix. These are not instructions to redesign the storage engine.

### Ambiguous persistence failure

The report says write/sync failures roll back in-memory mutations. Inspect how
that interacts with bytes already written to the WAL. Use a targeted fault
case in which a complete frame has reached the underlying file before an error
is reported during synchronization, then reopen in a fresh process.

Show what the API reports, what replay observes, and whether the owner may
safely continue writing. Do not equate an in-memory rollback with proof that
the record is absent from storage. Do not begin dependent external effects on
a failed durable-intent acknowledgement or blindly retry an operation whose
acceptance is unresolved. Choose a coherent recoverable-error or fail-closed
behavior from the implementation, preserving record identity and ordering.

### Compaction and size-limit compatibility

Determine whether MaxWALRecordBytes also limits a snapshot containing all
retained jobs, events, and resource epochs. Exercise the relevant near-limit
and over-limit behavior, using a small configured bound where useful.

A series of accepted mutations must not produce a successfully published
snapshot that this implementation cannot reopen. On a capacity failure,
preserve the last recoverable state and return an actionable error. Do not
silently discard accepted data, disable all bounds, or require an unrelated
storage replacement. If the current representation already handles this
correctly, record its test rather than changing it.

Only promise compatibility for released or otherwise explicitly supported
formats. State how earlier development-only state is handled; do not invent
permanent compatibility obligations for every unreleased experiment.

## 4. Separate fixture accommodations from deployable defaults

Inspect the newly added root-container behavior, WP_CLI_ALLOW_ROOT,
MariaDB --user=root, and --skip-ssl behavior. Keep legitimate isolated test
support, but make the selected runtime profile and execution identity explicit.
Do not let running the coordinator as root implicitly turn every normal
managed application/database into a root-owned production service.

For the local Unix-socket fixture, verify the actual network listeners,
transport selection, and filesystem permissions. A client using a Unix socket
does not itself establish that the server has no TCP listener. Ensure the
fixture's TLS exception cannot silently propagate to a remote or
network-exposed database configuration. Preserve proper secure-transport
behavior where that configuration is supported; do not invent a requirement
for TLS on a correctly isolated Unix-domain socket.

Keep EnableTestProbes and fault injection scoped to an explicitly selected,
authorized test configuration. An ordinary production deployment payload must
not accidentally activate mutation/broadcast probes or injected PHP errors.
Preserve existing normal-deployment exclusion tests and credential redaction.

Document EnsureSiteServingHealth accurately: identify what invokes it, at
what lifecycle boundary or cadence, with what owner and restart policy.
Distinguish recovery demonstrated by an explicit test call from an automatic
supervision loop. Preserve working supervision if it exists; do not claim
systemd/reboot recovery or continuous healing solely from a callable helper.

Implement only the isolation or correctness fixes that inspection requires.
This is not a new cloud provisioning, operating-system sandbox, or host-agent
project. Keep unavailable host-service verification as an explicit boundary.

## 5. Establish one authoritative benchmark interpretation

Use the latest named workloads and raw output. Record source identity,
platform/filesystem, timed regions, retained state, synchronization,
compaction, concurrency, and race mode. Keep Darwin and Linux-container
observations separate; do not claim their differences measure the operating
system alone.

Preserve the historical measurements, but reconcile or mark superseded the
earlier 3.15/4.13 ms results and speedup claims when their workload/source
cannot be matched to the later roughly 124-316 ms durable measurements.
Do not fabricate a historical explanation. State when comparability is
unknown, and link the actual runnable benchmark definitions.

Do not infer deployment capacity or a universal request-throughput limit by
inverting one lifecycle benchmark. Keep allocated B/op distinct from resident
memory and tail-latency observations tied to sample size. Do not start another
optimization campaign unless a reproduced defect or current requirement makes
it necessary; never weaken durability to improve a number.

## 6. Rehearse independent consumption and publication locally

Prepare release notes, API documentation, examples, supported-target/toolchain
statements, and compatibility guidance for affected modules using established
repository conventions. Do not impose v1 stability, invent remote module
paths, change ownership/licensing, or claim publication from a local version
label. Record unresolved release metadata without blocking independent work.

Assemble clean local distributable contents with a source/file manifest.
Include required assets and existing license information; exclude credentials,
site data, dumps, generated WAL files, test databases, and developer paths.

Verify the primitive from those contents with workspace resolution disabled,
no accessible sibling checkouts, and clean temporary dependency state. Use
the installed supported toolchain explicitly and avoid hidden downloads.
Test a fresh consumer outside the repository. A temporary consumer-side local
replace pointing to that isolated candidate is acceptable before publication;
it must not conceal sibling dependencies or be reported as successful remote
go get verification.

Test MVC composition separately with its legitimate RawGo-owned dependencies.
Verify required primitives are composed through public APIs and that no Forge
runtime dependency leaked into general-purpose packages. Run affected uncached
tests, vet, applicable race tests, isolation checks, and repository dependency
checks; reuse representative integration regressions where changed code can
affect them. Distinguish diagnostic toolchain requirements from application
runtime dependencies.

Record actual commands, source identity, candidate contents, results, and
unexecuted checks. Prepare reproducible local validation, not a release or a
promise of remote availability. Do not automatically commit, tag, or push.

## Completion

Deliver the actual API/documentation improvements, any narrowly justified
fixes and regressions, executable ordinary-Go/MVC examples, locally verified
candidate contents, and an updated evidence record.

Describe readiness per affected capability and target, not as a blanket
certification of all RawGo modules or the commercial Forge platform. Keep
three categories distinct: defects in the supported behavior, documented
support boundaries, and optional future product features.

This increment is complete when the affected capabilities can be consumed
independently, their contracts and examples match the implementation, the
specific closeout boundaries above have evidence, and candidate contents have
been checked locally. Do not manufacture another broad hardening phase.

Finish by identifying the next highest-value item in the existing general
RawGo development/publication-preparation backlog and why it matters. Do not
expand Forge scope automatically or make all RawGo development wait for
unrelated full-host, multi-provider, billing, or dashboard features.

Begin with the current implementation and deliver this bounded consolidation
increment using the environment's existing permissions.
