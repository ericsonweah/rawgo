# RawXForge production implementation and private-pilot readiness

Work in `/Users/ericsonweah/sites/projects/GoLang/rawxforge`, with expected remote `git@github.com:ericsonweah/RawXForge.git`. Continue the existing RawGo-based application. Inspect it first, then implement and verify the highest-impact gaps in the same session. The objective is a dependable deployment and operations product for infrastructure the customer owns or controls.

## Establish the actual baseline

Read the root `AGENTS.md`, `RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt`, and any applicable application guidance. If installed, read the RawXForge guide, product definition, and acceptance matrix under `docs/rawxforge/antigravity/`. Check the current branch, revision, working tree, modules, build instructions, management console, worker, and target execution code. Preserve current user changes. Identify the active product from the local checkout. The checked-in `examples/rawx-forge/` and `examples/rawx-console/` are reference entry points. Use the existing code and determine what already works at the current revision.

Use the supplied Vuexy full-version HTML vertical-menu template at `/Users/ericsonweah/sites/projects/GoLang/vuexy/html/vertical-menu-template` as a read-only app design reference. The older local preview at `http://127.0.0.1:8090/` is a discovery hint. Verify the actual entry point and URL.

## Build and prove the workflow

1. **Customer onboarding.** Enroll and verify a customer-owned server, connect a scoped Git source, and configure an explicit environment, host, and supported profile. Guide the customer to the next actionable step. Use the existing product view and native browser capabilities. Preserve accessibility, layout and meaningful state on desktop and mobile.
2. **Host scope and authority.** Verify host identity, compatibility and readiness before work runs. Keep credentials and privileges narrowly scoped. Exercise enrollment retries, rotation and revocation. Record what Forge manages and preserve customer-owned settings outside that scope. Apply existing authorization across UI, API, queue, activity and host execution.
3. **First deploy and release lifecycle.** Resolve the source to an immutable commit and artifact. Build, stage, verify real readiness, and promote on the chosen host. Show what is actually serving and the latest attempt. Test an update, an unhealthy candidate with the prior release still serving, and a verified rollback. Reconcile restarts, duplicate requests and uncertain execution using the existing durable work and host state mechanisms.
4. **Continuity and ownership.** Verify that the supported serving workload stays reachable during a management outage. Exercise persistent-data backup and restoration into a clean target. Provide a portable application and configuration handoff and verify the documented detach path. Validate serving state and remove only the management access and resources covered by the plan.
5. **Frameworks.** Start with real NexosJs and RawNode documentation apps when their source and tools are available. Continue with RawGo, RawPy, RawPHP, RawPress, RawRust, and RawCPP. Keep profile registration, target eligibility and end-to-end qualification distinct. Verify combinations using the applicable app, profile, runtime and target. Record missing prerequisites and fixture-only evidence accurately.
6. **Operability.** Exercise customer and staff permissions, scoped audit history, useful operation and health signals, backup/export permissions, and supported upgrades. Measure deployment, failure feedback, rollout, restoration and availability on the tested topology. Fix the issues that block the first safe deployment and recovery before broadening coverage.

Preserve RawGo’s dependency and standalone primitive requirements. Compose existing capabilities in the product and keep framework contracts explicit. Keep the customer-owned execution model separate from the platform-operated RawXCloud hosting model. Prioritize one reproducible disposable Linux topology and honest evidence.

## Scope and handoff

Work locally and keep the changes unpublished. Exercise host operations only on explicitly designated disposable targets and use fixture Git, identity and integrations. The intended Hostinger VPS is for a separate authorized pilot. External provider changes, real certificates and DNS, charges, public exposure, and remote Git writes need separate authorization.

If the focused prompts are installed, use `01` and `02` to establish the app and onboarding. Use `03` and `04` for host and deployment behavior, run `06` early for the two reference apps, then address `05`, `07` and `08` as dependencies permit. Use `09` to resume from evidence. Skip work already verified for the current scope and continue independent repairs if a prerequisite is blocked.

Deliver working changes, exact local startup and test commands, the verified host and workload configuration, the framework matrix, and a private-pilot readiness decision. Record commands, revisions and observed results. Identify each blocker and the exact condition that clears it.
