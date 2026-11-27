# `examples/nexos-showcase` — Standalone Go + Vanilla JS NexosJS Showcase

This example demonstrates an ordinary Go application consuming [`github.com/ericsonweah/rawgo/primitives/nexosjs`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs) directly without importing `github.com/ericsonweah/rawgo/mvc`.

## Demonstrated Workflows

1. **Deterministic W9 `.nexos` Build & Manifest-Only Production Boot**:
   - Compiles routes (`server`, `static`, `stream`, `client`), islands, loaders, named actions, and HTTP/TCP/UDP protocol contracts into `.nexos/manifest.json` with `integrity/file-evidence.json`, then boots via `LoadProductionManifest` with `SourceDiscovery: false` and `Watchers: false`.
2. **All 4 Rendering Modes & Selective Island Hydration**:
   - `/` (`server` SSR with parent-to-leaf layout + page loader chain and `counter-island` immediate hydration)
   - `/guides/:topic` (`static` SSG with `StaticPaths` enumeration and two-pass byte-identical determinism check)
   - `/stream` (`stream` ordered chunk streaming with `#nexos-stream-complete`)
   - `/workspace` (`client` CSR with `[data-nexos-client-root]`)
3. **Fail-Closed Named Route Actions & Idempotency**:
   - `POST /__nexos/mutations/actions/increment` with `GET /__nexos/mutations/actions/increment/csrf` bootstrap and `Idempotency-Key` replay verification.
4. **R1.49 Client Recovery Generation Boundary (`9 -> 4` State Replacement)**:
   - Exercises the real JavaScript `NexosBrowserRuntime`, `ActionClient`, and `ClientRecoveryCoordinator` against the live Go server, proving that an operational snapshot rewind from count `9`/`10` back to `4` retires the stale client generation, disposes stale island subscriptions, and replaces client state with `4` without cross-epoch merging or automatic mutation replay.

## Run & Test

```bash
cd examples/nexos-showcase
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
