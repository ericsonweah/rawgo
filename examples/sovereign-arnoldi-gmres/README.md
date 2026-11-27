# Sovereign Non-Symmetric Convection-Diffusion & Hydrodynamic Stability Krylov Studio (`sovereign-arnoldi-gmres` — Flagship #108)

Flagship **#108** unites **7 standalone RawGo primitives** (`arnoldi`, `solver`, `lanczos`, `chebyshev`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Walter Arnoldi Hessenberg Reduction & Saad-Schultz GMRES(m) (`primitives/arnoldi`)**: Two-pass DGKS Krylov orthonormalization $A V_m = V_m H_m + h_{m+1,m} v_{m+1} e_m^\top$, progressive Givens plane-rotation least squares, and Wilkinson-shifted Real-Schur complex Ritz eigenvalues.
2. **Solver Companion GMRES Bridge (`primitives/solver`)**: Verifies restarted non-symmetric GMRES convergence and Givens residual parity.
3. **Symmetric Lanczos Sturm Slicing (`primitives/lanczos`)**: Contrasts non-symmetric Arnoldi against symmetric 3-term tridiagonal projection.
4. **Chebyshev-Gauss-Lobatto Collocation (`primitives/chebyshev`)**: Resolves smooth boundary-value profiles with exponential modal decay.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+A` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
