# Sovereign Chebyshev-Gauss-Lobatto Pseudospectral PDE Collocation, Clenshaw-Curtis Quadrature & Sturm-Liouville Lab (`examples/sovereign-chebyshev-spectral`)

**Flagship #102** uniting 7 zero-third-party-dependency RawGo primitives:

1. **`primitives/chebyshev`**: Lloyd Trefethen half-angle negative-sum Chebyshev-Gauss-Lobatto (`CGL`) pseudospectral collocation (`NullspaceZeroRowSumVerified = true`) + Salzer barycentric interpolation + `DCT-I` modal decay + Clenshaw-Curtis quadrature + Sturm-Liouville spectral eigenmodes.
2. **`primitives/fem`**: Companion `SolveHelmholtzChebyshevSpectral2D` 2D Kronecker-sum tensor-product Chebyshev Helmholtz solver (`LInfError < 1e-10`).
3. **`primitives/rk45`**: Dormand-Prince `DOPRI5(4)` adaptive `FSAL` + Hairer-Wanner quartic dense time-harmonic modal evolution.
4. **`primitives/eikonal`**: Sethian $O(N \log N)$ Fast Marching Eikonal solver for high-frequency WKB wavefront travel-time asymptotics.
5. **`primitives/live`**: RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `SplitPane`, `ShortcutAttrs`) + Exosphere v0.8 + Stratosphere v0.7 + Zenith v0.4.
6. **`primitives/router`**: Zero-dependency HTTP routing (`/`, `/healthz`, `/api/chebyshev/audit`).
7. **`primitives/view`**: Deterministic SHA-256 import-map CSP integrity hashing.

## Verification

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -count=1 .
```
