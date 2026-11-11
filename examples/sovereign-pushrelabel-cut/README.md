# Sovereign Subsea & Planetary Grid Max-Flow / Min-Cut Partitioning (`examples/sovereign-pushrelabel-cut`)

**Sovereign Flagship Application #67** — Unites 7 standalone RawGo primitives with zero third-party dependencies:

1. `primitives/pushrelabel` — Goldberg-Tarjan $O(V^2\sqrt{E})$ highest-label Push-Relabel max-flow & exact $s$-$t$ min-cut with Gap Relabeling and BFS global relabeling.
2. `primitives/graph` — `ComputeGraphMaxFlowMinCutPushRelabel` capacity-matrix max-flow/min-cut bridge.
3. `primitives/mincostflow` — Successive Shortest Path with Johnson potentials for minimum-cost DWDM wavelength disaster rerouting.
4. `primitives/tutte` — Exact deletion-contraction bivariate Tutte polynomial $T_G(x,y)$ and all-terminal reliability $R_G(p)$.
5. `primitives/live` — Exosphere v0.8 (`LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`) + Stratosphere v0.7 (`RenderSparklineSVG`, `LiveDataGrid`).
6. `primitives/router` — Native HTTP routing for `/`, `/healthz`, and `/api/pushrelabel-cut/audit`.
7. `primitives/view` — Subresource Integrity & CSP import-map hash verification.

## Verification

```bash
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v .
```
