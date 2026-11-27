# Sovereign Autonomous Consensus & Reactive Protocol LTL Büchi Model-Checking Studio (Flagship #125)

Unites seven standalone zero-dependency RawGo primitives:
- `primitives/buchi` — Gerth-Peled-Vardi-Wolper LTL-to-Büchi tableau compilation, degeneralization, and Courcoubetis Nested-DFS $\omega$-lasso model checking.
- `primitives/kripke` — `CheckLTLBuchiModel` companion bridge cross-verifier.
- `primitives/mcts` — Kocsis-Szepesvári `UCT` Monte Carlo Tree Search & exact Alpha-Beta Minimax retrograde oracle.
- `primitives/chowliu` — Chow-Liu maximum mutual-information tree learning, Cayley spanning-tree global minimum KL proof, and Judea Pearl exact tree belief propagation.
- `primitives/live` (**Exobase v1.0**), `primitives/router`, and `primitives/view`.

```sh
GOWORK=off GOPROXY=off go test -race -v .
```
