# github.com/ericsonweah/rawgo/primitives/symplectic

Zero-dependency standalone Go primitive implementing **Symplectic Geometric Integrators** for canonical Hamiltonian systems $\dot{q} = +\nabla_p H(q,p)$, $\dot{p} = -\nabla_q H(q,p)$.

## Capabilities
- **Structure-Preserving Schemes (`Integrate`, `IntegrateHamiltonian`)**:
  - `"stormer_verlet"`: 2nd-order symmetric Velocity Störmer-Verlet.
  - `"yoshida4"`: Haruo Yoshida's 4th-order 3-substep symmetric composition ($w_1 = (2 - 2^{1/3})^{-1}$, $w_0 = 1 - 2w_1$).
  - `"yoshida6"`: Haruo Yoshida's 6th-order 7-substep Solution A symmetric composition (`[w3, w2, w1, w0, w1, w2, w3]`).
  - `"implicit_midpoint"`: Gauss-Legendre 2nd-order implicit symplectic Runge-Kutta solver for general non-separable Hamiltonians.
- **Geometric Invariant Verifiers**: Certifies Baker-Campbell-Hausdorff algebraic order conditions, Poincaré symplecticity $\|J^\top \Omega J - \Omega\|_F$, Liouville phase-space volume $|\det(J) - 1|$, symmetric time-reversibility $\Phi_{-h}(\Phi_h(z_0)) = z_0$, and shadow-Hamiltonian bounded energy conservation.
