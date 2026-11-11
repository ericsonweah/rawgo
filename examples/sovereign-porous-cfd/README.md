# Sovereign Porous Media CFD, Datacenter Airflow LBM & Delaunay-Voronoi Sensor Mesh (`examples/sovereign-porous-cfd`)

Flagship #47 in the RawGo Sovereign Application Ecosystem. Unites **7 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/lbm`**: D2Q9 Bhatnagar-Gross-Krook (BGK) Lattice Boltzmann porous-media Navier-Stokes fluid solver (`SimulateD2Q9`) with bounce-back obstacle boundaries, kinematic viscosity $\nu = (2\tau - 1)/6$, curl vorticity $\omega_z = \partial_x u_y - \partial_y u_x$, Darcy permeability $K = \nu \langle u_x \rangle / F_x$, and exact mass conservation verification.
2. **`primitives/sim`**: Datacenter aisle 2D LBM rack-obstacle wake vorticity and Darcy airflow permeability bridge (`SimulateDatacenterAirflowLBM2D`).
3. **`primitives/delaunay`**: 2D Bowyer-Watson empty-circumcircle Delaunay triangulation (`TriangulateBowyerWatson`), dual Voronoi diagram extraction, and Andrew's Monotone Chain convex hull over CFD sensor nodes.
4. **`primitives/geo`**: Geospatial Delaunay-Voronoi territorial sensor mesh (`BuildGeoDelaunayVoronoiMesh`) and nearest-site Voronoi cell assignment.
5. **`primitives/live`**: Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`), multiplayer cursor tracker (`NewCursorTracker`), optimistic UI directives (`OptimisticAttrs`), and Apex v0.5 multi-step wizard (`NewLiveWizard`).
6. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/porous-cfd/report`, `/`).
7. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
