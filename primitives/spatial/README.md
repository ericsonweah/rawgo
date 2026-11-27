# `primitives/spatial` — Zero-Dependency Hilbert R-Tree Spatial Index, $k$-NN Search, Sutherland-Hodgman Polygon Clipping & Ear-Clipping Triangulation Engine

`primitives/spatial` provides a 100% pure-Go, zero-dependency spatial indexing and computational geometry engine featuring 2D Hilbert space-filling curves, dynamic & Hilbert-packed R-Trees with $k$-Nearest-Neighbor (`NearestNeighbors`) and bounding-box range queries (`SearchIntersect`), Andrew's Monotone-Chain `ConvexHull`, Sutherland-Hodgman polygon clipping (`ClipPolygonSutherlandHodgman`), and Ear-Clipping polygon triangulation (`TriangulateEarClipping`).

## Highlights

- **Hilbert Curve & R-Tree (`XYToHilbertIndex`, `RTree`)**: Supports both dynamic Guttman quadratic-split insertion and Hilbert-curve bulk packing with exact range intersection and $k$-NN queries.
- **Sutherland-Hodgman Polygon Clipping**: Clips arbitrary polygons against axis-aligned bounding viewports.
- **Monotone-Chain Convex Hull & Ear-Clipping Triangulation**: Computes $O(n \log n)$ convex hulls and decomposes simple polygons into $V-2$ area-preserving triangles.
