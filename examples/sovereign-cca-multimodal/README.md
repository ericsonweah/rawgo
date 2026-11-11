# Sovereign Multimodal Neuro-Imaging (fMRI-EEG) & Canonical Correlation Lab (Flagship #76)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `rawgo.local/primitives/cca` — Hotelling's Canonical Correlation Analysis via whitened cross-covariance SVD (`Sigma_XX^-1/2 Sigma_XY Sigma_YY^-1/2`), Wilks' Lambda, Pillai's Trace, Hotelling-Lawley Trace, Bartlett's Chi-Square, and canonical variate bi-orthogonality verification.
2. `rawgo.local/primitives/analytics` — `AnalyzeMultiViewCanonicalCorrelation` 2-channel multi-view telemetry alignment bridge.
3. `rawgo.local/primitives/ica` — Symmetric FastICA negentropy cocktail-party blind source separation with Amari performance index verification.
4. `rawgo.local/primitives/kalmansmooth` — Rauch-Tung-Striebel (RTS) fixed-interval smoothing over canonical variate trajectories.
5. `rawgo.local/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `rawgo.local/primitives/router` — Native HTTP routing (`/healthz`, `/api/cca-multimodal/audit`, `/`).
7. `rawgo.local/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
