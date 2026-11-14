# `github.com/ericsonweah/rawgo/primitives/mehrotra`

Standalone zero-dependency Go primitive (`v0.2.0`) implementing **Sanjay Mehrotra's (1992) Predictor-Corrector Primal-Dual Path-Following Interior-Point Solver** for Linear Programs, Separable & Dense Correlated Convex Quadratic Programs (`QDense`), **Wasserstein Distributionally Robust $\text{CVaR}_\alpha$ Optimization**, and **Almgren–Chriss (2000) Optimal Market-Impact Execution**.

## Highlights

- **Single- & Dual-Cholesky Predictor-Corrector Iteration**: Factors symmetric positive-definite normal equations ($M = A \Theta A^\top$ for LP/diagonal QP and $H = Q + X^{-1} S,\; M = A H^{-1} A^\top$ for correlated dense PSD $Q \succeq 0$) once per iteration via exact Cholesky $L L^\top$, reusing factorizations across both the affine-scaling predictor and cubic-centered $-\Delta X_{\text{aff}} \Delta s_{\text{aff}} + \sigma \mu e$ corrector.
- **Correlated Markowitz QP (`SolveCorrelatedMarkowitzQP`)**: Solves long-only and upper-bounded correlated covariance Markowitz portfolios with KKT & zero-duality-gap certificates.
- **Wasserstein Distributionally Robust $\text{CVaR}_\alpha$ (`OptimizeWassersteinDROCVaR`)**: Implements the Rockafellar–Uryasev (2000) + Esfahani–Kuhn (2018) exact finite-dimensional LP reformulation over Type-1 Wasserstein ambiguity balls ($\ell_1$ or $\ell_\infty$ ground metrics), recovering Pflug–Pichler–Wozabal asymptotic $1/d$ equal-weighting as $\varepsilon \to \infty$.
- **Almgren–Chriss Optimal Execution (`SolveAlmgrenChrissExecution`)**: Computes KKT-certified temporary + permanent impact liquidation schedules with participation-rate caps, closed-form hyperbolic reference verification, and TWAP comparison.
