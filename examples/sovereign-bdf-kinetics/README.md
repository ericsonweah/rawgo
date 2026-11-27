# Sovereign Stiff Chemical-Kinetics & Atmospheric Photochemistry Reactor Lab (`sovereign-bdf-kinetics` — Flagship #110 Milestone)

Flagship **#110** (**110 Sovereign Flagship Applications Milestone**) unites **7 standalone RawGo primitives** (`bdf`, `ode`, `rk45`, `symplectic`, `live`, `router`, `view`) with zero third-party dependencies:

1. **C. William Gear Variable-Step Stiff BDF1..BDF5 & Dahlquist Wedge Audit (`primitives/bdf`)**: Integrates H. H. Robertson's (1966) autocatalytic chemical kinetics ($k = 0.04, 3 \times 10^7, 10^4$) across 9+ decades of step size using exact Lagrange-differentiated variable-step implicit BDF formulas, modified Newton-LU iteration, and Dahlquist $A(\alpha)$-stability boundary-locus verification.
2. **ODE Companion Gear-BDF Bridge (`primitives/ode`)**: Independently verifies high-order adaptive stiff integration and exact stoichiometric mass conservation $y_1 + y_2 + y_3 = 1$.
3. **Dormand-Prince DOPRI5(4) FSAL + Quartic Dense Output (`primitives/rk45`)**: Contrasts explicit non-stiff adaptive integration.
4. **Haruo Yoshida 6th-Order Symplectic Integrator (`primitives/symplectic`)**: Preserves canonical phase-space volume on conservative Hamiltonian dynamics.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+F` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
