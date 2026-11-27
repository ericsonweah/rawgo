# Sovereign Multimodal Neuro-Imaging (fMRI-EEG) & Canonical Correlation Lab (Flagship #76)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `github.com/ericsonweah/rawgo/primitives/cca` — Hotelling's Canonical Correlation Analysis via whitened cross-covariance SVD (`Sigma_XX^-1/2 Sigma_XY Sigma_YY^-1/2`), Wilks' Lambda, Pillai's Trace, Hotelling-Lawley Trace, Bartlett's Chi-Square, and canonical variate bi-orthogonality verification.
2. `github.com/ericsonweah/rawgo/primitives/analytics` — `AnalyzeMultiViewCanonicalCorrelation` 2-channel multi-view telemetry alignment bridge.
3. `github.com/ericsonweah/rawgo/primitives/ica` — Symmetric FastICA negentropy cocktail-party blind source separation with Amari performance index verification.
4. `github.com/ericsonweah/rawgo/primitives/kalmansmooth` — Rauch-Tung-Striebel (RTS) fixed-interval smoothing over canonical variate trajectories.
5. `github.com/ericsonweah/rawgo/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing (`/healthz`, `/api/cca-multimodal/audit`, `/`).
7. `github.com/ericsonweah/rawgo/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
