# Sovereign Flagship #98 — Haruo Yoshida 6th-Order Symplectic & Hamiltonian Geometric Mechanics Lab

`examples/sovereign-symplectic-hamiltonian` unites **7 standalone RawGo primitives** (`symplectic`, `ode`, `rk45`, `kalmansmooth`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/symplectic`**: Haruo Yoshida's 4th/6th-order Baker-Campbell-Hausdorff symmetric composition integrators, Poincaré symplecticity matrix check ($\|J^\top \Omega J - \Omega\|_F < 10^{-9}$), Liouville phase-space volume preservation ($\det(J) = 1$), time reversibility, and bounded shadow-Hamiltonian energy conservation.
2. **`primitives/ode`**: Companion separable Hamiltonian Yoshida integrator (`IntegrateHamiltonianYoshida`).
3. **`primitives/rk45`**: Dormand-Prince `DOPRI5(4)` adaptive two-body Kepler cross-check.
4. **`primitives/kalmansmooth`**: Rauch-Tung-Striebel (`RTS`) astrometric orbit determination smoother.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, WCAG A11y audit, and CSP SHA-256 import-map hash.

## Isolated Verification

```sh
cd examples/sovereign-symplectic-hamiltonian
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
