# Sovereign Flagship #92 — Candes-Ma Robust PCA via Principal Component Pursuit (IALM + SVT) Engine

`examples/sovereign-rpca-pursuit` unites **7 standalone RawGo primitives** (`rpca`, `tensor`, `admm`, `dmd`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/rpca`**: Emmanuel Candes & Yi Ma's Principal Component Pursuit ($\min \|L\|_* + \lambda \|S\|_1 \text{ s.t. } M = L + S$) via Lin-Chen-Ma adaptive IALM, one-sided Jacobi Singular Value Thresholding (`SVT`), and KKT subdifferential + strong convex duality verification.
2. **`primitives/tensor`**: Companion tensor RPCA unmixing bridge (`DecomposeTensorRPCA`).
3. **`primitives/admm`**: Rudin-Osher-Fatemi 1D Total-Variation ADMM denoising on sparse foreground scanlines.
4. **`primitives/dmd`**: Exact Koopman Dynamic Mode Decomposition extracting coherent background oscillation frequencies.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Exosphere v0.8 Undo/Redo history, Stratosphere v0.7 `LiveDataGrid` & SVG Sparkline, WCAG A11y audit, CSP SHA-256 import-map hash, and zero-allocation HTTP routing.

## Isolated Verification

```sh
cd examples/sovereign-rpca-pursuit
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
