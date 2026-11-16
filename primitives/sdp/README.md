# `github.com/ericsonweah/rawgo/primitives/sdp` (`v0.2.0`)

Standalone zero-dependency Primal-Dual Path-Following Semidefinite Programming (`SDP`) solver over $\mathbb{S}_+^n$ (`go 1.27` standard library only).

## Capabilities (`v0.2.0`)

- **Monteiro–Zhang Primal-Dual Predictor-Corrector Interior-Point Solver (`SDPProblem`, `SDPSolution`, `SolveSDPPrimalDual`)**:
  - Solves $\min \langle C, X \rangle \text{ s.t. } \langle A_i, X \rangle = b_i,\; X \succeq 0$ and dual $\max b^T y \text{ s.t. } \sum_i y_i A_i + Z = C,\; Z \succeq 0$ to primal-dual relative gap $< 10^{-8}$.
  - Supports **Nesterov–Todd (`NT`)** self-scaled simultaneous diagonalization ($W Z W = X$), **Helmberg–Kojima–Monteiro (`HKM`)**, and **Alizadeh–Haeberly–Overton (`AHO`)** symmetrized Mehrotra predictor-corrector directions, SDPT3 diagonal Schur preconditioning with iterative refinement, automatic block-diagonal sparsity decomposition, and safeguarded Cholesky cone-boundary line search ($X \succ 0, Z \succ 0$).
- **Combinatorial & Financial Conic Optimization**:
  - **Goemans–Williamson `0.87856` MAX-CUT Relaxation & Hyperplane Rounding (`SolveMaxCutGoemansWilliamson`, `ExpectedGoemansWilliamsonCut`)** and **Lovász Sandwich Number $\vartheta(G)$ (`ComputeLovaszTheta`)**.
  - **Nearest PSD Correlation Matrix (`RepairCorrelationMatrixSDP`)**: Higham Frobenius-norm (and entrywise-weighted / eigenvalue-floored) correlation repair via exact $2 \times 2$ Schur-complement PSD blocks.
- **Real Algebraic Geometry — Sum-of-Squares (`SOS`) Polynomial Certificates (`CertifyPolynomialSOS`)**:
  - Certifies univariate and bivariate polynomial non-negativity $p(x, y) = v(x, y)^T Q v(x, y) = \sum_r q_r(x, y)^2$ with explicit PSD Gram matrix $Q \succeq 0$, Reznick Newton-polytope zero-diagonal facial reduction, and Gatermann–Parrilo $\mathbb{Z}_2 \times \mathbb{Z}_2$ sign-symmetry block reduction.
