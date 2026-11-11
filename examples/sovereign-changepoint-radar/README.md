# Sovereign PELT Structural Break, Adams-MacKay BOCPD & Page CUSUM Telemetry Radar (`examples/sovereign-changepoint-radar`)

Flagship #53 in the RawGo Sovereign Application Ecosystem. Unites **7 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/changepoint`**: Killick-Fearnhead-Eckley Pruned Exact Linear Time (PELT) structural break segmentation (`DetectChangepoints`) with inequality pruning, Adams-MacKay Bayesian Online Changepoint Detection (BOCPD) run-length posterior recursion, and Page's two-sided tabular CUSUM detector.
2. **`primitives/monitor`**: SLO latency structural break PELT segmentation bridge (`DetectSLOLatencyChangepointsPELT`).
3. **`primitives/particlefilter`**: Sequential Importance Resampling (SIR) nonlinear state-space particle filter (`RunSMC`).
4. **`primitives/kalmansmooth`**: Forward Joseph-form Kalman filter and backward Rauch-Tung-Striebel (RTS) fixed-interval smoother (`RunRTSSmoother2D`).
5. **`primitives/live`**: Stratosphere v0.7 Zero-JS SVG Sparkline (`RenderSparklineSVG`), Server-Driven DataGrid (`NewLiveDataGrid`, `RenderTableHTML`), and Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`).
6. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/changepoint-radar/report`, `/`).
7. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
