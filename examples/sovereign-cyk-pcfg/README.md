# Sovereign Probabilistic Context-Free Grammar (PCFG), CYK CNF & Inside-Outside Studio (Flagship #77)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `github.com/ericsonweah/rawgo/primitives/cyk` — Automatic Chomsky Normal Form (CNF) binarization + stochastic unit-production closure, `O(N^3 |R|)` Cocke-Younger-Kasami chart parsing, Viterbi MAP derivation recovery, and Inside-Outside sentence/span probability verification.
2. `github.com/ericsonweah/rawgo/primitives/html` — `ParseWeightedTemplateGrammarCYK` weighted HTML/DOM component fragment PCFG bridge.
3. `github.com/ericsonweah/rawgo/primitives/earley` — Jay Earley unweighted CFG chart parser cross-verifying exact parse forest cardinality.
4. `github.com/ericsonweah/rawgo/primitives/ukkonen` — `O(n)` Ukkonen suffix tree indexing repeated syntactic subtrees in bracketed Viterbi derivations.
5. `github.com/ericsonweah/rawgo/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing (`/healthz`, `/api/cyk-pcfg/audit`, `/`).
7. `github.com/ericsonweah/rawgo/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
