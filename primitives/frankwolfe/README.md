# github.com/ericsonweah/rawgo/primitives/frankwolfe

Zero-dependency standalone Go primitive implementing Marguerite Frank & Philip Wolfe's **Conditional Gradient (`Frank-Wolfe`)** and **Away-Step Frank-Wolfe (`AFW`)** projection-free convex optimizers with Martin Jaggi's duality-gap optimality certificates.

## Capabilities
- **Projection-Free Linear Minimization Oracles (`LMO`)**:
  - `"simplex"`: Scaled probability simplex $\Delta_\tau = \{x \ge 0 : \mathbf{1}^\top x = \tau\}$ in $O(n)$ time without sorting.
  - `"l1_ball"`: Cross-polytope $\ell_1$-ball $\mathcal{B}_1(\tau) = \{\|x\|_1 \le \tau\}$ over signed canonical atoms $\{\pm \tau e_i\}$ with Away-Step drop steps for linear convergence on sparse faces.
  - `"trace_ball"` (`"nuclear_ball"`): Schatten-1 nuclear-norm ball $\mathcal{B}_*(\tau) = \{\|X\|_* \le \tau\}$ via rank-1 top singular vector atoms $-\tau u_1 v_1^\top$ for low-rank matrix completion and sensing.
- **Jaggi Duality-Gap Verifier**: Certifies $B_T = \max_{t \le T}(f(x_t) - g(x_t)) \le f(x^*) \le f(x_T)$ directly from LMO evaluations.
