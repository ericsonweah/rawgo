# `github.com/ericsonweah/rawgo/primitives/multigrid` (`v0.2.0`)

Zero-dependency **Ruge–Stüben Algebraic Multigrid (`AMG` & `AMG-CG`)** and **2D Geometric Multigrid (`V-Cycle`, `W-Cycle`, & Nested `FMG`)** Elliptic PDE Solver primitive.

## Capabilities (`v0.2.0`)

- **Classical Ruge–Stüben Algebraic Multigrid (`CSRMatrix`, `BuildAMGHierarchy`, `SolveAMG`, `SolveAMGCG`)**:
  - Compressed Sparse Row (`CSRMatrix`) linear algebra with Gustavson sparse matrix-matrix multiplication (`SpGEMM`), transpose, and residual evaluation.
  - Classical strength-of-connection graph ($-a_{ij} \ge \theta \max_{k \neq i} (-a_{ik})$, default $\theta = 0.25$) and greedy two-pass Coarse/Fine (`C`/`F`) splitting enforcing strong `F-F` common-`C` interpolation support.
  - Direct/standard classical prolongation $P_l$, transpose restriction $R_l = P_l^T$, sparse Galerkin coarse operators $A_{l+1} = R_l A_l P_l$, self-adjoint Symmetric Gauss–Seidel smoothing, and exact coarsest-level dense Cholesky/LU factorization.
  - **Mesh-Independent `AMG-CG` (`SolveAMGCG`)**: Converges to `< 1e-10` relative residual in `<= 12` iterations across 2D Poisson, 3D Poisson, and $10^4\times$ discontinuous high-contrast conductivity elliptic PDEs $-\nabla \cdot (\kappa(x)\nabla u) = f$.
- **Geometric Multigrid & Nested Full Multigrid (`SolveEllipticMultigrid2D`, `SolveFMG2D`)**:
  - Dyadic `V-Cycle` and `W-Cycle` solvers with Red-Black Gauss–Seidel smoothing, 9-point full-weighting restriction, and bilinear prolongation.
  - Single-pass Full Multigrid (`SolveFMG2D`) nested iteration from coarsest $3\times 3$ to finest $(2^L+1)\times(2^L+1)$ grid with separable 4th-order bicubic Lagrange outer prolongation reaching $O(h^2)$ discretization accuracy in one FMG sweep.
