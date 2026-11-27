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
