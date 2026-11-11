# Sovereign Biomedical EEG/ECG & Sonar Array Blind Source Separation (`examples/sovereign-ica-blindsource`)

**Sovereign Flagship Application #68** — Unites 7 standalone RawGo primitives with zero third-party dependencies:

1. `primitives/ica` — Hyvärinen-Oja FastICA fixed-point negentropy blind source separation with PCA whitening, symmetric decorrelation, and Amari performance index verification.
2. `primitives/dsp` — `SeparateDualChannelFastICA` dual-channel cocktail-party unmixing bridge.
3. `primitives/changepoint` — Pruned Exact Linear Time (PELT) structural break segmentation & BOCPD run-length posterior recursion.
4. `primitives/kalmansmooth` — Forward Kalman filter + backward Rauch-Tung-Striebel (RTS) fixed-interval smoother.
5. `primitives/live` — Exosphere v0.8 (`LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`) + Stratosphere v0.7 (`RenderSparklineSVG`, `LiveDataGrid`).
6. `primitives/router` — Native HTTP routing for `/`, `/healthz`, and `/api/ica-blindsource`.
7. `primitives/view` — Subresource Integrity & CSP import-map hash verification.

## Verification

```bash
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v .
```
