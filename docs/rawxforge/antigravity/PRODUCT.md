# RawXForge product definition

## Customer promise

An authorized customer connects a Linux server they control, selects a repository and environment, and deploys a verifiable release. They can see what is serving, diagnose failed changes, restore or roll back where supported, and keep operating the application from their own infrastructure.

| Product | Customer provides | First Principle Lab provides |
| --- | --- | --- |
| RawXForge | A server they own or administer and an application to deploy | Tools to enroll, deploy, manage, and recover on that host |
| RawXCloud | An application to deploy | Managed hosting and platform-operated capacity |

## Product workflow

1. The customer enrolls an authorized server and verifies its identity, connectivity, permissions, and suitability.
2. The customer connects a scoped Git repository, selects a project, environment, host, and eligible deployment profile, and reviews the intended change.
3. An authorized operation deploys a fixed commit and artifact. A real readiness check governs traffic cutover. The console shows the observed serving version, URL when available, health, and latest operation.
4. The customer runs an update, recovers from a failed candidate, and uses an eligible rollback or data recovery procedure. A supported infrastructure detach removes Forge’s scoped management access and leaves the customer with the agreed serving state and handoff materials.

## Ownership and integration

| Area | Responsibility |
| --- | --- |
| Management plane | Identity, organization scope, host inventory, permissions, desired state, operation history, and audit |
| Work execution | Durable worker state, admission, bounded retries, observed-state reconciliation, redacted progress, and cancellation |
| Customer host | Verified enrollment, deployment release state, supervision, routes and services under the agreed management scope, and customer data |
| Framework integration | Actual build and start behavior, runtime versions, health, data and migration requirements, rollback, and relevant protocols |

Use RawGo’s existing standalone primitives and MVC contracts where they fit. Keep product policy in Forge. Assess authorization, consistency, persistence, workload trust, and release compatibility at their authoritative boundaries. Use the existing supported configuration before adding provider-specific automation or enterprise fleet capabilities.

## Repository references

- `examples/rawx-forge/` contains reference code for host agent, control service, lifecycle, and deployment contracts. `examples/rawx-console/` provides a shared console reference. Reconcile both with the app actually running locally. [Checked-in examples](https://github.com/ericsonweah/RawXForge/tree/e01c6f45c3b5f6f3df89dedee370887d48bab9e1/examples)
- `docs/RAWX_OPERATOR_RUNBOOK.md` records reference operations and `docs/VERIFICATION.md` details repository verification. Treat historical outcomes as evidence for their documented target and revision. [Checked-in operations docs](https://github.com/ericsonweah/RawXForge/tree/e01c6f45c3b5f6f3df89dedee370887d48bab9e1/docs)

## Pilot and compatibility

The first private reference journey is a customer-owned Hostinger VPS and the official NexosJs and RawNode docs applications. Qualify the workflow on disposable infrastructure for this assignment. The live pilot requires a separate decision and authorized access to the actual host. Keep NexosJs, RawNode, RawGo, RawPy, RawPHP, RawPress, RawRust, and RawCPP profiles in scope. Publish support claims only for documented combinations with qualifying evidence.
