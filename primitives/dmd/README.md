# `github.com/ericsonweah/rawgo/primitives/dmd`

Zero-dependency **Peter Schmid Dynamic Mode Decomposition (`DMD`) & Koopman Spectral Analysis, SVD Rank-Truncated Operator $\tilde{A} = U_r^\top X' V_r \Sigma_r^{-1}$, Complex Eigenmodes & Spatiotemporal Reconstruction Verifier** primitive for the RawGo ecosystem.

## Mathematical & Algorithmic Foundations

1. **Snapshot Matrices & Truncated SVD (Schmid 2010; Tu et al. 2014)**:
   - Given spatiotemporal snapshots $Z = [z_0, z_1, \dots, z_{M-1}] \in \mathbb{R}^{N \times M}$ sampled at interval $\Delta t$, form $X = [z_0, \dots, z_{M-2}]$ and time-shifted $X' = [z_1, \dots, z_{M-1}]$.
   - Compute the rank-$r$ Singular Value Decomposition $X \approx U_r \Sigma_r V_r^\top$.
2. **Reduced Koopman / DMD Operator $\tilde{A}$**:
   - Project the best-fit linear advancement operator $A = X' X^\dagger$ onto the $r$-dimensional POD subspace:
     $$\tilde{A} = U_r^\top X' V_r \Sigma_r^{-1} \in \mathbb{R}^{r \times r}$$
3. **Complex Eigenmodes & Continuous-Time Koopman Spectrum**:
   - Solve $\tilde{A} w_k = \mu_k w_k$ ($\mu_k \in \mathbb{C}$) and lift to full-state Exact DMD modes $\phi_k = X' V_r \Sigma_r^{-1} w_k \in \mathbb{C}^N$.
   - Extract continuous-time growth rates $\gamma_k = \frac{\ln|\mu_k|}{\Delta t}$ and angular frequencies $\Omega_k = \frac{\arg(\mu_k)}{\Delta t}$.
