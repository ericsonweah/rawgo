# Sovereign Yoeng-Jin Chu, Tseng-Hong Liu & Jack Edmonds Directed Arborescence Studio (`sovereign-chuliu-arborescence`)

Sovereign Flagship Application **#115**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/chuliu` — Recursive multi-level zero-reduced-cost directed cycle contraction and supervertex expansion (`Chu-Liu 1965` / `Edmonds 1967`), paired with D. R. Fulkerson (1974) laminar dual cut-packing strong-duality certification and exhaustive brute-force arborescence verification.
2. `github.com/ericsonweah/rawgo/primitives/graph` — Exact companion `ComputeChuLiuEdmondsArborescence` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/tarjan` — Linear-time strongly connected components and condensation DAG audit.
4. `github.com/ericsonweah/rawgo/primitives/dinic` — Blocking-flow max-flow / min-cut broadcast capacity verification.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/chuliu-arborescence`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
