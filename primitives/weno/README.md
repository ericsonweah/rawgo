# `github.com/ericsonweah/rawgo/primitives/weno` (`v0.2.0`)

Zero-third-party-dependency standalone **5th-Order Weighted Essentially Non-Oscillatory (`WENO5-Z` & `WENO5-JS`) Hyperbolic Conservation-Law & Compressible 1D Euler (`HLLC` + `SSP-RK3`) Solver** primitive.

## Highlights (`v0.2.0`)

- **5th-Order Borges–Carmona–Costa–Don `WENO-Z` Reconstruction (`ReconstructWENOZ5`)**:
  - Global smoothness indicator $\tau_5 = |\beta_0 - \beta_2|$ with nonlinear weights $\alpha_k = d_k (1 + (\tau_5 / (\beta_k + \varepsilon))^2)$, retaining strictly lower numerical dissipation near smooth extrema/critical points than classic Jiang–Shu `WENO-JS` (`ReconstructWENOJS5`) while achieving $O(\Delta x^5)$ convergence.
- **Compressible 1D Euler Conservation Laws with Toro `HLLC` & `SSP-RK3` (`EulerState`, `HLLCEulerFlux`, `SolveEuler1DWENOZ`, `ExactSodRiemannSolution`)**:
  - Characteristic-wise (Roe-averaged left/right eigenvectors) and component-wise 5th-order `WENO-Z` reconstruction with strict density/pressure positivity preservation.
  - Toro's three-wave (`S_L, S_*, S_R`) `HLLC` Riemann solver preserving stationary contact discontinuities to machine precision, paired with CFL-adaptive 3rd-order TVD Shu–Osher `SSP-RK3` time stepping.
  - Analytical Newton–Raphson exact 1D Euler & Sod shock-tube Riemann solver (`ExactEulerRiemann1D`, `ExactSodRiemannSolution`) certifying `< 2%` L1 error across rarefaction, contact discontinuity, and shock wave and `< 1e-12` interior mass, momentum, and energy conservation.
- **Scalar Conservation Laws (`Simulate`, `RunWENO5ConvergenceAndShockBenchmark`)**:
  - Supports linear advection, inviscid Burgers, and non-convex Buckley–Leverett equations with Lax–Friedrichs flux splitting and periodic/outflow boundaries.
