# Sovereign Large-Scale Kernel Machine Learning & Nyström Spectral Approximation Studio (`sovereign-nystrom-kernel`)

Flagship #72 in the RawGo sovereign ecosystem. Unites 6 standalone zero-dependency RawGo primitives to perform low-rank Nyström spectral kernel approximation $\tilde{K} = C W^\dagger C^\top$, compute statistical ridge leverage scores $\ell_i(\lambda)$ and effective dimension $d_{\text{eff}}(\lambda)$, verify the analytical Hat-Matrix Leave-One-Out Cross-Validation (LOOCV) shortcut identity, rerank hybrid search documents, and tune kernel hyperparameters via Gaussian Process Bayesian Optimization:

1. **`primitives/nystrom`** — Nyström Low-Rank Kernel Approximation & Kernel Ridge Regression (`FitNystromKRR`) over Gaussian RBF, Matérn-3/2, and Polynomial kernels with Jacobi spectral pseudoinversion $W^{-1/2}$, statistical ridge leverage scores (`LeverageSumMatchesEffDim`), and exact Hat-Matrix LOOCV identity (`LOOCVShortcutIdentityVerified`).
2. **`primitives/search`** — Hybrid Search Nyström KRR Document Reranking Bridge (`RerankDocumentsNystromKRR`).
3. **`primitives/gp`** — Matérn-5/2 Cholesky Gaussian Process Surrogate & Bayesian Optimization (`RecommendNextPointBayesOpt`).
4. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
5. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/nystrom-kernel/audit`, `/`).
6. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
