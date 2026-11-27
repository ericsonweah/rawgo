# Sovereign Robert Gallager LDPC Tanner-Graph Belief Propagation Studio (`sovereign-ldpc-gallager`)

Sovereign Flagship Application **#118**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/ldpc` — Robert Gallager (1962) GF(2) systematic generator synthesis ($G H^\top \equiv 0 \pmod 2$), bipartite Tanner graph girth BFS auditing, log-domain Box-Plus $\tanh$ Sum-Product and Normalized Min-Sum soft-decision Belief Propagation, and exhaustive Maximum-Likelihood coset agreement verification.
2. `github.com/ericsonweah/rawgo/primitives/fountain` — Exact companion `DecodeLDPCGallagerSumProduct` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/arithcode` — Witten-Neal-Cleary Fenwick adaptive arithmetic coding & Duda 64-bit byte-aligned rANS.
4. `github.com/ericsonweah/rawgo/primitives/lz77` — Backward-DP bit-optimal LZ77/LZSS dictionary compression.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/ldpc-gallager`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
