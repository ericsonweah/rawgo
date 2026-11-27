# Sovereign Autonomous Drone & Maritime Fleet Logistics Planner (`sovereign-christofides-routing`)

Flagship #71 in the RawGo sovereign ecosystem. Unites 7 standalone zero-dependency RawGo primitives to compute guaranteed $\frac{3}{2}$-approximation Metric Traveling Salesperson tours via Nicos Christofides' algorithm, refine tours via 2-Opt local search, certify optimality gaps via Held-Karp 1-Tree Lagrangian relaxation lower bounds, triangulate maritime catchment zones via Bowyer-Watson Delaunay meshes, and dispatch feeder vessels via minimum-cost maximum flow:

1. **`primitives/christofides`** — Christofides $\frac{3}{2}$-Approximation Metric TSP Solver (`SolveMetricTSP`) combining Prim's MST, exact Minimum-Weight Perfect Matching on odd-degree vertices, Hierholzer's Eulerian circuit shortcutting, 2-Opt local refinement, and Held-Karp 1-Tree subgradient lower bounds (`ThreeHalvesBoundVerified`).
2. **`primitives/geo`** — Geospatial Waypoint Christofides Tour Bridge (`OptimizeWaypointTourChristofides`).
3. **`primitives/delaunay`** — Bowyer-Watson Delaunay Triangulation & Dual Voronoi Diagram (`TriangulateBowyerWatson`).
4. **`primitives/mincostflow`** — Successive Shortest-Path Minimum-Cost Maximum Flow (`SolveMinCostMaxFlow`) with Johnson potentials and complementary slackness verification.
5. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/christofides-routing/audit`, `/`).
7. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
