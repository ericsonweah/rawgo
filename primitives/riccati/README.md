# `github.com/ericsonweah/rawgo/primitives/riccati`

Standalone, zero-dependency **Continuous-Time (`CARE`) & Discrete-Time (`DARE`) Algebraic Riccati Equation** solver and **Infinite-Horizon Linear-Quadratic Regulator (`LQR`)** engine.

## Capabilities

- **Continuous `CARE` (`mode: "continuous"`)**: Roberts Frobenius-scaled $2n \times 2n$ Hamiltonian Matrix Sign-Function iteration + Kleinman Newton-Lyapunov quadratic polish, certifying Hurwitz closed-loop stability $A - BK$ and Bellman integral cost $\mathbf{x}_0^\top X \mathbf{x}_0$.
- **Discrete `DARE` (`mode: "discrete"`)**: Structure-Preserving Symplectic Doubling Algorithm (`SDA`, handling singular $\det(A)=0$ dynamics without $A^{-1}$) + Hewer Stein-Lyapunov polish, certifying Schur stability $\rho(A - B K_d) < 1$ and exact Bellman rollout identity.
