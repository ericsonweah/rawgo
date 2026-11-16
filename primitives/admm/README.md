# github.com/ericsonweah/rawgo/primitives/admm

Zero-dependency standalone primitive (`v0.2.0`) implementing **Alternating Direction Method of Multipliers (`ADMM`)** and **Zhang–O'Donoghue–Boyd Safeguarded Type-II Anderson-Accelerated ADMM (`AA-ADMM`)** with **Boyd Adaptive Residual-Balancing**, **Cached Cholesky / Sherman–Morrison–Woodbury Factorizations**, **Distributed Multi-Agent Consensus**, and **OSQP-Style Constrained Quadratic Programming**.

## Capabilities

### `v0.2.0` — Safeguarded Type-II `AA-ADMM`, Consensus & OSQP Splitting
- **Safeguarded Type-II Anderson Acceleration (`AAADMMConfig`)**: Accelerates the Douglas–Rachford / ADMM fixed-point operator $g(v^k)$ via regularized multisecant least-squares ($m = 5$) with strict combined primal-dual merit safeguarding ($r_{\text{comb}}^2 = \rho \|r^k\|_2^2 + \frac{1}{\rho}\|s^k\|_2^2$), falling back to globally convergent over-relaxed ADMM ($\alpha \in [1.5, 1.8]$) whenever needed.
- **Boyd Adaptive Residual-Balancing with Decay**: Balances primal and dual residuals ($\|r^k\|_2 > \mu \|s^k\|_2 \implies \rho \leftarrow \tau_k \rho, u \leftarrow u/\tau_k$) with geometric decay $\tau_k \to 1$ so $\rho$ stabilizes asymptotically.
- **`SolveLassoElasticNetADMM`**: Solves $\min_x \frac{1}{2}\|Ax - b\|_2^2 + \lambda_1 \|x\|_1 + \frac{\lambda_2}{2}\|x\|_2^2$ using cached Cholesky factorization of $A^T A + (\rho + \lambda_2)I_n$ when $m \ge n$, or the **Sherman–Morrison–Woodbury** identity on $(\rho + \lambda_2)I_m + A A^T$ when $m < n$.
- **`SolveConsensusADMM`**: Solves $\min \sum_{i=1}^N f_i(x_i) + g(z)$ s.t. $x_i = z$ across $N$ distributed agents with parallel worker goroutine pools (`Workers`) and exact Euclidean global projections (`simplex`, `box`, `l1_ball`, `nonnegative`, `l1_reg`).
- **`SolveQPBoxADMM`**: Solves OSQP-style convex QPs $\min_x \frac{1}{2}x^T P x + q^T x$ s.t. $l \le A x \le u$ (supporting positive semi-definite $P \succeq 0$, equality constraints $l_i = u_i$, and $\pm\infty$ bounds).

### `v0.1.0` — Classical Lasso & 1D Total-Variation ADMM
- **`SolveADMM`**: Sparse Lasso ($L_1$) recovery and 1D Rudin–Osher–Fatemi Total-Variation (`TV`) signal denoising with subdifferential KKT verification.
