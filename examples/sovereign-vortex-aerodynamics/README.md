# Sovereign Wingtip Wake-Vortex Biot-Savart & Kirchhoff-Routh Aerodynamics Lab (Flagship #86)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `github.com/ericsonweah/rawgo/primitives/vortex` — 2D Lagrangian point-vortex Biot-Savart incompressible fluid solver with Rosenhead-Moore core desingularization, `RK4` integration, and exact Kelvin circulation, linear/angular fluid impulse, and Kirchhoff-Routh Hamiltonian energy conservation verification.
2. `github.com/ericsonweah/rawgo/primitives/sim` — `SimulatePointVortexDynamics2D` Lagrangian vortex dynamics bridge.
3. `github.com/ericsonweah/rawgo/primitives/sph` — Monaghan 2D cubic B-spline Smoothed Particle Hydrodynamics near-wall fluid solver.
4. `github.com/ericsonweah/rawgo/primitives/lbm` — Mesoscopic 2D `D2Q9` BGK Lattice Boltzmann wake channel cross-solver.
5. `github.com/ericsonweah/rawgo/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing (`/healthz`, `/api/vortex-aerodynamics/audit`, `/`).
7. `github.com/ericsonweah/rawgo/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
