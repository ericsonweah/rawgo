# `primitives/sinkhorn` — Log-Domain Stabilized Sinkhorn-Knopp Entropic OT, Chizat–Peyré KL-Unbalanced OT, Debiased Sinkhorn Divergence & Wasserstein Barycenters (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/sinkhorn` provides zero-dependency entropic and unbalanced optimal transport solvers in 100% Go stdlib:

- **Balanced Log-Domain Sinkhorn-Knopp (`ComputeSinkhornTransport`)**: Dual-potential log-sum-exp updates with certified Kantorovich primal-dual gap.
- **Chizat–Peyré–Schmitzer KL-Unbalanced Optimal Transport (`ComputeUnbalancedSinkhornOT` — `v0.2.0`)**: Handles positive measures of **unequal total mass** via `proxdiv` Banach contractions $\rho_k = \frac{\tau_k}{\tau_k + \varepsilon} < 1$ with exact Fenchel–Rockafellar duality gap verification.
- **Feydy–Séjourné Debiased Sinkhorn Divergence (`ComputeSinkhornDivergence` — `v0.2.0`)**: Computes $S_\varepsilon(a, b) = \mathrm{OT}_\varepsilon(a, b) - \frac{1}{2}\mathrm{OT}_\varepsilon(a, a) - \frac{1}{2}\mathrm{OT}_\varepsilon(b, b)$ via damped symmetric self-potentials so $S_\varepsilon(a, a) = 0$ identically while remaining strictly positive for $a \neq b$.
- **Underflow-Free Log-Domain Wasserstein Barycenters (`ComputeLogStabilizedBarycenter` — `v0.2.0`)**: Pure log-space Iterative Bregman Projections supporting arbitrarily small $\varepsilon$ (e.g. $-C/\varepsilon < -1000$) without floating-point underflow.
