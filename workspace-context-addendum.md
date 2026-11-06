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
