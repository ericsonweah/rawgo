# `primitives/tucker` — Zero-Dependency Tensor Decomposition, CANDECOMP/PARAFAC (`CP-ALS`), Tucker Higher-Order SVD (`HOSVD`) & Matrix Completion (`Soft-Impute`) Engine

`primitives/tucker` provides a 100% zero-dependency multilinear algebra, tensor decomposition, and low-rank matrix completion engine for RawGo:

1. **Higher-Order Singular Value Decomposition (`DecomposeTuckerHOSVD`)**:
   - Performs mode-1, mode-2, and mode-3 tensor unfolding (`UnfoldMode`), computes orthonormal factor matrices $U^{(1)}, U^{(2)}, U^{(3)}$ via Jacobi Gram eigendecomposition, projects the core tensor $\mathcal{G} = \mathcal{X} \times_1 U^{(1)\top} \times_2 U^{(2)\top} \times_3 U^{(3)\top}$, and reconstructs $\hat{\mathcal{X}}$.
2. **CANDECOMP/PARAFAC Alternating Least Squares (`DecomposeCPALS`)**:
   - Factorizes a 3-way tensor into a sum of $R$ rank-1 outer products $\sum_{r=1}^R \lambda_r \, \mathbf{a}_r \circ \mathbf{b}_r \circ \mathbf{c}_r$ using Khatri-Rao product normal equations.
3. **Soft-Impute Nuclear-Norm Matrix Completion (`CompleteMatrixSoftImpute`)**:
   - Recovers missing entries of a low-rank matrix via iterative Singular Value Thresholding (`SVT`) $\mathcal{S}_\tau(P_\Omega(M) + P_{\Omega^\perp}(Z))$.
