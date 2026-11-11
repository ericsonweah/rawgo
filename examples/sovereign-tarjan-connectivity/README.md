# Sovereign Flagship #99 — Robert Tarjan $O(V + E)$ SCC, Block-Cut Tree & Implication 2-SAT Engine

`examples/sovereign-tarjan-connectivity` unites **7 standalone RawGo primitives** (`tarjan`, `graph`, `dominator`, `cdcl`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/tarjan`**: Robert Tarjan's $O(V + E)$ single-pass `dfn`/`lowlink` Strongly Connected Components + topological Condensation DAG, Cheriyan-Mehlhorn-Gabow dual-stack cross-check, undirected articulation points / bridges / bipartite Block-Cut Tree, and skew-symmetric implication `2-SAT` solver.
2. **`primitives/graph`**: Companion SCC and bridge-deletion analyzer (`AnalyzeTarjanSCCAndBiconnectivity`).
3. **`primitives/dominator`**: Lengauer-Tarjan $O(E \alpha(E, V))$ CFG dominator tree and Cytron minimal SSA $\phi$-placement.
4. **`primitives/cdcl`**: 1-UIP watched-literals Conflict-Driven Clause Learning SAT prover.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, WCAG A11y audit, and CSP SHA-256 import-map hash.

## Isolated Verification

```sh
cd examples/sovereign-tarjan-connectivity
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
