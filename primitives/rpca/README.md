# `github.com/ericsonweah/rawgo/primitives/rpca`

Zero-dependency **Emmanuel Candès & Yi Ma Robust Principal Component Analysis (`RPCA`) via Principal Component Pursuit (`PCP`) $\min \|L\|_* + \lambda \|S\|_1 \text{ s.t. } M = L + S$, Singular Value Thresholding (`SVT`) & Inexact Augmented Lagrange Multiplier (`IALM`) Verifier** primitive for the RawGo ecosystem.

## Mathematical & Algorithmic Foundations

1. **Principal Component Pursuit (`PCP`, Candès, Li, Ma & Wright, *JACM* 2011)**:
   - Decomposes an observation matrix $M \in \mathbb{R}^{m \times n}$ with gross sparse outliers into a low-rank component $L$ and sparse corruption matrix $S$ by solving the convex program
     $$\min_{L, S} \|L\|_* + \lambda \|S\|_1 \quad \text{subject to} \quad M = L + S, \qquad \lambda = \frac{1}{\sqrt{\max(m, n)}}.$$
2. **Singular Value Thresholding (`SVT`) & Adaptive `IALM` (Lin, Chen & Ma 2010)**:
   - Applies One-Sided Jacobi SVD proximal Singular Value Thresholding $\mathcal{D}_{1/\mu_k}(M - S_k + \mu_k^{-1} Y_k)$ for $L_{k+1}$, elementwise $\ell_1$ soft-thresholding $\mathcal{S}_{\lambda/\mu_k}(M - L_{k+1} + \mu_k^{-1} Y_k)$ for $S_{k+1}$, dual ascent $Y_{k+1} = Y_k + \mu_k(M - L_{k+1} - S_{k+1})$, and the Lin-Chen-Ma dual-residual-gated penalty schedule.
3. **Subdifferential KKT & Convex Strong-Duality Verifier**:
   - Certifies primal feasibility $\|M - L - S\|_F / \|M\|_F$, dual feasibility ($\|\tilde{Y}\|_2 \le 1$, $\|\tilde{Y}\|_\infty \le \lambda$), SVT proximal optimality, and zero primal-dual duality gap $(\|L\|_* + \lambda \|S\|_1) - \langle \tilde{Y}, M \rangle \approx 0$.
