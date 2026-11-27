# RawGo — Initial Antigravity Engineering Assignment

## Mission

Build RawGo from its initial state at `/Users/ericsonweah/Sites/projects/GoLang/RawGo` into the application ecosystem defined by `AGENTS.md`, with real implementations, documentation, and reproducible qualification evidence.

The user reports that the directory is empty before installing this handoff. Verify the actual workspace. This assignment is for Antigravity to perform engineering; a plan, architecture essay, generated scaffold, or list of recommendations is not the deliverable.

Read `AGENTS.md` and `RAWGO_ACCEPTANCE_CRITERIA.md` before making implementation decisions. The architecture is mandatory. You choose how to realize it and the order of work. This document does not prescribe a source tree, module inventory, algorithm, template language, storage engine, or development sequence.

## Start engineering in the same session

1. Inspect the workspace, applicable instructions, source if any, version-control state, and available native tooling. Preserve existing work. Establish the actual operating system, Go toolchain, and relevant browser capabilities; do not assume a current Go version or preinstalled service.
2. Turn the required outcomes into a concrete implementation plan and capability ledger. Record module/public-contract decisions and why they satisfy the architecture. Separate implemented facts from proposed design.
3. Choose a meaningful first increment and implement it immediately. It must create independently useful behavior and contribute toward the integrated full-stack destination. Continue implementation, integration, verification, and documentation without an artificial approval stop after planning.

Do not wait for a GitHub owner, final public module namespace, release license, or production credentials to begin local work. Choose and document appropriate provisional local identities without claiming they are owned public endpoints. Reconcile publication-related decisions before a later authorized public release.

## Engineering outcomes

### Independently useful primitives

Develop self-contained, standalone Go modules that solve concrete application problems and can be consumed by ordinary Go applications. Establish clear supported behavior, public contracts, configuration, lifecycle/resource ownership, error handling, and versioning policy.

Provide standalone documentation and working examples. Prove isolated build/test and direct use for every primitive, including mandatory test paths. Document each module's supported environments and capabilities. Do not use a mandatory shared RawGo package or sibling module as the hidden foundation of a supposedly standalone primitive.

Use Go's native foundations fully. Where the standard library lacks functionality needed to deliver a promised capability, implement the required first-party extension and assess its relevant protocols, failure modes, and compatibility. Do not replace a missing built-in capability with an instruction for consumers to install an external library. Avoid inventing new cryptographic algorithms; use native maintained cryptographic facilities for their supported purposes.

### Integrated, opinionated MVC

Build MVC through actual composition of the standalone primitives' public APIs. Keep orchestration and application conventions in the integration/application layer. Identify the primitives and versions integrated, and document any MVC-specific defaults.

Provide an idiomatic application model with useful conventions and coherent configuration. Enable developers to access the same primitive behavior directly when needed. Preserve business-operation reuse across request handling, commands, and background work.

Begin as a modular in-process application with explicit resource startup and shutdown. Support justified worker separation without turning primitive boundaries into compulsory network services.

### Complete application workflows

Demonstrate a coherent application built with RawGo that exercises real server-rendered pages, assets, forms, validation, identity and permissions, persistence, and progressively enhanced frontend behavior. Extend its workflows to exercise the delivered background-work, event, real-time, mail/notification, file, cache, and operational capabilities rather than showcasing disconnected feature names.

Choose the demonstration domain and its implementation. The example is an integration proof and developer reference, not a substitute for reusable primitive quality or the complete MVC product.

Persistence must be durable where the workflow promises durable state. Database evolution and transaction behavior need evidence for the implementations claimed. An ORM label, a fake driver, or process-local state is not evidence of those capabilities. External services needed for integration must have explicit configuration and documented test conditions.

### Developer experience

Provide discoverable documentation for installing and directly using each primitive, building an MVC application, configuring supported services, running native checks, diagnosing failures, and operating resources safely. Document capability limits and migration/version policy.

Create a root `README.md` as the durable entry point once engineering begins. Link the active engineering progress record and relevant architecture, module, usage, verification, and remaining-work documentation. Choose the locations and organization of implementation documentation yourself.

Any CLI, generator, or application starter that is implemented must produce functional, policy-compliant output. Generated code, assets, examples, and its required workflow are subject to the same dependency rules. Verify their output instead of qualifying only the generator executable.

## Scope and capability ledger

Account for every capability family listed in `AGENTS.md` and the acceptance criteria. Choose concrete, useful initial support for each and document what that support does and does not cover. Full-stack scope does not require every possible database, transport, cloud service, or authentication provider. It does require genuine implementations for the chosen support and honest gaps for the unfinished scope.

Select module boundaries and prioritize work based on architectural fit, application value, and integration needs. A primitive may mature before MVC needs it. Do not create empty modules simply to make the inventory look complete or force every primitive into MVC prematurely.

Engineering increments are checkpoints within this assignment. Do not reinterpret a completed increment, passing demo, or broad plan as completion of RawGo. Continue the highest-value unfinished work while time and tools permit.

## Qualification and evidence

Implement and execute the acceptance checks in `RAWGO_ACCEPTANCE_CRITERIA.md` using concrete commands and artifacts appropriate to your design. At minimum, qualify isolated primitives, direct ordinary-Go consumers, and same-implementation MVC integration.

Use supported standard-library/toolchain checks appropriate to the source, including concurrency and failure-path verification where relevant. Record commands, toolchain/platform details, results, limitations, and reproducible inputs. Do not require third-party test frameworks or development packages for the supported workflow.

Verify dependency compliance for the real compiled/tested feature paths and frontend assets. Native first-party MVC dependencies are allowed; standalone inter-primitive dependencies are not. Confirm that local workspace conveniences do not hide violations.

Assess security and failure behavior of the implemented scope, not only successful requests. Include resource bounds, cancellation, cleanup, permission failures, malformed input, persistence errors, and asynchronous delivery semantics where applicable. Document intended durability and delivery guarantees rather than implying stronger guarantees than implemented.

Report local portability results accurately. If macOS is the current host, that does not prove Windows/Linux runtime behavior. Cross-compilation is not runtime qualification. Mark missing platform or service checks as unverified and state their impact; continue independent checks.

## Autonomy, boundaries, and continuity

Follow `AGENTS.md` for authorized local work and external-action boundaries. Local engineering should proceed without repeated requests to approve names, package layouts, algorithms, tests, or ordinary fixes. Do not publish, push, deploy, or create remote infrastructure under this assignment.

If the assignment spans sessions, maintain a reliable progress record linked from `README.md`. It must include current source/module state, decisions and provisional identities, the capability ledger, evidence and failures, unresolved blockers, remaining qualification, and exact next actions. Record whether local first-party resolution depends on workspaces or replacements and how standalone checks bypass those conveniences.

On every continuation, inspect the actual repository and reconcile it with the record. Preserve sound completed work, diagnose new failures, and continue unfinished implementation. Do not initialize a second project or repeat completed phases simply because the original directory was described as empty.

## Completion report

When reporting a substantial checkpoint or the final candidate, provide:

- What was implemented and its concrete developer-visible behavior.
- The current standalone primitive inventory and actual MVC integration.
- Capability coverage, unfinished scope, and remaining limitations.
- Exact verification commands, results, environment, and evidence locations.
- Dependency and independence findings, including supported build configurations.
- Instructions to run the reference application and reproduce relevant checks.
- The location of the linked progress record and the next actions if work remains.

State readiness only for the scope actually qualified. A candidate is complete only when the agreed scope and applicable acceptance evidence support that conclusion. Otherwise report the specific incomplete, blocked, or unverified work and continue it. No publication is part of completion.
