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
