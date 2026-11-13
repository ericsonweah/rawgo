# Sovereign Georgy Voronoi, Stuart Lloyd CVT & Robin Sibson C^1 Studio (`sovereign-voronoi-cvt`)

Sovereign Flagship Application **#111**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/voronoi` — Bounded 2D Sutherland-Hodgman half-plane Voronoi tessellation, exact Green's-theorem polygon moments & Gersho quantization energy, Stuart Lloyd Centroidal Voronoi Tessellation (CVT) monotonic energy descent, Bowyer-Watson Delaunay dual circumcenter equidistance, and Robin Sibson $C^1$ natural-neighbor stolen-area interpolation.
2. `github.com/ericsonweah/rawgo/primitives/delaunay` — Exact companion `ComputeCentroidalVoronoiTessellation` cross-primitive verification bridge.
3. `github.com/ericsonweah/rawgo/primitives/eikonal` — Sethian $O(N \log N)$ Fast Marching multi-seed viscosity distance wavefront propagation.
4. `github.com/ericsonweah/rawgo/primitives/fem` — 2D Kronecker-sum tensor-product Chebyshev-Gauss-Lobatto spectral Helmholtz solver.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/voronoi-cvt`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
