# `primitives/ot` — Zero-Dependency Exact & Entropic Optimal Transport, Sliced Wasserstein Distance, Wasserstein Barycenters & Fisher-Rao Geometry (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/ot` provides a 100% zero-dependency Optimal Transport and statistical manifold engine:

- **Exact Unregularized Discrete Monge–Kantorovich Solver (`SolveExactKantorovichOT` — `v0.2.0`)**:
  - Solves $\min_{P \in U(a,b)} \langle P, C \rangle$ and its Kantorovich–Rubinstein dual $\max_{f_i + g_j \le C_{ij}} \langle f, a \rangle + \langle g, b \rangle$ ($\varepsilon = 0$) via Bipartite Spanning-Tree Network Simplex with certified complementary slackness and machine-precision zero primal-dual gap.
- **Exact 1D $p$-Wasserstein Quantile Transport, McCann Geodesics & 1D $W_2$ Barycenters (`ExactWasserstein1DP`, `McCannDisplacement1D`, `ExactWasserstein2Barycenter1D` — `v0.2.0`)**:
  - $O((n+m)\log(n+m))$ exact quantile sweeping over unequal-size empirical measures, constant-speed McCann displacement interpolation $\mu_t$, and exact inverse-CDF Frechet barycenters.
- **Multi-Dimensional Sliced Wasserstein Distance (`SlicedWassersteinDistance` — `v0.2.0`)**:
  - Deterministic Halton quasi-Monte Carlo unit-sphere projections $\theta_l \in \mathbb{S}^{d-1}$ for scalable $SW_p$ in $\mathbb{R}^d$.
- **Sinkhorn-Knopp Entropic OT (`SinkhornOptimalTransport`), Entropic Barycenters (`WassersteinBarycenter`) & Simplex Fisher-Rao Geometry**:
  - Bregman matrix scaling, spherical Fisher-Rao geodesic distance, Jensen-Shannon divergence, and categorical natural gradient steps.
