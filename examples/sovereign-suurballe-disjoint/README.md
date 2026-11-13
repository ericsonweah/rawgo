# Sovereign J. W. Suurballe & Robert Tarjan 1+1 Disjoint Protection Routing Studio (`sovereign-suurballe-disjoint`)

Sovereign Flagship Application **#119**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/suurballe` — J. W. Suurballe (1974) and Suurballe-Tarjan (1984) $O(E + V \log V)$ minimum-total-cost edge-disjoint and internally vertex-disjoint ($v_{\text{in}} \to v_{\text{out}}$) 1+1 protection path-pair routing via Dijkstra potential reweighting, residual reverse-arc uncrossing (beating the 21-cost greedy trap with global optimum 10), and Menger bottleneck 1-cut certificates.
2. `github.com/ericsonweah/rawgo/primitives/graph` — Exact companion `ComputeSuurballeDisjointPaths` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/johnson` — All-pairs shortest-path backbone latency matrix.
4. `github.com/ericsonweah/rawgo/primitives/dinic` — Unit-capacity blocking-flow Menger edge-connectivity verification.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/suurballe-disjoint`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
