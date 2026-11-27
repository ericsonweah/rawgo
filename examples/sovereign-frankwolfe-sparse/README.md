# Sovereign Flagship #96 — Away-Step Frank-Wolfe Projection-Free Conditional Gradient Studio

`examples/sovereign-frankwolfe-sparse` unites **7 standalone RawGo primitives** (`frankwolfe`, `opt`, `admm`, `rpca`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/frankwolfe`**: Marguerite Frank & Philip Wolfe conditional-gradient and Guélat-Marcotte Away-Step Frank-Wolfe optimization over probability-simplex, $\ell_1$-ball, and nuclear-norm trace-ball linear minimization oracles (`LMO`s) with drop steps and Jaggi surrogate duality-gap certificates.
2. **`primitives/opt`**: Companion conditional-gradient solver bridge (`SolveFrankWolfeConditionalGradient`).
3. **`primitives/admm`**: Boyd ADMM sparse Lasso $\ell_1$ factor cross-verification.
4. **`primitives/rpca`**: Candes-Ma Principal Component Pursuit cleansing gross return-matrix outliers.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, WCAG A11y audit, and CSP SHA-256 import-map hash.

## Isolated Verification

```sh
cd examples/sovereign-frankwolfe-sparse
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
