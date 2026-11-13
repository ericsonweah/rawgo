# github.com/ericsonweah/rawgo/primitives/arnoldi

Zero-third-party-dependency standalone **Walter Edwin Arnoldi (1951) Non-Symmetric Krylov Upper-Hessenberg Reduction**, **Saad-Schultz (1986) Generalized Minimal Residual (`GMRES(m)`) Linear Solver with Progressive Givens Rotations**, **Shifted Hessenberg Real-Schur Complex Ritz Eigenvalue Extraction**, and **Arnoldi Relation / Monotonic Residual Verifier** primitive.

## Highlights

- **Arnoldi Hessenberg Decomposition**: Constructs orthonormal Krylov basis $V_m$ via two-pass DGKS Gram-Schmidt satisfying $A V_m = V_{m+1} \bar{H}_m$ to machine precision on arbitrary non-symmetric matrices.
- **Restarted `GMRES(m)`**: Solves non-symmetric linear systems $A x = b$ (including high-Péclet convection-diffusion where Conjugate Gradient diverges) via progressive Givens plane rotations and optional Jacobi preconditioning.
- **Complex Ritz Eigenvalues**: Reduces $H_m$ to Real Schur quasi-triangular form ($1 \times 1$ real and $2 \times 2$ complex-conjugate blocks) and verifies trace invariance $\operatorname{tr}(H_m) = \sum \operatorname{Re}(\lambda_i)$.
