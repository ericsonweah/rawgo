# Evidence and handoff templates

Use these fields in the existing engineering records or place them beside the current product runbook. Use sanitized evidence and scoped artifact references.

## Verification record

| Field | Record |
| --- | --- |
| Check | Acceptance ID and operation or browser journey |
| Revision and inputs | Forge revision or working-tree change, app commit, artifact and profile identity |
| Topology | Manager, worker, host OS and architecture, target isolation, transport, runtime and fixture |
| Reproduce | Actual command or normal operator action, with prerequisite configuration |
| Observe | Expected and observed release, route, actor scope, state, timing or data comparison |
| Result | Pass, fail, blocked or outside verified scope with reason |
| Evidence | Test output, local evidence path, sanitized status or log, and limits |

## Continuation checkpoint

- Current revision, relevant working-tree edits and affected owners.
- Latest completed workflow and evidence tied to the revision or diff.
- Outstanding check and exact reproduction or prerequisite.
- Immediate next feasible task and the focused prompt that covers it.
- Disposable state or processes left available for the next check and their teardown steps.

## Pilot handoff

1. **Customer workflow.** State what a customer can do through the console and which serving, failure, rollback and detach behaviors you observed.
2. **Run locally.** Record current entry points, prerequisites, working directories, commands, fixture setup and cleanup.
3. **Confidence.** List meaningful code changes, command results, framework matrix, observed outage or restore results, and qualifying topology.
4. **Hostinger pilot.** Record expected target prerequisites, approved management scope, backup and rollback requirements, configuration and identity inputs, and who will authorize the live run.
5. **Decision.** State the bounded readiness judgment, blockers and next verification for each. Keep the private pilot and any later public rollout as separate operational decisions.
