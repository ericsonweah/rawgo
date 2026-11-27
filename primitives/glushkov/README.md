# `github.com/ericsonweah/rawgo/primitives/glushkov`

Zero-dependency **Victor Glushkov Position Automaton ($O(|r|^2)$ $\varepsilon$-Free NFA Construction from Regular Expressions via `First`, `Last`, `Follow` & `Nullable` Sets) & Subset-Construction Determinization Verifier** primitive for the RawGo ecosystem.

## Mathematical & Algorithmic Foundations

1. **Regex Linearization & Local Language Sets (Glushkov 1961; Berry & Sethi 1986)**:
   - Linearizes a regular expression $r$ with $m$ symbol occurrences into distinct positions $\{1, \dots, m\}$ with projection $\chi: \{1, \dots, m\} \to \Sigma$.
   - Computes $\Lambda(\bar{r})$ (`Nullable`), $P(\bar{r}) \subseteq \{1, \dots, m\}$ (`First`), $D(\bar{r}) \subseteq \{1, \dots, m\}$ (`Last`), and $F(i) \subseteq \{1, \dots, m\}$ (`Follow`) in a single inductive AST pass.
2. **Homogeneous $\varepsilon$-Free Position NFA $M_G = (\{0, \dots, m\}, \Sigma, \delta_G, 0, F_G)$**:
   - Constructs an $(m+1)$-state NFA with zero $\varepsilon$-transitions, standard initial state $0$ (in-degree $0$), and homogeneous incoming labels ($\forall (p \xrightarrow{a} j) \in \delta_G,\; a = \chi(j)$).
3. **Rabin-Scott Subset-Construction Determinization & Brzozowski Cross-Verifier**:
   - Determinizes $M_G$ into a reachable subset DFA $M_{\text{DFA}}$ without $\varepsilon$-closures and verifies 100% language equivalence across $M_G$, $M_{\text{DFA}}$, and independent Brzozowski algebraic derivatives $\nu(D_w(r))$.
