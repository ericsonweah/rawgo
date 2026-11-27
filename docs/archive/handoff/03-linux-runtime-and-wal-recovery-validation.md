# RawGo × RawPress Forge — Linux runtime and WAL recovery validation

Continue in the existing RawGo workspace:
/Users/ericsonweah/sites/projects/GoLang/RawGo

Build on the completed real RawPress integration and durable-lifecycle work from
02-real-rawpress-integration-and-runtime-validation.md. Read the current source,
applicable project instructions, capability map, and evidence. Preserve working
implementations; do not restart the previous assignments or substitute another
general audit for implementation.

## Objective

Advance the existing reference application in two closely related areas:
execute its real deployment/recovery workflow on an authorized Linux target,
and prove the recovery boundaries of the new write-ahead log and snapshot
compaction implementation. Address concrete defects these exercises expose.

Treat the reported Darwin integration as completed evidence within its tested
scope. Do not demand that it be recreated from scratch. Keep this increment
bounded; it is not a request to implement every hosting-provider feature,
restructure the ecosystem, or postpone unrelated RawGo development indefinitely.

## Preserve architecture, dependencies, and operational boundaries

RawGo remains general-purpose and 100% zero third-party dependencies under the
established policy. Primitives remain independently usable without sibling
primitives or MVC. MVC and applications compose public APIs. Keep RawPress,
WordPress, hosting, deployment, and provider policies in Forge.

Distinguish RawGo dependencies from managed software and explicit system
prerequisites. Do not remove legitimate application/theme/documentation assets
or dependencies from the managed WordPress application. Do not conceal a new
RawGo dependency behind a wrapper, copied code, or a build script.

Preserve the actual RawPress runtime: bin/rawpress serve, Node.js ingress,
and persistent warm PHP worker pools. Do not replace it with PHP-FPM merely
because that is a familiar hosting architecture. Keep optional infrastructure
choices optional unless an observed requirement justifies a change.

Keep management/coordinator processes distinct from the request-serving
processes. Forge's detached site-ingress proxy is part of the serving path even
though it can outlive the coordinator. Document its ownership, supervision,
configuration, restart, and recovery contract accordingly. Do not characterize
it as a remote management-only process.

Use disposable test data, authorized environments, and existing permissions.
Do not publish, create release tags, purchase infrastructure, or alter customer
production systems. Preserve unrelated work and the external source checkout.

## 1. Execute the existing workflow on Linux

Inspect available authorized Linux environments and select one representative
target. Record its actual architecture, kernel, filesystem/storage arrangement,
runtime versions, and source revisions. Distinguish native execution,
container execution, emulation, and cross-compilation. Do not present a
container's process/service configuration as proof of full-host behavior.

Port host-specific assumptions where necessary, including APFS cp -cR staging,
absolute executable paths, filesystem synchronization, process control, and
startup configuration. Retain useful platform optimizations, with correct
alternatives. Do not assume a fast clone is required for correctness.

Exercise the actual RawPress bridge, PHP workers, database, uploaded assets,
release switching, and rollback on that target. Reuse the existing integration
harness rather than creating a second implementation. Choose database/process
arrangements from existing capabilities and the target; the per-site MariaDB
test fixture is not automatically a required production tenancy model.

Validate the supported service lifecycle: startup, readiness, coordinator
restart, graceful shutdown, failed child process, and recovery without duplicate
runtimes or accidental termination of unrelated processes. If host-reboot or
service-manager behavior is claimed, execute the corresponding isolated test;
otherwise label it unexecuted. Do not require Kubernetes or multiple providers.

If no executable Linux target is available, complete independent work and
provide a parameterized, runnable harness with precise prerequisites. State
that Linux execution remains unverified. Cross-compilation is useful evidence,
but not a substitute. Continue the WAL and application-boundary work that can
be executed in the available environment.

## 2. Prove WAL and snapshot recovery

Inspect the actual WAL format, snapshot contents, synchronization calls,
mutation ordering, replay behavior, compaction threshold, and clean shutdown.
Verify implementation rather than repeating the report's platform syscall
labels. Document the supported writer topology and failure model.

Exercise enough real mutations to cross compaction boundaries and use actual
parent/child process interruption around snapshot creation, synchronization,
publication, WAL replacement/truncation, and reopening. Use deterministic
barriers or targeted fault hooks rather than sleep-only timing. Test both
threshold-triggered and shutdown-triggered compaction, then restart a fresh
process against the same durable files.

Verify the relationship between snapshot and WAL positions: no accepted durable
mutation is lost, no record already covered by a snapshot is applied twice,
and replay preserves operation state, steps, external-effect markers, resource
epochs, cancellation metadata, and event sequence/retention semantics.

Test incomplete trailing frames separately from corrupted interior frames,
invalid lengths, bad checksums, incompatible versions, and relevant write,
short-write, sync, rename, and disk-space failures. Keep recovery allocations
bounded. Do not silently treat all corruption as an expendable torn tail.
Document when repair is justified and when the store must report a failure or
unresolved state. Do not discard acknowledged data to obtain a passing test.

