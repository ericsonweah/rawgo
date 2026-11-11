# Sovereign Sequential Monte Carlo (SMC) Particle Filter, Regime Anomaly Tracking & Gaussian Process Bayesian Optimization Lab (`examples/sovereign-smc-bayesopt`)

Flagship #49 in the RawGo Sovereign Application Ecosystem. Unites **7 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/particlefilter`**: Sequential Importance Resampling (SIR) nonlinear/non-Gaussian particle filter (`RunSMC`, `SystematicResample`) with $O(N)$ low-variance systematic resampling, effective sample size $N_{\text{eff}}$, 5%/95% credible intervals, log-marginal likelihood $\log p(y_{1:T})$, and posterior RMSE verification.
2. **`primitives/anomaly`**: Nonlinear metric Sequential Monte Carlo tracking and innovation-outlier regime anomaly detection bridge (`TrackNonlinearMetricParticleFilter`).
3. **`primitives/gp`**: Matérn-5/2 & RBF Gaussian Process (Kriging) regression via Cholesky decomposition with Expected Improvement (EI) and Upper Confidence Bound (GP-UCB) Bayesian Optimization (`RecommendNextPointBayesOpt`).
4. **`primitives/opt`**: 1D Gaussian Process Expected Improvement hyperparameter optimization bridge (`SuggestHyperparameterBayesOpt1D`).
5. **`primitives/live`**: Horizon v0.6 Cryptographically Signed Ephemeral Downloads (`NewDownloadRegistry`, `Register`, `Consume`), Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`), and Apex v0.5 multi-step wizard (`NewLiveWizard`).
6. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/smc-bayesopt/report`, `/`).
7. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
