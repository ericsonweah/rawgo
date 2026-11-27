# github.com/ericsonweah/rawgo/primitives/lbfgs

Zero-dependency standalone Go primitive implementing **Jorge Nocedal & Dong Liu's Limited-Memory BFGS (`L-BFGS`) and Box-Constrained `L-BFGS-B` Quasi-Newton Optimizers**:

- **Two-Loop Recursion (`O(m N)`)**: Maintains the $m$ most recent curvature pairs $(s_k, y_k)$ with Oren-Luenberger / Barzilai-Borwein dynamic scaling $\gamma_k = \frac{s_{k-1}^\top y_{k-1}}{y_{k-1}^\top y_{k-1}}$ and strict secant positive-definiteness ($s_k^\top y_k > 0$) verification.
- **Strong Wolfe Zoom Line Search**: Enforces both Armijo sufficient decrease ($c_1 = 10^{-4}$) and Strong Wolfe curvature ($|\nabla f(x+\alpha p)^\top p| \le c_2 |\nabla f(x)^\top p|$, $c_2 = 0.9$) via bracketing and Safeguarded Secant/Bisection `zoom`.
- **Box-Constrained `L-BFGS-B` ($l \le x \le u$)**: Piecewise-linear projected-gradient Generalized Cauchy Point (`GCP`) active-face identification, free-subspace L-BFGS acceleration, and continuous projected-gradient KKT stationarity verification $\|x - \Pi_{[l,u]}(x - \nabla f(x))\|_\infty$.
