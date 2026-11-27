# Sovereign Quantitative Market-Microstructure & Distributed Telemetry HMM Regime Discovery Platform (`sovereign-baumwelch-regime`)

Flagship #64 in the RawGo sovereign ecosystem. Unites 7 standalone zero-dependency RawGo primitives to learn latent market-microstructure and telemetry regimes via Rabiner-Juang scaled Baum-Welch Forward-Backward EM, decode MAP regime trajectories via Viterbi dynamic programming, localize spread volatility regime shifts via Killick PELT and Adams-MacKay BOCPD, and fuse multi-indicator evidence via Dempster-Shafer belief theory:

1. **`primitives/baumwelch`** — Hidden Markov Model Forward-Backward Expectation-Maximization (`TrainAndDecodeHMM`) with Rabiner-Juang scaling factors, monotonic log-likelihood ascent verification (`MonotonicAscentVerified`), row-stochastic matrix verification (`StochasticMatricesVerified`), posterior state occupancy $\gamma_t(i)$, and Viterbi MAP decoding.
2. **`primitives/telemetry`** — Unsupervised Telemetry Regime Discovery Bridge (`LearnTelemetryRegimeHMMBaumWelch`).
3. **`primitives/changepoint`** — Exact Killick PELT ($O(N)$ penalized dynamic programming), Adams-MacKay Bayesian Online Changepoint Detection (BOCPD), and Page's two-sided CUSUM (`DetectChangepoints`).
4. **`primitives/belief`** — Dempster-Shafer & Smets Pignistic Probability Fusion (`FuseEvidence`) combining HMM posterior, BOCPD hazard, and orderbook imbalance indicators.
5. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/baumwelch-regime/audit`, `/`).
7. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
