# github.com/ericsonweah/rawgo/primitives/sqp

Zero-dependency Sequential Quadratic Programming (`SQP`) nonlinear equality and inequality constrained optimization primitive (`v0.2.0`) featuring **Fletcher–Leyffer / Wächter–Biegler Filter Line Search**, **Maratos Second-Order Correction (`SOC`)**, **Powell (1978) Damped-BFGS Lagrangian Hessians**, **Schur-Complement Primal Active-Set Convex QP Subproblems**, **$\ell_1$-Elastic Feasibility Restoration**, and **Nonlinear KKT + `LICQ` Certificates**.

## Capabilities

### `v0.2.0` — Filter-SQP with Second-Order Correction & $\ell_1$-Elastic Restoration (`SolveNonlinearSQP`)
- **General Smooth Nonlinear Programming (`NonlinearProgram`)**: Solves $\min_{x \in \mathbb{R}^n} f(x)$ subject to $c_{\text{eq}}(x) = 0$, $c_{\text{ineq}}(x) \le 0$, and optional box bounds $l \le x \le u$ (with automatic centered finite-difference gradients/Jacobians when analytic derivatives are omitted).
- **Powell's Damped-BFGS Quasi-Newton Hessians**: Maintains strictly positive-definite Lagrangian Hessian approximations $B_{k+1} \succ 0$ satisfying $s_k^\top B_{k+1} s_k \ge 0.2 s_k^\top B_k s_k > 0$ even when exact Lagrangian curvature is indefinite.
- **Fletcher–Leyffer Filter Line Search + Recursive `SOC`**: Replaces penalty parameter tuning with a bi-objective $(\theta(x), f(x))$ filter + Wächter–Biegler switching condition and minimum-$B_k$-norm Second-Order Corrections $d_{\text{soc}}$ resolving the **Maratos effect** on curved manifolds.
- **$\ell_1$-Elastic Feasibility Restoration**: Automatically enters an always-feasible strictly convex $\ell_1$-elastic restoration QP whenever linearized constraints are locally inconsistent or singular.
- **Canonical Benchmark Suite**: Includes builders for Hock–Schittkowski `HS71`, `HS77`, `HS100`, curved-manifold Rosenbrock on $x_1^2 + x_2^2 = 2$, and variational discrete hanging-chain catenary with obstacle contact.

### `v0.1.0` — Han–Powell $\ell_1$-Merit SQP (`Optimize`, `OptimizeOracle`)
- **Active-Set Convex QP + Han–Powell $\ell_1$ Merit Line Search**: Solves built-in and custom `ConstrainedOracle` NLPs with full KKT stationarity, primal/dual feasibility, complementary slackness, and active-Jacobian `LICQ` verification.
