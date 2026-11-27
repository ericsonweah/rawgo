# `primitives/infogeo` — Zero-Dependency Information Geometry, SPD Riemannian Manifolds, Amari Legendre Duality & Natural Gradient Engine (`v0.2.0`)

`primitives/infogeo` provides a self-contained, zero-dependency statistical manifold & information geometry library:

1. **Univariate & Multivariate Gaussian Statistical Manifolds ($\mathcal{N}(\mu, \sigma^2)$ & $\mathcal{N}(\mu, \Sigma)$ — `v0.2.0`)**:
   - Exact univariate Poincaré upper-half-plane Fisher-Rao geodesic distance and multivariate affine-invariant SPD Riemannian geodesic distance $d_{\mathrm{FR}}(\Sigma_1, \Sigma_2) = \sqrt{\frac{1}{2}\sum_i (\ln \lambda_i(\Sigma_1^{-1/2}\Sigma_2\Sigma_1^{-1/2}))^2}$, Riemannian matrix geometric mean / geodesic $\Sigma_1 \#_t \Sigma_2$, exact KL, symmetrized Jeffreys divergence, and Bhattacharyya distance.
2. **Categorical Probability Simplex ($\Delta^{K-1}$) & Amari Dually Flat Legendre Geometry (`VerifyAmariLegendrePythagoreanSimplex` — `v0.2.0`)**:
   - Spherical Fisher-Rao geodesic distance and interpolation, Amari $\alpha$-divergences $D^{(\alpha)}(p \parallel q)$, and exact Newton-Raphson exponential $I$-projection certifying **Amari's Generalized Pythagorean Theorem** $\mathrm{KL}(p \parallel r) = \mathrm{KL}(p \parallel q^*) + \mathrm{KL}(q^* \parallel r)$.
3. **Coordinate-Invariant Amari Natural Gradient (`NaturalGradientStepGaussian`, `NaturalGradientStepSimplex`, `CompareNaturalVsEuclideanGaussianFit` — `v0.2.0`)**:
   - Preconditions Euclidean parameter gradients by $F(\theta)^{-1} \nabla L(\theta)$ with certified Jacobian pushforward reparametrization invariance across $(\mu, \sigma)$ and $(\mu, \sigma^2)$.
