# Sovereign Optimizing SSA Compiler Backend & Lengauer-Tarjan Dominator Studio (Flagship #85)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `rawgo.local/primitives/dominator` — Thomas Lengauer & Robert Tarjan's `O(E α(E,V))` semidominator (`EVAL`/`LINK`) Dominator Tree construction, Cytron Dominance Frontiers (`DF`) & Iterated Dominance Frontiers (`IDF`) minimal Static Single Assignment (`SSA`) `φ`-node placement, natural loop back-edge detection, and independent vertex-removal cross-verification.
2. `rawgo.local/primitives/analyzer` — `ComputeCFGDominatorTreeAndSSA` compiler CFG/SSA analysis bridge.
3. `rawgo.local/primitives/lr1` — DeRemer `LALR(1)` shift-reduce frontend expression parser.
4. `rawgo.local/primitives/cdcl` — 1-UIP Conflict-Driven Clause Learning SAT check for SSA register-allocation interference coloring.
5. `rawgo.local/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `rawgo.local/primitives/router` — Native HTTP routing (`/healthz`, `/api/dominator-ssa/audit`, `/`).
7. `rawgo.local/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
