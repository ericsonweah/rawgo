# Sovereign Boundary Element Method (BEM) Exterior/Interior Potential & Acoustic Scattering Lab (`sovereign-bem-acoustics`)

Flagship #74 (**200 Standalone Primitives Milestone Flagship**) in the RawGo sovereign ecosystem. Unites 7 standalone zero-dependency RawGo primitives to solve 2D Laplace boundary integral equations $H \mathbf{u} = G \mathbf{q}$ via Green's fundamental solution $G(\mathbf{x},\mathbf{y}) = -\frac{1}{2\pi}\ln\|\mathbf{x}-\mathbf{y}\|$, verify Gauss net boundary flux conservation $\oint_{\partial\Omega} q\,d\Gamma = 0$, reconstruct interior harmonic potentials via Somigliana's identity, and cross-verify against 2D geometric V-Cycle multigrid and P1 Galerkin FEM:

1. **`primitives/bem`** — 2D Boundary Element Method (`SolveLaplaceBEM2D`) with analytical weakly-singular diagonal single-layer integrals, 4-point Gauss-Legendre off-diagonal quadrature, rigid-body double-layer row-sum regularization, Gauss flux conservation (`GaussFluxConserved`), and manufactured harmonic $L_2$/$L_\infty$ error verification.
2. **`primitives/spatial`** — Spatial Boundary Integral Laplace Bridge (`SolveSpatialLaplaceBEM2D`).
3. **`primitives/multigrid`** — 2D Dyadic Geometric V-Cycle Multigrid (`SolveEllipticMultigrid2D`).
4. **`primitives/fem`** — 2D P1 Linear Triangular Galerkin Finite Element Method (`SolveEllipticP12D`).
5. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/bem-acoustics/audit`, `/`).
7. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
