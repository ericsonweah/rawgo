# `github.com/ericsonweah/rawgo/primitives/fvm`

Zero-dependency standalone Go (`v0.2.0`) Finite Volume Method (`FVM`) hyperbolic conservation law suite:

- **2D Compressible Euler Equations — MUSCL + Positivity Limiter + Toro `HLLC` + `SSP-RK2` (`Solve2DEulerMUSCLHLLC`, `BuildCylindricalBlastEuler2D`)**:
  - Dimensionally unsplit 2D finite-volume discretization of $(\rho, \rho u, \rho v, E)$ with `Minmod`, `Van Leer`, and `MC` TVD slope limiters, positivity-preserving half-slope bounds ($\rho > 0, p > 0$), three-wave PVRS **Toro HLLC** Riemann fluxes, exact $D_4$ transpose symmetry, and `< 1e-12` discrete mass/momentum/energy conservation.
- **2D Nonlinear Shallow-Water Equations (`SWE`) — Audusse Well-Balanced Hydrostatic `HLLC` (`Solve2DShallowWaterHLLC`, `BuildCircularDamBreakSWE2D`)**:
  - Audusse–Bouchut–Bristeau–Klein–Perthame hydrostatic reconstruction over variable bottom bathymetry $z_b(x,y)$ preserving the **Lake-at-Rest C-property** ($\eta = h + z_b \equiv \text{const}, u = v = 0 \implies \text{residual} < 10^{-14}$) and conserving water volume to `< 1e-12` on 2D circular dam-break gravity waves.
- **1D Shock-Capturing `Godunov` / `Rusanov` MUSCL-Minmod & 5th-Order `WENO5-Z` / `WENO5-JS` (`SimulateHyperbolicConservationFVM`, `SimulateHyperbolicWENO5SSPRK3`)**.
