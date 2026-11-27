# Sovereign Quantum Hamiltonian Eigenstate & Large-Scale Krylov Subspace Studio (`sovereign-lanczos-krylov` — Flagship #104)

Flagship **#104** unites **7 standalone RawGo primitives** (`lanczos`, `spectral`, `dmd`, `rpca`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Cornelius Lanczos Symmetric Tridiagonalization & Golub-Kahan-Lanczos SVD (`primitives/lanczos`)**: Two-pass Paige/DGKS Krylov reorthogonalization, Sylvester inertia Sturm-sequence eigenvalue slicing, Paige boundary residual identity $\|A y_i - \theta_i y_i\|_2 = |\beta_k s_{k,i}|$, and rectangular bidiagonal singular triplets.
2. **Spectral Companion Ritz Bridge (`primitives/spectral`)**: Cross-verifies extremal Ritz eigenvalues and Sturm interval counts.
3. **Exact Koopman DMD (`primitives/dmd`)**: SVD-projected spatiotemporal dynamical mode extraction.
4. **Candès-Ma Principal Component Pursuit (`primitives/rpca`)**: Low-rank plus sparse outlier subspace unmixing with strong-duality certification.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+K` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
