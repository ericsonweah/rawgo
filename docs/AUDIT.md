# Production audit: implementation checkpoint

**A general production release is not justified.** This batch repaired reproduced
security, lifecycle, integration and audit-integrity defects. It also identified
remaining security exposure and incomplete independence that prevent a clean
readiness conclusion. This is a durable checkpoint in the requested ecosystem
audit, not a claim that all 36,657 public declarations were semantically reviewed.

Baseline revision: `c3fe183bea547964ebd4d21bc641623156a21799`; clean `master`
tracking `origin/master`. Work began November 16, 2026, continued November 17 UTC.
Environment: macOS amd64, Go 1.27.3, Node 24.21.0, installed Chrome. SQLite CLI
3.54.1 was selected for supplemental JSONB comparisons; system SQLite 3.43.2 lacks
the tested interface. No dependencies were added. No production data, public
listeners, publication, deployment, commits or pushes were performed.

Applicable guidance read: root `AGENTS.md` and
`RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt`; no additional applicable AGENTS files
were found. Baseline was recorded before substantive edits. Changes in this batch
are reviewable in the working tree; baseline had no unrelated modifications.

## Evidence and actual scope

- [Complete inventory](audit/inventory.json): 775 Go modules, 301 primitives,
  MVC and 473 examples; 4,009 module Go files including 1,659 test files after repairs;
  36,657 exported declarations and 478 executable entry points. It records module
  paths, Go directives, source import sets, API locations, documentation paths and
  build/generator constraints. It is an index, not a verdict on every algorithm.
- [Per-primitive qualification](audit/PRIMITIVES.md) maps every primitive and its
  [declared MVC version](audit/declared-versions.json) to its
  isolated check, public consumer example and MVC import presence. The inventory
  finds imports of all 301 in MVC source/tests. There are 459 no-MVC examples;
  300 primitives have such consumers. Realtime now has a verified external-package
  public-API example inside its own distribution. Example import presence is not
  execution coverage of every API or proof of public version availability.
- [Module attempts](audit/runs/index.json) retain initial failures and follow-ups;
  [latest command results](audit/latest-module-results.json) distinguish 300/301
  passing primitive command suites and 471/473 passing example command suites.
  SQL and two external-runtime examples remain failed. The whole MVC module has
  not completed one clean final `go test ./...` sweep; package-level evidence is
  described below. Passing command suites include skips.
- Frontend manifests identify `@rawgo/frontend` 1.15.0 (55 exports, 44 aliases)
  and `@rawgo/reactive` 2.2.0 (42 exports, 6 aliases). The implementation is JS,
  HTML, CSS and browser APIs; static scans found no declared external packages.
  Complete implementation provenance and computed-import review remain open.
- All source was indexed and module checks attempted. Semantic inspection and
  new regression work concentrated on file handling, authentication/tenancy,
  CSRF, lifecycle/resource ordering, diagnostics delivery and verification tools.
  Other subsystems have existing-test evidence, not a complete manual audit.
  Scientific algorithms, cryptographic standards claims, dead/stub code, every
  configuration path and all historical documentation remain to be reconciled.

The original `RAWGO_SKIP_NODE=1 RAWGO_JOBS=4 sh scripts/verify_all.sh` passed its
775-module dependency scan, limited security/header audit and local-proxy release
self-test. Its network tests then failed under the sandbox's loopback prohibition.
Those failures are environmental, not product diagnoses. Host-permitted bounded
sweeps supplied the meaningful module results. The release self-test still reported
two unresolved public metadata fields; it did not publish or validate real tags.

The final strict dependency scan passed 775 module graphs, 4,009 Go source files
and 655 JS/MJS files. Its graph result does **not** detect the filesystem-based
frontend test coupling below. Read [VERIFICATION.md](VERIFICATION.md) for commands,
prerequisites, scanner limits and timeout cleanup requirements.

## Findings and repairs

