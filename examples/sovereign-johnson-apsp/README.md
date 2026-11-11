# Sovereign Multi-Venue FX Arbitrage Detector & Sparse Negative-Weight Routing Engine (`sovereign-johnson-apsp` — Flagship #107)

Flagship **#107** unites **7 standalone RawGo primitives** (`johnson`, `graph`, `tarjan`, `dinic`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Donald B. Johnson $O(V E + V^2 \log V)$ Sparse Negative-Weight APSP & Richard Karp Minimum Mean Cycle (`primitives/johnson`)**: Bellman-Ford vertex-potential reweighting, $V\times$ binary-heap Dijkstra, Floyd-Warshall parity check, Karp $O(V E)$ minimum mean cycle $\mu^*(G)$, and explicit FX triangular negative-cycle witness extraction.
2. **Graph Companion Johnson APSP Bridge (`primitives/graph`)**: Cross-verifies non-negative reduced costs and exact shortest-path distances.
3. **Tarjan $O(V + E)$ SCC & 2-SAT Condensation (`primitives/tarjan`)**: Decomposes cyclic trading venues into strongly connected components.
4. **Yefim Dinitz Blocking-Flow Settlement (`primitives/dinic`)**: Certifies clearing liquidity capacity and König bipartite matching.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+J` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
