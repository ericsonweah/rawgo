# Sovereign Flagship #94 — Dormand-Prince DOPRI5(4) FSAL, Quartic Dense Output & Orbit Determination Lab

`examples/sovereign-rk45-astrodynamics` unites **7 standalone RawGo primitives** (`rk45`, `ode`, `kalmansmooth`, `eikonal`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/rk45`**: Dormand-Prince `DOPRI5(4)` adaptive 7-stage embedded Runge-Kutta integrator with true First-Same-As-Last (`FSAL`) derivative reuse, Gustafsson PI step-size control, Hairer-Wanner $C^1$-continuous 4th-order quartic dense output, and Butcher order-5 verification.
2. **`primitives/ode`**: Companion DOPRI5 FSAL + dense output trajectory bridge (`IntegrateDOPRI5FSALDense`).
3. **`primitives/kalmansmooth`**: Rauch-Tung-Striebel (`RTS`) fixed-interval forward-backward Kalman smoothing over noisy DSN range telemetry.
4. **`primitives/eikonal`**: Sethian's $O(N \log N)$ Fast Marching Eikonal wavefront solver computing refractive radio arrival times and Snell geodesics.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Exosphere v0.8 Undo/Redo history, Stratosphere v0.7 `LiveDataGrid` & SVG Sparkline, WCAG A11y audit, CSP SHA-256 import-map hash, and zero-allocation HTTP routing.

## Isolated Verification

```sh
cd examples/sovereign-rk45-astrodynamics
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
