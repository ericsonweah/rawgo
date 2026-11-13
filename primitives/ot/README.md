# `primitives/ot` — Zero-Dependency Information Geometry, Fisher-Rao Natural Gradient, Sinkhorn-Knopp Entropic Optimal Transport & Wasserstein Barycenter Engine

`github.com/ericsonweah/rawgo/primitives/ot` provides a 100% zero-dependency optimal transport and statistical manifold (information geometry) library:

- **Sinkhorn-Knopp Entropic Optimal Transport (`SinkhornOptimalTransport`)**:
  - Solves $\min_{P \in U(a,b)} \langle C, P \rangle - \varepsilon H(P)$ via iterative Bregman matrix scaling $P = \text{diag}(u) K \text{diag}(v)$ where $K_{ij} = \exp(-C_{ij}/\varepsilon)$, returning the optimal transport plan $P^*$, regularized transport cost $\langle C, P^* \rangle$, dual potentials, and marginal convergence residual.
- **Exact 1D Earth Mover's Distance (`ExactWasserstein1D`) & Entropic Wasserstein Barycenter (`WassersteinBarycenter`)**:
  - Computes the Cuturi-Doucet entropic Wasserstein barycenter across weighted probability histograms.
- **Information Geometry & Amari Natural Gradient**:
  - Exact spherical Fisher-Rao geodesic distance $d_{\text{FR}}(p, q) = 2 \arccos\left(\sum_i \sqrt{p_i q_i}\right)$, Jensen-Shannon divergence (`JensenShannonDivergence`), and Fisher Information Matrix inverse natural gradient update (`NaturalGradientCategoricalStep`).
