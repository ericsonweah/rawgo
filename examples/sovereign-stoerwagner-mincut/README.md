# Sovereign Power-Grid Islanding & Stoer-Wagner Global Minimum-Cut Analyzer (Flagship #79)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `rawgo.local/primitives/stoerwagner` — Stoer & Wagner's `O(V^3)` flow-free global minimum cut via `N-1` Maximum Adjacency Search (MAS) vertex-contraction phases, Nagamochi-Ibaraki degree upper-bound verification, and brute-force bipartition cross-check.
2. `rawgo.local/primitives/graph` — `ComputeGraphGlobalMinCutStoerWagner` symmetric capacity/admittance matrix bridge.
3. `rawgo.local/primitives/gomoryhu` — Independent Gusfield all-pairs Gomory-Hu cut-tree cross-verifying exact global min-cut equality.
4. `rawgo.local/primitives/mincostflow` — Johnson-potential successive shortest-path minimum-cost maximum flow for emergency HVDC intertie dispatch.
5. `rawgo.local/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `rawgo.local/primitives/router` — Native HTTP routing (`/healthz`, `/api/stoerwagner-mincut/audit`, `/`).
7. `rawgo.local/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
