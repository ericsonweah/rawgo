# Sovereign Compressed-Sensing MRI & Boyd ADMM Total-Variation Studio (Flagship #84)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `rawgo.local/primitives/admm` — Stephen Boyd's Alternating Direction Method of Multipliers (`ADMM`) for sparse `L1` Lasso (`1/2 ||Ax - b||_2^2 + λ||x||_1`) and 1D Rudin-Osher-Fatemi Total-Variation (`TV`) denoising with soft-thresholding proximal operators, adaptive penalty scaling, and subdifferential KKT verification.
2. `rawgo.local/primitives/opt` — `SolveLassoADMM` convex proximal optimization bridge.
3. `rawgo.local/primitives/changepoint` — Killick's Pruned Exact Linear Time (`PELT`) step-edge localization over TV-denoised reconstructions.
4. `rawgo.local/primitives/kalmansmooth` — Rauch-Tung-Striebel (`RTS`) fixed-interval smoother comparison.
5. `rawgo.local/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `rawgo.local/primitives/router` — Native HTTP routing (`/healthz`, `/api/admm-compressed/audit`, `/`).
7. `rawgo.local/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
