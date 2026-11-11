# Sovereign Yen Loop-Free $K$-Shortest & Eppstein Sidetrack Optical Mesh Studio (Flagship #135)

Sovereign Flagship Application **#135** uniting **7 standalone RawGo primitives** (`yen`, `graph`, `johnson`, `dinic`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`rawgo.local/primitives/yen`**: Jin Y. Yen's $O(K V (E + V \log V))$ loop-free $K$-shortest simple paths with root-prefix & spur-arc pruning alongside David Eppstein's reverse-shortest-tree sidetrack $\delta(e) = w(e) + d(v, t) - d(u, t)$ $K$-shortest walks and exhaustive DFS simple-path oracle verification.
2. **`rawgo.local/primitives/graph`**: Companion parity bridge (`ComputeYenKShortestSimplePaths`).
3. **`rawgo.local/primitives/johnson`** & **`rawgo.local/primitives/dinic`**: Sparse all-pairs shortest-path geodesics and Dinic layered blocking-flow capacity verification.
4. **`rawgo.local/primitives/live`**, **`rawgo.local/primitives/router`** & **`rawgo.local/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
