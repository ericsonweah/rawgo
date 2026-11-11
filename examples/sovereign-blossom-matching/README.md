# Sovereign Flagship #95 — Jack Edmonds Blossom Shrinking & General-Graph Matching Engine

`examples/sovereign-blossom-matching` unites **7 standalone RawGo primitives** (`blossom`, `matching`, `mincostflow`, `karger`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/blossom`**: Jack Edmonds' Blossom Shrinking maximum-cardinality and maximum-weight general-graph matching with nested odd-cycle contraction/expansion, Gallai-Edmonds structural decomposition $(D(G), A(G), C(G))$, Tutte-Berge optimality, and Edmonds LP primal-dual zero-gap certificate.
2. **`primitives/matching`**: Companion weighted Edmonds blossom bridge (`SolveWeightedEdmondsBlossom`).
3. **`primitives/mincostflow`**: Johnson-potential Successive Shortest Path cold-chain logistics dispatch.
4. **`primitives/karger`**: Karger-Stein $O(N^2 \log^3 N)$ global cut survivability across regional pairing hubs.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, WCAG A11y audit, and CSP SHA-256 import-map hash.

## Isolated Verification

```sh
cd examples/sovereign-blossom-matching
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
