# Sovereign Kocsis-Szepesvari UCT, AlphaZero PUCT & Gelly-Silver MC-RAVE Studio (`sovereign-mcts-uct`)

Sovereign Flagship Application **#114**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/mcts` — Sequential zero-sum Monte Carlo Tree Search supporting Kocsis-Szepesvari `UCT`, AlphaZero `PUCT`, and Gelly-Silver `MC-RAVE` (AMAF rapid action value estimation), cross-checked against exact Alpha-Beta Minimax and Sprague-Grundy Nim XOR values.
2. `github.com/ericsonweah/rawgo/primitives/gametheory` — Exact companion `SearchZeroSumGameMCTSUCT` Sprague-Grundy Nim parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/kripke` — Explicit-state CTL temporal model checking over sequential selection-expansion-rollout-backprop states.
4. `github.com/ericsonweah/rawgo/primitives/cdcl` — 1-UIP conflict-driven clause learning SAT guard over at-most-one ply legality.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/mcts-uct`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
