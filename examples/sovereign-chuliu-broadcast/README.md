# Sovereign Planetary Multicast & Chu-Liu Directed Spanning Arborescence Studio (Flagship #123)

Unites seven standalone zero-dependency RawGo primitives:
- `primitives/chuliu` — Yoeng-Jin Chu & Tseng-Hong Liu (1965) / Jack Edmonds (1967) $O(VE)$ minimum-weight rooted directed spanning arborescence with nested cycle contraction and D.R. Fulkerson (1974) dual cut-packing strong duality.
- `primitives/graph` — `ComputeChuLiuEdmondsArborescence` companion bridge cross-verifier.
- `primitives/johnson` — Bellman-Ford potential-reweighted sparse negative-weight APSP & Karp minimum mean-weight cycle.
- `primitives/dinic` — Yefim Dinitz layered blocking-flow maximum $s$-$t$ flow & minimum cut.
- `primitives/live` (**Exobase v1.0**), `primitives/router`, and `primitives/view`.

```sh
GOWORK=off GOPROXY=off go test -race -v .
```
