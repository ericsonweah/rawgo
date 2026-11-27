# RawGo acceptance criteria and evidence

## Authority and purpose

`AGENTS.md` is the canonical source of architectural and engineering constraints. `RAWGO_ANTIGRAVITY_ASSIGNMENT.md` is the active assignment. `START_HERE.md` is the human entry point. This document defines evidence and acceptance outcomes; it does not prescribe repository layout, module inventory, storage engines, algorithms, template syntax, or application-specific API signatures.

The user reports that `/Users/ericsonweah/Sites/projects/GoLang/RawGo` is initially empty. Inspect the actual directory before engineering work. Treat the reported state as context, not as an inspection already performed. Preserve unexpected existing work.

Deliver working engineering increments while pursuing the complete assigned platform. A plan, architecture document, scaffold, isolated demonstration, or partial feature list does not complete the full assignment. Conversely, a useful verified increment must not be labelled as full-platform qualification.

## 1. Architecture acceptance

| Gate | Required outcome | Evidence |
| --- | --- | --- |
| Independent products | Every standalone primitive has an independent Go module boundary, public API, version policy, documentation, meaningful tests, and isolated build capability. | Module inventory, public usage example, supported environments, and isolated build/test results. |
| Self-contained implementation | No primitive requires, imports, calls, or depends on another RawGo primitive, shared RawGo runtime, or MVC infrastructure. No sibling checkout or workspace trick supplies a hidden dependency. | Inspect source, module metadata, generated code, and dependency graphs for supported build configurations; repeat qualification outside the development workspace. |
| First-party incorporation | Any incorporated RawGo-owned implementation belongs to and is maintained by the receiving primitive independently. | Record origin, incorporation point, local changes, and how relevant fixes are evaluated across copies. No runtime or build dependency on the originating primitive. |
| Native contracts | Integration uses suitable native Go contracts and focused interfaces justified by actual consumers. | Ordinary Go application examples and tests showing relevant cancellation, I/O, HTTP, and error semantics without a mandatory universal RawGo type or container. |
| MVC composition | MVC uses the actual standalone implementations through supported public APIs. First-party dependencies from MVC to primitives are allowed. | Trace each integrated capability to its primitive, module version or exact source state, and public call boundary. No MVC-specific fork of the same primitive. |
| Transferable knowledge | Primitive APIs and semantics remain recognizable and consistent in standalone and MVC use. | Matched standalone/MVC examples; explicit documentation and tests for MVC-specific defaults and conventions. |
| Modular application | MVC begins with in-process composition and permits justified worker separation without forcing network boundaries between modules. | Working application and documented process/resource model. Ordinary operations do not acquire mandatory remote infrastructure solely because modules are independent. |
| Reusable operations | Business operations can be invoked from the relevant HTTP, CLI, and background entry points without copying their implementation into each entry point. | End-to-end checks exercising shared behavior through the delivered entry points. |

Do not interpret MVC composition as permission for dependencies between standalone primitives. Cross-primitive coordination belongs to MVC or the consuming application. New primitives may remain standalone until integration is useful; qualification of MVC integration applies to the primitives actually integrated.

## 2. Zero-dependency acceptance

The prohibition covers RawGo-owned source, runtime, development, tests, generators, frontend assets, and required build workflow. Assess direct, indirect, optional, peer, tool, generated, and supported build-specific dependencies. A clean runtime dependency list alone is insufficient.

Accept only Go's standard library/toolchain, RawGo-owned implementation, vanilla JavaScript, CSS, HTML, and native browser APIs within the boundaries in `AGENTS.md`. Separately distributed Go packages, including `golang.org/x` packages, do not become standard-library code because Go's organization maintains them. Vendoring, bundling, copying, renaming, or relabelling third-party library implementation does not satisfy the rule.

Required evidence:

1. Inventory all module manifests and required development/build/test/generation commands. Explain every required executable and asset source.
2. Inspect package dependency graphs including tests and supported configuration variants. Identify the supported feature/build matrix rather than claiming an unbounded platform matrix.
3. Inspect frontend import paths, generated output, asset loading, and documentation setup commands for undeclared downloads or required third-party tooling.
4. Verify every standalone primitive from an isolated source copy without sibling modules, replacement links, or an active workspace. Use an installed compatible Go toolchain and a fresh module cache; disable module downloads for the proof.
5. Record actual commands and outcomes. Appropriate commands may include `go list -deps -test -json ./...`, `go test ./...`, and `go build ./...`, with `GOWORK=off`, `GOTOOLCHAIN=local`, and `GOPROXY=off` for the isolated proof. Adapt commands to the actual module and platform; explain equivalent verification.

