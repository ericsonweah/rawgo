# Sovereign Protocol & Natural-Language Ambiguity Verifier (`examples/sovereign-earley-grammar`)

**Sovereign Flagship Application #69** — Unites 7 standalone RawGo primitives with zero third-party dependencies:

1. `primitives/earley` — Jay Earley $O(n^3)$ Context-Free Grammar chart parser with nullable fixed-point closure and Shared Packed Parse Forest (SPPF) ambiguity enumeration.
2. `primitives/analyzer` — `AnalyzeGrammarAmbiguityEarley` structural ambiguity detector and parse-tree yield verifier.
3. `primitives/ukkonen` — Ukkonen $O(N)$ online compressed suffix tree and Rubinchik-Shur palindromic tree (Eertree).
4. `primitives/cdcl` — Conflict-Driven Clause Learning (CDCL) SAT solver with 2-watched literals, 1-UIP learning, and VSIDS.
5. `primitives/live` — Exosphere v0.8 (`LiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`) + Stratosphere v0.7 (`RenderSparklineSVG`, `LiveDataGrid`).
6. `primitives/router` — Native HTTP routing for `/`, `/healthz`, and `/api/earley-grammar`.
7. `primitives/view` — Subresource Integrity & CSP import-map hash verification.

## Verification

```bash
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v .
```
