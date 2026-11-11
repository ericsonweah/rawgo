# Sovereign Supersonic Aerothermodynamics & High-Order Shock-Capturing Conservation Lab (`sovereign-weno-hyperbolic` — Flagship #106)

Flagship **#106** unites **7 standalone RawGo primitives** (`weno`, `fvm`, `chebyshev`, `lbm`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Jiang-Shu WENO5-JS & Borges WENO5-Z + Shu-Osher SSP-RK3 (`primitives/weno`)**: 5th-order Weighted Essentially Non-Oscillatory conservative flux reconstruction with Lax-Friedrichs flux splitting, verified >5th-order smooth sine-wave convergence (`N = 20, 40, 80`), non-oscillatory Burgers shock capturing, and telescoping machine-zero discrete mass conservation.
2. **Finite-Volume Companion WENO5 Bridge (`primitives/fvm`)**: Cross-verifies cell-exact WENO5-Z + SSP-RK3 evolution and mass conservation.
3. **Chebyshev-Gauss-Lobatto Viscous Boundary Layer (`primitives/chebyshev`)**: Exponentially convergent pseudospectral collocation & Clenshaw-Curtis quadrature.
4. **D2Q9 Lattice Boltzmann Wake Channel (`primitives/lbm`)**: Mesoscopic BGK collision-streaming conservation cross-check.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+W` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
