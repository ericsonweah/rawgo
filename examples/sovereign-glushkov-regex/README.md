# Sovereign Flagship #93 — Victor Glushkov $O(|r|^2)$ Epsilon-Free Regex Compiler & Quotient Synthesis Engine

`examples/sovereign-glushkov-regex` unites **7 standalone RawGo primitives** (`glushkov`, `automata`, `hopcroft`, `angluin`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/glushkov`**: Victor Glushkov's $O(|r|^2)$ $\varepsilon$-free position NFA construction (`First`, `Last`, `Follow`, `Nullable` sets), Rabin-Scott subset determinization, homogeneous incoming verification, and Brzozowski algebraic derivative equivalence check.
2. **`primitives/automata`**: Companion Glushkov position automaton bridge (`CompileRegexGlushkovNFA`).
3. **`primitives/hopcroft`**: $O(|\Sigma| N \log N)$ smaller-half partition refinement compressing the subset DFA into its canonical 4-state Myhill-Nerode quotient.
4. **`primitives/angluin`**: Dana Angluin's $L^*$ active MAT learner recovering the isomorphic 4-state DFA purely from membership and equivalence queries.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Exosphere v0.8 Undo/Redo history, Stratosphere v0.7 `LiveDataGrid` & SVG Sparkline, WCAG A11y audit, CSP SHA-256 import-map hash, and zero-allocation HTTP routing.

## Isolated Verification

```sh
cd examples/sovereign-glushkov-regex
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
