# Sovereign Bradley IC3 / Property-Directed Reachability Hardware Studio (Flagship #131)

Sovereign Flagship Application **#131** uniting **7 standalone RawGo primitives** (`pdr`, `bdd`, `buchi`, `cdcl`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`rawgo.local/primitives/pdr`**: Aaron R. Bradley `IC3` / Een-Mishchenko-Brayton Property-Directed Reachability (`PDR`) SAT-based unbounded symbolic hardware safety prover with Tseitin circuit compilation, MIC inductive clause generalization, monotone frame fixpoints, and multi-cycle counterexample synthesis.
2. **`rawgo.local/primitives/bdd`**: ROBDD-backed `ProveSafetyIC3PDR` companion parity bridge.
3. **`rawgo.local/primitives/buchi`** & **`rawgo.local/primitives/cdcl`**: GPVW LTL-to-Büchi liveness verification and 1-UIP CDCL propositional UNSAT guard.
4. **`rawgo.local/primitives/live`**, **`rawgo.local/primitives/router`** & **`rawgo.local/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
