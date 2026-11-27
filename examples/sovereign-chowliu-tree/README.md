# Sovereign C. K. Chow & C. N. Liu Mutual-Information Tree & Judea Pearl BP Studio (`sovereign-chowliu-tree`)

Sovereign Flagship Application **#113**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/chowliu` — Chow-Liu (1968) maximum-weight mutual-information spanning tree structure learning, exact $D_{\mathrm{KL}}(P \parallel P_T) = \sum_i H(X_i) - \sum_{(u,v) \in T} I(X_u; X_v) - H(X_1,\dots,X_n)$ identity verification, exhaustive Cayley $n^{n-2}$ global KL-minimality proof, and Judea Pearl's exact two-pass Sum-Product & Max-Product Belief Propagation.
2. `github.com/ericsonweah/rawgo/primitives/pgm` — Exact companion `LearnChowLiuTreeAndInfer` variable-elimination cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/sinkhorn` — Cuturi log-domain stabilized Sinkhorn-Knopp optimal transport across normalized entropy distributions.
4. `github.com/ericsonweah/rawgo/primitives/nystrom` — Low-rank Nyström RBF Kernel Ridge Regression surrogate with hat-matrix LOOCV.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/chowliu-tree`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
