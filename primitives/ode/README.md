# `primitives/ode` — Zero-Dependency Differential Equations, Symplectic Störmer-Verlet, Adaptive Runge-Kutta (`RK45` Dormand-Prince) & Stiff Backward-Euler Solver

`github.com/ericsonweah/rawgo/primitives/ode` provides a 100% zero-dependency numerical ordinary differential equation (ODE) and Hamiltonian phase-space integration suite:

- **Explicit Classical 4th-Order Runge-Kutta (`IntegrateRK4`)**: Fixed-step $O(h^4)$ multi-dimensional trajectory integrator.
- **Adaptive Dormand-Prince 5(4) (`IntegrateDormandPrinceRK45`)**: 7-stage FSAL embedded 5th/4th-order Runge-Kutta integrator with local truncation error estimation and adaptive step-size control.
- **Symplectic Velocity-Verlet / Störmer-Verlet (`IntegrateSymplecticVerlet`)**: Second-order geometric symplectic integrator for separable Hamiltonian systems $H(q, p) = \frac{1}{2} \sum p_i^2 / m_i + V(q)$ with bounded energy drift over long time horizons.
- **Implicit Stiff Backward-Euler (`IntegrateBackwardEuler`)**: Unconditionally $L$-stable implicit integrator solving $y_{n+1} - y_n - h f(t_{n+1}, y_{n+1}) = 0$ via finite-difference Jacobian + Newton-Raphson + partial-pivoting Gaussian elimination.
