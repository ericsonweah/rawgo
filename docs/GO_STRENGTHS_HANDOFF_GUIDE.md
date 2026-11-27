# RawGo: Go strengths engineering handoff

Version 1.0 — 5 November 2026

This handoff preserves RawGo's established identity, dependency commitment, architecture, full-stack destination, and Antigravity's implementation freedom. It adds an explicit engineering emphasis on Go's strengths and principal application domains.

These files are instructions and assignments. They are not evidence that a RawGo capability has been implemented, tested, published, or deployed. No RawGo source repository was supplied with this drafting request.

## Start with one prompt

Give Antigravity 01_START_HERE_MASTER_PROMPT.txt. It is self-contained and directs Antigravity to inspect the actual project, preserve useful work, choose a justified increment, implement it, and verify the result.

For persistent guidance, provide RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt and merge AGENTS.md into the appropriate repository guidance. Explicitly tell Antigravity to read them; do not rely on automatic discovery.

Preserve valid existing repository instructions when merging. Retain these filenames together if using their relative references, or update references to the actual chosen locations. The filenames in this handoff organize instructions; they do not prescribe RawGo's source tree, module inventory, or repository layout.

## File guide

| File | Purpose |
| --- | --- |
| RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt | Complete standing project direction, fixed architectural requirements, engineering objectives, and implementation authority. |
| AGENTS.md | Persistent repository guidance, including all essential architectural and dependency boundaries. |
| 01_START_HERE_MASTER_PROMPT.txt | Initial executable assignment: inspect, align, implement, demonstrate, and continue. |
| 02_FOCUSED_IMPLEMENTATION_PROMPT.txt | Build or improve a selected capability; automatically choose a justified gap if none is specified. |
| 03_HARDENING_AND_VERIFICATION_PROMPT.txt | Investigate actual weaknesses, fix them, and collect meaningful evidence. |
| 04_CONTINUE_PROMPT.txt | Resume from actual repository state and retained evidence without restarting completed work. |
| 05_RELEASE_AND_PUBLISH_PROMPT.txt | Carry authorized release work through packaging, distribution, and consumer verification. |
| ENGINEERING_OUTCOMES_AND_EVIDENCE.md | Detailed behavioral expectations and ways to demonstrate them, without a mandatory report format or approval process. |
| RAWGO_ANTIGRAVITY_COMPLETE_HANDOFF.txt | The complete human-readable handoff in one file, including all guidance and reusable prompts. |
| SHA256SUMS.txt | Integrity hashes for the instruction files. |

The numbered prompts are task entry points, not required sequential stages. Use whichever fits the actual work. The master prompt can lead directly into implementation and delivery. The supplementary prompts do not create phase approvals or release holds.

## Fixed requirements and creative freedom

The hard project boundaries remain zero third-party dependencies and the agreed architecture. Architectural commitments include independent self-contained primitives, native Go integration contracts, MVC composition of those same implementations, explicit lifecycles, and the native-web baseline.

Within those boundaries, Antigravity selects implementation mechanisms, module boundaries, repository organization, internal packages, names, algorithms, concurrency strategies, support scope, development sequence, verification techniques, and delivery timing.

Performance, security, reliability, accessibility, maintainability, documentation, and developer experience are substantive engineering objectives. Evidence supports accurate claims; it does not establish a new project-specific permission process.

## Use with existing instructions

This package carries forward the user's current architecture and the existing broad implementation and delivery authority. The new orientation is additive: the full-stack destination stays intact while Go's strengths receive deliberate engineering depth.

For an actual conflict with a later explicit user decision, follow that decision. Antigravity may refine the implementation of the architecture, but only the user may revise its fixed requirements. Preserve applicable platform and tool permissions.

If a repository-specific requirement conflicts with a fixed project boundary, state the concrete conflict, continue independent compliant work, and request only the decision that is genuinely needed.
