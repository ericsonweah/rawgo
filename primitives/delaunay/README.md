# `primitives/delaunay` — Zero-Dependency Computational Geometry, 2D Delaunay Triangulation (`Bowyer-Watson`), Dual Voronoi Diagram, Convex Hull (`Monotone Chain`) & Point-in-Polygon Engine

`primitives/delaunay` provides a 100% zero-dependency 2D computational geometry and spatial mesh generation engine for RawGo:

1. **Bowyer-Watson 2D Delaunay Triangulation (`TriangulateBowyerWatson`)**:
   - Incremental Delaunay triangulation with exact circumcircle predicates (`Circumcircle`, `InCircumcircle`), polygonal star-cavity boundary extraction, super-triangle removal, and global Empty-Circumcircle invariant verification (`EmptyCircleVerified`).
2. **Dual Voronoi Diagram Extraction (`ExtractVoronoiDiagram`)**:
   - Constructs the dual Voronoi graph by connecting circumcenters of adjacent Delaunay triangles across shared interior edges and computing outward perpendicular rays for hull boundary edges.
3. **Andrew's Monotone Chain Convex Hull (`ConvexHull2D`) & Ray-Casting Point-in-Polygon (`PointInPolygon`)**:
   - Computes $O(n \log n)$ counter-clockwise convex hulls, exact Shoelace polygon area, perimeter, and Jordan curve ray-casting point inclusion.
