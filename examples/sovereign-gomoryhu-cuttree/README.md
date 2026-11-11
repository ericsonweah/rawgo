# Sovereign Inter-Datacenter Backbone & Gomory-Hu All-Pairs Min-Cut Tree Studio (Flagship #75)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `rawgo.local/primitives/gomoryhu` — Gusfield's `N-1` max-flow uncontracted Gomory-Hu cut tree encoding all `N*(N-1)/2` pairwise minimum `s-t` cuts with ultrametric bottleneck inequality verification.
2. `rawgo.local/primitives/mesh` — `ComputeMeshAllPairsGomoryHuCuts` symmetric capacity-matrix bottleneck bridge.
3. `rawgo.local/primitives/pushrelabel` — Goldberg-Tarjan Push-Relabel independent `s-t` max-flow/min-cut cross-verifier on the global minimum-cut pair.
4. `rawgo.local/primitives/tutte` — Exact deletion-contraction bivariate Tutte polynomial and all-terminal reliability `R_G(p)`.
5. `rawgo.local/primitives/live` — Exosphere v0.8 `LiveHistory` undo/redo, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `rawgo.local/primitives/router` — Native HTTP routing (`/healthz`, `/api/gomoryhu-cuttree/audit`, `/`).
7. `rawgo.local/primitives/view` — Subresource Integrity / CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
