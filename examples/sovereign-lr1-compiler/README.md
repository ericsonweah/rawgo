# Sovereign Deterministic Compiler Frontend, Knuth Canonical LR(1) & DeRemer LALR(1) Studio (Flagship #81)

Unites **7 standalone first-party RawGo primitives** with zero third-party dependencies:

1. `github.com/ericsonweah/rawgo/primitives/lr1` — Donald Knuth's Canonical `LR(1)` item-set closure, `FIRST` set fixed-point propagation, Frank DeRemer's `LALR(1)` lookahead core-merging compression, conflict detection (`shift/reduce` & `reduce/reduce`), and deterministic shift-reduce stack machine execution.
2. `github.com/ericsonweah/rawgo/primitives/analyzer` — `VerifyGrammarLR1Determinism` static compiler grammar determinism verifier on non-`SLR(1)` pointer assignment grammars.
3. `github.com/ericsonweah/rawgo/primitives/ukkonen` — `O(n)` Ukkonen suffix tree and palindromic `Eertree` over concrete syntax trees and action streams.
4. `github.com/ericsonweah/rawgo/primitives/cdcl` — 1-UIP Conflict-Driven Clause Learning SAT verifier for backend register-allocation constraints.
5. `github.com/ericsonweah/rawgo/primitives/live` — Exosphere v0.8 `LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG` & `LiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing (`/healthz`, `/api/lr1-compiler/audit`, `/`).
7. `github.com/ericsonweah/rawgo/primitives/view` — CSP SHA-256 import-map hash generation.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
