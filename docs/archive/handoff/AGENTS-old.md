# RawGo — Standing Engineering Instructions

## Authority and workspace

Work in `/Users/ericsonweah/Sites/projects/GoLang/RawGo`. The user reports that this directory begins empty. Inspect the actual directory and applicable instructions before changing anything. These handoff documents are intentional project inputs. Preserve unexpected existing work and reconcile the current state rather than assuming emptiness on later runs.

Authority within this handoff: current explicit user instructions take precedence; this file defines standing project policy; `RAWGO_ANTIGRAVITY_ASSIGNMENT.md` defines the active engineering assignment; `RAWGO_ACCEPTANCE_CRITERIA.md` defines the evidence needed to assess it. The latter two complement this policy. If an instruction genuinely conflicts with a higher-priority instruction, identify the conflict explicitly. Do not treat routine implementation decisions as reasons to stop for approval.

The architecture below is agreed and mandatory. Antigravity owns its implementation. Only the user may revise the architectural requirements. Optimize how the architecture is realized; do not silently replace it, weaken its constraints, or rewrite this file to authorize a shortcut.

## Identity: RawGo is Go extended

RawGo is a cohesive, 100% zero-third-party-dependency, batteries-included full-stack application ecosystem. It provides powerful, self-contained standalone primitives and an opinionated MVC framework composed from those same primitives.

Go provides the native foundations. RawGo extends those foundations into independently useful application capabilities. Use native functionality wherever it meets the need. Go's maintainers maintain the standard library; RawGo maintains the additional behavior it implements, its correct use of native capabilities, and compatibility with supported Go versions.

A RawGo primitive is a foundational product within this ecosystem. It can be a substantial subsystem with a complete public API and developer experience. The word primitive describes its role in RawGo, not a requirement to be small, low-level, or a thin wrapper around the standard library.

## Non-negotiable dependency boundary

RawGo-owned source, runtime, development, tests, generators, examples, and required build workflow use only the Go standard library/toolchain and RawGo-owned implementation. The frontend uses vanilla JavaScript, CSS, HTML, and native browser APIs.

- No third-party runtime, development, test, build, optional, peer, or transitive package dependencies.
- No required frontend framework, npm package, bundler, preprocessor, CDN library, external generator, CGo implementation library, or helper executable that supplies missing implementation.
- Separately distributed packages, including `golang.org/x/...`, are not standard-library packages for this policy.
- Do not vendor, bundle, copy, rename, or relabel a third-party library to make the dependency graph appear empty. Reading standards, specifications, documentation, and research is allowed; implement the required extensions natively.
- Editors, Antigravity, and independent inspection tools are engineering tools, not application dependencies. They must not become declared, imported, vendored, or required build/test dependencies. The supported workflow must work without them.
- Do not hide dependencies in generated files, build tags, test imports, workspace configuration, downloaded scripts, browser assets, or mandatory user-supplied adapters.

External databases, mail servers, and similar services are operational dependencies. They may be needed for particular capabilities and must be disclosed, with reproducible configuration for verification. Their RawGo clients still satisfy the source-code dependency rule. An external server does not supply a missing Go client implementation. Zero package dependencies is not zero operational dependencies.

The standard library/toolchain remains an allowed native foundation, including its own maintained implementation details. This policy does not require rebuilding Go itself.

## Developer freedom: take nothing away; give everything

The dependency commitment governs RawGo's implementation, not consuming applications. Developers may freely use their preferred third-party packages, services, and frameworks in applications they build.

Interoperability must work in both directions: users can bring external tools into their RawGo applications, and existing Go applications or frameworks can consume individual RawGo primitives without adopting MVC. Third-party adapters can live in the consuming application outside RawGo's code and dependency graph. Provide meaningful extension points without making those adapters prerequisites for RawGo's claimed built-in capabilities.

## Required architecture: independent modules, MVC through composition

### Independent and completely self-contained primitives

Each primitive is an independent Go module with its own public API, version policy, documentation, tests, and isolated build capability. Repository organization is separate: Antigravity chooses one repository or several, the source layout, internal packages, and the concrete module inventory.

A standalone primitive must not import, call, require, or depend on another RawGo primitive, shared RawGo runtime, mandatory common contracts package, or MVC infrastructure. It must work without sibling checkouts, another primitive installed, or a workspace supplying hidden dependencies. This applies to its mandatory development and test workflow too.

RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive. The resulting copy must be complete and independently usable, not a symlink, generated fetch, or runtime call back to the original. Track origins so relevant fixes can be evaluated across copies. This permission applies to RawGo-owned implementation, not third-party libraries.

Standalone use requires no MVC bootstrap, container, project directory conventions, application lifecycle, or universal RawGo base type. New primitives can deliver value independently and enter MVC when useful; every primitive need not be integrated immediately.

### Native Go interoperability