| ID | Severity / component | Evidence and impact | Status / verification |
|---|---|---|---|
| A01 | High — HTTP and unified/uhttp upload MIME checks | Submitted MIME could override sniffed disallowed content; forged HTML admitted as image | Reproduced and repaired in both independently maintained copies. Header is metadata, not allowlist authority. Isolated/race suites pass; `upload-repro.log` retains failing cases |
| A02 | High — upload persistence | `O_TRUNC` followed destination symlinks/hardlinks; short/failed copies could destroy prior data | Both copies now use `os.Root`, a private exclusive staging file, exact byte count, sync/close and rename, with cleanup on error. Link and failed-copy regressions pass. Directory-entry power-loss durability is not promised |
| A03 | High — static confinement | `EvalSymlinks` then separate open had a check/open race | Both copies now open through `os.Root`, including indexes. Existing range/boundary tests pass. The race exploit itself was characterized from source, not reproduced |
| A04 | High — core and root MVC tenant selection | Anonymous, admin and `default`-tenant requests could establish or override a tenant with headers | Reproduced and repaired. Headers must match a trusted context or authenticated identity. Regression, RLS integration and targeted root/core race checks pass |
| A05 | High — generic CSRF bypass | Arbitrary Authorization, X-Requested-With and other submitted headers exempted requests | Reproduced and repaired in core/root MVC. Generic exemption requires a verified request token; session requests still require CSRF. Tests/Node fixtures use real signed cookie/token exchanges. Route-specific exemptions remain A15 |
| A06 | High — core lifecycle | Concurrent starts, failed start/attach cleanup, providers closed before consumers, and workers starting before providers | Lifecycle serialized; waiting honors cancellation; failed app is terminal; cleanup errors joined; rollback uses a fresh five-second context. Consumers start after providers and drain before provider shutdown. Regression/race coverage includes queued work and public HTTP upload/persist/retrieve |
| A07 | Medium — dependency verifier | Audit synthesized manifests/replacements, ignored tab directives, testdata, hidden/nested source and foreign-tag imports | Reproduced bypasses. Readonly graph audit, all-source import checks, nested-module rejection and source-local generator policy added; regression suite passes |
| A08 | Medium — frontend dependency scanner | One-line grep missed multiline/nested dependency declarations; bundled spelling and hidden manifests omitted | Standard-library JSON scanner checks all six dependency fields and node_modules without removing evidence first. Regression and canonical isolation script pass |
| A09 | Medium — ordinary examples | Nine Go directives below required primitive version; stale Lyapunov fields; unkeyed spatial/Tutte literals; stale MCP/SQLite/GraphQL versions | Corrected public-API use and versions, including six root/core catalog version values against the actual MVC requirements. Build/vet/test follow-ups pass. MCP tests retain older supported negotiation and verify the current default |
| A10 | Medium — session failover fixture/integration | Failover relied on identity headers and copying a cookie without shared session state; foreign-version session Save correctly rejected | Root `Options.SessionStore` accepts an application-owned public store. Test uses shared state and genuine signed cookies across two app instances. Targeted race check passes; distributed-store behavior remains unverified |
| A11 | Medium — browser mutation workflows | OpsBoard custom layout omitted a token; isomorphic clients relied on X-Requested-With | SSR exposes an escaped token, native fetch sends it with the signed cookie. Real browser/application follow-ups pass; no CSRF bypass was restored |
| A12 | High — Inspector broadcasts | An anonymous `/ws/live` client received Inspector trace/model/agent events, observed during OpsBoard | Removed global broadcasts; Inspector rooms require authenticated admin identity. Real WebSocket regression proves guest denial and admin delivery; Inspector workflow and targeted race check pass. Other Inspector transports remain A14 |
| A13 | Medium — browser evidence | HTML/Live/isomorphic tests converted execution timeouts to skips; several Chrome invocations lacked disposable profiles | Timeouts/execution errors now fail; independent temporary profiles added to these and editor tests. Latest isolated/browser runs are recorded under `audit/runs` |
| A14 | **High, open — Inspector HTTP and unified protocols** | Disposable reproduction: anonymous `GET /_rawgo/inspector` and `/api/inspector/snapshot` both return 200. `inspector_mvc.go` also registers unauthenticated recovery/replay/approval handlers across WS/TCP/UDP | **Release blocker.** One consistent authenticated administrative boundary is required across all transports and direct operation entry points, with denial/authorization regression tests. Do not expose aggregate MVC to untrusted clients |
| A15 | **High, open — endpoint-specific trust boundaries** | Root MVC has a large path/content-type CSRF exemption list; generic header repair does not establish endpoint authorization. Other realtime identity and room paths remain separately configured | **Release blocker.** Inventory all exemptions and operation/route exposure, require explicit authenticated authority, verify session expiry/revocation and tenant behavior across transports |
| A16 | **High, open — primitive test independence** | Nine isolated suites skip browser parity because `../../frontend` is absent: auth, event, highlight, live, push, pwa, sdspa, validation and ws | **Architecture blocker.** Move cross-product integration into a consuming application or incorporate independently maintained RawGo-owned assets with provenance. Preserve coverage; do not waive the boundary or hide skips |
| A17 | Open — SQL live PostgreSQL fixture | Full isolated SQL failed `TestLivePostgresIntegration`: 20-second initdb context expired during post-bootstrap initialization before driver assertions | Check remains failed. Diagnose startup/environment and obtain a complete live suite; unit/package successes do not replace it. Other SQL checks ran; prior outer timeouts retained |
| A18 | Open — external runtime examples | rawgo-runtime: RawPy registration deadline. rawpress-forge: external plugin copy deadline and crash helper timeout, leaving disposable children | Full examples remain failed; exact prerequisites are in VERIFICATION.md. Resolve supported workload/architectural scope, verify recovery, and make subprocess cleanup reliable. Two identified orphan audit fixtures were terminated; no real service was stopped |
| A19 | Open — provenance, support and claims | Clean manifests do not prove native implementation provenance; versioned docs overstate scope; only one OS/Go toolchain executed | Complete source/generated-asset/provenance review, declared platform/version qualification, public module resolution and documentation reconciliation before broad release claims |

