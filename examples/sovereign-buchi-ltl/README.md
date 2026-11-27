# Sovereign J. Richard Büchi, Amir Pnueli & Moshe Vardi LTL Omega-Automata Studio (`sovereign-buchi-ltl`)

Sovereign Flagship Application **#117**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/buchi` — Recursive-descent Linear Temporal Logic (`LTL`) parser (`!`, `X`, `F`, `G`, `U`, `R`, `->`), Negation Normal Form (`NNF`) transformation, Gerth-Peled-Vardi-Wolper (`GPVW`) Generalized Büchi Automaton (`GBA`) tableau synthesis, multi-track degeneralization to Nondeterministic Büchi Automata (`NBA`), synchronous product $M \times \mathcal{A}_{\neg \varphi}$, Courcoubetis-Vardi-Wolper-Yannakakis two-pass Nested-DFS (`NDFS`), and omega-lasso prefix+cycle counterexample replay verification.
2. `github.com/ericsonweah/rawgo/primitives/kripke` — Exact companion `CheckLTLBuchiModel` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/tarjan` — Linear-time strongly connected components audit on the concurrent protocol state graph.
4. `github.com/ericsonweah/rawgo/primitives/cdcl` — 1-UIP conflict-driven UNSAT proof certifying mutual-exclusion safety $\neg(\text{crit}_1 \wedge \text{crit}_2)$.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/buchi-ltl`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
