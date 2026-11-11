# Sovereign Combinatorial VCG Spectrum & Block Clearinghouse, Clarke Pivot & Myerson Reserve Engine (`examples/sovereign-vcg-spectrum`)

Flagship #52 in the RawGo Sovereign Application Ecosystem. Unites **7 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/auction`**: Combinatorial Vickrey-Clarke-Groves (VCG) Clarke-pivot truthful mechanism solver (`SolveCombinatorialVCG`), branch-and-bound Winner Determination Problem (WDP) optimizer, individual rationality ($u_i = v_i - p_i \ge 0$), and Myerson virtual-valuation optimal reserve price $r^* = V_{\max}/2$.
2. **`primitives/orderbook`**: Multi-tranche institutional block VCG clearing and Clarke externality payment bridge (`ClearCombinatorialBlockVCG`).
3. **`primitives/shapley`**: Exact $2^N$ cooperative Shapley value spectrum coalition revenue attribution and Bondareva-Shapley Core stability (`ComputeShapleyValues`).
4. **`primitives/matching`**: Edmonds' Blossom odd-cycle general graph pairing for interference-free FDD duplexing (`SolveEdmondsBlossomMatching`).
5. **`primitives/live`**: Stratosphere v0.7 Declarative Drag-and-Drop Kanban Board (`NewSortableBoard`, `MoveItem`, `RenderKanbanHTML`), Zero-JS SVG Sparkline (`RenderSparklineSVG`), and Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`).
6. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/vcg-spectrum/report`, `/`).
7. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
