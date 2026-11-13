# Sovereign Seismic Tomography & Fast Marching Eikonal Wavefront Lab (Flagship #82)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `github.com/ericsonweah/rawgo/primitives/eikonal` — Sethian's `O(N log N)` Fast Marching Method solving the nonlinear Eikonal equation `|∇T(x,y)| F(x,y) = 1` via upwind Godunov quadratic viscosity updates, causality monotonicity checks, and Fermat minimum-time geodesic ray backtracking.
2. `github.com/ericsonweah/rawgo/primitives/spatial` — `SolveSpatialEikonalFastMarching2D` spatial wavefront propagation bridge.
3. `github.com/ericsonweah/rawgo/primitives/waveeq` — Full-waveform 2D hyperbolic wave equation (`u_tt = c^2 ∇^2 u`) leapfrog FDTD solver with Mur absorbing boundaries.
4. `github.com/ericsonweah/rawgo/primitives/delaunay` — Bowyer-Watson 2D Delaunay triangulation for surface seismometer array geometry.
5. `github.com/ericsonweah/rawgo/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing (`/healthz`, `/api/eikonal-wavefront/audit`, `/`).
7. `github.com/ericsonweah/rawgo/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
