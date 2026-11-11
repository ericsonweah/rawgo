# Sovereign Tokamak Electrostatic Potential & Semiconductor Poisson-Boltzmann Multigrid Solver (`sovereign-multigrid-plasma`)

Flagship #65 in the RawGo sovereign ecosystem. Unites 7 standalone zero-dependency RawGo primitives to solve 2D electrostatic Poisson and Debye-screened tokamak plasma / semiconductor equations in $O(N)$ work via dyadic V-Cycle and W-Cycle geometric multigrid, cross-verify against 2D P1 Galerkin FEM, and simulate 2D magnetosonic Alfvén waves with Mur absorbing boundaries:

1. **`primitives/multigrid`** — 2D Dyadic Geometric Multigrid (`SolveEllipticMultigrid2D`) with V-Cycle and W-Cycle recursion, Red-Black Gauss-Seidel (RBGS) smoothing, 9-point full-weighting restriction, bilinear prolongation, Debye-Hückel screening parameter $\kappa$, and manufactured eigenmode $L_2$/$L_\infty$ error verification.
2. **`primitives/tensor`** — Tensor-Grid 2D Poisson V-Cycle Multigrid Bridge (`SolveTensorPoissonMultigridVCycle`).
3. **`primitives/fem`** — 2D P1 Linear Triangular Galerkin Finite Element Method (`SolveEllipticP12D`) cross-verifying the elliptic boundary-value problem.
4. **`primitives/waveeq`** — 2D Hyperbolic Leapfrog FDTD Wave Solver (`SimulateHyperbolicWaveFDTD`) with Mur first-order absorbing boundary conditions.
5. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/multigrid-plasma/audit`, `/`).
7. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