Necessary behavior changes are documented in [MVC README](../mvc/README.md) and
[HTTP README](../primitives/http/README.md). The HTTP repair was evaluated and
applied to the native unified copy with [provenance](../primitives/unified/PROVENANCE.md).
No mandatory shared primitive, runtime, lifecycle or external library was added.

## Workflow and verification evidence

| Scope | Observed result | Practical limit |
|---|---|---|
| All 301 isolated primitives | Initial 297 pass / 4 fail; follow-ups resolve editor, PM and SQLite. Latest 300 pass / SQL fails | Nine frontend parity tests skip for sibling coupling. No universal isolation/compliance claim |
| All 473 examples and MVC | Initial 456/474 command checks pass; repaired example follow-ups yield 471/473 passing examples | Two external runtime examples fail; whole MVC module final sweep remains incomplete |
| Root MVC full package | 242 passing terminal test events, 16 failing, one skip; failed cases repaired or investigated through targeted follow-ups | Later targeted runs are separate evidence, not a single clean full-root run. Counts include subtests |
| Core / packs / CLI | Core and CLI audit regressions pass with race detector; core and all eight packs have passing race evidence, including ops follow-up | Targeted CLI coverage only; no ecosystem-wide race guarantee |
| Final targeted MVC race | Tenant/CSRF, signatures and attestation, session failover, reconciliation, Inspector authorization: PASS (37.817s) | Selected root tests, not all root code. Includes real Node interop |
| Upload/static integration | Genuine token → multipart parse → safe SaveTo → static retrieval; failed copy preserves prior data | No power-loss simulation or all-platform rename tests |
| Existing queue/scheduler/store suites | Isolation includes durable retry/DLQ, cancellation, real subprocess SIGKILL recovery, overlap policies, missed/interrupted execution, WAL recovery and backup/restore tests | These are test workloads, not independent proof of every advertised distributed guarantee |
| Full-stack examples | OpsBoard and epistemic full command checks pass; isomorphic/browser follow-ups recorded separately | Browser engine/platform matrix, long-lived multiple-tab expiry/reconnect and accessibility review remain incomplete |
| HTTP fuzz | Five-second bounded filename/redirect campaign: 12,890 executions, 49 new interesting inputs, PASS | Only this target/corpus/duration; no parser-wide or security certification |
| Reactive JavaScript | 259 tests, zero skips, plus 11 compiler cases pass with Node 24.21.0 | Not an all-browser qualification or full frontend package sweep |
| Release rehearsal | Disposable local-proxy self-test passes and reports two unresolved public metadata fields | No real publication, tag resolution or deployment evidence |

