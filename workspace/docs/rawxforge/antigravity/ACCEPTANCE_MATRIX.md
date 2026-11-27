# RawXForge acceptance matrix

Run the workflows on a local control plane with controlled fixture accounts and Git sources, against explicitly designated disposable infrastructure. Use the real product paths where available. Confirm scope by documenting command, revision, input, topology, outcome and supporting evidence. A historical or synthetic run qualifies only the target and behavior it exercised.

| ID | Outcome | Required observation |
| --- | --- | --- |
| F1 | Reproducible app startup | Identify the active app and start the console, worker, and supported target integration with documented commands and disposable state. |
| F2 | Verified host enrollment | Enroll a customer-controlled fixture host through the normal workflow. Verify identity and readiness. Observe clear feedback for mismatch, disconnection, or incompatible configuration. |
| F3 | Scoped access | Exercise allowed and denied tenant, host and environment operations and audit. Prove applicable rotation and revocation behavior and verify credential redaction in product outputs. |
| F4 | Guided onboarding | A customer can follow the steps from an empty console to a configured environment and see the correct next action, current release and latest operation. Verify browser layout, keyboard use, failure and permission states. |
| F5 | Healthy release | Deploy an immutable source revision and artifact to the selected host. Verify health and actual served content, then repeat for a real update. |
| F6 | Candidate failure and rollback | A failed candidate leaves the prior healthy release serving. An eligible rollback restores the expected version. Document the schema and data assumptions. |
| F7 | Durable work | Verify applicable duplicate request, competing operation, disconnect or lost response, and worker or agent restart cases. Observed state and durable job records reconcile without unintended extra effects. |
| F8 | Local serving continuity | Observe the active application through the real serving route during the supported management outage and after reconnection. Record the failure window exercised. |
| F9 | Data recovery | Restore an actual verified backup to a clean isolated target. Compare expected records and app behavior and report the observed recovery scope and time. |
| F10 | Framework support | Qualify NexosJs and RawNode first and record supported combinations and limitations for all eight frameworks. Availability in the UI comes from actual profile and host state. |
| F11 | Portability and detach | Produce a usable handoff and exercise it on an independent compatible target. Verify that approved disconnect removes scoped Forge access and preserves resources covered by the customer’s policy. |
| F12 | Operator and pilot readiness | Reproduce supported upgrades or recovery, record current deploy and failure signals, and prepare the separate Hostinger pilot plan and a readiness decision based on local evidence. |

Use status values such as **pass**, **fail**, **blocked**, or **outside verified scope**. Specify the missing prerequisite for each blocked result. Record assumptions for different hosts, frameworks and runtime modes. The matrix informs readiness for a separate authorized pilot.

## Framework evidence

Populate a row per tested profile, runtime, architecture and serving combination. Keep an additional row for each materially different RawPress backend or relevant feature variation.

| Workload | App revision and profile | Runtime and Linux target | Build, start and health | Update, candidate failure and rollback | Data, workers or protocols exercised | Evidence and status |
| --- | --- | --- | --- | --- | --- | --- |
| NexosJs | | | | | | |
| RawNode | | | | | | |
| RawGo | | | | | | |
| RawPy | | | | | | |
| RawPHP | | | | | | |
| RawPress | | | | | | |
| RawRust | | | | | | |
| RawCPP | | | | | | |
