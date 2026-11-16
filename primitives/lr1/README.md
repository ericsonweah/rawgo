# RawGo `primitives/lr1` (`v0.2.0`)

Zero-dependency Donald Knuth Canonical `LR(1)`, DeRemer `LALR(1)`, and Pager (1977) Weak-Compatibility `LALR(1)` parser generator with `%left`/`%right`/`%nonassoc`/`%prec` operator disambiguation, Menhir-style Shift/Reduce & Reduce/Reduce conflict counterexample synthesis, synchronizing-token error recovery, and Wagner–Graham incremental subtree reuse.

## Capabilities (`v0.2.0`)

- **Canonical `LR(1)` & Pager/DeRemer `LALR(1)` Compiler (`CompileLALR1`, `CompiledParser`)**:
  - Supports `"pager"` weak-compatibility state merging (preserving full `LR(1)` determinism without DeRemer mysterious Reduce/Reduce conflicts), `"lalr1"` DeRemer core merging, and `"lr1"` canonical states.
  - Yacc/Menhir `%left`, `%right`, `%nonassoc`, and per-production `%prec` (`RulePrecedence`) operator precedence and associativity disambiguation.
- **Menhir-Style Conflict Counterexample Synthesis (`SynthesizeConflictCounterexamples`)**:
  - Automaton BFS reachability + bounded non-deterministic GLR search synthesizing concrete ambiguous token streams and dual complete parse trees (`TreeA` vs `TreeB`) for Shift/Reduce and Reduce/Reduce conflicts.
- **Panic-Mode / Synchronizing-Token Error Recovery (`ParseWithRecovery`)**:
  - Isolates syntax errors into `ERROR` CST nodes up to configurable synchronizing tokens (`;`, `)`, `}`) while collecting structured `SyntaxDiagnostic` items and continuing downstream parsing.
- **Wagner–Graham Incremental Subtree Reuse (`ParseIncremental`, `DiffTokenEdit`)**:
  - Unpacks edited CST ancestors and grafts undamaged pre-edit and post-edit subtrees in $O(1)$ via `GOTO` transitions whenever `(PreState, FollowLookahead)` invariants hold.
