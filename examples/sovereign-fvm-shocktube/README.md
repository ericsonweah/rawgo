# Sovereign Compressible Gas-Dynamics & Arterial Hemodynamics Shock-Capturing Lab (`examples/sovereign-fvm-shocktube`)

**Sovereign Flagship Application #70** — Unites 7 standalone RawGo primitives with zero third-party dependencies:

1. `primitives/fvm` — 1D MUSCL-TVD Finite-Volume hyperbolic conservation law solver with Godunov/Rusanov numerical fluxes, Minmod slope limiting, and SSP-RK2 time integration.
2. `primitives/sim` — `SimulateTrafficShockwaveFVM1D` traffic and arterial shockwave conservation bridge.
3. `primitives/lbm` — 2D D2Q9 Lattice Boltzmann mesoscopic fluid solver with BGK collision and bounce-back boundaries.
4. `primitives/waveeq` — 2D second-order hyperbolic acoustic pressure-wave FDTD solver with CFL and mechanical energy tracking.
5. `primitives/live` — Exosphere v0.8 (`LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`) + Stratosphere v0.7 (`RenderSparklineSVG`, `LiveDataGrid`).
6. `primitives/router` — Native HTTP routing for `/`, `/healthz`, and `/api/fvm-shocktube`.
7. `primitives/view` — Subresource Integrity & CSP import-map hash verification.

## Verification

```bash
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v .
```
