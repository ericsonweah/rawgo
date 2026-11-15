# `github.com/ericsonweah/rawgo/primitives/mehrotra`

Standalone zero-dependency Go primitive (`v0.3.0`) implementing **Sanjay Mehrotra's (1992) Predictor-Corrector Primal-Dual Path-Following Interior-Point Solvers** across the Linear, Convex Quadratic, and Symmetric Positive-Semidefinite (`SDP`) cones, together with **Parrilo–Lasserre Sum-of-Squares (`SOS`) Positivstellensatz Certificates**, **Wasserstein Distributionally Robust $\text{CVaR}_\alpha$ Optimization**, and **Almgren–Chriss (2000) Optimal Market-Impact Execution**.

## Highlights

- **Single- & Dual-Cholesky LP / Dense QP Predictor-Corrector (`Solve`)**: Factors symmetric positive-definite normal equations ($M = A \Theta A^\top$ for LP/diagonal QP and $H = Q + X^{-1} S,\; M = A H^{-1} A^\top$ for correlated dense PSD $Q \succeq 0$) once per iteration via exact Cholesky $L L^\top$, reusing factorizations across both the affine-scaling predictor and cubic-centered $-\Delta X_{\text{aff}} \Delta s_{\text{aff}} + \sigma \mu e$ corrector.
- **Primal-Dual Semidefinite Programming (`SolveSDP`, `SolveGoemansWilliamsonMaxCutSDP`, `SymmetricJacobiEigen`)**: Implements the Helmberg–Rendl–Vanderbei–Wolkowicz / Kojima–Shindoh–Hara / Monteiro (`HRVW`/`HKM`) predictor-corrector path-following algorithm over $\mathbb{S}^n_+$ and direct-sum block-diagonal cones (`Blocks []int`, supporting $1 \times 1$ linear scalar slacks alongside PSD blocks), assembling sparse Schur complements $M_{ij} = \text{tr}(A_i X A_j Z^{-1})$ with Cholesky congruence step-to-boundary certificates ($X + \alpha_P \Delta X \succ 0,\; Z + \alpha_D \Delta Z \succ 0$).
- **Parrilo–Lasserre SOS Global Polynomial Optimization & Nonlinear Lyapunov Certificates (`MinimizeUnivariatePolynomialSOS`, `VerifyBivariateSOS`, `VerifySOSLyapunovStability2D`)**:
  - Computes exact global minima $\gamma^\star = \min_{x \in \mathbb{R}} p(x)$ of non-convex multi-well univariate polynomials via primal Gram / dual Hankel moment SDP, extracting both the global minimizer from Lasserre's moment matrix $Z^\star$ and explicit squared factors $p(x) - \gamma^\star = \sum_r q_r(x)^2$ verified coefficient-by-coefficient.
  - Certifies bivariate SOS non-negativity ($P(x_1, x_2) \in \Sigma[x_1, x_2]$) with Permenter–Parrilo zero-diagonal facial reduction, refutes non-SOS polynomials (e.g. Motzkin's sextic), and verifies/synthesizes polynomial Lyapunov functions ($V - \varepsilon\|x\|^2 \in \Sigma[x_1, x_2]$, $-\dot{V} - \varepsilon\|x\|^2 \in \Sigma[x_1, x_2]$) for 2D nonlinear polynomial dynamical systems.
- **Correlated Markowitz QP, Wasserstein DRO-$\text{CVaR}_\alpha$, and Almgren–Chriss Execution (`SolveCorrelatedMarkowitzQP`, `OptimizeWassersteinDROCVaR`, `SolveAlmgrenChrissExecution`)**: KKT-certified portfolio and market-impact execution solvers over simplex and Wasserstein ambiguity sets.

## Zero-Dependency Verification

```bash
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -bench=BenchmarkPrimalDualSDPAndSOSCertificate -benchmem -count=3 -run='^$' ./...
```
