# `github.com/ericsonweah/rawgo/primitives/bicgstab`

Zero-dependency standalone Go primitive implementing **Henk van der Vorst's Bi-Conjugate Gradient Stabilized (`BiCGSTAB`)** for general non-symmetric linear systems and **Hestenes-Stiefel Preconditioned Conjugate Gradient (`PCG`)** for symmetric positive-definite (`SPD`) systems, with zero-fill **Incomplete LU (`ILU(0)`)**, **Incomplete Cholesky (`IC(0)`)**, **Symmetric Gauss-Seidel (`SSOR`)**, and **Jacobi** preconditioning.

## Capabilities

- **Right-Preconditioned `BiCGSTAB` (`Solve`, `SolveBiCGSTAB`)**: $O(N)$-storage short-recurrence Petrov-Galerkin + local 1D Minimal-Residual (`MR`) solver $A K^{-1} y = b, x = K^{-1} y$ with automatic shadow-residual breakdown recovery and local MR contraction auditing ($\|r_k\|_2 \le \|s_k\|_2$).
- **Preconditioned Conjugate Gradient (`SolvePCG`)**: Short-recurrence $A$-energy norm minimizer with consecutive $A$-conjugacy ($p_k^\top A p_{k-1} = 0$) and $M^{-1}$-residual orthogonality verification.
- **Zero-Fill Structural Preconditioners (`ILU(0)`, `IC(0)`, `SSOR`, `Jacobi`)**: Preserves exact input non-zero sparsity pattern ($\operatorname{nnz}(L + U) = \operatorname{nnz}(A)$) with Manteuffel shift fallback on non-M SPD matrices.
