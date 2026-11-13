# Sovereign Eugene W. Myers Linear-Space SES/LCS, Patience Diff & Unified Patch Studio (`sovereign-myersdiff-patch`)

Sovereign Flagship Application **#121**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/myersdiff` — Eugene W. Myers (1986) $O(ND)$ forward and linear-space middle-snake divide-and-conquer Shortest Edit Script (`SES`) / Longest Common Subsequence (`LCS`), Bram Cohen Patience unique-line LIS structural-anchor diffing, and lossless bidirectional unified diff generation & patch application.
2. `github.com/ericsonweah/rawgo/primitives/vcs` — Exact companion `ComputeMyersUnifiedDiff` & `ApplyMyersUnifiedPatch` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/lz77` — Backward-DP bit-optimal LZ77/LZSS packfile compression.
4. `github.com/ericsonweah/rawgo/primitives/bwt` — Nong-Zhang-Chan $O(N)$ SA-IS Burrows-Wheeler + Move-to-Front + Zero-RLE archiver.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/myersdiff-patch`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
