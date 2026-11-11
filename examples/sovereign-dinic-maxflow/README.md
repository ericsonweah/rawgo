# Sovereign Hyperscale Packet-Switched Fabric & Bipartite Switch Scheduling Engine (`sovereign-dinic-maxflow` — Flagship #103)

Flagship **#103** unites **7 standalone RawGo primitives** (`dinic`, `graph`, `pushrelabel`, `stoerwagner`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Yefim Dinitz Blocking-Flow Max-Flow & König Bipartite Cover (`primitives/dinic`)**: Layered BFS level-graph + DFS current-arc dead-end pruning + Gabow capacity scaling + $O(E\sqrt{V})$ unit-network König minimum vertex cover.
2. **Graph Companion Dinic Bridge (`primitives/graph`)**: Cross-verifies exact max-flow/min-cut strong duality (`MaxFlow = 23`).
3. **Goldberg-Tarjan Highest-Label Push-Relabel Cross-Verifier (`primitives/pushrelabel`)**: Independently certifies $s$-$t$ minimum-cut capacity on the identical packet-switched backbone.
4. **Stoer-Wagner Deterministic Undirected Min-Cut (`primitives/stoerwagner`)**: Audits global undirected islanding survivability.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+D` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
