# Sovereign Meshfree Smoothed Particle Hydrodynamics (SPH) & Multi-Continuum Fluid Lab (Flagship #78)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `github.com/ericsonweah/rawgo/primitives/sph` — Monaghan 2D cubic B-spline kernel Smoothed Particle Hydrodynamics (`W(r,h)`), Tait weakly-compressible equation of state (`gamma = 7`), Monaghan artificial shock viscosity, symplectic Kick-Drift-Kick leapfrog integration, and Newton's 3rd Law pairwise force antisymmetry verification.
2. `github.com/ericsonweah/rawgo/primitives/sim` — `SimulateDamBreakSPH2D` 2D free-surface dam-break Lagrangian fluid column bridge.
3. `github.com/ericsonweah/rawgo/primitives/fvm` — Godunov exact Riemann + MUSCL-Minmod TVD finite-volume conservation solver.
4. `github.com/ericsonweah/rawgo/primitives/lbm` — Mesoscopic 2D `D2Q9` BGK Lattice Boltzmann channel flow cross-solver.
5. `github.com/ericsonweah/rawgo/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing (`/healthz`, `/api/sph-hydrodynamics/audit`, `/`).
7. `github.com/ericsonweah/rawgo/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
