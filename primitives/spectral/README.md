# `primitives/spectral` — Zero-Dependency Spectral Graph Theory, Combinatorial & Normalized Graph Laplacian, Fiedler Vector (`Algebraic Connectivity` $\lambda_2$), Cheeger Conductance & Spectral Bisection Engine

`primitives/spectral` provides a self-contained, zero-dependency implementation of:

1. **Combinatorial & Normalized Graph Laplacians**:
   - $L = D - A$ and $\mathcal{L}_{\text{sym}} = I - D^{-1/2} A D^{-1/2}$.
2. **Cyclic Jacobi Real Symmetric Eigensolver (`JacobiSymmetricEigen`)**:
   - Computes sorted eigenvalues $0 = \lambda_1 \le \lambda_2 \le \dots \le \lambda_n$ and orthonormal eigenvectors without external BLAS/LAPACK dependencies.
3. **Fiedler Vector, Algebraic Connectivity ($\lambda_2$) & Sweep-Cut Cheeger Conductance (`ComputeFiedlerBisection`)**:
   - Extracts the Fiedler vector $v_2$, evaluates sweep cuts across sorted Fiedler coordinates to minimize Cheeger conductance $\phi(S) = \frac{\text{cut}(S, \bar{S})}{\min(\text{vol}(S), \text{vol}(\bar{S}))}$, and verifies Cheeger's inequality $\frac{\lambda_2(\mathcal{L}_{\text{sym}})}{2} \le \phi(G) \le \sqrt{2 \lambda_2(\mathcal{L}_{\text{sym}})}$.