Preparing the installed Go toolchain is distinct from fetching application dependencies. Do not interpret a missing compiler as proof that the implementation requires external packages. Do not mistake a warm module cache for proof that no downloads or external dependencies are needed.

MVC may need local first-party module resolution before public module locations exist. A documented, reproducible bootstrap using the actual local first-party source is acceptable for MVC qualification. Inventory that resolution and show that it adds no third-party code. It must not mask a primitive's inability to build independently. Do not require public publication merely to prove local MVC integration.

Operational databases, mail services, or other declared services are separate from package dependencies. Disclose them, configuration requirements, and the native client implementations used. Consumer applications remain free to add third-party packages; their choices must not enter RawGo's required implementation or verification dependency graph.

## 3. Complete capability scope ledger

Maintain a current ledger covering every row below. Choose its location and format. For each capability record: implementation status, standalone ownership where applicable, MVC integration status, supported behavior, evidence location, actual verification result, and known limitations. Use explicit states such as planned, implemented but unverified, verified, or blocked. A capability is not verified merely because a package or command exists.

| Capability | Minimum acceptance outcome to account for |
| --- | --- |
| HTTP application development | Real requests reach the intended behavior with documented routing, request, response, middleware, and error semantics. |
| Security | Concrete protection boundaries are documented and tested, including relevant unsafe input, trust, confidentiality, and abuse paths. |
| Authentication | Supported identity and credential workflows succeed and reject invalid credentials with appropriate state handling. |
| Authorization | Access decisions protect actual operations and resources, including denial paths and cross-user access. |
| Sessions | Documented creation, persistence, expiry, invalidation, and applicable renewal behavior work across the supported lifecycle. |
| Validation | Invalid input is rejected consistently; valid input reaches the operation without bypassing server-side checks. |
| Persistence | Supported data operations preserve documented consistency, error, cancellation, and restart behavior. |
| Database evolution | Changes to stored application structures can be applied and managed through a documented, repeatable process with clear failure behavior. |
| Caching | Cache lifetime, invalidation, misses, failures, and concurrency have explicit, tested semantics. |
| Views | Server-rendered pages and reusable view behavior work with safe handling of dynamic values. |
| Forms | Forms submit meaningful application operations and present usable success and validation feedback. |
| Assets | Required application assets load correctly through the supported page and navigation paths without third-party build requirements. |
| Frontend interactivity | Vanilla enhancement delivers the documented interaction while preserving the functional HTML baseline. |
| Background work | Submitted work executes with defined ownership, failure, retry, shutdown, and any claimed durability semantics. |
| Scheduling | Due work runs with documented timing, overlap, cancellation, and failure behavior. |
| Events | Event dispatch, ordering where promised, error propagation, listener lifetime, and concurrency have documented behavior. |
| Real-time communication | A real client receives the intended update with access controls, disconnect handling, and bounded resource use. |
| Mail | A real native transport path produces and delivers the documented message behavior to the supported endpoint or controlled protocol fixture. |
| Notifications | The delivered notification workflows connect application events, recipient access, and supported delivery behavior. |
| File handling | Supported upload, access, storage, and cleanup behavior works with relevant containment and size boundaries. |
| Configuration | Documented configuration loads and validates consistently, including failures and handling of sensitive values. |
| Developer tooling | Delivered commands perform useful operations with actionable errors and a reproducible native workflow. |
| Observability | Relevant requests and work expose useful diagnostics and outcomes without leaking protected values. |
| Testing | Meaningful automated and native-browser verification can be repeated within the dependency constraints. |
| Documentation | A developer can independently build, test, run, and use delivered capabilities from accurate instructions. |

The ledger preserves full-stack breadth; it is not a prescribed primitive inventory. Related capabilities may share an appropriate ownership boundary. Do not silently delete requirements, redefine them into trivial behavior, or declare full completion by narrowing the supported platform to an unfinished demonstration. Explain supported targets, exclusions, blockers, and their effect on qualification.

## 4. End-to-end workflow and negative-path matrix

Use one or more representative applications to connect the delivered platform capabilities. Choose the domain and implementations. Demonstrate actual behavior across boundaries rather than replacing the entire integration with mocks.