There are no before/after performance claims. No representative latency SLO,
throughput distribution, allocation profile, sustained overload/leak soak or
production-capacity qualification was completed. Existing performance documents
and benchmark tests are not promoted to fresh production evidence.

## Production-readiness matrix

| Area | Acceptance criterion | Evidence / state | Remaining blocker or limitation |
|---|---|---|---|
| Functional correctness | Supported workflows and failure paths pass from reproducible clean sources | **FAIL**: 300 primitive and 471 example command passes; SQL/two examples fail | Finish failures and one stable final MVC module sweep; classify supported vs partial APIs |
| Architecture / dependencies | Every distributed primitive, test, asset and workflow independent; no foreign implementation | **FAIL**: graphs/AST/manifests pass, isolated source checked | Nine sibling frontend tests; external runtime example boundary; complete provenance review |
| Security | All exposed operations enforce identity, tenant, origin/CSRF and resource boundaries | **FAIL**: file/auth/tenant/broadcast repairs verified | Anonymous Inspector HTTP; unified administrative handlers; exemption/transport review |
| Data integrity / recovery | Documented acknowledgement, crash, backup and retry guarantees match behavior | **UNVERIFIED overall**: queue/scheduler/store crash/restart tests pass | Independent durability review, corruption/failure injection and real upstream recovery |
| Concurrency / lifecycle | Explicit ownership, cancellation, rollback and shutdown; tested race freedom | **UNVERIFIED overall**: focused primitive, core, pack and root race evidence | All lifecycle implementations, constructor-started workers, child-process cleanup and long soak |
| Resource bounds / overload | Inputs, connections, queues and retained state bounded; overload recovers predictably | **UNVERIFIED overall**: existing limit/backpressure tests and bounded upload work | Representative sustained load, slow consumers, memory/goroutine growth and recovery profiles |
| Full-stack integration | SSR works without JS; enhancement, forms, navigation, expiry/reconnect and focus/accessibility verified | **UNVERIFIED overall**: repaired real examples and browser checks | Multiple browsers/tabs, session expiry/revocation, broad accessibility and offline reconciliation |
| Operations / observability | Safe diagnostics, health, logs and documented recovery/deployment procedures | **FAIL**: diagnostic broadcast repaired; HTTP exposure reproduced | Administrative access controls, secrets audit, complete operational runbooks and service disclosure |
| Compatibility / reproducibility | Declared Go/OS variants and distributed module versions build/run reproducibly | **UNVERIFIED**: Go 1.27.3 darwin/amd64; isolated active-platform graphs and local release rehearsal | Other declared Go directives (1.24–1.27.3), Linux/Windows runtime paths, public versions |
| Documentation / examples | Current claims match APIs, defaults, runnable usage and supported guarantees | **UNVERIFIED overall**: 301-row inventory, key migration notes and repaired examples | Reconcile older readiness claims, module versions, stubs/deprecations and all public contracts |

## Continuation checkpoint

Finish the two highest-priority coherent repairs next: protect every Inspector
entry point with real authenticated administrative authority, and remove the nine
primitive-to-frontend test dependencies without dropping parity coverage. Follow
with route/operation authorization and CSRF exemption review across HTTP,
WebSocket, TCP and UDP. Inspect example handshake endpoints that export shared
signing material; do not infer safety from their demo labels.

Then diagnose PostgreSQL and external-runtime failures in disposable fixtures,
finish subprocess cleanup ownership, and run the complete MVC module on a stable
tree. Continue provenance/generated-asset/build-tag inspection, lifecycle and
resource-bound review of remaining primitives, compatibility qualification,
meaningful bounded fuzzing and representative measured load. Classify what is
implemented, partial, disconnected, deprecated and undocumented using the indexed
source and actual workflows. Keep acceptance criteria and failures visible.

Evidence is under `docs/audit`; full original local logs remain in the recorded
`/tmp/rawgo-audit-*` directories. Those temporary directories are not the durable
record. Reproduce with VERIFICATION.md and the commands retained in each run.
Do not infer completion of the requested comprehensive audit from this checkpoint.
