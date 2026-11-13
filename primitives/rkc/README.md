# github.com/ericsonweah/rawgo/primitives/rkc

Zero-dependency Sommeijer, Shampine & Verwer (1998) `RKC2` Damped Chebyshev Explicit Stabilized Runge-Kutta Integrator for high-dimensional mildly-to-moderately stiff parabolic reaction-diffusion PDEs $y'(t) = f(t, y)$.

## Capabilities

- **Quadratic $O(s^2)$ Real-Axis Stability Extension**: Uses damped shifted Chebyshev polynomials $R_j(z) = a_j + b_j T_j(w_0 + w_1 z)$ ($\epsilon = 2/13$) via a 3-term recurrence requiring only $O(n)$ vector storage, **0 Jacobian matrices**, and **0 linear system solves**, extending real-axis stability to $\beta(s) \approx \frac{2}{3}(s^2 - 1)(1 - \frac{2}{15}\epsilon)$.
- **Exact Stage-Order-2 Nonlinear Accuracy**: Verifies $R_j(0) = 1, R_j'(0) = c_j, R_j''(0) = c_j^2$ for all stages $j = 2, \dots, s$ ($c_s = 1$) and interior damping $|R_s(z)| \le 1$ across $[-\beta(s), 0]$.
- **Jacobian-Free Power-Method Spectral Radius & Dynamic Stage Adaptation**: Estimates $\rho(\partial f/\partial y)$ matrix-free and selects the minimal stage count $s \ge 2$ satisfying $h \rho \le \beta(s)$ at every adaptive FSAL step.