Inspect in-memory/durable-state divergence when persistence fails. An external
effect must not begin on the strength of a failed durable intent write. Define
what happens after ambiguous persistence outcomes without inventing success.

Validate the supported writer topology. If one writer is supported, enforce
that ownership and provide useful diagnostics for unsupported concurrent opens;
do not accidentally claim multi-process safety from an in-process mutex. Do not
add distributed consensus merely to satisfy this test.

Preserve prior crash/reconciliation tests. Distinguish process-crash evidence
from machine/power-loss and hardware guarantees. Add compatibility or migration
coverage for formats the project already promises to support; do not create an
unnecessary permanent compatibility obligation for unreleased experiments.

## 3. Complete the live-runtime boundary evidence

Reuse continuous HTTP traffic and meaningful release-identity checks. Verify
PHP pages, assets, database actions, uploads, and real live interactions through
the site's serving path. Record finite test results rather than universal
zero-downtime claims.

Extend the WebSocket test beyond a single connection surviving cutover. Exercise
an existing connection, a newly connected client after activation, message
routing across the transition, the chosen drain/reconnect policy, and eventual
retirement of old bridge/PHP workers. Record generation identity and cleanup.
A connection staying open is not, alone, evidence that the old runtime was
retired or that new-release events reach the intended subscribers.

Verify failed-release isolation, coordinator interruption after an external
effect, and continued site service while the coordinator is unavailable.
Exercise ingress-process failure separately from coordinator failure according
to the supported supervision design. Detached must not silently mean unmanaged.

Preserve resource ownership enforcement through the real activation boundary.
Rerun stale-owner tests when changing persistence or platform execution. Keep
runtime generation, resource generation, and reconciliation identity consistent.
Do not solve a lifecycle issue by permitting duplicate owners or abandoning
uncertain-outcome handling.

## 4. Separate test instrumentation and prove the existing backup path

Keep the verification mu-plugin and its /__forge/* endpoints explicitly scoped
to tests. They are controlled integration probes, not pre-existing public
RawPress APIs. Ensure normal deployment does not expose test database mutation,
broadcast, diagnostic, or fault-injection endpoints. Provide an exclusion test;
reuse real health contracts or narrowly authorized production diagnostics where
needed. Never weaken access control to simplify the integration test.

Review release-specific test assets and credentials for the same separation.
Keep tenant/resource checks in the real application adapter, not just its
HTTP wrapper, and preserve redaction and secret-file boundaries.

The existing irreversible-migration path creates a SQL dump. Restore that dump
into a separate disposable database and verify expected schema and selected
synthetic data. Do not restore over the active site. Report restore evidence
separately from code rollback and refusal of incompatible rollback. This is
verification of an existing safety mechanism, not a request for a new backup
product or automatic destructive recovery.

## 5. Reconcile and reproduce performance evidence

Explain the benchmark lineage, not just the latest improvement ratio:
- The earlier disk-backed lifecycle result was 250,468,100 ns/op.
- The latest before/after N=1 results are 5,582,803 and 3,149,957 ns/op.
- The latest retained-state result is 4,132,337 ns/op.

Record source revision, exact benchmark name/code, timed operations, state size,
synchronization count, filesystem, race mode, and environment for each available
result. Identify workload or implementation changes. Do not splice these into
one continuous speedup claim. Where historical evidence is unavailable, state
that rather than reconstructing an unsupported explanation.

Compare equivalent snapshot/WAL workloads where practical. Measure sustained
behavior across compactions, growing retained state, concurrent unrelated
resources, and progress output, not only a short steady append loop. Report
tail latency, bytes written/retained, lock wait, resource growth, and cleanup
when they materially affect the result. Keep B/op distinct from total memory
or peak resident-memory usage.

Optimize only demonstrated problems. Preserve acknowledged durability and
pre-effect ordering. Do not suppress synchronization, exclude compaction costs
without disclosure, or replace the measured durable workload with memory-only
execution. Rerun recovery regressions after durability/performance changes.

## Delivery and completion

Run affected uncached tests, applicable race checks, vet, isolated primitive
builds, and ordinary-Go/MVC consumer proofs. Keep dependency-independence
verification separate from an all-in-one workspace build. Record exact commands,
actual environments, failures, fixes, and unexecuted checks.

Update existing documentation and the claim-to-evidence map rather than creating
conflicting summaries. Deliver a repeatable Linux integration/recovery command
sequence, deterministic WAL/compaction crash tests, test-fixture isolation,
backup-restore evidence, benchmark reconciliation, and justified implementation
fixes. Include cleanup instructions for test processes and data.

Finish with what changed, what was executed, remaining supported-scope boundaries,
and the next useful increment. Do not claim complete commercial-platform
readiness or manufacture new gates to prolong this assignment. Once this bounded
increment is complete, carry its reusable improvements back into ordinary RawGo
development and independent module publication preparation.
