# Sovereign Hopcroft-Karp & Dulmage-Mendelsohn Structural DAE Studio (Flagship #127)

Sovereign Flagship Application **#127** uniting **7 standalone RawGo primitives** (`hopcroftkarp`, `matching`, `dinic`, `tarjan`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`github.com/ericsonweah/rawgo/primitives/hopcroftkarp`**: John Hopcroft & Richard Karp $O(E\sqrt{V})$ multi-source shortest-augmenting-path bipartite matching, König vertex-cover strong duality, Hall maximum-deficiency subset witness extraction, and Pothen-Fan Dulmage-Mendelsohn coarse/fine block-upper-triangular decomposition.
2. **`github.com/ericsonweah/rawgo/primitives/matching`**: Companion parity bridge (`DecomposeDulmageMendelsohnAndHall`).
3. **`github.com/ericsonweah/rawgo/primitives/dinic`**: Yefim Dinitz layered blocking-flow maximum network flow.
4. **`github.com/ericsonweah/rawgo/primitives/tarjan`**: Robert Tarjan linear-time strongly connected components (`Analyze`).
5. **`github.com/ericsonweah/rawgo/primitives/live`**: RawGo Live Thermosphere v0.9 + Exobase v1.0 (`RenderHeatmapSVG`, `RenderSparklineSVG`, `RenderVectorFieldSVG`, `NewTreeInspector`, `RenderPresenceBarHTML`, `NewSplitPane`, `NewLiveDataGrid`, `AuditComponentHTML`).
6. **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: Zero-allocation HTTP routing and SHA-256 CSP import-map verification.
