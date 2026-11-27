# RawXForge for Google Antigravity

Open the RawXForge repository root in Antigravity and paste the contents of [00-master.md](workspace/docs/rawxforge/antigravity/prompts/00-master.md) into a new conversation. The master prompt works on its own.

| Item | Location |
| --- | --- |
| Workspace | `/Users/ericsonweah/sites/projects/GoLang/rawxforge` |
| Expected Git remote | `git@github.com:ericsonweah/RawXForge.git` |
| Checked-in Forge and console reference modules | `examples/rawx-forge/` and `examples/rawx-console/` |
| Vuexy HTML reference | `/Users/ericsonweah/sites/projects/GoLang/vuexy/html/vertical-menu-template` |

## Optional persistent guidance

1. Copy the contents of this pack’s `workspace/` into the RawXForge checkout, including the hidden `.agents` directory. Preserve the relative paths. Check for collisions with your working tree and merge any existing files at those destinations. Keep the repository’s root `AGENTS.md` and its RawGo instructions.
2. The workspace rule points Antigravity to the product-scoped `docs/rawxforge/antigravity/AGENTS.md`. The guide lives under `docs/` so it applies whichever directory contains your active app. For a setup that uses only the root `AGENTS.md`, [ROOT_AGENTS_ADDENDUM.md](ROOT_AGENTS_ADDENDUM.md) provides an alternative to the workspace rule. [Antigravity rules documentation](https://antigravity.google/docs/rules)
3. Paste the master prompt or, once the guide is installed, use this short launch message.

~~~text
Work in /Users/ericsonweah/sites/projects/GoLang/rawxforge. Read the
existing root AGENTS.md and docs/rawxforge/antigravity/AGENTS.md.
Execute docs/rawxforge/antigravity/prompts/00-master.md. Locate the
active RawXForge application in this checkout, then implement and verify
the customer-owned server enrollment-to-deployment workflow. Keep work
local and unpublished.
~~~

## Choose a prompt

The master prompt directs a complete pass. Use a focused prompt to work on a specific part of the product or resume from verified evidence. They share the [product definition](workspace/docs/rawxforge/antigravity/PRODUCT.md) and [acceptance matrix](workspace/docs/rawxforge/antigravity/ACCEPTANCE_MATRIX.md).

| Prompt | Outcome |
| --- | --- |
| [00-master.md](workspace/docs/rawxforge/antigravity/prompts/00-master.md) | Inspect, implement, verify, and hand off the full upgrade |
| [01-baseline-and-realignment.md](workspace/docs/rawxforge/antigravity/prompts/01-baseline-and-realignment.md) | Find the active app, trace the existing workflow, and repair the first verified gap |
| [02-onboarding-and-console.md](workspace/docs/rawxforge/antigravity/prompts/02-onboarding-and-console.md) | Guide a customer from an empty console to a healthy staging deployment |
| [03-host-enrollment-and-fleet.md](workspace/docs/rawxforge/antigravity/prompts/03-host-enrollment-and-fleet.md) | Enroll, verify, maintain, and revoke access to authorized customer hosts |
| [04-deployment-and-release-lifecycle.md](workspace/docs/rawxforge/antigravity/prompts/04-deployment-and-release-lifecycle.md) | Deploy a pinned commit, recover uncertain work, and roll back safely |
| [05-recovery-portability-and-offboarding.md](workspace/docs/rawxforge/antigravity/prompts/05-recovery-portability-and-offboarding.md) | Restore data and return a working app and server to the customer |
| [06-framework-qualification.md](workspace/docs/rawxforge/antigravity/prompts/06-framework-qualification.md) | Verify NexosJs and RawNode first and exercise all eight framework profiles |
| [07-governance-and-operability.md](workspace/docs/rawxforge/antigravity/prompts/07-governance-and-operability.md) | Verify roles, audit records, upgrades, reliability, and measured performance |
| [08-final-review-and-pilot-readiness.md](workspace/docs/rawxforge/antigravity/prompts/08-final-review-and-pilot-readiness.md) | Fix release blockers and prepare an evidence-based Hostinger pilot decision |
| [09-resume-or-realign.md](workspace/docs/rawxforge/antigravity/prompts/09-resume-or-realign.md) | Continue from captured evidence or correct product drift |

The repository reference below contains RawGo’s root guidance and its Forge lifecycle examples. Use the current local checkout to identify which application and verification commands you will work with. [RawXForge checked-in reference](https://github.com/ericsonweah/RawXForge/tree/e01c6f45c3b5f6f3df89dedee370887d48bab9e1)
