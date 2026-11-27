# RawXForge product agent guidance

Apply this guide when working on the RawXForge product or its integration. Read the root `AGENTS.md` and `RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt` and any applicable guidance at the active application path.

## Product and control boundaries

- RawXForge connects a server that the customer owns or administers and helps the customer deploy, operate, and recover their applications. The customer chooses the deployment target, keeps infrastructure and data ownership, and has a documented path to continue operating after disconnecting.
- The management plane owns account and organization policy, verified enrollment, deployment intent, authorization, and operation history. Customer hosts own execution and serving state. Preserve the applicable running release and routing when management is offline. Show uncertainty when the latest state cannot be observed.
- RawXCloud is First Principle Lab’s managed hosting service on infrastructure First Principle Lab operates. Keep Forge usable independently of Cloud. Reuse shared RawGo mechanisms where the product contracts fit.

## Repository and architecture

- Confirm the workspace, Git origin, revision, status, and actual application entry points. Inspect the current implementation before changing layout. The checked-in `examples/rawx-forge/`, `examples/rawx-console/`, and operator runbook are references. Work in the active product if one is present locally and build on the existing verified components if it is evolving from a reference module.
- Follow RawGo’s standalone primitive boundaries and dependency requirements. Keep cross-primitive orchestration, host policy, and framework adapters in the application or the appropriate existing composition layer. Preserve supported APIs, existing data and user changes.
- Reuse the Go standard library, RawGo’s public APIs and MVC, and native browser capabilities. Keep approved Vuexy assets within the product’s app scope and retain notices. Treat the supplied template as a reference. Record the actual module and working directory for each run command.

## Operations and evidence

- Run hands-on verification only against the local control plane and explicitly designated disposable hosts, fixtures, and accounts. Use an isolated Linux target for host-level operations. Preserve the development host’s configuration. Live Hostinger work, public exposure, DNS, provider and billing calls, remote Git writes, and publishing require separate authorization.
- Verify identity and authorization at the service and execution boundaries. Use narrowly scoped credentials, constrained operations, clear change previews, and durable audit evidence. Follow existing policy for high-impact actions. Ensure retries and reconciliation account for observed state and uncertain effects.
- Prefer one working, fully traced customer workflow and one validated target configuration before expanding. Exercise first deployment, update, unhealthy candidate, rollback, manager outage, restoration and customer handoff. Apply the existing supported profile contracts and record what ran. NexosJs and RawNode docs applications lead the pilot. Keep all eight framework profiles in scope.
- Implement the verified gaps, run the relevant tests and a real browser path when applicable, and record target, commands, revisions, outcome, and limitations. Use `ACCEPTANCE_MATRIX.md` and `EVIDENCE_AND_HANDOFF.md` when installed. Continue unaffected work when a specific dependency is blocked.
