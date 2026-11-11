# Sovereign Large-Scale Scientific Inverse Problem & Nonconvex Parameter Estimation Platform (`sovereign-lbfgs-quasi` — Flagship #100 Centennial Milestone)

Flagship **#100** (**100 Sovereign Flagship Applications Centennial Milestone**) unites **7 standalone RawGo primitives** (`lbfgs`, `opt`, `frankwolfe`, `nystrom`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Nocedal-Liu Two-Loop L-BFGS & Byrd-Lu-Nocedal-Zhu Box-Constrained L-BFGS-B (`primitives/lbfgs`)**: Solves both unconstrained 6D Chained Rosenbrock optimization via Nocedal's $O(mn)$ two-loop recursion + Moré-Thuente cubic Strong Wolfe zoom line search and 4D box-constrained L-BFGS-B via generalized Cauchy-point active-face identification.
2. **Numerical Optimization Companion Bridge (`primitives/opt`)**: Independently verifies Chained Rosenbrock L-BFGS convergence and gradient stationarity.
3. **Away-Step Frank-Wolfe Projection-Free Simplex Solver (`primitives/frankwolfe`)**: Solves sparse portfolio quadratic optimization on the probability simplex with certified Jaggi surrogate duality gaps.
4. **Nyström Low-Rank Kernel Ridge Surrogate (`primitives/nystrom`)**: Fits an RBF Kernel Ridge Regression response surface with ridge leverage scores and exact Hat-Matrix LOOCV shortcut verification.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Renders accessible split panes, SVG heatmaps, `Alt+L` keyboard shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
