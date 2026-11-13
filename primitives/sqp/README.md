# github.com/ericsonweah/rawgo/primitives/sqp

Zero-dependency Sequential Quadratic Programming (`SQP`) nonlinear equality and inequality constrained optimizer featuring a Schur-Complement Primal Active-Set Convex QP subproblem solver, Powell (1978) Damped-BFGS Lagrangian Hessian updates, Han-Powell Exact $\ell_1$ Merit Line-Search with Maratos Second-Order Correction (`SOC`), and Nonlinear KKT + `LICQ` Verification.

## Capabilities

- **Nonlinear Equality & Inequality Constrained Optimization**: Solves $\min_x f(x)$ s.t. $c_{\text{eq}}(x) = 0, c_{\text{ineq}}(x) \le 0$, and box bounds $l \le x \le u$ from feasible or infeasible starting points.
- **Active-Set Convex QP + Powell Elastic Relaxation**: Solves linearized quadratic subproblems via exact Cholesky/LU Schur-complement KKT updates with automatic Powell constraint relaxation when linearized constraints are locally inconsistent.
- **Powell Damped-BFGS & Maratos SOC**: Guarantees strictly positive-definite quasi-Newton Hessian matrices $B_{t+1} \succ 0$ on nonconvex Lagrangians ($s^\top r \ge 0.2 s^\top B s$) and prevents step rejection on curved manifolds via minimum-$B$-norm second-order constraint corrections.
- **KKT & LICQ Certificates**: Audits stationarity $\|\nabla_x \mathcal{L}(x^\star, \lambda^\star, \mu^\star)\|_\infty$, primal feasibility, dual non-negativity, complementary slackness, and Linear Independence Constraint Qualification (`LICQ`).
