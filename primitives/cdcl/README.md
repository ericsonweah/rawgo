# `github.com/ericsonweah/rawgo/primitives/cdcl` (`v0.2.0`)

Zero-dependency Conflict-Driven Clause Learning (`CDCL`) Boolean Satisfiability (`SAT`), Two-Watched-Literals (`2WL`) propagation, machine-checked `DRAT` unsatisfiability proof emission & independent verification, `DPLL(T)` QF_IDL SMT companion, and Gentzen LK/LJ Sequent Calculus engine.

## Capabilities (`v0.2.0`)
- **Modern Two-Watched-Literals CDCL Solver (`twowl_vsids_and_drat_proof.go`)**: `SolveCDCL2WL` implements `2WL` Boolean Constraint Propagation with MiniSat blocker literals, implication-graph First Unique Implication Point (`1-UIP`) asserting clause learning with Glucose `LBD` scoring, `VSIDS` variable activity decay, phase-saving, and Luby restart schedules (`CDCL2WLStats`, `CDCL2WLResult`).
- **Machine-Checked `DRAT` Certificate Emitter & Independent Verifier (`twowl_vsids_and_drat_proof.go`)**: Emits `DRATStep` learned/deleted clause sequences terminating in the empty clause `0` (`FormatDRATText`, `ParseDRATText`), with `VerifyDRATProof` independently checking every proof step via Reverse Unit Propagation (`RUP`) and Resolution Asymmetric Tautology (`RAT`).
- **Baseline CDCL, `DPLL(T)` QF_IDL & Gentzen Sequent Companion (`cdcl.go`, `dpll_t_smt.go`, `gentzen_sequent.go`)**: `SolveCNF`, `VerifyCNFModel`, Bellman-Ford negative-cycle theory lemma learning (`SolveDPLLTSMT`), and Gentzen LK/LJ proof search with Maehara-Craig interpolation.
