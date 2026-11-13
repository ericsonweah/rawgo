# `github.com/ericsonweah/rawgo/primitives/copula`

Zero-dependency multivariate Copula theory, Sklar's theorem empirical rank transform, Kendall's $\tau$ & Spearman's $\rho_S$ rank correlation, Gaussian & Archimedean (`Clayton`, `Gumbel`, `Frank`) copula CDF/survival evaluation, and lower/upper tail-dependence ($\lambda_L, \lambda_U$) joint risk engine.

## Highlights

- **Empirical Pseudo-Observations & Rank Correlation**: `ComputeRankCorrelation` computes empirical CDF pseudo-observations $(U_i, V_i) \in (0,1)^2$, exact $O(N^2)$ Kendall's $\tau$, and Spearman's $\rho_S$.
- **Method-of-Moments Kendall's $\tau$ Calibration**: `FitArchimedeanAndGaussianCopulas` calibrates Gaussian ($\rho = \sin(\frac{\pi}{2}\tau)$), Clayton ($\theta = \frac{2\tau}{1-\tau}$, lower tail dependence $\lambda_L = 2^{-1/\theta}$), Gumbel ($\theta = \frac{1}{1-\tau}$, upper tail dependence $\lambda_U = 2 - 2^{1/\theta}$), and Frank copulas.
- **Sklar Joint Exceedance & Survival**: `EvalCopulaCDF` and `EvalJointSurvivalProbability` compute $C(u,v)$ and $\bar{C}(u,v) = 1 - u - v + C(u,v) = \Pr(U > u, V > v)$ for correlated multi-metric tail events.
