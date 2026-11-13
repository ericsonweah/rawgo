# github.com/ericsonweah/rawgo/primitives/lobpcg

Zero-dependency standalone Go implementation of **Andrew V. Knyazev's Locally Optimal Block Preconditioned Conjugate Gradient (`LOBPCG`)** matrix-free symmetric generalized eigenvalue solver ($A x = \lambda B x$, $A = A^\top$, $B = B^\top \succ 0$):

- **3-Block Trial Subspace `[X, W, P]`**: Two-pass $B$-inner-product Classical Gram-Schmidt (`CGS2`) orthonormalization + Rayleigh-Ritz projection with Knyazev's orthogonalized conjugate search direction update and soft/hard eigenpair deflation locking.
- **Preconditioned Matrix-Free API**: Supports arbitrary matrix-vector operators $(A, B, T)$ as well as dense/tridiagonal/grid matrices with Jacobi diagonal preconditioning acceleration certificates.
- **Mathematical Certificates**: Certifies monotone non-increasing Ritz trace, $B$-orthonormality $\|X^\top B X - I\|_F \le 10^{-11}$, eigenpair relative residuals, and exact agreement with Cholesky-Jacobi dense generalized eigensolvers.
