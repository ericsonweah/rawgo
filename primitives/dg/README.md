# `github.com/ericsonweah/rawgo/primitives/dg` (`v0.2.0`)

Zero-third-party-dependency **Hesthaven–Warburton & Cockburn–Shu High-Order Nodal Discontinuous Galerkin (`DG-FEM`)** & **Shock-Capturing Hyperbolic Conservation Laws** for Go `1.27` standard library only:

- **Hesthaven–Warburton 1D Nodal Reference Element (`NodalReferenceElement1D`, $P \in [1, 6]$)**:
  - Exact Legendre–Gauss–Lobatto (`LGL`) quadrature nodes $\xi_0 = -1 < \dots < \xi_P = +1$ and weights $w_i$ (exact for polynomials of degree $\le 2P - 1$).
  - Orthonormal Legendre Vandermonde matrix $\mathcal{V}_{ij} = \tilde{P}_j(\xi_i)$, inverse $\mathcal{V}^{-1}$, exact nodal differentiation matrix $\mathcal{D}_r = \mathcal{V}_r \mathcal{V}^{-1}$, exact polynomial mass/inverse-mass matrices $\mathcal{M}^{-1} = \mathcal{V}\mathcal{V}^T$, and boundary `LIFT` surface-integral operator.
- **Riemann Numerical Fluxes, Cockburn–Shu `TVB` Limiting & Zero-Allocation `SSPRK3` Stepper**:
  - Scalar & system `Rusanov` (Local Lax–Friedrichs) and Toro's positivity-preserving two-wave + contact `HLLC` Riemann solver (`HLLCShallowWaterFlux`).
  - Shu–Osher 3-stage 3rd-order Strong-Stability-Preserving Runge–Kutta (`SSPRK3`) paired with modal/characteristic-wise Cockburn–Shu Total-Variation-Bounded (`TVB` parameter $M \ge 0$) minmod slope limiting and Zhang–Shu (2010) positivity-preserving scaling (`0 B/op`, `0 allocs/op` per step via `ShallowWaterDGStepper.StepSSPRK3`).
- **Canonical Hyperbolic Systems & Financial Liquidity-Wave Solver**:
  - `VerifyNodalDGSpectralOrder`: Proves $(P+1)$-th order spectral convergence ($\ge 3.8$ for $P=3$, $\ge 4.7$ for $P=4$) while preserving smooth extrema under `TVB` limiting ($M > 0$).
  - `VerifyBurgersShockFormationDG`: Pre-breaking smooth characteristic accuracy and post-breaking non-oscillatory N-wave shock capture for inviscid Burgers.
  - `SolveShallowWaterDGHLLC` & `SimulateLiquidityShockWaveDG`: Solves the coupled 1D Shallow-Water / Limit-Order-Book Liquidity Dam-Break conservation system $\partial_t [h, hu]^T + \partial_x [hu, hu^2 + \frac{1}{2}gh^2]^T = 0$, certifying nodal positivity ($h(x,t) > 0$), exact discrete mass conservation ($< 10^{-12}$), and non-oscillatory rarefaction + shock capture against Stoker's exact analytical Riemann solution (`SolveExactStokerDamBreak`).
