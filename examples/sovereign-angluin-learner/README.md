# Sovereign Flagship #87 — Active Automata Learning, L* Observation Table Synthesis & Protocol Inference Engine

`examples/sovereign-angluin-learner` unites **7 standalone RawGo primitives** (`angluin`, `automata`, `hopcroft`, `kripke`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/angluin`**: Dana Angluin's exact $L^*$ Active Automata Learning over a Minimally Adequate Teacher (MAT) oracle (`S`, `S·Sigma`, `E` observation table closure, consistency suffix refinement, counterexample incorporation, and symmetric-difference BFS equivalence verification).
2. **`primitives/automata`**: Companion active protocol-inference bridge (`LearnDFAWithAngluinLStar`) recovering a 4-state `"ABA"` challenge-response state machine.
3. **`primitives/hopcroft`**: $O(|\Sigma| N \log N)$ partition refinement confirming Myhill-Nerode state minimality (`4 -> 4` states) of the synthesized $L^*$ hypothesis DFA.
4. **`primitives/kripke`**: CTL branching-time model checking (`AG(minimally_learned)` and `EF(pattern_detected)`) over the learned hypothesis automaton.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Reactive telemetry component state, zero-allocation HTTP routing, and server-rendered verification dashboard.

## Isolated Verification

```sh
cd examples/sovereign-angluin-learner
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
