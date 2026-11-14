# `github.com/ericsonweah/rawgo/primitives/copula`

Zero-dependency multivariate Copula theory (`v0.2.0`), Sklar's theorem empirical rank transform, Kendall's $\tau$ & Spearman's $\rho_S$ rank correlation, **Student-$t$ Maximum Pseudo-Likelihood Calibration & Multivariate Simulation**, and Gaussian/Archimedean (`Clayton`, `Gumbel`, `Frank`) tail-dependence ($\lambda_L, \lambda_U$) joint risk engine.

## Highlights

- **Student-$t$ Copula Calibration & Symmetric Tail Dependence (`FitStudentTCopula`, `EvalStudentTTailDependence`)**: Computes exact univariate $t_\nu$ CDF/quantiles (`StudentTCDF`, `StudentTQuantile`), exact Demarta–McNeil symmetric tail dependence $\lambda_L = \lambda_U = 2 F_{\nu+1}\!\left(-\sqrt{(\nu+1)(1-\rho)/(1+\rho)}\right)$, and Maximum Pseudo-Likelihood degrees-of-freedom $\hat{\nu}$ with Gaussian-vs-Student-$t$ AIC model selection.
- **Multivariate $d$-Dimensional Student-$t$ Simulation (`SimulateStudentTCopula`)**: Exact Cholesky + Marsaglia–Tsang $\chi^2_\nu$ mixing for correlated systemic multi-asset crash/boom scenario generation.
- **Archimedean & Gaussian Calibration (`FitArchimedeanAndGaussianCopulas`)**: Calibrates Gaussian, Clayton, Gumbel, and Frank copulas with Sklar joint survival $\bar{C}(u,v) = \Pr(U > u, V > v)$.
