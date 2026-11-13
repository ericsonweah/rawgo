# `github.com/ericsonweah/rawgo/primitives/voronoi`

Standalone, zero-dependency Bounded Voronoi Tessellation, **Stuart Lloyd Centroidal Voronoi Tessellation (`CVT`)** Gersho quantization energy minimizer, and **Robin Sibson $C^1$ Natural-Neighbor** stolen-area coordinate engine.

## Capabilities

- **`ComputeDiagram` & `Tessellate`**: Exact perpendicular-bisector half-plane polygon decomposition on $[x_{\min}, x_{\max}] \times [y_{\min}, y_{\max}]$ with exact Green's-theorem area, centroid, and second-moment Gersho distortion energy $E(\mathbf{S}) = \sum_i \int_{V_i} \|\mathbf{x} - \mathbf{s}_i\|^2\,d\mathbf{x}$, Stuart Lloyd fixed-point CVT relaxation, and Delaunay circumcenter equidistance verification.
- **`ComputeSibsonCoordinates`**: Stolen-area natural-neighbor coordinates $\lambda_i(\mathbf{q}) = \text{Area}(V_{\mathbf{q}} \cap V_i) / \text{Area}(V_{\mathbf{q}})$ satisfying exact partition of unity and linear reproduction $\sum_i \lambda_i(\mathbf{q}) \mathbf{s}_i = \mathbf{q}$.
