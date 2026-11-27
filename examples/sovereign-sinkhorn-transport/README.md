# Flagship #88 — Sovereign Entropic Optimal Transport, Wasserstein Barycenter & Supply-Chain Coupling Lab

Composes 7 zero-dependency RawGo standalone primitives:
- `primitives/sinkhorn` (Log-domain stabilized Cuturi Sinkhorn-Knopp Optimal Transport + Wasserstein-2 Barycenter)
- `primitives/infogeo` (`ComputeEntropicSinkhornTransport` manifold bridge)
- `primitives/mincostflow` (`SolveMinCostMaxFlow` unregularized Kantorovich LP lower-bound cross-verification)
- `primitives/copula` (`FitArchimedeanAndGaussianCopulas` joint shock tail dependence)
- `primitives/live` (Thermosphere v0.9 2D Coupling Heatmap, WAI-ARIA Split-Pane & Shortcut Chords + Exosphere v0.8 + Stratosphere v0.7)
- `primitives/router` & `primitives/view`

## Run & Verify

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v .
```
