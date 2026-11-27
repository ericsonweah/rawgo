# Qualify actual applications and compatible target profiles

Inspect registered RawXForge deployment profiles, their versioned inputs, and the current integration. Use the same Forge release and rollback paths for every supported workload. Prioritize NexosJs and RawNode before widening the matrix. Pin the exact source and target for each claim.

| Framework | Target behavior to verify |
| --- | --- |
| NexosJs | Deploy the official docs or an available real reference app. Confirm the rendered route, built assets, and applicable realtime behavior. |
| RawNode | Deploy the official docs or an available real reference app. Confirm the actual Node entry point, documented runtime, and covered standalone or MVC path. |
| RawGo | Build for the host and verify native artifact startup, configuration and readiness. |
| RawPy | Verify the actual Python entry point, interpreter version, execution model and declared services. |
| RawPHP | Verify PHP serving, applicable request and worker behavior, and persistent-service requirements. |
| RawPress | Identify the WordPress, PHP and selected backend or bridge combination, then verify representative application routes, media and database behavior. |
| RawRust | Verify the real build, native artifact, expected host compatibility and application service behavior. |
| RawCPP | Verify the real C++ build, runtime requirements, target compatibility and application service behavior. |

For each real workload, observe build, start, routing, health, update, and rollback where the configuration supports it. Exercise failure handling and applicable workers, state, schema changes or protocols where they are part of the compatibility claim. Record OS, architecture, runtime and toolchain, app revision, profile version, entry command and exact checks. Qualify RawPress backend variants and materially different serving modes on their own evidence.

If an official docs source is unavailable, use an accessible real reference app when possible and mark the docs check pending. Keep synthetic fixture outcomes attributable to the fixture. Make the console’s reported availability and qualification reflect what the deployment code and evidence actually support. Deliver the eight-framework matrix and fixes for any verified compatibility gaps. Keep every run local and unpublished.
