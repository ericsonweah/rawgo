# Sovereign 2D P1 Galerkin Finite Element Method (FEM), Coupled LBM Aerothermal & Delaunay Mesh Lab (`examples/sovereign-fem-multiphysics`)

Flagship #51 in the RawGo Sovereign Application Ecosystem. Unites **7 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/fem`**: 2D Courant P1 Galerkin Finite Element solver (`SolveEllipticP12D`) for elliptic Poisson/Helmholtz PDEs ($-\alpha \Delta u + \kappa u = f$) on triangular meshes with 3-midpoint degree-2 quadrature, energy norm $\|u\|_E = \sqrt{u^T K u}$, and exact manufactured eigenmode $u^*(x,y) = \sin(\pi x)\sin(\pi y)$ $L_2$/$L_\infty$ error verification.
2. **`primitives/spatial`**: Spatial steady-state heat conduction / Poisson potential P1 FEM bridge (`SolveSpatialThermalPoissonFEM2D`).
3. **`primitives/lbm`**: D2Q9 Bhatnagar-Gross-Krook Lattice Boltzmann convective cooling channel fluid solver (`SimulateD2Q9`).
4. **`primitives/delaunay`**: Bowyer-Watson empty-circumcircle Delaunay triangulation and dual Voronoi mesh over die thermal sensor pads (`TriangulateBowyerWatson`).
5. **`primitives/live`**: Stratosphere v0.7 Zero-JS SVG Reactive Sparkline (`RenderSparklineSVG`), Server-Driven DataGrid (`NewLiveDataGrid`, `RenderTableHTML`), and Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`).
6. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/fem-multiphysics/report`, `/`).
7. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
