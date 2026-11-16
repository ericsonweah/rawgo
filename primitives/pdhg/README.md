# github.com/ericsonweah/rawgo/primitives/pdhg

Zero-dependency standalone Go (`v0.2.0`) implementation of **Chambolle–Pock (2011)** Primal-Dual Hybrid Gradient (`PDHG`), **Malitsky–Pock (2018)** adaptive linesearch, and **Applegate–Hinder–Lu–Lubin (2021) / Lu–Yang (2024)** **Restarted Primal-Dual Hybrid Gradient (`rPDHG` / PDLP)**:

- **Matrix-Free Sparse `CSRMatrix` `rPDHG` for Linear & Convex Box-Quadratic Programming (`SolveLPRestartedPDHG`, `SolveBoxQPRestartedPDHG`)**:
  - Zero-allocation `CSRMatrix.MulVec` forward/transpose evaluations, **Knight–Ruiz–Uçar $\ell_2$ Sinkhorn–Ruiz diagonal equilibration**, exact 1D trust-region bisection **Normalized Duality Gap** $\rho_r(z; z^0)$, adaptive primal-dual weight $\omega$ balancing, and both `"ergodic"` and reflected `"halpern"` (`rHPDHG`) averaging modes—achieving $> 30,000\times$ tighter KKT residuals than un-restarted PDHG on ill-conditioned sparse resource-allocation LPs (`1.82e-11` vs. `5.47e-4` at 1,500 iterations).
- **Accelerated 2D Isotropic `ROF` Total-Variation Dual Projection (`Denoise2DTVPDHG`)**:
  - Smooth Fenchel dual projection onto $\|\mathbf{p}_{r,c}\|_2 \le \Lambda$ with Beck–Teboulle backtracking and O'Donoghue–Candès monotonic restarts, certified by exact primal-dual Fenchel duality gap.
- **Certified Spectral Stability & $O(1/k)$ Saddle Solvers (`Solve`)**:
  - Power-iteration spectral norm bounds $\tau\sigma\|K\|_2^2 < 1$, 1D/2D `ROF-TV`, outlier-robust `L1-TV`, and $\ell_1$ Basis Pursuit.