| Workflow | Successful path | Required relevant failure or boundary checks |
| --- | --- | --- |
| First use | A developer follows documented setup and starts a useful application. | Missing/invalid configuration fails clearly; no hidden sibling checkout, package download, or editor dependency. |
| Account and access | A supported user authenticates and performs a permitted operation. | Invalid credentials, expired/revoked session, unauthenticated access, insufficient permissions, and cross-user resource access are denied. |
| Form to stored state | A server-rendered form submits validated data that is persisted and shown correctly. | Malformed input, oversized input, duplicate/repeated submission where relevant, persistence failure, and output containing executable-looking text. |
| Stored-state evolution | A documented evolution step updates application storage and subsequent operations use it correctly. | Repeat execution, incompatible state, interruption, and recovery behavior relevant to the claimed support. Do not claim rollback or atomicity without proving it. |
| Cache and authoritative state | A cached read reflects the documented lifetime and invalidation behavior. | Expiry, missing data, invalidation after change, concurrent requests, and backend failure do not violate documented semantics. |
| Background operation | An application action schedules or submits work, and completion is observable. | Failure, cancellation, retry limits, duplicate delivery where applicable, capacity exhaustion, and shutdown/restart behavior match declared guarantees. |
| Event to notification | A genuine application event reaches its intended notification or mail recipient. | Delivery failure is visible; unauthorized recipients receive no protected content; retries follow documented semantics. |
| Real-time interaction | An authorized browser receives and renders an application update. | Unauthorized subscription/action, client disconnect, stale session, malformed message, and slow-client pressure are handled with bounded resources. |
| Files | An authorized user performs the supported file operation and retrieves the intended content. | Traversal attempts, forbidden access, excessive size, invalid metadata, interrupted transfer, and cleanup failures are tested where applicable. |
| Browser experience | Initial load, direct deep link, refresh, forms, and enhanced navigation load the required assets and content. | JavaScript-disabled baseline, invalid responses, navigation errors, and reconnection paths retain usable documented behavior. No claim that every enhancement itself works without JavaScript. |
| Shutdown and isolation | Explicitly started resources stop predictably and application instances retain their own state. | Cancelled requests, partial startup failure, repeated cleanup where supported, and multiple instances do not leak work or corrupt unrelated state. |
| Diagnostics | Operators can relate a failed action to useful logs or other delivered signals. | Passwords, session material, authorization credentials, sensitive configuration, and protected application data are not exposed through ordinary diagnostics or error pages. |

Select concrete attacks and failure injections appropriate to the actual implementation. For example, establish authorization failure through a second user trying a real resource operation, and establish output handling through rendered browser behavior, not only a string comparison. Explain relevance when a matrix item is not applicable to a particular increment. An unimplemented capability remains outstanding at platform scope.

## 5. Native verification workflow

Use Go's standard library and toolchain for required code verification. Appropriate checks include formatting, compilation, static checks with `go vet`, ordinary tests, supported race detection, targeted benchmarks, and bounded fuzzing when they address actual risks. Run module-level checks for every affected module; a root command that misses nested modules is insufficient.

Use native browser inspection and reproducible manual browser steps where browser behavior matters. Record browser/version, steps, expected and observed behavior, and relevant console/network findings. Optional external engineering observation must not become a required third-party development dependency. Do not introduce external test frameworks or browser automation packages into the required workflow to obtain a green result.

Controlled protocol fixtures, temporary resources, and failure injection may be implemented with the standard library. Document what they validate and what still requires a real external service. Do not equate a fixture result with universal compatibility or successful delivery to an untested provider.

If a check cannot run, mark it blocked or unverified, state why and what remains necessary, and continue independent authorized work. Never convert missing browser, service, platform, or credential access into a pass. No test suite proves automatic security or unlimited reliability.

## 6. Evidence record and qualification decision

For each meaningful verification result retain enough information to reproduce it:

- Source identity: commit when available, otherwise a precise file/source snapshot identity.
- Module or capability, environment, installed Go version, operating system, relevant browser/service versions, and supported configuration.
- Exact command or browser procedure, meaningful inputs/fixtures, expected behavior, and observed result.
- Pass, failure, blocked, or unverified status; relevant output or diagnostics; known limitations and follow-up work.
- Dependency/isolation conditions and any disclosed first-party bootstrap or operational services.

Keep secrets and personal data out of reports, screenshots, fixtures, examples, and source control. Use controlled test identities and disposable data.

An interim increment may be accepted as a verified increment when its stated scope and applicable gates pass, with unfinished full-stack capabilities visible in the scope ledger. Do not stop at a plan or demonstration and treat the overall engineering assignment as complete.

Full-platform completion requires the complete assigned scope to be implemented, integrated where required, documented, and supported by applicable evidence. Report unresolved defects and unverified claims explicitly. Publication metadata or remote configuration must not be invented; local engineering may continue while those facts remain unresolved. Qualification does not itself authorize publication, deployment, or creation of external resources.

The closing report must state what was delivered, which architecture and scope gates passed, which tests actually ran, remaining failures or blockers, supported environments, and whether the result is an interim increment or the completed assigned platform. Claims must match the evidence.
