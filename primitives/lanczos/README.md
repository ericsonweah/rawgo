# github.com/ericsonweah/rawgo/primitives/lanczos

Zero-dependency standalone Go primitive implementing **Cornelius Lanczos's Symmetric Tridiagonalization & Golub-Kahan-Lanczos (`GKL`) Bidiagonalization**:

- **Krylov Symmetric Tridiagonalization ($A V_k = V_k T_k + \beta_k v_{k+1} e_k^\top$)**: Two-pass Paige/DGKS reorthogonalization eliminating ghost eigenvalues, invariant-subspace happy-breakdown recovery, and exact Paige boundary residual verification $\|A y_i - \theta_i y_i\|_2 = |\beta_k e_k^\top s_i|$.
- **Sturm-Sequence Spectrum Slicing**: Exact Sylvester-inertia eigenvalue counting on $[\mu_{\min}, \mu_{\max})$ via the 3-term tridiagonal Sturm ratio recurrence.
- **Golub-Kahan-Lanczos (`GKL`) Bidiagonalization**: Matrix-free rectangular singular triplet approximation $(u_i, \sigma_i, v_i)$ without forming $A^\top A$.
