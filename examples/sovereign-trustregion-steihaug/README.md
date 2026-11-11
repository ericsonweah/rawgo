# Sovereign Steihaug-Toint Trust-Region Newton-CG & Saddle-Escape Lab (Flagship #140 — 140 Sovereign Flagship Applications Milestone)

Sovereign Flagship Application **#140** (**140 Sovereign Flagship Applications Milestone**), uniting **7 standalone RawGo primitives** (`trustregion`, `opt`, `cmaes`, `fista`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`rawgo.local/primitives/trustregion`**: Trond Steihaug & Philippe Toint's Krylov Conjugate-Gradient Trust-Region Newton-CG (`steihaug_cg`) and Michael J. D. Powell's Dogleg (`dogleg`) second-order nonconvex optimizers with negative-curvature boundary escape ($d^\top H d \le 0 \implies \|z + \tau d\|_2 = \Delta$), Hessian-free directional finite-difference $H v$, and certified second-order local optimality $\lambda_{\min}(\nabla^2 f(x^*)) \ge 0$.
2. **`rawgo.local/primitives/opt`**: Companion parity bridge (`MinimizeSteihaugTrustRegion`).
3. **`rawgo.local/primitives/cmaes`** & **`rawgo.local/primitives/fista`**: Derivative-free $(\mu/\mu_W, \lambda)$-CMA-ES covariance adaptation and accelerated composite proximal FISTA.
4. **`rawgo.local/primitives/live`**, **`rawgo.local/primitives/router`** & **`rawgo.local/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
