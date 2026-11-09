# `primitives/infogeo` — Zero-Dependency Information Geometry, Fisher Information Matrix, Natural Gradient Descent (`Amari`), & $f$-Divergence / $\alpha$-Geodesic Statistical Manifold Engine

`primitives/infogeo` provides a self-contained, zero-dependency implementation of:

1. **Univariate & Multivariate Gaussian Statistical Manifold ($\mathcal{N}(\mu, \sigma^2)$)**:
   - Exact Fisher Information Matrix $F(\mu, \sigma) = \text{diag}(1/\sigma^2, 2/\sigma^2)$ and closed-form Poincaré upper-half-plane Fisher-Rao geodesic distance:
     $$d_{\text{FR}}\big((\mu_1, \sigma_1), (\mu_2, \sigma_2)\big) = \sqrt{2}\,\text{arccosh}\!\left(1 + \frac{(\mu_1 - \mu_2)^2 + 2(\sigma_1 - \sigma_2)^2}{4\sigma_1\sigma_2}\right)$$
2. **Categorical Probability Simplex Manifold ($\Delta^{K-1}$)**:
   - Bhattacharyya / Fisher-Rao geodesic distance $d_{\text{FR}}(p, q) = 2\arccos\!\left(\sum_i \sqrt{p_i q_i}\right)$, spherical Hellinger geodesic interpolation ($\alpha = 0$ Riemannian geodesic), and Amari $\alpha$-divergences $D^{(\alpha)}(p \parallel q)$.
3. **Amari Natural Gradient Descent (`NaturalGradientStepGaussian`, `NaturalGradientStepSimplex`)**:
   - Preconditions Euclidean parameter gradients by the inverse Fisher Information Metric $\tilde{\nabla} L(\theta) = F(\theta)^{-1} \nabla L(\theta)$ for parameterization-invariant optimization on statistical manifolds.