Use standard contracts at integration boundaries where suitable, including `http.Handler`, `context.Context`, `io.Reader`, and `io.Writer`. Preserve ordinary Go interoperability while adding richer capabilities. Add focused interfaces for concrete consumer needs, defining them where consumed when appropriate. Document compatible conventions without requiring primitives to import a universal RawGo contracts module.

### MVC composition and transferable knowledge

Support two equally legitimate experiences: unopinionated standalone composition and opinionated, integrated MVC application development.

MVC connects the actual standalone primitives through their supported public APIs. The MVC integration layer may depend on first-party RawGo primitives; primitives may not depend on each other. Cross-primitive orchestration belongs in MVC or consuming applications.

MVC coordinates configuration, startup, shutdown, middleware assembly, and application conventions. It uses the same primitive implementation, API, semantics, and behavior available to standalone consumers. Do not create a separate MVC edition of a primitive. Make integration-specific defaults explicit and record the integrated versions.

Learn once, apply everywhere: developers retain primitive knowledge while learning MVC conventions. Keep application business operations reusable from HTTP controllers, CLI commands, and background jobs.

### Modular execution and explicit resource ownership

Start MVC with modular in-process composition. Preserve boundaries allowing separately operated workers when justified; module independence does not require network separation. Use direct calls for ordinary operations and defined asynchronous behavior for background work and real-time delivery.

Propagate native contexts, deadlines, and cancellation through relevant operations. Define ownership, cleanup, shutdown, retries, and capacity limits where applicable. Importing a primitive must not unexpectedly start workers, open connections, or create global application state. Start resources explicitly according to application configuration.

Batteries-included means dependable capabilities are available and integrated. It does not require activating every resource in every application.

### Coherent native-web frontend

Provide server-rendered HTML as the functional baseline, enhanced by vanilla JavaScript and CSS for reactivity, navigation, and real-time interaction. Views, forms, validation responses, assets, and interactive behavior must form one coherent application experience.

Antigravity chooses template syntax, component model, asset handling, and browser mechanisms within these requirements. Evaluate native Go facilities where suitable. Do not impose a template language or browser architecture merely because another Raw ecosystem project uses it.

## Full-stack destination

Build a complete application development experience, using Laravel-like breadth as a reference for completeness while establishing RawGo's own idiomatic Go identity. Account for HTTP, security, authentication, authorization, sessions, validation, persistence, database evolution, caching, views, forms, assets, frontend interactivity, background work, scheduling, events, real-time communication, mail, notifications, file handling, configuration, developer tooling, observability, testing, and documentation.

These are capability outcomes, not a required list of package names, a fixed module count, a directory tree, or an imposed execution order. Keep a capability ledger distinguishing delivered, incomplete, blocked, and unverified behavior. Do not silently narrow this destination to an HTTP toolkit, scaffold, or demonstration application.

Claim completeness through working workflows, including applicable failure paths. Do not use empty interfaces, no-op implementations, TODOs, in-memory substitutes, or examples requiring external packages as evidence that a broader promised capability is complete.

## Implementation authority and working behavior

Antigravity chooses repository layout, internal package design, names, algorithms, abstractions, implementation sequence, and optimizations within the fixed architecture. Use findings and measurements to make those choices; do not transplant another framework's source structure or conventions by default.

This handoff authorizes local inspection, architecture realization, source creation, documentation, tests, fixes, local builds, and appropriate local version-control work. Do not stop after planning or ask for routine permission to continue authorized engineering.

No remote owner, repository, public module path, license grant, credentials, or publishing authority has been supplied. Do not create remote repositories, push source, publish modules or releases, upload artifacts externally, or deploy services under this local assignment. Prepare concrete local candidates and identify unresolved public metadata without allowing those decisions to block independent local work. Never invent an owned public destination.

Use native, documented, reproducible local first-party module resolution where needed for MVC development before publication. Such resolution must not mask a primitive's dependence on sibling modules. A convenient workspace is not proof of standalone independence.

If a real blocker requires missing access, a material user decision, or a change to the architecture, state the exact blocker and continue independent work that remains authorized. Do not change the architecture to conceal the blocker.

## Evidence, continuity, and honest reporting

Verify dependency compliance across supported features and build paths. Use meaningful tests and relevant failure cases for correctness, security, reliability, accessibility, performance, resource management, and compatibility. Use native test, race, fuzz, benchmark, and browser facilities as appropriate to the implementation and environment. Record unsupported checks and their effect on qualification.

Demonstrate all three properties: each primitive builds/tests in isolation; an ordinary Go application uses it directly; and, when integrated, MVC uses the same primitive implementation through its public API.

Create a durable engineering progress record at a location you choose and link it from the root `README.md`. Record decisions, the capability ledger, exact commands and relevant environments, evidence locations, failures, limitations, remaining work, and the next actionable steps. Keep reports synchronized with actual source and results. On continuation, inspect current work before trusting an older report.

Finish substantial increments with verification and documentation, then continue the unfinished assignment. A checkpoint is not permission to label the entire ecosystem production-ready. If a session ends, leave a precise, executable continuation state. Do not fabricate test results, production readiness, performance superiority, or completion.
