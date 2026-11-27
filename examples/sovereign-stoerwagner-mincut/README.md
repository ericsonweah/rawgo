# Sovereign Power-Grid Islanding & Stoer-Wagner Global Minimum-Cut Analyzer (Flagship #79)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `github.com/ericsonweah/rawgo/primitives/stoerwagner` — Stoer & Wagner's `O(V^3)` flow-free global minimum cut via `N-1` Maximum Adjacency Search (MAS) vertex-contraction phases, Nagamochi-Ibaraki degree upper-bound verification, and brute-force bipartition cross-check.
2. `github.com/ericsonweah/rawgo/primitives/graph` — `ComputeGraphGlobalMinCutStoerWagner` symmetric capacity/admittance matrix bridge.
3. `github.com/ericsonweah/rawgo/primitives/gomoryhu` — Independent Gusfield all-pairs Gomory-Hu cut-tree cross-verifying exact global min-cut equality.
4. `github.com/ericsonweah/rawgo/primitives/mincostflow` — Johnson-potential successive shortest-path minimum-cost maximum flow for emergency HVDC intertie dispatch.
5. `github.com/ericsonweah/rawgo/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing (`/healthz`, `/api/stoerwagner-mincut/audit`, `/`).
7. `github.com/ericsonweah/rawgo/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
