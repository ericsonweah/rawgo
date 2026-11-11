# Sovereign $(\mu/\mu_W, \lambda)$-CMA-ES Derivative-Free Covariance Adaptation Lab (Flagship #136)

Sovereign Flagship Application **#136** uniting **7 standalone RawGo primitives** (`cmaes`, `opt`, `fista`, `mehrotra`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`rawgo.local/primitives/cmaes`**: Nikolaus Hansen & Andreas Ostermeier's $(\mu/\mu_W, \lambda)$ Covariance Matrix Adaptation Evolution Strategy (`CMA-ES`) with Cumulative Step-Size Adaptation (`CSA`), Rank-1 + Rank-$\mu$ covariance updates learning $C \propto H^{-1}$, cyclic Jacobi eigendecomposition $C = B D^2 B^\top$, mirrored antithetic sampling, box reflection, and Auger-Hansen `IPOP` population-doubling restarts.
2. **`rawgo.local/primitives/opt`**: Companion parity bridge (`MinimizeCMAES`).
3. **`rawgo.local/primitives/fista`** & **`rawgo.local/primitives/mehrotra`**: Accelerated proximal $\ell_1$ compressed sensing and Mehrotra predictor-corrector primal-dual interior-point LP optimization.
4. **`rawgo.local/primitives/live`**, **`rawgo.local/primitives/router`** & **`rawgo.local/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
