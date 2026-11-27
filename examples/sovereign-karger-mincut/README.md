# Sovereign Randomized Backbone Survivability & Global Cut Lab (Flagship #91)

Unites seven standalone RawGo primitives with zero third-party dependencies:
- `primitives/karger`: Karger-Stein $O(N^2 \log^3 N)$ recursive randomized contraction with $\lceil |V|/\sqrt{2}\rceil + 1$ branching and SplitMix64 amplification.
- `primitives/graph`: `ComputeGraphMinCutKargerStein` symmetric capacity-matrix companion bridge.
- `primitives/stoerwagner`: Deterministic $N-1$ Maximum Adjacency Search global min-cut cross-verification.
- `primitives/pushrelabel`: Goldberg-Tarjan Highest-Label Push-Relabel cross-bipartition max-flow/min-cut duality check.
- `primitives/live`: RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `SplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, and Zenith v0.4.
- `primitives/router` & `primitives/view`: HTTP routing and CSP import-map hash generation.
