# github.com/ericsonweah/rawgo/primitives/yen

Zero-dependency standalone Go primitive implementing **Jin Y. Yen's $O(K V (E + V \log V))$ Loop-Free $K$-Shortest Simple Paths** alongside **David Eppstein's Shortest-Path-Tree Sidetrack $K$-Shortest Walks**, supporting multi-graphs with parallel arcs, strict cost monotonicity & walk-vs-simple dominance checks, potential telescoping verification, and exhaustive branch-and-bound oracle cross-verification.

## Public API

- `Solve(req KShortestRequest) (KShortestResult, error)`
- `YenSimpleKShortest(numVertices, source, sink, k int, arcs []Arc) ([]SimplePath, int, error)`
- `EppsteinWalkKShortest(numVertices, source, sink, k int, arcs []Arc) ([]WalkPath, float64, bool, error)`
- `BuildOpticalMeshKShortestBenchmark() KShortestRequest`
