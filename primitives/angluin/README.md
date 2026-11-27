# github.com/ericsonweah/rawgo/primitives/angluin

Zero-dependency standalone primitive implementing **Active Automata Learning (`v0.2.0`)**:

1. **Dana Angluin's $L^*$ Observation-Table Learner (`LearnDFA`, `LearnDFATableWithOracle`)**:
   - Classic $(S, E, T)$ closedness & consistency table refinement with Membership & Equivalence Queries.
2. **Kearns–Vazirani Discrimination-Tree + Rivest–Schapire $O(\log |w|)$ Binary-Search Learner (`LearnDFADiscriminationTree`, `LearnDFADiscriminationTreeRequest`)**:
   - Replaces dense observation tables with a compact **Discrimination Tree** (internal nodes = distinguishing suffixes $d \in \Sigma^*$, leaves = access strings $s \in \Sigma^*$) and isolates the exact counterexample breakpoint transition $(q, a)$ in $\lceil \log_2 |w| \rceil$ membership queries without adding all $|w|$ prefixes, certified minimal via Hopcroft/Myhill–Nerode minimization & canonical isomorphism (`DFA.Minimize`, `DFA.IsIsomorphicTo`).
3. **Active Mealy Reactive Protocol Learner (`LearnMealyMachine`, `MealyMachine`, `MealyOracle`) & Chow W-Method / Random-Walk Conformance Oracles (`NewConformanceMealyOracle`, `NewConformanceDFAOracle`)**:
   - Learns deterministic input/output reactive state machines (TCP/TLS handshakes, vending/coffee controllers, Alternating-Bit Protocol) from causal output traces and equivalence counterexamples, including black-box conformance testing without analytical target models.
