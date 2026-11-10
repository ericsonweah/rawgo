# `primitives/gp` — Zero-Dependency Gaussian Process Regression (`Kriging`), Matérn / RBF Kernels, Cholesky Log-Marginal-Likelihood & Bayesian Optimization (`Expected Improvement` / `GP-UCB`) Engine

`primitives/gp` provides a 100% zero-dependency nonparametric Gaussian Process (`Kriging`) and Bayesian Optimization engine for RawGo:

1. **Stationary Covariance Kernels (`EvalKernel`)**:
   - Supports Squared Exponential (`rbf`), Matérn $\nu = 3/2$ (`matern32`), and Matérn $\nu = 5/2$ (`matern52`) kernels with lengthscale $\ell > 0$ and signal variance $\sigma_f^2 > 0$.
2. **Cholesky Gaussian Process Posterior & Log-Marginal-Likelihood (`FitGaussianProcess`, `Predict`)**:
   - Factorizes $K + \sigma_n^2 I = L L^\top$, solves $\boldsymbol{\alpha} = (K + \sigma_n^2 I)^{-1}\mathbf{y}$, computes exact log-marginal-likelihood $\log p(\mathbf{y} \mid X)$, and evaluates posterior mean $\mu(x_*)$ and variance $\sigma^2(x_*) = k(x_*, x_*) - \|L^{-1}\mathbf{k}_*\|_2^2$.
3. **Bayesian Optimization Acquisition Engine (`RecommendNextPointBayesOpt`)**:
   - Evaluates closed-form Expected Improvement (`EI`) and Upper Confidence Bound (`GP-UCB`) over candidate points to select the next evaluation point.
