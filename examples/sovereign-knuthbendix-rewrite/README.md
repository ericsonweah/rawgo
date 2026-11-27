# Sovereign Automated Equational Theorem Prover & Cryptographic Algebraic Simplifier (`sovereign-knuthbendix-rewrite` — Flagship #105)

Flagship **#105** unites **7 standalone RawGo primitives** (`knuthbendix`, `egraph`, `kripke`, `cdcl`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Donald Knuth & Peter Bendix Equational Completion (`primitives/knuthbendix`)**: Completes the 3 minimal non-Abelian group axioms into the canonical 10-rule Huet-interreduced convergent TRS using Lexicographic Path Ordering (`inv > mul > e`), Robinson syntactic unification with occurs-check, and Newman's Lemma critical-pair joinability.
2. **E-Graph Companion Completion Bridge (`primitives/egraph`)**: Verifies S-expression equational completion parity and decidable word-problem normal forms.
3. **Kripke CTL Temporal Model Checker (`primitives/kripke`)**: Certifies `AG(well_typed)` and `AF(normal_form)` over the rewrite normalization graph.
4. **1-UIP CDCL Propositional Guard (`primitives/cdcl`)**: Certifies strict symbol-precedence consistency.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+R` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
