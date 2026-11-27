# Sovereign Tutte Polynomial Network Reliability, Chromatic Spectrum & Matroid Intersection Backbone (`examples/sovereign-tutte-reliability`)

Flagship #48 in the RawGo Sovereign Application Ecosystem. Unites **7 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/tutte`**: Bivariate Tutte polynomial $T_G(x,y)$ deletion-contraction solver (`AnalyzeTutte`, `EvalTutte`), all-terminal reliability polynomial $R_G(p)$, chromatic polynomial $P_G(k)$, spanning tree count $T(1,1)$, spanning forest count $T(2,1)$, connected spanning subgraphs $T(1,2)$, and Stanley's acyclic orientation theorem $T(2,0)$.
2. **`primitives/mesh`**: Mesh link topology all-terminal reliability and acyclic routing orientation bridge (`EvaluateMeshAllTerminalTutteReliability`).
3. **`primitives/matroid`**: Edmonds-Lawler graphic + partition matroid intersection (`IntersectGraphicAndPartitionMatroids`) and Rado-Edmonds greedy max-weight forest (`SolveRadoEdmondsGreedy`).
4. **`primitives/graph`**: Multi-cloud provider-diversified spanning backbone synthesis via matroid intersection (`ComputeDiversifiedSpanningBackbone`).
5. **`primitives/live`**: Horizon v0.6 Server-Driven Virtualized Viewport for 100,000+ rows (`NewLiveVirtualViewport`, `RenderGridHTML`), Server-Authoritative Global Command Palette (`NewLiveCommandPalette`), and Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`).
6. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/tutte-reliability/report`, `/`).
7. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
