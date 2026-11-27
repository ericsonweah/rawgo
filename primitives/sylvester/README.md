# github.com/ericsonweah/rawgo/primitives/sylvester

Zero-third-party-dependency standalone Go implementation of **Richard H. Bartels & G. W. Stewart's (1972) Real-Schur Sylvester Solver** ($A X + X B = C$) and **Discrete Stein-Sylvester Solver** ($A X B + X = C$):

- **Householder Upper-Hessenberg & Francis Implicit Double-Shift QR Real-Schur Decomposition**: Computes $A = U R U^T$ and $B = V S V^T$ strictly in real arithmetic, splitting real $2\times 2$ blocks via cancellation-free Givens rotations while preserving irreducible $2\times 2$ complex-conjugate Schur blocks.
- **Quasi-Triangular Block Back-Substitution**: Solves $R Y + Y S = U^T C V$ (continuous) and $R Y S + Y = U^T C V$ (discrete) in $O(m^3 + n^3)$ time across $1\times 1$, $1\times 2$, $2\times 1$, and Gaussian-pivoted $4\times 4$ Kronecker $2\times 2$ diagonal blocks.
- **Exact Kronecker Separation & Conditioning**: Computes $\operatorname{sep}(A, -B) = \sigma_{\min}(I_n \otimes A + B^T \otimes I_m)$ (continuous) and $\operatorname{sep}_{\mathrm{disc}}(A, B) = \sigma_{\min}(B^T \otimes A + I_{mn})$ (discrete) via one-sided Jacobi SVD and cross-checks against explicit Kronecker vectorization.
