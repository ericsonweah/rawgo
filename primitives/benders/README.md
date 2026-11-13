# github.com/ericsonweah/rawgo/primitives/benders

Zero-dependency standalone Go implementation of **Jacques F. Benders Decomposition** (1962) with **Magnanti-Wong (1981) Core-Point Pareto-Optimal Cut Tightening** for Two-Stage Stochastic and Mixed-Integer Linear Programs:

- **Master Problem (`LP` / `MILP`)**: Solves first-stage decisions $x \in \mathcal{X}$ (continuous or mixed-integer via Two-Phase Simplex + Branch-and-Bound) in either **Multi-Cut** ($\theta_1, \dots, \theta_S$) or **Single-Cut** ($\theta$) epigraph form.
- **Farkas Dual-Ray Feasibility Cuts**: Automatically detects infeasible second-stage recourse scenarios $W_s y \ge h_s - T_s \hat{x}, \; y \ge 0$ via bounded Farkas cone optimization and generates exact hyperplane cuts $(T_s^\top \hat{\pi})^\top x \ge h_s^\top \hat{\pi}$.
- **Magnanti-Wong Pareto-Optimal Optimality Cuts**: Resolves dual degeneracy over the optimal dual face $(h_s - T_s \hat{x})^\top \pi = Q_s(\hat{x})$ using a relative-interior core point $x^\circ$, accelerating convergence.
- **Monolithic Extensive-Form Cross-Verifier**: Solves the deterministic equivalent directly to certify zero decomposition duality gap, monotone non-decreasing lower bounds, and cut validity at the global optimum.
