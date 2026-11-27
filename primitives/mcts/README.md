# `github.com/ericsonweah/rawgo/primitives/mcts`

Standalone, zero-dependency **Monte Carlo Tree Search (`MCTS`)** engine supporting **Kocsis-Szepesvári `UCT`**, **AlphaZero `PUCT`**, and **Gelly-Silver `MC-RAVE` (`AMAF`)**, paired with an exact memoized **Alpha-Beta Minimax** retrograde oracle cross-verifier.

## Capabilities

- **`Search` & `SearchState`**: Generic `GameState` interface + built-in $3 \times 3$ `tictactoe` and Sprague-Grundy `nim` engines, verifying visit conservation, empirical payoff bounds, Principal Variation extraction, and convergence to exact Alpha-Beta Minimax optimal root actions.
