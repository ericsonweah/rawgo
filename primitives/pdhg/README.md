# github.com/ericsonweah/rawgo/primitives/pdhg

Zero-dependency standalone Go implementation of **Antonin Chambolle & Thomas Pock (2011)** Primal-Dual Hybrid Gradient (`PDHG`) and **Yura Malitsky & Thomas Pock (2018)** Linesearch / Adaptive Saddle-Point Optimization for composite non-smooth convex-concave problems $\min_x \max_y \langle K x, y \rangle + G(x) - F^*(y)$:

- **Certified Spectral Stability**: Power-iteration operator norm bound certifying $\tau \sigma \|K\|_2^2 < 1$ across fixed Chambolle-Pock ($\theta = 1$), Goldstein-Esser-Baraniuk adaptive primal-dual residual balancing, and Malitsky-Pock backtracking linesearch.
- **$O(1/k)$ Ergodic Iterate Averaging**: Tracks step-weighted ergodic saddle iterates $(\hat{x}^k, \hat{y}^k)$ and exact Fenchel-Rockafellar duality gaps $P(x) - D(y)$.
- **Built-in Non-Smooth Solvers**: 1D/2D Isotropic & Anisotropic Rudin-Osher-Fatemi (`ROF-TV`), salt-and-pepper outlier-robust `L1-TV` denoising, and $\ell_1$-constrained Basis Pursuit ($\min \|x\|_1 \text{ s.t. } A x = c$).
