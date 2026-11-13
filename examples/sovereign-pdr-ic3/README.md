# Sovereign Bradley IC3 / Property-Directed Reachability Hardware Studio (Flagship #131)

Sovereign Flagship Application **#131** uniting **7 standalone RawGo primitives** (`pdr`, `bdd`, `buchi`, `cdcl`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`github.com/ericsonweah/rawgo/primitives/pdr`**: Aaron R. Bradley `IC3` / Een-Mishchenko-Brayton Property-Directed Reachability (`PDR`) SAT-based unbounded symbolic hardware safety prover with Tseitin circuit compilation, MIC inductive clause generalization, monotone frame fixpoints, and multi-cycle counterexample synthesis.
2. **`github.com/ericsonweah/rawgo/primitives/bdd`**: ROBDD-backed `ProveSafetyIC3PDR` companion parity bridge.
3. **`github.com/ericsonweah/rawgo/primitives/buchi`** & **`github.com/ericsonweah/rawgo/primitives/cdcl`**: GPVW LTL-to-Büchi liveness verification and 1-UIP CDCL propositional UNSAT guard.
4. **`github.com/ericsonweah/rawgo/primitives/live`**, **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
